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

// Deferred tools never reach Kiro, so they do not count until they are loaded.
func TestCountTokensLeavesOutDeferredTools(t *testing.T) {
	read, hidden := toolJSON("Read", false), toolJSON("Hidden", true)
	loaded, also := toolJSON("Loaded", true), toolJSON("Also", true)
	body := func(messages string, tools ...string) string {
		return `{"model":"claude-sonnet-4-5","tools":[` + strings.Join(tools, ",") + `],"messages":` + messages + `}`
	}
	for _, tc := range []struct {
		name          string
		on            bool
		body, counted string
	}{
		{"switch on", true, body(noToolsUsed, hidden, read, loaded), body(noToolsUsed, read)},
		{"switch on, loaded by a reference", true, body(loadedNow, hidden, read, loaded, also), body(loadedNow, read, loaded, also)},
		{"switch off", false, body(noToolsUsed, hidden, read, loaded), body(noToolsUsed, hidden, read, loaded)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withToolSearch(t, tc.on)
			rec := httptest.NewRecorder()
			handleCountTokens(rec, httptest.NewRequest(http.MethodPost, countTokensPath, strings.NewReader(tc.body)), logger.NewLogger(10))
			var got map[string]int
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode %q: %v", rec.Body.String(), err)
			}
			if want := len(tc.counted) / 4; got["input_tokens"] != want {
				t.Fatalf("input_tokens = %d, want %d", got["input_tokens"], want)
			}
		})
	}
}

// A count shows in the dashboard as a request and its response. A nil logger,
// which the other handlers accept, does not panic.
func TestCountTokensIsLogged(t *testing.T) {
	withToolSearch(t, true)
	const body = `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hello there"}]}`
	lg := logger.NewLogger(10)
	for _, l := range []*logger.Logger{lg, nil} {
		for _, b := range []string{body, `{"model":`} {
			handleCountTokens(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, countTokensPath, strings.NewReader(b)), l)
		}
	}
	var req, res *logger.LogEntry
	for _, e := range lg.GetEntries() {
		switch e.Type {
		case logger.LogTypeReq:
			req = &e
		case logger.LogTypeRes:
			res = &e
		}
	}
	if req == nil || res == nil {
		t.Fatalf("want a request and a response entry, got %+v", lg.GetEntries())
	}
	if req.Path != countTokensPath || res.Path != countTokensPath || res.RequestID != req.RequestID || res.Status != http.StatusOK {
		t.Errorf("request %+v and response %+v do not match", req, res)
	}
	if !strings.Contains(res.Body, `"input_tokens"`) {
		t.Errorf("response body = %q, want the count", res.Body)
	}
}

// A deferred tool called only in an exchange the client never saw is sent to
// Kiro, so it counts. The exchange is found by the client's session: a count
// without metadata does not see it.
func TestCountTokensCountsAToolCalledInARecoveredTurn(t *testing.T) {
	const messages = `[{"role":"user","content":"hi"},{"role":"assistant","content":"Done."},{"role":"user","content":"go on"}]`
	const metadata = `"metadata":{"user_id":"user_x_session_ce40736e-1347-467a-9cce-181e245edd92"},`
	cut := toolJSON("CutTool", true)
	body := func(metadata string) string {
		return `{"model":"claude-sonnet-4-5",` + metadata + `"tools":[` + cut + `,` + toolJSON("Read", false) + `],"messages":` + messages + `}`
	}
	withToolSearch(t, true)
	withRecoveredStore(t)
	var stored AnthropicRequest
	if err := json.Unmarshal([]byte(body(metadata)), &stored); err != nil {
		t.Fatal(err)
	}
	recoveredTurns.put(recoveryKeys(recoveryScope(stored), nil, "Done."), recoveredExchange{
		Turns: recoveryTurns("", []*heldTool{{id: "tu_cut", name: "CutTool"}}, false, false),
	})
	full, _ := withRecoveredTurns(stored)
	added := addedMessageBytes(stored.Messages, full.Messages)
	if added <= 0 {
		t.Fatalf("the recovered turns add %d bytes, want more than 0", added)
	}
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		// The tool stays and the recovered turns count too.
		{"with session metadata", body(metadata), (len(body(metadata)) + added) / 4},
		{"without metadata", body(""), (len(body("")) - len(cut) - 1) / 4},
	} {
		rec := httptest.NewRecorder()
		handleCountTokens(rec, httptest.NewRequest(http.MethodPost, countTokensPath, strings.NewReader(tc.body)), logger.NewLogger(10))
		var got map[string]int
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: decode %q: %v", tc.name, rec.Body.String(), err)
		}
		if got["input_tokens"] != tc.want {
			t.Errorf("%s: input_tokens = %d, want %d", tc.name, got["input_tokens"], tc.want)
		}
	}
}

// count_tokens relies on this: looking exchanges up does not change which one
// the store evicts next.
func TestRecoveredTurnsLookupKeepsTheEvictionOrder(t *testing.T) {
	withRecoveredStore(t)
	recoveredTurns.max = 2
	request := func(answer string) AnthropicRequest {
		return AnthropicRequest{Messages: []AnthropicRequestMessage{{Role: "user", Content: "hi"}, {Role: "assistant", Content: answer}}}
	}
	put := func(answer string) {
		recoveredTurns.put(recoveryKeys(recoveryScope(request(answer)), nil, answer), recoveredExchange{Turns: recoveryTurns(answer, nil, false, false)})
	}
	put("oldest")
	put("newer")
	before := recoveredTurns.bytes()
	if _, n := withRecoveredTurns(request("oldest")); n != 1 {
		t.Fatalf("the stored exchange was not found")
	}
	if recoveredTurns.len() != 2 || recoveredTurns.bytes() != before {
		t.Errorf("the lookup changed the store: %d exchanges, %d bytes, had 2 and %d", recoveredTurns.len(), recoveredTurns.bytes(), before)
	}
	put("newest")
	if _, n := withRecoveredTurns(request("oldest")); n != 0 {
		t.Error("the lookup kept the oldest exchange from being evicted")
	}
}

// Both endpoints a browser may call answer a preflight that lets its headers
// through.
func TestCORSPreflight(t *testing.T) {
	streamTestSetup(t, func(w http.ResponseWriter, r *http.Request) { t.Error("the backend received a request") })
	mux := buildServerMux(logger.NewLogger(10))
	for path, methods := range map[string]string{"/v1/messages": "POST, OPTIONS", countTokensPath: "POST, OPTIONS", "/v1/models": "GET, OPTIONS"} {
		for requested, allowed := range map[string]string{
			"":                            "content-type, authorization, x-api-key, anthropic-version, anthropic-beta",
			"content-type,x-stainless-os": "content-type,x-stainless-os",
		} {
			req := httptest.NewRequest(http.MethodOptions, path, nil)
			if requested != "" {
				req.Header.Set("Access-Control-Request-Headers", requested)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusNoContent {
				t.Errorf("%s: preflight = %d, want 204", path, rec.Code)
			}
			for header, want := range map[string]string{
				"Access-Control-Allow-Origin":  "*",
				"Access-Control-Allow-Methods": methods,
				"Access-Control-Allow-Headers": allowed,
			} {
				if got := rec.Header().Get(header); got != want {
					t.Errorf("%s, requested %q: %s = %q, want %q", path, requested, header, got, want)
				}
			}
		}
	}
}

func TestCountTokensAnswerAllowsAnyOrigin(t *testing.T) {
	if got := countTokens(t, http.MethodPost, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`).Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("answer Access-Control-Allow-Origin = %q, want *", got)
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
