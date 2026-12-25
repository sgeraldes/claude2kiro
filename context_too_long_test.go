package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

func rejectAsTooLong(w http.ResponseWriter) {
	w.WriteHeader(http.StatusBadRequest)
	io.WriteString(w, `{"message":"Input is too long.","reason":"CONTENT_LENGTH_EXCEEDS_THRESHOLD"}`)
}

// Claude Code recognizes an exceeded context by a message that starts with
// "prompt is too long". A response that is being recovered can exceed it too:
// the recovery request is longer than the one it extends.
func TestContextTooLongErrorStartsAsClaudeCodeExpects(t *testing.T) {
	for name, steps := range map[string][]step{
		"first request":    {rejectAsTooLong},
		"recovery request": {cutAfter(frameToolStart), rejectAsTooLong},
	} {
		check := func(t *testing.T, raw []byte) {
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
			if got.Error.Type != "invalid_request_error" || !strings.HasPrefix(got.Error.Message, "prompt is too long") || !strings.Contains(got.Error.Message, "/compact") {
				t.Fatalf("error = %+v, want an invalid_request_error that starts with \"prompt is too long\" and says what to do", got.Error)
			}
		}
		t.Run(name+", stream", func(t *testing.T) {
			withRecoveredStore(t)
			backend, _ := stepBackend(&bodyLog{}, steps...)
			streamTestSetup(t, backend)
			withRecovery(t, true)

			rec := newLiveRecorder()
			handleStreamRequestWithLogger(rec, testRequest(), logger.NewLogger(50), "sess", "req", nil)
			_, data, found := strings.Cut(rec.String(), "event: error\ndata: ")
			if !found {
				t.Fatalf("no error event; body:\n%s", rec.String())
			}
			check(t, []byte(strings.TrimSpace(data)))
		})
		t.Run(name+", non-stream", func(t *testing.T) {
			withRecoveredStore(t)
			backend, _ := stepBackend(&bodyLog{}, steps...)
			streamTestSetup(t, backend)
			withRecovery(t, true)

			rec := httptest.NewRecorder()
			if status := handleNonStreamRequest(rec, testRequest(), logger.NewLogger(50), "sess", "req"); status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body %s", status, rec.Body.String())
			}
			check(t, rec.Body.Bytes())
		})
	}
}
