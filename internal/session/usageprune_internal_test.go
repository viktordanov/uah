package session

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/harness"
)

const usageSummary = `{"v":1,"run_id":"job","session_id":"example","status":"ok"}`

func usageFixture(t *testing.T) (state, history, events string) {
	t.Helper()
	state = t.TempDir()
	f := cacheSession(t, state, "example", "", 24*time.Hour)
	history = filepath.Join(f.sessions, f.id+sessionFileSuffix)
	dir := filepath.Join(state, "runs", "job")
	cacheWrite(t, history, usageHistory(usageExtras))
	cacheWrite(t, filepath.Join(dir, harness.SummaryFile), usageSummary)
	cacheWrite(t, filepath.Join(dir, harness.RequestFile), `{"session_id":"example"}`)
	events = filepath.Join(dir, harness.EventsFile)
	cacheWrite(t, events, usageEvent(usageExtras))

	return state, history, events
}

func checkUsageFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, want, string(got))
	require.NoFileExists(t, usageStageName(path))
}

func TestUsagePruneRequiresIdleFamily(t *testing.T) {
	t.Parallel()
	state, history, events := usageFixture(t)
	child := cacheSession(t, state, "subagent-child", "example", time.Hour)
	cacheWrite(t, filepath.Join(child.sessions, child.id+sessionFileSuffix), strings.Replace(usageHeader, "example", child.id, 1))
	kept := func() {
		t.Helper()
		for _, apply := range []bool{false, true} {
			r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: apply})
			require.NoError(t, err)
			require.Zero(t, r.Selected)
			require.Zero(t, r.Removed)
			require.NotEmpty(t, r.Logs)
			checkUsageFile(t, history, usageHistory(usageExtras))
			checkUsageFile(t, events, usageEvent(usageExtras))
		}
	}
	for _, id := range []string{"example", child.id} {
		unlock, err := harness.LockSession(state, id)
		require.NoError(t, err)
		kept()
		unlock()
		use, err := beginCacheUse(child.sessions, id, "")
		require.NoError(t, err)
		kept()
		use.close()
	}
	// Sessions from before cache leases still have the runner lock.
	lease := filepath.Join(child.sessions, "example"+cacheLeaseSuffix)
	require.NoError(t, os.Remove(lease))
	r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: true})
	require.NoError(t, err)
	require.Equal(t, int64(2*len(usageExtras)), r.Removed)
	require.NoFileExists(t, lease)
}

func TestUsagePruneRefusesUnsafeHistory(t *testing.T) {
	t.Parallel()
	valid := usageHistory(usageExtras)
	for label, modify := range map[string]func(*testing.T, string){
		"wrong version": func(t *testing.T, p string) {
			cacheWrite(t, p, strings.Replace(valid, `"Version":2`, `"Version":3`, 1))
		},
		"other owner": func(t *testing.T, p string) { cacheWrite(t, p, strings.Replace(valid, "example", "wrong", 1)) },
		"gap": func(t *testing.T, p string) {
			cacheWrite(t, p, strings.Replace(valid, `"Sequence":1`, `"Sequence":7`, 1))
		},
		"no commit newline": func(t *testing.T, p string) { cacheWrite(t, p, strings.TrimSuffix(valid, "\n")) },
		"partial tail":      func(t *testing.T, p string) { cacheWrite(t, p, valid+`{"type":"item"`) },
		"unknown record":    func(t *testing.T, p string) { cacheWrite(t, p, valid+`{"type":"future","secret":"sensitive"}`+"\n") },
		"hard link":         func(t *testing.T, p string) { require.NoError(t, os.Link(p, p+".link")) },
		"symbolic link": func(t *testing.T, p string) {
			require.NoError(t, os.Rename(p, p+".original"))
			require.NoError(t, os.Symlink(p+".original", p))
		},
		"writable by others": func(t *testing.T, p string) { require.NoError(t, os.Chmod(p, 0666)) },
		"missing lock": func(t *testing.T, p string) {
			require.NoError(t, os.Remove(filepath.Join(filepath.Dir(p), "example.lock")))
		},
		"missing metadata": func(t *testing.T, p string) {
			require.NoError(t, os.Remove(filepath.Join(filepath.Dir(p), "example"+sidecarSuffix)))
		},
	} {
		t.Run(label, func(t *testing.T) {
			state, history, events := usageFixture(t)
			modify(t, history)
			before, err := os.ReadFile(history)
			require.NoError(t, err)
			r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: true})
			require.NoError(t, err)
			require.Zero(t, r.Selected)
			require.Zero(t, r.Removed)
			require.NotContains(t, fmt.Sprint(r), "sensitive")
			checkUsageFile(t, history, string(before))
			checkUsageFile(t, events, usageEvent(usageExtras))
		})
	}
}

func TestUsagePruneRunOwnership(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, file, contents string }{
		{"running", harness.SummaryFile, strings.Replace(usageSummary, "ok", "running", 1)},
		{"future", harness.SummaryFile, strings.Replace(usageSummary, `"v":1`, `"v":2`, 1)},
		{"moved", harness.SummaryFile, strings.Replace(usageSummary, "job", "other", 1)},
		{"unlinked", harness.RequestFile, `{"session_id":"other"}`},
		{"duplicate", harness.RequestFile, `{"session_id":"other","SESSION_ID":"example"}`},
		{"truncated", harness.EventsFile, usageEvent(usageExtras) + "{"},
		{"aliased", harness.EventsFile, strings.Replace(usageEvent(usageExtras), `"Kind"`, `"kind":"input","Kind"`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, history, events := usageFixture(t)
			path := filepath.Join(filepath.Dir(events), tc.file)
			cacheWrite(t, path, tc.contents)
			r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: true})
			require.NoError(t, err)
			require.Equal(t, int64(len(usageExtras)), r.Removed)
			checkUsageFile(t, history, usageHistory(""))
			checkUsageFile(t, path, tc.contents)
			if tc.file != harness.EventsFile {
				checkUsageFile(t, events, usageEvent(usageExtras))
			}
			// A partial pass can be rerun after fixing a damaged run.
			cacheWrite(t, filepath.Join(filepath.Dir(events), harness.RequestFile), `{"session_id":"example"}`)
			cacheWrite(t, filepath.Join(filepath.Dir(events), harness.SummaryFile), usageSummary)
			cacheWrite(t, events, usageEvent(usageExtras))
			r, err = PruneUsage(t.Context(), state, UsagePolicy{Delete: true})
			require.NoError(t, err)
			require.Equal(t, int64(len(usageExtras)), r.Removed)
			checkUsageFile(t, events, usageEvent(""))
		})
	}
}

func TestUsagePruneInterruptedStage(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"canceled", "resumed", "replaced", "edited", "lock changed", "store replaced", "staged edit", "staged link", "new child"} {
		t.Run(kind, func(t *testing.T) {
			state, history, events := usageFixture(t)
			root, err := os.Open(state)
			require.NoError(t, err)
			defer root.Close()
			sessions, err := openPruneSessions(state)
			require.NoError(t, err)
			defer sessions.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			index, err := indexCaches(ctx, sessions)
			require.NoError(t, err)
			locks, reason := index.lockFamilyWith(sessions, "example", true)
			locks.close()
			require.Empty(t, reason)
			file := usageFile{dir: sessions, name: filepath.Base(history)}
			require.NoError(t, file.open())
			buf := usageBuffers{reader: bufio.NewReaderSize(nil, 64), writer: bufio.NewWriter(nil)}
			require.NoError(t, file.scan(ctx, &buf, usageJournal{id: "example"}, true))
			require.NotNil(t, file.temp)
			want := usageHistory(usageExtras)
			switch kind {
			case "canceled":
				cancel()
			case "resumed":
				unlock, err := harness.LockSession(state, "example")
				require.NoError(t, err)
				defer unlock()
			case "replaced":
				require.NoError(t, os.Rename(history, history+".previous"))
				cacheWrite(t, history, want)
			case "edited":
				want += "new content\n"
				cacheWrite(t, history, want)
			case "staged edit":
				_, err := file.temp.WriteAt([]byte("X"), 0)
				require.NoError(t, err)
			case "staged link":
				require.NoError(t, os.Link(file.temp.Name(), filepath.Join(state, "link")))
			case "new child":
				use, err := beginCacheUse(sessions.Name(), "subagent-busy", "example")
				require.NoError(t, err)
				defer use.close()
			case "store replaced":
				require.NoError(t, os.Rename(sessions.Name(), sessions.Name()+".previous"))
				require.NoError(t, os.Mkdir(sessions.Name(), 0700))
				history = filepath.Join(sessions.Name()+".previous", filepath.Base(history))
			case "lock changed":
				name := filepath.Join(sessions.Name(), "example.lock")
				require.NoError(t, os.Rename(name, name+".previous"))
				cacheWrite(t, name, "")
			}
			p := usagePruner{root: root, sessions: sessions, index: index, verified: map[string]diskStamp{}}
			err = p.finish(ctx, history, "example", nil, &file, &locks)
			require.ErrorIs(t, err, ctx.Err())
			require.Zero(t, p.out.Removed)
			file.close()
			checkUsageFile(t, history, want)
			checkUsageFile(t, events, usageEvent(usageExtras))
		})
	}
}

func TestUsagePrunePreservesOldLogs(t *testing.T) {
	t.Parallel()
	state, history, events := usageFixture(t)
	const other = `"request_fields":{"tools":{"input_tokens":7}}`
	// Cross the line buffer in the prefix, inside a map and in a later record.
	long := strings.Repeat("x", 130<<10)
	prefix := strings.Replace(usageHeader, `"Version"`, `"extension":"`+long+`","Version"`, 1)
	raw := strings.Replace(usageExtras, "msg", long, 1) + ","
	tail := `{"type":"operation","data":{"Operation":{"ID":"op","info":"` + long + `"}}}` + "\r\n"
	line := func(extra string) string {
		return prefix + strings.TrimPrefix(usageHistory(extra+other), usageHeader) + tail
	}
	cacheWrite(t, history, line(raw))
	then := time.Now().Add(-20 * time.Hour).Truncate(time.Second)
	for _, path := range []string{history, events} {
		require.NoError(t, os.Chtimes(path, then, then))
	}
	r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: true, OlderThan: time.Hour})
	require.NoError(t, err)
	require.Equal(t, int64(len(raw)+len(usageExtras)), r.Removed)
	checkUsageFile(t, history, line(""))
	checkUsageFile(t, events, usageEvent(""))
	for _, path := range []string{history, events} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0600), info.Mode().Perm())
		require.True(t, then.Equal(info.ModTime()))
	}
}

func TestUsagePruneIgnoresUnrelatedCacheRegistrations(t *testing.T) {
	t.Parallel()
	state, history, events := usageFixture(t)
	cacheWrite(t, filepath.Join(state, "sessions", "unrelated"+cacheRecordSuffix), "not a cache registration")
	r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: true})
	require.NoError(t, err)
	require.Equal(t, int64(2*len(usageExtras)), r.Removed)
	checkUsageFile(t, history, usageHistory(""))
	checkUsageFile(t, events, usageEvent(""))
}

func TestUsagePruneRunErrors(t *testing.T) {
	t.Parallel()
	state, _, events := usageFixture(t)
	const tail = `{"type":"error","message":"provider failed after output"}` + "\n"
	cacheWrite(t, events, usageEvent(usageExtras)+tail)
	r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: true})
	require.NoError(t, err)
	require.Equal(t, int64(2*len(usageExtras)), r.Removed)
	checkUsageFile(t, events, usageEvent("")+tail)
}

func TestUsagePruneLegacyAlias(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"state", "sessions"} {
		t.Run(name, func(t *testing.T) {
			state, history, events := usageFixture(t)
			sessions := filepath.Dir(history)
			lease := filepath.Join(sessions, "example"+cacheLeaseSuffix)
			require.NoError(t, os.Remove(lease))
			alias := filepath.Join(t.TempDir(), "alias")
			if name == "state" {
				require.NoError(t, os.Symlink(state, alias))
			} else {
				require.NoError(t, os.Mkdir(alias, 0700))
				require.NoError(t, os.Symlink(sessions, filepath.Join(alias, "sessions")))
			}
			path := filepath.Join(alias, "sessions")
			use, err := beginCacheUse(path, "example", "")
			require.NoError(t, err)
			defer func() { use.close() }()
			require.Nil(t, use.managed("example"))
			for _, apply := range []bool{false, true} {
				r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: apply})
				require.ErrorContains(t, err, "session")
				require.Zero(t, r.Selected)
				require.Zero(t, r.Removed)
				checkUsageFile(t, history, usageHistory(usageExtras))
				checkUsageFile(t, events, usageEvent(usageExtras))
			}
			use.close()
			use = nil
			held, err := openPruneSessions(state)
			require.NoError(t, err)
			require.NoError(t, lockCachePrune(held))
			_, err = beginCacheUse(path, "example", "")
			closeLocked(held)
			require.ErrorIs(t, err, errCacheBusy)
			require.NoFileExists(t, lease)
			r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: true})
			require.NoError(t, err)
			require.Equal(t, int64(2*len(usageExtras)), r.Removed)
		})
	}
}

func TestUsagePruneConfirmationBounds(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"history", "run", "new run"} {
		t.Run(target, func(t *testing.T) {
			state, history, events := usageFixture(t)
			preview, err := PruneUsage(t.Context(), state, UsagePolicy{})
			require.NoError(t, err)
			require.Len(t, preview.Logs, 2)
			// A replacement can have the same size, name and content.
			switch target {
			case "history":
				require.NoError(t, os.Remove(history))
				cacheWrite(t, history, usageHistory(usageExtras))
			case "run":
				require.NoError(t, os.Remove(events))
				cacheWrite(t, events, usageEvent(usageExtras))
			case "new run":
				dir := filepath.Join(state, "runs", "later")
				cacheWrite(t, filepath.Join(dir, harness.SummaryFile), strings.ReplaceAll(usageSummary, "job", "later"))
				cacheWrite(t, filepath.Join(dir, harness.RequestFile), `{"session_id":"example"}`)
				events = filepath.Join(dir, harness.EventsFile)
				cacheWrite(t, events, usageEvent(usageExtras))
			}
			result, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: true, Confirmed: &preview})
			require.NoError(t, err)
			checkUsageFile(t, events, usageEvent(usageExtras))
			if target == "history" {
				require.Zero(t, result.Removed)
				checkUsageFile(t, history, usageHistory(usageExtras))
			} else {
				require.Positive(t, result.Removed)
				checkUsageFile(t, history, usageHistory(""))
			}
		})
	}
}

func TestUsagePruneConfirmedWithCleanJournal(t *testing.T) {
	t.Parallel()
	state, history, events := usageFixture(t)
	cacheWrite(t, history, usageHistory(""))
	preview, err := PruneUsage(t.Context(), state, UsagePolicy{})
	require.NoError(t, err)
	require.Len(t, preview.Logs, 1)
	result, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: true, Confirmed: &preview})
	require.NoError(t, err)
	require.Positive(t, result.Removed)
	require.Equal(t, preview.Selected, result.Removed)
	checkUsageFile(t, history, usageHistory(""))
	checkUsageFile(t, events, usageEvent(""))
}

func TestUsagePruneConfirmationRejectsNewOwner(t *testing.T) {
	t.Parallel()
	state, _, events := usageFixture(t)
	other := cacheSession(t, state, "other", "", time.Hour)
	cacheWrite(t, filepath.Join(other.sessions, "other"+sessionFileSuffix), strings.Replace(usageHeader, "example", "other", 1))
	preview, err := PruneUsage(t.Context(), state, UsagePolicy{})
	require.NoError(t, err)
	require.Len(t, preview.Logs, 2)
	// Both records agree with one another, but the original owner is now busy.
	unlock, err := harness.LockSession(state, "example")
	require.NoError(t, err)
	defer unlock()
	dir := filepath.Dir(events)
	cacheWrite(t, filepath.Join(dir, harness.SummaryFile), strings.Replace(usageSummary, "example", "other", 1))
	cacheWrite(t, filepath.Join(dir, harness.RequestFile), `{"session_id":"other"}`)
	result, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: true, Confirmed: &preview})
	require.NoError(t, err)
	require.Zero(t, result.Removed)
	checkUsageFile(t, events, usageEvent(usageExtras))
}
