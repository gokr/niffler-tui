package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	sdk "niffler.dev/sdk"
)

const controlTimeout = 10 * time.Second

// compactTimeout is longer than controlTimeout: the compactor may make
// several LLM calls inside its own 90s budget, so /compact waits for the
// whole rung instead of the control-plane norm.
const compactTimeout = 150 * time.Second

// okResponse is the minimal envelope of backend RPC results that carry only
// a success flag. Warning carries a partial-failure notice (e.g. "stored but
// bridge did not start") that the UI must still surface.
type okResponse struct {
	OK      bool   `json:"ok"`
	Warning string `json:"warning"`
}

type providerSummary struct {
	EmbedModel   string `json:"embedModel"`
	EmbedBaseURL string `json:"embedBaseUrl"`
	Nickname     string `json:"nickname"`
	AuthType     string `json:"authType"`
	BaseURL      string `json:"baseUrl"`
	Model        string `json:"model"`
	Catalog      string `json:"catalog"`
	Context      int    `json:"context"`
	Active       bool   `json:"active"`
	StripPrefix  bool   `json:"stripPrefix"`
}

type providerListResponse struct {
	Providers []providerSummary `json:"providers"`
}

type providerStatusResponse struct {
	OK       bool            `json:"ok"`
	Source   string          `json:"source"`
	Provider providerSummary `json:"provider"`
}

type runtimeResolution struct {
	OK             bool   `json:"ok"`
	Provider       string `json:"provider"`
	ProviderSource string `json:"providerSource"`
	Model          string `json:"model"`
	Catalog        string `json:"catalog"`
	Context        int    `json:"context"`
	ContextSource  string `json:"contextSource"`
	Output         int    `json:"output"`
	OutputSource   string `json:"outputSource"`
}

type catalogProvider struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	API        string `json:"api"`
	NPM        string `json:"npm"`
	Configured bool   `json:"configured"`
	ModelCount int    `json:"modelCount"`
}

type catalogProvidersResponse struct {
	Providers []catalogProvider `json:"providers"`
}

// toolTimeoutTable is core's declared per-tool transport budget, keyed by tool
// name: `catalog {op: components}` publishes each tool's x-harness.timeoutMs
// (the cap the tool itself asks callers to wait). A client that awaits a call
// directly — a slash command does — must use it, or it gives up on a tool that
// declared how long it needs.
type toolTimeoutTable map[string]time.Duration

// budget returns the budget to wait for one tool call: the declared cap when
// the tool names one, never below controlTimeout. A slash command must not be
// given LESS patience than an ordinary control call, and a tool that declares
// nothing keeps the control-plane norm.
func (t toolTimeoutTable) budget(tool string) time.Duration {
	if d, ok := t[tool]; ok && d > controlTimeout {
		return d
	}
	return controlTimeout
}

// loadToolTimeouts reads the declared budgets. Best effort by design: a core
// too old to publish them, or an unreadable catalog, leaves every tool on the
// control timeout — the behaviour clients had before the table existed.
func loadToolTimeouts(comp *sdk.Component) toolTimeoutTable {
	var listing struct {
		Timeouts map[string]int `json:"toolTimeouts"`
	}
	if err := requestInto(comp, "core", "catalog", map[string]any{"op": "components"}, &listing); err != nil {
		return nil
	}
	table := make(toolTimeoutTable, len(listing.Timeouts))
	for name, ms := range listing.Timeouts {
		if ms > 0 {
			table[name] = time.Duration(ms) * time.Millisecond
		}
	}
	return table
}

// harnessIdentity is the owning harness's identity from the catalog — the
// clone root plus its git revision — so /status shows which instance the
// tui is talking to (two clones must never be confused).
type harnessIdentity struct {
	Root       string `json:"root"`
	GitHash    string `json:"gitHash"`
	InstanceID string `json:"instanceId"`
	Name       string `json:"name"`
}

// selfIdentity describes this tui's own binary, for /status. The builder
// compiles the tui in an isolated generated module with the sources copied
// in, so Go's VCS stamping records no revision and the binary cannot report
// its own commit; provenance comes from the plugins component instead,
// which knows the clone, the pinned ref and the commit it was built from.
type selfIdentity struct {
	Version string // the component version registered on the bus
	Binary  string // resolved path to this executable
	// Provenance, filled in from the plugins component when the package is
	// a known install; empty when plugins is absent or the binary is not a
	// managed install (e.g. `make build` in a checkout).
	Package string
	Ref     string
	Commit  string
}

// installedPackage mirrors the entries plugins' plugin_installed returns.
type installedPackage struct {
	Name       string  `json:"name"`
	Repo       string  `json:"repo"`
	Ref        string  `json:"ref"`
	Dir        string  `json:"dir"`
	Version    string  `json:"version"`
	Commit     string  `json:"commit"`
	AddedAt    float64 `json:"addedAt"`
	Components []struct {
		Name        string `json:"name"`
		Binary      string `json:"binary"`
		Interactive bool   `json:"interactive"`
		Spawned     bool   `json:"spawned"`
	} `json:"components"`
}

// loadSelfIdentity resolves this binary's path and version, then tries to
// attribute it to an installed plugin package by matching the component
// binary path. The plugin lookup is best effort: the tui must stay usable
// against a harness with no plugins component registered at all.
func loadSelfIdentity(comp *sdk.Component) selfIdentity {
	id := selfIdentity{Version: componentVersion}
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		id.Binary = exe
	}
	if id.Binary == "" {
		return id
	}

	// Best effort, and tolerant by construction: a missing plugins
	// component, a request error, or a non-JSON reply all just leave the
	// provenance fields empty.
	var listed struct {
		Packages []installedPackage `json:"packages"`
	}
	if err := requestInto(comp, "plugins", "plugin_installed", map[string]any{}, &listed); err != nil {
		return id
	}
	for _, pkg := range listed.Packages {
		for _, c := range pkg.Components {
			if c.Binary == "" {
				continue
			}
			bin := c.Binary
			if resolved, err := filepath.EvalSymlinks(bin); err == nil {
				bin = resolved
			}
			if bin == id.Binary {
				id.Package = pkg.Name
				id.Ref = pkg.Ref
				id.Commit = pkg.Commit
				return id
			}
		}
	}
	return id
}

type modelLimit struct {
	Context int `json:"context"`
	Output  int `json:"output"`
}

type modelSummary struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Reasoning bool       `json:"reasoning"`
	ToolCall  bool       `json:"tool_call"`
	Limit     modelLimit `json:"limit"`
	// ReleaseDate is the catalog's release_date (YYYY-MM-DD, may be empty);
	// used to auto-pick the newest model when connecting a provider.
	ReleaseDate string `json:"release_date"`
}

// modelsListLimit is the page size the picker asks models_list for. A
// provider's live catalog (an x-models-source plugin such as Opper publishes
// ~1,500 chat ids) does not fit the old 500-row page, and the picker asks for
// one page with no cursor: anything past the limit vanished silently. The
// models component accepts up to 5000, and still reports `truncated: true`
// when a reply cannot fit the bus payload.
const modelsListLimit = 5000

type modelsResponse struct {
	Models []modelSummary `json:"models"`
	// Count/Total/Truncated report whether this page holds the whole match:
	// Count is the rows returned, Total the rows matching the filter before
	// the limit, Truncated set when the reply was byte-trimmed.
	Count     int  `json:"count"`
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
}

// incomplete reports whether the page lost rows: either the server returned
// fewer than the total match, or it trimmed the reply to fit the wire.
func (r modelsResponse) incomplete() bool {
	return r.Truncated || (r.Total > 0 && r.Count > 0 && r.Count < r.Total)
}

type conversationState struct {
	ProviderOverride string
	ModelOverride    string
	ThinkingEffort   string
	// Approvals is the conversation's gate mode from its header ("auto", or
	// "" for ask). Read at attach so this TUI's answering matches core's mode
	// even when another client changed it since the last visit.
	Approvals    string
	Provider     string
	Model        string
	Context      int
	ContextUsed  int
	PromptTokens int
	Cwd          string
	// CwdPinned distinguishes a workspace the human chose (a client launch
	// directory, a /workspace repin) from the harness-root default a control
	// call recorded. Only the former is immutable; the latter can still be
	// pinned, which is why the UI shows the difference (/workspace).
	CwdPinned bool
	Isolation string
	// GrantedRoots are the extra roots a human granted on top of the
	// primary workspace. core keeps the authoritative copy in a `grantedroot`
	// store document and mirrors it into the conversation header (best-effort
	// — see core's updateConversationHeader), so the header is the cheap read
	// for display and the session status is the authoritative readback.
	GrantedRoots []string
	CachePrompt  int
	CacheRead    int
}

type bootstrapMsg struct {
	// Session is the conversation this snapshot was loaded for; a snapshot
	// arriving after a further session switch is dropped.
	Session          string
	Providers        providerListResponse
	ProviderStatus   providerStatusResponse
	CatalogProviders []catalogProvider
	Identity         harnessIdentity
	Self             selfIdentity
	// ToolTimeouts carries core's declared per-tool budgets (see
	// toolTimeoutTable): global, not per-session, like the slash registry.
	ToolTimeouts toolTimeoutTable
	Conversation conversationState
	// ConversationExists reports whether the conversation header is already
	// in the store; false means the first turn will create it (and may pin
	// the workspace — see model.sessionNeedsCreate).
	ConversationExists bool
	Runtime            runtimeResolution
	Warnings           []string
	// Slash is the merged slash-command registry (store checkpoint first,
	// catalog snapshot fallback); SlashErr reports a load failure. The
	// registry is global (not per-session), so these survive a stale
	// session drop and are applied regardless.
	SlashCommands []slashCommand
	SlashErr      error
}

type runtimeRefreshedMsg struct {
	// Session identifies the conversation whose model override fed the
	// runtime resolution; on mismatch only the global parts (providers,
	// status) are applied.
	Session    string
	Providers  providerListResponse
	Status     providerStatusResponse
	Runtime    runtimeResolution
	ListErr    error
	StatusErr  error
	ResolveErr error
}

type catalogProvidersMsg struct {
	Providers []catalogProvider
	Err       error
}

type modelsLoadedMsg struct {
	Catalog string
	Models  []modelSummary
	// Total is the number of models matching the picker's filter before the
	// page limit, and Truncated is true when the page lost rows (limit hit or
	// the reply was byte-trimmed). The picker shows a note instead of silently
	// presenting an incomplete list.
	Total     int
	Truncated bool
	Err       error
}

// modelCandidate is one model belonging to one configured provider. The
// provider tag is what lets the /model picker group, label and filter a
// cross-provider list — a bare modelSummary is scoped to a single catalog.
type modelCandidate struct {
	modelSummary
	Provider string // stored nickname, or the environment fallback's name
	Served   bool   // came from the provider's live /models probe (no catalog)
}

// allModelsMsg is the cross-provider model list for the /model picker. Key
// identifies the provider set it was built from, so a reply that lands after
// a provider add/remove is dropped instead of mislabeled.
type allModelsMsg struct {
	Key   string
	Items []modelCandidate
	Errs  []string
	// Truncated names the providers whose model page was incomplete (the
	// server reported fewer rows than the total, or byte-trimmed the reply).
	Truncated []string
}

type providerActionMsg struct {
	EmbeddingOnly bool
	Action        string
	Nickname      string
	// Detail carries action-specific context for the status label (e.g. the
	// new strip-prefix state for the "strip" action).
	Detail string
	Err    error
}

type modelActionMsg struct {
	// Session is the conversation the override was saved for; a completion
	// arriving after a session switch is dropped (its runtime snapshot and
	// rollback belong to the old conversation).
	Session  string
	Selected string
	Previous string
	// A cross-provider pick saves provider AND model in one session call;
	// ProviderChanged marks that the call carried a provider key, so an error
	// rolls the old pin back instead of clearing it, and a model-only save
	// leaves the provider pin alone.
	SelectedProvider string
	PreviousProvider string
	ProviderChanged  bool
	Runtime          runtimeResolution
	Warning          string
	Err              error
	// Deferred marks a selection accepted while a turn was running: the
	// running turn keeps its model, and the new one applies from the next
	// turn on (core's reply says appliesTo=next-turn).
	Deferred bool
}

// providerBusEventMsg signals a change on ev.provider.>; the client refreshes
// provider and runtime state in response. Changed marks the events that prove
// the active backend moved (ev.provider.switch with a different nickname): the
// conversation's model pin belongs to the provider it was chosen under, so it
// must be dropped then. Other provider events only refresh the views.
type providerBusEventMsg struct{ Changed bool }

type modelsCatalogUpdatedMsg struct{}

// compactResultMsg reports one manual /compact control call. Session guards
// against a stale result after a conversation switch; Err is a transport or
// decode failure, not a declined compaction (that is Compacted=false + Reason).
type compactResultMsg struct {
	Session    string
	Compacted  bool
	Reason     string
	Before     int
	After      int
	Generation int
	Err        error
}

func requestInto(comp *sdk.Component, component, tool string, args any, out any) error {
	return requestIntoTimeout(comp, component, tool, args, out, controlTimeout)
}

func requestIntoTimeout(comp *sdk.Component, component, tool string, args any, out any, timeout time.Duration) error {
	raw, err := comp.Request(component, tool, args, timeout)
	if err != nil {
		return fmt.Errorf("%s.%s: %w", component, tool, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode %s.%s: %w", component, tool, err)
	}
	return nil
}

func loadProviderList(comp *sdk.Component) (providerListResponse, error) {
	var response providerListResponse
	err := requestInto(comp, "provider", "provider_list", map[string]any{}, &response)
	return response, err
}

func loadProviderStatus(comp *sdk.Component) (providerStatusResponse, error) {
	var response providerStatusResponse
	err := requestInto(comp, "provider", "provider_status", map[string]any{}, &response)
	return response, err
}

// servedModelsMsg reports the live model ids a provider's own /models
// endpoint serves (via the provider component's provider_models tool). The
// connect/edit form uses it to auto-pick or repair the model field; the
// catalog prefill remains the fallback when the probe fails.
type servedModelsMsg struct {
	Models  []string
	Err     error
	editFor string // nickname when probed for the edit form; "" for connect
}

// loadServedModelsCmd probes the endpoint. For the connect form the
// baseUrl/apiKey are explicit (the key is not saved yet); for the edit form
// the stored credential is used by nickname.
func loadServedModelsCmd(comp *sdk.Component, nickname, baseURL, apiKey string) tea.Cmd {
	return func() tea.Msg {
		args := map[string]any{"refresh": true}
		if nickname != "" {
			args["nickname"] = nickname
		} else {
			args["baseUrl"] = baseURL
			if apiKey != "" {
				args["apiKey"] = apiKey
			}
		}
		var response struct {
			OK     bool `json:"ok"`
			Models []struct {
				ID string `json:"id"`
			} `json:"models"`
		}
		err := requestInto(comp, "provider", "provider_models", args, &response)
		if err != nil {
			return servedModelsMsg{Err: err, editFor: nickname}
		}
		ids := make([]string, 0, len(response.Models))
		for _, model := range response.Models {
			if model.ID != "" {
				ids = append(ids, model.ID)
			}
		}
		return servedModelsMsg{Models: ids, editFor: nickname}
	}
}

func resolveRuntime(comp *sdk.Component, providerOverride, modelOverride string) (runtimeResolution, error) {
	args := map[string]any{}
	if strings.TrimSpace(providerOverride) != "" {
		args["provider"] = strings.TrimSpace(providerOverride)
	}
	if strings.TrimSpace(modelOverride) != "" {
		args["model"] = strings.TrimSpace(modelOverride)
	}
	var response runtimeResolution
	err := requestInto(comp, "llm", "llm_resolve", args, &response)
	return response, err
}

func loadCatalogProviders(comp *sdk.Component) ([]catalogProvider, error) {
	var response catalogProvidersResponse
	if err := requestInto(comp, "models", "models_providers", map[string]any{}, &response); err != nil {
		return nil, err
	}
	return response.Providers, nil
}

func loadConversationState(comp *sdk.Component, session string) (conversationState, bool, error) {
	var response struct {
		OK    bool `json:"ok"`
		Value struct {
			ProviderOverride string   `json:"providerOverride"`
			ModelOverride    string   `json:"modelOverride"`
			ThinkingEffort   string   `json:"thinkingEffort"`
			Approvals        string   `json:"approvals"`
			Provider         string   `json:"provider"`
			Model            string   `json:"model"`
			Context          int      `json:"context"`
			ContextUsed      int      `json:"contextUsed"`
			PromptTokens     int      `json:"promptTokens"`
			Cwd              string   `json:"cwd"`
			CwdPinned        bool     `json:"cwdPinned"`
			Isolation        string   `json:"isolation"`
			GrantedRoots     []string `json:"grantedRoots"`
			CachePrompt      int      `json:"cachePrompt"`
			CacheRead        int      `json:"cacheRead"`
		} `json:"value"`
		Code string `json:"code"`
	}
	if err := requestInto(comp, "store", "get", map[string]any{
		"kind": "conversation", "id": session,
	}, &response); err != nil {
		return conversationState{}, false, err
	}
	if !response.OK {
		return conversationState{}, false, nil
	}
	return conversationState{
		ProviderOverride: response.Value.ProviderOverride,
		ModelOverride:    response.Value.ModelOverride,
		ThinkingEffort:   response.Value.ThinkingEffort,
		Approvals:        response.Value.Approvals,
		Provider:         response.Value.Provider, Model: response.Value.Model,
		Context: response.Value.Context, ContextUsed: response.Value.ContextUsed,
		PromptTokens: response.Value.PromptTokens,
		Cwd:          response.Value.Cwd,
		CwdPinned:    response.Value.CwdPinned,
		Isolation:    response.Value.Isolation,
		GrantedRoots: response.Value.GrantedRoots,
		CachePrompt:  response.Value.CachePrompt,
		CacheRead:    response.Value.CacheRead,
	}, true, nil
}

// sessionSummary is one conversation listed from the store for /session.
//
// Parent is the subagent lineage the agent component records (store kind
// sessionmeta): a non-empty parent means the conversation exists as a
// delegated child's own session. The browser hides those by default — a
// conversation that delegates accumulates dozens of them, and they are not
// what a human switches between. Closed marks a retired child (its records
// survive; only further continuation refuses).
type sessionSummary struct {
	ID        string
	Title     string
	CreatedAt float64
	Parent    string
	Closed    bool
	// Match is why a CONTENT search returned this conversation: the matched
	// text span, marked in [brackets] by the store. Empty when the match was
	// the title (or when no search ran), which is the common case — a title
	// match needs no explanation, a body match does.
	Match string
}

// subagent reports whether the conversation is a delegated child session.
func (s sessionSummary) subagent() bool { return s.Parent != "" }

// sessionListMsg carries the store's conversations for the /session selector.
type sessionListMsg struct {
	Sessions []sessionSummary
	Err      error
}

// storePageLimit is the store's per-call cap (its `limit` is clamped to this).
const storePageLimit = 1000

// storeMaxPages bounds a paged read so a huge kind cannot make the UI chatty:
// ten pages is 10k documents, far beyond what a session list needs.
const storeMaxPages = 10

// pageStoreList reads every document of one kind by following the store's
// nextAfter cursor, up to storeMaxPages. A single `list` answers with at most
// 100 documents in id order, so the browser used to see an arbitrary slice of
// the keyspace — with subagent sessions in it, the human's own conversations
// were often not in the window at all. Items stay raw so one helper serves
// every kind the browser reads.
func pageStoreList(comp *sdk.Component, kind string) ([]json.RawMessage, error) {
	var all []json.RawMessage
	after := ""
	for page := 0; page < storeMaxPages; page++ {
		var response struct {
			Items     []json.RawMessage `json:"items"`
			HasMore   bool              `json:"hasMore"`
			NextAfter string            `json:"nextAfter"`
		}
		args := map[string]any{"kind": kind, "limit": storePageLimit}
		if after != "" {
			args["after"] = after
		}
		if err := requestInto(comp, "store", "list", args, &response); err != nil {
			return nil, err
		}
		all = append(all, response.Items...)
		if !response.HasMore || response.NextAfter == "" {
			break
		}
		after = response.NextAfter
	}
	return all, nil
}

// conversationHeader is the stored conversation fields the browser reads.
type conversationHeader struct {
	Title     string  `json:"title"`
	CreatedAt float64 `json:"createdAt"`
}

// sessionRow is one stored conversation header.
type sessionRow struct {
	ID    string             `json:"id"`
	Value conversationHeader `json:"value"`
}

// toSessionRows decodes raw store items into conversation headers.
func toSessionRows(rows []json.RawMessage) []sessionRow {
	conversations := make([]sessionRow, 0, len(rows))
	for _, raw := range rows {
		var row sessionRow
		if json.Unmarshal(raw, &row) == nil {
			conversations = append(conversations, row)
		}
	}
	return conversations
}

// sessionMeta is the agent component's lineage record for a child session.
type sessionMeta struct {
	Parent string `json:"parent"`
	Closed bool   `json:"closed"`
}

// metaRow is one subagent-lineage record: the child session id plus the
// parent that spawned it.
type metaRow struct {
	ID    string      `json:"id"`
	Value sessionMeta `json:"value"`
}

// loadSessionLineage reads the agent component's child-session lineage
// records. Best-effort: on failure the browser still lists conversations,
// only without the subagent filter — degrading to the previous behavior
// instead of an empty browser.
func loadSessionLineage(comp *sdk.Component) []metaRow {
	raws, err := pageStoreList(comp, "sessionmeta")
	if err != nil {
		return nil
	}
	var metas []metaRow
	for _, raw := range raws {
		var meta metaRow
		if json.Unmarshal(raw, &meta) == nil {
			metas = append(metas, meta)
		}
	}
	return metas
}

// loadSessionList lists the store's conversations, newest first, each marked
// with its subagent lineage.
func loadSessionList(comp *sdk.Component) ([]sessionSummary, error) {
	rows, err := pageStoreList(comp, "conversation")
	if err != nil {
		return nil, err
	}
	return buildSessionSummaries(toSessionRows(rows), loadSessionLineage(comp)), nil
}

// pageStoreSearch reads one kind through the store's `search` tool
// (docs/WIRE.md "Store contract"), following nextAfter up to storeMaxPages —
// the same bounded paging pageStoreList does, just server-filtered.
func pageStoreSearch(comp *sdk.Component, kind, query string) ([]json.RawMessage, error) {
	var all []json.RawMessage
	after := ""
	for page := 0; page < storeMaxPages; page++ {
		var response struct {
			Items     []json.RawMessage `json:"items"`
			HasMore   bool              `json:"hasMore"`
			NextAfter string            `json:"nextAfter"`
		}
		args := map[string]any{"kind": kind, "query": query, "limit": storePageLimit}
		if after != "" {
			args["after"] = after
		}
		if err := requestInto(comp, "store", "search", args, &response); err != nil {
			return nil, err
		}
		all = append(all, response.Items...)
		if !response.HasMore || response.NextAfter == "" {
			break
		}
		after = response.NextAfter
	}
	return all, nil
}

// searchSessionList asks the STORE to filter conversations by text (id +
// title per the contract), newest first — the server-side half of the
// /session browser (issue #77), so the browser stops downloading the whole
// `conversation` kind to filter it locally. An error propagates: an older
// harness's store has no `search`, and the caller falls back to the loaded
// list plus the list's own fuzzy filter.
func searchSessionList(comp *sdk.Component, query string) ([]sessionSummary, error) {
	rows, err := pageStoreSearch(comp, "conversation", query)
	if err != nil {
		return nil, err
	}
	return buildSessionSummaries(toSessionRows(rows), loadSessionLineage(comp)), nil
}

// searchSessionContent finds conversations by the text INSIDE them, not just
// title/id — the half that was missing: the browser asked the store for
// `kind: conversation`, whose indexed fields are id + title only, so typing a
// phrase you remember the agent saying found nothing even though the store
// indexes message content and tool-call arguments (docs/WIRE.md, store
// `search`).
//
// Two queries, because the store searches one kind at a time and a kind has
// one index shape:
//
//  1. messages ranked (rank: true), which returns the sessions containing the
//     phrase most relevant first and carries a span-marked snippet per hit;
//  2. the conversation headers for those ids, for title/createdAt/lineage.
//
// The header lookup is a plain list, not a search: a conversation whose title
// does NOT match must still resolve, or a body match would vanish. It is
// bounded by contentHitLimit, and the ids are a set, so the cost is one page.
func searchSessionContent(comp *sdk.Component, query string) ([]sessionSummary, error) {
	raw, err := searchMessageHits(comp, query)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	// sessionId is the message id's prefix before the first separator; the
	// store's ids are "<conversationId>:<seq>".
	match := make(map[string]string, len(raw))
	order := make([]string, 0, len(raw))
	for _, msgRaw := range raw {
		var msg struct {
			ID      string `json:"id"`
			Snippet string `json:"snippet"`
		}
		if json.Unmarshal(msgRaw, &msg) != nil || msg.ID == "" {
			continue
		}
		id, ok := cutSessionID(msg.ID)
		if !ok {
			continue
		}
		if _, seen := match[id]; !seen {
			order = append(order, id)
			match[id] = msg.Snippet
		}
	}
	// Resolve ONLY the hit conversations by id. Reading the whole
	// `conversation` kind here was the version that shipped first and it was a
	// mistake: pageStoreList walks up to 10 pages of 1000, on every keystroke
	// behind the debounce. The store serializes all SQL through one connection
	// (sqlite MaxOpenConns(1)), so that walk queued ahead of every other
	// caller's 0.2ms `get` — including provider resolution on the critical
	// path of each turn. A window of 40 providers measured a 1221ms tail while
	// four searches ran. Bounded gets touch one row each and cannot.
	summaries := make([]sessionSummary, 0, len(order))
	for _, id := range order {
		var title string
		var createdAt float64
		var response struct {
			OK    bool `json:"ok"`
			Value struct {
				Title     string  `json:"title"`
				CreatedAt float64 `json:"createdAt"`
			} `json:"value"`
		}
		// A missing header is not a failure: report the id rather than
		// dropping a real content hit the user can still open.
		if err := requestInto(comp, "store", "get",
			map[string]any{"kind": "conversation", "id": id}, &response); err == nil &&
			response.OK {
			title = response.Value.Title
			createdAt = response.Value.CreatedAt
		}
		summaries = append(summaries, sessionSummary{
			ID: id, Title: title, CreatedAt: createdAt, Match: match[id],
		})
	}
	return summaries, nil
}

// searchMessageHits runs the ranked message search and returns the raw hits.
// Ranking (not id order) is what makes a content search useful: the most
// relevant session comes first, and the store already computes bm25.
func searchMessageHits(comp *sdk.Component, query string) ([]json.RawMessage, error) {
	var response struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := requestInto(comp, "store", "search",
		messageSearchArgs(query, contentHitLimit), &response); err != nil {
		return nil, err
	}
	return response.Items, nil
}

// cutSessionID turns a message id ("<conversationId>:<seq>") into the
// conversation id it belongs to. ok=false for anything that is not a message
// id, so a malformed hit is skipped rather than folded into a bogus session.
func cutSessionID(messageID string) (string, bool) {
	id, _, ok := strings.Cut(messageID, ":")
	if !ok || id == "" {
		return "", false
	}
	return id, true
}

// mergeSearchHits unions the title matches and the content matches, title
// hits FIRST (a title match is the strongest signal and must not be pushed
// below body matches by relevance ranking), de-duplicated by conversation id.
func mergeSearchHits(titles, content []sessionSummary) []sessionSummary {
	seen := make(map[string]bool, len(titles)+len(content))
	merged := make([]sessionSummary, 0, len(titles)+len(content))
	for _, s := range titles {
		seen[s.ID] = true
		merged = append(merged, s)
	}
	for _, s := range content {
		if seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		merged = append(merged, s)
	}
	return merged
}

// messageSearchArgs is the store request for the CONTENT half: ranked, with a
// snippet per hit. Ranked (not id order) is what makes a content search
// useful — the store already computes bm25.
func messageSearchArgs(query string, limit int) map[string]any {
	return map[string]any{"kind": "message", "query": query, "rank": true,
		"snippet": true, "limit": limit}
}

// contentHitLimit bounds the message hits a content search asks for. Each hit
// is one snippet, and a session appears once, so this is "how many sessions a
// text search may surface" — enough to be useful, small enough that the
// browser stays scrollable.
const contentHitLimit = 40

// sessionSearchDebounce bounds keystroke chatter to one store call: a
// search fires only after the filter box has been quiet this long.
const sessionSearchDebounce = 250 * time.Millisecond

// sessionSearchTickMsg is the debounce firing; sessionSearchMsg carries the
// store's answer. Gen ties both to the keystroke that asked, so a reply for
// a query the user has already left behind is dropped instead of shown.
type sessionSearchTickMsg struct {
	Gen   int
	Query string
}

type sessionSearchMsg struct {
	Gen      int
	Query    string
	Sessions []sessionSummary
	Err      error
	// PartialErr is set when the CONTENT half of the search failed while the
	// title half answered — a store without the message index, or a hiccup.
	// The results are still shown (they are real title matches) and the
	// browser says the search was partial, so an empty result is never
	// mistaken for "no conversation mentions this".
	PartialErr error
}

func sessionSearchDebounceCmd(gen int, query string) tea.Cmd {
	return tea.Tick(sessionSearchDebounce, func(time.Time) tea.Msg {
		return sessionSearchTickMsg{Gen: gen, Query: query}
	})
}

func sessionSearchCmd(comp *sdk.Component, gen int, query string) tea.Cmd {
	return func() tea.Msg {
		// Titles FIRST, then content: a title match is the strongest signal and
		// must not be pushed below body matches by relevance ranking (a
		// three-word title hit outranks nothing). The union is what makes this
		// "free text search in sessions" rather than "search the titles".
		sessions, err := searchSessionList(comp, query)
		if err != nil {
			return sessionSearchMsg{Gen: gen, Query: query, Err: err}
		}
		contentErr := error(nil)
		content, cerr := searchSessionContent(comp, query)
		if cerr != nil {
			// A store without the message index (or an older harness) still
			// answers the title half: degrade to that rather than failing the
			// whole search. Recorded so the browser can say the search was
			// partial instead of silently pretending it was complete.
			contentErr = cerr
		}
		return sessionSearchMsg{Gen: gen, Query: query,
			Sessions: mergeSearchHits(sessions, content),
			Err:      nil, PartialErr: contentErr}
	}
}

// buildSessionSummaries joins conversation headers with their lineage records
// and orders the result newest first. Pure, so the join (which decides what the
// browser hides) is testable without a bus.
func buildSessionSummaries(conversations []sessionRow, metas []metaRow) []sessionSummary {
	lineage := make(map[string]metaRow, len(metas))
	for _, meta := range metas {
		lineage[meta.ID] = meta
	}
	sessions := make([]sessionSummary, 0, len(conversations))
	for _, row := range conversations {
		sessions = append(sessions, sessionSummary{
			ID: row.ID, Title: row.Value.Title, CreatedAt: row.Value.CreatedAt,
			Parent: lineage[row.ID].Value.Parent, Closed: lineage[row.ID].Value.Closed,
		})
	}
	sort.SliceStable(sessions, func(i, j int) bool {
		return sessions[i].CreatedAt > sessions[j].CreatedAt
	})
	return sessions
}

func sessionListCmd(comp *sdk.Component) tea.Cmd {
	return func() tea.Msg {
		sessions, err := loadSessionList(comp)
		return sessionListMsg{Sessions: sessions, Err: err}
	}
}

// bootstrapBackendCmd loads the backend state the header and controls need.
// The independent lookups run concurrently; the conversation state and the
// runtime resolution are sequential because the resolution takes the
// persisted conversation model override as its argument.
// loadHarnessIdentity reads the owning harness's root + git revision from
// the catalog list response (core publishes them for exactly this purpose:
// showing users which clone a UI is attached to).
func loadHarnessIdentity(comp *sdk.Component) (harnessIdentity, error) {
	var identity harnessIdentity
	err := requestInto(comp, "core", "catalog", map[string]any{"op": "list"}, &identity)
	return identity, err
}

func bootstrapBackendCmd(comp *sdk.Component, session string) tea.Cmd {
	return func() tea.Msg {
		var msg bootstrapMsg
		var (
			providers  providerListResponse
			status     providerStatusResponse
			catalog    []catalogProvider
			slashCmds  []slashCommand
			identity   harnessIdentity
			self       selfIdentity
			timeouts   toolTimeoutTable
			listErr    error
			statusErr  error
			catalogErr error
			slashErr   error
			idErr      error
		)
		var wg sync.WaitGroup
		wg.Add(7)
		go func() { defer wg.Done(); providers, listErr = loadProviderList(comp) }()
		go func() { defer wg.Done(); status, statusErr = loadProviderStatus(comp) }()
		go func() { defer wg.Done(); catalog, catalogErr = loadCatalogProviders(comp) }()
		go func() { defer wg.Done(); slashCmds, slashErr = loadSlashTable(comp) }()
		go func() { defer wg.Done(); identity, idErr = loadHarnessIdentity(comp) }()
		// Declared per-tool budgets: best effort, so it is not in the warning
		// list — an older core simply does not publish them.
		go func() { defer wg.Done(); timeouts = loadToolTimeouts(comp) }()
		// Best effort and never fatal: the plugin lookup inside degrades to
		// version + binary path when plugins is not registered.
		go func() { defer wg.Done(); self = loadSelfIdentity(comp) }()
		wg.Wait()
		if listErr != nil {
			msg.Warnings = append(msg.Warnings, listErr.Error())
		} else {
			msg.Providers = providers
		}
		if statusErr != nil {
			msg.Warnings = append(msg.Warnings, statusErr.Error())
		} else {
			msg.ProviderStatus = status
		}
		if catalogErr != nil {
			msg.Warnings = append(msg.Warnings, catalogErr.Error())
		} else {
			msg.CatalogProviders = catalog
		}
		if idErr == nil {
			msg.Identity = identity
		}
		msg.Self = self
		msg.SlashCommands = slashCmds
		msg.SlashErr = slashErr
		msg.ToolTimeouts = timeouts
		conversation, exists, err := loadConversationState(comp, session)
		if err != nil {
			msg.Warnings = append(msg.Warnings, err.Error())
		} else {
			msg.Conversation = conversation
			msg.ConversationExists = exists
		}
		resolved, err := resolveRuntime(comp, conversation.ProviderOverride, conversation.ModelOverride)
		if err != nil {
			msg.Warnings = append(msg.Warnings, err.Error())
		} else {
			msg.Runtime = resolved
		}
		msg.Session = session
		return msg
	}
}

func refreshRuntimeCmd(comp *sdk.Component, session, providerOverride, modelOverride string) tea.Cmd {
	return func() tea.Msg {
		providers, listErr := loadProviderList(comp)
		status, statusErr := loadProviderStatus(comp)
		resolved, resolveErr := resolveRuntime(comp, providerOverride, modelOverride)
		return runtimeRefreshedMsg{
			Session:   session,
			Providers: providers, Status: status, Runtime: resolved,
			ListErr: listErr, StatusErr: statusErr, ResolveErr: resolveErr,
		}
	}
}

func loadCatalogProvidersCmd(comp *sdk.Component) tea.Cmd {
	return func() tea.Msg {
		providers, err := loadCatalogProviders(comp)
		return catalogProvidersMsg{Providers: providers, Err: err}
	}
}

func loadModelsCmd(comp *sdk.Component, catalog string) tea.Cmd {
	return func() tea.Msg {
		if catalog == "" {
			return modelsLoadedMsg{Catalog: catalog, Err: fmt.Errorf("active provider has no catalog id")}
		}
		var response modelsResponse
		err := requestInto(comp, "models", "models_list", map[string]any{
			"provider": catalog, "status": "active", "input": "text",
			"toolCall": true, "limit": modelsListLimit,
		}, &response)
		return modelsLoadedMsg{Catalog: catalog, Models: response.Models, Err: err,
			Total: response.Total, Truncated: response.incomplete()}
	}
}

// allModelsKey identifies the provider set a cross-provider model list was
// built from: every configured nickname with its catalog id, plus the
// environment fallback when active. A reply whose key no longer matches is
// stale (a provider was added/removed while it was in flight).
//
// epoch is the catalog refresh counter: a models refresh can change the
// offered models without changing the provider set, so it must break the key
// the same way a provider edit does.
func allModelsKey(providers []providerSummary, status providerStatusResponse, epoch int) string {
	var b strings.Builder
	seen := map[string]bool{}
	add := func(nick, catalog string) {
		if nick == "" || seen[nick] {
			return
		}
		seen[nick] = true
		b.WriteString(nick)
		b.WriteByte(0)
		b.WriteString(catalog)
		b.WriteByte(1)
	}
	for _, p := range providers {
		add(p.Nickname, p.Catalog)
	}
	if status.Source == "environment" {
		add(status.Provider.Nickname, status.Provider.Catalog)
	}
	fmt.Fprintf(&b, "epoch=%d", epoch)
	return b.String()
}

// loadAllModelsCmd fetches every configured provider's models in ONE command
// so the /model picker can list them together: catalog-backed providers
// through models_list (capabilities and limits included), and providers with
// no catalog entry through their own /models endpoint (ids only). Sequential
// on purpose — providers are few and each round trip is short, and one msg
// keeps the picker's spinner and ordering honest.
func loadAllModelsCmd(comp *sdk.Component, providers []providerSummary, status providerStatusResponse, epoch int) tea.Cmd {
	type target struct{ nick, catalog string }
	var targets []target
	seen := map[string]bool{}
	for _, p := range providers {
		if p.Nickname == "" || seen[p.Nickname] {
			continue
		}
		seen[p.Nickname] = true
		targets = append(targets, target{p.Nickname, p.Catalog})
	}
	if status.Source == "environment" && status.Provider.Nickname != "" &&
		!seen[status.Provider.Nickname] {
		targets = append(targets, target{status.Provider.Nickname, status.Provider.Catalog})
	}
	key := allModelsKey(providers, status, epoch)
	return func() tea.Msg {
		var items []modelCandidate
		var errs []string
		var truncated []string
		added := map[string]bool{}
		appendOne := func(provider string, summary modelSummary, served bool) {
			if summary.ID == "" {
				return
			}
			k := provider + "\x00" + summary.ID
			if added[k] {
				return
			}
			added[k] = true
			items = append(items, modelCandidate{
				modelSummary: summary, Provider: provider, Served: served,
			})
		}
		for _, t := range targets {
			if t.catalog != "" {
				var response modelsResponse
				if err := requestInto(comp, "models", "models_list", map[string]any{
					"provider": t.catalog, "status": "active", "input": "text",
					"toolCall": true, "limit": modelsListLimit,
				}, &response); err != nil {
					errs = append(errs, t.nick+": "+err.Error())
					continue
				}
				if response.incomplete() {
					truncated = append(truncated, t.nick)
				}
				for _, summary := range response.Models {
					appendOne(t.nick, summary, false)
				}
				continue
			}
			// No catalog id (a custom endpoint such as a self-hosted model):
			// ask the provider itself which ids it serves.
			var response struct {
				Models []struct {
					ID string `json:"id"`
				} `json:"models"`
			}
			if err := requestInto(comp, "provider", "provider_models", map[string]any{
				"nickname": t.nick, "refresh": true,
			}, &response); err != nil {
				errs = append(errs, t.nick+": "+err.Error())
				continue
			}
			for _, served := range response.Models {
				appendOne(t.nick, modelSummary{ID: served.ID}, true)
			}
		}
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].Provider != items[j].Provider {
				return items[i].Provider < items[j].Provider
			}
			return items[i].ID < items[j].ID
		})
		return allModelsMsg{Key: key, Items: items, Errs: errs, Truncated: truncated}
	}
}

// setConversationProviderModelCmd pins provider AND model in one session
// call. Core treats the presence of each key as set/clear, so a cross-provider
// model pick has to land atomically — two calls would leave a window where the
// new model pairs with the old provider (and a crash between them strands a
// half-changed conversation).
func setConversationProviderModelCmd(comp *sdk.Component, session, provider, selected,
	prevProvider, prevModel string) tea.Cmd {
	return func() tea.Msg {
		var response struct {
			OK             bool   `json:"ok"`
			Provider       string `json:"provider"`
			ProviderSource string `json:"providerSource"`
			Model          string `json:"model"`
			Catalog        string `json:"catalog"`
			Context        int    `json:"context"`
			ContextSource  string `json:"contextSource"`
			Warning        string `json:"warning"`
		}
		err := requestInto(comp, "core", "session", map[string]any{
			"sessionId": session, "provider": provider, "model": selected,
		}, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("provider/model selection failed")
		}
		return modelActionMsg{
			Session: session, Selected: selected, Previous: prevModel,
			SelectedProvider: provider, PreviousProvider: prevProvider,
			ProviderChanged: true,
			Runtime: runtimeResolution{
				OK: response.OK, Provider: response.Provider,
				ProviderSource: response.ProviderSource, Model: response.Model,
				Catalog: response.Catalog, Context: response.Context,
				ContextSource: response.ContextSource,
			},
			Warning: response.Warning,
			Err:     err,
		}
	}
}

// thinkingEffortMsg reports the result of persisting a per-conversation
// thinking-effort selection; like modelActionMsg, a completion for the old
// session is dropped.
type thinkingEffortMsg struct {
	Session string
	Effort  string
	Err     error
	// Deferred marks a change accepted while a turn was running: core applies
	// it from the next turn on (its reply says appliesTo=next-turn).
	Deferred bool
}

// setConversationThinkingCmd persists the conversation's thinking-effort
// selection through the session runner (model-only call: no inference).
//
// Applied mid-turn it is honoured, not refused: core serves the live controls
// from its mid-turn pump and reports appliesTo=next-turn, because a running
// turn cannot adopt a new effort (its request already carries the old one).
// The retry loop is the fallback for the controls core still refuses — and for
// an older harness that answers "busy" — so a change never silently fails
// against a turn that is about to finish anyway.
func setConversationThinkingCmd(comp *sdk.Component, session, effort string) tea.Cmd {
	return func() tea.Msg {
		var response struct {
			OK             bool   `json:"ok"`
			ThinkingEffort string `json:"thinkingEffort"`
			AppliesTo      string `json:"appliesTo"`
		}
		for attempt := 0; attempt < 20; attempt++ {
			err := requestInto(comp, "core", "session", map[string]any{
				"sessionId": session, "thinking": effort,
			}, &response)
			if err != nil && strings.Contains(err.Error(), "the conversation is mid-turn") {
				time.Sleep(100 * time.Millisecond) // done event precedes runner idle
				continue
			}
			if err == nil && !response.OK {
				err = fmt.Errorf("thinking effort selection failed")
			}
			return thinkingEffortMsg{Session: session, Effort: effort, Err: err,
				Deferred: response.AppliesTo == "next-turn"}
		}
		return thinkingEffortMsg{Session: session, Effort: effort, Err: errMidTurn}
	}
}

// setConversationApprovalsCmd persists this conversation's approval gate mode
// through the session runner (core's /approvals control: "auto" grants every
// x-harness.approval tool without asking any client, "ask" restores the gate,
// and an empty mode also clears to ask). Control call, no inference.
func setConversationApprovalsCmd(comp *sdk.Component, session, mode string) tea.Cmd {
	return func() tea.Msg {
		var response struct {
			OK        bool   `json:"ok"`
			Approvals string `json:"approvals"`
		}
		for attempt := 0; attempt < 20; attempt++ {
			err := requestInto(comp, "core", "session", map[string]any{
				"sessionId": session, "approvals": mode,
			}, &response)
			if err != nil && strings.Contains(err.Error(), "the conversation is mid-turn") {
				time.Sleep(100 * time.Millisecond) // done event precedes runner idle
				continue
			}
			if err == nil && !response.OK {
				err = fmt.Errorf("approval mode change failed")
			}
			if err != nil {
				return approvalsModeMsg{Session: session, Mode: mode, Err: err}
			}
			return approvalsModeMsg{Session: session, Mode: response.Approvals}
		}
		return approvalsModeMsg{Session: session, Mode: mode, Err: errMidTurn}
	}
}

func setConversationModelCmd(comp *sdk.Component, session, selected, previous string) tea.Cmd {
	return func() tea.Msg {
		var response struct {
			OK             bool   `json:"ok"`
			Provider       string `json:"provider"`
			ProviderSource string `json:"providerSource"`
			Model          string `json:"model"`
			Catalog        string `json:"catalog"`
			Context        int    `json:"context"`
			ContextSource  string `json:"contextSource"`
			Warning        string `json:"warning"`
			AppliesTo      string `json:"appliesTo"`
		}
		err := requestInto(comp, "core", "session", map[string]any{
			"sessionId": session,
			"model":     selected,
		}, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("model selection failed")
		}
		return modelActionMsg{
			Session:  session,
			Selected: selected, Previous: previous,
			Runtime: runtimeResolution{
				OK: response.OK, Provider: response.Provider,
				ProviderSource: response.ProviderSource, Model: response.Model,
				Catalog: response.Catalog, Context: response.Context,
				ContextSource: response.ContextSource,
			},
			Warning: response.Warning,
			Err:     err,
		}
	}
}

// compactConversationCmd runs the manual compaction control (/compact): core
// executes the replaceable-compactor rung on demand, with no LLM turn and no
// user message. It is a control call like the model save above, so the reply
// is decoded here rather than through requestInto (longer timeout).
func compactConversationCmd(comp *sdk.Component, session string) tea.Cmd {
	return func() tea.Msg {
		var response struct {
			OK         bool   `json:"ok"`
			Compacted  bool   `json:"compacted"`
			Reason     string `json:"reason"`
			Before     int    `json:"beforeTokens"`
			After      int    `json:"afterTokens"`
			Generation int    `json:"generation"`
		}
		raw, err := comp.Request("core", "session", map[string]any{
			"sessionId": session, "compact": true,
		}, compactTimeout)
		if err == nil {
			if uerr := json.Unmarshal(raw, &response); uerr != nil {
				err = fmt.Errorf("decode core.session: %w", uerr)
			} else if !response.OK {
				err = fmt.Errorf("compaction failed")
			}
		}
		return compactResultMsg{
			Session: session, Compacted: response.Compacted,
			Reason: response.Reason, Before: response.Before,
			After: response.After, Generation: response.Generation, Err: err,
		}
	}
}

func setConversationProviderCmd(comp *sdk.Component, session, provider string) tea.Cmd {
	return func() tea.Msg {
		var response struct {
			OK bool `json:"ok"`
		}
		err := requestInto(comp, "core", "session", map[string]any{
			"sessionId": session, "provider": provider,
		}, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("provider selection failed")
		}
		return providerActionMsg{Action: "switch", Nickname: provider, Err: err}
	}
}

// setProviderStripCmd toggles the active provider's stripModelPrefix option
// (gateways that route on the canonical id, e.g. devpass).
func setProviderStripCmd(comp *sdk.Component, nickname string, strip bool) tea.Cmd {
	return func() tea.Msg {
		var response okResponse
		err := requestInto(comp, "provider", "provider_update", map[string]any{
			"nickname": nickname, "stripPrefix": strip,
		}, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("provider update failed")
		}
		detail := "off"
		if strip {
			detail = "on"
		}
		return providerActionMsg{Action: "strip", Nickname: nickname, Detail: detail, Err: err}
	}
}

func useEnvironmentProviderCmd(comp *sdk.Component, session string) tea.Cmd {
	return func() tea.Msg {
		var response struct {
			OK bool `json:"ok"`
		}
		err := requestInto(comp, "core", "session", map[string]any{
			"sessionId": session, "provider": "",
		}, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("environment provider selection failed")
		}
		return providerActionMsg{Action: "environment", Nickname: "default", Err: err}
	}
}

type providerFormValues struct {
	EmbedModel   string
	EmbedBaseURL string
	Nickname     string
	APIKey       string
	BaseURL      string
	Catalog      string
	Model        string
	Context      int
}

func addProviderCmd(comp *sdk.Component, values providerFormValues) tea.Cmd {
	return func() tea.Msg {
		var response okResponse
		err := requestInto(comp, "provider", "provider_add", map[string]any{
			"nickname": values.Nickname, "apiKey": values.APIKey,
			"baseUrl": values.BaseURL, "catalog": values.Catalog,
			"model": values.Model, "context": values.Context, "active": values.Model != "",
			"embedModel": values.EmbedModel, "embedBaseUrl": values.EmbedBaseURL,
		}, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("provider add failed")
		}
		return providerActionMsg{Action: "add", Nickname: values.Nickname, EmbeddingOnly: values.Model == "" && values.EmbedModel != "", Err: err}
	}
}

// probeThenAddProviderCmd probes the endpoint's live model list with the
// not-yet-saved credentials and repairs the model id against it, then adds
// the provider. Probe failure (no /models route, bad gateway) falls through
// to the add unchanged.
func probeThenAddProviderCmd(comp *sdk.Component, values providerFormValues) tea.Cmd {
	return func() tea.Msg {
		if values.Model == "" && values.EmbedModel != "" {
			return addProviderCmd(comp, values)()
		}
		var probe struct {
			OK     bool `json:"ok"`
			Models []struct {
				ID string `json:"id"`
			} `json:"models"`
		}
		err := requestInto(comp, "provider", "provider_models", map[string]any{
			"baseUrl": values.BaseURL, "apiKey": values.APIKey, "refresh": true,
		}, &probe)
		if err == nil && probe.OK && len(probe.Models) > 0 {
			ids := make([]string, 0, len(probe.Models))
			for _, model := range probe.Models {
				if model.ID != "" {
					ids = append(ids, model.ID)
				}
			}
			if match := matchServedModel(ids, values.Model); match != "" {
				values.Model = match
			} else if pick := pickDefaultServedModel(ids); pick != "" && values.Model == "" {
				values.Model = pick
			}
		}
		return addProviderCmd(comp, values)()
	}
}

// updateProviderCmd edits an existing provider's non-secret settings, preserving
// its stored API key unless a replacement is supplied. Editing never changes
// which provider is currently active.
func updateProviderCmd(comp *sdk.Component, values providerFormValues) tea.Cmd {
	return func() tea.Msg {
		var response okResponse
		args := map[string]any{
			"nickname": values.Nickname,
			"baseUrl":  values.BaseURL,
			"catalog":  values.Catalog,
			"model":    values.Model, "context": values.Context,
			"embedModel": values.EmbedModel, "embedBaseUrl": values.EmbedBaseURL,
		}
		if values.APIKey != "" {
			args["apiKey"] = values.APIKey
		}
		err := requestInto(comp, "provider", "provider_update", args, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("provider update failed")
		}
		return providerActionMsg{Action: "update", Nickname: values.Nickname, Err: err}
	}
}

// removeProviderCmd deletes a configured provider from the store. If it was the
// active one, the backend falls back to another provider (or the environment).
func removeProviderCmd(comp *sdk.Component, nickname string) tea.Cmd {
	return func() tea.Msg {
		var response okResponse
		err := requestInto(comp, "provider", "provider_remove", map[string]any{"nickname": nickname}, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("provider remove failed")
		}
		return providerActionMsg{Action: "remove", Nickname: nickname, Err: err}
	}
}

// ---- MCP servers (components/mcp + one mcp-bridge per server) --------------

// mcpBridgeStatus is the live state a bridge reports through its hidden
// status tool (surfaced by mcp_servers as "bridge").
type mcpBridgeStatus struct {
	Connected bool    `json:"connected"`
	Tools     int     `json:"tools"`
	Drifted   bool    `json:"drifted"`
	LastError string  `json:"lastError"`
	StartedAt float64 `json:"startedAt"`
	LastUsed  float64 `json:"lastUsed"`
}

// mcpServerSummary mirrors one mcp_servers entry. Secrets are redacted
// server-side; only key names (envKeys/headerKeys) reach the UI.
type mcpServerSummary struct {
	Name            string           `json:"name"`
	Type            string           `json:"type"`
	Enabled         bool             `json:"enabled"`
	ToolCount       int              `json:"toolCount"`
	PromptCount     int              `json:"promptCount"`
	TimeoutMs       int              `json:"timeoutMs"`
	IdleMs          int              `json:"idleMs"`
	Effect          string           `json:"effect"`
	Concurrency     string           `json:"concurrency"`
	Approval        string           `json:"approval"`
	Expose          string           `json:"expose"`
	Command         string           `json:"command"`
	Args            []string         `json:"args"`
	URL             string           `json:"url"`
	EnvKeys         []string         `json:"envKeys"`
	HeaderKeys      []string         `json:"headerKeys"`
	Component       string           `json:"component"`
	Live            bool             `json:"live"`
	RegisteredTools []string         `json:"registeredTools"`
	Bridge          *mcpBridgeStatus `json:"bridge"`
	Error           string           `json:"error"`
}

type mcpServersResponse struct {
	Servers []mcpServerSummary `json:"servers"`
}

func loadMcpServers(comp *sdk.Component) (mcpServersResponse, error) {
	var response mcpServersResponse
	err := requestInto(comp, "mcp", "mcp_servers", map[string]any{}, &response)
	return response, err
}

// mcpServersMsg carries the configured MCP servers for the /mcp selector.
type mcpServersMsg struct {
	Servers []mcpServerSummary
	Err     error
}

func mcpServersCmd(comp *sdk.Component) tea.Cmd {
	return func() tea.Msg {
		response, err := loadMcpServers(comp)
		return mcpServersMsg{Servers: response.Servers, Err: err}
	}
}

// lspServerSummary is one configured language server as the lsp
// component's lsp_servers tool reports it. Source is "user" for entries in
// the editable registry file, "builtin" for shipped defaults (overridable
// by adding the same name).
type lspServerSummary struct {
	Name       string            `json:"name"`
	Command    []string          `json:"command"`
	Extensions map[string]string `json:"extensions"`
	Source     string            `json:"source"`
}

type lspServersResponse struct {
	Servers []lspServerSummary `json:"servers"`
	Path    string             `json:"path"`
}

func loadLspServers(comp *sdk.Component) (lspServersResponse, error) {
	var response lspServersResponse
	err := requestInto(comp, "lsp", "lsp_servers", map[string]any{}, &response)
	return response, err
}

// lspServersMsg carries the configured language servers for the /lsp
// selector.
type lspServersMsg struct {
	Servers []lspServerSummary
	Err     error
}

func lspServersCmd(comp *sdk.Component) tea.Cmd {
	return func() tea.Msg {
		response, err := loadLspServers(comp)
		return lspServersMsg{Servers: response.Servers, Err: err}
	}
}

// lspActionMsg reports a completed /lsp control action (add/remove); the
// transcript shows the label and the /lsp selector reloads.
type lspActionMsg struct {
	Action string
	Name   string
	Err    error
}

// lspFormValues is what the /lsp form submits. The command is split on
// whitespace (LSP server commands are simple argv); the language id for
// each extension is the extension minus its dot.
type lspFormValues struct {
	Name       string
	Command    string
	Extensions map[string]string
}

func lspSaveCmd(comp *sdk.Component, values lspFormValues) tea.Cmd {
	return func() tea.Msg {
		var cmdArgs []string
		for _, tok := range strings.Fields(values.Command) {
			cmdArgs = append(cmdArgs, tok)
		}
		_, err := comp.Request("lsp", "lsp_registry", map[string]any{
			"action":     "add",
			"name":       values.Name,
			"command":    cmdArgs,
			"extensions": values.Extensions,
		}, controlTimeout)
		if err != nil {
			err = fmt.Errorf("lsp.lsp_registry: %w", err)
		}
		return lspActionMsg{Action: "add", Name: values.Name, Err: err}
	}
}

func lspRemoveCmd(comp *sdk.Component, name string) tea.Cmd {
	return func() tea.Msg {
		_, err := comp.Request("lsp", "lsp_registry", map[string]any{
			"action": "remove", "name": name,
		}, controlTimeout)
		if err != nil {
			err = fmt.Errorf("lsp.lsp_registry: %w", err)
		}
		return lspActionMsg{Action: "remove", Name: name, Err: err}
	}
}

// toolProfileSummary is one stored tool profile as core's `profile` tool
// reports it for pickers: the selector list plus the resolved cost of the
// profile against the live catalog.
type toolProfileSummary struct {
	Name      string   `json:"name"`
	Tools     []string `json:"tools"`
	Note      string   `json:"note"`
	ToolCount int      `json:"toolCount"`
	EstTokens int      `json:"estTokens"`
	Missing   []string `json:"missing"`
}

type profilesResponse struct {
	Profiles []toolProfileSummary `json:"profiles"`
}

func (r *profilesResponse) UnmarshalJSON(data []byte) error {
	var wire struct {
		Toolsets []toolProfileSummary `json:"toolsets"`
		Profiles []toolProfileSummary `json:"profiles"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	r.Profiles = wire.Toolsets
	if r.Profiles == nil {
		r.Profiles = wire.Profiles
	}
	return nil
}

type profileDeletedMsg struct {
	name string
	err  error
}

// profilesMsg carries the stored tool profiles for the /profile picker.
type profilesMsg struct {
	Profiles []toolProfileSummary
	Err      error
}

func profilesCmd(comp *sdk.Component) tea.Cmd {
	return func() tea.Msg {
		var response profilesResponse
		err := requestInto(comp, "core", "toolset", map[string]any{"op": "list"}, &response)
		return profilesMsg{Profiles: response.Profiles, Err: err}
	}
}

func deleteProfileCmd(comp *sdk.Component, name string) tea.Cmd {
	return func() tea.Msg {
		var response okResponse
		err := requestInto(comp, "core", "toolset", map[string]any{
			"op": "delete", "name": name,
		}, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("profile delete failed")
		}
		return profileDeletedMsg{name: name, err: err}
	}
}

// mcpActionMsg reports a completed MCP control action (add/edit/remove/
// refresh/toggle); the transcript shows the label and the /mcp selector
// reloads.
type mcpActionMsg struct {
	Action  string
	Name    string
	Warning string // partial-failure notice from add/edit (store saved, bridge issue)
	Err     error
}

// mcpControlTimeout covers add/edit/refresh: validation connects to the
// server for real, and first runs of npx/uvx servers download packages.
const mcpControlTimeout = 120 * time.Second

// mcpFormValues is what the /mcp form submits. Empty strings mean "not
// provided"; on edit the manager merges provided fields and keeps the rest.
// Effect/concurrency/idleMs are always sent (prefilled on edit) so the form
// fully describes the server, matching the web UI's mcpForm.
type mcpFormValues struct {
	Name        string
	Type        string
	Command     string
	Args        []string
	URL         string
	EnvJSON     string // raw JSON object text; empty = keep on edit
	HeadersJSON string // raw JSON object text; empty = keep on edit
	Approval    string
	Expose      string
	Effect      string
	Concurrency string
	TimeoutMs   int
	IdleMs      int
}

func mcpAddCmd(comp *sdk.Component, values mcpFormValues) tea.Cmd {
	return func() tea.Msg {
		args := map[string]any{
			"name": values.Name, "type": values.Type,
			"approval": values.Approval, "expose": values.Expose,
			"effect": values.Effect, "concurrency": values.Concurrency,
			"timeoutMs": values.TimeoutMs, "idleMs": values.IdleMs,
		}
		if values.Type == "stdio" {
			args["command"] = values.Command
			args["args"] = values.Args
		} else {
			args["url"] = values.URL
		}
		if values.EnvJSON != "" {
			var env map[string]any
			if err := json.Unmarshal([]byte(values.EnvJSON), &env); err == nil {
				args["env"] = env
			}
		}
		if values.HeadersJSON != "" {
			var headers map[string]string
			if err := json.Unmarshal([]byte(values.HeadersJSON), &headers); err == nil {
				args["headers"] = headers
			}
		}
		var response okResponse
		err := requestInto(comp, "mcp", "mcp_add", args, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("mcp add failed")
		}
		return mcpActionMsg{Action: "add", Name: values.Name, Warning: response.Warning, Err: err}
	}
}

func mcpEditCmd(comp *sdk.Component, values mcpFormValues) tea.Cmd {
	return func() tea.Msg {
		args := map[string]any{
			"name": values.Name, "type": values.Type,
			"approval": values.Approval, "expose": values.Expose,
			"effect": values.Effect, "concurrency": values.Concurrency,
			"timeoutMs": values.TimeoutMs, "idleMs": values.IdleMs,
		}
		if values.Type == "stdio" {
			args["command"] = values.Command
			args["args"] = values.Args
		} else {
			args["url"] = values.URL
		}
		if values.EnvJSON != "" {
			var env map[string]any
			if err := json.Unmarshal([]byte(values.EnvJSON), &env); err == nil {
				args["env"] = env
			}
		}
		if values.HeadersJSON != "" {
			var headers map[string]string
			if err := json.Unmarshal([]byte(values.HeadersJSON), &headers); err == nil {
				args["headers"] = headers
			}
		}
		var response okResponse
		err := requestInto(comp, "mcp", "mcp_edit", args, &response)
		if err == nil && !response.OK {
			err = fmt.Errorf("mcp edit failed")
		}
		return mcpActionMsg{Action: "edit", Name: values.Name, Warning: response.Warning, Err: err}
	}
}

func mcpRemoveCmd(comp *sdk.Component, name string) tea.Cmd {
	return func() tea.Msg {
		var response okResponse
		err := requestInto(comp, "mcp", "mcp_remove", map[string]any{"name": name}, mcpControlTimeout)
		if err == nil && !response.OK {
			err = fmt.Errorf("mcp remove failed")
		}
		return mcpActionMsg{Action: "remove", Name: name, Err: err}
	}
}

func mcpRefreshCmd(comp *sdk.Component, name string) tea.Cmd {
	return func() tea.Msg {
		var response okResponse
		err := requestInto(comp, "mcp", "mcp_refresh", map[string]any{"name": name}, mcpControlTimeout)
		if err == nil && !response.OK {
			err = fmt.Errorf("mcp refresh failed")
		}
		return mcpActionMsg{Action: "refresh", Name: name, Err: err}
	}
}

// mcpToggleCmd enables or disables a server (mcp_edit {enabled}); disabled
// servers keep their config but stop (or never start) their bridge.
func mcpToggleCmd(comp *sdk.Component, name string, enabled bool) tea.Cmd {
	return func() tea.Msg {
		var response okResponse
		err := requestInto(comp, "mcp", "mcp_edit", map[string]any{
			"name": name, "enabled": enabled,
		}, mcpControlTimeout)
		if err == nil && !response.OK {
			err = fmt.Errorf("mcp edit failed")
		}
		action := "off"
		if enabled {
			action = "on"
		}
		return mcpActionMsg{Action: action, Name: name, Err: err}
	}
}

// ---- registry browse (/mcp search) -----------------------------------------

// mcpRegistryEntry mirrors one mcp_search result: the official registry
// narrowed to what mcp_add can consume. Browsing is read-only — installing
// still goes through the add form and its validation + approval gate.
type mcpRegistryEntry struct {
	Name           string   `json:"name"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Version        string   `json:"version"`
	Transport      string   `json:"transport"`
	Command        string   `json:"command"`
	Args           []string `json:"args"`
	URL            string   `json:"url"`
	Requirements   []string `json:"requirements"`
	Installable    bool     `json:"installable"`
	NotInstallable string   `json:"notInstallableReason"`
}

type mcpSearchMsg struct {
	Query   string
	Entries []mcpRegistryEntry
	Err     error
}

func mcpSearchCmd(comp *sdk.Component, query string) tea.Cmd {
	return func() tea.Msg {
		var response struct {
			Entries []mcpRegistryEntry `json:"entries"`
		}
		err := requestInto(comp, "mcp", "mcp_search", map[string]any{"query": query}, &response)
		return mcpSearchMsg{Query: query, Entries: response.Entries, Err: err}
	}
}

// suggestedServerName derives an mcp_add name from a registry entry id
// ("io.github.user/server-name" → "server-name"), sanitized to the
// manager's alphabet (lowercase, digits, hyphen; ≤32 chars). Empty when
// nothing usable survives — the user then types a name themselves.
func suggestedServerName(entry mcpRegistryEntry) string {
	candidate := entry.Name
	if i := strings.LastIndexByte(candidate, '/'); i >= 0 {
		candidate = candidate[i+1:]
	}
	candidate = strings.ToLower(strings.TrimSpace(candidate))
	var b strings.Builder
	for _, r := range candidate {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.' || r == ' ':
			// separators collapse to a single hyphen
			if !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 32 {
		out = strings.Trim(out[:32], "-")
	}
	// must start with a letter per the manager's name rule
	if out == "" || out[0] < 'a' || out[0] > 'z' {
		return ""
	}
	return out
}

// mcpEditReadyMsg carries the stored server snapshot for /mcp edit <name>;
// the handler opens the pre-filled form.
type mcpEditReadyMsg struct {
	Server *mcpServerSummary
	Err    error
}

func loadMcpEditCmd(comp *sdk.Component, name string) tea.Cmd {
	return func() tea.Msg {
		response, err := loadMcpServers(comp)
		if err != nil {
			return mcpEditReadyMsg{Err: err}
		}
		for i := range response.Servers {
			if response.Servers[i].Name == name {
				return mcpEditReadyMsg{Server: &response.Servers[i]}
			}
		}
		return mcpEditReadyMsg{Err: fmt.Errorf("mcp server %q is not configured", name)}
	}
}
