package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

var messageIDs = regexp.MustCompile(`"id":"msg_[^"]*"`)

// Claude Desktop sends beta values and a safeguards object the proxy does not
// know. They change nothing: the request is served as one without them, and
// the answer has no safeguard_results, which tells Claude Code to run its own
// check.
func TestUnknownBetasAndSafeguardsAreIgnored(t *testing.T) {
	const betas = "context-1m-2025-08-07,dangerous-tool-use-2026-09-03,per-turn-control-2026-07-01"
	const safeguards = `"safeguards":{"unknown_key":{"enabled":true,"items":[1,"two",null]},"another":"value"},`
	for _, stream := range []bool{true, false} {
		t.Run(fmt.Sprintf("stream %v", stream), func(t *testing.T) {
			log := &bodyLog{}
			backend, _ := stepBackend(log, answerWith(`{"content":"Hello"}`, `{"stopReason":"END_TURN"}`))
			streamTestSetup(t, backend)
			mux := buildServerMux(logger.NewLogger(50))
			send := func(beta, extra string) string {
				t.Helper()
				body := fmt.Sprintf(`{"model":"claude-sonnet-4-5","max_tokens":10,"stream":%v,%s"messages":[{"role":"user","content":"hi"}]}`, stream, extra)
				req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
				if beta != "" {
					req.Header.Set("anthropic-beta", beta)
				}
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body.String())
				}
				return messageIDs.ReplaceAllString(rec.Body.String(), `"id":"msg"`)
			}

			plain, extended := send("", ""), send(betas, safeguards)
			if !strings.Contains(plain, "Hello") || extended != plain {
				t.Errorf("answer with betas and safeguards:\n%s\nwant the same as without:\n%s", extended, plain)
			}
			if strings.Contains(extended, "safeguard_results") {
				t.Errorf("the answer must not carry safeguard_results:\n%s", extended)
			}
			bodies := log.all()
			if len(bodies) != 2 || strings.Contains(bodies[1], "unknown_key") {
				t.Errorf("the backend got %d requests, want 2 without safeguards: %v", len(bodies), bodies)
			}
		})
	}
}
