package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

func rejectAsTooLong(w http.ResponseWriter) {
	w.WriteHeader(http.StatusBadRequest)
	io.WriteString(w, `{"message":"Input is too long.","reason":"CONTENT_LENGTH_EXCEEDS_THRESHOLD"}`)
}

// promptTooLong is the message Claude Code recognizes and reads both numbers
// from.
var promptTooLong = regexp.MustCompile(`^prompt is too long: \d+ tokens > \d+ maximum$`)

func TestContextTooLongMessage(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		requestBytes, inputLimit int
		want                     string
	}{
		{"estimate over the limit", 1000, 200, "prompt is too long: 250 tokens > 200 maximum"},
		{"estimate under the limit", 1000, 200000, "prompt is too long: 200001 tokens > 200000 maximum"},
		{"estimate equal to the limit", 1000, 250, "prompt is too long: 251 tokens > 250 maximum"},
		{"unknown limit", 1000, 0, "prompt is too long: 250 tokens > 249 maximum"},
		{"unknown limit, tiny request", 3, 0, "prompt is too long: 2 tokens > 1 maximum"},
	} {
		got := contextTooLongMessage(tc.requestBytes, tc.inputLimit)
		if got != tc.want || !promptTooLong.MatchString(got) {
			t.Errorf("%s: message = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Claude Code recognizes an exceeded context by the whole message and trims by
// its numbers. A response that is being recovered can exceed it too: the
// recovery request is longer than the one it extends, and its size counts.
func TestContextTooLongErrorIsWhatClaudeCodeExpects(t *testing.T) {
	for name, steps := range map[string][]step{
		"first request":    {rejectAsTooLong},
		"recovery request": {cutAfter(frameToolStart), rejectAsTooLong},
	} {
		for _, limit := range []int{200000, 10, 0} {
			// setup returns the log of the requests the backend got.
			setup := func(t *testing.T) *bodyLog {
				t.Helper()
				withRecoveredStore(t)
				log := &bodyLog{}
				backend, _ := stepBackend(log, steps...)
				streamTestSetup(t, backend)
				withRecovery(t, true)
				withInputLimit(t, limit)
				return log
			}
			check := func(t *testing.T, raw []byte, log *bodyLog, lg *logger.Logger) {
				t.Helper()
				var got struct {
					Error struct {
						Type    string `json:"type"`
						Message string `json:"message"`
					} `json:"error"`
				}
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatalf("decode %q: %v", raw, err)
				}
				bodies := log.all()
				if len(bodies) != len(steps) {
					t.Fatalf("the backend got %d requests, want %d", len(bodies), len(steps))
				}
				want := contextTooLongMessage(len(bodies[len(bodies)-1]), limit)
				if got.Error.Type != "invalid_request_error" || got.Error.Message != want || !promptTooLong.MatchString(got.Error.Message) {
					t.Fatalf("error = %+v, want an invalid_request_error with message %q", got.Error, want)
				}
				if !loggedLine(lg, logger.LogTypeErr, "/compact", "/clear", "MCP") {
					t.Fatalf("no error line says what to do; entries: %+v", lg.GetEntries())
				}
			}
			t.Run(fmt.Sprintf("%s, limit %d, stream", name, limit), func(t *testing.T) {
				log, lg := setup(t), logger.NewLogger(50)
				rec := newLiveRecorder()
				handleStreamRequestWithLogger(rec, testRequest(), lg, "sess", "req", nil)
				// The first request is rejected before the stream starts: the
				// body is the envelope alone. A recovery request is rejected
				// with the stream open.
				data := rec.String()
				if len(steps) > 1 {
					var found bool
					if _, data, found = strings.Cut(data, "event: error\ndata: "); !found {
						t.Fatalf("no error event; body:\n%s", rec.String())
					}
				}
				check(t, []byte(strings.TrimSpace(data)), log, lg)
			})
			t.Run(fmt.Sprintf("%s, limit %d, non-stream", name, limit), func(t *testing.T) {
				log, lg := setup(t), logger.NewLogger(50)
				rec := httptest.NewRecorder()
				if status := handleNonStreamRequest(rec, testRequest(), lg, "sess", "req"); status != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body %s", status, rec.Body.String())
				}
				check(t, rec.Body.Bytes(), log, lg)
			})
		}
	}
}
