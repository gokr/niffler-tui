// /expert — the human's control for the advisory peer: dispatch, the
// on/off/auto/status handlers, the readout rendering and the header chip.
package main

import (
	"errors"
	"strings"
	"testing"
)

func TestExpertCommandIsDeclaredWithSubcommands(t *testing.T) {
	cmd, ok := builtinCommand("expert")
	if !ok {
		t.Fatal("/expert is not registered")
	}
	for _, sub := range []string{"on", "off", "auto", "status", "config"} {
		if _, ok := cmd.localSubcommand(sub); !ok {
			t.Errorf("/expert %s is not declared", sub)
		}
	}
}

func TestExpertLocalDispatch(t *testing.T) {
	m := newTestModel()
	m.connected = true
	m.session = "conv-x"

	// A bare /expert is the readout: a status command, no controlPending.
	updated, cmd := m.executeLocalCommand("/expert")
	if cmd == nil {
		t.Fatal("/expert produced no command (expected the status read)")
	}
	if updated.(model).controlPending {
		t.Fatal("/expert status marked the control plane pending")
	}

	// /expert on arms a follow for this conversation.
	updated, cmd = updated.(model).executeLocalCommand("/expert on")
	if cmd == nil {
		t.Fatal("/expert on produced no command")
	}
	if !updated.(model).controlPending {
		t.Fatal("/expert on did not mark the control plane pending")
	}

	// /expert off stops it.
	updated, cmd = updated.(model).executeLocalCommand("/expert off")
	if cmd == nil || !updated.(model).controlPending {
		t.Fatal("/expert off did not issue a control")
	}

	// /expert auto on flips the domain setting; a bare /expert auto reads.
	updated, cmd = updated.(model).executeLocalCommand("/expert auto on")
	if cmd == nil || !updated.(model).controlPending {
		t.Fatal("/expert auto on did not issue a control")
	}
	updated2, _ := updated.(model).Update(expertAutoMsg{auto: true})
	if got := updated2.(model); got.controlPending || !strings.Contains(got.contextNote, "following on") {
		t.Fatalf("auto msg = pending %v note %q", got.controlPending, got.contextNote)
	}
	updated = updated2
	updated, cmd = updated.(model).executeLocalCommand("/expert auto")
	if cmd == nil || updated.(model).controlPending {
		t.Fatal("/expert auto (no state) should read the status")
	}

	// An unknown subcommand reports the usage instead of doing anything.
	updated, cmd = updated.(model).executeLocalCommand("/expert bogus")
	if cmd != nil {
		t.Fatal("/expert bogus issued a command")
	}
	blocks := updated.(model).blocks
	if len(blocks) == 0 || !strings.Contains(blocks[len(blocks)-1].text, "/expert") {
		t.Fatalf("/expert bogus produced no usage block: %+v", blocks)
	}
}

func TestExpertControlMsgUpdatesStateAndNote(t *testing.T) {
	m := newTestModel()
	m.session = "conv-x"

	updated, _ := m.Update(expertControlMsg{action: "on"})
	got := updated.(model)
	if !got.expert.following || got.controlPending {
		t.Fatalf("on: following=%v pending=%v", got.expert.following, got.controlPending)
	}
	if !strings.Contains(got.contextNote, "following") {
		t.Fatalf("on note = %q", got.contextNote)
	}

	updated, _ = got.Update(expertControlMsg{action: "off"})
	got = updated.(model)
	if got.expert.following {
		t.Fatal("off kept the following flag")
	}
	if !strings.Contains(got.contextNote, "stopped following") {
		t.Fatalf("off note = %q", got.contextNote)
	}

	updated, _ = got.Update(expertControlMsg{action: "on", err: errors.New("approval denied")})
	got = updated.(model)
	if got.controlPending || !strings.Contains(got.contextNote, "approval denied") {
		t.Fatalf("error: pending=%v note=%q", got.controlPending, got.contextNote)
	}
	if got.expert.following {
		t.Fatal("a failed /expert on marked the follow active")
	}

	updated, _ = got.Update(expertAutoMsg{err: errors.New("domain unavailable")})
	got = updated.(model)
	if !strings.Contains(got.contextNote, "domain unavailable") {
		t.Fatalf("auto failure note = %q", got.contextNote)
	}
}

func TestExpertStatusReadout(t *testing.T) {
	m := newTestModel()
	m.session = "conv-x"

	m.applyExpertStatusMsg(expertStatusMsg{status: map[string]any{
		"following":       false,
		"domainAvailable": true,
		"auto":            true,
		"judgeModel":      "syn:small:text",
		"judgeProvider":   "synthetic",
		"minToolCalls":    4,
		"maxFollows":      3,
		"skipPrefixes":    "bench-,test-",
		"judgments":       7,
		"silences":        6,
		"steers":          1,
		"accepted":        1,
		"errors":          0,
		"tokens":          map[string]int{"prompt": 100, "cached": 80, "completion": 20},
	}})
	blocks := m.blocks
	if len(blocks) == 0 {
		t.Fatal("status produced no block")
	}
	text := blocks[len(blocks)-1].text
	for _, want := range []string{
		"not following", "automatic following: ON", "syn:small:text",
		"judgments 7", "steers 1", "prompt 100", "/expert config",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("status readout missing %q:\n%s", want, text)
		}
	}

	// Without a configured judge the readout says so and never claims the
	// judge is "the conversation's own model".
	m = newTestModel()
	m.applyExpertStatusMsg(expertStatusMsg{status: map[string]any{
		"following": false, "domainAvailable": true, "auto": true,
		"judgeModel": "", "judgeProvider": "",
		"minToolCalls": 4, "maxFollows": 3, "skipPrefixes": "bench-,test-",
		"judgments": 0, "silences": 0, "steers": 0, "accepted": 0, "errors": 0,
	}})
	text = m.blocks[len(m.blocks)-1].text
	if !strings.Contains(text, "judge not configured") ||
		strings.Contains(text, "conversation's own model") {
		t.Fatalf("readout without a judge:\n%s", text)
	}

	// A missing domain is reported, not hidden.
	m = newTestModel()
	m.applyExpertStatusMsg(expertStatusMsg{status: map[string]any{
		"following": true, "domainAvailable": false, "judgments": 0,
		"silences": 0, "steers": 0, "accepted": 0, "errors": 0,
	}})
	text = m.blocks[len(m.blocks)-1].text
	if !strings.Contains(text, "following this conversation") ||
		!strings.Contains(text, "domain unavailable") {
		t.Fatalf("readout with no domain:\n%s", text)
	}
}

func TestExpertConfigOpensTheDomainEditor(t *testing.T) {
	m := newTestModel()
	m.connected = true
	m.session = "conv-x"
	updated, cmd := m.executeLocalCommand("/expert config")
	if cmd == nil {
		t.Fatal("/expert config produced no command")
	}
	got := updated.(model)
	if got.mode != modeConfig || got.configEditing != expertDomain {
		t.Fatalf("/expert config: mode=%v editing=%q", got.mode, got.configEditing)
	}
}
