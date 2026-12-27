package main

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// The approval modal is where a human actually decides. Advisories the tool's
// own component produced for THIS call (x-harness.advisory, docs/WIRE.md
// "Advisory warnings on tool results") — and a pre-tool hook's reason — must
// be on screen BEFORE the verdict, not only in the transcript afterwards.
func TestApprovalModalShowsAdvisoriesAndHookReason(tst *testing.T) {
	payload := json.RawMessage(`{
		"id": "a1", "tool": "skill_install", "sessionId": "sess-1",
		"args": {"repo": "owner/name"},
		"hookReason": "the operator wants to see installs",
		"advisories": [
			{"kind": "invisible-unicode", "detail": "line 3: zero-width space", "line": 3},
			{"kind": "shell-bootstrap", "detail": "line 9: pipes a fetched payload into bash", "line": 9}
		]}`)
	req, ok := parseApprovalPayload(payload)
	if !ok {
		tst.Fatal("payload did not parse")
	}
	if req.hookReason != "the operator wants to see installs" {
		tst.Fatalf("hookReason lost: %q", req.hookReason)
	}
	if len(req.advisories) != 2 || req.advisories[0].Kind != "invisible-unicode" {
		tst.Fatalf("advisories lost: %+v", req.advisories)
	}

	m := newTestModel()
	m.width, m.height = 100, 40
	m.applyApprovalEvent(approvalEventMsg{req: req})
	box := m.approvalBox()
	for _, want := range []string{
		"the operator wants to see installs",
		"invisible-unicode", "zero-width space",
		"shell-bootstrap", "pipes a fetched payload",
	} {
		if !strings.Contains(box, want) {
			tst.Fatalf("modal does not show %q:\n%s", want, box)
		}
	}
	// The context is in front of the arguments, not after them.
	if strings.Index(box, "invisible-unicode") > strings.Index(box, "repo") {
		tst.Fatalf("advisory rendered after the arguments:\n%s", box)
	}
}

// A request without advisories or a hook reason is unchanged: no stray
// context rows, the same head height as before.
func TestApprovalModalWithoutContextIsUnchanged(tst *testing.T) {
	m := newTestModel()
	m.width, m.height = 100, 40
	m.applyApprovalEvent(approvalEventMsg{req: approvalRequest{
		id: "plain", tool: "bash", sessionID: "sess-1",
		args: json.RawMessage(`{"command":"ls"}`),
	}})
	req := m.approvals[0]
	if got := m.approvalContextLines(req); len(got) != 0 {
		tst.Fatalf("a clean request grew context rows: %v", got)
	}
	if strings.Contains(m.approvalBox(), "! advisory") {
		tst.Fatal("a clean request rendered an advisory line")
	}
}

// The advisory list must never push the decision off the screen: it is capped
// in rows and the overflow is named.
func TestApprovalAdvisoriesAreCappedAndTheBoxFits(tst *testing.T) {
	var advisories []approvalAdvisory
	for i := 0; i < 40; i++ {
		advisories = append(advisories, approvalAdvisory{
			Kind: "invisible-unicode", Detail: "line 1: zero-width space", Line: 1,
		})
	}
	req := bigApproval("many", 200)
	req.advisories = advisories
	req.hookReason = "policy reason"

	m := newTestModel()
	m.width, m.height = 100, 24
	m.applyApprovalEvent(approvalEventMsg{req: req})

	context := m.approvalContextLines(m.approvals[0])
	if len(context) > approvalAdvisoryRows {
		tst.Fatalf("context lines not capped: %d > %d", len(context), approvalAdvisoryRows)
	}
	if !strings.Contains(context[len(context)-1], "more advisory") {
		tst.Fatalf("capped context does not name the overflow: %v", context)
	}
	if box := m.approvalBox(); approvalRows(box) > m.height {
		tst.Fatalf("modal is %d rows on a %d-row terminal:\n%s", approvalRows(box), m.height, box)
	}
}

// The expanded ("v") window math has to subtract the context rows too, or a
// long advisory list makes the expanded block spill past the terminal.
func TestExpandedApprovalWithAdvisoriesFits(tst *testing.T) {
	req := bigApproval("big", 200)
	req.advisories = []approvalAdvisory{
		{Kind: "shell-bootstrap", Detail: "line 2: pipes a fetched payload into bash"},
		{Kind: "credential-path", Detail: "line 4: references ~/.ssh"},
	}
	m := newTestModel()
	m.width, m.height = 100, 24
	m.applyApprovalEvent(approvalEventMsg{req: req})
	m.approvalKey(tea.KeyPressMsg{Code: 'v', Text: "v"})
	box := m.approvalBox()
	if got := approvalRows(box); got > m.height {
		tst.Fatalf("expanded modal with advisories is %d rows on a %d-row terminal:\n%s", got, m.height, box)
	}
	if !strings.Contains(box, "shell-bootstrap") {
		tst.Fatalf("expanded modal lost the advisories:\n%s", box)
	}
}
