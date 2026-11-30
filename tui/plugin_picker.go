package main

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	sdk "niffler.dev/sdk"
)

type pluginCandidate struct {
	Repo        string `json:"repo"`
	Description string `json:"description"`
}

type pluginPickerMsg struct {
	session    string
	browse     bool
	query      string
	installed  []installedPackage
	candidates []pluginCandidate
	notice     string
	err        error
}

type pluginAction struct{ tool, target, ref string }

func pluginPickerCmd(comp *sdk.Component, session string, browse bool, query string, action pluginAction) tea.Cmd {
	return func() tea.Msg {
		msg := pluginPickerMsg{session: session, browse: browse, query: query}
		if action.tool != "" {
			args := map[string]any{"package": action.target}
			if action.tool == "plugin_install" {
				args = map[string]any{"repo": action.target, "version": action.ref}
			}
			var result okResponse
			err := sessionToolInvoke(comp, session, action.tool, args, &result, 16*time.Minute)
			switch {
			case err != nil:
				msg.notice = fmt.Sprintf("%s: %v", action.target, err)
			case !result.OK:
				msg.notice = "No success reported for " + action.target
			case result.Warning != "":
				msg.notice = action.target + ": " + result.Warning
			default:
				msg.notice = "Done: " + action.target
			}
		}
		var installed struct {
			OK       bool               `json:"ok"`
			Error    string             `json:"error"`
			Packages []installedPackage `json:"packages"`
		}
		msg.err = requestIntoTimeout(comp, "plugins", "plugin_installed", map[string]any{}, &installed, 30*time.Second)
		if msg.err == nil && !installed.OK {
			msg.err = fmt.Errorf("installed list unavailable: %s", installed.Error)
		}
		if msg.err != nil {
			return msg
		}
		msg.installed = installed.Packages
		if browse {
			var found struct {
				OK       bool              `json:"ok"`
				Error    string            `json:"error"`
				Packages []pluginCandidate `json:"packages"`
			}
			msg.err = requestIntoTimeout(comp, "plugins", "plugin_search", map[string]any{"query": query}, &found, time.Minute)
			// The harness reports a successful search with zero matches as
			// "no packages found". Keep transport and GitHub failures visible.
			if msg.err != nil && strings.HasSuffix(msg.err.Error(), ": no packages found") {
				msg.err = nil
				found.OK = true
			}
			if msg.err == nil && !found.OK && found.Error != "no packages found" {
				msg.err = fmt.Errorf("search failed: %s", found.Error)
			}
			msg.candidates = found.Packages
		}
		return msg
	}
}

func localPlugin(m model, _ slashCommand, argument string) (tea.Model, tea.Cmd) {
	if !m.connected || m.busy || m.controlPending {
		m.addBlock(blockError, "/plugin: connect and wait for the current turn or action to finish")
		m.syncViewport(true)
		return m, nil
	}
	words := strings.Fields(argument)
	if len(words) == 0 {
		return m.loadPluginPicker(false, "", pluginAction{})
	}
	switch words[0] {
	case "browse", "search":
		return m.loadPluginPicker(true, strings.Join(words[1:], " "), pluginAction{})
	case "install":
		if len(words) == 2 || len(words) == 3 {
			a := pluginAction{tool: "plugin_install", target: words[1]}
			if len(words) == 3 {
				a.ref = words[2]
			}
			return m.confirmPlugin(a)
		}
	}
	m.addBlock(blockError, "Usage: /plugin | /plugin browse [keywords] | /plugin install owner/repo [ref]")
	m.syncViewport(true)
	return m, nil
}

func (m model) loadPluginPicker(browse bool, query string, action pluginAction) (tea.Model, tea.Cmd) {
	m.openPluginRows("Plugins", nil)
	m.controlPending = true
	return m, pluginPickerCmd(m.comp, m.session, browse, query, action)
}

func (m *model) openPluginRows(title string, rows []list.Item) {
	m.contextNote = ""
	m.mode = modePlugins
	m.selector = newSelector(title, rows, m.width, m.height-3)
	m.layout()
}

func pluginRow(id, title, description string, payload any) selectorItem {
	return selectorItem{id: id, title: title, description: description, payload: payload}
}

func pluginRepoKey(repo string) string {
	repo = strings.ToLower(strings.TrimSpace(repo))
	repo = strings.TrimSuffix(repo, "/")
	for _, prefix := range []string{"https://github.com/", "http://github.com/", "git@github.com:"} {
		if strings.HasPrefix(repo, prefix) {
			return strings.TrimSuffix(strings.TrimPrefix(repo, prefix), ".git")
		}
	}
	if strings.Contains(repo, "://") {
		return repo
	}
	return strings.TrimSuffix(repo, ".git")
}

func (m *model) showPluginPicker(msg pluginPickerMsg) {
	title := "Plugins — Installed"
	rows := []list.Item{pluginRow("browse", "Browse plugins", "Search by typing /plugin browse <keywords> in chat", nil)}
	if msg.browse {
		title = "Plugins — Browse"
		if msg.query != "" {
			title += " · " + msg.query
		}
		rows = []list.Item{pluginRow("installed", "Installed plugins", "Return to the installed list", nil)}
		installed := make(map[string]installedPackage)
		for _, p := range msg.installed {
			installed[pluginRepoKey(p.Repo)] = p
		}
		for _, c := range msg.candidates {
			if c.Repo == "" {
				continue
			}
			if p, ok := installed[pluginRepoKey(c.Repo)]; ok {
				rows = append(rows, pluginRow("details", c.Repo+" [installed]", c.Description, p))
			} else {
				rows = append(rows, pluginRow("candidate", c.Repo, c.Description, c))
			}
		}
	} else {
		for _, p := range msg.installed {
			rows = append(rows, pluginRow("details", p.Name, pluginPackageDescription(p), p))
		}
	}
	m.openPluginRows(title, rows)
	if msg.err != nil {
		m.contextNote = msg.err.Error()
		if msg.notice != "" {
			m.contextNote = msg.notice + " · " + m.contextNote
		}
	} else if msg.notice != "" {
		m.contextNote = msg.notice
	} else if len(rows) == 1 {
		if msg.browse {
			m.contextNote = "No matching plugins"
		} else {
			m.contextNote = "No plugins installed — choose Browse plugins"
		}
	}
}

func pluginPackageDescription(p installedPackage) string {
	parts := []string{p.Repo}
	if p.Ref != "" {
		parts = append(parts, p.Ref)
	}
	if p.Version != "" {
		parts = append(parts, "version "+p.Version)
	}
	if p.Commit != "" {
		parts = append(parts, p.Commit[:min(len(p.Commit), 10)])
	}
	return strings.Join(parts, " · ")
}

func (m model) confirmPlugin(a pluginAction) (tea.Model, tea.Cmd) {
	return m.confirmPluginWithDescription(a, "")
}

func (m model) confirmPluginWithDescription(a pluginAction, description string) (tea.Model, tea.Cmd) {
	verb, detail := "Install", "Build third-party code from this repository; services may start"
	switch a.tool {
	case "plugin_update":
		verb, detail = "Update / repair", "Rebuild or update this installed package"
	case "plugin_remove":
		verb, detail = "Remove", "Uninstall this package and delete its checkout"
	}
	target := a.target
	if a.ref != "" {
		target += " @ " + a.ref
	} else if a.tool == "plugin_install" {
		detail += " (default version selected by harness)"
	}
	m.openPluginRows(verb+" — "+target, []list.Item{
		pluginRow("installed", "Cancel", description, nil),
		pluginRow("execute", "Confirm "+verb, detail, a),
	})
	return m, nil
}

func (m model) choosePlugin() (tea.Model, tea.Cmd) {
	row, ok := m.selector.selected()
	if !ok {
		return m, nil
	}
	switch row.id {
	case "browse":
		return m.loadPluginPicker(true, "", pluginAction{})
	case "installed":
		return m.loadPluginPicker(false, "", pluginAction{})
	case "candidate":
		c := row.payload.(pluginCandidate)
		return m.confirmPluginWithDescription(pluginAction{tool: "plugin_install", target: c.Repo}, c.Description)
	case "execute":
		return m.loadPluginPicker(false, "", row.payload.(pluginAction))
	case "details":
		p := row.payload.(installedPackage)
		m.openPluginRows(p.Name+" — Installed", []list.Item{
			pluginRow("installed", "Back", pluginPackageDescription(p), nil),
			pluginRow("action", "Update / repair", "Check for a newer version or rebuild missing binaries", pluginAction{tool: "plugin_update", target: p.Name}),
			pluginRow("action", "Remove", "Uninstall this package", pluginAction{tool: "plugin_remove", target: p.Name}),
		})
	case "action":
		return m.confirmPlugin(row.payload.(pluginAction))
	}
	return m, nil
}
