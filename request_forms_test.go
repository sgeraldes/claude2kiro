package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// postRequest sends body to /v1/messages through the real mux and returns the
// answer, what the backend received and the log.
func postRequest(t *testing.T, body string) (*httptest.ResponseRecorder, []string, *logger.Logger) {
	t.Helper()
	log := &bodyLog{}
	backend, _ := stepBackend(log, answerWith(`{"content":"ok"}`))
	streamTestSetup(t, backend)
	lg := logger.NewLogger(50)
	rec := httptest.NewRecorder()
	buildServerMux(lg).ServeHTTP(rec, proxyRequest(http.MethodPost, "/v1/messages", strings.NewReader(body)))
	return rec, log.all(), lg
}

// postToMux sends body to /v1/messages against the backend already set up.
func postToMux(body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	buildServerMux(logger.NewLogger(50)).ServeHTTP(rec, proxyRequest(http.MethodPost, "/v1/messages", strings.NewReader(body)))
	return rec
}

// assertInvalidRequest checks for a 400 with Anthropic's envelope and returns
// its message.
func assertInvalidRequest(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); rec.Code != http.StatusBadRequest || ct != "application/json" {
		t.Fatalf("answer = %d %q, want a 400 in JSON; body %s", rec.Code, ct, rec.Body.String())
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
	if got.Type != "error" || got.Error.Type != "invalid_request_error" {
		t.Fatalf("envelope = %+v, want an invalid_request_error", got)
	}
	return got.Error.Message
}

// Every form the Messages API documents for a field that takes a string or a
// list of blocks reaches Kiro with its text, and can be counted.
func TestRequestFieldsAcceptEveryDocumentedForm(t *testing.T) {
	const hi = `"messages":[{"role":"user","content":"hi"}]`
	result := func(content string) string {
		return `"messages":[{"role":"user","content":"hi"},
			{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"Read","input":{}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1"` + content + `}]}]`
	}
	for _, tc := range []struct {
		name, fields string
		want         []string // in the body Kiro gets
	}{
		{"system as a string", `"system":"BE BRIEF",` + hi, []string{`"content":"BE BRIEF"`}},
		{"system as text blocks", `"system":[{"type":"text","text":"BE BRIEF"},{"type":"text","text":"BE KIND"}],` + hi,
			[]string{`"content":"BE BRIEF"`, `"content":"BE KIND"`}},
		{"system block with cache_control", `"system":[{"type":"text","text":"BE BRIEF","cache_control":{"type":"ephemeral","ttl":"1h"}}],` + hi,
			[]string{`"content":"BE BRIEF"`}},
		{"system as an empty string", `"system":"",` + hi, []string{`"history":null`}},
		{"system null", `"system":null,` + hi, []string{`"history":null`}},
		{"no system", hi, []string{`"history":null`}},
		{"message content as blocks", `"messages":[{"role":"user","content":[{"type":"text","text":"HELLO","cache_control":{"type":"ephemeral"}}]}]`,
			[]string{`"content":"HELLO"`}},
		{"assistant content as a string", `"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"HELLO"},{"role":"user","content":"go on"}]`,
			[]string{`"content":"HELLO"`, `"content":"go on"`}},
		{"tool result as a string", result(`,"content":"RESULT"`), []string{`"text":"RESULT"`}},
		{"tool result as blocks", result(`,"content":[{"type":"text","text":"RESULT"}]`), []string{`"text":"RESULT"`}},
		{"tool result without content", result(``), []string{`"toolUseId":"tu_1"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"model":"claude-sonnet-4-5","max_tokens":10,` + tc.fields + `}`
			rec, sent, _ := postRequest(t, body)
			if rec.Code != http.StatusOK || len(sent) != 1 {
				t.Fatalf("status = %d with %d backend requests, want 200 and 1; body %s", rec.Code, len(sent), rec.Body.String())
			}
			for _, want := range tc.want {
				if !strings.Contains(sent[0], want) {
					t.Errorf("Kiro's body lacks %s: %s", want, sent[0])
				}
			}
			if rec := countTokens(t, http.MethodPost, body); rec.Code != http.StatusOK {
				t.Errorf("count_tokens = %d, body %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// The <env> block is found in a system prompt sent as a string too.
func TestSystemStringCarriesTheEnvState(t *testing.T) {
	_, sent, _ := postRequest(t, `{"model":"claude-sonnet-4-5","max_tokens":10,
		"system":"<env>\nWorking directory: /work/here\nPlatform: linux\n</env>","messages":[{"role":"user","content":"hi"}]}`)
	if len(sent) != 1 || !strings.Contains(sent[0], `"currentWorkingDirectory":"/work/here"`) {
		t.Fatalf("Kiro got no envState: %v", sent)
	}
}

func TestInvalidMessagesRequestsGetAnAnthropicError(t *testing.T) {
	for _, tc := range []struct{ name, body, message string }{
		{"broken JSON", `{"model":`, "Failed to parse request body"},
		{"system as a number", `{"model":"m","system":5,"messages":[{"role":"user","content":"hi"}]}`, "system must be a string or a list of text blocks"},
		{"system as a list of strings", `{"model":"m","system":["a"],"messages":[{"role":"user","content":"hi"}]}`, "system must be a string or a list of text blocks"},
		{"no model", `{"messages":[{"role":"user","content":"hi"}]}`, "Missing required field: model"},
		{"no messages", `{"model":"m"}`, "Missing required field: messages"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, sent, _ := postRequest(t, tc.body)
			if got := assertInvalidRequest(t, rec); !strings.Contains(got, tc.message) {
				t.Errorf("message = %q, want it to contain %q", got, tc.message)
			}
			if len(sent) != 0 {
				t.Errorf("the backend received %d requests, want none", len(sent))
			}
		})
	}
}
