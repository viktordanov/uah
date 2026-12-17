package embedded

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
)

// ruleSource fixes the outer boundary at setup. A task or patch can
// select directories under the workspace, never a new project root.
type ruleSource struct {
	Project   instructions.Scope
	Workspace string
	// Keep the refusal through serialization to the patch job.
	UnverifiedChain     bool `json:",omitempty"`
	alias, projectAlias string
	servers             []string // resource names for task discovery only
}

func (w *wiring) ruleSource(req core.Request) *ruleSource {
	cfg := &w.e.cfg
	if !cfg.ContextPreparation || cfg.InstructionsOff || req.Workspace == "" || !cfg.hostPrompt(req.SystemPrompt) {
		return nil
	}
	workspace := canonicalPath(req.Workspace)
	project := cfg.InstructionScope.Bind(req.Workspace)
	var unverified bool
	projectAlias := filepath.Clean(req.Workspace)
	if project.Root != "" {
		projectAlias = filepath.Clean(project.Root)
		project.Root = canonicalPath(project.Root)
		rel, err := filepath.Rel(project.Root, workspace)
		unverified = changedChain(projectAlias, req.Workspace, rel)
		if err != nil || !filepath.IsLocal(rel) {
			project = project.AtWorkspace(workspace)
			projectAlias = filepath.Clean(req.Workspace)
		}
	} else {
		project = project.AtWorkspace(workspace)
	}

	alias := filepath.Clean(req.Workspace)
	// The nested scope may have a different root. Keep both mappings
	// through the patch job and recheck containment after translation.
	project.Aliases = nil
	if alias != workspace {
		project.Aliases = append(project.Aliases, instructions.RootAlias{Path: alias, Root: workspace})
	}
	if projectAlias != project.Root && projectAlias != alias {
		project.Aliases = append(project.Aliases, instructions.RootAlias{Path: projectAlias, Root: project.Root})
	}
	if projectAlias != project.Root {
		project.DisplayRoot = projectAlias
	} else if project.Root == workspace && alias != workspace {
		project.DisplayRoot = alias
	}
	// Two spellings can name the same root. Relative include labels
	// must match the startup heading or unchanged rules look new.
	if project.Root == workspace && projectAlias != alias {
		for _, file := range cfg.InstructionFiles {
			if dir := filepath.Dir(file); dir == alias || dir == projectAlias {
				project.DisplayRoot = dir

				break
			}
		}
	}

	return &ruleSource{Project: project, Workspace: workspace, UnverifiedChain: unverified, alias: alias, projectAlias: projectAlias, servers: cfg.taskServers()}
}

func (cfg *Config) taskServers() []string {
	if cfg.MCP == nil {
		return nil
	}

	return cfg.MCP.Names()
}

// Startup reads each ancestor in the spelling supplied by the caller.
// Resolving a link below that root can skip or introduce ancestors. The
// canonical workspace alone cannot safely reconstruct the original chain.
// A separately supplied alias outside the project has no such chain.
func changedChain(root, workspace, resolved string) bool {
	original, err := filepath.Rel(root, workspace)
	if err != nil || !filepath.IsLocal(original) {
		return false
	}

	if !filepath.IsLocal(resolved) || (original == ".") != (resolved == ".") {
		return true
	}
	left, right := filepath.Dir(original), filepath.Dir(resolved)
	if left == right {
		return false
	}
	// Filesystem spelling can differ in case or Unicode normalization.
	// Compare every differing level under the same open project root.
	dir, err := os.OpenRoot(root)
	if err != nil {
		return true
	}
	defer dir.Close()
	for left != right {
		if left == "." || right == "." {
			return true
		}
		a, errA := dir.Stat(left)
		b, errB := dir.Stat(right)
		if errA != nil || errB != nil || !os.SameFile(a, b) {
			return true
		}
		left, right = filepath.Dir(left), filepath.Dir(right)
	}

	return false
}

// canonicalPath uses the same spelling for patch targets and scope
// roots, including workspaces opened with different casing on macOS.
func canonicalPath(path string) string {
	if actual, ok := sandbox.Canonical(path); ok {
		return actual
	}

	return sandbox.ResolvePath(path)
}

// A role can append to the host prompt. Replacement prompts, including
// /review, intentionally omit the workspace's instructions even when no
// AGENTS.md existed at setup.
func (cfg *Config) hostPrompt(prompt string) bool {
	if cfg.HostPrompt != "" {
		return prompt == cfg.HostPrompt || strings.HasPrefix(prompt, cfg.HostPrompt+"\n\n")
	}

	return prompt == "" || prompt == instructions.DefaultPrompt || (len(cfg.InstructionFiles) > 0 && instructions.HasProject(prompt))
}

// workspaceText describes only the project side of the host prompt. User
// instructions from outside the project stay in the system prompt. No
// changing @ reference can bring a file from outside the trusted root.
func (s ruleSource) workspaceText() (string, error) {
	project, _, err := s.workspaceSections(nil)

	return project, err
}

// Compare using startup's section names, retaining canonical paths
// for checks and fingerprints. Never rewrite a rule's own text.
// Stamp the canonical update, including one carried by a patch refusal,
// with the complete source version. Equal omission notices can refer to
// different verified bytes. Keep the startup display separate.
func (s ruleSource) workspaceSections(files []string) (string, string, error) {
	if s.UnverifiedChain {
		return "", "", errors.New("the resolved workspace has different project ancestors than the startup path")
	}
	rules, err := s.Project.ForWorkspace(s.Workspace)
	if err != nil {
		return "", "", err
	}
	var versions strings.Builder
	var sections, display []string
	names := make(map[string]string)
	for _, file := range files {
		if canonical := s.discoveryPath(file); canonical != file {
			names[canonical] = file
		}
	}
	for _, rule := range rules {
		if rule.File != "" {
			versions.WriteString(rule.Version)
			versions.WriteByte(0)
			sections = append(sections, ruleText(rule))
			if name := names[rule.File]; name != "" {
				rule.File = name
				display = append(display, ruleText(rule))
			} else if len(names) > 0 {
				display = append(display, sections[len(sections)-1])
			}
		}
	}
	if len(sections) == 0 {
		return noFiles, "", nil
	}

	canonical := strings.Join(sections, "\n\n")
	shown := canonical
	if len(display) > 0 {
		shown = strings.Join(display, "\n\n")
	}

	return currentFiles + "Project source version " + fingerprint(versions.String()) + ".\n" + canonical, shown, nil
}

// taskPaths leaves out developer notes, skill bodies, images and MCP
// resources, notifications and captured output. Only the user's explicit paths select nested directories.
func taskPaths(m core.UserInput, servers ...string) []string {
	if m.Role == core.RoleDeveloper || !session.DiscoverPaths(m.ID) {
		return nil
	}

	text, _ := mcp.PathText(session.TaskText(m.ID, m.Text), servers)

	return instructions.TaskPaths(text)
}

// localPaths accepts the spelling used to open the workspace. Convert
// only explicit task mentions under that root, without resolving any
// symlink in a user-supplied path. Discovery still starts at Workspace.
func (s ruleSource) localPaths(paths []string) []string {
	if s.alias == s.Workspace || s.alias == "" {
		return paths
	}
	for i, path := range paths {
		if filepath.IsAbs(path) {
			if rel, err := filepath.Rel(s.alias, path); err == nil && filepath.IsLocal(rel) {
				paths[i] = rel
			}
		}
	}

	return paths
}

// nested uses strict path checks for the patch gate.
func (s ruleSource) nested(paths []string) ([]instructions.Rule, error) {
	scope := s.Project.AtWorkspace(s.Workspace)

	return scope.ForPatch(paths)
}

func ruleText(rule instructions.Rule) string {
	body := fmt.Sprintf("## %s\n\n%s", rule.File, rule.Text)
	if rule.Truncated {
		guidance := "Read the rest of the file before editing."
		if rule.CutInclude != "" {
			guidance = fmt.Sprintf("Read the full instructions, including %q, before editing.", rule.CutInclude)
		}
		body += "\n(Truncated at the instruction limit. " + guidance + " Version " + rule.Version + ".)"
	}

	return body
}

func directoryUpdate(rule instructions.Rule) string {
	body := "The earlier instruction file in this directory no longer applies. Ancestor rules still apply."
	if rule.File != "" {
		body = "Apply these rules only in this directory and its descendants. The nearest file takes precedence.\n" + ruleText(rule)
	}

	return contextprep.Update(contextprep.DirectoryPrefix+rule.Directory, body)
}

const (
	currentFiles = "Current project instructions at the workspace, in order. These replace the earlier project files. Subdirectories can have their own rules.\n"
	noFiles      = "No project instruction files currently apply at the workspace. Subdirectories can have their own rules."
)

type projectRules struct {
	text, version, shown string
	inPrompt             bool
	err                  error
}

// Setup named each file by its discovery path. Classify that name
// without following a link whose target may have changed outside the root.
func (s ruleSource) discoveryPath(file string) string {
	for _, root := range [][2]string{{s.alias, s.Workspace}, {s.projectAlias, s.Project.Root}} {
		if rel, err := filepath.Rel(root[0], file); root[0] != "" && err == nil && filepath.IsLocal(rel) {
			return filepath.Join(root[1], rel)
		}
	}

	return file
}

func (s ruleSource) projectFile(file string) bool {
	file = s.discoveryPath(file)
	for _, root := range []string{s.Project.Root, s.projectAlias} {
		if rel, err := filepath.Rel(root, file); root != "" && err == nil && filepath.IsLocal(rel) {
			return true
		}
	}

	return false
}

func (s ruleSource) promptSections(prompt string, files []string) (user, loaded string) {
	if user, loaded, ok := s.Project.StartupSections(prompt); ok {
		return user, loaded
	}
	// Embedders that supplied a host prompt without scoped assembly
	// have only the discovery paths and section headings to go by.
	_, host, _ := strings.Cut(prompt, instructions.ProjectHeader)
	if i := strings.LastIndex(host, "\n<environment_context>"); i >= 0 {
		host = host[:i]
	}
	user, loaded = host, ""
	for _, file := range files {
		if s.projectFile(file) {
			if index := strings.Index(host, "## "+file+"\n"); index >= 0 {
				user, loaded = host[:index], strings.TrimSpace(host[index:])
			}
			break
		}
	}

	return user, loaded
}

// project combines the current trusted files with the user portion of
// the host prompt, which only setup loads. A reopened session may have a
// different user file even when its project files are identical.
func (s *preparedState) project(req core.Request, f contextprep.Facts) projectRules {
	if s.source == nil {
		return projectRules{version: omittedRulesVersion, inPrompt: true}
	}
	user, loaded := s.source.promptSections(req.SystemPrompt, f.InstructionFiles)
	version := func(text string) string { return fingerprint(text + "\x00" + strings.TrimSpace(user)) }
	project, display, err := s.source.workspaceSections(f.InstructionFiles)
	if err != nil {
		// A patch fingerprints its rendered update. Bind the last
		// trusted body to this prompt before making it durable, so
		// restoring the same file needs only a recovery notice.
		if s.known[contextprep.InstructionsTopic] == refreshRequired {
			if body, ok := contextprep.ProjectBody(s.lastProject.text); ok {
				s.lastProject.version = version(body)
			}
		}

		return projectRules{err: err, shown: loaded}
	}
	// Startup has not read omitted bytes. The first successful submit
	// establishes their version. Thereafter an unchanged omission notice
	// cannot vouch for a different or unknown version, even on a clear.
	sum := version(project)
	inPrompt := display == loaded && (!s.opened || s.known[contextprep.InstructionsTopic] == sum)
	if s.baseline == "" && inPrompt {
		s.baseline = fingerprint(contextprep.Update(contextprep.InstructionsTopic, project))
	}

	return projectRules{text: project, version: sum, inPrompt: inPrompt, shown: loaded}
}

var omittedRulesVersion = fingerprint("omitted")

// Without preparation there will be no new baseline or project update.
// A resume elsewhere must still retire rules from the original directory.
func (cfg *Config) retirePrior(req core.Request, prior *preparedState) bool {
	return prior.opened && (cfg.InstructionsOff || !cfg.hostPrompt(req.SystemPrompt) || prior.changedWorkspace(prior.workspaceKey(req.Workspace)))
}

// An opt-out on a resumed session supersedes prior rules even if the
// caller also disabled new context preparation. A failed project check
// can leave the old omission digest in place while nested rules resume.
// Use the discovery boundary, independent of that digest, to withdraw once.
func (s *preparedState) withdrawRules(out []core.UserInput) []core.UserInput {
	if !s.opened || s.recent.Omitted() {
		return out
	}
	text := contextprep.WithdrawRules()
	s.remember(text)
	s.known[contextprep.InstructionsTopic] = omittedRulesVersion

	return append(out, contextMessage(text, omittedRulesVersion))
}

// A failed refresh must not supersede the last readable instructions.
func (s *preparedState) projectChange(out []core.UserInput, project projectRules) []core.UserInput {
	topic := contextprep.ProjectCheckTopic
	if project.err != nil {
		// A reset or interruption may have left only the baseline.
		// A patch refusal may have delivered the last readable rules
		// in a tool result that the next summary can discard.
		advice := "Keep the last known rules."
		if s.lastProject.text == "" && !s.recoverProject(project.shown, false) {
			advice = "No verified copy of the workspace instructions is available."
		}
		known := s.known[contextprep.InstructionsTopic]
		if last := s.lastProject; last.text != "" && (known == "" || known == refreshRequired) {
			out = s.change(out, contextprep.InstructionsTopic, last.version, last.text)
		}
		text := contextprep.Update(topic, "Could not refresh the workspace instructions. "+advice+" "+project.err.Error())
		s.remember(text)

		return s.change(out, topic, fingerprint(text), text)
	}
	if s.known[topic] != "" {
		text := contextprep.Update(topic, "The workspace instructions were checked successfully.")
		out = s.change(out, topic, fingerprint(text), text)
	}

	if s.known[contextprep.InstructionsTopic] == project.version {
		// A baseline-only digest was supplied by that run's host prompt.
		// It cannot vouch for a different prompt at resume.
		if project.inPrompt || s.lastProject.text != "" {
			return out
		}
		delete(s.known, contextprep.InstructionsTopic)
	}
	text := contextprep.Update(contextprep.InstructionsTopic, project.text)
	s.recordUpdate(text, project.version, 0)

	return s.change(out, contextprep.InstructionsTopic, project.version, text)
}

// remember keeps the live fingerprints aligned with the rules that
// compaction would preserve. A new task can still select an evicted rule.
func (s *preparedState) remember(text string) {
	s.recordUpdate(text, "", 0)
}

// withTaskRules puts the scoped corrections next to the inputs that
// caused them. A prior developer note (including a skill) stays on its
// own side of a rewind. Queued inputs that rewind together share a check.
func (s *preparedState) withTaskRules(out, messages []core.UserInput) []core.UserInput {
	if len(messages) == 0 {
		return s.pathRules(out, nil)
	}
	for len(messages) > 0 {
		if messages[0].Role == core.RoleDeveloper {
			out = append(out, messages[0])
			messages = messages[1:]

			continue
		}
		n := 1
		for n < len(messages) && messages[n].Role != core.RoleDeveloper {
			n++
		}
		out = s.pathRules(out, messages[:n])
		out = append(out, messages[:n]...)
		messages = messages[n:]
	}

	return out
}

// pathRules refreshes rules already loaded and adds those of explicit
// task paths. A deleted file supersedes its earlier text once.
func (s *preparedState) pathRules(out, messages []core.UserInput) []core.UserInput {
	// Check current targets first. Neither a full history nor a read
	// error in an unrelated old directory may mask their instructions.
	var paths []string
	var pending []pendingScope
	for _, m := range messages {
		mentioned := s.source.localPaths(taskPaths(m, s.source.servers...))
		if s.draft == nil && len(mentioned) > 0 {
			// A startup input can wait behind compaction before the
			// provider sees it. A live steer registers only at acceptance.
			pending = append(pending, pendingScope{id: m.ID, paths: mentioned})
		}
		paths = append(paths, mentioned...)
	}
	scope := s.source.Project.AtWorkspace(s.source.Workspace)
	checked := make(map[string]bool)
	current, currentErr := scope.RefreshKnownTasks(paths, nil, s.deliveredRule, checked)
	offset := 0
	for _, task := range pending {
		copy(task.paths, paths[offset:])
		offset += len(task.paths)
		s.pending.add(task.id, task.paths)
	}
	for _, rule := range current {
		out = s.directoryChange(out, rule)
	}
	previous := make(map[string]bool)
	for topic := range s.recent.Indices() {
		if dir, ok := strings.CutPrefix(topic, contextprep.DirectoryPrefix); ok && !checked[dir] {
			previous[dir] = true
		}
	}
	history, historyErr := s.refreshHistory(scope, slices.Sorted(maps.Keys(previous)), checked, currentErr)
	for _, rule := range history {
		if previous[rule.Directory] && s.known[contextprep.DirectoryPrefix+rule.Directory] == "" {
			continue // an earlier change evicted it
		}
		out = s.directoryChange(out, rule)
	}

	if currentErr != nil || historyErr != nil {
		out = s.restoreDirectories(out)
	}
	s.rememberPaths(paths)
	topic := contextprep.InstructionCheckTopic
	if currentErr == nil && historyErr == nil && s.known[topic] == "" {
		return out
	}
	text := contextprep.InstructionCheck(currentErr, historyErr)

	return s.change(out, topic, fingerprint(text), text)
}

func (s *preparedState) rememberPaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	if s.draft != nil {
		s.draft.paths = paths
		return
	}
	s.paths = slices.Concat(paths, s.paths)
	s.paths = s.paths[:min(len(s.paths), 128)]
}

// A live clear keeps only scopes on accepted, unanswered tasks. Identify
// them by the same workspace paths as discovery, without consulting the
// filesystem that just became unavailable. The refresh will replace a
// readable rule or a confirmed deletion before sending anything.
func (s *preparedState) carryPendingDirectories(prior map[string]ruleUpdate) {
	if s.source == nil || len(s.paths) == 0 || len(prior) == 0 {
		return
	}
	for _, topic := range slices.Sorted(maps.Keys(prior)) {
		dir := strings.TrimPrefix(topic, contextprep.DirectoryPrefix)
		rule := prior[topic]
		if rule.text == directoryUpdate(instructions.Rule{Directory: dir}) {
			continue
		}
		for _, path := range s.paths {
			if !filepath.IsAbs(path) {
				path = filepath.Join(s.source.Workspace, path)
			}
			if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
				s.recordUpdate(rule.text, rule.version, 0)
				s.known[topic] = refreshRequired

				break
			}
		}
	}
}

// A successful lookup, including a confirmed absence, already replaced
// its notice through directoryChange. Carry only the unresolved notices.
func (s *preparedState) restoreDirectories(out []core.UserInput) []core.UserInput {
	for _, topic := range slices.Sorted(maps.Keys(s.directoryRules)) {
		if s.known[topic] != refreshRequired {
			continue
		}
		rule := s.directoryRules[topic]
		s.recordUpdate(rule.text, rule.version, 0)
		out = s.change(out, topic, rule.version, rule.text)
	}

	return out
}

func (s *preparedState) directoryChange(out []core.UserInput, rule instructions.Rule) []core.UserInput {
	topic := contextprep.DirectoryPrefix + rule.Directory
	if rule.File == "" && s.known[topic] == "" && !s.deliveredRule(rule.Directory) {
		return out
	}
	text := directoryUpdate(rule)

	version := directoryVersion(rule, text)
	if coversRule(s.known[topic], version) {
		return out
	}

	s.recordUpdate(text, version, 0)

	return s.change(out, topic, version, text)
}
