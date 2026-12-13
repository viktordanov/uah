package session

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
	"mvdan.cc/sh/v3/syntax"
)

// GoCacheEnv is an opt-in path set by uah for the session's commands.
// GOCACHE itself remains the caller's choice.
const GoCacheEnv = "UAH_GO_CACHE"

// GoCachePath gives the private location for one of the sandbox's two
// scratch directories. Merely advertising the path creates no cache.
func GoCachePath(tempDir string) string {
	return filepath.Join(tempDir, cacheRoot, goCacheName)
}

// Path also gates indirect use from scripts. An empty value overrides
// any inherited or configured UAH_GO_CACHE when the lease is unavailable.
func (lease GoCacheLease) Path(sessionsDir, id, tempDir string) string {
	if !lease.available(sessionsDir, id) {
		return ""
	}

	return GoCachePath(tempDir)
}

func (lease GoCacheLease) available(sessionsDir, id string) bool {
	if lease == nil || sessionsDir == "" {
		return false
	}
	sessions, err := openCacheSessions(sessionsDir)
	if err != nil {
		return false
	}
	defer sessions.Close()

	return lease.current(sessions, id, false)
}

var errNoCacheLease = errors.New("no active cache lease, reopen the session to retry")

// Parallel Bash calls and the auto-reviewer can register both scratch
// directories in one run. The runner's session lock excludes other runs.
var cacheRegistration sync.Mutex

// Only direct Bash parameter expansions opt in. Never interpret literal
// text as another script or guess at malformed or unsupported syntax.
func referencesGoCache(command string) bool {
	if !strings.Contains(command, GoCacheEnv) || !strings.Contains(command, "$") {
		return false
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return false
	}
	found := false
	syntax.Walk(file, func(n syntax.Node) bool {
		if param, ok := n.(*syntax.ParamExp); ok && param.Param != nil && param.Param.Value == GoCacheEnv {
			found = true
		}

		return !found
	})

	return found
}

// PrepareGoCache is called at execution, after approval. An indirect use
// that created a directory before registration cannot grant ownership.
func (lease GoCacheLease) PrepareGoCache(sessionsDir, id, scratch, command string) error {
	if !referencesGoCache(command) {
		// Prepared shells can still advertise the path to a script.
		// A session that never held a lease advertises an empty value.
		if lease != nil && !lease.available(sessionsDir, id) {
			return errNoCacheLease
		}

		return nil
	}
	if sessionsDir == "" || !diskSessionID(id) || !slices.Contains(ScratchDirNames(), scratch) {
		return errors.New("invalid session or scratch directory for managed Go cache")
	}
	cacheRegistration.Lock()
	defer cacheRegistration.Unlock()
	if err := lease.registerGoCache(sessionsDir, id, scratch); err != nil {
		return fmt.Errorf("cannot use $%s: %w", GoCacheEnv, err)
	}

	return nil
}

func (lease GoCacheLease) registerGoCache(sessionsDir, id, scratch string) error {
	sessions, err := openCacheSessions(sessionsDir)
	if err != nil {
		return err
	}
	defer sessions.Close()
	if !lease.current(sessions, id, true) {
		return errNoCacheLease
	}
	record, err := readCacheRecord(sessions, id)
	if errors.Is(err, fs.ErrNotExist) {
		record = cacheRecord{Version: 1, SessionID: id}
	} else if err != nil {
		return err
	}
	parent, err := cacheParent(sessions, id, scratch, true)
	if err != nil {
		return err
	}
	defer parent.Close()
	dir, err := openDiskChild(parent, goCacheName, true)
	if errors.Is(err, fs.ErrNotExist) {
		name, stageErr := record.stage(sessions, parent, scratch)
		if stageErr != nil {
			return stageErr
		}
		if err := publishCache(int(parent.Fd()), name); err != nil {
			return fmt.Errorf("publish Go cache: %w", err)
		}
		if err := parent.Sync(); err != nil {
			return err
		}
		dir, err = openDiskChild(parent, goCacheName, true)
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !privateCacheFile(info) {
		return fs.ErrPermission
	}
	if !record.matches(dir, scratch, diskID(info)) {
		return errors.New("an existing directory has no matching ownership record")
	}

	return nil
}

// Publish only after the staging directory and ownership record are durable.
// Each attempt has a fresh name. An interrupted attempt stays in scratch and
// cannot block a retry or grant ownership of an existing go-build directory.
func (r *cacheRecord) stage(sessions, parent *os.File, scratch string) (string, error) {
	name := ".go-build-" + uuid.NewString()
	if err := unix.Mkdirat(int(parent.Fd()), name, 0o700); err != nil {
		return "", err
	}
	dir, err := openDiskChild(parent, name, true)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !privateCacheFile(info) {
		return "", fs.ErrPermission
	}
	if names, err := dir.Readdirnames(1); !errors.Is(err, io.EOF) || len(names) != 0 {
		return "", errors.New("new cache directory is not empty")
	}
	identity := diskID(info)
	entry := cacheDirectory{Scratch: scratch, ID: uuid.NewString(), Device: identity.device, Inode: identity.inode}
	if err := writeNewCacheFile(dir, cacheIDFile, []byte(entry.ID+"\n")); err != nil {
		return "", err
	}
	if err := dir.Sync(); err != nil {
		return "", err
	}
	// A user may have cleared an earlier directory entirely. Its identity
	// does not transfer to a replacement, even under the same name.
	r.Caches = slices.DeleteFunc(r.Caches, func(c cacheDirectory) bool { return c.Scratch == scratch })
	r.Caches = append(r.Caches, entry)
	if !r.valid(r.SessionID) {
		return "", fs.ErrInvalid
	}

	return name, saveCacheRecord(sessions, *r)
}

func privateCacheFile(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)

	return ok && stat.Uid == uint32(os.Geteuid()) && info.Mode().Perm()&0o022 == 0 &&
		(info.IsDir() || info.Mode().IsRegular() && stat.Nlink == 1)
}

// Walk only fixed components beneath the open sessions directory. Scratch
// is created by the sandbox. Never follow a link, including on resume.
func cacheParent(sessions *os.File, id, scratch string, create bool) (*os.File, error) {
	dir, err := openDiskChild(sessions, "operations", true)
	if err != nil {
		return nil, err
	}
	names := []string{id, scratch, cacheRoot}
	for i, name := range names {
		if create && i == len(names)-1 {
			err = unix.Mkdirat(int(dir.Fd()), name, 0o700)
			if err != nil && !errors.Is(err, fs.ErrExist) {
				_ = dir.Close()
				return nil, err
			}
		}
		next, err := openPrivateCacheDir(dir, name)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}

	return dir, nil
}

func openPrivateCacheDir(parent *os.File, name string) (*os.File, error) {
	dir, err := openDiskChild(parent, name, true)
	if err != nil {
		return nil, err
	}
	if info, err := dir.Stat(); err != nil || !privateCacheFile(info) {
		_ = dir.Close()

		return nil, fs.ErrPermission
	}

	return dir, nil
}

func readCacheRecord(sessions *os.File, id string) (cacheRecord, error) {
	var record cacheRecord
	f, err := openDiskChild(sessions, id+cacheRecordSuffix, false)
	if err != nil {
		return record, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return record, err
	}
	if !privateCacheFile(info) || info.Size() > 4096 {
		return record, fs.ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return record, err
	}
	if len(b) > 4096 || json.Unmarshal(b, &record, json.RejectUnknownMembers(true)) != nil ||
		!record.valid(id) {
		return record, fs.ErrInvalid
	}

	return record, nil
}

func (r cacheRecord) valid(id string) bool {
	if r.SessionID != id || r.Version != 1 || len(r.Caches) == 0 || len(r.Caches) > len(ScratchDirNames()) {
		return false
	}
	for i, entry := range r.Caches {
		key, err := uuid.Parse(entry.ID)
		if err != nil || key == uuid.Nil || key.String() != entry.ID || entry.Inode == 0 || !slices.Contains(ScratchDirNames(), entry.Scratch) {
			return false
		}
		for _, other := range r.Caches[:i] {
			if entry.ID == other.ID || entry.Scratch == other.Scratch || entry.Device == other.Device && entry.Inode == other.Inode {
				return false
			}
		}
	}

	return true
}

func writeNewCacheFile(dir *os.File, name string, data []byte) error {
	file, err := createCacheFile(dir, name)
	if err != nil {
		return err
	}
	_, err = file.Write(data)

	return errors.Join(err, file.Sync(), file.Close())
}

func saveCacheRecord(dir *os.File, record cacheRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	tmp := ".cache-record-" + uuid.NewString()
	if err := writeNewCacheFile(dir, tmp, append(data, '\n')); err != nil {
		return err
	}
	defer runtime.KeepAlive(dir)
	fd := int(dir.Fd())
	if err := unix.Renameat(fd, tmp, fd, record.SessionID+cacheRecordSuffix); err != nil {
		_ = unix.Unlinkat(fd, tmp, 0)
		return err
	}

	return dir.Sync()
}
