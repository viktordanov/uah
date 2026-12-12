package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// CachePolicy is explicit per invocation. A budget limits payload bytes
// across managed caches, independently of the runner's max_disk limit.
type CachePolicy struct {
	OlderThan time.Duration
	Budget    *int64
	Delete    bool
}

// CachePrune reports apparent file lengths. Directories, safety markers
// and Go's README and trim timestamp stay, even in a reclaimed cache.
type CachePrune struct {
	DryRun     bool        `json:"dry_run"`
	Budget     *int64      `json:"budget_bytes,omitempty"`
	Managed    int64       `json:"managed_bytes"`
	Selected   int64       `json:"selected_bytes"`
	Removed    int64       `json:"removed_bytes"`
	OverBudget int64       `json:"over_budget_bytes,omitempty"`
	Caches     []CacheItem `json:"caches"`
}

// CacheItem identifies one exact scratch directory under sessions/.
type CacheItem struct {
	Session  string    `json:"session_id"`
	Path     string    `json:"path"`
	Kind     string    `json:"kind"`
	LastUsed time.Time `json:"last_used,omitzero"`
	Bytes    int64     `json:"bytes"`
	Action   string    `json:"action"`
	Reason   string    `json:"reason,omitempty"`
	Removed  int64     `json:"removed_bytes"`
	snapshot cacheSnapshot
	owner    cacheDirectory
	lease    time.Time
}

const (
	skipCache       = "skip"
	managedCache    = "managed"
	cacheUnverified = "ownership could not be verified"
	cacheChanged    = "cache or activity changed during the scan"
	cacheUnmeasured = "could not measure all cache payloads"
)

// PruneCaches previews by default. It takes no writable index or metadata
// handles. Reopening or using the cache after discovery invalidates the plan.
func PruneCaches(ctx context.Context, stateDir string, policy CachePolicy) (CachePrune, error) {
	out := CachePrune{DryRun: !policy.Delete, Budget: policy.Budget, Caches: []CacheItem{}}
	if stateDir == "" || policy.OlderThan < 0 || policy.Budget == nil && policy.OlderThan == 0 || policy.Budget != nil && *policy.Budget < 0 {
		return out, errors.New("cache cleanup needs a state directory and a positive age or a nonnegative budget")
	}
	at := time.Now()
	sessions, err := openPruneSessions(stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("open cache records: %w", err)
	}
	defer sessions.Close()
	index, err := indexCaches(ctx, sessions)
	if err != nil {
		return out, fmt.Errorf("index cache owners: %w", err)
	}
	if err := out.discover(ctx, sessions, index); err != nil {
		return out, fmt.Errorf("inspect session caches: %w", err)
	}
	slices.SortFunc(out.Caches, func(a, b CacheItem) int {
		return cmp.Or(a.LastUsed.Compare(b.LastUsed), strings.Compare(a.Path, b.Path))
	})

	err = out.apply(ctx, sessions, index, policy, at)

	return out, err
}

// Do not clean a symlink followed by ".." into a different session
// store. Compare the supplied directory with the one opened by name.
func openPruneSessions(stateDir string) (*os.File, error) {
	want, err := os.Lstat(stateDir)
	if err != nil {
		return nil, err
	}
	path, err := filepath.Abs(stateDir)
	if err != nil {
		return nil, err
	}
	got, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !want.IsDir() || !os.SameFile(want, got) {
		return nil, errors.New("state directory is a link or changes when the path is cleaned")
	}

	return openCacheSessions(filepath.Join(path, "sessions"))
}

func (out *CachePrune) discover(ctx context.Context, sessions *os.File, index cacheIndex) error {
	operations, err := openDiskChild(sessions, "operations", true)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer operations.Close()
	names, err := operations.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, id := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !diskSessionID(id) {
			continue
		}
		op, err := openDiskChild(operations, id, true)
		if err != nil {
			out.unreadable(sessions, id, "", err)
			continue
		}
		for _, scratch := range ScratchDirNames() {
			temp, err := openDiskChild(op, scratch, true)
			if err != nil {
				out.unreadable(sessions, id, scratch, err)
				continue
			}
			out.collect(ctx, sessions, index, id, temp, scratch)
			_ = temp.Close()
		}
		_ = op.Close()
	}

	return ctx.Err()
}

func (out *CachePrune) collect(ctx context.Context, sessions *os.File, index cacheIndex, id string, temp *os.File, scratch string) {
	rel := filepath.Join("sessions", "operations", id, scratch)
	if legacy, err := openDiskChild(temp, goCacheName, true); err == nil {
		w := diskWalker{}
		size, latest, _ := w.measureDir(ctx, legacy, time.Time{})
		_ = legacy.Close()
		out.Caches = append(out.Caches, CacheItem{
			Session: id, Path: filepath.Join(rel, goCacheName), Kind: "legacy",
			LastUsed: latest, Bytes: size, Action: skipCache, Reason: "legacy cache, inspect manually",
		})
	}
	item := CacheItem{Session: id, Path: filepath.Join(rel, cacheRoot, goCacheName), Kind: "unmanaged", Action: skipCache, Reason: cacheUnverified}
	root, err := openDiskChild(temp, cacheRoot, true)
	if err == nil {
		defer root.Close()
		var dir *os.File
		dir, err = openDiskChild(root, goCacheName, true)
		if err == nil {
			defer dir.Close()
			item.inspect(ctx, sessions, dir, index, scratch)
			out.Managed += item.Bytes
		}
	}
	if !errors.Is(err, fs.ErrNotExist) && !out.unreadable(sessions, id, scratch, err) {
		out.Caches = append(out.Caches, item)
	}
}

// An inaccessible registered path may hide payloads. Missing paths, links
// and non-directories have no cache tree here that we could safely count.
func (out *CachePrune) unreadable(sessions *os.File, id, scratch string, err error) bool {
	if err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP) {
		return false
	}
	record, err := readCacheRecord(sessions, id)
	if err != nil {
		return false
	}
	before := len(out.Caches)
	for _, entry := range record.Caches {
		if scratch == "" || entry.Scratch == scratch {
			out.Caches = append(out.Caches, CacheItem{
				Session: id, Path: filepath.Join("sessions", "operations", id, entry.Scratch, cacheRoot, goCacheName),
				Kind: "unmanaged", Action: skipCache, Reason: cacheUnmeasured,
			})
		}
	}

	return len(out.Caches) != before
}

func (idx cacheIndex) owner(sessions, dir *os.File, id, scratch string) (cacheDirectory, bool) {
	info, err := dir.Stat()
	if err != nil || !privateCacheFile(info) {
		return cacheDirectory{}, false
	}

	return idx.registered(sessions, dir, id, scratch, diskID(info))
}

// Matching registration allows read-only accounting. Deletion also requires
// a private root, checked again by owner on each pass through the path.
func (idx cacheIndex) registered(sessions, dir *os.File, id, scratch string, identity diskIdentity) (cacheDirectory, bool) {
	record, err := readCacheRecord(sessions, id)
	if err != nil || idx.dirs[identity] != 1 || !record.matches(dir, scratch, identity) {
		return cacheDirectory{}, false
	}
	for _, e := range record.Caches {
		if e.Scratch == scratch && idx.ids[e.ID] == 1 {
			return e, true
		}
	}

	return cacheDirectory{}, false
}

func (c *CacheItem) inspect(ctx context.Context, sessions, dir *os.File, idx cacheIndex, scratch string) {
	info, err := dir.Stat()
	if err != nil {
		c.Reason = cacheUnmeasured
		return
	}
	owner, ok := idx.registered(sessions, dir, c.Session, scratch, diskID(info))
	if !ok {
		return
	}
	c.owner, c.Kind = owner, managedCache
	tree, err := inspectCache(ctx, dir, owner.Device, false)
	c.snapshot, c.Bytes, c.LastUsed = tree.cacheSnapshot, tree.bytes, tree.newest
	if err != nil {
		c.Reason = cacheUnmeasured
		return
	}
	locks, reason := idx.lockFamily(sessions, c.Session)
	defer locks.close()
	c.lease = locks.lease
	if locks.last.After(c.LastUsed) {
		c.LastUsed = locks.last
	}
	c.Reason = cmp.Or(reason, tree.reason)
	if c.Reason == "" && tree.files == 0 {
		c.Reason = "no build outputs"
	}
}

func (out *CachePrune) apply(ctx context.Context, sessions *os.File, idx cacheIndex, policy CachePolicy, at time.Time) error {
	remaining := out.Managed
	if policy.Budget != nil {
		for _, c := range out.Caches {
			if c.Reason == cacheUnmeasured {
				return fmt.Errorf("cannot determine cache budget: %s in %s", cacheUnmeasured, c.Path)
			}
		}
		defer func() { out.OverBudget = max(remaining-*policy.Budget, 0) }()
	}
	for i := range out.Caches {
		if err := ctx.Err(); err != nil {
			return err
		}
		c := &out.Caches[i]
		switch {
		case c.Reason != "":
			continue
		case policy.OlderThan > 0 && !c.LastUsed.Before(at.Add(-policy.OlderThan)):
			c.Action, c.Reason = "keep", "too recent"
		case policy.Budget != nil && remaining <= *policy.Budget:
			c.Action, c.Reason = "keep", "within budget"
		default:
			err := c.recheck(ctx, sessions, idx, policy.Delete)
			out.Removed += c.Removed
			if c.Reason == "" || c.Action == "interrupted" {
				out.Selected += c.Bytes
				if policy.Delete {
					remaining -= c.Removed
				} else {
					remaining -= c.Bytes
				}
			}
			if err != nil {
				return fmt.Errorf("cleaning cache for %s: %w", c.Session, err)
			}
		}
	}

	return ctx.Err()
}

func (c *CacheItem) recheck(ctx context.Context, sessions *os.File, idx cacheIndex, remove bool) error {
	locks, reason := idx.lockFamily(sessions, c.Session)
	defer locks.close()
	c.Reason = cmp.Or(reason, cacheChanged)
	if reason != "" || locks.last.After(c.LastUsed) || !locks.lease.Equal(c.lease) {
		return nil
	}
	parent, err := cacheParent(sessions, c.Session, c.owner.Scratch, false)
	if err != nil {
		return nil
	}
	defer parent.Close()
	dir, err := openDiskChild(parent, goCacheName, true)
	if err != nil {
		return nil
	}
	defer dir.Close()
	if owner, ok := idx.owner(sessions, dir, c.Session, c.owner.Scratch); !ok || owner != c.owner {
		return nil
	}
	tree, err := inspectCache(ctx, dir, c.owner.Device, true)
	if err != nil {
		return ctx.Err()
	}
	if tree.reason != "" {
		c.Reason = tree.reason
		return nil
	}
	if c.snapshot != tree.cacheSnapshot || !tree.intact(dir) || !c.stillOwned(sessions.Name(), idx, locks.files) {
		return nil
	}
	c.Action, c.Reason = "would delete", ""
	if remove {
		// All family locks stay held. Only the owner's two lock names and
		// the fixed ownership path need rechecking for every entry.
		c.Removed, err = tree.remove(ctx, dir, func() bool {
			return c.stillOwned(sessions.Name(), idx, locks.owner)
		})
		c.Action = "deleted"
		if err != nil {
			c.Action, c.Reason = "interrupted", "rerun to inspect the remaining cache entries"
		}
	}

	return err
}

// Large cache hashes can take seconds. Walk the entire path from the
// state directory again so renames of any ancestor also invalidate the plan.
func (c *CacheItem) stillOwned(sessionsDir string, idx cacheIndex, locks []*os.File) bool {
	sessions, err := openCacheSessions(sessionsDir)
	if err != nil {
		return false
	}
	defer sessions.Close()
	if !idx.locksCurrent(sessions, locks) {
		return false
	}
	parent, err := cacheParent(sessions, c.Session, c.owner.Scratch, false)
	if err != nil {
		return false
	}
	defer parent.Close()
	dir, err := openDiskChild(parent, goCacheName, true)
	if err != nil {
		return false
	}
	defer dir.Close()
	owner, ok := idx.owner(sessions, dir, c.Session, c.owner.Scratch)

	return ok && owner == c.owner
}
