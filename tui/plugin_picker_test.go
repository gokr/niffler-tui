package main

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestPluginPickerMarksInstalledAndRequiresConfirmation(t *testing.T) {
	m := newTestModel()
	m.width, m.height, m.connected = 100, 40, true
	next, cmd := localPlugin(m, slashCommand{}, "")
	if cmd == nil || next.(model).mode != modePlugins {
		t.Fatal("bare /plugin did not open the picker")
	}
	m.showPluginPicker(pluginPickerMsg{browse: true, installed: []installedPackage{{Name: "weather", Repo: "https://github.com/Gokr/weather.git", Ref: "v1"}}, candidates: []pluginCandidate{{Repo: "gokr/weather"}, {Repo: "gokr/clock", Description: "Time tools"}}})
	m.selector.list.Select(1)
	row, ok := m.selector.selected()
	if !ok || row.id != "details" || !strings.Contains(row.title, "[installed]") {
		t.Fatalf("installed result: %#v", row)
	}
	m.selector.list.Select(2)
	next, cmd = m.handleControlKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd != nil {
		t.Fatal("choosing a search result must not install it")
	}
	m = next.(model)
	row, _ = m.selector.selected()
	if row.title != "Cancel" {
		t.Fatalf("confirmation defaults to %s", row.title)
	}
	m.selector.list.Select(1)
	row, _ = m.selector.selected()
	if action, ok := row.payload.(pluginAction); !ok || action.tool != "plugin_install" || action.target != "gokr/clock" {
		t.Fatalf("confirmation lost target: %#v", row)
	}
	next, cmd = m.handleControlKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil || !next.(model).controlPending {
		t.Fatal("explicit confirmation did not queue install")
	}
}

func TestPluginPickerDoesNotReportOfflineAsEmpty(t *testing.T) {
	m := newTestModel()
	m.showPluginPicker(pluginPickerMsg{err: errors.New("offline")})
	if m.contextNote != "offline" {
		t.Fatalf("unexpected note: %q", m.contextNote)
	}
	m.showPluginPicker(pluginPickerMsg{})
	if !strings.Contains(m.contextNote, "No plugins installed") {
		t.Fatalf("missing empty state: %q", m.contextNote)
	}
}
