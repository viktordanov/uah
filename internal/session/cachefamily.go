package session

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Cache cleanup needs a complete family graph. The size limit for the
// read-only disk report must never turn a valid child into a new root.
type cacheSidecar struct {
	name   string // basename for descriptor-relative checks before each unlink
	stamp  cacheRecordStamp
	parent string
	child  bool
	last   time.Time
}

// Match ReadSidecar's JSON names, including case aliases. Reject duplicate
// metadata even if the second name uses a different spelling. Unknown keys
// need no tracking, so a large queue or map cannot grow decoder state.
type cacheField struct {
	text diskText
	seen bool
}

func (f *cacheField) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if f.seen {
		return fs.ErrInvalid
	}
	f.seen = true

	return f.text.UnmarshalJSONFrom(dec)
}

func readCacheSidecar(ctx context.Context, sessions *os.File, name string, buf []byte) (cacheSidecar, error) {
	file, err := openDiskChild(sessions, name, false)
	if err != nil {
		return cacheSidecar{}, err
	}
	defer file.Close()
	stamp, err := fileStamp(file)
	if err != nil {
		return cacheSidecar{}, err
	}
	info, err := file.Stat()
	if err != nil || !privateCacheFile(info) {
		return cacheSidecar{}, fs.ErrInvalid
	}
	src := io.NewSectionReader(file, 0, stamp.size)
	r := diskLineReader{ctx: ctx, src: src, remaining: src.Size(), buf: buf, document: true}
	var fields *struct {
		Parent, Source, Created cacheField
		LastActivity            cacheField `json:"last_activity"`
	}
	err = jsonv2.UnmarshalRead(&r, &fields, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false))
	if r.failure != nil {
		return cacheSidecar{}, r.failure
	}
	// Do not echo decoder errors containing queued messages.
	if err != nil || fields == nil {
		return cacheSidecar{}, fs.ErrInvalid
	}
	sc := cacheSidecar{name: name, stamp: stamp, parent: string(fields.Parent.text), child: fields.Source.text == SourceSubagent}
	// A parent must fit in one filename. In particular it must never
	// be the clipped prefix of a large string.
	if sc.parent != "" && (!diskSessionID(sc.parent) || utf8.RuneCountInString(sc.parent) > 255) {
		return cacheSidecar{}, fs.ErrInvalid
	}
	for _, field := range []cacheField{fields.Created, fields.LastActivity} {
		if !field.seen {
			continue
		}
		when, err := time.Parse(time.RFC3339Nano, string(field.text))
		if err != nil || len(field.text) > 255 {
			return cacheSidecar{}, fs.ErrInvalid
		}
		if when.After(sc.last) {
			sc.last = when
		}
	}
	now, err := recordStamp(sessions, name)
	if err != nil || now != stamp {
		return cacheSidecar{}, errors.New("sidecar changed while reading, retry")
	}

	return sc, nil
}

// An imported child can outlive its parent. Without a known root we
// cannot delete its cache, nor know which other family a busy descendant
// protects. Include these branches' existing locks when checking a rooted
// family. Idle orphans must not disable cleanup of independent sessions.
func (idx cacheIndex) orphaned(names []string) []string {
	var orphans []string
	seen := make(map[string]bool, len(idx.sidecars))
	for id := range idx.sidecars {
		if seen[id] {
			continue
		}
		family := idx.family(id)
		rooted := false
		for _, sid := range family {
			seen[sid] = true
			sc, ok := idx.sidecars[sid]
			if ok && sc.parent == "" && !sc.child && !strings.HasPrefix(sid, SubagentIDPrefix) {
				rooted = true
			}
		}
		if !rooted {
			orphans = append(orphans, family...)
		}
	}
	// A subagent can still hold its lease or runner lock after its
	// last sidecar disappears. Keep it guarded even with no descendants.
	for _, name := range names {
		if !strings.HasPrefix(name, SubagentIDPrefix) {
			continue
		}
		for _, suffix := range cacheLockSuffixes() {
			if id, ok := strings.CutSuffix(name, suffix); ok && !seen[id] && diskSessionID(id) {
				seen[id] = true
				orphans = append(orphans, id)
			}
		}
	}
	slices.Sort(orphans)

	return orphans
}

func (idx cacheIndex) sidecarCurrent(sessions *os.File, id string) bool {
	before, known := idx.sidecars[id]
	now, err := recordStamp(sessions, id+sidecarSuffix)
	if !known {
		return errors.Is(err, fs.ErrNotExist)
	}

	return err == nil && now == before.stamp
}

func (idx cacheIndex) sidecarsCurrent(ctx context.Context, sessions *os.File) bool {
	for _, sc := range idx.sidecars {
		if ctx.Err() != nil {
			return false
		}
		now, err := recordStamp(sessions, sc.name)
		if err != nil || now != sc.stamp {
			return false
		}
	}

	return true
}
