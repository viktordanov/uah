package session

import (
	"context"
	"fmt"
	"os"
	"time"
)

// A store lock excludes other prunes, but Go and external cleanup can
// still trim a cache. Never use vanished bytes to justify another eviction.
type cacheBudget struct {
	limit          int64
	caches         []CacheItem
	changed        bool
	previewChecked bool
}

func (out *CachePrune) apply(ctx context.Context, sessions *os.File, idx cacheIndex, policy CachePolicy, at time.Time) error {
	remaining := out.Managed
	var budget *cacheBudget
	if policy.Budget != nil {
		budget = &cacheBudget{limit: *policy.Budget, caches: out.Caches}
		if err := budget.checkComplete(); err != nil {
			return err
		}
		defer budget.markSkipped()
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
			c.Action, c.Reason = cacheKeep, cacheTooRecent
		case budget != nil && remaining <= budget.limit:
			c.Action, c.Reason = cacheKeep, "within budget"
		default:
			err := c.recheck(ctx, sessions, idx, policy.Delete, budget)

			remaining -= out.account(c, policy.Delete)
			if err != nil {
				// An interrupted removal can lose other entries to a
				// concurrent trim, even on the last candidate.
				if budget != nil {
					budget.changed = true
				}
				return fmt.Errorf("cleaning cache for %s: %w", c.Session, err)
			}
			if budget != nil && c.Reason != "" {
				// A new lease or pin alone is a safe skip. Check the
				// original bytes before considering another cache.
				if err := budget.remeasure(ctx, sessions, idx, c); err != nil {
					return err
				}
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if budget != nil {
		if err := budget.checkTotals(ctx, sessions, idx); err != nil {
			return err
		}
		out.OverBudget = max(remaining-budget.limit, 0)
	}

	return nil
}

// account returns the exact reduction in the working total, including
// partial deletion when an unlink was interrupted.
func (out *CachePrune) account(c *CacheItem, remove bool) int64 {
	out.Removed += c.Removed
	if c.Reason != "" && c.Action != cacheInterrupted {
		return 0
	}
	out.Selected += c.Bytes
	if remove {
		return c.Removed
	}

	return c.Bytes
}

func (b *cacheBudget) checkComplete() error {
	for _, c := range b.caches {
		if c.Incomplete && c.Kind != legacyCache {
			return fmt.Errorf("cannot determine cache budget: %s in %s", cacheUnmeasured, c.Path)
		}
	}

	return nil
}

// A session can reopen and repopulate a cache as soon as its family
// locks are released. Include reclaimed and initially empty caches.
func (b *cacheBudget) checkTotals(ctx context.Context, sessions *os.File, idx cacheIndex) error {
	for i := range b.caches {
		c := &b.caches[i]
		if c.Kind == managedCache {
			if err := b.remeasure(ctx, sessions, idx, c); err != nil {
				return err
			}
		}
	}

	if !idx.inventoryCurrent(ctx, sessions, b.caches) {
		b.changed = true
		if err := ctx.Err(); err != nil {
			return err
		}

		return fmt.Errorf("cannot determine cache budget: %s, rerun to measure again", cacheChanged)
	}

	return ctx.Err()
}

func (c *CacheItem) retained() bool {
	return c.Kind == managedCache && c.Action != cacheDeleted && c.Action != "would delete"
}

// Keep counts of actions already taken and explain later skips.
func (b *cacheBudget) markSkipped() {
	if !b.changed {
		return
	}
	for i := range b.caches {
		entry := &b.caches[i]
		if entry.Action == skipCache && entry.Reason == "" {
			entry.Reason = cacheChanged
		}
	}
}

// Validate the original inventory once when a preview first depends
// on other caches. apply also checks the final inventory.
func (b *cacheBudget) preview(ctx context.Context, sessions *os.File, idx cacheIndex, candidate *CacheItem) error {
	if b == nil || candidate.Bytes > b.limit || b.previewChecked {
		return nil
	}
	if err := b.checkTotals(ctx, sessions, idx); err != nil {
		return err
	}
	b.previewChecked = true

	return nil
}

// After the first payload hash, remeasure enough retained bytes to
// justify evicting this cache. Go can trim a pinned or busy cache without
// touching its root. A candidate over the limit needs no other cache.
func (b *cacheBudget) confirm(ctx context.Context, sessions *os.File, idx cacheIndex, candidate *CacheItem) error {
	if b == nil {
		return nil
	}
	need := b.limit - candidate.Bytes
	for i := range b.caches {
		if err := ctx.Err(); err != nil {
			return err
		}
		if need < 0 {
			break
		}
		other := &b.caches[i]
		if other == candidate || !other.retained() || other.Bytes == 0 {
			continue
		}
		if err := b.remeasure(ctx, sessions, idx, other); err != nil {
			return err
		}
		need -= other.Bytes
	}
	if need >= 0 {
		b.changed = true
		return fmt.Errorf("cannot determine cache budget: %s, rerun to measure again", cacheChanged)
	}

	// A later payload in another bucket can disappear while hashing
	// the first one, without changing its parent or the root stamp.
	// Verify the selected cache last, even if it alone exceeded the limit.
	return b.remeasure(ctx, sessions, idx, candidate)
}

func (b *cacheBudget) remeasure(ctx context.Context, sessions *os.File, idx cacheIndex, c *CacheItem) error {
	if c.sameBytes(ctx, sessions, idx) {
		return nil
	}
	b.changed = true
	if err := ctx.Err(); err != nil {
		return err
	}

	return fmt.Errorf("cannot determine cache budget: %s in %s, rerun to measure again", cacheChanged, c.Path)
}

// Read-only verification has the same scope as discovery, including
// protected directories. Only recheck can grant permission to delete.
func openMeasuredCache(sessions *os.File, id, scratch string) (*os.File, error) {
	dir, err := openDiskChild(sessions, "operations", true)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{id, scratch, cacheRoot, goCacheName} {
		next, err := openDiskChild(dir, name, true)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}

	return dir, nil
}

func (c *CacheItem) sameBytes(ctx context.Context, sessions *os.File, idx cacheIndex) bool {
	dir, err := openMeasuredCache(sessions, c.Session, c.owner.Scratch)
	if err != nil {
		return false
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return false
	}
	owner, ok, err := idx.registered(sessions, dir, c.Session, c.owner.Scratch, diskID(info))
	if err != nil || !ok || owner != c.owner {
		return false
	}
	tree, err := inspectCache(ctx, dir, c.owner.Device, false)

	// A preview leaves all bytes on disk. A completed deletion leaves none.
	return err == nil && tree.bytes == c.Bytes-c.Removed
}
