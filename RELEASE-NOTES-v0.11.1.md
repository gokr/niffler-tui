# niffler-tui 0.11.1 — release notes

**Release date:** 2026-12-11
**Range:** `v0.11.0` (2026-11-24) … this tag — 17 commits, 6 merges
**Paired harness:** Niffler **0.7.0** — cut in the same window; the harness release defines what this client can claim.

## In one paragraph

A focused client release. `/plugin` becomes a real installed-package picker
with a browsable catalog, so installing, repairing, updating and removing a
package is one reviewed interaction rather than five command lines to
remember. Aliases can now hold a shell command as well as a prompt or a tool
call, with `@`-references and argument interpolation that behave like the
input line. Against Niffler 0.7.0, model and thinking changes can be made while
a turn is running and are honestly reported as applying to the next turn. Four
daily correctness fixes round it out: an `/approvals` read no longer announces
a grant that did not happen, a long-running slash command no longer hits the
flat 10 s timeout, a failed `/worktree add` cleans up after itself, and a first
turn is never replayed when only its reply was lost.

## Plugins

- **`/plugin` opens an installed-package picker with a browsable catalog.**
  Select a package to review and confirm install, update/repair, or removal.
  Mutations go through the conversation's normal approval gate.
- It replaces the plugins component's five declarative commands (`/plugins`,
  `/plugins-search`, `/plugins-install`, `/plugins-update`,
  `/plugins-remove`), which Niffler 0.7.0 removes in the same window. A
  built-in only shadows a registered command of the same name, so `/plugins`
  used to sit beside `/plugin` in the command list. The tools behind them are
  unchanged and remain available to `cli` and `invoke`.

## Aliases

- **An alias can be a shell command.** `/alias add code !code $1` binds the
  same client-side shell escape as a typed `!command`; `/alias shell` makes the
  choice explicit and `/alias prompt` disambiguates a body that starts with a
  marker.
- The body may use `$1`…`$9`, `$*`, `$0` and `$$`. Unset positionals expand to
  empty, so a shell default such as `${1:-.}` opens the workspace root rather
  than failing for a missing argument.
- `@` references resolve to real workspace paths, with quoting for paths that
  contain spaces, and Tab completes them inside command aliases. The stored
  form is `{"shell": "…"}` beside the existing prompt and `{"call": …}`
  forms, so existing alias files stay compatible.

## Controls

- **Model and thinking changes can land while a turn is running.** Against a
  0.7.0 harness, the client retries the call while the turn finishes and, when
  core accepts it mid-turn, reports that it applies to the next turn rather
  than implying the running request changed. An older harness keeps the
  previous retry-on-`busy` behaviour.
- **A bare `/approvals` readback no longer announces a change.** Reading a
  conversation that was already `auto` printed "this conversation now grants
  every gated tool", which read as a silent grant; nothing had changed. A read
  and a no-op re-set now report the current mode, while a real transition is
  still announced.

## Reliability

- **Slash commands honour a tool's declared transport budget.** `/doctor` gave
  up after the flat 10 s control timeout while core was still collecting a
  self-test that legitimately takes longer. The TUI now reads core's
  `toolTimeouts` table and waits at least the declared budget — never less
  than the old timeout — falling back cleanly on an older core.
- **`/worktree add` leaves no half-created tree behind.** A fork or workspace
  selection failure now removes the tree and branch it just created and says
  so; a fork with no completed history becomes the equivalent move instead of
  failing. If a later step fails after a fork was created, the message names
  the child rather than silently abandoning it.
- **A first turn is never replayed after a missing reply.** The client used to
  retry a new conversation's turn without its workspace pin, which could run
  the turn twice when only the reply was lost. It now sends the turn once.

## Upgrading

Install over 0.11.0 as usual (`cli install gokr/niffler-tui`, or your package
recipe). No configuration changes are required, and existing aliases keep
their form.

**Pair this client with harness 0.7.0.** Mid-turn model/thinking controls and
the `toolTimeouts` readback come from the harness. Against an older harness
the client falls back to the previous retry and timeout behaviour; the plugin
picker and shell aliases work over the existing tool surface.

## Known limitations

- Background approvals for delegated/fleet work remain outside this client.
- The client does not decide worktree or sandbox policy; it reports the
  harness's refusals rather than working around them.

## Full changelog

See [`CHANGELOG.md`](CHANGELOG.md), section `[0.11.1]`.
