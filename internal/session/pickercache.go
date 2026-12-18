package session

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

// PickerFromRuns takes ownership of runs grouped by session before sidecar
// lookup. The cache can only skip a previously hidden row. Every selectable
// row still comes from the current run index, sidecar or transcript.
func PickerFromRuns(stateDir string, runs []Info) ([]Info, error) {
	dir := filepath.Join(stateDir, "sessions")
	ids, err := unusedIDs(dir, runs, "")
	if err != nil {
		return nil, err
	}
	n := len(runs) + len(ids)
	cache := openPickerCache(stateDir, n)
	if cache != nil {
		defer cache.close()
	}
	extra := make([]Info, len(ids))
	workers := listingReaders
	if cache != nil && cache.old == nil {
		workers = coldPickerReaders
	}
	readListings(n, workers, func(i int) {
		if i < len(runs) {
			runs[i] = cache.lookup(dir, i, runs[i], true)
		} else {
			j := i - len(runs)
			extra[j] = cache.lookup(dir, i, Info{ID: ids[j]}, false)
		}
	})
	empty := func(in Info) bool { return in.ID == "" }
	runs = slices.DeleteFunc(runs, empty)
	extra = slices.DeleteFunc(extra, empty)
	runs = append(runs, extra...)
	slices.SortStableFunc(runs, func(a, b Info) int { return b.LastActivity.Compare(a.LastActivity) })

	return runs, nil
}

// A nil cache uses the same lookup without checking or saving fingerprints.
func (c *pickerCache) lookup(dir string, i int, in Info, indexed bool) Info {
	var key pickerKey
	if c != nil {
		key = c.key(in.ID, indexed)
		if c.old[key] && (indexed || c.noTranscript(in.ID)) {
			c.next[i] = key

			return Info{}
		}
	}
	if indexed {
		if sc, ok, err := ReadSidecar(dir, in.ID); err == nil && ok {
			in.ApplySidecar(sc)
		}
	} else {
		in = unused(dir, in.ID, true)
	}
	if in.interactive() && (indexed || in.hasHistory()) {
		return in
	}
	// A read error must be retried even when the file stamp has not changed.
	if c != nil && in.ID != "" {
		c.next[i] = key
	}

	return Info{}
}

// The file is a set of fixed-size fingerprints. It contains no prompts,
// paths or settings. Change the name if the eligibility rules change.
const pickerFile = "picker-v1"

type pickerKey [sha256.Size]byte

type pickerCache struct {
	sessions, dir *os.File
	old           map[pickerKey]bool
	next          []pickerKey // each reader owns a distinct slot
}

func openPickerCache(stateDir string, n int) *pickerCache {
	// Small lists are cheap to read directly. Bound even a corrupt file by
	// the size of the current listing.
	if n < parallelListingSize {
		return nil
	}
	sessions, err := openCacheSessions(filepath.Join(stateDir, "sessions"))
	if err != nil {
		return nil
	}
	root, err := os.Open(stateDir)
	if err != nil {
		_ = sessions.Close()

		return nil
	}
	defer root.Close()
	_ = unix.Mkdirat(int(root.Fd()), "cache", 0o700)
	dir, err := openPrivateDir(root, "cache")
	if err != nil {
		_ = sessions.Close()

		return nil
	}
	old := readPickerKeys(dir, n)
	// A cold start needs just one builder. Other pickers never wait for it.
	if old == nil && unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		_ = sessions.Close()
		_ = dir.Close()

		return nil
	}

	return &pickerCache{sessions: sessions, dir: dir, old: old, next: make([]pickerKey, n)}
}

func readPickerKeys(dir *os.File, n int) map[pickerKey]bool {
	f, err := openDiskChild(dir, pickerFile, false)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !privateFile(fi) || fi.Size() > int64(n)*sha256.Size || fi.Size()%sha256.Size != 0 {
		return nil
	}
	data := make([]byte, fi.Size())
	if _, err := io.ReadFull(f, data); err != nil {
		return nil
	}
	seen := make(map[pickerKey]bool, len(data)/sha256.Size)
	for len(data) > 0 {
		seen[pickerKey(data)] = true
		data = data[sha256.Size:]
	}
	delete(seen, pickerKey{})

	return seen
}

func (c *pickerCache) key(id string, indexed bool) pickerKey {
	if !diskSessionID(id) {
		return pickerKey{}
	}
	s, err := childStamp(c.sessions, id+sidecarSuffix)
	if err != nil || s.mode&unix.S_IFMT != unix.S_IFREG {
		return pickerKey{}
	}
	// ctime catches an in-place edit with a restored modification time.
	b := make([]byte, 1, 1+5*8+len(id))
	if indexed {
		b[0] = 1
	}
	b = binary.LittleEndian.AppendUint64(b, uint64(s.file.device))
	b = binary.LittleEndian.AppendUint64(b, s.file.inode)
	b = binary.LittleEndian.AppendUint64(b, uint64(s.changed.Nano()))
	b = binary.LittleEndian.AppendUint64(b, uint64(s.modified.Nano()))
	b = binary.LittleEndian.AppendUint64(b, uint64(s.size))

	return sha256.Sum256(append(b, id...))
}

// A transcript can make an empty launch visible without changing its
// sidecar. A runless hit is good only while there is no transcript.
func (c *pickerCache) noTranscript(id string) bool {
	_, err := childStamp(c.sessions, id+sessionFileSuffix)

	return errors.Is(err, fs.ErrNotExist)
}

// Publish only changes. If another process wins the rename, the next
// reader verifies its keys against the current files in the same way.
func (c *pickerCache) close() {
	defer c.sessions.Close()
	// Hold a cold build's lock until the rename. A child process can
	// still have a duplicate descriptor, so unlock before closing.
	defer closeLocked(c.dir)
	keys := slices.DeleteFunc(c.next, func(k pickerKey) bool { return k == (pickerKey{}) })
	if c.old != nil && len(keys) == len(c.old) && !slices.ContainsFunc(keys, func(k pickerKey) bool { return !c.old[k] }) {
		return
	}
	data := make([]byte, 0, len(keys)*sha256.Size)
	for _, key := range keys {
		data = append(data, key[:]...)
	}
	tmp := ".picker-" + uuid.NewString()
	f, err := createPrivateFile(c.dir, tmp)
	if err != nil {
		return
	}
	_, err = f.Write(data)
	cerr := f.Close()
	fd := int(c.dir.Fd())
	if err != nil || cerr != nil || unix.Renameat(fd, tmp, fd, pickerFile) != nil {
		_ = unix.Unlinkat(fd, tmp, 0)
	}
}
