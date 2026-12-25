package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// A body over the limit is refused with the envelope Anthropic uses, and one of
// exactly the limit is accepted.
func TestRequestBodyLimit(t *testing.T) {
	const body = `{"model":"claude-sonnet-4-5","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	for _, path := range []string{"/v1/messages", countTokensPath} {
		for _, tc := range []struct {
			name   string
			limit  int64
			status int
		}{
			{"over", int64(len(body)) - 1, http.StatusRequestEntityTooLarge},
			{"at", int64(len(body)), http.StatusOK},
		} {
			t.Run(tc.name+" the limit, "+path, func(t *testing.T) {
				log := &bodyLog{}
				backend, _ := stepBackend(log, answerWith(`{"content":"ok"}`))
				streamTestSetup(t, backend)
				orig := maxRequestBytes
				maxRequestBytes = tc.limit
				t.Cleanup(func() { maxRequestBytes = orig })

				rec := httptest.NewRecorder()
				buildServerMux(logger.NewLogger(10)).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
				if rec.Code != tc.status {
					t.Fatalf("status = %d, want %d; body %s", rec.Code, tc.status, rec.Body.String())
				}
				if tc.status == http.StatusOK {
					return
				}
				if got := rec.Body.String(); !strings.Contains(got, `"type":"request_too_large"`) || !strings.Contains(got, `"type":"error"`) {
					t.Errorf("body = %s, want a request_too_large envelope", got)
				}
				if n := len(log.all()); n != 0 {
					t.Errorf("the backend received %d requests, want none", n)
				}
			})
		}
	}
}
