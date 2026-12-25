package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/models"
	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// withInputLimit gives the test a catalog where testRequest's model has the
// given input limit. Call it after the backend setup, which installs an
// offline catalog.
func withInputLimit(t *testing.T, limit int) {
	t.Helper()
	m := mk("claude-sonnet-4.5")
	m.TokenLimits.MaxInputTokens = limit
	withStubCatalog(t, []models.KiroModel{m})
}

// usageOf is a usage object with no cache hits, as decoded from JSON.
func usageOf(input, output int) map[string]any {
	return map[string]any{
		"input_tokens":                float64(input),
		"output_tokens":               float64(output),
		"cache_creation_input_tokens": float64(0),
		"cache_read_input_tokens":     float64(0),
	}
}

// streamUsages returns the usage of a stream's message_start and message_delta.
func streamUsages(t *testing.T, body string) (start, delta map[string]any) {
	t.Helper()
	for _, e := range parseAnthropicSSE([]byte(body)) {
		switch e.Type {
		case "message_start":
			message, _ := e.Data["message"].(map[string]any)
			start, _ = message["usage"].(map[string]any)
		case "message_delta":
			delta, _ = e.Data["usage"].(map[string]any)
		}
	}
	if start == nil || delta == nil {
		t.Fatalf("the stream lacks a usage object; body:\n%s", body)
	}
	return start, delta
}

func TestUsageOnBothPaths(t *testing.T) {
	const answer = `{"content":"Hello"}`
	const context = `{"contextUsagePercentage":12.9}`
	cases := []struct {
		name     string
		limit    int
		frames   []string
		measured int // input_tokens at the end of the answer; -1 for the estimate
		output   int
	}{
		{name: "measured", limit: 200000, frames: []string{answer, context}, measured: 25800, output: 2},
		{name: "no context frame", limit: 200000, frames: []string{answer}, measured: -1, output: 2},
		{name: "no limit in the catalog", frames: []string{answer, context}, measured: -1, output: 2},
		{name: "0 percent is not a measurement", limit: 200000, frames: []string{answer, `{"contextUsagePercentage":0}`}, measured: -1, output: 2},
		{name: "a negative percentage is not a measurement", limit: 200000, frames: []string{answer, `{"contextUsagePercentage":-5}`}, measured: -1, output: 2},
		{name: "over 100 percent is the limit", limit: 200000, frames: []string{answer, `{"contextUsagePercentage":250}`}, measured: 200000, output: 2},
		{name: "output limit, no content", limit: 200000, frames: []string{context, `{"stopReason":"MAX_TOKENS"}`}, measured: 25800},
		{name: "empty response", limit: 200000, frames: []string{context}, measured: 25800},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log := &bodyLog{}
			backend, _ := stepBackend(log, answerWith(tc.frames...))
			streamTestSetup(t, backend)
			withInputLimit(t, tc.limit)

			rec := newLiveRecorder()
			handleStreamRequestWithLogger(rec, testRequest(), logger.NewLogger(50), "sess", "req", nil)
			start, delta := streamUsages(t, rec.String())
			estimate := len(log.all()[0]) / 4
			want := tc.measured
			if want < 0 {
				want = estimate
			}
			if !reflect.DeepEqual(start, usageOf(estimate, 0)) {
				t.Errorf("message_start usage = %v, want %v", start, usageOf(estimate, 0))
			}
			if !reflect.DeepEqual(delta, usageOf(want, tc.output)) {
				t.Errorf("message_delta usage = %v, want %v", delta, usageOf(want, tc.output))
			}

			plain := httptest.NewRecorder()
			handleNonStreamRequest(plain, testRequest(), logger.NewLogger(50), "sess", "req")
			var got struct {
				Usage map[string]any `json:"usage"`
			}
			if err := json.Unmarshal(plain.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode %q: %v", plain.Body.String(), err)
			}
			if !reflect.DeepEqual(got.Usage, usageOf(want, tc.output)) {
				t.Errorf("non-stream usage = %v, want %v", got.Usage, usageOf(want, tc.output))
			}
		})
	}
}

// After a recovery the percentage of the last attempt counts.
func TestUsageAfterARecoveryIsTheLastAttempts(t *testing.T) {
	steps := []step{
		cutAfter(`{"contextUsagePercentage":50}`, frameToolStart),
		answerWith(`{"content":"Done"}`, `{"contextUsagePercentage":10}`),
	}
	t.Run("stream", func(t *testing.T) {
		withRecoveredStore(t)
		backend, _ := stepBackend(&bodyLog{}, steps...)
		streamTestSetup(t, backend)
		withRecovery(t, true)
		withInputLimit(t, 200000)

		rec := newLiveRecorder()
		handleStreamRequestWithLogger(rec, testRequest(), logger.NewLogger(50), "sess", "req", nil)
		if _, delta := streamUsages(t, rec.String()); delta["input_tokens"] != float64(20000) {
			t.Fatalf("input_tokens = %v, want 20000", delta["input_tokens"])
		}
	})
	t.Run("non-stream", func(t *testing.T) {
		withRecoveredStore(t)
		backend, _ := stepBackend(&bodyLog{}, steps...)
		streamTestSetup(t, backend)
		withRecovery(t, true)
		withInputLimit(t, 200000)

		rec := httptest.NewRecorder()
		handleNonStreamRequest(rec, testRequest(), logger.NewLogger(50), "sess", "req")
		if !strings.Contains(rec.Body.String(), `"input_tokens":20000`) {
			t.Fatalf("want input_tokens 20000; body: %s", rec.Body.String())
		}
	})
}

func TestParserLogLineCarriesTheContextPercentage(t *testing.T) {
	for _, tc := range []struct {
		frames []string
		want   bool
	}{
		{[]string{`{"content":"Hi"}`, `{"contextUsagePercentage":12.9}`}, true},
		{[]string{`{"content":"Hi"}`}, false},
	} {
		streamTestSetup(t, func(w http.ResponseWriter, r *http.Request) { answerWith(tc.frames...)(w) })
		lg := logger.NewLogger(50)
		handleStreamRequestWithLogger(newLiveRecorder(), testRequest(), lg, "sess", "req", nil)
		if got := loggedLine(lg, logger.LogTypeInf, "Parser:", " contextPct=12.9"); got != tc.want {
			t.Errorf("stream Parser line has contextPct = %v, want %v", got, tc.want)
		}
		lg = logger.NewLogger(50)
		handleNonStreamRequest(httptest.NewRecorder(), testRequest(), lg, "sess", "req")
		if got := loggedLine(lg, logger.LogTypeInf, "Parser (non-stream):", " contextPct=12.9"); got != tc.want {
			t.Errorf("non-stream Parser line has contextPct = %v, want %v", got, tc.want)
		}
	}
}
