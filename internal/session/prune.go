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

// AttemptedDeletion reports whether cleanup reached removal for any cache.
// An interruption can follow a successful unlink of a zero-byte entry.
func (p CachePrune) AttemptedDeletion() bool {
	return slices.ContainsFunc(p.Caches, func(c CacheItem) bool {
		return c.Action == cacheDeleted || c.Action == cacheInterrupted
	})
}

// CacheItem identifies one exact scratch directory under sessions/.
// Incomplete marks a lower bound on Bytes with no reliable LastUsed.
type CacheItem struct {
	Session    string    `json:"session_id"`
	Path       string    `json:"path"`
	Kind       string    `json:"kind"`
	LastUsed   time.Time `json:"last_used,omitzero"`
	Bytes      int64     `json:"bytes"`
	Incomplete bool      `json:"incomplete,omitempty"`
	Action     string    `json:"action"`
	Reason     string    `json:"reason,omitempty"`
	Removed    int64     `json:"removed_bytes"`
	snapshot   cacheSnapshot
	owner      cacheDirectory
	lease      time.Time
}

const (
	skipCache        = "skip"
	cacheDeleted     = "deleted"
	cacheKeep        = "keep"
	cacheTooRecent   = "too recent"
	cacheInterrupted = "interrupted"
	managedCache     = "managed"
	unmanagedCache   = "unmanaged"
	legacyCache      = "legacy"
	cacheUnverified  = "ownership could not be verified"
	cacheChanged     = "cache or activity changed during the scan"
	cacheUnmeasured  = "could not measure all cache payloads"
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
	if err := lockCachePrune(sessions); err != nil {
		_ = sessions.Close()
		return out, fmt.Errorf("lock cache store: %w", err)
	}
	defer closeCacheLock(sessions)
	index, err := indexCaches(ctx, sessions)
	if err != nil {
		if policy.Budget != nil {
			return out, fmt.Errorf("cannot determine cache budget: %w", err)
		}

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
	out.collectLegacy(ctx, id, temp, rel)
	item := CacheItem{Session: id, Path: filepath.Join(rel, cacheRoot, goCacheName), Kind: unmanagedCache, Action: skipCache, Reason: cacheUnverified}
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

func (out *CachePrune) collectLegacy(ctx context.Context, id string, temp *os.File, rel string) {
	dir, err := openDiskChild(temp, goCacheName, true)
	if absentCachePath(err) {
		return
	}
	item := CacheItem{
		Session: id, Path: filepath.Join(rel, goCacheName), Kind: legacyCache,
		Action: skipCache, Reason: "legacy cache, inspect manually",
	}
	if err == nil {
		defer dir.Close()
		w := diskWalker{}
		item.Bytes, item.LastUsed, err = w.measureDir(ctx, dir, time.Time{})
	}
	if err != nil {
		item.markIncomplete()
	}
	out.Caches = append(out.Caches, item)
}

func (c *CacheItem) markIncomplete() {
	c.Incomplete, c.LastUsed, c.Reason = true, time.Time{}, cacheUnmeasured
	if c.Kind == legacyCache {
		c.Reason = "legacy cache, incomplete byte count"
	}
}

// An inaccessible registered path may hide payloads. Missing paths, links
// and non-directories have no cache tree here that we could safely count.
func (out *CachePrune) unreadable(sessions *os.File, id, scratch string, err error) bool {
	if err == nil || absentCachePath(err) {
		return false
	}
	record, err := readCacheRecord(sessions, id)
	if absentCachePath(err) || errors.Is(err, fs.ErrInvalid) {
		return false // no valid registration
	}
	if err != nil {
		// Neither the tree nor its record could be read. An inaccessible
		// session directory can hide either scratch path, so name only
		// the part we actually know.
		path := filepath.Join("sessions", "operations", id)
		if scratch != "" {
			path = filepath.Join(path, scratch, cacheRoot, goCacheName)
		}
		out.Caches = append(out.Caches, CacheItem{
			Session: id, Path: path, Kind: unmanagedCache, Action: skipCache,
			Reason: cacheUnmeasured, Incomplete: true,
		})

		return true
	}
	before := len(out.Caches)
	for _, entry := range record.Caches {
		if scratch == "" || entry.Scratch == scratch {
			out.Caches = append(out.Caches, CacheItem{
				Session: id, Path: filepath.Join("sessions", "operations", id, entry.Scratch, cacheRoot, goCacheName),
				Kind: unmanagedCache, Action: skipCache, Reason: cacheUnmeasured, Incomplete: true,
			})
		}
	}

	return len(out.Caches) != before
}

func (c *CacheItem) inspect(ctx context.Context, sessions, dir *os.File, idx cacheIndex, scratch string) {
	info, err := dir.Stat()
	if err != nil {
		c.markIncomplete()
		return
	}
	owner, ok, err := idx.registered(sessions, dir, c.Session, scratch, diskID(info))
	if err != nil {
		c.markIncomplete()
		return
	}
	if !ok {
		return
	}
	c.owner, c.Kind = owner, managedCache
	tree, err := inspectCache(ctx, dir, owner.Device, false)
	c.snapshot, c.Bytes, c.LastUsed = tree.cacheSnapshot, tree.bytes, tree.newest
	if err != nil {
		c.markIncomplete()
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

func (c *CacheItem) recheck(ctx context.Context, sessions *os.File, idx cacheIndex, remove bool, budget *cacheBudget) error {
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
	if c.snapshot != tree.cacheSnapshot {
		return nil
	}
	if !remove {
		if err := budget.preview(ctx, sessions, idx, c); err != nil {
			return err
		}
	}
	// Arm the watch before the initial full ownership check, outside the
	// interval between the last budget confirmation and the first unlink.
	locks.mayWatch = remove && len(tree.targets) > 1
	stillOwned := func() bool {
		return c.stillOwned(ctx, sessions.Name(), idx, &locks)
	}
	if !stillOwned() || !tree.pathsCurrent(ctx, dir) {
		return ctx.Err()
	}
	c.Action, c.Reason = "would delete", ""
	if !remove {
		return nil
	}

	return c.remove(ctx, dir, &tree, stillOwned, func() error {
		return budget.confirm(ctx, sessions, idx, c)
	})
}

// Authorization runs after each payload's final hash. Confirm the
// budget once, before the first unlink, then recheck ownership even if
// a slow scan of retained bytes gave another process time to make changes.
func (c *CacheItem) remove(ctx context.Context, dir *os.File, tree *cacheTree, stillOwned func() bool, confirm func() error) error {
	var budgetErr error
	removed, err := tree.remove(ctx, dir, func() bool {
		if confirm != nil {
			budgetErr = confirm()
			confirm = nil
		}

		return budgetErr == nil && stillOwned()
	})
	if budgetErr != nil {
		// No unlink was authorized. Keep earlier evictions in the report
		// without counting this cache as selected or interrupted.
		c.Action, c.Reason = skipCache, cacheChanged

		return budgetErr
	}
	c.Removed, c.Action = removed, cacheDeleted
	if err != nil {
		c.Action, c.Reason = cacheInterrupted, "rerun to inspect the remaining cache entries"
	}

	return err
}

// Large cache hashes can take seconds. Walk the entire path from the
// state directory again so renames of any ancestor also invalidate the plan.
func (c *CacheItem) stillOwned(ctx context.Context, sessionsDir string, idx cacheIndex, locks *cacheLocks) bool {
	sessions, err := openCacheSessions(sessionsDir)
	if err != nil {
		return false
	}
	defer sessions.Close()
	if !idx.locksCurrent(ctx, sessions, c.Session, locks) {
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
