package main

// /expert — the human's control and readout for the advisory peer
// (components/expert in the harness; docs/MANUAL.md "Expert advisory peer").
//
// The peer announces itself on the bus (ev.expert.follow/unfollow/steer), which
// the header chip reflects. /expert adds the two things a human asks for from
// the keyboard: arm or stop a follow for THIS conversation (/expert on|off) and
// switch automatic following on or off harness-wide (/expert auto on|off).
// A bare /expert is the readout: whether this conversation is followed, the
// auto setting, the judge model and the counters.
//
// The on/off calls are the expert component's own tools (expert_follow /
// expert_unfollow, approval-gated: expert_follow goes through core.invoke with
// the session context so the approval prompt names this conversation).
// auto on/off patches the declared expert.follow domain, the same path /config
// uses — the TUI knows no owner forms, only the domain name.

import (
	"encoding/json"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	sdk "niffler.dev/sdk"
)

// expertSubcommands are /expert's declared subcommands: `on`/`off` arm or stop
// a follow for the shown conversation, `auto` takes an on/off argument and
// flips the harness-wide domain setting, `status` is the readout and `config`
// opens the settings editor for the expert.follow domain.
var expertSubcommands = []slashSubcommand{
	{name: "on", run: expertOn},
	{name: "off", run: expertOff},
	{name: "auto", run: expertAuto},
	{name: "status", run: expertStatus},
	{name: "config", run: expertConfigOpen},
}

const expertDomain = "expert.follow"

type expertControlMsg struct {
	action string // "on" | "off" | "auto"
	state  string // "on"/"off" for auto
	err    error
}

type expertStatusMsg struct {
	status map[string]any
	err    error
}

type expertAutoMsg struct {
	auto bool
	err  error
}

func expertFollowCmd(comp *sdk.Component, session string, on bool) tea.Cmd {
	action := "on"
	tool := "expert_follow"
	if !on {
		action = "off"
		tool = "expert_unfollow"
	}
	return func() tea.Msg {
		// A session-scoped tool control (core.session {invoke}): it runs through
		// this conversation's own dispatch gate, so workspace fences, the
		// approval prompt (expert_follow is approval: always) and attribution
		// are the conversation's, not a bare core.invoke's.
		raw, err := comp.Request("core", "session", map[string]any{
			"sessionId": session,
			"invoke":    map[string]any{"tool": tool, "arguments": map[string]any{"session_id": session}},
		}, controlTimeout)
		if err != nil {
			return expertControlMsg{action: action, err: err}
		}
		var wrapper struct {
			Result json.RawMessage `json:"result"`
			Error  string          `json:"error"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil {
			return expertControlMsg{action: action, err: err}
		}
		if wrapper.Error != "" {
			return expertControlMsg{action: action, err: fmt.Errorf("%s", wrapper.Error)}
		}
		var verdict struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		_ = json.Unmarshal(wrapper.Result, &verdict)
		if verdict.Error != "" {
			return expertControlMsg{action: action, err: fmt.Errorf("%s", verdict.Error)}
		}
		return expertControlMsg{action: action}
	}
}

// expertAutoCmd patches the declared expert.follow domain. The value lives
// with the owner (components/expert); this client only names the domain and
// the property, exactly like /config does.
func expertAutoCmd(comp *sdk.Component, on bool) tea.Cmd {
	return func() tea.Msg {
		var fresh struct {
			OK   bool `json:"ok"`
			Rev  int  `json:"rev"`
			Code string
		}
		if err := requestInto(comp, "config", "config_get",
			map[string]any{"domain": expertDomain}, &fresh); err != nil {
			return expertAutoMsg{err: err}
		}
		if !fresh.OK {
			return expertAutoMsg{err: fmt.Errorf("config domain %s is unavailable", expertDomain)}
		}
		_, err := configApply(comp, expertDomain, map[string]any{"auto": on}, fresh.Rev)
		return expertAutoMsg{auto: on, err: err}
	}
}

// expertStatusCmd reads both halves: expert_status for the follow/counters and
// the config_get for the auto setting. One round trip each, then one message.
func expertStatusCmd(comp *sdk.Component, session string) tea.Cmd {
	return func() tea.Msg {
		status := map[string]any{}
		// Session form first: it names the follow, its counters and tokens.
		var st struct {
			OK        bool           `json:"ok"`
			Error     string         `json:"error"`
			Judgments int            `json:"judgments"`
			Silences  int            `json:"silences"`
			Steers    int            `json:"steers"`
			Accepted  int            `json:"accepted"`
			Errors    int            `json:"errors"`
			Tokens    map[string]int `json:"tokens"`
		}
		if err := requestIntoTimeout(comp, "expert", "expert_status",
			map[string]any{"session_id": session}, &st, controlTimeout); err != nil {
			return expertStatusMsg{err: err}
		}
		if st.OK {
			status["following"] = true
			status["judgments"] = st.Judgments
			status["silences"] = st.Silences
			status["steers"] = st.Steers
			status["accepted"] = st.Accepted
			status["errors"] = st.Errors
			status["tokens"] = st.Tokens
		} else {
			// Not following this conversation is the normal state, not an
			// error: the aggregate read still shows the lifetime counters.
			status["following"] = false
			var agg struct {
				OK        bool           `json:"ok"`
				Judgments int            `json:"judgments"`
				Silences  int            `json:"silences"`
				Steers    int            `json:"steers"`
				Accepted  int            `json:"accepted"`
				Errors    int            `json:"errors"`
				Tokens    map[string]int `json:"tokens"`
			}
			if err := requestIntoTimeout(comp, "expert", "expert_status",
				map[string]any{}, &agg, controlTimeout); err == nil && agg.OK {
				status["judgments"] = agg.Judgments
				status["silences"] = agg.Silences
				status["steers"] = agg.Steers
				status["accepted"] = agg.Accepted
				status["errors"] = agg.Errors
				status["tokens"] = agg.Tokens
			}
		}
		var dom struct {
			OK     bool                       `json:"ok"`
			Values map[string]json.RawMessage `json:"values"`
		}
		if err := requestInto(comp, "config", "config_get",
			map[string]any{"domain": expertDomain}, &dom); err == nil && dom.OK {
			status["domainAvailable"] = true
			auto := false
			if raw, ok := dom.Values["auto"]; ok {
				_ = json.Unmarshal(raw, &auto)
			}
			status["auto"] = auto
			status["judgeModel"] = configValueOr(dom.Values, "judgeModel", "")
			status["judgeProvider"] = configValueOr(dom.Values, "judgeProvider", "")
			status["minToolCalls"] = configValueOr(dom.Values, "minToolCalls", 4)
			status["maxFollows"] = configValueOr(dom.Values, "maxFollows", 3)
			status["skipPrefixes"] = configValueOr(dom.Values, "skipPrefixes", "bench-,test-")
		} else {
			status["domainAvailable"] = false
		}
		return expertStatusMsg{status: status}
	}
}

// configValueOr decodes one stored config value, or returns the default when
// the human never set it (config_get reports only explicit values in
// `values`).
func configValueOr(values map[string]json.RawMessage, key string, dflt any) any {
	raw, ok := values[key]
	if !ok {
		return dflt
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return dflt
	}
	return v
}

func localExpert(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected {
		m.contextNote = t(m.loc, "note.notConnected")
		return m, nil
	}
	argument = strings.TrimSpace(argument)
	if argument == "" {
		// Bare /expert is the readout.
		return m, expertStatusCmd(m.comp, m.session)
	}
	first, rest := splitCommand(argument)
	sub, ok := cmd.localSubcommand(first)
	if !ok {
		m.addBlock(blockError, t(m.loc, "expert.usage"))
		m.syncViewport(true)
		return m, nil
	}
	return sub.run(m, cmd, rest)
}

func expertOn(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	m.controlPending = true
	return m, expertFollowCmd(m.comp, m.session, true)
}

func expertOff(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	m.controlPending = true
	return m, expertFollowCmd(m.comp, m.session, false)
}

func expertAuto(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	state := strings.ToLower(strings.TrimSpace(argument))
	switch state {
	case "on", "off":
		m.controlPending = true
		return m, expertAutoCmd(m.comp, state == "on")
	default:
		// No explicit state: read and show the current setting (a toggle
		// needs to know what it would flip from; on/off covers both).
		return m, expertStatusCmd(m.comp, m.session)
	}
}

func expertStatus(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	return m, expertStatusCmd(m.comp, m.session)
}

// expertConfigOpen is /expert config: the same field editor /config <domain>
// opens. One domain name, no per-owner form — the TUI still knows nothing
// about expert's schema.
func expertConfigOpen(m model, cmd slashCommand, argument string) (tea.Model, tea.Cmd) {
	m.configEditing = expertDomain
	m.configFields = nil
	m.configNote = t(m.loc, "config.loading")
	m.mode = modeConfig
	m.layout()
	return m, configDetailCmd(m.comp, expertDomain)
}

// applyExpertStatusMsg renders the readout as one meta block.
func (m *model) applyExpertStatusMsg(msg expertStatusMsg) {
	if msg.err != nil {
		m.contextNote = msg.err.Error()
		m.addBlock(blockError, t(m.loc, "expert.title")+": "+msg.err.Error())
		m.syncViewport(true)
		return
	}
	st := msg.status
	var lines []string
	lines = append(lines, t(m.loc, "expert.title"))
	if following, _ := st["following"].(bool); following {
		lines = append(lines, "  "+t(m.loc, "expert.following"))
	} else {
		lines = append(lines, "  "+t(m.loc, "expert.notFollowing"))
	}
	if domOK, _ := st["domainAvailable"].(bool); domOK {
		if auto, _ := st["auto"].(bool); auto {
			lines = append(lines, "  "+t(m.loc, "expert.autoOn"))
		} else {
			lines = append(lines, "  "+t(m.loc, "expert.autoOff"))
		}
		jm, jp := "", ""
		if v, ok := st["judgeModel"].(string); ok {
			jm = v
		}
		if v, ok := st["judgeProvider"].(string); ok {
			jp = v
		}
		lines = append(lines, "  "+t(m.loc, "expert.judge", jp, jm))
		if jp == "" || jm == "" {
			lines = append(lines, "  "+t(m.loc, "expert.judgeMissing"))
		}
		lines = append(lines, "  "+t(m.loc, "expert.thresholds",
			fmt.Sprint(st["minToolCalls"]), fmt.Sprint(st["maxFollows"]),
			fmt.Sprint(st["skipPrefixes"])))
	} else {
		lines = append(lines, "  "+t(m.loc, "expert.autoUnavailable"))
	}
	lines = append(lines, "  "+t(m.loc, "expert.counters",
		fmt.Sprint(st["judgments"]), fmt.Sprint(st["silences"]),
		fmt.Sprint(st["steers"]), fmt.Sprint(st["accepted"]),
		fmt.Sprint(st["errors"])))
	var tok map[string]int
	if v, ok := st["tokens"].(map[string]int); ok {
		tok = v
	}
	if tok != nil {
		lines = append(lines, "  "+t(m.loc, "expert.tokens",
			fmt.Sprint(tok["prompt"]), fmt.Sprint(tok["cached"]),
			fmt.Sprint(tok["completion"])))
	}
	lines = append(lines, "  "+t(m.loc, "expert.configHint"))
	m.addBlock(blockMeta, strings.Join(lines, "\n"))
	m.syncViewport(true)
}
