package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// A browser client can read every answer that comes from Kiro, with and
// without streaming.
func TestMessagesAnswersCarryCORS(t *testing.T) {
	for name, tc := range map[string]struct {
		answer step
		status int // without streaming
	}{
		"success":         {writtenAnswer, http.StatusOK},
		"terminal error":  {rejectAsTooLong, http.StatusBadRequest},
		"transient error": {rejectWith(500, `{"message":"boom"}`), http.StatusInternalServerError},
	} {
		for _, stream := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, stream %v", name, stream), func(t *testing.T) {
				backend, _ := stepBackend(&bodyLog{}, tc.answer)
				streamTestSetup(t, backend)
				req := testRequest()
				req.Stream = stream
				raw, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				resp, body := postMessages(t, logger.NewLogger(50), string(raw))
				if !stream && resp.StatusCode != tc.status {
					t.Errorf("status = %d, want %d; body: %s", resp.StatusCode, tc.status, body)
				}
				if got := resp.Header.Values("Access-Control-Allow-Origin"); len(got) != 1 || got[0] != "*" {
					t.Errorf("Access-Control-Allow-Origin = %q, want one *", got)
				}
			})
		}
	}
}

// Neither do the answers given before Kiro is asked lack the header.
func TestMessagesEarlyAnswersCarryCORS(t *testing.T) {
	const valid = `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	for _, tc := range []struct {
		name, method, body string
		noToken            bool
		limit              int64
		status             int
	}{
		{name: "not a POST", method: http.MethodGet, status: http.StatusMethodNotAllowed},
		{name: "no token", method: http.MethodPost, body: valid, noToken: true, status: http.StatusInternalServerError},
		{name: "too large", method: http.MethodPost, body: valid, limit: 5, status: http.StatusRequestEntityTooLarge},
		{name: "broken JSON", method: http.MethodPost, body: `{"model":`, status: http.StatusBadRequest},
		{name: "no model", method: http.MethodPost, body: `{"messages":[{"role":"user","content":"hi"}]}`, status: http.StatusBadRequest},
		{name: "no messages", method: http.MethodPost, body: `{"model":"m"}`, status: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := &bodyLog{}
			backend, _ := stepBackend(log, writtenAnswer)
			streamTestSetup(t, backend)
			if tc.noToken {
				withIdentities(t, nil)
			}
			if tc.limit > 0 {
				orig := maxRequestBytes
				maxRequestBytes = tc.limit
				t.Cleanup(func() { maxRequestBytes = orig })
			}
			rec := httptest.NewRecorder()
			buildServerMux(logger.NewLogger(10)).ServeHTTP(rec, httptest.NewRequest(tc.method, "/v1/messages", strings.NewReader(tc.body)))
			if rec.Code != tc.status || len(log.all()) != 0 {
				t.Errorf("status = %d after %d backend requests, want %d after none; body: %s", rec.Code, len(log.all()), tc.status, rec.Body.String())
			}
			if got := rec.Header().Values("Access-Control-Allow-Origin"); len(got) != 1 || got[0] != "*" {
				t.Errorf("Access-Control-Allow-Origin = %q, want one *", got)
			}
		})
	}
}
