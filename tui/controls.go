package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// switchSession resets the model for a different conversation (session) id:
// clears the transcript, per-session state (sent-message history, model
// override, runtime, approvals) and input, then reloads the new session's
// sent-message history. The caller must re-bootstrap (bootstrapBackendCmd)
// and replay the stored transcript (switchSessionWithHistory) to repopulate
// provider/model/runtime and show the previous messages.
func (m model) switchSession(id string) model {
	// Snapshot the outgoing conversation's usage counters and restore the
	// incoming one's (zero on first visit), so the header stats stay stable
	// across switches.
	if m.usageCache == nil {
		m.usageCache = map[string]usageTotals{}
	}
	m.usageCache[m.session] = m.usageSnapshot()
	m.session = id
	if m.gate != nil {
		m.gate.setSessions(id, m.agents)
	}
	m.restoreUsage(m.usageCache[id])
	m.cwd = m.initialWorkspace()
	// Remember the active conversation so a restart resumes it (explicit
	// -session/NIF_SESSION still win at startup). Keyed by bus URL + the
	// TUI's launch directory: different projects do not resume each other.
	persistSession(m.instanceStateScope(), m.launchDir, id)
	m.blocks = nil
	m.markTranscriptDirty()
	m.renderFrom = 0
	m.flushPending = false
	m.assistantIdx = -1
	m.thinkingIdx = -1
	m.hadAssistant = false
	m.busy = false
	m.stopArmed = false
	m.stopping = false
	m.turnEndRendered = false
	m.setStreaming(false)
	m.roundClosed = false
	m.renderTimerActive = false
	m.contextNote = ""
	m.modelOverride = ""
	m.thinkingEffort = ""
	m.runtime = runtimeResolution{}
	m.promptTokens = 0
	m.contextUsed = 0
	// controlPending guards the control-plane UI; a completion for the old
	// session (e.g. a conversation model save) is dropped by its session
	// guard, so the flag must not survive the switch.
	m.controlPending = false
	m.models = nil
	m.modelsCatalog = ""
	m.approvals = nil
	m.approveAllArmed = false
	m.searchActive = false
	m.searchQuery = ""
	m.mode = modeChat
	m.providerConfirmDelete = ""
	m.providerDeleteErr = ""
	m.histIdx = -1
	m.draft = ""
	m.input.SetValue("")
	// Dropped images belong to the conversation being left; the new session
	// starts with an empty composer (and the old paths may not even be
	// meaningful in its workspace).
	m.attachments = nil
	m.mcpConfirmDelete = ""
	m.profileConfirmDelete = ""
	// Completion state is per-input, not per-session: the cleared input
	// invalidates any active candidate list.
	m.slashComp = slashCompleteState{}
	m.historyFile = historyFilePath(id)
	m.history = loadHistory(m.historyFile)
	// The viewport only repaints through syncViewport; without this the
	// old conversation stays on screen after /new (or any session switch)
	// until the next event that happens to re-sync.
	m.syncViewport(true)
	return m
}

// newSessionID generates a fresh conversation id for /new and the session
// browser's "+ New session" entry. Random hex, not a wall-clock second: two
// /new presses in the same second must not collide on the same id.
func newSessionID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err == nil {
		return "conv-" + hex.EncodeToString(b)
	}
	return "conv-" + strconv.FormatInt(time.Now().UnixNano(), 16)
}

// executeLocalCommand runs a UI-local command. Dispatch reads the built-in
// registry (builtinCommand): the entry Tab completes and /help lists is the
// entry that carries the handler, so a local command is declared exactly
// once. Registered plugin commands are the fallback.
func (m model) executeLocalCommand(command string) (tea.Model, tea.Cmd) {
	parts := strings.Fields(strings.TrimSpace(command))
	if len(parts) == 0 {
		return m, nil
	}
	name := strings.ToLower(strings.TrimPrefix(parts[0], "/"))
	argument := strings.Join(parts[1:], " ")
	if cmd, ok := builtinCommand(name); ok && cmd.run != nil {
		return cmd.run(m, cmd, argument)
	}
	// A user-defined alias (alias.go) runs its stored prompt as a turn. It
	// is checked after built-ins, so an alias can never shadow one, and
	// before the registered plugin commands, so a user's own shortcut wins
	// over a same-named registration.
	if entry, ok := m.aliases[name]; ok {
		// Preserve the raw argument remainder (quotes, spacing) for a call
		// alias's $1… interpolation; the Fields-joined `argument` collapses
		// runs of whitespace.
		return m.runAlias(name, entry, remainderAfterFirst(strings.TrimSpace(command)))
	}
	if cmd, ok := m.slash.lookup(name); ok && !cmd.builtin {
		return m.executeSlashCommand(cmd, argument)
	}
	m.addBlock(blockError, t(m.loc, "chat.unknownCommand", name)+suggestSlash(m.slash, name))
	m.syncViewport(true)
	return m, nil
}

// splitCommand splits an argument string into its first field and the
// trimmed remainder, for subcommand dispatch.
func splitCommand(argument string) (first, rest string) {
	fields := strings.Fields(argument)
	if len(fields) == 0 {
		return "", ""
	}
	return fields[0], strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(argument), fields[0]))
}

// ---- local command handlers ------------------------------------------------
//
// One handler per registry entry (tui/slash.go). Subcommand handlers take the
// text after the subcommand name.

func localComponents(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	return m, m.toolVisibilityCmd(cmd.Name, argument)
}

func localDiscover(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if m.busy {
		m.addBlock(blockError, "Wait for the turn to finish before explicit discovery.")
		m.syncViewport(true)
		return m, nil
	}
	return m, m.toolVisibilityCmd(cmd.Name, argument)
}

// localSkills opens the skills menu: what is installed, which ones this
// conversation has already loaded, and a way to load one (skills.go). The
// component's own /skills is shadowed by this built-in because its output is
// raw JSON and it offers no load — the two complaints this command exists to
// fix. An argument loads directly, so /skills <name> works without the menu and
// a name is still validated by the component's own skill_load.
func localSkills(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	argument = strings.TrimSpace(argument)
	if argument == "" {
		m.openSkillsSelector()
		return m, skillsListCmd(m.comp)
	}
	return m.loadSkill(argument)
}

// loadSkill sends the load as a turn. Loading a skill is a
// conversation-content change and a turn is the only client-visible way to
// append to a conversation today (core exposes `discovery` for schemas but no
// general append-text op), so the prompt names skill_load explicitly rather
// than hoping the model infers the mechanism. It also keeps the human in the
// loop for what enters context.
func (m model) loadSkill(name string) (tea.Model, tea.Cmd) {
	if m.busy {
		m.contextNote = t(m.loc, "skills.busy")
		return m, nil
	}
	prompt := skillLoadPrompt(name)
	m.busy = true
	m.busySince = time.Now()
	m.lastTokenAt = m.busySince
	m.streamKind = streamNone
	m.steered = 0
	m.hadAssistant = false
	m.assistantIdx = -1
	m.thinkingIdx = -1
	m.setStreaming(false)
	m.roundClosed = false
	m.turnEndRendered = false
	m.addBlock(blockUser, prompt)
	m.layout()
	m.syncViewport(true)
	return m, tea.Batch(m.sendTurn(prompt, nil), m.armSpinner())
}

func localCompact(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	if m.busy {
		m.addBlock(blockError, "Wait for the turn to finish before compacting.")
		m.syncViewport(true)
		return m, nil
	}
	// The compact control runs the replaceable compactor with no turn; the
	// header note carries the wait until the result lands.
	m.controlPending = true
	m.contextNote = t(m.loc, "note.compacting")
	return m, compactConversationCmd(m.comp, m.session)
}

// localApprovals shows or sets this conversation's approval gate: the
// discoverable, reversible counterpart to the gate modal's "A" (approve all).
// The modal turns the mode on in the middle of a gate; this is how a human
// reads back what the conversation does now and returns it to asking, without
// needing another gate to appear first. Core keeps the mode in the
// conversation header, so it survives a resume or a TUI restart.
func localApprovals(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	mode := strings.ToLower(strings.TrimSpace(argument))
	switch mode {
	case "":
		session := m.session
		m.addBlock(blockMeta, "\u2192 /approvals")
		m.syncViewport(true)
		return m, func() tea.Msg {
			var response struct {
				Approvals string `json:"approvals"`
			}
			if err := requestInto(m.comp, "core", "session",
				map[string]any{"sessionId": session}, &response); err != nil {
				return slashResultMsg{Name: "approvals", Session: session, Err: err}
			}
			return approvalsModeMsg{Session: session, Mode: response.Approvals,
				Readback: true}
		}
	case "ask", "auto":
		m.setAutoApproveAllLocal(m.session, mode == "auto")
		return m, setConversationApprovalsCmd(m.comp, m.session, mode)
	default:
		m.addBlock(blockError, "/approvals: expected ask or auto")
		m.syncViewport(true)
		return m, nil
	}
}

func localProfile(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	// A bare /profile opens the picker (the help text and README promise a
	// listing with the current choice marked); an argument still applies
	// directly, which also validates the name against the store.
	if strings.TrimSpace(argument) == "" {
		m.openProfileSelector()
		return m, profilesCmd(m.comp)
	}
	return m, m.toolVisibilityCmd(cmd.Name, argument)
}

func localAgent(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	// Bare /agent opens the picker; an argument applies directly, validated
	// against the store so a typo fails here instead of at the next /new.
	argument = strings.TrimSpace(argument)
	if argument == "" {
		m.openAgentSelector()
		return m, agentDefsCmd(m.comp)
	}
	if argument == "none" || argument == "default" {
		m.agent = ""
		m.addBlock(blockMeta, t(m.loc, "agent.cleared"))
		m.syncViewport(true)
		return m, nil
	}
	ok, err := agentExists(m.comp, argument)
	if err != nil {
		m.contextNote = err.Error()
		return m, nil
	}
	if !ok {
		m.contextNote = t(m.loc, "agent.notFound", argument)
		return m, nil
	}
	m.agent = argument
	m.addBlock(blockMeta, describeAgentChange(m.loc, argument, nil))
	m.syncViewport(true)
	return m, nil
}

func localModel(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	if m.busy {
		m.contextNote = t(m.loc, "note.betweenTurnsModel")
		return m, nil
	}
	if argument != "" {
		previous := m.modelOverride
		if argument == "default" {
			m.modelOverride = ""
		} else {
			m.modelOverride = argument
			m.runtime.Model = argument
		}
		m.controlPending = true
		m.contextNote = t(m.loc, "note.savingModel")
		return m, setConversationModelCmd(m.comp, m.session, m.modelOverride, previous)
	}
	m.openModelSelector()
	// Warm both sources the picker reads: the active provider's catalog (the
	// fallback list and the connect form's cache) and the cross-provider list
	// the picker prefers. One spinner covers whichever loads are needed.
	needCatalog := m.runtime.Catalog != "" &&
		(m.modelsCatalog != m.runtime.Catalog || len(m.models) == 0)
	needAll := !m.allModelsUsable() && !m.allModelsLoading
	if !needCatalog && !needAll {
		return m, nil
	}
	cmds := []tea.Cmd{m.selector.list.StartSpinner()}
	if needCatalog {
		cmds = append(cmds, loadModelsCmd(m.comp, m.runtime.Catalog))
	}
	if needAll {
		m.allModelsLoading = true
		cmds = append(cmds, loadAllModelsCmd(m.comp, m.providers, m.providerStatus, m.modelsCatalogEpoch))
	}
	return m, tea.Batch(cmds...)
}

func localStatus(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	report := m.detailedRuntimeStatus()
	m.addBlock(blockMeta, report)
	m.syncViewport(true)
	return m, nil
}

func localDoctor(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	args, err := parseSlashArgs(cmd, argument)
	if err != nil {
		m.addBlock(blockError, "/"+cmd.Name+": "+err.Error())
		m.syncViewport(true)
		return m, nil
	}
	m.addBlock(blockMeta, "→ /"+cmd.Name+slashArgText(argument))
	m.syncViewport(true)
	return m, m.slashCallCmd(cmd, args)
}

// prettyRequest indents a JSON document for display or for writing to disk.
// json.Indent is used instead of a decode/re-encode so key order, number
// spelling and string escapes survive byte for byte — /export exists to
// reproduce a provider request exactly, whitespace aside.
func prettyRequest(raw json.RawMessage) ([]byte, error) {
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// exportInlineLimit caps the /export document rendered in the transcript; the
// file branch is deliberately uncapped, a path being how a caller asks for the
// whole request.
const exportInlineLimit = 2000

// exportInline wraps a pretty request as a result object carrying a "text"
// field, because formatSlashResult renders that field verbatim while its
// fallback decodes and re-encodes the document — sorting keys and re-spelling
// numbers (1e3 becomes 1000), exactly the drift /export exists to avoid. That
// fallback's own cap neither applies to the "text" branch nor respects runes,
// so the transcript window is applied here, cut on a rune boundary, with a
// note pointing at the file branch for the whole document.
func exportInline(pretty []byte) json.RawMessage {
	text := string(pretty)
	if len(text) > exportInlineLimit {
		cut := exportInlineLimit
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "\n… truncated — pass a path to /export for the full request"
	}
	out, err := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: text})
	if err != nil {
		// Unreachable for a string field in a struct; show the document itself
		// rather than nothing if a future change makes it possible.
		return json.RawMessage(pretty)
	}
	return out
}

// localExport asks the session runner for the exact provider-facing request
// assembled from this conversation's current context. With no path the JSON is
// rendered in the transcript byte for byte (rune-safely capped by
// exportInline); with a path the pretty-printed JSON is written whole to that
// file and a short confirmation is rendered. Export is read-only and never
// becomes a conversation message or starts an LLM turn.
func localExport(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	args, err := parseSlashArgs(cmd, argument)
	if err != nil {
		m.addBlock(blockError, "/"+cmd.Name+": "+err.Error())
		m.syncViewport(true)
		return m, nil
	}
	pathArg := strings.TrimSpace(argument)
	session := m.session
	cwd := m.compCwd()
	m.addBlock(blockMeta, "→ /export"+slashArgText(argument))
	m.syncViewport(true)
	return m, func() tea.Msg {
		args["sessionId"] = session
		args["export"] = true
		var response struct {
			Request json.RawMessage `json:"request"`
		}
		if err := requestInto(m.comp, "core", "session", args, &response); err != nil {
			return slashResultMsg{Name: "export", Session: session, Err: err}
		}
		if len(response.Request) == 0 {
			return slashResultMsg{Name: "export", Session: session,
				Err: fmt.Errorf("session export returned no request")}
		}
		pretty, err := prettyRequest(response.Request)
		if err != nil {
			return slashResultMsg{Name: "export", Session: session,
				Err: fmt.Errorf("session export returned invalid JSON: %w", err)}
		}
		if pathArg == "" {
			return slashResultMsg{Name: "export", Session: session, Result: exportInline(pretty)}
		}
		outputPath := pathArg
		if !filepath.IsAbs(outputPath) {
			outputPath = filepath.Join(cwd, outputPath)
		}
		if err := os.WriteFile(outputPath, pretty, 0600); err != nil {
			return slashResultMsg{Name: "export", Session: session,
				Err: fmt.Errorf("write %s: %w", pathArg, err)}
		}
		return slashResultMsg{Name: "export", Session: session,
			Result: json.RawMessage(fmt.Sprintf(`{"text":"exported pretty-printed LLM request to %s"}`, pathArg))}
	}
}

// startNewSession carries the current selection only into a fresh conversation.
// Existing-session switches still restore their own header. The first turn
// persists these pins through sendTurn, without changing any global defaults.
func (m model) startNewSession() (tea.Model, tea.Cmd) {
	provider, selected := m.providerOverride, m.modelOverride
	if provider == "" {
		provider = m.runtime.Provider
	}
	if selected == "" {
		selected = m.runtime.Model
	}
	runtime := m.runtime
	id := newSessionID()
	m, historyCmd := m.switchSessionWithHistory(id)
	if m.session != id {
		return m, historyCmd
	}
	m.sessionNeedsCreate = true
	m.providerOverride, m.modelOverride = provider, selected
	m.runtime = runtime
	bootstrap := bootstrapBackendCmd(m.comp, id)
	return m, tea.Batch(historyCmd, func() tea.Msg {
		return inheritNewSessionSelection(bootstrap().(bootstrapMsg), provider, selected, runtime)
	})
}

func inheritNewSessionSelection(msg bootstrapMsg, provider, selected string, runtime runtimeResolution) bootstrapMsg {
	if !msg.ConversationExists {
		msg.Conversation.ProviderOverride = provider
		msg.Conversation.ModelOverride = selected
		msg.Runtime = runtime
	}
	return msg
}

func localNew(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	id := strings.TrimSpace(argument)
	if id == "" {
		return m.startNewSession()
	}
	m, historyCmd := m.switchSessionWithHistory(id)
	return m, tea.Batch(historyCmd, bootstrapBackendCmd(m.comp, id))
}

func localSession(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if id := strings.TrimSpace(argument); id != "" {
		m, historyCmd := m.switchSessionWithHistory(id)
		return m, tea.Batch(historyCmd, bootstrapBackendCmd(m.comp, id))
	}
	// Open the conversation browser; the store list is fetched in the
	// background and the selector rebuilds when it arrives.
	m.sessionListSelecting()
	return m, sessionListCmd(m.comp)
}

func localMouse(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	argument = strings.TrimSpace(argument)
	if argument == "" {
		m.mouse = !m.mouse
	} else {
		m.mouse = argument == "on"
	}
	m.clearMouseSelection()
	if m.mouse {
		m.addBlock(blockMeta, t(m.loc, "chat.mouseOn"))
	} else {
		m.addBlock(blockMeta, t(m.loc, "chat.mouseOff"))
	}
	m.syncViewport(true)
	return m, nil
}

// localCards toggles the card background behind tool runs. Themes without a
// card background are unaffected, so this is a display-only preference.
func localCards(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	argument = strings.TrimSpace(argument)
	if argument == "" {
		m.toolCards = !m.toolCards
	} else {
		m.toolCards = argument == "on"
	}
	// Card rendering is cached per block; the whole transcript must rebuild.
	m.invalidatePieces()
	m.markTranscriptDirty()
	if m.toolCards {
		m.addBlock(blockMeta, t(m.loc, "chat.cardsOn"))
	} else {
		m.addBlock(blockMeta, t(m.loc, "chat.cardsOff"))
	}
	m.syncViewport(true)
	return m, nil
}

func localTheme(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	arg := strings.TrimSpace(argument)
	if arg == "" {
		m.openThemeSelector()
		return m, nil
	}
	if !m.setTheme(arg) {
		m.addBlock(blockError, t(m.loc, "theme.invalid", arg))
		m.syncViewport(true)
		return m, nil
	}
	persistTheme(arg)
	m.addBlock(blockMeta, t(m.loc, "theme.switched", arg))
	m.syncViewport(true)
	return m, nil
}

func localLocale(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	arg := strings.TrimSpace(argument)
	if arg == "" {
		arg = string(m.loc)
	}
	loc, ok := validLocale(arg)
	if !ok {
		m.addBlock(blockError, t(m.loc, "locale.invalid", arg))
		m.syncViewport(true)
		return m, nil
	}
	m.loc = loc
	persistLocale(loc)
	m.addBlock(blockMeta, t(m.loc, "locale.switched", arg))
	m.syncViewport(true)
	return m, nil
}

// localHelp renders the command summary: the registry listing (one line per
// canonical built-in) plus the registered plugin commands.
// localRestart quits with restartExitCode so the launcher (the installed
// niffler-tui wrapper) re-runs the binary — the point is picking up a rebuilt
// install after a plugin update, which the running process cannot do itself.
// Without such a wrapper this simply exits. Any in-flight turn keeps running
// in its session runner and is replayed from the store after the restart, and
// the conversation plus this client's ui-registry identity carry over to the
// successor through the handoff record (handoff.go).
func localRestart(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	m.restart = true
	// Record the handoff before quitting: the successor adopts this client's
	// registry identity, so the conversation survives even though the exit path
	// deliberately skips the release for a restart — that is the restart which
	// picks up a rebuilt install, where the predecessor may be an older build
	// that cannot release at all.
	writeHandoff(m.instanceStateScope(), m.launchDir, m.uiID, m.session)
	m.addBlock(blockMeta, t(m.loc, "chat.restarting"))
	m.syncViewport(true)
	return m, tea.Quit
}

// localQuit is the plain exit: tea.Quit, identical to ctrl+c, and the normal
// shutdown path (main.go) releases the ui-registry identity before
// comp.Close(). Deliberately no handoff record — that is the restart
// mechanism for a successor client adopting this one's identity, and nothing
// succeeds a plain quit. A turn still running keeps going in its session
// runner and is replayed from the store on the next attach.
// localName runs /name: set a durable, human-chosen session name (the
// conversation header's title, replacing the auto-truncated first-message
// title). Bare /name shows the stored name — fetched, since another
// client (or an earlier turn) may have renamed it.
func localName(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	name := strings.TrimSpace(argument)
	session := m.session
	if name == "" {
		comp := m.comp
		return m, func() tea.Msg {
			title := ""
			if comp != nil {
				if item, err := comp.StoreGet("conversation", session, controlTimeout); err == nil {
					var probe struct {
						Title string `json:"title"`
					}
					if json.Unmarshal(item.Value, &probe) == nil {
						title = probe.Title
					}
				}
			}
			return nameMsg{session: session, name: title}
		}
	}
	comp := m.comp
	return m, func() tea.Msg {
		var response struct {
			OK bool `json:"ok"`
		}
		err := requestInto(comp, "core", "session", map[string]any{
			"sessionId": session, "title": name,
		}, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("session name save failed")
		}
		return nameMsg{session: session, name: name, err: err}
	}
}

// nameMsg reports a /name save (or the bare /name read).
type nameMsg struct {
	session string
	name    string
	err     error
}

// applyNameMsg renders the name result as a meta block.
func (m *model) applyNameMsg(msg nameMsg) {
	if msg.session != m.session {
		return
	}
	if msg.err != nil {
		m.addBlock(blockError, "/name: "+msg.err.Error())
		m.syncViewport(true)
		return
	}
	m.addBlock(blockMeta, t(m.loc, "name.set", msg.name))
	m.syncViewport(true)
}

// localCopy runs /copy: the last assistant reply goes to the clipboard
// the same way drag selection copies (clipboard.go).
func localCopy(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	for i := len(m.blocks) - 1; i >= 0; i-- {
		if m.blocks[i].kind == blockAssistant && strings.TrimSpace(m.blocks[i].text) != "" {
			text := m.blocks[i].text
			m.contextNote = t(m.loc, "copy.done", fmt.Sprintf("%d chars", len(text)))
			return m, copyToClipboard(text)
		}
	}
	m.contextNote = t(m.loc, "copy.nothing")
	return m, nil
}

func localQuit(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	return m, tea.Quit
}

func localHelp(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	lines := []string{t(m.loc, "help.title")}
	// The two input markers are not registry entries (they are not slash
	// commands), so their lines are written here rather than looked up per
	// command — and they head the list, because they are what a human
	// reading /help for the first time is looking for.
	lines = append(lines, t(m.loc, "help.bang"), t(m.loc, "help.slashAsk"))
	for _, builtin := range m.slash.helpCommands() {
		lines = append(lines, m.helpLine(builtin))
	}
	lines = append(lines, "", t(m.loc, "help.keys"))
	if plugins := m.slash.pluginCommands(); len(plugins) > 0 {
		lines = append(lines, "", t(m.loc, "help.pluginTitle"))
		for _, cmd := range plugins {
			line := "  /" + cmd.Name
			if cmd.Description != "" {
				line += " — " + cmd.Description
			}
			lines = append(lines, line+" ("+cmd.Component+")")
		}
	}
	// User-defined aliases (alias.go) get their own section so they never
	// mix into the built-in listing (help.pluginTitle sets the precedent).
	if aliases := m.aliasLines(); len(aliases) > 0 {
		lines = append(lines, "", t(m.loc, "help.aliasTitle"))
		lines = append(lines, aliases...)
	}
	m.addBlock(blockMeta, strings.Join(lines, "\n"))
	m.syncViewport(true)
	return m, nil
}

func localProvider(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	argument = strings.TrimSpace(argument)
	if argument == "" {
		m.openProviderSelector()
		return m, nil
	}
	if m.busy {
		m.contextNote = t(m.loc, "note.betweenTurnsProvider")
		return m, nil
	}
	if first, rest := splitCommand(argument); first != "" {
		if sub, ok := cmd.localSubcommand(first); ok {
			return sub.run(m, cmd, rest)
		}
	}
	m.controlPending = true
	return m, setConversationProviderCmd(m.comp, m.session, argument)
}

// providerEnvironment selects the environment (NIF_OPENAI_*) provider.
func providerEnvironment(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	m.controlPending = true
	return m, useEnvironmentProviderCmd(m.comp, m.session)
}

// providerStrip toggles model-id prefix stripping for the active provider
// (gateways that route on the canonical id).
func providerStrip(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	on := true
	if first, _ := splitCommand(argument); first != "" {
		on = first != "off"
	}
	nickname := m.providerStatus.Provider.Nickname
	if nickname == "" {
		nickname = "default"
	}
	// The provider_action completion clears the flag (main.go).
	m.controlPending = true
	return m, setProviderStripCmd(m.comp, nickname, on)
}

func localConnect(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	if m.busy {
		m.contextNote = t(m.loc, "note.betweenTurnsProvider")
		return m, nil
	}
	m.openCatalogProviderSelector()
	return m, nil
}

func localMcp(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	if m.busy {
		m.contextNote = t(m.loc, "note.betweenTurnsProvider")
		return m, nil
	}
	argument = strings.TrimSpace(argument)
	if argument == "" {
		m.openMcpSelector()
		return m, mcpServersCmd(m.comp)
	}
	first, rest := splitCommand(argument)
	sub, ok := cmd.localSubcommand(first)
	if !ok {
		m.addBlock(blockError, t(m.loc, "mcp.unknownSubcommand", first))
		m.syncViewport(true)
		return m, nil
	}
	return sub.run(m, cmd, rest)
}

func localLsp(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	if m.busy {
		m.contextNote = t(m.loc, "note.betweenTurnsProvider")
		return m, nil
	}
	argument = strings.TrimSpace(argument)
	if argument == "" {
		m.openLspSelector()
		return m, lspServersCmd(m.comp)
	}
	first, rest := splitCommand(argument)
	sub, ok := cmd.localSubcommand(first)
	if !ok {
		m.addBlock(blockError, t(m.loc, "lsp.unknownSubcommand", first))
		m.syncViewport(true)
		return m, nil
	}
	return sub.run(m, cmd, rest)
}

func localProcesses(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	// the processes component is optional (required: false): without it the
	// list cmd errors and the handler lands back in chat with the note
	m.processesConfirmKill = ""
	m.openProcessesSelectorWithLoading()
	return m, processesListCmd(m.comp)
}

func lspAdd(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	m.lspForm = newLspForm(m.width, m.loc)
	m.mode = modeLspForm
	m.layout()
	return m, nil
}

func lspEdit(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	name, _ := splitCommand(argument)
	if name == "" {
		// no name: open the picker; selecting a server edits it
		m.openLspSelector()
		return m, lspServersCmd(m.comp)
	}
	for _, s := range m.lspServers {
		if s.Name == name {
			m.lspForm = newEditLspForm(s, m.width, m.loc)
			m.mode = modeLspForm
			m.layout()
			return m, nil
		}
	}
	m.contextNote = t(m.loc, "lsp.notConfigured", name)
	return m, lspServersCmd(m.comp)
}

func lspRemove(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	name, _ := splitCommand(argument)
	if name == "" {
		m.openLspSelector()
		return m, lspServersCmd(m.comp)
	}
	m.controlPending = true
	return m, lspRemoveCmd(m.comp, name)
}

func mcpAdd(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	m.mcpForm = newMcpForm(m.width, m.loc)
	m.mode = modeMcpForm
	m.layout()
	return m, nil
}

func mcpEdit(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	name, _ := splitCommand(argument)
	if name == "" {
		m.addBlock(blockError, t(m.loc, "mcp.nameRequired"))
		m.syncViewport(true)
		return m, nil
	}
	m.controlPending = true
	return m, loadMcpEditCmd(m.comp, name)
}

func mcpOn(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	return mcpToggle(m, argument, true)
}

func mcpOff(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	return mcpToggle(m, argument, false)
}

func mcpToggle(m model, argument string, on bool) (tea.Model, tea.Cmd) {
	name, _ := splitCommand(argument)
	if name == "" {
		m.addBlock(blockError, t(m.loc, "mcp.nameRequired"))
		m.syncViewport(true)
		return m, nil
	}
	m.controlPending = true
	return m, mcpToggleCmd(m.comp, name, on)
}

func mcpRefresh(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	name, _ := splitCommand(argument)
	if name == "" {
		m.addBlock(blockError, t(m.loc, "mcp.nameRequired"))
		m.syncViewport(true)
		return m, nil
	}
	m.controlPending = true
	return m, mcpRefreshCmd(m.comp, name)
}

func mcpSearch(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	query := strings.TrimSpace(argument)
	if query == "" {
		m.addBlock(blockError, t(m.loc, "mcp.searchQueryRequired"))
		m.syncViewport(true)
		return m, nil
	}
	m.openMcpSearchSelector(query)
	return m, mcpSearchCmd(m.comp, query)
}

// helpLine renders one built-in command's /help entry: the localized
// catalog line ("help.<name>") when the locale carries it, else a line
// derived from the registry entry — a command stays visible in /help even
// if its translation is missing. Plugin commands are listed separately.
func (m model) helpLine(cmd slashCommand) string {
	if line := t(m.loc, "help."+cmd.Name); line != "" {
		return line
	}
	line := "  /" + cmd.Name + cmd.usage()
	if cmd.Description != "" {
		line += "  — " + cmd.Description
	}
	return line
}

func (m *model) openProviderSelector() {
	m.selector = newSelector(t(m.loc, "selector.providers"),
		providerSelectorItems(m.loc, m.providers, m.providerStatus), m.width, m.height-3)
	m.mode = modeProviders
	m.layout()
}

func (m *model) openCatalogProviderSelector() {
	m.selector = newSelector(t(m.loc, "selector.connectCatalog"),
		catalogProviderItems(m.loc, m.configuredCatalogProviders()), m.width, m.height-3)
	m.mode = modeCatalogProviders
	m.layout()
}

// openMcpSelector opens the /mcp browser with a loading placeholder; the
// mcpServersMsg handler rebuilds it with the loaded list.
func (m *model) openMcpSelector() {
	m.selector = newSelector(t(m.loc, "selector.mcpLoading"), nil, m.width, m.height-3)
	m.mode = modeMcp
	m.mcpConfirmDelete = ""
	m.layout()
}

// openMcpSearchSelector opens the /mcp search browser with a loading
// placeholder; the mcpSearchMsg handler rebuilds it with the results.
func (m *model) openMcpSearchSelector(query string) {
	m.selector = newSelector(t(m.loc, "mcp.searchLoading", query), nil, m.width, m.height-3)
	m.mode = modeMcpSearch
	m.mcpConfirmDelete = ""
	m.layout()
}

// openMcpSearchResults rebuilds the /mcp search list from the loaded
// entries; an empty result set keeps the selector open with a note item.
func (m *model) openMcpSearchResults(query string, entries []mcpRegistryEntry) {
	items := mcpSearchSelectorItems(m.loc, entries)
	if len(items) == 0 {
		m.contextNote = t(m.loc, "mcp.searchNone", query)
		m.mode = modeChat
		m.layout()
		return
	}
	m.selector = newSelector(t(m.loc, "mcp.searchTitle", query), items, m.width, m.height-3)
	m.mode = modeMcpSearch
	m.layout()
}

// openMcpServerSelector rebuilds the /mcp list from the current snapshot.
func (m *model) openMcpServerSelector() {
	m.selector = newSelector(t(m.loc, "selector.mcpServers"),
		mcpSelectorItems(m.loc, m.mcpServers, m.mcpConfirmDelete), m.width, m.height-3)
	m.mode = modeMcp
	m.layout()
}

// openLspPlaceholder
// openLspSelector opens the /lsp browser with a loading placeholder; the
// lspServersMsg handler rebuilds it with the loaded list.
func (m *model) openLspSelector() {
	m.selector = newSelector(t(m.loc, "selector.lspLoading"), nil, m.width, m.height-3)
	m.mode = modeLsp
	m.lspConfirmDelete = ""
	m.layout()
}

// openLspServerSelector rebuilds the /lsp list from the current snapshot.
func (m *model) openLspServerSelector() {
	m.selector = newSelector(t(m.loc, "selector.lspServers"),
		lspSelectorItems(m.loc, m.lspServers, m.lspConfirmDelete), m.width, m.height-3)
	m.mode = modeLsp
	m.layout()
}

// openProcessesSelectorWithLoading opens the panel with a placeholder; the
// processesListMsg handler rebuilds it with the loaded registry.
func (m *model) openProcessesSelectorWithLoading() {
	m.selector = newSelector(t(m.loc, "selector.processesLoading"), nil, m.width, m.height-3)
	m.mode = modeProcesses
	m.layout()
}

// openProcessesSelector rebuilds the /processes list from the snapshot.
func (m *model) openProcessesSelector() {
	m.selector = newSelector(t(m.loc, "selector.processes"),
		processSelectorItemsFor(m.loc, m.processes, m.processesConfirmKill, m.session), m.width, m.height-3)
	m.mode = modeProcesses
	m.layout()
}

// openProcessesPeek opens the output-tail view for one process with a
// loading placeholder; processesPeekMsg fills it.
func (m *model) openProcessesPeek(p processSummary) {
	m.processesPeek = p
	m.processesPeekText = ""
	m.processesPeekErr = ""
	m.processesPeekLoading = true
	m.mode = modeProcessesPeek
	m.layout()
}

// openLspPlaceholder
// sessionListSelecting opens the conversation browser with a loading
// placeholder; the selector is rebuilt with the loaded list in the
// sessionListMsg handler.
func (m *model) sessionListSelecting() {
	m.resetSessionSearch()
	m.selector = newSelector(t(m.loc, "selector.sessionsLoading"), nil, m.width, m.height-3)
	m.mode = modeSessions
	m.layout()
}

// openSessionSelector rebuilds the /session list with the fetched sessions.
func (m *model) openSessionSelector(sessions []sessionSummary) {
	m.resetSessionSearch()
	m.sessionList = sessions
	m.mode = modeSessions
	m.rebuildSessionSelector()
}

// visibleSessionList is what the browser shows: the store's search answer
// while a query is up, the loaded list otherwise.
func (m *model) visibleSessionList() []sessionSummary {
	if m.sessionSearchResults != nil {
		return m.sessionSearchResults
	}
	return m.sessionList
}

// resetSessionSearch drops any in-flight store search when the browser
// opens (or its baseline lands): generation-bump makes replies for the
// previous browser stale, and the box starts empty over the full list.
func (m *model) resetSessionSearch() {
	m.sessionSearchResults = nil
	m.sessionSearchQuery = ""
	m.sessionSearchGen++
	m.sessionSearchOff = false
}

// sessionSearchSync runs after a keystroke reached the filter box (or the
// list reset it): when the text changed it schedules the debounced store
// search — or, when the box emptied, drops the server's answer so the full
// list shows again. No-op in other modes, and once the store proved it has
// no `search` (sessionSearchOff) the local filter owns filtering.
func (m *model) sessionSearchSync() tea.Cmd {
	if m.mode != modeSessions || m.sessionSearchOff {
		return nil
	}
	query := strings.TrimSpace(m.selector.list.FilterValue())
	if query == m.sessionSearchQuery {
		return nil
	}
	m.sessionSearchQuery = query
	m.sessionSearchGen++
	if query == "" {
		if m.sessionSearchResults != nil {
			m.sessionSearchResults = nil
			m.selector.list.SetItems(sessionSelectorItems(m.loc, m.session,
				m.visibleSessionList(), m.showSubagents))
		}
		return nil
	}
	return sessionSearchDebounceCmd(m.sessionSearchGen, query)
}

// applySessionSearchResults swaps the browser to the store's matches. The
// rebuild restores the typed query into the fresh list's filter box with the
// local pass disabled — the store already filtered, and a server match in a
// different word order ("prs check") is no subsequence of the title, so the
// fuzzy pass would hide it.
func (m *model) applySessionSearchResults(sessions []sessionSummary, query string) {
	m.sessionSearchResults = sessions
	m.sessionSearchQuery = query
	m.rebuildSessionSelector()
}

// sessionSearchFallback reverts the browser to the loaded list plus the
// list's own fuzzy filter: an older harness's store has no `search`, and a
// store hiccup must not blank the browser. The flag stops further store
// attempts for this browser — the typed query is re-applied locally instead.
func (m *model) sessionSearchFallback(query string) {
	m.sessionSearchOff = true
	m.sessionSearchResults = nil
	m.sessionSearchQuery = query
	m.rebuildSessionSelector()
}

// rebuildSessionSelector renders the browser from the sessions the browser
// is currently showing and the current subagent-filter state: the `a`
// toggle rebuilds it in place, and the title reports how many child sessions
// the filter is holding back. A fresh list starts unfiltered, so any live
// search state is re-applied: server results run with the local pass off
// (serverSessionFilter) and the typed query is put back in the box.
func (m *model) rebuildSessionSelector() {
	visible := m.visibleSessionList()
	hidden, total := 0, 0
	for _, s := range visible {
		if !s.subagent() {
			continue
		}
		total++
		if !m.showSubagents {
			hidden++
		}
	}
	title := t(m.loc, "selector.sessions")
	switch {
	case total == 0:
	case m.showSubagents:
		title = t(m.loc, "selector.sessionsShown", strconv.Itoa(total))
	default:
		title = t(m.loc, "selector.sessionsHidden",
			strconv.Itoa(len(visible)-hidden), strconv.Itoa(hidden))
	}
	m.selector = newSelector(title,
		sessionSelectorItems(m.loc, m.session, visible, m.showSubagents),
		m.width, m.height-3)
	if m.sessionSearchResults != nil {
		m.selector.list.Filter = serverSessionFilter
	}
	if query := m.sessionSearchQuery; query != "" {
		m.selector.list.SetFilterText(query)
		m.selector.list.SetFilterState(list.Filtering)
	}
	m.layout()
}

// openThemeSelector opens the /theme picker with every registered theme;
// the current choice is marked, and moving the selection previews each
// palette live (the whole UI re-renders from the global styles).
func (m *model) openThemeSelector() {
	m.selector = newSelector(t(m.loc, "selector.themes"), themeSelectorItems(m.theme), m.width, m.height-3)
	m.mode = modeThemes
	m.layout()
}

// openProfileSelector opens the /profile picker with a loading placeholder;
// the profilesMsg handler rebuilds it with the loaded list. The stored
// profiles come from core, so the picker needs a round trip first.
func (m *model) openProfileSelector() {
	m.openProfileSelectorWith(nil)
}

// openProfileSelectorWith builds the /profile picker from the loaded list.
func (m *model) openProfileSelectorWith(profiles []toolProfileSummary) {
	title := t(m.loc, "selector.profiles")
	if profiles == nil {
		title = t(m.loc, "selector.profilesLoading")
	}
	m.selector = newSelector(title,
		profileSelectorItems(m.loc, m.toolProfile, profiles), m.width, m.height-3)
	m.mode = modeProfiles
	m.layout()
}

func (m model) configuredCatalogProviders() []catalogProvider {
	configured := make(map[string]bool, len(m.providers)+1)
	for _, provider := range m.providers {
		catalog := provider.Catalog
		if catalog == "" {
			catalog = provider.Nickname
		}
		configured[catalog] = true
	}
	if m.providerStatus.Provider.Catalog != "" {
		configured[m.providerStatus.Provider.Catalog] = true
	}
	result := make([]catalogProvider, len(m.catalogProviders))
	copy(result, m.catalogProviders)
	for i := range result {
		result[i].Configured = result[i].Configured || configured[result[i].ID]
	}
	return result
}

// allModelsUsable reports whether the cached cross-provider list matches the
// current provider set and has something to show. A stale key (a provider was
// added or removed since) is as unusable as no cache: refetch on demand.
func (m model) allModelsUsable() bool {
	return m.allModelsKey != "" &&
		m.allModelsKey == allModelsKey(m.providers, m.providerStatus, m.modelsCatalogEpoch) &&
		len(m.allModels) > 0
}

// isStoredProviderNickname reports whether nick names a configured stored
// provider — the only kind a conversation pin can resolve. The environment
// fallback's synthetic name is not stored; pinning it would fall through to
// the global active provider on the next turn.
func (m model) isStoredProviderNickname(nick string) bool {
	for _, p := range m.providers {
		if p.Nickname == nick {
			return true
		}
	}
	return false
}

// providerResolvable reports whether this harness can serve a provider name at
// all: it is either a stored nickname, the provider the runtime already
// resolved, or empty (meaning "whatever the environment provides").
func (m model) providerResolvable(nick string) bool {
	if nick == "" {
		return true
	}
	return m.isStoredProviderNickname(nick) || nick == m.runtime.Provider
}

// storedNicknameFor maps a model row's provider to a STORED nickname. Catalog
// views name providers by catalog id ("xiaomi", "synthetic") while the stored
// provider may be nicknamed anything ("work"), and only a stored nickname can
// be pinned: llm resolves a named provider through the store first and the
// environment second, so pinning a catalog id that is not stored fails the turn
// with "unknown provider".
func (m model) storedNicknameFor(catalogOrNick string) (string, bool) {
	if catalogOrNick == "" {
		return "", false
	}
	for _, p := range m.providers {
		if p.Nickname == catalogOrNick {
			return p.Nickname, true
		}
	}
	for _, p := range m.providers {
		if p.Catalog != "" && p.Catalog == catalogOrNick {
			return p.Nickname, true
		}
	}
	return "", false
}

func (m *model) openModelSelector() {
	title := t(m.loc, "selector.models")
	// Prefer the cross-provider view once its list for the CURRENT provider
	// set has landed; otherwise fall back to the active provider's catalog
	// (still loading, or the single-provider list).
	if m.allModelsUsable() {
		title += fmt.Sprintf(" (%d)", len(m.allModels))
		m.selector = newSelector(title, allModelSelectorItems(m.loc, m.allModels,
			m.runtime, m.modelOverride, m.providerOverride, m.providerDefaultModel()),
			m.width, m.height-3)
		m.mode = modeModels
		m.layout()
		return
	}
	if m.runtime.Provider != "" {
		title += " — " + m.runtime.Provider
	}
	if m.runtime.Catalog != "" {
		title += " / " + m.runtime.Catalog
	}
	models := m.models
	if m.modelsCatalog != m.runtime.Catalog {
		models = nil // never offer stale candidates from the previous provider
	}
	if len(models) > 0 {
		title += fmt.Sprintf(" (%d)", len(models))
	}
	m.selector = newSelector(title,
		modelSelectorItems(m.loc, models, m.runtime, m.modelOverride, m.providerDefaultModel()), m.width, m.height-3)
	m.mode = modeModels
	m.layout()
}

func (m model) providerDefaultModel() string {
	if m.providerStatus.Provider.Model != "" {
		return m.providerStatus.Provider.Model
	}
	for _, provider := range m.providers {
		if provider.Active {
			return provider.Model
		}
	}
	return ""
}

// providerActionChangedProvider reports whether a completed provider action
// moved the active backend: a switch to another nickname, the environment
// fallback, an add (the connect form activates what it adds), or removing the
// currently active provider. Re-selecting the already active provider and
// metadata-only actions (update, strip) keep the same backend.
func (m model) providerActionChangedProvider(msg providerActionMsg) bool {
	if msg.EmbeddingOnly {
		return false
	}
	active := m.providerStatus.Provider.Nickname
	switch msg.Action {
	case "switch", "add":
		return msg.Nickname != "" && msg.Nickname != active
	case "environment":
		return m.providerStatus.Source != "environment"
	case "remove":
		for _, provider := range m.providers {
			if provider.Nickname == msg.Nickname {
				return provider.Active
			}
		}
	}
	return false
}

// filterStartMsg is the synthetic keypress that puts the shared list into
// filtering state — the same key a user would press to filter manually.
func filterStartMsg() tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: '/', Text: "/"}
}

// autoFilterRune reports whether a keypress should silently start filtering.
// bubbletea v2 puts printable input in Text (empty for navigation and ctrl
// combinations), so a single printable ASCII rune — other than "/", the
// list's own filter key, which keeps its normal path — starts the filter.
func autoFilterRune(msg tea.KeyPressMsg) bool {
	if msg.Text == "" {
		return false
	}
	runes := []rune(msg.Text)
	if len(runes) != 1 {
		return false
	}
	r := runes[0]
	return r >= '!' && r <= '~' && r != '/'
}

func (m model) handleControlKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	if m.controlPending {
		return m, nil
	}

	if m.mode == modeConfigForm {
		return m.updateConfigForm(msg)
	}
	if m.mode == modeProfileForm {
		return m.updateProfileForm(msg)
	}
	if m.mode == modeOAuth {
		if m.oauthLogin == nil {
			m.mode = modeChat
			m.layout()
			return m, nil
		}
		switch msg.String() {
		case "esc":
			flowID := m.oauthLogin.flowID
			m.oauthLogin = nil
			m.mode = modeChat
			m.layout()
			return m, cancelOAuthCmd(m.comp, flowID)
		case "enter":
			if m.oauthLogin.submitManual() {
				state := *m.oauthLogin
				state.seq++ // invalidate results from the sleeping chain
				m.oauthLogin = &state
				return m, pollOAuthCmd(m.comp, state)
			}
			return m, nil
		}
		var cmd tea.Cmd
		var input textinput.Model
		input, cmd = m.oauthLogin.input.Update(msg)
		m.oauthLogin.input = input
		return m, cmd
	}

	if m.mode == modeConnectForm {
		switch msg.String() {
		case "esc":
			m.providerForm.clearSecret()
			m.mode = modeChat
			m.layout()
			return m, nil
		case "tab", "down":
			return m, m.providerForm.nextField(1)
		case "shift+tab", "up":
			return m, m.providerForm.nextField(-1)
		case "ctrl+s":
			return m.submitProviderForm()
		case "enter":
			if m.providerForm.focus == providerFieldCount-1 {
				return m.submitProviderForm()
			}
			return m, m.providerForm.nextField(1)
		}
		var cmd tea.Cmd
		m.providerForm, cmd = m.providerForm.update(msg)
		return m, cmd
	}

	if m.mode == modeMcpForm {
		switch msg.String() {
		case "esc":
			m.mode = modeChat
			m.layout()
			return m, nil
		case "tab", "down":
			return m, m.mcpForm.nextField(1)
		case "shift+tab", "up":
			return m, m.mcpForm.nextField(-1)
		case "left":
			m.mcpForm.cycleEnum(-1)
			return m, nil
		case "right":
			m.mcpForm.cycleEnum(1)
			return m, nil
		case "ctrl+s":
			return m.submitMcpForm()
		case "enter":
			if m.mcpForm.focus == mcpFieldCount-1 {
				return m.submitMcpForm()
			}
			return m, m.mcpForm.nextField(1)
		}
		var cmd tea.Cmd
		m.mcpForm, cmd = m.mcpForm.update(msg)
		return m, cmd
	}

	if m.mode == modeLspForm {
		switch msg.String() {
		case "esc":
			m.mode = modeChat
			m.layout()
			return m, nil
		case "tab", "down":
			return m, m.lspForm.nextField(1)
		case "shift+tab", "up":
			return m, m.lspForm.nextField(-1)
		case "ctrl+s":
			return m.submitLspForm()
		case "enter":
			if m.lspForm.focus == lspFieldCount-1 {
				return m.submitLspForm()
			}
			return m, m.lspForm.nextField(1)
		}
		var cmd tea.Cmd
		m.lspForm, cmd = m.lspForm.update(msg)
		return m, cmd
	}

	// Profile management shortcuts: e edits the selected profile; d/x removes
	// it after a second press. Enter still selects it.
	if m.mode == modeProfiles {
		key := msg.String()
		selected, ok := m.selector.selected()
		armed := m.profileConfirmDelete
		if armed != "" && (!ok || selected.id != armed) {
			m.profileConfirmDelete = ""
		}
		if ok && selected.kind == selectorProfile && !m.busy {
			profile, isProfile := selected.payload.(toolProfileSummary)
			switch key {
			case "e":
				if isProfile {
					m.profileForm = newEditProfileForm(profile, m.width, m.loc)
					m.profileConfirmDelete = ""
					m.mode = modeProfileForm
					m.layout()
					return m, m.profileForm.focusField(1)
				}
			case "d", "x":
				if !isProfile {
					return m, nil
				}
				if armed != "" {
					m.profileConfirmDelete = ""
					m.controlPending = true
					return m, deleteProfileCmd(m.comp, selected.id)
				}
				m.profileConfirmDelete = selected.id
				m.layout()
				return m, nil
			}
		}
	}

	// open as overrides), d/x = remove (two-stage, user entries only).
	if m.mode == modeLsp {
		key := msg.String()
		if key == "esc" {
			m.lspConfirmDelete = ""
			m.mode = modeChat
			m.layout()
			return m, nil
		}
		selected, ok := m.selector.selected()
		armed := m.lspConfirmDelete
		if armed != "" && (!ok || selected.id != armed) {
			m.lspConfirmDelete = ""
		}
		if ok && selected.kind == selectorLspAdd && (key == "a" || key == "enter") {
			m.lspForm = newLspForm(m.width, m.loc)
			m.mode = modeLspForm
			m.layout()
			return m, nil
		}
		if ok && selected.kind == selectorLspServer && !m.busy {
			server, isServer := selected.payload.(lspServerSummary)
			switch key {
			case "e", "enter":
				if isServer {
					m.lspForm = newEditLspForm(server, m.width, m.loc)
					m.mode = modeLspForm
					m.lspConfirmDelete = ""
					m.layout()
					return m, nil
				}
			case "d", "x":
				if !isServer {
					return m, nil
				}
				if server.Source != "user" {
					m.contextNote = t(m.loc, "lsp.builtinRemoveNote")
					return m, nil
				}
				if armed != "" {
					m.lspConfirmDelete = ""
					m.controlPending = true
					return m, lspRemoveCmd(m.comp, selected.id)
				}
				m.lspConfirmDelete = selected.id
				m.openLspServerSelector()
				return m, nil
			}
		}
	}

	// Background processes (modeProcesses): o/enter = peek output,
	// d/x = kill (two-stage), r = refresh. Peek (modeProcessesPeek):
	// esc/enter/q back.
	if m.mode == modeProcesses {
		key := msg.String()
		if key == "esc" {
			m.processesConfirmKill = ""
			m.mode = modeChat
			m.layout()
			return m, nil
		}
		selected, ok := m.selector.selected()
		armed := m.processesConfirmKill
		if armed != "" && (!ok || selected.id != armed) {
			m.processesConfirmKill = ""
		}
		if ok && selected.kind == selectorProcessNote {
			return m, nil
		}
		if ok && selected.kind == selectorProcess {
			p, isProc := selected.payload.(processSummary)
			switch key {
			case "o", "enter":
				if isProc {
					m.openProcessesPeek(p)
					return m, processesPeekCmd(m.comp, p.ID)
				}
			case "r":
				m.controlPending = true
				return m, processesListCmd(m.comp)
			case "d", "x":
				if !isProc {
					return m, nil
				}
				if armed != "" {
					m.processesConfirmKill = ""
					m.controlPending = true
					return m, processesKillCmd(m.comp, selected.id)
				}
				m.processesConfirmKill = selected.id
				m.openProcessesSelector()
				return m, nil
			}
		}
		return m, nil
	}

	if m.mode == modeProcessesPeek {
		switch msg.String() {
		case "esc", "q", "enter":
			m.mode = modeProcesses
			m.layout()
			return m, nil
		}
		return m, nil
	}

	// The ctrl+o worker cycle (modeBgPeek): advance with ctrl+o/tab/n, r
	// refreshes the roster and the pane (a fresh transcript window), esc/q back
	// to chat. Switching worker drops the pane: it belongs to the old one.
	if m.mode == modeBgPeek {
		switch msg.String() {
		case "esc", "q":
			m.mode = modeChat
			m.layout()
			return m, nil
		case "ctrl+o", "tab", "n":
			if len(m.bgPeekRoster) > 0 {
				m.bgPeekIdx = (m.bgPeekIdx + 1) % len(m.bgPeekRoster)
			}
			m.resetBgPeekPane()
			m.layout()
			return m, m.loadBgPeekBody()
		case "r":
			m.refreshBgPeekRoster()
			m.resetBgPeekPane()
			m.layout()
			return m, m.loadBgPeekBody()
		}
		return m, nil
	}

	// MCP registry search (modeMcpSearch): enter/a on an installable entry
	// opens the add form prefilled from the entry; esc returns to chat.
	if m.mode == modeMcpSearch {
		key := msg.String()
		if key == "esc" {
			m.mode = modeChat
			m.layout()
			return m, nil
		}
		if selected, ok := m.selector.selected(); ok && selected.kind == selectorMcpEntry &&
			(key == "enter" || key == "a") && !m.busy {
			if entry, ok := selected.payload.(mcpRegistryEntry); ok {
				if !entry.Installable {
					reason := entry.NotInstallable
					if len(entry.Requirements) > 0 {
						reason = strings.Join(entry.Requirements, "; ")
					}
					m.contextNote = t(m.loc, "mcp.entryNotInstallable", reason)
					return m, nil
				}
				m.mcpForm = newRegistryMcpForm(entry, m.width, m.loc)
				m.mode = modeMcpForm
				m.layout()
				return m, nil
			}
		}
	}

	// MCP server management (modeMcp): a = add, e = edit, r = refresh,
	// t/space = enable/disable, d/x = remove (two-stage like providers).
	if m.mode == modeMcp {
		key := msg.String()
		if key == "esc" {
			m.mcpConfirmDelete = ""
			m.mode = modeChat
			m.layout()
			return m, nil
		}
		selected, ok := m.selector.selected()
		armed := m.mcpConfirmDelete
		if armed != "" && (!ok || selected.id != armed) {
			// Selection moved: disarm the pending delete.
			m.mcpConfirmDelete = ""
		}
		if ok && selected.kind == selectorMcpAdd && (key == "a" || key == "enter") {
			m.mcpForm = newMcpForm(m.width, m.loc)
			m.mode = modeMcpForm
			m.layout()
			return m, nil
		}
		if ok && selected.kind == selectorMcpServer && !m.busy {
			switch key {
			case "e":
				if server, ok := selected.payload.(mcpServerSummary); ok {
					m.mcpForm = newEditMcpForm(server, m.width, m.loc)
					m.mode = modeMcpForm
					m.mcpConfirmDelete = ""
					m.layout()
					return m, nil
				}
			case "r":
				m.mcpConfirmDelete = ""
				m.controlPending = true
				return m, mcpRefreshCmd(m.comp, selected.id)
			case "t", " ":
				m.mcpConfirmDelete = ""
				m.controlPending = true
				if server, ok := selected.payload.(mcpServerSummary); ok {
					return m, mcpToggleCmd(m.comp, selected.id, !server.Enabled)
				}
				return m, nil
			case "d", "x", "enter":
				if armed != "" && key != "enter" || armed != "" && key == "enter" {
					// Confirmed: remove it.
					m.mcpConfirmDelete = ""
					m.controlPending = true
					return m, mcpRemoveCmd(m.comp, selected.id)
				}
				if armed == "" && key != "enter" {
					// First press: arm the remove confirmation.
					m.mcpConfirmDelete = selected.id
					return m, nil
				}
			}
		}
	}

	// Let the list own Enter/Esc while editing its filter.
	if m.selector.list.SettingFilter() {
		var cmd tea.Cmd
		m.selector.list, cmd = m.selector.list.Update(msg)
		// A keystroke may have changed the box: in the conversation browser
		// that schedules the debounced store-side search (issue #77).
		if search := m.sessionSearchSync(); search != nil {
			cmd = tea.Batch(cmd, search)
		}
		return m, cmd
	}
	if m.mode == modePlugins && msg.String() == "enter" {
		return m.choosePlugin()
	}
	// The config browser owns two row types of its own (a domain row and a
	// field row are configDomainItem/configFieldItem, not selectorItems), so
	// enter is handled here: falling through to the shared switch below would
	// find no selectable item and swallow Enter, leaving the browser enter-only
	// in one direction.
	//
	// ONLY enter. This check once caught every key, which made the browser a
	// dead end in the literal sense: arrows, j/k, page keys and "/" (the
	// filter) were swallowed before the list ever saw them, and esc could not
	// leave — the reported "I could not navigate with arrow up or down, and
	// there was no way out", while the footer advertised filter/enter/esc.
	// Everything else belongs to the shared handling below.
	if (m.mode == modeConfigDomains || m.mode == modeConfig) &&
		msg.String() == "enter" {
		return m.handleConfigSelectorKey(msg)
	}
	// The conversation browser (modeSessions): `a` shows or hides the subagent
	// sessions the list holds back by default. Handled after the filter guard
	// so typing an `a` into the filter box filters instead of toggling.
	if m.mode == modeSessions && msg.String() == "a" {
		m.showSubagents = !m.showSubagents
		m.rebuildSessionSelector()
		return m, nil
	}
	// Provider management shortcuts (modeProviders only): e = edit the selected
	// provider, d/x = delete it. Two-stage delete: first press arms it, the second
	// (or enter) confirms; navigating or esc disarms.
	if m.mode == modeProviders {
		key := msg.String()
		if key == "esc" {
			m.providerConfirmDelete = ""
			m.providerDeleteErr = ""
			m.mode = modeChat
			m.layout()
			return m, nil
		}
		selected, ok := m.selector.selected()
		armed := m.providerConfirmDelete
		if armed != "" && selected.id != armed {
			// Selection moved: disarm the pending delete.
			m.providerConfirmDelete = ""
		}
		if ok && selected.kind == selectorProvider && !m.busy {
			switch key {
			case "e":
				if p, ok := selected.payload.(providerSummary); ok {
					m.providerForm = newEditProviderForm(p, m.width, m.loc)
					m.mode = modeConnectForm
					m.providerConfirmDelete = ""
					m.layout()
					// Catalog models normalize/prefill the model field; the live
					// endpoint probe (stored credential) refines it when it lands.
					if m.providerForm.catalogID != "" {
						m.providerForm.loading = true
						return m, tea.Batch(
							loadModelsCmd(m.comp, m.providerForm.catalogID),
							loadServedModelsCmd(m.comp, p.Nickname, "", ""))
					}
					return m, loadServedModelsCmd(m.comp, p.Nickname, "", "")
				}
			case "d", "x", "enter":
				if armed != "" {
					// Confirmed: delete it.
					m.providerConfirmDelete = ""
					m.providerDeleteErr = ""
					m.controlPending = true
					return m, removeProviderCmd(m.comp, selected.id)
				}
				if armed == "" && key != "enter" {
					// First press: arm the delete confirmation.
					m.providerConfirmDelete = selected.id
					return m, nil
				}
			}
		}
	}
	if msg.String() == "esc" {
		m.mode = modeChat
		m.layout()
		return m, nil
	}
	// Type-to-filter in the model picker: a printable keystroke starts the
	// fuzzy filter instead of requiring "/" first — the filter then owns the
	// rest of the typing, narrowing on provider nickname or model id (see
	// allModelSelectorItems). Scoped to modeModels so every other selector
	// keeps its command keys (e/d/x in /provider, a in /session).
	if m.mode == modeModels && !m.selector.list.SettingFilter() && autoFilterRune(msg) {
		var startCmd, typeCmd tea.Cmd
		m.selector.list, startCmd = m.selector.list.Update(filterStartMsg())
		m.selector.list, typeCmd = m.selector.list.Update(msg)
		return m, tea.Batch(startCmd, typeCmd)
	}
	if msg.String() != "enter" {
		var cmd tea.Cmd
		m.selector.list, cmd = m.selector.list.Update(msg)
		// Same hook as the filter-editing branch for keys that reach the list
		// here ("/" starting the filter, arrows): observe the box afterwards.
		if search := m.sessionSearchSync(); search != nil {
			cmd = tea.Batch(cmd, search)
		}
		return m, cmd
	}

	selected, ok := m.selector.selected()
	if !ok {
		return m, nil
	}
	switch m.mode {
	case modeProviders:
		if m.busy {
			m.contextNote = t(m.loc, "note.betweenTurnsProvider")
			m.mode = modeChat
			return m, nil
		}
		switch selected.kind {
		case selectorConnect:
			m.openCatalogProviderSelector()
			return m, nil
		case selectorOAuthOpenAIBrowser:
			m.controlPending = true
			return m, startOAuthCmd(m.comp, m.loc, oauthProtocolCodex, oauthMethodBrowser)
		case selectorOAuthOpenAIDevice:
			m.controlPending = true
			return m, startOAuthCmd(m.comp, m.loc, oauthProtocolCodex, oauthMethodDevice)
		case selectorOAuthAnthropic:
			m.controlPending = true
			return m, startOAuthCmd(m.comp, m.loc, oauthProtocolAnthropic, oauthMethodBrowser)
		case selectorEnvironment:
			m.controlPending = true
			return m, useEnvironmentProviderCmd(m.comp, m.session)
		case selectorProvider:
			m.controlPending = true
			return m, setConversationProviderCmd(m.comp, m.session, selected.id)
		default:
			return m, nil
		}

	case modeCatalogProviders:
		var template *catalogProvider
		if selected.kind == selectorCatalogProvider {
			value := selected.payload.(catalogProvider)
			template = &value
		}
		m.providerForm = newProviderForm(template, m.runtime, m.width, m.loc)
		m.mode = modeConnectForm
		m.layout()
		// Fetch the provider's catalog models so the form can prefill a
		// model id (or normalize what the runtime already resolved).
		if m.providerForm.catalogID != "" {
			m.providerForm.loading = true
			return m, loadModelsCmd(m.comp, m.providerForm.catalogID)
		}
		return m, nil

	case modeModels:
		previous := m.modelOverride
		previousProvider := m.providerOverride
		var pinProvider string
		if selected.kind == selectorProviderDefaultModel {
			m.modelOverride = ""
		} else if selected.kind == selectorModel {
			// A cross-provider row pins provider AND model in one call, so no
			// window pairs the new model with the old provider. The row's provider
			// may be a catalog id rather than the stored nickname, so map it; and
			// when this harness cannot serve that provider at all, refuse the
			// pairing BEFORE touching the model — a model-only pin sends the id to
			// whatever provider the environment defaults to, which is how a
			// Synthetic model id reached api.deepseek.com and came back as a raw
			// 400 naming DeepSeek's own models.
			if candidate, ok := selected.payload.(modelCandidate); ok && candidate.Provider != "" {
				nick, found := m.storedNicknameFor(candidate.Provider)
				if !found {
					m.mode = modeChat
					m.controlPending = false
					m.addBlock(blockError, t(m.loc, "note.providerMissing", candidate.Provider))
					m.syncViewport(true)
					return m, nil
				}
				pinProvider = nick
				m.providerOverride = nick
			}
			m.modelOverride = selected.id
			m.runtime.Model = selected.id
			if candidate, ok := selected.payload.(modelSummary); ok && candidate.Limit.Context > 0 {
				m.runtime.Context = candidate.Limit.Context
				m.runtime.ContextSource = "catalog"
			}
		} else {
			return m, nil
		}
		m.mode = modeChat
		m.controlPending = true
		m.contextNote = t(m.loc, "note.savingModel")
		m.layout()
		if pinProvider != "" {
			return m, setConversationProviderModelCmd(m.comp, m.session,
				pinProvider, m.modelOverride, previousProvider, previous)
		}
		return m, setConversationModelCmd(m.comp, m.session, m.modelOverride, previous)
	case modeThemes:
		name := selected.id
		if !m.setTheme(name) {
			return m, nil
		}
		persistTheme(name)
		m.mode = modeChat
		m.layout()
		m.addBlock(blockMeta, t(m.loc, "theme.switched", name))
		m.syncViewport(true)
		return m, nil
	case modeProfiles:
		// The profile applies to conversations created from here on, so it
		// is client state rather than a per-conversation override (see
		// /profile NAME, which shares the same field).
		switch selected.kind {
		case selectorProfileNew:
			m.profileForm = newProfileForm(m.width, m.loc)
			m.mode = modeProfileForm
			m.layout()
			return m, m.profileForm.focusField(0)
		case selectorProfileDefault:
			m.toolProfile = ""
		case selectorProfile:
			m.toolProfile = selected.id
		default:
			return m, nil
		}
		m.mode = modeChat
		m.layout()
		if m.toolProfile == "" {
			m.addBlock(blockMeta, t(m.loc, "profile.cleared"))
		} else {
			m.addBlock(blockMeta, t(m.loc, "profile.selected", m.toolProfile))
		}
		m.syncViewport(true)
		return m, nil
	case modeAgents:
		// The definition applies to conversations created from here on, so it
		// is client state rather than a per-conversation override — the same
		// rule as the toolset, and for the same reason: a born conversation's
		// prompt and watermark are frozen and the harness refuses to re-birth.
		switch selected.kind {
		case selectorAgentDefNone:
			m.agent = ""
		case selectorAgentDef:
			m.agent = selected.id
		default:
			return m, nil
		}
		m.mode = modeChat
		m.layout()
		if def, ok := selected.payload.(agentDefSummary); ok {
			m.addBlock(blockMeta, describeAgentChange(m.loc, m.agent, []agentDefSummary{def}))
		} else {
			m.addBlock(blockMeta, t(m.loc, "agent.cleared"))
		}
		m.syncViewport(true)
		return m, nil
	case modeSkills:
		// Loading is a turn, so it is refused mid-turn (skills.busy) rather
		// than queued: the human can retry, and a queued load would enter
		// context at a moment they did not choose.
		if selected.kind != selectorSkill {
			return m, nil
		}
		name, ok := selected.payload.(skillSummary)
		if !ok || name.Name == "" {
			return m, nil
		}
		m.mode = modeChat
		m.layout()
		return m.loadSkill(name.Name)
	case modeSessions:
		switch selected.kind {
		case selectorNewSession:
			return m.startNewSession()
		case selectorSession:
			if selected.id == m.session {
				// Re-selecting the current session just dismisses the
				// browser; switching would wipe the transcript.
				m.mode = modeChat
				m.layout()
				return m, nil
			}
			m, historyCmd := m.switchSessionWithHistory(selected.id)
			return m, tea.Batch(historyCmd, bootstrapBackendCmd(m.comp, selected.id))
		}
		return m, nil
	}
	return m, nil
}

func (m model) submitProviderForm() (tea.Model, tea.Cmd) {
	if m.controlPending || m.providerForm.saving {
		return m, nil
	}
	values, err := m.providerForm.values()
	if err != nil {
		m.providerForm.err = err.Error()
		return m, nil
	}
	m.providerForm.err = ""
	m.providerForm.saving = true
	m.controlPending = true
	if m.providerForm.edit {
		return m, updateProviderCmd(m.comp, values)
	}
	// Connect form: probe the endpoint with the typed credentials first so
	// the saved model id is spelled exactly as the provider serves it (the
	// probe also validates the key/URL before the provider is stored).
	return m, probeThenAddProviderCmd(m.comp, values)
}

// submitMcpForm saves the /mcp form. The manager validates the server with
// one real connect before storing, so saving may take a while on first runs
// (npx/uvx downloads) — the form stays up with a saving hint until the
// action completes.
func (m model) submitMcpForm() (tea.Model, tea.Cmd) {
	if m.controlPending || m.mcpForm.saving {
		return m, nil
	}
	values, err := m.mcpForm.values()
	if err != nil {
		m.mcpForm.err = err.Error()
		return m, nil
	}
	m.mcpForm.err = ""
	m.mcpForm.saving = true
	m.controlPending = true
	if m.mcpForm.edit {
		return m, mcpEditCmd(m.comp, values)
	}
	return m, mcpAddCmd(m.comp, values)
}

// submitLspForm saves the /lsp form. Saving always writes a user registry
// entry (adding a new server, or overriding a built-in of the same name);
// the component takes it live on the next lsp call.
func (m model) submitLspForm() (tea.Model, tea.Cmd) {
	if m.controlPending || m.lspForm.saving {
		return m, nil
	}
	values, err := m.lspForm.values()
	if err != nil {
		m.lspForm.err = err.Error()
		return m, nil
	}
	m.lspForm.err = ""
	m.lspForm.saving = true
	m.controlPending = true
	return m, lspSaveCmd(m.comp, values)
}

// probeThenAddProviderCmd chains a provider_models probe (explicit
// baseUrl/apiKey) into the provider_add call. A failed probe still saves —
// the endpoint may simply lack a /models route — but the model id is then
// whatever normalization produced from the catalog.

// cycleThinkingLevel advances the reasoning-display level (full → brief →
// off → full). Persists across session switches: it is a display preference,
// not per-conversation state.
func (m *model) cycleThinkingLevel() {
	m.thinkLevel = (m.thinkLevel + 1) % 3
	m.invalidatePieces()
}

// effortCycle is the LLM thinking-effort rotation for shift+tab: empty means
// the provider default (no reasoning_effort sent at all). max is the deepest
// level core accepts and is not a synonym for high on providers that expose
// one — DeepSeek maps minimal/low→low, medium/xhigh→high and max→max — so the
// TUI offers the same ladder the web UI does.
//
// none and minimal are explicit no/low-reasoning and are NOT the same as the
// empty entry: empty omits the field so the provider picks, while none asks
// for no reasoning at all (measured: the same prompt returned a long reasoning
// trace with the field absent and none with `none`). minimal sits alongside it
// because the OpenAI family takes it and Synthetic accepts it even where its
// own /models metadata does not list it.
//
// This is a preference ladder, not a capability list: a model may reject a
// level it does not implement (one alias declares none/low/medium/high and
// 400s on max). core and the llm component therefore retry once without the
// field rather than failing the turn, so a rejected level costs the effort,
// not the answer.
var effortCycle = []string{"", "none", "minimal", "low", "medium", "high", "xhigh", "max"}

// nextThinkingEffort returns the effort level following the current
// per-conversation selection.
func (m model) nextThinkingEffort() string {
	idx := -1
	for i, level := range effortCycle {
		if level == m.thinkingEffort {
			idx = i
			break
		}
	}
	return effortCycle[(idx+1)%len(effortCycle)]
}

// effortLabel renders the current effort for the header chip; the empty
// selection (provider default) reads as "auto".
func (m model) effortLabel() string {
	if m.thinkingEffort == "" {
		return "auto"
	}
	return m.thinkingEffort
}

// applyThinkingEffort folds a persisted thinking-effort save into the model.
// Like modelActionMsg, a completion for the old session is dropped.
func (m *model) applyThinkingEffort(msg thinkingEffortMsg) {
	if msg.Session != m.session {
		return
	}
	m.controlPending = false
	if msg.Err != nil {
		m.contextNote = msg.Err.Error()
		m.addBlock(blockError, msg.Err.Error())
		m.syncViewport(true)
		return
	}
	m.thinkingEffort = msg.Effort
	m.contextNote = ""
	m.addBlock(blockMeta, t(m.loc, "chat.thinkingEffort", t(m.loc, "level."+m.effortLabel())))
	m.syncViewport(true)
}

func (m model) detailedRuntimeStatus() string {
	lines := []string{
		t(m.loc, "status.detailProvider", valueOr(m.runtime.Provider, t(m.loc, "status.unknown")), valueOr(m.runtime.ProviderSource, t(m.loc, "status.unknownSource"))),
		t(m.loc, "status.detailModel", valueOr(m.runtime.Model, t(m.loc, "status.unknown"))),
		t(m.loc, "status.detailCatalog", valueOr(m.runtime.Catalog, t(m.loc, "status.none"))),
	}
	// Which harness (clone) this tui is attached to — root + git revision,
	// exactly what core prints at startup. Empty when the harness predates
	// identity publication.
	if m.harnessIdentity.Root != "" {
		hash := valueOr(m.harnessIdentity.GitHash, t(m.loc, "status.unknown"))
		lines = append(lines, t(m.loc, "status.detailHarness", m.harnessIdentity.Root, hash))
	}
	// This tui's own build, next to the harness line so a stale binary is
	// obvious. The builder copies sources into an isolated module, so the
	// binary carries no VCS revision of its own; provenance comes from the
	// plugins component when this binary is a managed install.
	lines = append(lines, m.selfStatusLine())
	lines = append(lines,
		t(m.loc, "status.detailContext", formatTokens(m.runtime.Context), valueOr(m.runtime.ContextSource, t(m.loc, "status.unknownSource"))),
		t(m.loc, "status.detailOutput", formatTokens(m.runtime.Output), valueOr(m.runtime.OutputSource, t(m.loc, "status.unknownSource"))),
		t(m.loc, "status.detailUsed", formatTokens(m.contextUsed), fmt.Sprintf("%.1f%%", contextPercent(m.contextUsed, m.runtime.Context)*100)),
	)
	// Cache-hit economics: only shown once the provider has reported a
	// cached-input breakdown (the ratio is undefined before that).
	if m.cachePrompt > 0 {
		hit := float64(m.cacheHits) / float64(m.cachePrompt) * 100
		lines = append(lines, t(m.loc, "status.detailCache",
			formatTokens(m.cacheHits), formatTokens(m.cachePrompt), fmt.Sprintf("%.1f%%", hit)))
	}
	if m.providerStatus.Provider.StripPrefix {
		lines = append(lines, t(m.loc, "status.detailStrip"))
	}
	if m.modelOverride != "" {
		lines = append(lines, t(m.loc, "status.detailOverride", m.modelOverride))
	}
	return strings.Join(lines, "\n")
}

// selfStatusLine renders this tui's own identity for /status: version and
// binary path always, plus the plugin package's pinned ref and commit when
// the binary is a managed install. The ref@commit is what separates two
// builds that share the same component version.
func (m model) selfStatusLine() string {
	self := m.selfIdentity
	version := valueOr(self.Version, t(m.loc, "status.unknown"))
	if self.Binary == "" {
		return t(m.loc, "status.detailTui", version)
	}
	location := self.Binary
	if self.Package != "" {
		ref := valueOr(self.Ref, t(m.loc, "status.unknown"))
		commit := self.Commit
		if len(commit) > 7 {
			commit = commit[:7]
		}
		if commit != "" {
			ref += " " + commit
		}
		location = fmt.Sprintf("%s (%s @ %s)", location, self.Package, ref)
	}
	return t(m.loc, "status.detailTui", version) + " " + location
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
