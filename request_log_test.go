package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

func TestLoggedHeaders(t *testing.T) {
	long := strings.Repeat("b", loggedHeaderLimit)
	for _, tc := range []struct {
		name    string
		headers http.Header
		want    string
	}{
		{"none", http.Header{}, ""},
		{"empty", http.Header{"Anthropic-Beta": {""}, "User-Agent": {""}}, ""},
		{"all", http.Header{
			"Anthropic-Beta": {"a-1,b-2", "c-3"}, "Origin": {"app://localhost"}, "User-Agent": {"Claude/19"},
		}, `beta="a-1,b-2, c-3" origin="app://localhost" ua="Claude/19"`},
		{"at the limit", http.Header{"Anthropic-Beta": {long}}, `beta="` + long + `"`},
		{"too long", http.Header{"Anthropic-Beta": {long + "x"}, "Origin": {"app://localhost"}},
			`beta="` + long + `"… (cut) origin="app://localhost"`},
		{"cut on a rune", http.Header{"User-Agent": {long[1:] + "ñ"}}, `ua="` + long[1:] + `"… (cut)`},
		{"control characters", http.Header{"User-Agent": {"a\"b\r\n[ERR]\x1b[31m"}}, `ua="a\"b\r\n[ERR]\x1b[31m"`},
		{"body separator", http.Header{"User-Agent": {"a | b"}}, `ua="a \x7c b"`},
		{"credentials", http.Header{
			"Authorization": {"Bearer secret"}, "X-Api-Key": {"secret"}, "Cookie": {"secret"}, "User-Agent": {"x"},
		}, `ua="x"`},
	} {
		if got := loggedHeaders(tc.headers); got != tc.want {
			t.Errorf("%s: got %s\nwant %s", tc.name, got, tc.want)
		}
	}
	if got, err := strconv.Unquote(`"a \x7c b"`); err != nil || got != "a | b" {
		t.Errorf("the escaped separator reads back as %q, err %v", got, err)
	}
}

// Both endpoints write the headers on the request's line, and never a
// credential.
func TestRequestLineShowsHeaders(t *testing.T) {
	withToolSearch(t, true)
	backend, _ := stepBackend(&bodyLog{}, answerWith(`{"content":"Hello"}`, `{"stopReason":"END_TURN"}`))
	streamTestSetup(t, backend)
	const body = `{"model":"claude-sonnet-4-5","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	for _, path := range []string{"/v1/messages", countTokensPath} {
		for _, with := range []bool{true, false} {
			lg := logger.NewLogger(50)
			req := proxyRequest(http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer secret-value")
			req.Header.Set("X-Api-Key", "secret-value")
			want := " POST " + path + " | "
			if with {
				req.Header.Set("anthropic-beta", "per-turn-control-2026-07-01")
				req.Header.Set("Origin", "app://localhost")
				req.Header.Set("User-Agent", "Claude/19 | x")
				want = " POST " + path + ` beta="per-turn-control-2026-07-01" origin="app://localhost" ua="Claude/19 \x7c x" | `
			}
			rec := httptest.NewRecorder()
			buildServerMux(lg).ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: status = %d; body: %s", path, rec.Code, rec.Body)
			}
			found := false
			for _, e := range lg.GetEntries() {
				line := e.FormatPlain()
				if strings.Contains(line, "secret-value") {
					t.Errorf("%s: the log has a credential: %s", path, line)
				}
				if e.Type == logger.LogTypeReq {
					found = true
					if !strings.Contains(line, want) {
						t.Errorf("%s: line = %s\nwant it to contain %s", path, line, want)
					}
				}
			}
			if !found {
				t.Errorf("%s: no request line", path)
			}
		}
	}
}
