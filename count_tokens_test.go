package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// countTokens sends one request to the real mux in front of a backend that
// must receive nothing.
func countTokens(t *testing.T, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	var hits int32
	streamTestSetup(t, func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&hits, 1) })
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, "/v1/messages/count_tokens?beta=true", strings.NewReader(body))
	buildServerMux(logger.NewLogger(10)).ServeHTTP(rec, req)
	if n := atomic.LoadInt32(&hits); n != 0 {
		t.Errorf("the backend received %d requests, want none", n)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	return rec
}

func TestCountTokensEstimatesFromTheBody(t *testing.T) {
	for name, body := range map[string]string{
		"messages only":           `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hello there"}]}`,
		"system as a string":      `{"model":"claude-sonnet-4-5","system":"be brief","messages":[{"role":"user","content":"hi"}]}`,
		"tools and content parts": `{"model":"claude-sonnet-4-5","tools":[{"name":"Read","input_schema":{}}],"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := countTokens(t, http.MethodPost, body)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
			}
			var got map[string]int
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode %q: %v", rec.Body.String(), err)
			}
			if len(got) != 1 || got["input_tokens"] != len(body)/4 {
				t.Fatalf("answer = %v, want only input_tokens %d", got, len(body)/4)
			}
		})
	}
}

func TestCountTokensErrors(t *testing.T) {
	const valid = `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	for _, tc := range []struct {
		name, method, body string
		status             int
		message            string
	}{
		{"not a POST", http.MethodGet, valid, http.StatusMethodNotAllowed, "POST"},
		{"broken JSON", http.MethodPost, `{"model":`, http.StatusBadRequest, "parse"},
		{"no model", http.MethodPost, `{"messages":[{"role":"user","content":"hi"}]}`, http.StatusBadRequest, "model"},
		{"no messages", http.MethodPost, `{"model":"m"}`, http.StatusBadRequest, "messages"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := countTokens(t, tc.method, tc.body)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			var got struct {
				Type  string `json:"type"`
				Error struct {
					Type    string `json:"type"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode %q: %v", rec.Body.String(), err)
			}
			if got.Type != "error" || got.Error.Type != "invalid_request_error" || !strings.Contains(got.Error.Message, tc.message) {
				t.Fatalf("envelope = %+v, want an invalid_request_error about %q", got, tc.message)
			}
		})
	}
}
