package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/diagnostics"
	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

func TestLoggedHeaders(t *testing.T) {
	long, longBeta := strings.Repeat("b", loggedHeaderLimit), strings.Repeat("b", loggedBetaLimit)
	for _, tc := range []struct {
		name    string
		host    string
		headers http.Header
		want    string
	}{
		{"none", "", http.Header{}, ""},
		{"empty", "", http.Header{"Anthropic-Beta": {""}, "User-Agent": {""}}, ""},
		{"only the host", "[::1]:8080", http.Header{}, `host="[::1]:8080"`},
		{"all", "localhost:8080", http.Header{
			"Anthropic-Beta": {"a-1,b-2", "c-3"}, "Origin": {"app://localhost"}, "User-Agent": {"Claude/19"},
		}, `beta="a-1,b-2, c-3" origin="app://localhost" host="localhost:8080" ua="Claude/19"`},
		{"at the limit", long, http.Header{"Anthropic-Beta": {longBeta}, "Origin": {long}, "User-Agent": {long}},
			`beta="` + longBeta + `" origin="` + long + `" host="` + long + `" ua="` + long + `"`},
		{"too long", long + "x", http.Header{"Anthropic-Beta": {longBeta + "x"}, "Origin": {long + "x"}, "User-Agent": {long + "x"}},
			`beta="` + longBeta + `"… (cut) origin="` + long + `"… (cut) host="` + long + `"… (cut) ua="` + long + `"… (cut)`},
		{"cut on a rune", "", http.Header{"User-Agent": {long[1:] + "ñ"}}, `ua="` + long[1:] + `"… (cut)`},
		{"control characters", "", http.Header{"User-Agent": {"a\"b\r\n[ERR]\x1b[31m"}}, `ua="a\"b\r\n[ERR]\x1b[31m"`},
		{"body separator", "x | y", http.Header{"User-Agent": {"a | b"}}, `host="x \x7c y" ua="a \x7c b"`},
		{"credentials", "", http.Header{
			"Authorization": {"Bearer secret"}, "X-Api-Key": {"secret"}, "Cookie": {"secret"}, "User-Agent": {"x"},
		}, `ua="x"`},
	} {
		if got := loggedHeaders(&http.Request{Host: tc.host, Header: tc.headers}); got != tc.want {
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
			want := " POST " + path + ` host="` + req.Host + `" | `
			if with {
				req.Header.Set("anthropic-beta", "per-turn-control-2026-07-01")
				req.Header.Set("Origin", "app://localhost")
				req.Header.Set("User-Agent", "Claude/19 | x")
				want = " POST " + path + ` beta="per-turn-control-2026-07-01" origin="app://localhost" host="` + req.Host + `" ua="Claude/19 \x7c x" | `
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

// scripts/medir-desktop-gateway.ps1 looks for this name in both places before it
// measures anything.
func TestRequestLogHeadersCapabilityIsDeclared(t *testing.T) {
	const name = "request-log-headers"
	rec := httptest.NewRecorder()
	buildServerMux(logger.NewLogger(10)).ServeHTTP(rec, proxyRequest(http.MethodGet, "/health", nil))
	if got := rec.Header().Get("X-Claude2Kiro-Capabilities"); got != name {
		t.Errorf("/health declares %q, want %q", got, name)
	}

	now := time.Now()
	doctorHome(t, now.Add(2*time.Hour))
	opts, _ := testDoctorOptions(now)
	opts.Offline = true
	var js bytes.Buffer
	if err := diagnostics.RenderJSON(&js, collectDoctorReport(opts)); err != nil {
		t.Fatal(err)
	}
	var report struct{ Capabilities []string }
	if err := json.Unmarshal(js.Bytes(), &report); err != nil || !slices.Equal(report.Capabilities, []string{name}) {
		t.Errorf("doctor --json declares %v, err %v; want %q", report.Capabilities, err, name)
	}
}
