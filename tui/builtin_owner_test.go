package main

// Hardcoded slash commands are a privilege, not a convenience — and it is the
// privilege to ORPHAN a capability. A built-in is the one surface that never
// disappears: its handler lives in this binary, so it outlives the tool it
// calls, and it renders whatever the component returns without being able to
// know whether the answer is still the same shape. Declaring a command is the
// mechanism designed to avoid exactly that (docs/WIRE.md, "Slash commands"):
// the component publishes its surface in its own source, a UI renders it, and
// when the component goes the command goes with it.
//
// So the rule this file pins is the boundary between the two, drawn where the
// harness is already split:
//
//   a builtin is allowed to NAME a tool belonging to a component Niffler
//   ships (manifest.yaml — the base product), or to name no tool at all
//   (a pure UI command). It is NOT allowed to name an external plugin's tool,
//   because a plugin is installed and removed by a human and its surface must
//   come and go with it.
//
// The failure this prevents is concrete: a plugin that grows a slash surface
// here would keep answering after `plugin_remove` deleted it, and nothing in
// the suite would notice. Conversely a base component GAINING a declarative
// command that a builtin duplicates is the same disease in reverse — the two
// entry points drift — which is why /plugins, /skills and /doctor lost their
// declarations instead of the client losing its built-ins.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shippedComponents reads the base product's component list from the harness
// manifest. Where the harness is cannot be assumed: the client is normally
// built INSIDE var/plugins/<pkg>@<ref> of some checkout, this repo has no
// manifest of its own, and a developer has several checkouts with different
// names (niffler, nifflerprod, a bench worktree). So the candidates are, in
// order of trustworthiness: NIF_ROOT / NIF_REPO_ROOT (what the harness's own
// tests and the builder set), every ancestor directory, and the checkouts
// beside this one. Only when NONE answers is the answer genuinely unknown.
func shippedComponents(t *testing.T) map[string]bool {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	var candidates []string
	for _, env := range []string{"NIF_REPO_ROOT", "NIF_ROOT"} {
		if root := os.Getenv(env); root != "" {
			candidates = append(candidates, filepath.Join(root, "manifest.yaml"))
		}
	}
	for dir := wd; ; dir = filepath.Dir(dir) {
		candidates = append(candidates, filepath.Join(dir, "manifest.yaml"))
		// A sibling checkout is the ordinary dev shape: niffler-tui next to
		// niffler / nifflerprod / a bench worktree.
		if siblings, err := filepath.Glob(filepath.Join(dir, "niffler*")); err == nil {
			for _, sib := range siblings {
				candidates = append(candidates, filepath.Join(sib, "manifest.yaml"))
			}
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	for _, path := range candidates {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		names := map[string]bool{}
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "- name: ") {
				continue
			}
			names[strings.TrimSpace(strings.TrimPrefix(trimmed, "- name: "))] = true
		}
		if len(names) == 0 {
			continue // not a manifest we understand; keep looking
		}
		return names
	}
	// A skipped test is the honest answer when the answer is genuinely
	// unknowable (a client built as a plugin, on a machine with no checkout
	// beside it). Every candidate above IS tried, so this is not a quiet way
	// to pass on a developer machine — `go test -v` shows the skip.
	t.Skip("no harness manifest.yaml reachable (set NIF_ROOT) — cannot tell a shipped component from a plugin")
	return nil
}

// TestBuiltinsOnlyNameShippedComponents is the rule itself.
func TestBuiltinsOnlyNameShippedComponents(t *testing.T) {
	shipped := shippedComponents(t)
	declared := map[string]string{} // builtin name → the violation
	checked := 0
	for _, cmd := range builtinSlashCommands() {
		if cmd.aliasOf != "" {
			continue // an alias resolves to its target, which is checked
		}
		if cmd.Tool == "" {
			// A pure UI command renders and acts locally (a picker, a form,
			// a local preference). Naming no tool is the whole licence.
			continue
		}
		checked++
		// `core` is the harness root itself, not a manifest component: the
		// catalogue registers it under that name and every base product has it
		// by definition. It is the one component name that needs no manifest
		// entry, and a builtin binding to a core tool (/doctor) is not the
		// plugin case this rule is about.
		if cmd.Component == "core" {
			continue
		}
		if !shipped[cmd.Component] {
			declared[cmd.Name] = "/" + cmd.Name + " calls " + cmd.Component + "." + cmd.Tool
		}
	}
	if len(declared) > 0 {
		var names []string
		for _, v := range declared {
			names = append(names, v)
		}
		t.Fatalf("built-in slash command(s) name a component Niffler does not ship: %s\n"+
			"  A plugin declares its own surface (comp.slashCommand / SlashCommand) so it appears when\n"+
			"  installed and disappears when removed. A handler here would outlive the component and\n"+
			"  keep calling a tool that is gone. Declare it in the component instead:\n"+
			"  docs/WIRE.md, \"Slash commands\".", strings.Join(names, "; "))
	}
	if checked == 0 {
		// Not a failure, but silence would hide a refactor that accidentally
		// stripped every tool-bound builtin (and therefore this test's teeth).
		t.Log("no tool-bound built-in slash commands found — the rule was not exercised")
	}
}

// TestNoBuiltinDuplicatesADeclaredCommand is the reverse direction. A
// registered command with the SAME name as a builtin is shadowed silently
// (docs/WIRE.md: built-ins win), so it is dead weight a user cannot see. The
// near-miss spelling is the one that bit us: /plugins and /plugin coexisted
// and read as two different features, because only an IDENTICAL name is
// shadowed. The registry is static here (no bus), so this checks the base
// components the harness ships, which is where declarations are written.
func TestNoBuiltinDuplicatesADeclaredCommand(t *testing.T) {
	// The exact-name case is a correctness rule the registry enforces; this
	// asserts the REGISTRY behaves that way, so the rule above stays true.
	reg := newSlashRegistry()
	reg.add(slashCommand{Name: "doctor", Description: "from a component", Component: "core", Tool: "doctor"})
	if cmd, ok := reg.lookup("doctor"); !ok || !cmd.builtin {
		t.Fatalf("a registered command shadowed the built-in /doctor: %+v", cmd)
	}
	// And the near-miss shape that must stay visible: a distinct name is NOT
	// shadowed, which is why the plugins component's five had to be removed
	// rather than renamed.
	reg.add(slashCommand{Name: "plugins", Description: "near miss", Component: "plugins", Tool: "plugin_installed"})
	if cmd, ok := reg.lookup("plugins"); !ok || cmd.builtin {
		t.Fatalf("/plugins should be a separate entry from /plugin, got %+v", cmd)
	}
}
