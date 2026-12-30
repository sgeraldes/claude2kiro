package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/models"
)

// This is an observed Kiro catalog fixture, not a fabricated model family.
// It covers the Desktop configuration and the proxy's backend resolution together.
func TestDesktopObservedCatalogConformance(t *testing.T) {
	data, err := os.ReadFile("testdata/desktop_kiro_catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var catalog []models.KiroModel
	if err := json.Unmarshal(data, &catalog); err != nil {
		t.Fatal(err)
	}
	withStubCatalog(t, catalog)
	routes := desktopModels(catalog).Data
	entries := desktopInferenceEntries(routes)
	if len(routes) != 26 || len(entries) != 26 {
		t.Fatalf("incomplete observed catalog: %d/%d", len(routes), len(entries))
	}
	for i, model := range catalog {
		t.Run(model.ModelID, func(t *testing.T) {
			row, entry := routes[i], entries[i]
			if row.KiroModelID != model.ModelID || row.DisplayName != model.ModelName || !strings.HasSuffix(entry["labelOverride"].(string), " · "+model.ModelID) {
				t.Fatal("backend identity changed")
			}
			if got := getKiroModelID(model.ModelID); got != model.ModelID {
				t.Fatalf("backend resolved to %q", got)
			}
			if strings.HasPrefix(model.ModelID, "claude-") && model.TokenLimits.MaxInputTokens >= 1_000_000 {
				if got := getKiroModelID(model.ModelID + "[1m]"); got != model.ModelID {
					t.Fatalf("context route resolved to %q", got)
				}
			}
			for _, effort := range model.EffortLevels() {
				if got := resolveNativeEffort(model.ModelID, AnthropicRequest{OutputConfig: &AnthropicOutputConfig{Effort: effort}}); got != effort {
					t.Fatalf("effort %q became %q", effort, got)
				}
			}
			if len(model.EffortLevels()) == 0 {
				for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
					if got := resolveNativeEffort(model.ModelID, AnthropicRequest{OutputConfig: &AnthropicOutputConfig{Effort: effort}}); got != "" {
						t.Fatalf("invented effort %q", got)
					}
				}
			}
			if got := resolveNativeEffort(model.ModelID, AnthropicRequest{OutputConfig: &AnthropicOutputConfig{Effort: "ultracode"}}); got != "" {
				t.Fatalf("workflow was treated as native effort %q", got)
			}
		})
	}
}

func TestDesktopInferenceEntriesPreserveIdentityAndCapabilities(t *testing.T) {
	rows := []desktopModel{
		{ID: "claude-kiro-123", KiroModelID: "gpt-6.2-astra", DisplayName: "GPT 6.2 Astra", MaxInputTokens: 986000},
		{ID: "claude-opus-4.6", KiroModelID: "claude-opus-4.6", DisplayName: "Claude Opus 4.6", MaxInputTokens: 1000000, EffortLevels: []string{"low", "medium", "high", "max"}},
	}
	got := desktopInferenceEntries(rows)
	if got[0]["name"] != rows[0].ID || got[0]["labelOverride"] != "GPT 6.2 Astra · gpt-6.2-astra" {
		t.Fatal("model route and displayed backend identity diverged")
	}
	if got[0]["supports1m"] != false || got[0]["prefer1m"] != nil || got[0]["maxEffort"] != nil || got[0]["behavesAs"] != nil {
		t.Fatal("invented context, effort or Claude behavior for opaque model")
	}
	if got[1]["supports1m"] != true || got[1]["prefer1m"] != true || got[1]["maxEffort"] != "max" || got[1]["behavesAs"] != "claude-opus-4-6" {
		t.Fatal("declared Claude capabilities were lost")
	}
}

func TestDesktopGatewayURLIsIdempotent(t *testing.T) {
	for _, base := range []string{"http://localhost:18080", "http://localhost:18080/", "http://localhost:18080/desktop/"} {
		if got := desktopGatewayURL(base); got != "http://localhost:18080/desktop" {
			t.Fatalf("gateway %q: %q", base, got)
		}
	}
}
