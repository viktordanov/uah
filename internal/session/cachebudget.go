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
	limit   int64
	caches  []CacheItem
	changed bool
}

func (out *CachePrune) apply(ctx context.Context, sessions *os.File, idx cacheIndex, policy CachePolicy, at time.Time) error {
	remaining := out.Managed
	var budget *cacheBudget
	if policy.Budget != nil {
		budget = &cacheBudget{limit: *policy.Budget, caches: out.Caches}
		if err := budget.checkComplete(); err != nil {
			return err
		}
		defer func() { budget.finish(out, remaining) }()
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
		case budget != nil && remaining <= budget.limit:
			c.Action, c.Reason = "keep", "within budget"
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

	return ctx.Err()
}

// account returns the exact reduction in the working total, including
// partial deletion when an unlink was interrupted.
func (out *CachePrune) account(c *CacheItem, remove bool) int64 {
	out.Removed += c.Removed
	if c.Reason != "" && c.Action != "interrupted" {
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

// An invalidated total cannot support an exact overage in a partial
// report. Keep counts of actions already taken and explain later skips.
func (b *cacheBudget) finish(out *CachePrune, remaining int64) {
	if !b.changed {
		out.OverBudget = max(remaining-b.limit, 0)

		return
	}
	for i := range b.caches {
		entry := &b.caches[i]
		if entry.Action == skipCache && entry.Reason == "" {
			entry.Reason = cacheChanged
		}
	}
}

// Before selecting a verified candidate, count only enough other caches
// to prove the budget is still exceeded. This includes recent, pinned or
// active trees, even if they would never be candidates themselves.
func (b *cacheBudget) confirm(ctx context.Context, sessions *os.File, idx cacheIndex, candidate *CacheItem) error {
	if b == nil {
		return nil
	}
	need := b.limit - candidate.Bytes
	for i := range b.caches {
		if need < 0 {
			return nil
		}
		other := &b.caches[i]
		if other == candidate || other.Kind != managedCache || other.Bytes == 0 || other.Action == "deleted" || other.Action == "would delete" {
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

	return nil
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
func (c *CacheItem) sameBytes(ctx context.Context, sessions *os.File, idx cacheIndex) bool {
	dir, err := openDiskChild(sessions, "operations", true)
	if err != nil {
		return false
	}
	for _, name := range []string{c.Session, c.owner.Scratch, cacheRoot, goCacheName} {
		next, err := openDiskChild(dir, name, true)
		_ = dir.Close()
		if err != nil {
			return false
		}
		dir = next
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

	return err == nil && tree.bytes == c.Bytes
}
