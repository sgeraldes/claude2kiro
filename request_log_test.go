package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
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
		{"invalid UTF-8", "", http.Header{"User-Agent": {"a\xff\xc3b"}}, `ua="a\xff\xc3b"`},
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

// A client cannot write another line of the log, nor a field of its own, through
// the model or the session, and the log viewer reads back what it sent.
func TestRequestLineCannotBeForged(t *testing.T) {
	withToolSearch(t, true)
	backend, _ := stepBackend(&bodyLog{}, answerWith(`{"content":"Hello"}`, `{"stopReason":"END_TURN"}`))
	streamTestSetup(t, backend)
	const forged = "\n[2026-12-29 10:00:00.000] [REQ] [000099] x POST /v1/messages ua=\"forged\" | {}"
	for _, tc := range []struct{ name, model, user, session string }{
		{"newline in the model", "a" + forged, "u_session_aaaa0001", "aaaa0001"},
		{"field in the model", `m POST /v1/messages ua="forged"`, "u_session_aaaa0001", "aaaa0001"},
		{"model with separators", `"] a | b: c`, "u_session_aaaa0001", "aaaa0001"},
		{"session with separators", "m", "u_session_zz] | x: ", "z] | x: "},
		{"newline in the session", "m", "u_session_a\n[26] bc", "\n[26] bc"},
		{"session of half a rune", "m", "u_session_ñ1234567", "\xb11234567"},
	} {
		for _, path := range []string{"/v1/messages", countTokensPath} {
			t.Run(tc.name+" "+path, func(t *testing.T) {
				body, err := json.Marshal(map[string]any{
					"model": tc.model, "max_tokens": 10, "metadata": map[string]any{"user_id": tc.user},
					"messages": []any{map[string]any{"role": "user", "content": "hi"}},
				})
				if err != nil {
					t.Fatal(err)
				}
				lg := logger.NewLogger(50)
				if err := lg.EnableFileLogging(t.TempDir()); err != nil {
					t.Fatal(err)
				}
				req := proxyRequest(http.MethodPost, path, bytes.NewReader(body))
				req.Header.Set("User-Agent", "real")
				buildServerMux(lg).ServeHTTP(httptest.NewRecorder(), req)
				file := lg.FilePath()
				lg.DisableFileLogging()

				back := logger.NewLogger(50)
				if _, err := back.LoadFromFile(file); err != nil {
					t.Fatal(err)
				}
				requests := 0
				for _, e := range back.GetEntries() {
					if e.Type == logger.LogTypeRes && e.SessionID != tc.session {
						t.Errorf("response of session %q, want %q", e.SessionID, tc.session)
					}
					if e.Type != logger.LogTypeReq {
						continue
					}
					requests++
					if e.Model != tc.model || e.SessionID != tc.session || e.Path != path || e.Body != string(body) ||
						e.Headers != `host="`+req.Host+`" ua="real"` {
						t.Errorf("read back %+v", e)
					}
				}
				if requests != 1 {
					t.Errorf("the log has %d requests, want 1", requests)
				}
			})
		}
	}
}

// noProxy refuses every connection.
type noProxy struct{}

func (noProxy) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no proxy in this test")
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
	opts.HealthClient = &http.Client{Transport: noProxy{}} // not one running on this machine
	var js bytes.Buffer
	if err := diagnostics.RenderJSON(&js, collectDoctorReport(opts)); err != nil {
		t.Fatal(err)
	}
	var report struct{ Capabilities []string }
	if err := json.Unmarshal(js.Bytes(), &report); err != nil || !slices.Equal(report.Capabilities, []string{name}) {
		t.Errorf("doctor --json declares %v, err %v; want %q", report.Capabilities, err, name)
	}
}

// The INF and ERR lines about a request name its session, its model or its path,
// quoted, so none of them acts on a terminal.
func TestMessagesQuoteWhatTheClientChose(t *testing.T) {
	withToolSearch(t, true)
	backend, _ := stepBackend(&bodyLog{}, answerWith(`{"content":"Hello"}`, `{"stopReason":"END_TURN"}`))
	streamTestSetup(t, backend)
	lg := logger.NewLogger(50)
	mux := buildServerMux(lg)
	for _, hostile := range []string{"\x1b[2J", "\x1b]0;x\a"} {
		body, err := json.Marshal(map[string]any{
			"model": "m" + hostile, "max_tokens": 10, "metadata": map[string]any{"user_id": "u_session_12345678" + hostile},
			"messages": []any{map[string]any{"role": "user", "content": "hi"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		mux.ServeHTTP(httptest.NewRecorder(), proxyRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body)))
		mux.ServeHTTP(httptest.NewRecorder(), proxyRequest(http.MethodGet, "/"+url.PathEscape(hostile), nil))
	}
	for _, want := range []string{`Parser (non-stream)`, `["5678\x1b[2J":`, `["78\x1b]0;x\a":`, `endpoint accessed: "/\x1b[2J"`} {
		if !loggedLine(lg, logger.LogTypeInf, want) {
			t.Errorf("no INF line has %s", want)
		}
	}
	for _, e := range lg.GetEntries() {
		if e.Type != logger.LogTypeReq && strings.ContainsAny(e.Preview+e.Body, "\x1b\a") {
			t.Errorf("%s: %q", e.Type, e.Body)
		}
	}
}
