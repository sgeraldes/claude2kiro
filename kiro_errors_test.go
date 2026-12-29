package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

func TestClassifyKiroError(t *testing.T) {
	req := rejectedRequest{model: "claude-x", kiroModel: "kiro-x", bytes: 1000, inputLimit: 200, quotaErr: errors.New("no identity left")}
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		terminal bool
		want     string // the message, or the start of it
	}{
		{"context exceeded", 400, `{"message":"Input is too long."}`, true, "prompt is too long: 250 tokens > 200 maximum"},
		{"invalid body", 400, `{"message":"Bad tool.","reason":"REQUEST_BODY_INVALID"}`, true, "Kiro rejected the request body as invalid: {"},
		{"reasoning signature", 400, signatureInvalidBody, true, "Kiro rejected a reasoning signature: {"},
		{"unknown model", 400, `{"reason":"INVALID_MODEL_ID"}`, true, `The model "claude-x" isn't available on your Kiro account (resolved to "kiro-x")`},
		{"access denied", 403, `{"message":"User is not authorized"}`, true, `Kiro rejected model "claude-x" (resolved to "kiro-x"): {`},
		{"no credits left", 402, `{"reason":"MONTHLY_REQUEST_COUNT"}`, true, "Kiro credits exhausted (MONTHLY_REQUEST_COUNT): no identity left."},

		{"rejected bearer", 403, `{"message":"The bearer token included in the request is invalid."}`, false, ""},
		{"unknown 400", 400, `{"message":"Something else."}`, false, ""},
		{"throttled", 429, `{"message":"slow down"}`, false, ""},
		{"overloaded", 500, `{"message":"unexpectedly high load, please try again"}`, false, ""},
		{"a terminal reason on a 500", 500, `{"reason":"INVALID_MODEL_ID"}`, false, ""},
	} {
		got, terminal := classifyKiroError(tc.status, []byte(tc.body), req)
		if terminal != tc.terminal {
			t.Errorf("%s: terminal = %v, want %v", tc.name, terminal, tc.terminal)
			continue
		}
		if !terminal {
			continue
		}
		if got.status != http.StatusBadRequest || got.errType != "invalid_request_error" || !strings.HasPrefix(got.message, tc.want) {
			t.Errorf("%s: got %+v, want a 400 invalid_request_error starting with %q", tc.name, got, tc.want)
		}
		if hinted := got.hint != ""; hinted != (tc.name == "context exceeded") {
			t.Errorf("%s: hint = %q", tc.name, got.hint)
		}
	}
}

// The same rejection gives the client the same status, type and message with
// and without streaming, and the log the same status.
func TestTerminalErrorsAreTheSameWithAndWithoutStreaming(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reject    step
		reasoning bool // the request carries reasoning, so it is resent once
		want      string
	}{
		{"context exceeded", rejectAsTooLong, false, "prompt is too long: "},
		{"unknown model", rejectWith(400, `{"message":"Invalid model.","reason":"INVALID_MODEL_ID"}`), false, "isn't available"},
		{"invalid body", rejectWith(400, `{"message":"Invalid tool use format.","reason":"REQUEST_BODY_INVALID"}`), false, "Invalid tool use format"},
		{"access denied", rejectWith(403, `{"message":"User is not authorized to access this model"}`), false, "not authorized"},
		{"reasoning signature", rejectWith(400, signatureInvalidBody), false, "reasoning signature"},
		{"reasoning signature after the resend", rejectWith(400, signatureInvalidBody), true, "reasoning signature"},
		{"no credits left", rejectWith(402, `{"message":"limit","reason":"MONTHLY_REQUEST_COUNT"}`), false, "MONTHLY_REQUEST_COUNT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type answer struct {
				status, logged, requests int
				contentType              string
				errType, message         string
			}
			answers := map[bool]answer{}
			for _, stream := range []bool{true, false} {
				t.Run(fmt.Sprintf("stream %v", stream), func(t *testing.T) {
					log := &bodyLog{}
					backend, _ := stepBackend(log, tc.reject)
					reasoningHandlerSetup(t, backend)
					req := testRequest()
					if tc.reasoning {
						rememberResponse(t, getKiroModelID(reasoningTestModel), toolAnswer("plan", "SIG-T", "tu_t")...)
						req = toolTurnRequest(reasoningTestModel, "tu_t")
					}
					req.Stream = stream
					raw, err := json.Marshal(req)
					if err != nil {
						t.Fatal(err)
					}
					lg := logger.NewLogger(50)
					resp, body := postMessages(t, lg, string(raw))
					var got struct {
						Type  string `json:"type"`
						Error struct {
							Type    string `json:"type"`
							Message string `json:"message"`
						} `json:"error"`
					}
					if err := json.Unmarshal([]byte(body), &got); err != nil || got.Type != "error" {
						t.Fatalf("answer %q is not an error envelope: %v", body, err)
					}
					answers[stream] = answer{resp.StatusCode, loggedStatus(t, lg), len(log.all()),
						resp.Header.Get("Content-Type"), got.Error.Type, got.Error.Message}
				})
			}
			streamed, plain := answers[true], answers[false]
			if streamed != plain {
				t.Errorf("the answers differ:\nstream     %+v\nnon-stream %+v", streamed, plain)
			}
			requests := 1
			if tc.reasoning {
				requests = 2
			}
			if plain.status != http.StatusBadRequest || plain.logged != http.StatusBadRequest || plain.requests != requests ||
				plain.contentType != "application/json" || plain.errType != "invalid_request_error" || !strings.Contains(plain.message, tc.want) {
				t.Errorf("answer = %+v, want a 400 invalid_request_error about %q after %d requests", plain, tc.want, requests)
			}
		})
	}
}

// A failure that is not terminal keeps Kiro's status without streaming.
func TestNonStreamOtherErrorsKeepKirosStatus(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{429, `{"message":"slow down"}`},
		{500, `{"message":"unexpectedly high load, please try again"}`},
		{400, `{"message":"Something else."}`},
	} {
		backend, _ := stepBackend(&bodyLog{}, rejectWith(tc.status, tc.body))
		streamTestSetup(t, backend)
		rec, status := nonStreamOnce(t)
		if status != tc.status || rec.Code != tc.status || !strings.Contains(rec.Body.String(), `"api_error"`) {
			t.Errorf("Kiro's %d: answer = %d (returned %d) %s, want the same status and an api_error", tc.status, rec.Code, status, rec.Body.String())
		}
	}
}
