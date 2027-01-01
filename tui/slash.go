// Slash commands: built-in local commands plus the declarative registry
// components publish via reg.publish (docs/WIRE.md). Core validates the
// spec, checkpoints the merged table to the store (kind "slash", id
// "slash"), and announces ev.catalog.updated on every change — the TUI
// reads store-first, follows the event live, and falls back to the
// catalog snapshot when the checkpoint is missing (older core).
//
// A registered command is a thin alias for a tool call: the TUI parses
// the command line against the declared params (positional values,
// name=value, bare bool flags), then issues a regular svc.<component>.call
// and renders the result as a meta block. Completion is UI-side only:
// Tab completes command names, inline "values" candidates, or fetches
// candidates from the param's source tool (resolved server-side through
// core.invoke so no client-side tool index is needed).
package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	sdk "niffler.dev/sdk"
)

// ---- wire shapes -----------------------------------------------------------

type slashSource struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
	// Field selects the completion value inside each result item when the
	// source tool returns objects (e.g. "nickname" for provider_list).
	Field string `json:"field,omitempty"`
}

type slashParam struct {
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Description string          `json:"description"`
	Source      *slashSource    `json:"source"`
	Default     json.RawMessage `json:"default"`
	Values      []string        `json:"values"`
}

type slashCommand struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Component   string           `json:"component"`
	Tool        string           `json:"tool"`
	Params      []slashParam     `json:"params"`
	builtin     bool             // UI-local command, not from the registry
	aliasOf     string           // built-in synonym of another command — never listed in /help
	run         localCommandFunc // UI-local handler; nil for plugin-registered commands
	subcommands []slashSubcommand
	// interactive marks a command that can open a picker or a form. Such a
	// command has no output text to hand to the model, so "?/command" refuses
	// it up front instead of opening the UI and asking about a blank screen
	// (ask.go). Declared here, where the command is declared once.
	interactive bool
}

// localCommandFunc handles a UI-local command. cmd is the invoking registry
// entry (aliases included) and argument is the command's text after its name
// — or after the subcommand name when a subcommand dispatched.
type localCommandFunc func(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd)

// slashSubcommand is a declared second-level command (/mcp add, /provider
// strip). The invoking entry's table is the only place it is written down:
// the declared `subcommand` enum, dispatch and validation all read it.
type slashSubcommand struct {
	name    string
	aliases []string
	run     localCommandFunc
}

// slashRegistry is the merged view of built-in and registered commands.
// Built-ins win on name collision (a plugin cannot shadow /help).
type slashRegistry struct {
	commands map[string]slashCommand
	order    []string
}

func newSlashRegistry() slashRegistry {
	reg := slashRegistry{commands: map[string]slashCommand{}}
	for _, cmd := range builtinSlashCommands() {
		reg.add(cmd)
	}
	return reg
}

func (r *slashRegistry) add(cmd slashCommand) {
	if _, taken := r.commands[cmd.Name]; taken {
		return
	}
	r.commands[cmd.Name] = cmd
	r.order = append(r.order, cmd.Name)
}

func (r slashRegistry) lookup(name string) (slashCommand, bool) {
	cmd, ok := r.commands[strings.TrimPrefix(name, "/")]
	return cmd, ok
}

// pluginCommands returns the registered (non-builtin) commands sorted by
// name, for /help.
func (r slashRegistry) pluginCommands() []slashCommand {
	names := make([]string, 0, len(r.order))
	for _, name := range r.order {
		if !r.commands[name].builtin {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	result := make([]slashCommand, 0, len(names))
	for _, name := range names {
		result = append(result, r.commands[name])
	}
	return result
}

// builtinSlashCommands describes the TUI's local commands for completion
// and /help; the behavior stays in executeLocalCommand. Sources reference
// tool names resolved server-side via core.invoke.
func builtinSlashCommands() []slashCommand {
	return []slashCommand{
		{Name: "new", Description: "start a new conversation", builtin: true, run: localNew, Params: []slashParam{
			{Name: "id", Kind: "string", Description: "optional conversation id"},
		}},
		{Name: "newsession", Description: "start a new conversation", builtin: true, aliasOf: "new", run: localNew, Params: []slashParam{
			{Name: "id", Kind: "string", Description: "optional conversation id"},
		}},
		{Name: "session", Description: "switch conversation", builtin: true, interactive: true, run: localSession, Params: []slashParam{
			{Name: "id", Kind: "string", Description: "conversation id",
				Source: &slashSource{Tool: "store.list", Args: map[string]any{"kind": "conversation"}, Field: "id"}},
		}},
		{Name: "sessions", Description: "switch conversation", builtin: true, interactive: true, aliasOf: "session", run: localSession, Params: []slashParam{
			{Name: "id", Kind: "string", Description: "conversation id",
				Source: &slashSource{Tool: "store.list", Args: map[string]any{"kind": "conversation"}, Field: "id"}},
		}},
		// The first argument is a nickname (completed from provider_list) or a
		// declared subcommand; only the nickname feeds completion, so Tab keeps
		// offering providers while /help and validation cover `strip`.
		{Name: "provider", Description: "choose the global provider", builtin: true, interactive: true, run: localProvider, subcommands: providerSubcommands, Params: []slashParam{
			{Name: "nickname", Kind: "string", Description: "provider nickname, environment, or strip [on|off]",
				Source: &slashSource{Tool: "provider.provider_list", Args: map[string]any{}, Field: "nickname"}},
		}},
		{Name: "providers", Description: "choose the global provider", builtin: true, interactive: true, aliasOf: "provider", run: localProvider, subcommands: providerSubcommands, Params: []slashParam{
			{Name: "nickname", Kind: "string",
				Source: &slashSource{Tool: "provider.provider_list", Args: map[string]any{}, Field: "nickname"}},
		}},
		{Name: "model", Description: "choose this conversation's model", builtin: true, interactive: true, run: localModel, Params: []slashParam{
			{Name: "id", Kind: "string", Description: "model id or 'default'"},
		}},
		{Name: "models", Description: "choose this conversation's model", builtin: true, interactive: true, aliasOf: "model", run: localModel, Params: []slashParam{
			{Name: "id", Kind: "string", Description: "model id or 'default'"},
		}},
		{Name: "connect", Description: "store a provider connection", builtin: true, interactive: true, run: localConnect},
		{Name: "lsp", Description: "manage language-server registry entries", builtin: true, interactive: true, run: localLsp, subcommands: lspSubcommands, Params: []slashParam{
			{Name: "subcommand", Kind: "enum", Values: subcommandNames(lspSubcommands)},
		}},
		{Name: "config", Description: "browse and edit declared settings", builtin: true, interactive: true, run: localConfig, Params: []slashParam{
			{Name: "domain", Kind: "string", Description: "configuration domain (omit to browse them all)",
				Source: &slashSource{Tool: "config.config_list", Field: "domain"}},
		}},
		{Name: "plugin", Description: "browse, install and manage plugins", builtin: true, interactive: true, run: localPlugin, Params: []slashParam{
			{Name: "action", Kind: "enum", Values: []string{"browse", "search", "install"}},
		}},
		{Name: "processes", Description: "show and manage background processes", builtin: true, interactive: true, run: localProcesses},
		{Name: "tasks", Description: "fleet inbox: work submitted to remote instances and how it went; /tasks <jobId> shows one report", builtin: true, run: localTasks, Params: []slashParam{
			{Name: "jobId", Kind: "string", Description: "optional task id — its bounded report from the peer"},
		}},
		{Name: "inbox", Description: "fleet inbox: work submitted to remote instances and how it went", builtin: true, aliasOf: "tasks", run: localTasks},
		{Name: "mcp", Description: "manage external MCP servers", builtin: true, interactive: true, run: localMcp, subcommands: mcpSubcommands, Params: []slashParam{
			{Name: "subcommand", Kind: "enum", Values: subcommandNames(mcpSubcommands)},
			{Name: "name", Kind: "string", Description: "server name",
				Source: &slashSource{Tool: "mcp.mcp_servers", Args: map[string]any{}, Field: "name"}},
		}},
		{Name: "status", Description: "show provider/model/context details", builtin: true, run: localStatus},
		// /name rewrites the conversation header's title (core's title op),
		// replacing the auto-truncated first-message title — the /session
		// browser's search matches it.
		{Name: "name", Description: "set this conversation's name (shows the current one without an argument)", builtin: true, run: localName, Params: []slashParam{
			{Name: "name", Kind: "string", Description: "the new session name"},
		}},
		// /copy puts the last assistant reply on the clipboard (the same
		// path drag selection uses, clipboard.go) — for pasting a reply out
		// of band.
		{Name: "copy", Description: "copy the last assistant reply to the clipboard", builtin: true, run: localCopy},
		// Favorites are provider/model combos (favorites.go) stored as one
		// ordered store document; ctrl+x rotates them.
		{Name: "fav", Description: "list favorite provider/model combos; add marks the current one, rm <n> removes, <n> applies", builtin: true, run: localFav, Params: []slashParam{
			{Name: "subcommand", Kind: "enum", Values: []string{"add", "rm"}},
			{Name: "n", Kind: "string", Description: "favorite number from the list (1 = first)"},
		}},
		// Conversation statistics from the store's message documents — the
		// native, approval-free version of the console-tool-usage fabric
		// program (info.go): roles, tool calls, result sizes, token sums.
		{Name: "info", Description: "conversation statistics: messages, tool calls, result sizes; /info <id> inspects another conversation", builtin: true, run: localInfo, Params: []slashParam{
			{Name: "id", Kind: "string", Description: "conversation id (default: this one)",
				Source: &slashSource{Tool: "store.list", Args: map[string]any{"kind": "conversation"}, Field: "id"}},
		}},
		{Name: "doctor", Description: "run health checks", Component: "core", Tool: "doctor", builtin: true, run: localDoctor, Params: []slashParam{
			{Name: "deep", Kind: "bool", Description: "run thorough live probes"},
		}},
		{Name: "export", Description: "export the current provider request as pretty-printed JSON; optionally write it to a file", builtin: true, run: localExport, Params: []slashParam{
			{Name: "path", Kind: "string", Description: "optional output path, relative to the conversation workspace"},
		}},
		{Name: "compact", Description: "compact this conversation now: replace older history with a checkpoint", builtin: true, run: localCompact},
		// /expert is the human's side of the advisory peer (expert.go): arm or
		// stop a follow for THIS conversation (/expert on|off), turn automatic
		// following on or off (/expert auto on|off), or read the state; a bare
		// /expert is the readout, /expert config opens the settings domain.
		{Name: "expert", Description: "advisory peer: on/off for this conversation, auto on/off, status, config", builtin: true, run: localExpert, subcommands: expertSubcommands, Params: []slashParam{
			{Name: "subcommand", Kind: "enum", Values: subcommandNames(expertSubcommands)},
			{Name: "state", Kind: "enum", Values: []string{"on", "off"}, Description: "for 'auto': follow eligible conversations automatically"},
		}},
		{Name: "approvals", Description: "show or set this conversation's approval gate (ask/auto); auto grants every gated tool without asking", builtin: true, run: localApprovals, Params: []slashParam{
			{Name: "mode", Kind: "enum", Values: []string{"ask", "auto"}, Description: "empty = show the current mode"},
		}},
		// /roots is the audit and the control for the conversation's working
		// set: a bare call reports the primary workspace and every granted
		// root, `add`/`remove` change the grants. A grant widens what tools
		// accept and what the write fence admits, so it needs a readback the
		// human can check and a way back out (workspace.go).
		{Name: "roots", Description: "show the conversation workspace and granted roots; add/remove a root", builtin: true, run: localRoots, subcommands: rootsSubcommands, Params: []slashParam{
			{Name: "subcommand", Kind: "enum", Values: subcommandNames(rootsSubcommands)},
			{Name: "path", Kind: "string", Description: "directory to grant or revoke (empty = show the current set)"},
		}},
		// /workspace reports where the conversation works (and its git shape),
		// and repins it while the conversation is still pristine — the control
		// for the launch directory this client pins at birth. Distinct from
		// /roots: the workspace is the primary root (immutable once turns
		// exist, and what relative paths resolve against), while /roots grants
		// EXTRA roots on top of it.
		{Name: "worktree", Description: "inspect worktrees; add NAME [--fork], merge, rm PATH, close", builtin: true, run: localWorktree, Params: []slashParam{
			{Name: "subcommand", Kind: "enum", Values: []string{"add", "new", "merge", "rm", "close"}},
			{Name: "name", Kind: "string"},
		}},
		{Name: "workspace", Description: "show the conversation workspace; repin it before the first turn", builtin: true, run: localWorkspace, Params: []slashParam{
			{Name: "path", Kind: "string", Description: "new workspace directory (empty = show the current one)"},
		}},
		{Name: "components", Description: "show what this conversation can call", builtin: true, run: localComponents, Params: []slashParam{
			{Name: "filter", Kind: "enum", Values: []string{"all", "direct", "discovered", "undiscovered", "unknown"}},
		}},
		{Name: "discover", Description: "append component schemas to this conversation", builtin: true, run: localDiscover, Params: []slashParam{
			{Name: "target", Kind: "string", Description: "component name, or tool=NAME"},
		}},
		{Name: "recall", Description: "search this conversation's history", builtin: true, run: localRecall, Params: []slashParam{
			{Name: "query", Kind: "string", Description: "words to find, matched as token prefixes"},
		}},
		// Snippets are alt+drag selections stored as kind "snippet" store
		// documents (snippets.go); the model reads the same documents via
		// the store's own tools, so the collection has one home.
		{Name: "snippets", Description: "list snippets collected with alt+drag; show/ins/del <n> act on one", builtin: true, run: localSnippets, Params: []slashParam{
			{Name: "subcommand", Kind: "enum", Values: []string{"show", "ins", "del"}},
			{Name: "n", Kind: "string", Description: "entry number from the list (1 = newest)"},
		}},
		{Name: "toolset", Description: "choose toolset for new conversations; default clears", builtin: true, interactive: true, run: localProfile},
		// Agent definitions are the birth identity for conversations started
		// from here on: a persona to speak as, a toolset, and the model and
		// budgets that freeze with them. Client state like /toolset — a
		// selection never rewrites a conversation that already exists.
		{Name: "agent", Description: "choose the agent definition for new conversations; none clears", builtin: true, interactive: true, run: localAgent},
		// /skills is declared here rather than left to the skills component's
		// own registration (skills.go): the component's command routes to
		// skill_list and prints JSON, which is unusable as a menu, cannot show
		// what is already loaded, and offers no way to load. A built-in shadows
		// a component command by design.
		{Name: "skills", Description: "browse skills, see which are loaded, and load one", builtin: true, interactive: true, run: localSkills},
		{Name: "profile", Description: "legacy alias for /toolset", builtin: true, interactive: true, aliasOf: "toolset", run: localProfile},
		{Name: "mouse", Description: "wheel scrolling and drag selection", builtin: true, run: localMouse, Params: []slashParam{
			{Name: "state", Kind: "enum", Values: []string{"on", "off"}},
		}},
		{Name: "cards", Description: "background shading behind tool runs", builtin: true, run: localCards, Params: []slashParam{
			{Name: "state", Kind: "enum", Values: []string{"on", "off"}},
		}},
		{Name: "theme", Description: "choose the UI color theme", builtin: true, interactive: true, run: localTheme, Params: []slashParam{
			{Name: "name", Kind: "string", Description: "theme name (empty opens the picker)", Values: themeNames},
		}},
		{Name: "locale", Description: "switch the UI language", builtin: true, run: localLocale, Params: []slashParam{
			{Name: "lang", Kind: "enum", Values: []string{"en", "zh", "zh-TW"}},
		}},
		{Name: "niffler", Description: "list instances or switch to NAME; next rotates (remote targets only)", builtin: true, interactive: true, run: localNiffler},
		{Name: "restart", Description: "restart the client (picks up a rebuilt binary)", builtin: true, run: localRestart},
		{Name: "quit", Description: "quit the client", builtin: true, run: localQuit},
		// User-defined aliases: /alias <name> <prompt> defines a prompt
		// shortcut, /alias add <name> cli call … a tool invocation (see
		// alias.go). The declared subcommands drive dispatch, Tab completion
		// and the `subcommand` enum; a bare /alias name is the add sugar.
		{Name: "alias", Description: "define prompt shortcuts or cli call tool aliases", builtin: true, run: localAlias, subcommands: aliasSubcommands(), Params: []slashParam{
			{Name: "subcommand", Kind: "enum", Values: subcommandNames(aliasSubcommands())},
			{Name: "name", Kind: "string", Description: "alias name"},
			{Name: "prompt", Kind: "string", Description: "prompt sent as a turn, or a cli call <tool> '<json>' command"},
		}},
		{Name: "help", Description: "show this help", builtin: true, run: localHelp},
		{Name: "?", Description: "show this help", builtin: true, aliasOf: "help", run: localHelp},
	}
}

// mcpSubcommands are /mcp's declared subcommands. The entry references this
// table for its `subcommand` enum, for dispatch, and for Tab completion, so
// the accepted set cannot drift from the documented one.
// lspSubcommands are /lsp's declared subcommands.
var lspSubcommands = []slashSubcommand{
	{name: "add", run: lspAdd},
	{name: "edit", run: lspEdit},
	{name: "remove", run: lspRemove},
}

var mcpSubcommands = []slashSubcommand{
	{name: "add", run: mcpAdd},
	{name: "edit", run: mcpEdit},
	{name: "on", run: mcpOn},
	{name: "off", run: mcpOff},
	{name: "refresh", run: mcpRefresh},
	{name: "search", aliases: []string{"s"}, run: mcpSearch},
}

// providerSubcommands are /provider's: `environment` (and its `env` alias)
// picks the environment fallback, `strip` toggles model-id prefix stripping.
var providerSubcommands = []slashSubcommand{
	{name: "environment", aliases: []string{"env"}, run: providerEnvironment},
	{name: "strip", run: providerStrip},
}

// builtinCommand looks up a built-in by name, aliases included. Dispatch
// reads the same registry that Tab completion and /help do, so a local
// command is declared exactly once.
func builtinCommand(name string) (slashCommand, bool) {
	for _, cmd := range builtinSlashCommands() {
		if cmd.Name == name {
			return cmd, true
		}
	}
	return slashCommand{}, false
}

// helpCommands returns the built-ins /help lists: registry order (declaration
// order is display order) with aliases skipped — the listing names the
// canonical command only.
func (r slashRegistry) helpCommands() []slashCommand {
	var commands []slashCommand
	for _, name := range r.order {
		if cmd := r.commands[name]; cmd.builtin && cmd.aliasOf == "" {
			commands = append(commands, cmd)
		}
	}
	return commands
}

// subcommandNames are the declared subcommand names (aliases excluded), for a
// command's `subcommand` enum.
func subcommandNames(subs []slashSubcommand) []string {
	names := make([]string, 0, len(subs))
	for _, sub := range subs {
		names = append(names, sub.name)
	}
	return names
}

// localSubcommand resolves a subcommand name or one of its aliases.
func (c slashCommand) localSubcommand(name string) (slashSubcommand, bool) {
	for _, sub := range c.subcommands {
		if sub.name == name || containsStr(sub.aliases, name) {
			return sub, true
		}
	}
	return slashSubcommand{}, false
}

// paramByName resolves a declared parameter of the command.
func (c slashCommand) paramByName(name string) (slashParam, bool) {
	for _, p := range c.Params {
		if p.Name == name {
			return p, true
		}
	}
	return slashParam{}, false
}

// usage renders a command's declared arguments, for /help lines that have
// no catalog entry: inline-value params as [a|b], bools as [flag], free
// text as <name>.
func (c slashCommand) usage() string {
	var parts []string
	for _, p := range c.Params {
		switch {
		case p.Kind == "bool":
			parts = append(parts, "["+p.Name+"]")
		case len(p.Values) > 0:
			parts = append(parts, "["+strings.Join(p.Values, "|")+"]")
		default:
			parts = append(parts, "<"+p.Name+">")
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " " + strings.Join(parts, " ")
}

// ---- loading ---------------------------------------------------------------

// slashTableMsg carries the merged slash registry: the store checkpoint
// first, falling back to the catalog snapshot when the checkpoint is
// missing (older core without checkpointing).
type slashTableMsg struct {
	Commands []slashCommand
	Err      error
}

// loadSlashTable loads the slash registry store-first (kind "slash",
// id "slash"), falling back to the live catalog snapshot.
func loadSlashTable(comp *sdk.Component) ([]slashCommand, error) {
	var checkpoint struct {
		OK    bool `json:"ok"`
		Value struct {
			Commands []slashCommand `json:"commands"`
		} `json:"value"`
	}
	err := requestInto(comp, "store", "get", map[string]any{
		"kind": "slash", "id": "slash",
	}, &checkpoint)
	if err == nil && checkpoint.OK {
		return checkpoint.Value.Commands, nil
	}

	// Fallback: derive the table from the live catalog snapshot. This is
	// the authoritative view; the store read above is just the preferred
	// (single-call) path.
	var snapshot struct {
		Components []struct {
			Name  string         `json:"name"`
			Slash []slashCommand `json:"slash"`
		} `json:"components"`
	}
	if err := requestInto(comp, "core", "catalog", map[string]any{"op": "snapshot"}, &snapshot); err != nil {
		return nil, err
	}
	var commands []slashCommand
	for _, comp := range snapshot.Components {
		for _, cmd := range comp.Slash {
			cmd.Component = comp.Name
			commands = append(commands, cmd)
		}
	}
	return commands, nil
}

func loadSlashTableCmd(comp *sdk.Component) tea.Cmd {
	return func() tea.Msg {
		commands, err := loadSlashTable(comp)
		return slashTableMsg{Commands: commands, Err: err}
	}
}

// catalogUpdatedMsg signals ev.catalog.updated: components registered or
// departed, so the slash registry (and its store checkpoint) changed.
type catalogUpdatedMsg struct{}

func (m *model) mergeSlashRegistry(commands []slashCommand) {
	reg := newSlashRegistry()
	for _, cmd := range commands {
		if cmd.Component == "" || cmd.Tool == "" || cmd.Name == "" {
			continue // core-validated, but never trust the wire blindly
		}
		reg.add(cmd)
	}
	m.slash = reg
}

// ---- completion ------------------------------------------------------------

// slashCompleteState is the Tab-completion UI: the partial word being
// completed, the candidates, and the highlighted one. Rendered as a dim
// line above the input; Tab cycles, anything else dismisses.
type slashCompleteState struct {
	active     bool
	loading    bool
	prefix     string   // input text before the token being completed
	token      string   // partial word being completed
	candidates []string // full completion strings for the token
	extra      []string // declared candidates (subcommands) merged with a source's values
	index      int      // highlighted candidate
}

func (m *model) dismissSlashComplete() {
	m.slashComp = slashCompleteState{}
	m.layout()
}

// handleSlashTab processes Tab in chat mode while the input starts with
// "/". It advances the completion: first press computes and shows
// candidates (filling the first), further presses cycle. A single
// candidate fills immediately without a list. Returns whether the key was
// consumed (false: the textarea owns the Tab).
func (m model) handleSlashTab(backward bool) (model, tea.Cmd) {
	value := m.input.Value()
	if !strings.HasPrefix(strings.TrimSpace(value), "/") {
		return m, nil
	}
	if m.slashComp.active {
		if len(m.slashComp.candidates) == 0 {
			return m, nil
		}
		if backward {
			m.slashComp.index = (m.slashComp.index - 1 + len(m.slashComp.candidates)) % len(m.slashComp.candidates)
		} else {
			m.slashComp.index = (m.slashComp.index + 1) % len(m.slashComp.candidates)
		}
		m.applySlashCandidate()
		return m, nil
	}

	prefix, token, candidates, source, first, loading := m.slashCandidates(value)
	if loading {
		// Value candidates come from a source tool; show a placeholder
		// while the request is in flight. Declared subcommands of the
		// command join the fetched values when this is the first slot.
		var extra []string
		if cmd, ok := m.slash.lookup(strings.Fields(value)[0]); ok && first {
			extra = m.subcommandTokens(cmd)
		}
		m.slashComp = slashCompleteState{active: true, loading: true, prefix: prefix, token: token, extra: extra}
		m.layout()
		return m, m.slashSourceCmd(source, token)
	}
	if len(candidates) == 0 {
		return m, nil
	}
	filtered := filterSlashCandidates(candidates, token)
	if len(filtered) == 0 {
		return m, nil
	}
	if len(filtered) == 1 {
		// A single candidate: fill it directly, no list.
		m.input.SetValue(prefix + filtered[0])
		m.input.CursorEnd()
		return m, nil
	}
	m.slashComp = slashCompleteState{active: true, prefix: prefix, token: token, candidates: filtered}
	m.applySlashCandidate()
	m.layout()
	return m, nil
}

func (m *model) applySlashCandidate() {
	if m.slashComp.index < 0 || m.slashComp.index >= len(m.slashComp.candidates) {
		return
	}
	m.input.SetValue(m.slashComp.prefix + m.slashComp.candidates[m.slashComp.index])
	m.input.CursorEnd()
}

// dedupeSorted returns the values without duplicates, sorted.
func dedupeSorted(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func filterSlashCandidates(candidates []string, token string) []string {
	var out []string
	for _, c := range candidates {
		if strings.HasPrefix(c, token) {
			out = append(out, c)
		}
	}
	return out
}

// slashCandidates computes what a Tab press should complete for the
// current input: the command word, or an argument of a known command.
// It returns the text before the token being completed (prefix), the
// partial token, and either inline candidates or a source to fetch
// them from (loading = source fetch needed). first reports that the token
// addresses the command's first positional slot, which is where declared
// subcommands compete with the param's own values.
func (m model) slashCandidates(value string) (prefix, token string, candidates []string, source *slashSource, first, loading bool) {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return value, "", nil, nil, false, false
	}
	word := fields[0]
	if len(fields) == 1 && !strings.HasSuffix(value, " ") {
		// Completing the command name itself.
		partial := strings.TrimPrefix(word, "/")
		// Registry names plus user-defined aliases (alias.go), so a defined
		// alias completes like any built-in.
		return "/", partial, m.completionNames(), nil, false, false
	}

	cmd, ok := m.slash.lookup(word)
	if !ok {
		return "", "", nil, nil, false, false
	}
	// Complete an argument: the current token is the trailing partial word
	// (empty when the user just typed a space). Walk the preceding fields
	// to find which declared param this token addresses.
	consumed := map[string]bool{}
	positional := 0
	for _, f := range fields[1:] {
		if name, _, named := strings.Cut(f, "="); named {
			consumed[name] = true
		} else if p, isBool := m.slashParamByName(cmd, f); isBool && p.Kind == "bool" {
			consumed[f] = true // bare bool flag
		} else {
			positional++
		}
	}
	// The current token: trailing text after the last space. Completing a
	// fresh argument (trailing space) advances one positional slot.
	lastSpace := strings.LastIndex(value, " ")
	if lastSpace < 0 {
		return "", "", nil, nil, false, false
	}
	token = value[lastSpace+1:]
	prefix = value[:lastSpace+1]
	if token == "" && strings.HasSuffix(value, " ") {
		positional++
	}

	// Positional: the n-th (1-based) non-bool param. first is true only when
	// the addressed param is the command's first positional slot — the slot
	// declared subcommands share (/provider environment|strip).
	slot := 0
	for _, p := range cmd.Params {
		if p.Kind == "bool" {
			continue
		}
		slot++
		if positional == 1 {
			first = slot == 1
			if p.Source != nil {
				return prefix, token, nil, p.Source, first, true
			}
			if len(p.Values) > 0 {
				return prefix, token, p.Values, nil, first, false
			}
			return "", "", nil, nil, first, false
		}
		positional--
	}
	return "", "", nil, nil, false, false
}

// subcommandTokens returns a command's declared subcommand tokens (names and
// aliases) for the slot being completed, so Tab offers them next to a sourced
// param's fetched values — /provider completes environment/strip and the
// provider nicknames from provider_list.
func (m model) subcommandTokens(cmd slashCommand) []string {
	var out []string
	for _, sub := range cmd.subcommands {
		out = append(out, sub.name)
		out = append(out, sub.aliases...)
	}
	return out
}

func (m model) slashParamByName(cmd slashCommand, name string) (slashParam, bool) {
	for _, p := range cmd.Params {
		if p.Name == name {
			return p, true
		}
	}
	return slashParam{}, false
}

// slashSourceMsg carries completion values fetched from a param's source
// tool. Stale results (the user kept typing, or restarted completion) are
// dropped by matching the token they were requested for.
type slashSourceMsg struct {
	Token  string
	Values []string
	Err    error
}

// applySlashSource folds a fetched completion-value list into the active
// completion state: a single candidate fills directly, several open the
// candidate list with the first highlighted, errors dismiss with a note.
func (m *model) applySlashSource(msg slashSourceMsg) {
	if !m.slashComp.active || m.slashComp.token != msg.Token {
		return // stale result for an abandoned completion
	}
	m.slashComp.loading = false
	if msg.Err != nil {
		m.contextNote = msg.Err.Error()
		m.dismissSlashComplete()
		return
	}
	values := append(append([]string(nil), m.slashComp.extra...), msg.Values...)
	values = dedupeSorted(values) // deterministic cycling regardless of source order
	m.slashComp.candidates = filterSlashCandidates(values, msg.Token)
	if len(m.slashComp.candidates) == 0 {
		m.dismissSlashComplete()
		return
	}
	if len(m.slashComp.candidates) == 1 {
		m.input.SetValue(m.slashComp.prefix + m.slashComp.candidates[0])
		m.input.CursorEnd()
		m.dismissSlashComplete()
		return
	}
	m.slashComp.index = 0
	m.applySlashCandidate()
}

func (m model) slashSourceCmd(source *slashSource, token string) tea.Cmd {
	return func() tea.Msg {
		var raw json.RawMessage
		err := requestInto(m.comp, "core", "invoke", map[string]any{
			"tool":      source.Tool,
			"arguments": source.Args,
		}, &raw)
		if err != nil {
			return slashSourceMsg{Token: token, Err: err}
		}
		return slashSourceMsg{Token: token, Values: extractCompletionValues(raw, source.Field)}
	}
}

// extractCompletionValues turns a source tool's result into candidate
// strings: an object's items (id or a chosen field), an array of strings
// or {id} objects, a plain value, or nothing.
func extractCompletionValues(raw json.RawMessage, field string) []string {
	var node any
	if err := json.Unmarshal(raw, &node); err != nil {
		return nil
	}
	var out []string
	add := func(v string) {
		if v != "" {
			out = append(out, v)
		}
	}
	switch n := node.(type) {
	case []any:
		for _, item := range n {
			switch it := item.(type) {
			case string:
				add(it)
			case map[string]any:
				if field != "" {
					if v, ok := it[field].(string); ok {
						add(v)
					}
				} else if v, ok := it["id"].(string); ok {
					add(v)
				}
			}
		}
	case map[string]any:
		if items, ok := n["items"].([]any); ok {
			return extractCompletionValues(mustJSON(items), field)
		}
		if field != "" {
			if v, ok := n[field].(string); ok {
				add(v)
			}
		}
	case string:
		add(n)
	}
	sort.Strings(out)
	return out
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// slashCompletionView renders the candidate list above the input, like
// the reverse-i-search line: dim candidates, active one highlighted.
func (m model) slashCompletionView() string {
	state := m.slashComp
	if state.loading {
		return metaStyle.Render(truncate(t(m.loc, "slash.completing", state.token), max(1, m.width-1)))
	}
	if !state.active || len(state.candidates) == 0 {
		return ""
	}
	var b strings.Builder
	for i, c := range state.candidates {
		if i > 0 {
			b.WriteString("  ")
		}
		if i == state.index {
			b.WriteString(activeSlashStyle.Render(c))
		} else {
			b.WriteString(metaStyle.Render(c))
		}
	}
	return metaStyle.Render("▸ ") + truncate(b.String(), max(1, m.width-3))
}

// ---- execution -------------------------------------------------------------

// executeSlashCommand runs a registered slash command: parse the command
// line against the declared params and issue the target tool call. Errors
// are rendered as error blocks; the result lands as a meta block.
func (m model) executeSlashCommand(cmd slashCommand, rawArgs string) (tea.Model, tea.Cmd) {
	args, err := parseSlashArgs(cmd, rawArgs)
	if err != nil {
		m.addBlock(blockError, "/"+cmd.Name+": "+err.Error())
		m.syncViewport(true)
		return m, nil
	}
	m.addBlock(blockMeta, "→ /"+cmd.Name+slashArgText(rawArgs))
	m.syncViewport(true)
	return m, m.slashCallCmd(cmd, args)
}

// slashArgText renders the argument part of the "→ /cmd …" meta line with
// a separating space when arguments are present.
func slashArgText(rawArgs string) string {
	trimmed := strings.TrimSpace(rawArgs)
	if trimmed == "" {
		return ""
	}
	return " " + trimmed
}

func (m model) slashCallCmd(cmd slashCommand, args map[string]any) tea.Cmd {
	session := m.session // guard: the result must belong to the conversation it was invoked in
	// The tool's OWN declared budget, not the control-plane norm: `/doctor`
	// fans out to every component's self test (10s each, sequential) and
	// completes in ~12s on a quick run, so waiting the flat 10s reported
	// "core.doctor: context deadline exceeded" while core was still working.
	// A tool that says how long it needs is believed.
	timeout := m.toolTimeouts.budget(cmd.Tool)
	return func() tea.Msg {
		var result json.RawMessage
		err := requestIntoTimeout(m.comp, cmd.Component, cmd.Tool, args, &result, timeout)
		return slashResultMsg{Name: cmd.Name, Session: session, Result: result, Err: err}
	}
}

// slashResultMsg carries a registered command's tool result for display.
type slashResultMsg struct {
	Name    string
	Session string // conversation id at invocation time (userMessage guard)
	Result  json.RawMessage
	Err     error
	Profile *string // non-nil after a validated /profile selection
}

func (m *model) applySlashResult(msg slashResultMsg) tea.Cmd {
	if msg.Err == nil && msg.Profile != nil {
		m.toolProfile = *msg.Profile
	}
	if msg.Err != nil {
		m.addBlock(blockError, "/"+msg.Name+" failed: "+msg.Err.Error())
		m.syncViewport(true)
		return nil
	}
	// userMessage convention (docs/WIRE.md): a result carrying userMessage
	// asks the client to put that text into the conversation as a USER
	// message (MCP prompt templates). The guard matches the web UI: a
	// session switch while the tool call was in flight drops the result.
	if message := slashUserMessage(msg.Result); message != "" {
		// The command brought its own prompt, so a "?/command" ask (ask.go)
		// closes here instead of synthesizing one: the command's wording wins,
		// and the model is asked exactly once.
		m.ask = askState{}
		m.addBlock(blockMeta, formatSlashResult(msg.Result))
		if msg.Session != m.session {
			m.addBlock(blockError, t(m.loc, "slash.conversationChanged"))
			m.syncViewport(true)
			return nil
		}
		if m.busy {
			// Mid-turn: steer the rendered prompt into the live turn (the
			// same path Enter uses for typed input while busy).
			m.addBlock(blockUser, "Steer: "+message)
			m.layout()
			m.syncViewport(true)
			return m.sendSteer(message)
		}
		// Idle: run it as an ordinary user turn.
		m.busy = true
		m.hadAssistant = false
		m.assistantIdx = -1
		m.thinkingIdx = -1
		m.setStreaming(false)
		m.roundClosed = false
		m.addBlock(blockUser, message)
		m.layout()
		m.syncViewport(true)
		return tea.Batch(m.sendTurn(message, nil), m.armSpinner())
	}
	// The exec meta line (→ /cmd args) directly above already names the
	// command; the result block carries only the formatted payload.
	m.addBlock(blockMeta, formatSlashResult(msg.Result))
	m.syncViewport(true)
	return nil
}

// slashUserMessage extracts the userMessage field of a tool result (the
// rendered prompt text that should enter the conversation as a user
// message). Empty when absent or blank.
func slashUserMessage(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var probe struct {
		UserMessage string `json:"userMessage"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return ""
	}
	return strings.TrimSpace(probe.UserMessage)
}

// formatSlashResult renders a registered command's tool result for the
// result meta block: a JSON string passes through, an object's "text"
// (the LLM-facing rendering) or "summary" field (the plugins' crafted
// human-first one-liner, e.g. synthetic_usage) is shown verbatim, anything
// else pretty-prints as JSON. Raw compact dumps stay only as the fallback —
// result rendering is the UI's business (docs/WIRE.md).
func formatSlashResult(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var probe any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return compactJSON(raw) // not JSON — show it compacted as before
	}
	if s, ok := probe.(string); ok {
		return s // JSON string result: show unquoted
	}
	if obj, ok := probe.(map[string]any); ok {
		if s, ok := obj["text"].(string); ok && s != "" {
			return s
		}
		if s, ok := obj["summary"].(string); ok && s != "" {
			return s
		}
	}
	pretty, err := json.MarshalIndent(probe, "", "  ")
	if err != nil {
		return compactJSON(raw)
	}
	out := string(pretty)
	if len(out) > 2000 {
		out = out[:2000] + "…"
	}
	return out
}

// parseSlashArgs builds the tool-call arguments object from a command
// line: positional values fill non-bool params in declaration order,
// name=value sets params by name, a bare bool-param name is a true flag.
// Declared defaults apply to params the user omitted.
func parseSlashArgs(cmd slashCommand, rawArgs string) (map[string]any, error) {
	args := map[string]any{}
	byName := map[string]slashParam{}
	for _, p := range cmd.Params {
		byName[p.Name] = p
	}
	positional := 0
	nextPositional := func() (slashParam, bool) {
		for positional < len(cmd.Params) {
			p := cmd.Params[positional]
			positional++
			if p.Kind != "bool" {
				return p, true
			}
		}
		return slashParam{}, false
	}
	for _, tok := range strings.Fields(rawArgs) {
		var name, val string
		if i := strings.Index(tok, "="); i >= 0 {
			name, val = tok[:i], tok[i+1:]
			if _, ok := byName[name]; !ok {
				return nil, fmt.Errorf("unknown argument %q", name)
			}
		} else if p, ok := byName[tok]; ok && p.Kind == "bool" {
			name, val = tok, "true"
		} else {
			p, ok := nextPositional()
			if !ok {
				return nil, fmt.Errorf("too many arguments (declared: %d)", len(cmd.Params))
			}
			name, val = p.Name, tok
		}
		p := byName[name]
		value, err := coerceSlashValue(p, val)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.Name, err)
		}
		args[p.Name] = value
	}
	for _, p := range cmd.Params {
		if _, ok := args[p.Name]; ok || len(p.Default) == 0 {
			continue
		}
		var def any
		if err := json.Unmarshal(p.Default, &def); err == nil {
			args[p.Name] = def
		}
	}
	return args, nil
}

func coerceSlashValue(p slashParam, val string) (any, error) {
	switch p.Kind {
	case "bool":
		switch strings.ToLower(val) {
		case "true", "on", "yes", "1":
			return true, nil
		case "false", "off", "no", "0":
			return false, nil
		}
		return nil, fmt.Errorf("expected on/off")
	case "int":
		n, err := strconv.Atoi(val)
		if err != nil {
			return nil, fmt.Errorf("expected a number")
		}
		return n, nil
	default:
		if len(p.Values) > 0 && !containsStr(p.Values, val) {
			return nil, fmt.Errorf("expected one of %s", strings.Join(p.Values, ", "))
		}
		return val, nil
	}
}

func containsStr(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

// suggestSlash builds a "did you mean" hint from registry names: prefix
// matches first, then near-misses by edit distance (typos like /deply).
// Empty when nothing is close.
func suggestSlash(reg slashRegistry, name string) string {
	var matches []string
	seen := map[string]bool{}
	add := func(candidate string) {
		if !seen[candidate] && len(matches) < 3 {
			seen[candidate] = true
			matches = append(matches, candidate)
		}
	}
	for _, candidate := range reg.order {
		if strings.HasPrefix(candidate, name) {
			add(candidate)
		}
	}
	if len(matches) < 3 {
		for _, candidate := range reg.order {
			if candidate != name && editDistance(candidate, name) <= 2 {
				add(candidate)
			}
		}
	}
	if len(matches) == 0 {
		return " (try /help)"
	}
	for i := range matches {
		matches[i] = "/" + matches[i]
	}
	return " — did you mean " + strings.Join(matches, ", ")
}

// editDistance is the classic Levenshtein distance (insert/delete/substitute
// at cost 1). Small command names make this cheap.
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
