package main

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/viktordanov/uah/internal/app"
	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/home"
	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
)

// completeFlag is the shell-completion flag urfave/cli adds to every call
// the completion scripts make.
const completeFlag = "--generate-shell-completion"

// withCompletion applies the same completion rules to every command.
func withCompletion(cmd *cli.Command) *cli.Command {
	cmd.ShellComplete = complete
	for _, sub := range cmd.Commands {
		withCompletion(sub)
	}

	return cmd
}

func complete(ctx context.Context, cmd *cli.Command) {
	// urfave leaves partial flags and flags awaiting a value in Args.
	// Handle those before positional completions such as sessions show.
	args := cmd.Args()
	var word string
	if args.Present() {
		word = args.Get(args.Len() - 1)
	}

	var values []string
	target := cmd
	if strings.HasPrefix(word, "-") {
		// The default formatter adds every persistent flag from ancestors.
		// Give it a parentless view to keep its prefix matching and shell
		// formatting without inheriting unrelated options.
		name := optionName(word)
		target = &cli.Command{Writer: cmd.Root().Writer, Flags: completionFlags(cmd, name)}
		for _, f := range target.Flags {
			if slices.Contains(f.Names(), name) {
				values = completionValues(ctx, cmd, f.Names()[0])
				break
			}
		}
	} else {
		values = argValues(ctx, cmd)
	}
	if values == nil {
		cli.DefaultCompleteWithFlags(ctx, target)
		return
	}
	for _, v := range values {
		fmt.Fprintln(cmd.Root().Writer, v)
	}
}

// urfave accepts -model as well as --model. While typing, --m is a
// long option prefix and only -m should offer model IDs.
func optionName(word string) string {
	name := strings.TrimLeft(word, "-")
	if len(name) == 1 && strings.HasPrefix(word, "--") {
		return ""
	}

	return name
}

// An ancestor can have read an environment default (e.g. UAH_STATE_DIR)
// before parsing a child. IsSet alone would hide a valid override.
func optionEntered(f cli.Flag) bool {
	if !f.IsSet() {
		return false
	}
	names := f.Names()
	for _, word := range os.Args[1:] {
		if !strings.HasPrefix(word, "-") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimLeft(word, "-"), "=")
		if slices.Contains(names, name) {
			return true
		}
	}

	return false
}

// Start with the command's declarations, including any session flags it
// explicitly shares. The only exceptions are choices that rule others out.
func completionFlags(cmd *cli.Command, current string) []cli.Flag {
	flags := cmd.VisibleFlags()
	active := make(map[string]bool)
	hide := make(map[string]bool)
	for _, f := range flags {
		if !optionEntered(f) {
			continue
		}
		names := f.Names()
		// Omit used scalars from the menu, but still complete their
		// values if the user retypes the flag or an alias.
		multi, ok := f.(cli.DocGenerationMultiValueFlag)
		hide[names[0]] = !slices.Contains(names, current) && (!ok || !multi.IsMultiValueFlag())
		value := f.Get()
		active[names[0]] = value != false && value != ""
	}

	// Each conflict works in both directions, whichever option came first.
	conflicts := func(name string, others ...string) {
		for _, other := range others {
			if active[name] {
				hide[other] = true
			}
			if active[other] {
				hide[name] = true
			}
		}
	}
	conflicts(flagYolo, "sandbox", "ask")
	conflicts("session", flagSessionID)

	switch cmd.FullName() {
	case "uah sessions prune":
		active[flagBudget] = cmd.IsSet(flagBudget)
		conflicts(flagScratch, "caches", flagBudget, flagUsageItems)
		conflicts(flagUsageItems, "caches", flagBudget)
		// Prune rejects even an explicit false alongside the other mode.
		if cmd.IsSet(flagDryRun) || cmd.IsSet(flagDelete) {
			hide[flagDryRun], hide[flagDelete] = true, true
		}
	case "uah exec":
		conflicts(flagGoal, "stdin")
		conflicts("last", "session", flagSessionID, flagEphemeral)
		conflicts(flagAll, "session", flagSessionID, flagEphemeral)
		conflicts("session", flagEphemeral)
	case "uah resume":
		// Resume takes the ID as an argument and cannot create a session.
		hide["session"], hide[flagSessionID] = true, true
	case "uah review":
		hide["session"] = true
		conflicts(flagUncommitted, flagBase, flagCommit, flagTitle)
		conflicts(flagBase, flagCommit, flagTitle)
	case "uah mcp add":
		conflicts("env", "url", "bearer-token-env-var", "oauth-client-id", "oauth-resource")
	}

	return slices.DeleteFunc(flags, func(f cli.Flag) bool { return hide[f.Names()[0]] })
}

// completionValues gets the canonical name only after the flag passed
// the same scope check as the menu. In particular, completing a stray
// --session on a disk command must never open the writable session index.
func completionValues(ctx context.Context, cmd *cli.Command, name string) []string {
	switch name {
	case "provider":
		return session.Providers
	case "effort":
		return session.SessionEfforts
	case flagModelVerbosity:
		return app.Verbosities
	case flagSubagents:
		return subagentModes
	case "sandbox":
		return sandboxModes()
	case "ask":
		return approval.Policies
	case "log-level":
		return slices.Sorted(maps.Keys(app.LogLevels))
	case "session":
		return sessionIDs(ctx, cmd)
	case "model":
		return modelIDs(cmd)
	}

	return nil
}

// argValues lists a show command's arguments: the built-in prompts for
// `uah prompts show`, else session IDs.
func argValues(ctx context.Context, cmd *cli.Command) []string {
	if cmd.Name != subShow {
		return nil
	}
	if lineage := cmd.Lineage(); len(lineage) > 1 && lineage[1].Name == promptsName {
		return promptNames()
	}

	return sessionIDs(ctx, cmd)
}

// completionFlag is a flag's value in completion mode, which skips flag
// sources, so the variable is read directly.
func completionFlag(cmd *cli.Command, name, env, fallback string) string {
	v := cmd.String(name)
	if e := os.Getenv(env); e != "" && !cmd.IsSet(name) {
		v = e
	}
	if v == "" {
		v = fallback
	}

	return v
}

// completionStateDir is the state directory, absolute ("" when it cannot be).
func completionStateDir(cmd *cli.Command) string {
	abs, err := filepath.Abs(completionFlag(cmd, "state-dir", home.EnvStateDir, home.Dir()))
	if err != nil {
		return ""
	}

	return abs
}

// modelIDs are the provider's models from the cache at any age, else the
// bundled list: no credentials are read and no request is made.
func modelIDs(cmd *cli.Command) []string {
	provider := completionFlag(cmd, "provider", app.EnvProvider, app.CodexProvider)
	dir := completionStateDir(cmd)
	if dir != "" {
		dir = models.CacheDir(dir)
	}
	m := models.New(models.Options{Dir: dir})
	ids := m.Cached(provider).IDs()
	if ids == nil {
		return []string{}
	}

	return ids
}

// sessionIDs are the known sessions' short IDs, most recent first.
func sessionIDs(ctx context.Context, cmd *cli.Command) []string {
	abs := completionStateDir(cmd)
	if abs == "" {
		return []string{}
	}
	infos, err := store.List(ctx, abs)
	if err == nil {
		infos, err = session.WithHistory(abs, infos)
	}
	if err != nil {
		return []string{}
	}
	ids := make([]string, 0, len(infos))
	for _, in := range infos {
		ids = append(ids, short(in.ID))
	}

	return ids
}
