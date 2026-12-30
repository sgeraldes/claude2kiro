package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/models"
)

func TestDesktopIdentityFixesSystemChannelsOnly(t *testing.T) {
	for _, id := range []string{"amazon-ergo", "qwen3-coder-next", "auto"} {
		model := models.KiroModel{ModelID: id, ModelName: id}
		model.TokenLimits.MaxInputTokens = 1_000_000
		list := []models.KiroModel{model}
		route := desktopModels(list).Data[0].ID + "[1m]"
		statement := "You are powered by the model " + route + "."
		input := map[string]any{
			"model":  route,
			"system": []any{map[string]any{"type": "text", "text": statement, "cache_control": map[string]any{"type": "ephemeral"}}},
			"messages": []any{
				map[string]any{"role": "system", "content": "Other host instructions.\n\n" + statement},
				map[string]any{"role": "user", "content": statement},
				map[string]any{"role": "assistant", "content": statement},
			},
			"stream": true,
		}
		encoded, _ := json.Marshal(input)
		var received map[string]json.RawMessage
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if int64(len(body)) != r.ContentLength {
				t.Fatal("stale content length")
			}
			if err := json.Unmarshal(body, &received); err != nil {
				t.Fatal(err)
			}
			var downstream string
			_ = json.Unmarshal(received["model"], &downstream)
			if downstream != id {
				t.Fatalf("route reached %q", downstream)
			}
		})
		handler := desktopModelHandler(next, func() []models.KiroModel { return list })
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/desktop/v1/messages", strings.NewReader(string(encoded))))
		if rr.Code != http.StatusOK {
			t.Fatalf("rewrite returned %d: %s", rr.Code, rr.Body.String())
		}
		if strings.Contains(string(received["system"]), route) || !strings.Contains(string(received["system"]), id) {
			t.Fatal("system identity still leaks transport route")
		}
		if !strings.Contains(string(received["system"]), "cache_control") {
			t.Fatal("cache metadata lost")
		}
		var msgs []struct {
			Role    string
			Content string
		}
		if err := json.Unmarshal(received["messages"], &msgs); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(msgs[0].Content, route) || !strings.Contains(msgs[0].Content, "Other host instructions.") {
			t.Fatal("host system content incorrect")
		}
		if msgs[1].Content != statement || msgs[2].Content != statement {
			t.Fatal("conversation history was rewritten")
		}
		if id == "auto" && !strings.Contains(msgs[0].Content, "does not provide its identity") {
			t.Fatal("Auto invented an underlying model")
		}
	}
}

func TestDesktopIdentityPreservesOrdinarySystemText(t *testing.T) {
	model := models.KiroModel{ModelID: "amazon-ergo", ModelName: "Amazon Ergo"}
	input := []byte(`{ "model": "claude-kiro-example", "system":"Explain the route claude-kiro-example literally", "messages":[] }`)
	output, changed, err := rewriteDesktopIdentity(input, "claude-kiro-example", model)
	if err != nil || changed || string(input) != string(output) {
		t.Fatal("changed content beyond generated identity sentence")
	}
}
