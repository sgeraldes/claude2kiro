package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/models"
)

func desktopTestCatalog() []models.KiroModel {
	list := []models.KiroModel{
		{ModelID: "auto", ModelName: "Auto"},
		{ModelID: "gpt-6.2-astra", ModelName: "GPT 6.2 Astra", RequestFields: &models.RequestFieldsSchema{}},
		{ModelID: "claude-opus-5", ModelName: "Claude Opus 5"},
	}
	list[0].TokenLimits.MaxInputTokens = 1_000_000
	list[1].TokenLimits.MaxInputTokens = 986_000
	list[1].TokenLimits.MaxOutputTokens = 32_000
	list[1].RequestFields.Properties.OutputConfig.Properties.Effort.Enum = []string{"medium", "high", "xhigh"}
	return list
}

func TestDesktopModelDiscovery(t *testing.T) {
	catalog := desktopTestCatalog()
	handler := desktopModelHandler(http.NotFoundHandler(), func() []models.KiroModel { return catalog })
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/desktop/v1/models?limit=1000", nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("discovery returned %d: %s", resp.Code, resp.Body)
	}
	var list desktopModelList
	if err := json.Unmarshal(resp.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != len(catalog) || list.HasMore || list.FirstID == nil || list.LastID == nil {
		t.Fatalf("invalid discovery envelope: %+v", list)
	}
	if *list.FirstID != list.Data[0].ID || *list.LastID != list.Data[len(list.Data)-1].ID {
		t.Fatalf("cursors do not match the listed IDs: %+v", list)
	}
	for i, row := range list.Data {
		want := catalog[i]
		if row.Type != "model" || row.KiroModelID != want.ModelID || row.DisplayName != want.ModelName ||
			row.MaxInputTokens != want.TokenLimits.MaxInputTokens || row.MaxTokens != want.TokenLimits.MaxOutputTokens {
			t.Errorf("catalog details changed: %+v", row)
		}
		if want.ModelID == "claude-opus-5" {
			if row.ID != want.ModelID || row.FamilyTier != "" {
				t.Errorf("Claude ID or family changed: %+v", row)
			}
		} else if !strings.HasPrefix(row.ID, desktopModelPrefix) || strings.Contains(row.ID, want.ModelID) || row.FamilyTier != "" {
			t.Errorf("missing opaque alias or invented family: %+v", row)
		}
		if !reflect.DeepEqual(row.EffortLevels, append([]string{}, want.EffortLevels()...)) || !strings.Contains(row.Description, want.ModelID) {
			t.Errorf("discovery did not report the real backend ID or effort enum: %+v", row)
		}
	}
	if !strings.Contains(list.Data[1].Description, "medium, high, xhigh") || !strings.Contains(list.Data[0].Description, "Effort: none") {
		t.Fatal("description omitted available effort levels")
	}

	// Simulate an exact alias colliding with a real Claude ID. The latter keeps
	// its ID, and the resulting alias stays stable when discovery is reordered.
	reservedID := list.Data[1].ID
	reserved := models.KiroModel{ModelID: reservedID, ModelName: "Existing Claude model"}
	withCollision := desktopModels([]models.KiroModel{catalog[1], reserved}).Data
	reordered := desktopModels([]models.KiroModel{reserved, catalog[1]}).Data
	if withCollision[1].ID != reservedID || withCollision[0].ID == reservedID || withCollision[0].ID != reordered[1].ID {
		t.Fatalf("alias collision resolution depends on discovery order: %+v / %+v", withCollision, reordered)
	}
}

func TestDesktopModelForwarding(t *testing.T) {
	catalog := desktopTestCatalog()
	discovery := desktopModels(catalog).Data
	for _, tt := range []struct {
		name   string
		path   string
		id     string
		kiro   string
		status int
	}{
		{"messages", "/v1/messages", discovery[1].ID, "gpt-6.2-astra", http.StatusOK},
		{"count_tokens", countTokensPath, discovery[1].ID, "gpt-6.2-astra", http.StatusOK},
		{"1M alias", countTokensPath, discovery[0].ID + "[1M]", "auto", http.StatusOK},
		{"ineligible 1M alias", countTokensPath, discovery[1].ID + "[1m]", "", http.StatusBadRequest},
		{"unknown alias", "/v1/messages", desktopModelPrefix + "ffffffffffffffff", "", http.StatusBadRequest},
		{"exact Claude ID", "/v1/messages", discovery[2].ID, "claude-opus-5", http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const format = "{\n  \"extension\":{\"model\":\"%s\",\"integer\":9007199254740993},\n  \"\\u006dodel\" : \"%s\", \"output_config\":{\"effort\":\"high\"}, \"stream\":true\n}\n"
			body := strings.Replace(format, "%s", tt.id, 2)
			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				if r.URL.Path != tt.path || r.URL.RawQuery != "beta=true" || r.Header.Get("Anthropic-Beta") != "example" {
					t.Errorf("forwarded request target or headers changed: %s %v", r.URL, r.Header)
				}
				actual, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				want := strings.Replace(strings.Replace(format, "%s", tt.id, 1), "%s", tt.kiro, 1)
				if string(actual) != want || r.ContentLength != int64(len(want)) {
					t.Errorf("forwarded request changed beyond the selected model: %q (length %d), want %q", actual, r.ContentLength, want)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: test\n\n")
				w.(http.Flusher).Flush()
			})
			handler := desktopModelHandler(next, func() []models.KiroModel { return catalog })
			req := httptest.NewRequest(http.MethodPost, "/desktop"+tt.path+"?beta=true", strings.NewReader(body))
			req.Header.Set("Anthropic-Beta", "example")
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, req)
			if resp.Code != tt.status || called != (tt.status == http.StatusOK) {
				t.Fatalf("got %d, forwarded=%t: %s", resp.Code, called, resp.Body)
			}
			if tt.status != http.StatusOK {
				if !strings.Contains(resp.Body.String(), "invalid_request_error") || !strings.Contains(resp.Body.String(), tt.id) {
					t.Errorf("model error does not identify rejected alias: %s", resp.Body)
				}
				return
			}
			if resp.Body.String() != "data: test\n\n" || !resp.Flushed || resp.Header().Get("Content-Type") != "text/event-stream" {
				t.Errorf("downstream response did not reach the client unchanged: %s", resp.Body)
			}
			if tt.id != tt.kiro && resp.Header().Get("X-Claude2Kiro-Model-ID") != tt.kiro {
				t.Errorf("response did not identify the translated Kiro ID: %v", resp.Header())
			}
		})
	}
}
