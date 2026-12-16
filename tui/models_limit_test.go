package main

import (
	"strings"
	"testing"
)

// A provider's live catalog (an x-models-source plugin such as Opper publishes
// ~1,500 chat ids) does not fit the old 500-row models_list page and the
// picker asked for exactly 500 with no cursor, so every id sorted after the
// 500th (e.g. mistral-large-4) vanished with no hint. The picker now asks for
// the harness's raised page size and surfaces an incomplete page.
func TestModelsListLimitCoversALiveCatalog(t *testing.T) {
	if modelsListLimit < 1500 {
		t.Fatalf("modelsListLimit = %d, too small for a live catalog", modelsListLimit)
	}
	// The picker's request is the harness's models_list limit argument; both
	// sites (active-provider and cross-provider) must carry it.
	if modelsListLimit > 5000 {
		t.Fatalf("modelsListLimit = %d exceeds the harness ceiling (5000)", modelsListLimit)
	}
}

func TestModelsResponseIncomplete(t *testing.T) {
	full := modelsResponse{Count: 10, Total: 10}
	if full.incomplete() {
		t.Fatal("a full page reported incomplete")
	}
	limited := modelsResponse{Count: 10, Total: 25}
	if !limited.incomplete() {
		t.Fatal("fewer rows than total must be reported incomplete")
	}
	trimmed := modelsResponse{Count: 10, Total: 10, Truncated: true}
	if !trimmed.incomplete() {
		t.Fatal("a byte-trimmed reply must be reported incomplete")
	}
	// An older models component may omit count/total: absence is not a claim.
	legacy := modelsResponse{}
	if legacy.incomplete() {
		t.Fatal("a reply without count/total must not read as incomplete")
	}
}

func TestTruncatedModelListShowsNote(t *testing.T) {
	m := newTestModel()
	m.width = 100
	m.height = 40
	updated, _ := m.Update(modelsLoadedMsg{
		Catalog:   "opper",
		Models:    []modelSummary{{ID: "a"}},
		Total:     1478,
		Truncated: true,
	})
	m = updated.(model)
	if !strings.Contains(m.contextNote, "truncated") {
		t.Fatalf("truncated model page left no note: %q", m.contextNote)
	}
	// Cross-provider list truncation names the provider.
	providers := []providerSummary{{Nickname: "opper", Catalog: "opper"}}
	status := providerStatusResponse{Source: "store"}
	m2 := newModelPicker(providers, status, crossProviderCandidates())
	key := allModelsKey(m2.providers, m2.providerStatus, m2.modelsCatalogEpoch)
	updated2, _ := m2.Update(allModelsMsg{
		Key: key, Items: crossProviderCandidates(), Truncated: []string{"opper"},
	})
	m2 = updated2.(model)
	if !strings.Contains(m2.contextNote, "opper") {
		t.Fatalf("truncation note did not name the provider: %q", m2.contextNote)
	}
}
