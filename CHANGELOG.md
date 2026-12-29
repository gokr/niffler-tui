# Changelog

All notable changes to niffler-tui are documented here. The format is based
on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project aims for [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **The approval modal shows pre-verdict findings.** A gated call's own
  component can now report what its advisory read found about the call before
  you answer (`x-harness.advisory` → the approval request's `advisories`
  array, paired with the harness's new pre-approval advisory seam), and a
  pre-tool hook's `ask` reason (`hookReason`, which core has sent since the
  hook gate landed and the modal ignored until now) rides the same block. The
  modal renders a capped `! hook: …` / `! advisory: <kind> — <detail>` block
  above the arguments, in the theme's warning accent; with no findings the
  modal is unchanged. Row budgeting counts the block, so a long advisory list
  can never push the keys or the tool name off the screen — the overflow is
  named instead.

### Fixed

- **`/worktree add` no longer gives up on the fork after 10 seconds.** The
  `agent_fork` call that seeds a peer conversation from the completed
  transcript ran under the 10 s control-call budget, so on a long
  conversation (where the copy takes tens of seconds) the client timed out,
  removed the freshly created worktree and branch, and reported the tree
  "was removed again" while the fork kept going server-side and left an
  orphan conversation behind. It now gets a 5-minute budget — the fork is a
  bulk copy, not a control call (paired with the harness's batched store
  `put_many`, which cut the copy from ~90 s to a couple of seconds).
- **The `/model` picker no longer drops models past the 500th id.** It asked
  `models_list` for a single page of 500 with no cursor, so a provider whose
  live catalog is larger (an Opper-sized `x-models-source` patch carries
  ~1,500 chat ids) silently lost every id sorted after the 500th — e.g.
  `mistral-large-4`. The page size is now `modelsListLimit` (5000, the
  harness's new `models_list` ceiling), and a reply that still lost rows
  (`count < total` or `truncated: true`) shows a note telling the user to type
  to filter instead of presenting the list as complete.

## [0.11.1] — 2026-12-11

Paired harness: Niffler **0.7.0**.

### Added

- `/plugin` opens an installed-package picker with a browsable catalog. Select
  a package to review and confirm install, update/repair, or removal. Mutations
  go through the conversation's normal approval gate. It replaces the plugins
  component's five declarative commands (`/plugins`, `/plugins-search`,
  `/plugins-install`, `/plugins-update`, `/plugins-remove`), which the harness
  removed in the same window — a built-in only shadows a registered command of
  the same name, so `/plugins` used to sit next to `/plugin` in the command
  list. The tools behind them are unchanged.
- **An alias can be a shell command.** `/alias add code !code $1` binds the
  same client-side shell escape as a typed `!command`; `/alias shell` makes the
  choice explicit and `/alias prompt` disambiguates a body that starts with a
  marker. The body may use `$1`…`$9`, `$*`, `$0` and `$$`, and unset
  positionals expand to empty so a shell default such as `${1:-.}` works. `@`
  references resolve to real workspace paths (with quoting for spaces), Tab
  completes them inside command aliases, and the stored form is
  `{"shell": "…"}` beside the existing prompt and `{"call": …}` forms.
- **Model and thinking changes can land while a turn is running.** Against a
  0.7.0 harness, the client retries the call while the turn finishes and, when
  core accepts it mid-turn, reports that it applies to the next turn rather
  than implying the running request changed. An older harness keeps the
  previous retry-on-`busy` behaviour.

### Fixed

- **A bare `/approvals` readback no longer announces a change.** Reading a
  conversation that was already `auto` printed "this conversation now grants
  every gated tool", which read as a silent grant; nothing had changed. A read
  and a no-op re-set now report the current mode, while a real transition is
  still announced.
- **Slash commands honour a tool's declared transport budget.** `/doctor` gave
  up after the flat 10 s control timeout while core was still collecting a
  self-test that legitimately takes longer. The TUI now reads core's
  `toolTimeouts` table and waits at least the declared budget (never less than
  the old timeout), falling back cleanly on an older core.
- **`/worktree add` leaves no half-created tree behind.** A fork or workspace
  selection failure now removes the tree and branch it just created and says
  so; a fork with no completed history becomes the equivalent move instead of
  failing. If a later step fails after a fork was created, the message names
  the child rather than silently abandoning it.
- **A first turn is never replayed after a missing reply.** The client used to
  retry a new conversation's turn without its workspace pin, which could run
  the turn twice when only the reply was lost. It now sends the turn once.

## [0.11.0] — 2026-11-24

This cycle is about the client telling you what is actually true — about the
tree you are working in, the job you are about to walk away from, and the
search you just typed. `/worktree` became a real workflow (add, status, merge,
rm, close) with the move-versus-fork decision made for you; the background
badge answers whether a completion will wake you; and free-text session search
reaches what the agent actually *said* instead of only conversation titles.

Paired harness: Niffler **0.6.0**.

### Added

- **The background badge says whether a completion will wake you.** "bg 2"
  told you something was running and nothing about whether its exit would bring
  the conversation back. The segment now carries core's own readback:
  `bg 2 · wake 1/3` while a wake is still admissible, and an explicit
  `completion waits for your next message` once the budget is spent or wakes are
  disabled. A job owned by another conversation (or by a direct caller) keeps
  its place in the count but adds no promise —
  `completion will not wake this conversation`. Every `/processes` row gains the
  same answer per job: notifies this conversation, another one, or nobody. The
  readback refreshes when a turn ends and on the badge tick, so a human's own
  message resetting the budget shows up immediately. Nothing is derived
  client-side: `maxWakes`, `wake {max, used}` and `process_list.session` come
  from core, because a guess would promise a wake the runner then declines.

- **Distinct ◇ Memory activity blocks** for compatible harnesses: saved/updated,
  forgotten, searched and applied recall, with expandable details and fallback
  warnings. Reconnect restores durable memory activity; stable IDs deduplicate
  live and replayed blocks. Idle memory events do not mark a turn busy.

- **Embedding providers are configurable without touching your chat selection.**
  The `/config` surface gained the fields needed to point a provider at an
  embedding model, so enabling memory's semantic retrieval no longer means
  editing the provider you chat with — or switching model just to try it.

- **`/worktree` commands with move-versus-fork routing.** `/worktree
  [status|add NAME [--fork]|merge|rm PATH|close]`, backed by the harness's git
  tools through the session-scoped control — never a direct component call,
  which would bypass approval and lose session attribution.

- **`/worktree status` reports the trees a human must choose between.** A bare
  `/worktree` used to print six labelled lines and then the raw JSON from
  `git_worktree_list`: complete and unreadable, listing only this repository's
  trees without saying anything about them, so the questions the command exists
  to answer — what is in my other trees, is any of them dirty, is any ready to
  merge — went unanswered.

- **Free-text session search reaches message content, not just titles.** The
  `/session` browser asked the store to search `kind: conversation`, whose
  indexed fields are id and title only, so typing a phrase you remembered the
  agent *saying* found nothing even though the store indexes message content,
  tool-call arguments and reasoning for exactly this purpose.

### Changed

- **`/worktree add` never refuses, and picks the outcome itself.** An
  uncommitted tree used to be a refusal telling you to re-run with `--fork`,
  which read as if a dirty tree blocked creating one — it does not: a tree is
  cut from your last commit. The decision now turns on the conversation, not on
  whether you can have a tree: a pristine conversation moves into the new tree,
  a conversation with history (or a chosen workspace) forks automatically and
  keeps its transcript and tree. `--fork` remains only to force a fork from a
  pristine conversation. The report says what follows from your uncommitted
  work — that it stayed behind, and that `merge` will refuse for the files it
  would touch until it is committed — instead of naming a flag.

- `merge` prints what it did (`merged feat into main (2 commits)`, the files,
  the target's new short commit) rather than the tool's receipt JSON, refuses
  when the branch has nothing the target lacks instead of reporting a
  meaningless success, and `close` says where you land in both cases: back at a
  fork's origin, or in a fresh primary conversation that keeps the old
  transcript as the record.

- New conversations (`/new` and the session browser) retain the current
  provider/model selection instead of reverting to the global default.
  Existing conversations still restore their own saved selection.

### Fixed

- **`/config` is navigable again.** It swallowed every key but enter: the
  browser's own enter handler ran *before* the shared selector forwarding and
  returned nil for anything that was not enter, so arrows, `j`/`k` and page
  keys did nothing. Enter now opens the highlighted domain and, one level down,
  the field editor.

- **`/worktree close` works on a moved conversation**, and `/worktree` commands
  work before the first turn. `close` only handled forks, so a moved
  conversation — which has no origin — was refused with "needs a linked
  worktree with an origin" and left the user with no way out of the isolated
  tree that `add` had created for them.

- **A catalog refresh reaches an open `/model` picker.** The cross-provider
  list the picker prefers was cached for the process lifetime under a key built
  from the provider set alone, so it only broke when a provider was added or
  removed — never when a catalog refresh changed the models.

- **The two-stage stop prompt disarms when you do something else.** The armed
  flag survived every other key, so a human who armed it, hesitated and then
  typed or scrolled had already made a different choice — yet the next ESC,
  minutes later, meaning only to arm, cancelled the turn.

- Reasoning effort labels are displayed in full rather than truncated.

## [0.10.0] — 2026-10-29

The client catches up with the harness it talks to: Fleet gets an inbox and
reports worth reading, a schema-driven `/config` editor lands, approval
gates stop outgrowing the terminal, and the client's own state consolidates
under one home. Instance routes come from the harness's fleet registry now, so
the client-side registry file is gone.

`niffler.json` had already moved through 0.8.0 and 0.9.0 to 0.9.1 without a
tag, so those changes ship here as one version: there is no v0.8.x or v0.9.x
to install, and this section covers everything since v0.7.0.

- `/compact` no longer leaves the client stuck claiming a mid-turn. The
  "adopt busy from an activity frame" rule (used for a turn this client did not
  start: a resume, a wake, another client's continuation) matched event kinds,
  and three of those kinds also arrive with no turn behind them: `context`
  (every `/compact` publishes context frames, including the commit's own
  `reset:compact`), `map` (the repo-map append) and the lsp `diagnostics`
  verdict — the last under a misspelled key, `diag`, so its guard never fired
  at all. Adopting busy from them set a flag only a `done` frame clears, and no
  `done` was coming: Enter steered into nothing and `/compact` answered "wait
  for the turn to finish" until `/restart`. The rule now requires the frame's
  own `turnId` (core stamps it on everything a turn publishes and leaves it
  empty on control-call and idle-lane frames), so a control call never adopts
  busy.

- The approval gate never grows past the terminal. Arguments used to be dumped
  into the modal in full, so a program-shaped call (a fabric program, a long
  script) could push the tool name and the verdict keys off the screen — the
  one thing the prompt exists to show. The prompt now budgets the rows the
  terminal has left, wraps long argument lines, and clips the block to a short
  preview with a `… (N lines of arguments in full)` marker. `v` opens the full
  block in place, scrolled with `up`/`down`/`pgup`/`pgdn`/`home`/`end` or the
  wheel (which no longer moves the transcript hidden behind the modal) and
  closed again with `v`; `enter`/`esc`/`a`/`A` keep their verdict meaning in
  both views, and the scroll position resets whenever the prompt on screen
  changes. A call that already fits advertises no expander at all. New strings
  are translated (en/zh/zh-TW).

- `/tasks <jobId>` opens one task's report (`fleet_task_result`): role-tagged,
  one line per entry, and honest when the peer returns more than the bounded
  report carries. Asking for a report is an explicit act because it needs the
  peer to answer — when the instance is down, rebuilt or its transcript is gone
  the client says so and leaves the verdict in the inbox, which is the split
  docs/FLEET-INBOX.md describes. Newer harnesses page the full prose
  (`report`, `nextOffset`, `hasMore`); detail is requested explicitly rather
  than pulling every report into the inbox, and a paged report keeps its
  paragraphs instead of being flattened into one line.
- Per-conversation state moved into subdirectories: `~/.niffler/history/` for
  `history-*.jsonl`, `~/.niffler/sessions/` for the last-session and restart
  handoff files. Existing files migrate on startup from both the current home
  and the legacy XDG directory. The last-session file is written 0600 in a 0700
  directory now; it was 0644 in 0755, the one state file readable by other
  local users.

- One client home, and one preferences file. `~/.niffler` is the ONLY client
  state directory: the fallback that also read `~/.config/niffler` is gone, so a
  stale file there can no longer look authoritative (it did: an
  `instances.json` outlived the code that read it). Theme, locale and user
  aliases — previously three single-purpose files — now share
  `~/.niffler/config.json`:

  ```json
  {"version": 1, "theme": "monokai", "locale": "en", "aliases": {"commit": "…"}}
  ```

  Reading is total (a missing, corrupt or future-version file yields defaults —
  preferences must never block the UI), writes are read-modify-write so a
  `/theme` cannot revert your aliases, and the legacy files are folded in once
  and removed only after their value lands, with an existing choice always
  winning. Alias entries keep their on-disk form: a bare string is a prompt
  alias, `{"call": …}` a command alias.

- `/config` — a schema-driven editor for the settings components declare. A bare
  `/config` lists the domains (owner, property count, application timing); a
  domain opens its fields, and editing one sends `config_patch` with the
  revision you were looking at, so a concurrent change is a visible conflict
  instead of a lost update. Secrets show `set`/`unset` and are never held by the
  client, read-only fields are marked, and a domain whose owner is stopped is
  listed with that reason rather than failing on submit. The form is built from
  each declaration's schema, so a new owner needs no client change.

- `/tasks` (alias `/inbox`) shows the Fleet inbox: the work this client
  submitted to remote Nifflers, its lifecycle state, and — once settled — the
  peer's bounded verdict. The list is a LOCAL read (`fleet_task_inbox` over the
  `fleetjob` kind), so a job whose instance is down, rebuilt or removed still
  shows what it reported; detail remains `fleet_task_result` and needs the peer
  to answer. A settlement arriving while connected marks the status line rather
  than seizing the viewport. Unread marks are client-local, keyed by
  `(peer, jobId, activation)` — a re-run is new news, not a silent overwrite —
  and are never sent to the harness: reading does not acknowledge a model's
  notice. The first connect baselines existing history instead of presenting it
  as unread, and a failed baseline does not latch.

- Instance routes now come from the harness's fleet registry (`fleet_instances`,
  store kind `fleetinstance`). The client-side `~/.niffler/instances.json` file
  and `--instance-import` are REMOVED: the client always has its local harness,
  so nothing needs remembering before the first connection. A registered peer is
  selected by name; an unregistered one is named with its route for that launch
  (`--ssh`, `--incus`, `--lima`, `--bus`, plus `--host`/`--instance-root`).
  Identity is always learned from the live catalog, never asserted by flags.
- Alt+N / Alt+Shift+N skip a peer that fails to connect, reporting it and trying
  the next candidate; an exhausted ring stays on the current instance.

- The shift+tab ladder offers `none`, `minimal` and `xhigh` beside `""`, `low`,
  `medium`, `high` and `max`. `none` is not the same as the empty entry: empty
  omits `reasoning_effort` so the provider picks (measured on one prompt: a
  493-character reasoning trace), while `none` asks for no reasoning at all
  (zero) — so "don't think" used to be unreachable from the client. `minimal`
  and `xhigh` come along because providers accept them even where their own
  model metadata omits them, and the ladder is a preference, not a capability
  list: a level a provider rejects costs the effort, not the turn, because the
  harness retries once without the field.
- `/workspace` reports whether a workspace was ever chosen. The harness now
  reports `cwdPinned` on session status, so the client tells a workspace the
  human picked from the harness-root default a control call recorded —
  "not chosen — this is the harness-root default" — instead of letting you
  discover it by hitting an immutability refusal. A successful `/workspace`
  repin marks the conversation pinned so the report stops claiming the default,
  and the help line no longer promises "repin before the first turn": a
  never-chosen workspace stays repinnable even after turns, a chosen one does
  not.
- `/tasks` shows what a coding task actually changed. The row used to render an
  artifact as one summary line, because the client's struct mirrored a
  name/mediaType/size/digest descriptor — a shape a coding artifact does not
  have. The inbox now carries the artifact the worker produced, so a row reads
  in the order a reviewer reads it: what the worker said, `changed: 9cba035 →
  4a54dee "fix the flaky test"`, the commit URL and the diffstat. An off-base
  commit is flagged (`onBase` is the difference between "built on the work you
  approved" and "replaced it"), and an uncommitted change is described as such
  instead of passing for progress.

### Fixed

- A key pressed during history search no longer crashes the client in Fleet.
  `model.Update` has a value receiver, so every path in it returns a `model`,
  but one handler it calls — `handleSearchKey` — had a pointer receiver, which
  put a `*model` into the `tea.Model` interface. A single-instance session never
  notices (Bubble Tea only calls methods on the interface), while Fleet stores
  each instance as a concrete `model` and asserts the result back — so the panic
  needed fleet instantiated AND an active search, which is why it read as
  random. The fix is the receiver.
- `a`/`A` on a gate with no session now explains itself instead of appearing
  dead. Both verdicts grant by remembering the tool or the conversation, keyed
  by session id, and a request carrying no `sessionId` — a direct harness call,
  or a nested call from a runner that is not driving this client — cannot be
  remembered; the key handler consumed the keystroke and returned without
  answering. Such a gate now renders a hint that does not advertise `a`/`A` at
  all, pressing one sets a notice saying Enter approves this one only, and the
  notice clears on the next key so it cannot outlive its prompt. Strings added
  for en, zh and zh-TW.
- Drag selection and `/copy` work on terminals that drop OSC 52. They only
  emitted OSC 52, which Apple's Terminal and GNOME Terminal (VTE) silently
  ignore — and with mouse tracking on, those terminals have no native selection
  for Cmd-C either, so nothing could be copied. A local session (no
  `SSH_CONNECTION`/`SSH_CLIENT`/`SSH_TTY`) now also writes through `pbcopy`,
  `wl-copy`, `xclip` or `xsel`; over SSH, OSC 52 stays the only path so the
  remote machine's clipboard is never filled by mistake. `pbcopy` runs with
  `LC_ALL=en_US.UTF-8` because it decodes input by locale.
- A switch to an unreachable instance now says what failed instead of `EOF`.
  The forwarding relay's own diagnosis (a refused guest bus, an SSH failure, a
  missing guest CLI, an unreadable `var/nats-url`) is captured from the child's
  stderr and folded into the refusal, so a target whose harness simply is not
  running reads as `no harness answering at worker: … cli relay: Connection
  refused — is its harness running?` rather than a bare `EOF`. An identity
  mismatch is still reported as itself.

### Changed

- READMEs are short entry points now; the reference lives in `MANUAL.md`, with
  `MANUAL.zh.md` and `MANUAL.zh-TW.md` beside it.

- Consolidate client-local preferences, aliases, instance registry, activity,
  history, session and restart-handoff files under `~/.niffler/` on Linux and
  macOS. Migrate legacy XDG/platform files on first use without overwriting
  existing destinations; successful migrations remove the old source. No SQLite.

## [0.7.0] — 2026-10-20

Lima replaces Multipass as the VM transport, and Incus joins it. A harness that
now refuses Multipass receipts needs this client: the previous release would
still offer a route the harness refuses.

### Changed

- **Multipass is no longer a supported route.** Registry `multipass` fields and
  old receipts refuse explicitly, with migration guidance: provision a new Lima
  guest and import its verified receipt. There is no silent reinterpretation and
  no falling back to local.

### Added

- **Lima transport**: native `limactl shell --workdir=/home/ubuntu NAME` plus the
  guest CLI stdio relay; root is `/home/ubuntu/niffler`. Fleet pins Ubuntu image
  digests and disables host mounts, credential propagation, agent/X11 forwarding
  and automatic port forwarding.
- **Incus transport**: receipt import and ordinary-user stdio relay for
  unprivileged Incus system containers, plus optional SSH `host` routing for
  Incus. Direct SSH remains supported.

Fleet support (experimental): the client can be pinned to provisioned remote
instances and switch between them, always by verification and never by
falling back to local.

- Client-local fleet registry with pinned identity validation.
  `--instance-import` probes the live catalog before saving a 0600 registry at
  `$XDG_CONFIG_HOME/niffler/instances.json`; `--instance NAME` and
  `--instance-probe` select and verify a target at startup. Missing targets and
  identity mismatches refuse, and there is no local fallback.
- Owned SSH and Multipass transport with an identity probe. SSH uses normal
  configuration/known_hosts with agent forwarding disabled; Multipass uses
  `exec` plus the worker's native `cli relay <port>`, without keys, host mounts
  or public listeners. Requires an updated worker CLI; no Python runtime or
  transferred helper is needed. No remote service is started or stopped.
- `/niffler [NAME|next|previous]` and `Alt+N` / `Alt+Shift+N` rotate between
  pinned instances **in-process**: each visited instance keeps a live connection,
  its own conversation, workspace, draft and scroll position, and work on the
  instance you leave keeps running. `/niffler local` returns to this machine
  after checking the answering core against the local root. The bottom row shows
  the active instance plus every visited one with connection state, unread
  `✓N` completions and `!approval` attention. A selected instance is never
  replaced by a silent local fallback.
- Unread completion badges for turns that finish on another instance, cleared
  only by opening the conversation. Reads are client-local and independent of
  the agent's notice acknowledgement; `activity_list` plus `ev.activity`
  reconcile completions missed while the client was away, and a connection
  reattach (short or long) triggers one durable rescan. Absence of a receipt
  (killed turn, failed transcript write) is reported as unknown, never success.
- `/agent [name|none]` chooses the agent definition a new conversation is born
  with — the persona it speaks as plus the toolset, model, thinking and budgets
  that freeze with it. A bare `/agent` opens a picker showing each definition's
  building blocks, `none` clears the choice, and the header carries the active
  choice. Client state like `/toolset`: it applies to conversations created from
  here on and never rewrites one that already exists.
- `/skills [name]` browses the installed skills as a menu and loads one.
  The component's own command could only print `skill_list`'s JSON, and said
  nothing about which skills were already in context or how to load one — the
  client now declares the command instead (a built-in shadows a component
  registration), marks the loaded ones, and loads on selection. The list still
  comes from `skill_list` and the load still goes through the model's own
  `skill_load`, so the size cap and the discovery/shadowing rules keep one
  implementation. Loaded state is derived from the transcript (a load is a
  `skill_load` call in the history), so it cannot disagree with what the model
  actually received, and a refused load does not read as loaded.

### Changed

- `/roots` in the client: a bare call reports the conversation's primary
  workspace and every root granted on top of it, and `add`/`remove` change the
  grants. A grant widens what tools accept and what the write fence admits
  (core's session `roots` op) and stays until removed, so it needed a readback
  a human can audit and a way back out — until now the only interface was a raw
  `session` call. The client expands `~` and resolves a relative path against
  the conversation workspace, because core requires an absolute, existing
  directory; refusals are surfaced verbatim and never reported as a change.
- The bottom row now carries the workspace's git branch and a `+N` count of
  granted roots, next to the workspace itself. The branch is read locally and
  omitted for a remote instance (there `cwd` names a directory on the other
  machine, so a local `git` read would name an unrelated repo). The count
  excludes the primary workspace, which is not a grant. A **linked worktree**
  is marked `⧉` next to its branch, because a worktree and the primary checkout
  are indistinguishable as paths — and which one an edit lands in is the thing
  the mark answers. The distinction comes from git itself (`--git-dir` vs
  `--git-common-dir`), so nothing is inferred from the filesystem.
- `/workspace [path]` reports where the conversation works (path, git branch,
  worktree-vs-primary, granted-root count) and **repins** it while the
  conversation is still pristine. The client pins the launch directory as the
  workspace on the first turn, so "I started the client in the wrong directory"
  had no answer short of a restart. Core allows the repin only before a turn has
  run — resumes must resolve context and paths exactly as the original turn did,
  and the system prompt is frozen against the old root — so the refusal is
  surfaced verbatim and the report always says which case applies. Distinct from
  `/roots`: this is the primary root (what relative paths resolve against),
  `/roots` grants *extra* roots on top of it.
- `/toolset` replaces `/profile` for selecting and managing tool visibility;
  `/profile` remains a command alias. Requires the harness's `toolset` API.
- Each new forwarding connection re-resolves the remote endpoint and re-verifies
  the pinned catalog identity before forwarding SDK traffic, including on
  reconnect. A mismatch closes that lane rather than continuing.
- A switch verifies the target and then reserves its conversation there (`ui`
  register + claim, renewed in the background) before the current client
  releases its UI. The reservation travels to the re-executed client through a
  private `NIF_TUI_INSTANCE_CLAIM` environment handoff and is re-verified before
  the old claim is released, so a refused claim leaves the current instance
  untouched.
- Remote workspace defaults to the receipt root rather than the local cwd, and
  saved last-session state keys off the stable instance ID rather than the
  forwarding port. Local path completion and transcript file opening are
  disabled remotely; attachments still refer to explicitly selected local files.

### Fixed

- Local shell escapes (`!cmd`) run locally while a remote instance is selected.
- The fleet registry stays private to the client.

Background approvals are not implemented yet.

## [0.6.1] — 2026-10-14

The two marker lines now actually appear in `/help`. They were added to the
message catalogs but never rendered: `/help` walks the slash-command registry,
and `!`/`?` are deliberately not registry entries, so nothing printed them —
the strings were dead catalog keys that looked present in the source. A test
now renders `/help` in all three locales and asserts both lines are there.

## [0.6.0] — 2026-10-14

Shell escapes: two markers on the input line turn the terminal back into a
terminal. `!<command>` runs a command in your own shell and keeps the output
here, exactly as another terminal window would; `?<command>` runs the same
command and hands its output to the model as a turn. `?` also works on the
local commands themselves (`?/status`, `?/doctor deep`, `?/recall <words>`),
which replaces the per-command `ask` argument — one marker now stands in for
three different parsing dialects, and for every command rather than the three
that had grown one.

### Added

- **Shell escapes: `!<command>` runs locally, `?<command>` also asks.** Both
  run the command in your own shell (`$SHELL -c`) in the conversation's
  workspace and print the output as a dim transcript block; `?` then hands
  that output to the model as a turn (steering into a live turn, dropping the
  prompt if the conversation was switched while the command ran). Client-side
  by construction: no bus traffic, no approval gate (approvals gate the
  model's tool calls), no connection needed, and `NIF_TUI=1` is set in the
  command's environment. Output is capped at 8 KB with an explicit truncation
  line, and a timeout bounds a hung command. A bare `!`/`?` stays an ordinary
  prompt.
- **`?/<command>` asks about a local command's output** — `?/status`,
  `?/doctor deep`, `?/recall <words>`, `?/info`, `?/components` … run the
  command exactly as `/command` does, then send what it printed (capped the
  same way) to the model as a turn. The mechanism is one hook, not one per
  command: the ask records where the command's output starts and closes once
  it has landed, whether the command prints synchronously or answers through
  its own message later; a result that carries the `userMessage` convention
  (MCP prompt templates, `/doctor`'s interpretation prompt) keeps its own
  wording and closes the ask itself. Commands that open a picker or form
  (`/session`, `/theme`, `/profile`) have no output text and refuse the
  marker.

### Changed

- The component version announced on the bus (`componentVersion`) now tracks
  the release: it had stayed at `0.4.0` since the first commit, so the catalog
  under-reported the client even for 0.5.0.
- **The `ask` argument is gone** — `/status ask`, `/recall <words> ask` and
  `/doctor [deep] [ask]` are now `?/status`, `?/recall <words>` and
  `?/doctor deep`. One marker for every command replacing three per-command
  dialects (`ask` was parsed three different ways, and `/status ask`
  re-implemented the turn start that `applySlashResult` already owns). `!/`
  is refused with a hint instead of being sent to the model as prompt text.
- Batched read cards show an item count or single target instead of `?`.
- Pending `Steer: ` labels clear on the harness's model-dispatch acknowledgement.
- Ctrl-hover underlines clickable URL/path tokens with mouse tracking enabled.
  Modifier changes are detected on mouse movement, as supported by terminals.
- Clean diagnostic records replay as display-only blocks without model messages.

### Fixed

- Drag selection and `/copy` fill the clipboard in terminals that ignore
  OSC 52 (Apple's Terminal, GNOME Terminal): a local session also writes
  through `pbcopy`, `wl-copy`, `xclip` or `xsel`. Over SSH, OSC 52 stays
  the only path.

## [0.5.0] — 2026-10-07

Mouse gestures over the transcript — ctrl+click opens URLs and file paths,
alt+drag collects snippets — plus conversation introspection (/info, /name)
and quick actions (/copy, /fav with ctrl+x rotation), eight new color themes
and /quit. Five new local commands and two new store kinds, all
prompt-cache-safe (nothing enters the frozen prefix).

### Fixed

- Render stored LSP diagnostics ("[lsp diagnostics for …]") at the tool
  detail level instead of raw text — history is untouched, so older sessions
  get the presentation too.

### Added

- **Ctrl+click opens what the pointer is on** — a URL in the browser, or a
  file path in the platform's default handler (an optional grep-style
  `:line` suffix is dropped; relative paths resolve against the
  conversation workspace, the launch directory and the harness root).
  `NIF_TUI_OPEN` replaces the opener wholesale for custom handlers.
- **Alt+drag collects snippets.** A plain drag still only copies; holding
  alt additionally saves the selection as a *snippet* — a store document
  (kind `snippet`) carrying the collecting conversation and a timestamp.
  **`/snippets`** lists the collection (`show|ins|del <n>` act on the
  numbered entry, 1 = newest), and the model recalls the same documents
  through the store's own tools, so either end of the conversation can do
  something with a snippet later. Both gestures need a terminal that
  reports mouse modifiers (SGR mouse encoding).
- **`/info [id]`** — conversation statistics computed from the store's message
  documents: messages per role, per-tool call counts and tool-result sizes
  (total, median, largest, with the biggest offenders and previews), summed
  token usage, and the discover/invoke breakdown — the native, approval-free
  version of the `console-tool-usage` fabric program. Defaults to the current
  conversation; an id inspects another one.
- **`/name`, `/copy` and `/fav` + `Ctrl+X`.** `/name [name]` sets the
  conversation's name (the header title, via core's title op — the /session
  browser's search matches it); `/copy` puts the last assistant reply on the
  clipboard (OSC 52, the same path drag selection uses). `/fav` manages
  favorite provider/model combinations — one ordered store document (kind
  `modelfavorite`) — and `Ctrl+X` rotates to the next favorite, applying it
  as the one-call provider+model pin (between turns, like `/model`).
- **Eight new color themes** — `monokai`, `one-dark`, `github-dark`,
  `github-light`, `rose-pine`, `rose-pine-dawn`, `kanagawa` and `everforest`
  join the `/theme` picker and its tab completion (lights sort first), each
  pairing the chrome palette with the matching light/dark markdown style.
- **`/quit`** — a plain exit command, identical to ctrl+c: the client
  identity is released normally (no restart handoff) and a turn still
  running keeps going in its session runner.

## [0.4.1] — 2026-10-05

History recall, reliable provider/model selection and workspace pinning,
with terminal layout and wrapped tool-card rendering fixes.

### Fixed

- Pin the launch directory as the conversation workspace.
- Resolve provider and model as one selection, and validate pins on resume.
- Keep the chat frame within the terminal's row count.
- Preserve the tool-card heading foreground across wrapped lines.

### Added

- **`/recall <words…> [ask]` searches this conversation's history.** The
  human-facing counterpart to the `context_recall` tool: ranked full-text
  search over the whole canonical transcript (including trimmed and
  compacted-away spans), rendered as bounded one-line hits with their message
  ids — the transcript's own grep. `ask` hands the hits to the model as a user
  turn to answer from, via the `userMessage` convention (`/status ask`
  behavior on an asynchronous result).

## [0.4.0] - 2026-09-29

### Added

- **Dropped images now reach the model.** Files dragged onto the terminal
  arrive as a bracketed paste of their paths; the TUI recognizes the drop,
  checks each path is a real image (extension or magic bytes), resizes it to
  at most 2000 px and re-encodes it *as the measured smaller of PNG/JPEG*
  (they are both encoded and the smaller wins — a 4K screenshot lands at
  ~229 KB as PNG, where assuming JPEG produced ~1143 KB and loss), then
  queues it as a chip above the input rule. An image with transparency always
  stays PNG: JPEG has no alpha, and flattening onto white would silently
  change what the model sees. If the result would still be over the inline
  cap the image is re-scaled down in steps, so size is paid in resolution
  rather than in content. Enter sends the chips with the turn as the
  session call's `attachments` (base64, MIME, dimensions), so the model
  actually sees the image; non-image paths are inserted as text instead, which
  is what makes dragging a source file still useful. A caption-less drop is a
  valid turn, backspace removes the last chip while the input is empty, and a
  drop made mid-turn stays queued with a note rather than being silently
  dropped. History replay decodes the stored multimodal shape as its text plus
  an `[image]` marker, so a reloaded conversation shows where images were
  without re-fetching the pixels.

- **`/session` filters through the store, not through a download.** The
  browser now asks the harness's store to do the matching (`search`, the
  server-side full-text query gokr/niffler#77 added): typing in the filter
  box is debounced (250 ms) into a store call over `kind: conversation`,
  and the server's answer — conversations matched by id and title — replaces
  the list, so the whole `conversation` kind is no longer paged down just to
  be filtered locally. While results are up the local fuzzy pass stops
  hiding anything (a server match in a different word order, `prs check`, is
  no subsequence of its title and would vanish); replies are tied to the
  keystroke that asked by generation, so a slower answer for a query you
  already left behind is dropped instead of pasted over newer results;
  clearing the box restores the full loaded list; `a` subagent hiding and
  the `↳` lineage marks apply to results as they do to the full list. A
  store that has no `search` (an older harness) or a hiccup falls back to
  the previous behavior for that browser — loaded list + the list's own
  local filtering — instead of blanking it. (`sessionfilter_test.go` pins
  the schedule/stale/swap/fallback paths.)

- **The approval gate can be granted for a whole conversation.** The gate
  modal's new `A` key («approve all») grants the request on screen, the
  requests already queued for that conversation, and then every gated tool it
  raises from here on — no decision per tool, and unlike `a` nothing has to be
  known in advance. It is two-stage, like the stop and kill confirmations
  (`A`, then `A` again to confirm), because it is the widest grant this modal
  can issue: it covers program-shaped calls, which the per-tool path
  deliberately keeps out of reach of a blanket tool name by keying those on a
  manifest digest. It writes core's own gate mode (`/approvals auto`, which
  grants loudly), so the grant survives a restart or a resumed conversation
  and applies to every attached client; the in-memory flag answers the rest
  of the *current* turn, which the persisted mode alone cannot (it applies
  from the next turn on). `/approvals [ask|auto]` reports the mode and is how
  a conversation goes back to asking. `a` keeps its narrower meaning (always
  allow that one tool for this session).

  The flag is reconciled with the conversation header on attach, so a mode
  another client changed back to `ask` is not silently granted here, and a
  mode change that fails to persist cancels the grant rather than leaving
  half of it behind.

- **Brief tool cards name what `discover` and `invoke` were aimed at.** A
  collapsed one-line card used to read just `discover` or `invoke`, which
  said nothing about what happened; it now reads `discover(mcp)` or
  `invoke(chetter_list_tasks)` — in the single-call head and in the
  multi-call name chips. Self-describing tools are unchanged (bash shows its
  command, read and edit their path).

- **`/alias` can bind a `cli call …` tool invocation, with `$1`…`$9`
  argument interpolation.** A body that starts with `cli call` (or an explicit
  `/alias call <name> …`; `/alias prompt` forces the old prompt form) is
  stored as a call alias: invoking `/name arg…` runs the target tool through
  core's `invoke` gateway, substituting the invocation's positional arguments
  into the JSON argument strings (`$1`…`$9`, `$0` the alias name, `$*` all
  arguments, `$$` a literal `$`; any other `$…` is left alone so shell snippets
  survive). Prompt aliases and the on-disk format are unchanged — a bare string
  is still a prompt, a call alias serializes as `{"call": "…"}`. The call
  rides core's normal dispatch, so approval-gated tools (`bash`, `git`) still
  prompt the human; defining one whose tool is not registered yet warns without
  blocking.

- **A restarted TUI resumes a running conversation in busy state.** A
  `/restart` successor used to sit idle while its session runner kept working:
  busy was only ever set by this process's own send, so the successor showed
  no spinner, ESC did not stop, and Enter sent a fresh turn that the runner
  refused with "busy". On attach — and on every `/session` switch — the TUI
  now asks the runner directly whether a turn is live (an idle runner answers
  the status readback, a mid-turn one refuses with code "busy"), and live
  `ev.session` frames for the current conversation also adopt busy when this
  process did not start the turn (wake turns, another client's continuation).
  A note says so ("conversation is mid-turn — resumed live"), the spinner and
  ESC-stop work, and a send refused mid-turn is steered into the live turn
  instead of failing.
- **The two-ESC stop is now a real two-channel cancel.** The second ESC used
  to publish only `llm.cancel.<sessionId>`, which aborts a streaming LLM call
  and nothing else: outside one (a long tool call, a retry backoff, an
  approval wait) the message had no subscriber and was dropped, and the TUI
  sat at "Stopping…" while the turn ran on. The stop now also publishes the
  `__cancel` control on the runner's steer channel — the same pair core's
  `agent_stop` uses — which ends the turn between rounds and aborts in-flight
  tool dispatches. A stopped turn renders a neutral "turn stopped." note
  instead of a red error row, and the turn's two completions (done event +
  request reply) render one row, not two.

- **ctrl+o is a split view: the worker roster on top, a real output pane
  below.** The worker cycle used to render one card per worker — a status line
  plus, for a subagent, a single "last output" row — so the answer to "what is
  actually going on" was rarely on screen. The roster (capped to a third of the
  screen, with a `+N more` edge when it is longer) now sits above an output
  pane that takes the remaining rows: for a background process its raw stdout
  tail, for a subagent the tail of its own persisted transcript — its answers,
  its tool calls with arguments, and a bounded preview of every tool outcome
  — so the last twenty-odd rows of real output are visible without leaving the
  view. The pane refreshes itself every 2s while the cycle is open (the
  subagent read continues from a store cursor, one cheap page per refresh),
  `ctrl+o`/`tab`/`n` rotates workers, `r` re-reads a fresh window, and the
  cycle hands the screen back to the chat once the last worker finishes.
- **The `/session` browser hides subagent sessions.** A conversation that
  delegates work spawns a session per child (`sessionmeta.parent`), and those
  are not what a human switches between — with dozens of them the list was
  mostly children. They are held back by default now, with the count in the
  title; `a` toggles them in, each marked `↳` and naming the parent it belongs
  to. Selecting a child still works like any other conversation.
- **Settlement notices and autonomous wakes are visible in the transcript.**
  When a background subagent (or process) settles, the runner folds a
  structurally marked message into the parent conversation — and now wakes an
  idle parent for it. The TUI renders both the folded notice and the wake
  prompt as a dim `▸` machinery row (head line + bounded summary), live from
  `ev.session.notice` and on transcript replay, instead of dropping the event
  and showing an assistant reply nothing prompted. This is what makes
  "my subagents finished" visible without asking: the parent conversation
  moves on its own (`NIF_AGENT_WAKES`, docs/WIRE.md "Autonomous wake").
- **Manual compaction: `/compact`.** Runs the conversation's replaceable
  compactor on demand — older history is replaced with a verified checkpoint,
  with no LLM turn and no user message — instead of waiting for the automatic
  pressure ladder. The transcript reports `Compacted: ~N → ~M tokens
  (generation K)`; a decline (no compactor configured, nothing compactable)
  is reported explicitly rather than falling back to a lossy trim. Requires a
  core with the `{compact: true}` session control.
- **User-defined `/alias` slash shortcuts.** `/alias <name> <prompt…>` binds a
  name to a fixed prompt; typing `/name` (with any extra words appended to the
  prompt) sends it as an ordinary conversation turn. A bare `/alias` or
  `/alias list` lists the definitions and `/alias rm <name>` (alias `remove`)
  deletes one. Names normalize to lowercase `[a-z0-9][a-z0-9-]*`, built-in
  commands cannot be shadowed, and definitions persist in the per-user state
  dir (`$XDG_STATE_HOME/niffler-tui/aliases`) as a sorted JSON object — a
  missing or corrupt file is ignored, never fatal. Aliases complete on Tab and
  are listed in `/help`'s own section.
- **The busy label says what the turn is doing.** The divider's activity
  label follows the turn's phase instead of a flat "Working": a running
  tool names itself with a short identifying argument (`bash go build
  ./...`, `edit main.go`, `grep TODO`), streaming tokens say `Thinking` or
  `Responding`, a provider silent past 5s admits `Waiting`, and `Working`
  remains the fallback. The turn's elapsed time rides along on every
  variant (`Working (12s)`, `1m05s` past a minute) — a frozen label cannot
  tell a slow build from a hung one — and accepted mid-turn steers show as
  `+N`. Existing labels capitalized to match (`Connecting`, `Stopping`,
  `Updating settings`).
- **Status bars rebalanced: one-decimal cache rate, live measures in the
  bottom bar.** The header keeps only the provider/model selection (shrunk
  before truncating); the context gauge, token in/out and the prompt-cache
  hit rate now sit in the bottom row after the workspace — `cwd │ ctx … │
  ↑in ↓out cache … │ note`. The cache rate formats with one decimal
  (96.7%) instead of rounding to a whole percent.

- **@file references in the chat input.** Typing `@` and pressing Tab
  completes a workspace-relative file path: fuzzy candidates (basename
  prefix → path prefix → subsequence), listed via `rg --files` with a
  bounded fallback walker that skips hidden entries and generated trees
  (`var/`, `node_modules/`, …), respecting ignore rules. The inserted
  reference is delimited text — `@path`, backtick-quoted when the path
  contains whitespace, followed by a trailing space — never attached
  content: on send, references that resolve to existing workspace files
  get a footer telling the agent to open them with the read tool.

### Changed

- **`/export` pretty-prints the request, and the transcript keeps it byte for
  byte.** The provider-facing request now arrives indented via `json.Indent`
  instead of as one compact line, so a request can be read and diffed. The
  transcript renders the indented document itself (not a decode/re-encode,
  which would sort keys and re-spell numbers) and caps it at 2000 bytes on a
  rune boundary, saying so in place; the file form writes the whole document
  unchanged.

### Fixed

- **A failed runtime resolution no longer masquerades as current state.**
  When `llm_resolve` timed out — most visibly while the `llm` component was
  busy behind a streaming turn — the header kept showing the last-known-good
  provider/model with nothing to say they were not the effective selection,
  and nothing retried. The header now marks the selection stale (`!`) and
  re-resolves once shortly after; a successful resolution clears the mark.

- **Every selector's filter box accepted text but never narrowed the list.**
  The bubbles list filters asynchronously: a keystroke returns a
  `FilterMatchesMsg` command and only forwarding that result back rebuilds the
  visible set. Selector modes handed key presses to the list but the model's
  `Update` tail never delivered the resulting message, so `/provider` — and
  every other browser (`/model`, `/session`, `/mcp`, `/lsp`, `/processes`,
  `/theme`, `/profile`) — kept showing the full list with a filter prompt on
  top. Non-key messages now reach the selector list in every selector mode.

- **A prompt typed while disconnected or mid-settings-save was silently
  eaten.** Enter with the bus down returned without a word; now the prompt
  stays in the input and a note says why it did not send. Same for a prompt
  typed while a settings save is still in flight.

- **A long conversation's replay window was one message, not the last
  thousand.** The store's `idPrefix` is a literal prefix scan — `idPrefix
  "<conv>:000015"` matches that one message — so the tail window a long
  transcript was replayed from (built by extending the sequence prefix) came
  back with a single document: resuming a conversation past the 1000-message
  page cap showed its thousandth message instead of its last thousand. The
  window is now selected with the store's exclusive `after` cursor, which is
  what selects a range, and the same cursor form carries the new ctrl+o
  subagent pane (checked against a live store: the window is the last 40
  messages, the continuation only what landed since).
- **The worker badge stops naming things that have already finished.** The
  badge's slow refresh (one `process_list`/`agent_list` every 10s *while
  something runs*) died after its first tick: the tick handler asked
  `armBgTick` — an "at most once" gate meant for the other callers, the
  armSpinner lesson — while `bgTicking` was still set by the arming that caused
  that very tick, so it always got nil back: no fetch, no re-arm. Nothing
  refreshed the snapshots afterwards until an unrelated event (a tool call's
  done frame, opening ctrl+o, loading a conversation), which is why `bg 1 (7m)`
  kept counting a process that had exited minutes earlier while the ctrl+o
  cycle — fetching its own snapshot — showed an empty list in the same instant,
  and why the row cleared only on the way back from it. The tick now clears its
  own guard, fetches, and restarts the chain while the last snapshot still
  shows work; the snapshot handlers disarm it when nothing is left. A
  background process's exit notice — which the runner already folds in as
  `ev.session.notice` — takes the snapshot too, so the badge clears in the
  instant the conversation hears about the exit rather than on the next tick.
  (`TestBgTickRefreshesThenDisarmsWhenIdle`; it fails on the previous handler.)
- **`max` thinking effort is reachable from the TUI.** `shift+tab` stopped at
  `high` while core's own enum, the web UI's cycle and the providers accept
  `max`, so the deepest level could not be selected from the terminal at all —
  and on DeepSeek it is not a synonym for `high`: `minimal`/`low` map to
  `low`, `medium`/`xhigh` to `high`, and only `max` to `max` (thinking mode
  itself is on by default at `high`). The cycle is now `auto → low → medium →
  high → max`, matching the web UI. Levels are still forwarded verbatim as
  `reasoning_effort` per conversation; there is no per-provider level mapping
  yet, so a level an endpoint does not accept is sent as-is.
- **`/restart` hands the conversation over instead of losing it.** The
  restarted client came up as a brand-new UI and asked core's ui registry for
  the conversation it was on; whenever the predecessor's best-effort release
  never landed — a request lost on a busy bus, a crash, a SIGKILL, or the
  older build that `/restart` exists to replace, which cannot release at all —
  the registry still owned it, the claim was refused, and the refusal is
  obeyed by opening a new empty conversation. (The only trace on screen was a
  single meta line naming the owner.) The predecessor now writes a handoff
  record — its registry identity plus the conversation — beside the
  last-session file, and a start within two minutes adopts that identity:
  re-registering a warm id keeps its display number and a claim by the owner
  is idempotent, so both the conversation and the `Niffler N` label survive
  the restart. The record is consumed once and ordinary launches still mint a
  fresh identity, so two terminals in one workspace cannot silently share a
  conversation. A restart also skips the release (the successor inherits the
  registration), while every other exit releases it with retries and reports a
  failure on stderr instead of leaving the conversation looking open for the
  rest of the 20s lease.
- **Smooth scrolling and streaming, especially while thinking streams.**
  The transcript viewport ran with soft wrap on even though every line is
  pre-wrapped to the viewport width, so bubbles measured the entire scroll
  window (ANSI-width parsing every one of up to 3000 rows) for every scroll
  geometry call — several per frame: a wheel tick cost ~80ms and a
  streaming frame ~130ms, so scrolling while tokens arrived stuttered and
  lagged behind the pointer. Soft wrap is now off: rendering is verified
  byte-identical for pre-clamped content and scroll geometry is O(1)
  (wheel ticks ~7µs, streaming frames ~23ms). Together with the per-block
  streaming pieces (settled blocks keep their cached renderings across
  stream/settle flips instead of a ~65-100ms whole-window re-render
  freeze on every pause), scrolling during streamed thinking is smooth
  end to end. Benchmarks pinned in `tui/viewport_scroll_perf_test.go`
  and `BenchmarkStreamedSettle`.

## [0.3.0] - 2026-09-12

### Added

- **`/lsp` command** — manage the language-server registry from the TUI:
  `/lsp` opens the server browser (configured servers with provenance —
  built-in vs user override), `a`/enter on the add item opens the form,
  `e`/enter on a server opens the edit form (the name is locked, since the
  registry is keyed by it; editing a built-in writes a user override), and
  `d`/`x` removes user entries behind the two-stage confirm. The form is
  three fields — name, launch command (split on whitespace), extensions as
  a comma list — because the registry is data: adding a language is a
  config write, never code. Save goes through the approval-gated
  `lsp_registry add` (like `/mcp add`) and is live on the next `lsp` call;
  listing is the ungated `lsp_servers`. Full en/zh/zh-TW i18n and form
  unit tests.

## [0.2.0] - 2026-09-11

### Added

- **`/restart` command** — quits with a reserved exit code so the installed
  `niffler-tui` wrapper re-runs the binary and picks up rebuilt plugin
  installs; an in-flight turn remains in the session runner and is replayed
  when the client returns. Without the wrapper, `/restart` exits cleanly with
  the documented code.

- **Slash commands in the input history** — up-arrow and ctrl+r only
  recalled prompts: the Enter handler returned after dispatch for any line
  starting with `/`, so `/status`, `/mcp search ...` and friends vanished.
  Submitted commands are now recorded and persisted like prompts, before
  dispatch so a `/session` or `/new` switch still stores the command in the
  session it was typed in. Busy-Enter steering stays out of the history,
  and credentials entered in forms are still never recorded.

- **Read highlighting, grep/files cards, and `/cards`** — read previews now
  syntax-highlight by file extension (chroma, with a style matching the
  theme's markdown code blocks), `grep` renders `grep "pattern" in path`
  with the location dimmed and each match emphasised, and `files` (niffler's
  ls/find) renders its path list. `/cards [on|off]` (also from this cycle)
  shades tool runs with the theme's card background so a run reads as one
  block; it is a per-run display toggle, and themes without a card
  background are unaffected.

- **Per-tool previews and markdown-rendered thinking** — tool-run cards gain
  a `medium` level between `brief` and `full` (now the default; `ctrl+e`
  cycles brief → medium → full → off). At medium each call renders like its
  tool: bash shows `$ command` with the tail of the output, a
  `... (N earlier lines, ctrl+e to expand)` marker, and the exit status plus
  duration; edit reconstructs the call's old/new text as a red/green diff
  with `+A -R` counts; read and write show the head of the file with a
  collapsed-lines hint; unknown tools fall back to name, arguments and
  result head. `full` stops collapsing; `brief` keeps the one-line summary.
  Clicking a card bumps it one level. Tool durations are plumbed through
  live events and replay telemetry. Reasoning blocks now render through a
  thinking-tinted glamour style, so fenced code inside thinking keeps syntax
  highlighting while prose stays dim italic.

- **The TUI's own version and location in `/status`** — `/status` reported
  which harness clone the TUI is talking to but nothing about the TUI
  itself, leaving no way to spot a stale binary. It now lists a `tui:` line
  with the component version and the resolved binary path, plus the plugin
  package's pinned ref for managed installs (read from `plugin_installed`,
  matched on the binary path; version and path alone when plugins is absent
  or the install is a plain `make build`).

- **Color themes (`/theme`)** — the UI chrome (header, transcript roles, tool
  cards, forms, approval gate, context gauge) and the markdown style assistant
  output renders with now come from a selectable theme. Ten palettes ship:
  the compiled-in ANSI default (unchanged rendering, markdown still follows
  `GLAMOUR_STYLE`), light themes for white-background terminals (`light`,
  `sepia`, `solarized-light` — the old default washed out on macOS
  Terminal's white profile), and `solarized-dark`, `gruvbox-dark`, `nord`,
  `dracula`, `tokyo-night`, `catppuccin-mocha`. `/theme [name]` applies and
  persists the choice (like `/locale`, env override `NIF_TUI_THEME`); a bare
  `/theme` opens a picker that previews each palette live as you move the
  selection. Tab completes theme names. Switching mid-conversation repaints
  the transcript (cached block renders and the glamour renderer are rebuilt).

- **Headers field in the /mcp form** — the add/edit form gains a
  `Headers (JSON)` field next to env (blank keeps the stored headers on
  edit, mirroring env), so authenticated http/sse servers can be managed
  entirely from the TUI; `${NAME}` placeholders pass through untouched to
  the bridge's env interpolation. Non-string header values are rejected
  at form time (the wire type is map[string]string); locales updated.

- **MCP registry search** — `/mcp search <keywords>` browses the official
  MCP Registry through the manager's `mcp_search`: installable entries open
  the add form pre-filled (suggested name from the entry id, transport,
  command/args/url); non-installable ones show the requirement reason
  (template variables, required env) instead of a half-filled config.

- **MCP prompt results enter the conversation** — a slash-command result
  carrying `userMessage` (MCP prompt templates, `mcp-<server>-<prompt>`)
  now submits as a user message (steered mid-turn, a normal turn when
  idle) instead of dumping JSON into a meta block; a session switch while
  the render was in flight drops it with a note. Matches the web UI's
  Chat.svelte behavior (docs/WIRE.md userMessage convention). Slash meta
  results now prefer the `text` field over `summary`, like the web UI.

- **MCP form parity with the web UI** — the add/edit form gained effect
  (write/read) and concurrency (parallel/serial) enum cycles plus an idle
  timeout (ms, 0 = 5 minutes) field, all pre-filled on edit and always
  sent; add/edit warnings ("stored but bridge did not start") surface as
  transcript errors; `promptCount` joins the server listing.

- **Live model ids in the connect/edit forms** — the edit form (`e` in
  `/provider`) refines its model prefill with the stored provider's live
  `/models` ids (via the new `provider_models` tool, stored credential);
  the connect form probes with the typed credentials at submit and repairs
  the model id before saving (probe failure still saves). Live ids take
  precedence over the models.dev catalog for prefill and suffix-match
  normalization; the version-tail pick ("5.10" > "5.9", zero-padded
  segments) drives the default.

- **Connect a provider without typing a model id** — the connect/edit
  form fetches the provider's catalog models and prefills the model
  field with an auto-pick (newest tool-call-capable model), so the
  field can simply be Tab-past; the placeholder now says so. Hand-typed
  ids are normalized against the catalog: exact ids are kept as-is and
  missing vendor prefixes are repaired by case-insensitive suffix match
  ("glm-5.3-flash" → "hf:zai-org/GLM-5.3-Flash" for Synthetic).
  Unknown ids still pass through untouched (custom gateways route on
  their own ids); without a catalog the old required-model validation
  applies.

- **Prompt-cache hit ratio in the status detail** — `/status` now shows a
  `cache hits:` line once the provider reports a cached-input breakdown:
  session-wide cached prompt tokens, total prompt tokens, and the hit
  percentage, accumulated across rounds (a round reported on both the
  status and assistant events counts once) and reset on session switch.
  Hidden when the provider gives no breakdown, so it never reads as a
  misleading 0%.

- **Initial Bubble Tea session client** (`e1cd0d4`) — a terminal chat
  client for Niffler: drives `session` calls through `svc.core.call` and
  renders `ev.session.*` token, tool-call, assistant and completion
  events, exactly like the desktop UI. Ships as a Niffler plugin
  (`niffler.json`, `interactive: true`, MIT) built from source by the
  builder, and registers zero tools — running it adds nothing to an
  LLM's tool context. `-session <id>` selects the conversation
  (default `NIF_SESSION` → `console`).

- **Markdown rendering, history, selectors, context gauge** (`70884c6`) —
  assistant replies render as Markdown (Glamour) with per-block caching
  while streaming blocks stay plain and upgrade when output pauses;
  readline-style input history (Up/Down with draft restore, Ctrl+R
  reverse search, JSONL under `XDG_STATE_HOME` capped at 200);
  `/provider` searchable provider selector with env fallback and setup,
  `/model` searchable catalog persisted as a conversation override
  without an inference call, `/connect` masked API-key form from
  models.dev templates or a custom OpenAI-compatible endpoint (secrets
  never enter history or the transcript), `/status` effective
  provider/model provenance plus a context gauge colored at core's
  75%/90% thresholds; multiline editing (Alt+Enter / Ctrl+J), viewport
  key routing, mouse wheel with scroll-up stickiness during streaming.

- **Human approval gate** (`419c76f`) — the client side of the
  multi-client approval protocol (directed requests on
  `svc.approval.tui.request`, acks, stale-dismissal on
  `ev.approval.resolved`): while an approval is pending a modal replaces
  the view (tool name + pretty args, "+N more waiting", active
  auto-approve list); Enter approves, Esc denies, `a` approves + always
  for this session (per-conversation auto-approve memory keyed by
  sessionId + tool).

- **Persisted auto-approve** (`29dfa89`) — auto-approve decisions write a
  store record (kind `approval`, id `<session>:<tool>`) so core's gate
  skips the dialog entirely; other clients no longer see a flashing
  modal for a tool another UI already auto-approved.

- **Collapsible tool-run cards + mouse toggle** (`1fb78d2`) — consecutive
  tool calls in a turn fold into one card (web-UI ToolRun style):
  collapsed by default with a summary line (✓/⚠ glyph, call count, name
  chips, +N past 8); a global key cycles every card between brief/full/
  off (ctrl+e today); with `/mouse on` a left click toggles the card
  under the cursor (hit-test maps terminal Y to the transcript block via
  the viewport scroll offset); `/mouse off` restores native click-drag
  copy/paste. Makefile: `make` / `make test` / `make vet` / `make run` /
  `make clean`.

- **Session switcher + steer/cancel** (`08c9cf8`) — `/new [id]` starts a
  fresh conversation and `/session` lists stored conversations in a
  searchable selector to switch or resume (re-bootstrapping the target's
  model override and runtime); `/provider strip [on|off]` surfaces the
  strip-model-prefix state for gateways that route on the canonical id;
  steering and cancellation on the running turn
  (`svc.session.<id>.steer` / `llm.cancel.<sessionId>`).

- **Provider edit/remove** (`e3fed86`) — `e` in the provider selector
  opens a pre-filled edit form (nickname locked, API key optional so
  stored credentials survive); `d`/`x` removes with a two-stage
  confirmation (arm, then confirm; navigate or esc disarms); actions
  report added/updated/removed/selected distinctly and keep the form
  open on error.

- **Slash-command registry, tab completion, plugin commands** (`7427d2b`)
  — the declarative slash registry core publishes (store checkpoint +
  `ev.catalog.updated`, catalog-snapshot fallback for older cores)
  drives `/help`, tab completion (command names, inline `values`, and
  param candidates fetched from the param's source tool via
  `core.invoke`) and execution of plugin-declared commands as ordinary
  tool calls rendered as meta blocks; built-ins win on name collision
  and local commands never reach the model.

- **Tool-card visibility cycle + thinking-effort rotation** (`3343084`) —
  ctrl+e cycles tool-card display (brief → full → off), consistent with
  mouse hit-testing; ctrl+g rotates the conversation's thinking effort
  (auto → low → medium → high) via the session runner's `thinking`
  argument, persisted per conversation like the model override, applied
  between turns (forwarded as `reasoning_effort` only when set, so
  providers without support never see it), shown as a blue effort chip
  in the header.

- **Thinking display levels** (`256b177`) — ctrl+t cycles reasoning
  visibility (full → brief → off) with a standout header chip; brief
  shows one dim "▸ thinking…" line per block; thinking blocks are
  finalized when a round closes so later rounds' reasoning never stacks
  into the first round's block.

- **en/zh/zh-TW UI locales** (`79492f8`) — i18n.go catalog with {n}
  placeholders, en as the source of truth and test-enforced key parity
  (TestCatalogsComplete), locale resolved from a persisted `/locale`
  choice → `NIF_TUI_LOCALE` → `LANG`/`LC_ALL` (zh_TW/HK → Traditional,
  zh → Simplified) → en; all chrome localized (status line, footers,
  selectors, provider form, approval box, help, /status, history search,
  mouse notices), model-facing strings stay English; `/locale` switches
  at runtime and persists.

- **Bilingual docs** (`aa464b8`, `dad2435`) — Simplified and Traditional
  Chinese READMEs with a language link, plus a Discord invite link.

- **Subscription OAuth logins** (`23c4097`) — the `/provider` selector
  offers ChatGPT Plus/Pro (browser or device code) and Claude Pro/Max
  (browser) sign-ins: `provider_oauth_start` → login panel with the
  authorization URL (opened in the system browser best-effort) and
  device code → `provider_oauth_complete` polling on the
  backend-suggested interval until the credential is stored; a manual
  code/redirect-URL input covers hosts without the fixed localhost
  callback port; esc cancels (`provider_oauth_cancel`). Poll chains are
  sequence-serialized so a manual submit cannot fork parallel polling,
  and stale results from cancelled/superseded chains are dropped;
  OAuth providers get an "OAuth" badge in selectors and the edit form
  tells them to leave the key blank.

- **Application-owned mouse selection** (`0067f5f`) — with tracking on,
  plain left-button drag now selects and copies via app-owned selection
  (selection.go, press/motion/release; cleared on window resize or wheel
  scroll), so wheel scroll, click-to-toggle and copy all work at once;
  `/mouse off` remains the terminal-native fallback.

- **Pi-style input frame + viewport regression probes** (`16066b5`,
  `210f21f`) — single-line input framed by full-width cyan rules with a
  blank spacer so streamed output never sits flush against the input;
  viewport tests drive bubbles v2 with the TUI's exact settings
  (SoftWrap, styled multi-line, trailing CR, wide-rune wrap boundaries,
  bottom pinning) as canaries for ghost-line artifacts.

### Changed

- **Header and bottom-row layout (Pi-inspired)** — the header's runtime line
  now carries the session's cumulative `↑ in ↓ out` token totals and the
  prompt-cache hit rate next to the context gauge (the cache counter is
  restored from the persisted conversation header, and per-conversation stats
  survive switching back and forth within a run). The transient turn state
  moved from the bottom row into the divider above the input, embedded a few
  characters into the line (`── ⠋ working ────`), which frees the bottom row
  for a single line: the conversation workspace (`~`-shortened, tail-kept
  when narrow) and any status note. The command list and key hints are gone
  from that row — `/help` and Tab completion cover them, and `help.keys` now
  lists every binding (alt+enter/ctrl+j, ctrl+r, ctrl+t, ctrl+e, ctrl+g,
  pgup/pgdn, drag-select, esc, ctrl+c). The input placeholder ("message
  (alt+enter: newline)") is removed too.

- **Local commands are declared once** — the built-in registry
  (`builtinSlashCommands`) now carries everything about a command: its
  handler, its aliases (`aliasOf`), its declared subcommands and its params.
  `executeLocalCommand` dispatches through the registry instead of a parallel
  switch, so a local command is one entry that `/help`, Tab completion,
  validation and dispatch all read. Consequences:
  - `/provider strip [on|off]` is discoverable at last — it existed only as a
    string comparison inside the old switch, in no list, help text or README.
  - `/mcp`'s subcommands come from one table, so the enum Tab completes and
    the dispatcher accepts can no longer disagree (they did: `search`/`s` were
    switch-only while the declared enum said `add|edit|on|off|refresh`).
  - `/discover` declares its `<component>|tool=NAME` shape, `/components` its
    filter enum, `/locale` its language enum.
  - `TestEveryBuiltinIsHandled`, the new
    `TestSubcommandsAreDeclaredAndHandled` and the new
    `TestReadmeCommandList` fail CI on the remaining drift directions: a
    registry entry without a handler, a subcommand whose enum and table
    disagree, and a README command list out of step with the registry.

- **Mouse tracking on by default** (`d61aef4`) — the wheel scrolls the
  transcript and clicks toggle cards; copy was Shift+drag (SGR standard)
  until `0067f5f` added plain-drag selection.

- **Thinking rendering compacted** (`9955c6b`, `fb4ad57`) — edge newlines
  are trimmed and interior blank-line runs collapse to a single newline
  so reasoning paragraphs flow densely instead of stacking into walls of
  empty rows.

- **Transcript rendering extracted and cached** (`3df9ad3`, `ea78478`) —
  a dedicated transcript.go owns rendering with a cached joined render;
  history.go owns sent-message history.

- **Backend responses trimmed; bootstrap state loads concurrently**
  (`bbad322`).

- **`/status` shows the output limit** (`045f25a`) — effective max output
  tokens and provenance (`output`/`outputSource` from `llm_resolve`).

- **Test suite** — 100 Go tests across main/slash/i18n/selection/viewport
  files pin rendering, approval flow, slash completion, selection and
  viewport behavior; `make test` runs them.

### Fixed

- **Card background gaps across grouped and wrapped tool-run lines** — tool
  cards are wrapped before their background is painted and every physical row
  is padded to the viewport's safe width. ANSI resets from lipgloss, syntax
  highlighting and shell output are followed by a background repaint, so
  multiline scripts, short continuation rows, narrow terminals and resized
  cards remain solid rectangles. Background-less styles and `/cards off` keep
  the plain path.

- **Restarting resumed the wrong conversation** — the TUI always started on
  `console` (or `NIF_SESSION`) because nothing recorded the session the user
  had switched to. The active conversation is now persisted per harness
  (keyed by the bus URL, next to the theme/locale files) on every `/session`
  switch, `/new` and browser pick, and a plain restart resumes it. Explicit
  `-session` and `NIF_SESSION` still win.

- **Long conversations replayed from their oldest messages** — the store's
  list tool returns the first 1000 documents and has no cursor, so a session
  with more than 1000 messages was replayed from the beginning and its
  recent turns were missing. When the first page is full the TUI now
  binary-searches the padded message-id space with tiny one-item probes and
  fetches the tail window instead, so resumes land on the latest messages.

- **`/components` printed a blank block without a session snapshot** —
  every tool rendered as "unknown", which no filter accepted, so all four
  filters could match nothing, and an empty match set rendered as "". The
  `unknown` filter is now accepted, `undiscovered` treats a missing
  snapshot as not-yet-callable, and an empty result set explains itself
  instead of showing a blank block.

- **Streaming slowed to a crawl as sessions grew** — every token frame
  re-rendered and re-clamped the whole transcript and handed the
  ever-growing string to the viewport, whose internal metrics scan every
  line; per-token cost grew linearly with conversation length (measured
  ~9 ms/op at 100 rounds, ~129 ms/op at 400, allocating tens of MB per
  token). Settled block renderings are now cached and only the streaming
  tail is rebuilt, token repaints are coalesced into ~30fps flushes,
  `View()` no longer splits the frame when nothing is selected, and the
  rendered transcript is capped to a scrollback window (default 3000 lines;
  `NIF_TUI_SCROLLBACK` overrides, `0` = unlimited) with a marker where
  earlier messages are hidden. Per-token cost is now flat at any session
  size (~4 ms including one flush per four tokens); the full transcript
  stays in the session store and every block stays in memory.

- **Startup and `/session` switching showed a blank output area** — the TUI
  resumed the same conversation on the backend but never replayed its
  messages, so the previous turns were invisible and unscrollable (switching
  sessions looked like switching to an empty one). The stored transcript
  (store kind `message`) is now replayed into the output area at connect and
  after every `/session`, `/new` and browser switch: user and assistant
  turns, reasoning blocks, grouped tool cards with their arguments and
  results (arguments are recovered from the assistant message's
  `tool_calls`, the outcomes from the following tool messages), and turn
  errors. Replays are generation-stamped, so a reply that lands after a
  further switch is dropped, and are inserted at the point the load started,
  so a message sent while the store read is in flight is preserved below the
  history.

- **`/help` hid `/components`, `/discover` and `/profile`** — the listing was a
  hand-maintained list of translation keys instead of the command registry, so
  three implemented commands never appeared (they completed via Tab, but
  nothing advertised them) and `/locale`, which was listed, was missing from
  the registry and therefore never completed. `/help` is now generated from the
  registry (declaration order, aliases such as `/sessions` excluded), `/locale`
  is registered with its `en|zh|zh-TW` enum, and `TestHelpListsEveryBuiltin`
  fails CI when a registered built-in is missing from the listing, while
  `TestEveryBuiltinIsHandled` catches the reverse drift (a registry entry the
  dispatcher does not handle). A built-in whose catalog line is missing still
  renders a usage line derived from its declared params.

- **/mcp selector and form never rendered** — the MCP modes switched state
  and handled keys but were missing from the `View()` switch, so `/mcp`
  showed only the header line; all three modes (server browser, registry
  search, add/edit form) now render their list, footer and form.

- **Paragraph gaps between thinking blocks** — reasoning compaction caps
  blank-line runs at one blank line instead of collapsing them to a single
  newline; streamed thinking keeps its paragraph separation while runaway
  empty rows stay bounded (web UI twin: gokr/niffler#12).

- **Anthropic cache reads surfaced** — the Anthropic adapter mapped
  cache-read input tokens into the prompt total but never populated the
  OpenAI-style `prompt_tokens_details.cached_tokens` breakdown, so
  Claude sessions reported no cache-hit data downstream (conversation
  status events, bench, clients). Cache-creation input stays excluded:
  it is a write, not a hit.

- **Long-running tools invisible until completion; drag toggled cards**
  (`0067f5f`) — a tool call only appeared when its result arrived; the
  client now keys session events by `callId` + `phase` and appends a
  pending entry when a tool call starts, so long-running tools show
  immediately, and card activation is delayed until mouse release so a
  drag never toggles a card.

- **Duplicate assistant blocks from cross-subject NATS ordering**
  (`5ee866c`, `03ecc8e`) — token, assistant and toolcall events travel on
  separate subjects without ordering guarantees: a tool-call landing
  between a round's token stream and its final assistant event used to
  spawn a duplicate block (or append a repeated tail). Streaming and
  final events now coalesce into the trailing unfinalized block of their
  kind, and late tokens after a closed round are ignored — the assistant
  event is authoritative.

- **Thinking stacked above the conversation** (`d4184ee`) — the streamed
  thinking block was never finalized when a round closed, so every later
  round's reasoning was appended into the first block, stacking it above
  the conversation.

- **Stale async results after session switches** (`4232d9f`) — bootstrap,
  runtime-refresh and model-action snapshots now carry the session they
  were loaded for and are dropped on mismatch, so switching sessions
  cannot apply another conversation's state.

- **Session switch left the old transcript on screen** (`fc50822`,
  `47b5f88`) — the viewport clears when switching sessions.

- **Rune-safe approval-args truncation** (`f949079`) — byte-slicing
  pretty-printed approval args could split CJK characters mid-rune and
  render invalid UTF-8 in the approval box.

- **Doubled input** (`b201766`) — View() appended the textarea a second
  time.

- **Auto-approve persist off the update loop** (`210a75d`) — the persist
  command returns so it runs outside the update loop.

- **Header merge artifact** (`045f25a`) — a duplicate headerLine
  declaration left by an incomplete header/runtime merge broke the
  build.
