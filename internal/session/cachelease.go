package session

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// A run's .lock covers only the run. The shared cache lease stays open
// between turns and through shutdown of background shells. A prune holds
// both locks exclusively. A separate inode keeps an ownership-record
// update from changing which lock a second process sees.
const cacheLeaseSuffix = ".cache-use"

var errCacheBusy = errors.New("session cache cleanup in progress")

type cacheUse []cacheLease

type cacheLease struct {
	file    *os.File
	touch   bool
	created fs.FileInfo
}

// Ordinary sessions also work without writable state. Missing or unsafe
// leases never authorize cache creation or reclamation.
func beginCacheUse(sessionsDir, id, parent string) (cacheUse, error) {
	if sessionsDir == "" || !diskSessionID(id) {
		return nil, nil
	}
	dir, writable := leaseDirectory(sessionsDir)
	if dir == nil {
		return nil, nil
	}
	var use cacheUse
	var guardStore bool
	for _, sid := range []string{parent, id} {
		if !diskSessionID(sid) {
			continue
		}
		create := writable && (sid == id || cacheParentPresent(dir, sid))
		lease, err := sharedLease(dir, sid, create)
		if errors.Is(err, errCacheBusy) {
			use.close()
			_ = dir.Close()
			return nil, err
		}
		if err != nil && !writable && (sid == id || cacheParentPresent(dir, sid)) {
			guardStore = true
		}
		if err == nil {
			if lease.touch {
				touchLease(lease.file)
			}
			use = append(use, lease)
		}
	}

	if !guardStore {
		_ = dir.Close()
		return use, nil
	}
	// A legacy session opened through an alias has no lifetime lease
	// and cannot create one. Hold the same directory a prune needs,
	// shared and read-only, until this session shuts down.
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		_ = dir.Close()
		use.close()
		return nil, errCacheBusy
	}

	return append(use, cacheLease{file: dir}), nil
}

// An imported child can name a parent that was never stored here. Hold
// an existing parent lease even in that case, but don't create a session
// row from the child's reference alone. Old transcripts may lack sidecars.
func cacheParentPresent(dir *os.File, id string) bool {
	for _, suffix := range []string{sidecarSuffix, sessionFileSuffix} {
		stamp, err := childStamp(dir, id+suffix)
		if err == nil && stamp.mode&unix.S_IFMT == unix.S_IFREG && stamp.links == 1 {
			return true
		}
	}

	return false
}

// A session may resume through a symlink to the state or sessions
// directory. Protect an existing lease from a prune using the real path,
// but never create or touch anything through the alias.
func leaseDirectory(sessionsDir string) (*os.File, bool) {
	dir, err := openCacheSessions(sessionsDir)
	if errors.Is(err, fs.ErrNotExist) && os.MkdirAll(sessionsDir, 0o700) == nil {
		dir, err = openCacheSessions(sessionsDir)
	}
	if err == nil {
		return dir, true
	}
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
		dir, _ = os.OpenFile(sessionsDir, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	}

	return dir, false
}

// GoCacheLease identifies the lease held until the session closes.
// Missing leases stay disabled even if the file later becomes accessible.
type GoCacheLease func() (fs.FileInfo, error)

func (use cacheUse) managed(id string) GoCacheLease {
	for _, lease := range use {
		if lease.touch && filepath.Base(lease.file.Name()) == id+cacheLeaseSuffix {
			return lease.file.Stat
		}
	}

	return nil
}

// A lease on a renamed file cannot exclude cleanup through its replacement.
func (lease GoCacheLease) current(sessions *os.File, id string, touch bool) bool {
	if lease == nil || !diskSessionID(id) {
		return false
	}
	held, err := lease()
	if err != nil || held.Size() != 0 || !privateFile(held) {
		return false
	}
	file, err := openDiskChild(sessions, id+cacheLeaseSuffix, false)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()

	if err != nil || !os.SameFile(held, info) {
		return false
	}
	if touch {
		touchLease(file)
	}

	return true
}

func (use cacheUse) close() {
	for _, lease := range use {
		if lease.touch {
			touchLease(lease.file)
		}
		closeLocked(lease.file)
	}
}

func touchLease(file *os.File) {
	now := unix.NsecToTimeval(time.Now().UnixNano())
	_ = unix.Futimes(int(file.Fd()), []unix.Timeval{now, now})
	runtime.KeepAlive(file)
}

func sharedLease(sessions *os.File, id string, create bool) (cacheLease, error) {
	var lease cacheLease
	var created bool
	name := id + cacheLeaseSuffix
	file, err := openDiskChild(sessions, name, false)
	if create && errors.Is(err, fs.ErrNotExist) {
		file, err = createPrivateFile(sessions, name)
		created = err == nil
		if errors.Is(err, fs.ErrExist) {
			file, err = openDiskChild(sessions, name, false)
		}
	}
	if err != nil {
		return lease, err
	}
	info, err := file.Stat()
	if err != nil || info.Size() != 0 || !privateFile(info) {
		_ = file.Close()
		return lease, fs.ErrInvalid
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return lease, errCacheBusy
		}

		return lease, err
	}

	if created {
		lease.created = info
	}
	lease.file, lease.touch = file, create

	return lease, nil
}

func (use cacheUse) newChildLease(id string, opts *Options) fs.FileInfo {
	if opts.Source != SourceSubagent || opts.Resumed || opts.Parent == "" || opts.Parent == id {
		return nil
	}
	for _, lease := range use {
		if filepath.Base(lease.file.Name()) == id+cacheLeaseSuffix {
			return lease.created
		}
	}

	return nil
}

// DiscardSubagentLease waits for shutdown and removes only a new child's
// own, still unused lease. A resumed or shared lease stays in place.
func (s *Session) DiscardSubagentLease() {
	if s.createdLease == nil || s.Close() != nil {
		return
	}
	dir, err := openCacheSessions(s.sessionsDir)
	if err != nil {
		return
	}
	defer dir.Close()
	name := s.id + cacheLeaseSuffix
	file, err := openDiskChild(dir, name, false)
	if err != nil {
		return
	}
	defer file.Close()
	if unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return
	}
	info, err := file.Stat()
	if err != nil || !os.SameFile(info, s.createdLease) || !privateFile(info) || info.Size() != 0 {
		return
	}
	if !(cachePayload{info: info}).namedAt(dir, name) {
		return
	}
	_ = unix.Unlinkat(int(dir.Fd()), name, 0)
	runtime.KeepAlive(dir)
}

func openCacheSessions(sessionsDir string) (*os.File, error) {
	root, err := os.OpenFile(filepath.Dir(sessionsDir), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	return openDiskChild(root, filepath.Base(sessionsDir), true)
}
