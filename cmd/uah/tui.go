package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/viktordanov/uah/internal/config"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/history"
	"github.com/viktordanov/uah/internal/home"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/images/clipboard"
	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
	"github.com/viktordanov/uah/internal/usage/cachestats"
)

// tuiAction is the default action: open the terminal UI, optionally with a
// first prompt.
func tuiAction(ctx context.Context, cmd *cli.Command) error {
	return openTUI(ctx, cmd, tuiLaunch{
		sessionRef: cmd.String("session"),
		prompt:     strings.TrimSpace(strings.Join(cmd.Args().Slice(), " ")),
	})
}

// tuiLaunch says what the TUI shows first.
type tuiLaunch struct {
	sessionRef string // a session to resume, by ID or unique prefix
	prompt     string
	picker     bool // start in the session picker
	all        bool // the picker shows every directory
}

func openTUI(ctx context.Context, cmd *cli.Command, launch tuiLaunch) error {
	if !isTerminal(os.Stdin) || !isTerminal(os.Stdout) {
		return cli.Exit("the TUI needs a terminal; for scripts and pipes use uah exec", exitUsage)
	}
	// Before the first session creates the files it looks for.
	userFile := cmd.String(flagConfig)
	usedBefore := config.UsedBefore(userFile, cmd.String("state-dir"))
	preview, st, err := setupFor(ctx, cmd, os.Stderr, launch) // validates flags before the screen takes over
	if err != nil {
		return err
	}
	logFile, err := openTUILog(preview.StateDir)
	if err != nil {
		return err
	}
	defer logFile.Close()
	cwd, err := currentDir(cmd)
	if err != nil {
		return err
	}
	prompts, err := history.New(home.Dir(), preview.Config.History.Persistence, preview.Config.History.MaxBytes)
	if err != nil {
		return err
	}
	var once sync.Once
	startupNotes := func() (notes []string) {
		once.Do(func() { notes, _ = ctx.Value(startupKey{}).([]string) })

		return notes
	}
	// The settings new since this home last ran a TUI; uah exec, reviews,
	// and subagents leave them unseen.
	newSettings := &pendingSettings{log: logFile, load: func() ([]string, []string, func() error) {
		unseen, record := config.Unseen(config.SeenFile(), usedBefore)

		return config.NewSettingsNotice(unseen, userFile, updateCommand(userFile)), unseen, record
	}}
	first := "" // a session to resume first; --session-id names a new one
	advisor := tuiAdvisor(nil, "")
	if st != nil {
		if st.Options.Resumed {
			first = st.Options.ID
		}
		advisor = tuiAdvisor(st.Engine, st.Options.Settings.Provider)
	}
	newID := &takeOnce{value: cmd.String(flagSessionID)}
	// From here the TUI handles SIGINT and SIGTERM itself (term): it
	// restores the terminal, and drops the SIGINT that ctrl+c in ctrl+g's
	// editor also sends uah, which would cancel main's signal context for
	// good. The TUI and every dependency below live on this context.
	ctx = tuiContext(ctx)

	// The picker starts offline. Switch both the context meter and /model
	// to the chosen session's catalog after the session opens successfully.
	var activeModels atomic.Pointer[models.Manager]
	cacheReader := new(session.CacheReader) // the prompt cache accounting kept between asks
	activeModels.Store(preview.Models)
	deps := bubble.Deps{
		SessionID:       first,
		Prompt:          launch.prompt,
		Cwd:             cwd,
		Picker:          launch.picker,
		AllSessions:     launch.all,
		Details:         preview.Config.TUI.Details,
		NoToolGroups:    !preview.Config.Transcript.GroupToolCallsOn(),
		NoPromptPin:     !preview.Config.Transcript.PinPromptOn(),
		NoEditGroups:    !preview.Config.Transcript.GroupEditsOn(),
		NoAdvisorGroups: !preview.Config.Transcript.GroupAdvisorOn(),
		NoAgentGroups:   !preview.Config.Transcript.GroupAgentsOn(),
		NoRunFolds:      !preview.Config.Transcript.FoldRunsOn(),
		Mouse:           preview.Config.TUI.MouseOn(),
		Title:           preview.Config.TUI.TitleOn(),
		FileLinks:       preview.Config.TUI.FileLinksMode(),
		NoSkillMentions: !preview.Config.TUI.SkillMentionsOn(),
		Terminal: term.Options{
			SyncInMultiplexer: preview.Config.TUI.SyncInMultiplexer,
			KeepBlanks:        preview.Config.TUI.KeepBlanks,
			StatusApp:         statusApp(preview.Config.TUI.ProgramStatusOn()),
		},
		History:    &prompts,
		Version:    buildVersion(),
		Advisor:    advisor,
		Config:     tuiConfig(inputs(cmd), newSettings.newKeys),
		SaveConfig: tuiSaveConfig(ctx, cmd),
		Images:     &images.Store{Dir: images.DirIn(preview.StateDir)},
		Clipboard:  clipboard.System(),
		PasteText:  clipboard.SystemTextReader().ReadText,
		CopyText:   clipboard.SystemWriter().WriteText,
		// ctrl+g refuses a draft directory these roots expose.
		WritableRoots: preview.Sandbox.WritableRoots,
		OpenPaged: func(ctx context.Context, id string) (*session.Session, session.HistoryPage, error) {
			in := inputs(cmd)
			in.SessionRef, in.NewSessionID, in.Interactive = id, "", true
			if id == "" {
				in.NewSessionID = newID.take() // the first new session only; /new gets a fresh ID
			}
			setup, err := setupWith(ctx, in, logFile)
			if err != nil {
				return nil, session.HistoryPage{}, err
			}
			setup.Options.Source, setup.Options.Interactive, setup.Options.Stream = session.SourceTUI, true, true
			setup.Options.Notices = append(setup.Options.Notices, startupNotes()...) // the first session shows them
			infos, seen := newSettings.take()
			setup.Options.NewSettings = append(setup.Options.NewSettings, infos...)
			s, err := session.Open(context.WithoutCancel(ctx), setup.Engine, setup.Options)
			if err != nil {
				return nil, session.HistoryPage{}, err
			}
			var history session.HistoryPage
			if setup.Options.Resumed {
				history, err = store.Recent(ctx, setup.StateDir, s.ID(), bubble.HistoryPageSize)
				if err != nil {
					_ = s.Close()

					return nil, session.HistoryPage{}, err
				}
			}
			activeModels.Store(setup.Models)
			seen()

			return s, history, nil
		},
		// The session's catalog caches for five minutes and bounds a
		// refresh to five seconds.
		Models: func(ctx context.Context, provider string) models.Catalog {
			return activeModels.Load().Catalog(ctx, provider, models.OnlineIfUncached)
		},
		Windows:  func(model string) (int64, bool) { return activeModels.Load().Window(model) },
		Usage:    preview.Usage, // read after each run and on /status, never on a timer
		Activity: func() (map[string]int, error) { return store.ActivityIn(ctx, preview.StateDir, time.Now(), 7*12) },
		// Each /status and /usage reads only the runs that changed since.
		Cache: func(id string) ([]cachestats.Attributed, error) {
			return store.CacheStats(ctx, preview.StateDir, id, cacheReader)
		},
		Sessions: func() ([]session.Info, error) {
			return store.Picker(ctx, preview.StateDir)
		},
	}
	exit, err := bubble.Run(ctx, deps)
	printExit(os.Stdout, exit)
	if err != nil {
		return fmt.Errorf("the TUI stopped: %w", err)
	}

	return nil
}

// currentDir is the directory sessions are scoped to: --workspace when given,
// otherwise the working directory.
func currentDir(cmd *cli.Command) (string, error) {
	dir := "."
	if w := cmd.String("workspace"); w != "" {
		dir = w
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve the current directory: %w", err)
	}

	return abs, nil
}

// openTUILog opens the diagnostic log; the screen belongs to the TUI.
func openTUILog(stateDir string) (*os.File, error) {
	dir := filepath.Join(stateDir, "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("failed to create log directory: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "uah-tui.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("failed to open log: %w", err)
	}

	return f, nil
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()

	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// takeOnce hands out its value once, then "".
type takeOnce struct {
	mu    sync.Mutex
	value string
}

func (t *takeOnce) take() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := t.value
	t.value = ""

	return v
}

// tuiContext is the context the TUI and its dependencies live on: ctx's
// values without its cancellation, since term handles the signals that
// cancel main's context.
func tuiContext(ctx context.Context) context.Context { return context.WithoutCancel(ctx) }

// statusApp is the name the TUI reports its status under (OSC 7501), or ""
// when [tui] program_status is off.
func statusApp(on bool) string {
	if !on {
		return ""
	}

	return "uah"
}

// beforeSession is the session ID /advisor's choices before the first
// session opens are kept under, on the engine the TUI resolved at start.
const beforeSession = "uah-tui-before-session"

// tuiAdvisor answers /advisor before a session opens, from the engine
// resolved at start, which has the configured advisor. Choices made then
// stay on that engine for the next answers before a session opens; the
// TUI holds the arguments and applies them to the session once it opens.
func tuiAdvisor(eng engine.Engine, provider string) func(arg string) state.AdvisorShown {
	a, ok := eng.(engine.Advisor)
	if !ok {
		return func(string) state.AdvisorShown { return state.AdvisorShown{} }
	}

	return func(arg string) state.AdvisorShown {
		status, err := a.Advisor(beforeSession, provider, arg)

		return state.AdvisorShown{Status: status, State: a.AdvisorState(beforeSession, provider), OK: true, Err: err}
	}
}
