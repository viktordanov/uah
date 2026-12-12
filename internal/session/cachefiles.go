package session

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Cache ownership authorizes only Go's action indexes and content-addressed
// build outputs. Keep the marker, Go metadata and directory structure.
// A pin, link, different filesystem or unknown layout protects the whole cache.
const (
	cachePin    = ".pin"
	unsafeCache = "unknown, shared or linked contents"
)

type cacheSnapshot struct {
	newest       time.Time
	rootID       diskIdentity
	rootModified time.Time
	bytes        int64
	files        int
	digest       [sha256.Size]byte
}

type cacheTree struct {
	cacheSnapshot

	device  int64
	sum     hash.Hash
	reason  string
	verify  bool
	targets []cachePayload
	buffer  []byte
}

type cachePayload struct {
	bucket     string
	key        string
	executable string
	info       fs.FileInfo
	digest     [sha256.Size]byte
}

// The discovery pass keeps only aggregate metadata. The deletion pass
// checks Go's file contents and retains the exact identities to unlink
// for just this cache, under its exclusive lease.
func inspectCache(ctx context.Context, dir *os.File, device int64, verify bool) (cacheTree, error) {
	tree := cacheTree{device: device, verify: verify, sum: sha256.New()}
	if verify {
		tree.buffer = make([]byte, 64<<10)
	}
	info, err := dir.Stat()
	if err != nil {
		return tree, err
	}
	if !privateCacheFile(info) {
		tree.reason = unsafeCache
	}
	tree.rootID, tree.rootModified = diskID(info), info.ModTime()
	err = tree.visit(ctx, dir, "", "")
	copy(tree.digest[:], tree.sum.Sum(nil))

	return tree, err
}

func (t *cacheTree) visit(ctx context.Context, dir *os.File, bucket, executableKey string) error {
	entries, err := dir.Readdir(-1)
	if err != nil {
		return err
	}
	slices.SortFunc(entries, func(a, b fs.FileInfo) int { return strings.Compare(a.Name(), b.Name()) })
	var program fs.FileInfo
	for _, info := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := info.Name()
		id := diskID(info)
		if id.device != t.device {
			return errDiskReplacement
		}
		if !privateCacheFile(info) {
			// A permissive umask can leave Go's buckets and files group
			// writable. Count their lengths without opening the payloads.
			// Any such entry still protects the entire cache from deletion.
			t.reason = unsafeCache
			if !info.IsDir() && !info.Mode().IsRegular() {
				continue
			}
		}
		fmt.Fprintf(t.sum, "%q %d %d %d %d\n", name, id.inode, info.Size(), info.ModTime().UnixNano(), info.Mode())
		if info.IsDir() {
			if err := t.subdir(ctx, dir, info, bucket, executableKey); err != nil {
				return err
			}

			continue
		}
		if info.ModTime().After(t.newest) {
			t.newest = info.ModTime()
		}
		if bucket == "" {
			switch name {
			case cacheIDFile, "README", "trim.txt", "testexpire.txt":
			case cachePin:
				t.reason = "pinned"
			default:
				t.reason = unsafeCache
			}

			continue
		}
		if executableKey == "" {
			t.addPayload(ctx, dir, info, bucket, "")
			continue
		}
		if info.Mode()&0o111 == 0 {
			t.reason = unsafeCache
			continue
		}
		if program != nil {
			return errors.New("multiple executables for one Go cache key")
		}
		program = info
	}
	// The key names a directory containing one program. Count the sole
	// regular executable even if unrelated entries protect the cache.
	if program != nil {
		if len(entries) != 1 {
			t.reason = unsafeCache
		}
		t.addPayload(ctx, dir, program, bucket, executableKey)
	}

	return ctx.Err()
}

func (t *cacheTree) addPayload(ctx context.Context, dir *os.File, info fs.FileInfo, bucket, executableKey string) {
	item := cachePayload{bucket: bucket, key: info.Name(), info: info}
	if executableKey != "" {
		item.key, item.executable = executableKey, info.Name()
	}
	if !goEntry(bucket, item.key) {
		t.reason = unsafeCache

		return
	}
	t.files++
	t.bytes += info.Size()
	if t.verify && t.reason == "" {
		if !item.valid(ctx, dir, t.buffer) {
			t.reason = "cache contents changed or do not match the Go cache keys"

			return
		}
		t.targets = append(t.targets, item)
	}
}

func lowerHex(name string, n int) bool {
	return len(name) == n && strings.Trim(name, "0123456789abcdef") == ""
}

func goEntry(bucket, name string) bool {
	return len(name) == 66 && strings.HasPrefix(name, bucket) && lowerHex(name[:64], 64) && (name[64:] == "-d" || name[64:] == "-a")
}

func (t *cacheTree) subdir(ctx context.Context, parent *os.File, info fs.FileInfo, bucket, executableKey string) error {
	name := info.Name()
	switch {
	case bucket == "" && lowerHex(name, 2):
		bucket = name
	case executableKey == "" && bucket != "" && goEntry(bucket, name) && strings.HasSuffix(name, "-d"):
		executableKey = name
	default:
		t.reason = unsafeCache
		return nil
	}
	dir, err := openDiskChild(parent, name, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	if current, err := dir.Stat(); err != nil || !os.SameFile(info, current) {
		return errDiskReplacement
	}

	before := t.files
	if err := t.visit(ctx, dir, bucket, executableKey); err != nil {
		return err
	}
	// A Go hit touches the program's directory. Unlinking the program
	// also touches it, so an empty directory cannot prove recent use.
	if executableKey != "" && t.files > before && info.ModTime().After(t.newest) {
		t.newest = info.ModTime()
	}

	return nil
}

// Check the entire candidate before deleting its first file. Data keys
// include the expected digest. For an action the key names the build step,
// so also retain the digest of the exact v1 record that passed verification.
func (p *cachePayload) valid(ctx context.Context, parent *os.File, buffer []byte) bool {
	file, err := openDiskChild(parent, p.info.Name(), false)
	if err != nil {
		return false
	}
	defer file.Close()
	if !p.unchanged(file) {
		return false
	}
	if strings.HasSuffix(p.key, "-a") {
		return p.validAction(file, buffer)
	}
	_, err = hex.Decode(p.digest[:], []byte(p.key[:64]))

	return err == nil && p.verify(ctx, file, buffer) == nil
}

func (p *cachePayload) validAction(file *os.File, buffer []byte) bool {
	if p.info.Size() != 175 {
		return false
	}
	data := buffer[:175]
	if _, err := io.ReadFull(file, data); err != nil {
		return false
	}
	fields := strings.Fields(string(data))
	if len(fields) != 5 || fields[0] != "v1" || fields[1] != p.key[:64] || !lowerHex(fields[2], 64) {
		return false
	}
	size, err := strconv.ParseUint(fields[3], 10, 63)
	stamp, stampErr := strconv.ParseUint(fields[4], 10, 63)
	p.digest = sha256.Sum256(data)

	return err == nil && stampErr == nil && string(data) == fmt.Sprintf("v1 %s %s %20d %20d\n", fields[1], fields[2], size, stamp)
}

var errCachePayloadChanged = errors.New("cache file changed before removal")

func (p cachePayload) verify(ctx context.Context, file *os.File, buffer []byte) error {
	digest := sha256.New()
	for left := p.info.Size(); left > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.ReadFull(file, buffer[:min(left, int64(len(buffer)))])
		if err != nil {
			return err
		}
		_, _ = digest.Write(buffer[:n])
		left -= int64(n)
	}
	if !bytes.Equal(digest.Sum(nil), p.digest[:]) {
		return errCachePayloadChanged
	}

	return ctx.Err()
}

func (p cachePayload) unchanged(f *os.File) bool {
	info, err := f.Stat()

	return err == nil && privateCacheFile(info) && os.SameFile(p.info, info) &&
		info.Mode() == p.info.Mode() && info.ModTime().Equal(p.info.ModTime()) && info.Size() == p.info.Size()
}

// A rename can leave the verified handle open on the old file while its
// name now points elsewhere. Check the directory entry just before unlink.
func (p cachePayload) namedAt(dir *os.File, name string) bool {
	var st unix.Stat_t
	err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	runtime.KeepAlive(dir)
	id := diskID(p.info)

	return err == nil && st.Nlink == 1 && int64(st.Dev) == id.device && st.Ino == id.inode
}

// Resolve the payload's parent from the verified root without following
// links. Reopen after hashing, since even a bucket can have been renamed.
func (p cachePayload) parent(root *os.File) (*os.File, error) {
	bucket, err := openPrivateCacheDir(root, p.bucket)
	if err != nil || p.executable == "" {
		return bucket, err
	}
	defer bucket.Close()

	return openPrivateCacheDir(bucket, p.key)
}

// An in-place write can preserve the file's length and modification time.
// Verify the open file again before the final ownership and name checks.
func (p cachePayload) unlink(ctx context.Context, root *os.File, buffer []byte, authorized func() bool) error {
	dir, err := p.parent(root)
	if err != nil {
		return err
	}
	name := cmp.Or(p.executable, p.key)
	f, err := openDiskChild(dir, name, false)
	_ = dir.Close()
	if err != nil {
		return err
	}
	defer f.Close()
	if !p.unchanged(f) {
		return errCachePayloadChanged
	}
	if err := p.verify(ctx, f, buffer); err != nil {
		return err
	}
	if !authorized() {
		return errors.New("cache root or ownership changed during removal")
	}
	dir, err = p.parent(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !p.unchanged(f) || !p.namedAt(dir, name) {
		return errCachePayloadChanged
	}
	// The OS has no atomic compare-and-unlink. Keep the final name
	// check adjacent to unlinkat and hold the family locks throughout.
	err = unix.Unlinkat(int(dir.Fd()), name, 0)
	runtime.KeepAlive(dir)

	return err
}

// Removing a payload below a bucket leaves the root timestamp alone.
// Check pins directly too, even on filesystems with coarse timestamps.
func (t *cacheTree) intact(dir *os.File) bool {
	info, err := dir.Stat()
	if err != nil || !privateCacheFile(info) || diskID(info) != t.rootID || !info.ModTime().Equal(t.rootModified) {
		return false
	}
	var st unix.Stat_t
	err = unix.Fstatat(int(dir.Fd()), cachePin, &st, unix.AT_SYMLINK_NOFOLLOW)
	runtime.KeepAlive(dir)

	return errors.Is(err, fs.ErrNotExist)
}

// A directory rename or an in-place marker edit leaves the open root's
// modification time unchanged. Check ownership by name as well as by handle.
func (t *cacheTree) remove(ctx context.Context, dir *os.File, stillOwned func() bool) (int64, error) {
	authorized := func() bool { return stillOwned() && t.intact(dir) }
	var removed int64
	for _, p := range t.targets {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if err := p.unlink(ctx, dir, t.buffer, authorized); err != nil {
			return removed, err
		}
		removed += p.info.Size()
	}

	return removed, nil
}
