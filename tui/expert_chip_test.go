// The expert chip and the "kicked in" note: the advisory peer's own
// announcements (ev.expert.*) must reach the developer, not only the judge.
package main

import (
	"strings"
	"testing"
)

func TestExpertEventsSurfaceInHeaderAndNote(t *testing.T) {
	m := newTestModel()
	m.session = "conv-x"
	m.width = 120
	m.height = 30

	updated, _ := m.Update(expertEventMsg{Kind: "follow", SessionID: "conv-x", Auto: true})
	got := updated.(model)
	if !got.expert.following || !got.expert.auto {
		t.Fatalf("follow event not applied: %+v", got.expert)
	}
	if !strings.Contains(got.contextNote, "expert following") {
		t.Fatalf("contextNote = %q, want an expert note", got.contextNote)
	}
	// A manual follow says so instead of claiming auto.
	updated, _ = got.Update(expertEventMsg{Kind: "follow", SessionID: "conv-x", Auto: false})
	got = updated.(model)
	if got.expert.auto || !strings.Contains(got.contextNote, "expert following") {
		t.Fatalf("manual follow = %+v note=%q", got.expert, got.contextNote)
	}
	// A steer mentions what the advisor said.
	updated, _ = got.Update(expertEventMsg{Kind: "steer", SessionID: "conv-x", Content: "use grep"})
	got = updated.(model)
	if !strings.Contains(got.contextNote, "use grep") {
		t.Fatalf("steer note = %q", got.contextNote)
	}
	// Another conversation's events never touch this one.
	updated, _ = got.Update(expertEventMsg{Kind: "unfollow", SessionID: "conv-other"})
	got = updated.(model)
	if !got.expert.following {
		t.Fatal("foreign unfollow cleared this conversation's expert state")
	}
	// Unfollow clears the chip.
	updated, _ = got.Update(expertEventMsg{Kind: "unfollow", SessionID: "conv-x"})
	got = updated.(model)
	if got.expert.following {
		t.Fatal("unfollow kept the chip")
	}
	if !strings.Contains(got.contextNote, "stopped following") {
		t.Fatalf("unfollow note = %q", got.contextNote)
	}
}

func TestExpertChipRendersInHeader(t *testing.T) {
	m := newTestModel()
	m.session = "conv-x"
	m.width = 140
	m.expert = expertState{following: true, auto: true}
	view := m.View().Content
	if !strings.Contains(view, "expert:auto") {
		t.Fatalf("view missing expert chip: %q", view[:min(200, len(view))])
	}
	m.expert = expertState{following: true}
	if !strings.Contains(m.View().Content, "expert:following") {
		t.Fatal("manual follow chip missing")
	}
	m.expert = expertState{}
	if strings.Contains(m.View().Content, "expert:") {
		t.Fatal("chip shown without a follow")
	}
}
