package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/profile"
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

// errorEnvelope decodes an Anthropic error.
func errorEnvelope(t *testing.T, raw string) (errType, message string) {
	t.Helper()
	var got struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil || got.Type != "error" {
		t.Fatalf("%q is not an error envelope: %v", raw, err)
	}
	return got.Error.Type, got.Error.Message
}

// streamedError is the envelope of the error event of a started stream.
func streamedError(t *testing.T, body string) string {
	t.Helper()
	start, data, found := strings.Cut(body, "event: error\ndata: ")
	if !found || !strings.HasPrefix(start, "event: message_start\n") {
		t.Fatalf("want a started stream and then an error event; body:\n%s", body)
	}
	return data
}

// The same rejection gives the client the same status, type and message with
// and without streaming, and the log the same status. The rejection of a
// recovery request gives them too, as an event when the stream has started.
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
			ask := func(t *testing.T, stream bool, steps ...step) (got answer) {
				t.Run(fmt.Sprintf("stream %v, %d steps", stream, len(steps)), func(t *testing.T) {
					withRecoveredStore(t)
					log := &bodyLog{}
					backend, _ := stepBackend(log, steps...)
					reasoningHandlerSetup(t, backend)
					withRecovery(t, true)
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
					if stream && len(steps) > 1 {
						body = streamedError(t, body)
					}
					got = answer{status: resp.StatusCode, logged: loggedStatus(t, lg), requests: len(log.all()), contentType: resp.Header.Get("Content-Type")}
					got.errType, got.message = errorEnvelope(t, body)
				})
				return got
			}

			streamed, plain := ask(t, true, tc.reject), ask(t, false, tc.reject)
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

			// The same rejection of the request that recovers a cut response.
			cut := cutAfter(frameToolStart)
			streamed, recovered := ask(t, true, cut, tc.reject), ask(t, false, cut, tc.reject)
			if streamed.message != recovered.message {
				t.Errorf("the messages of the recovery request differ:\nstream     %q\nnon-stream %q", streamed.message, recovered.message)
			}
			if streamed.status != http.StatusOK || streamed.logged != http.StatusOK || streamed.errType != plain.errType || streamed.requests != requests+1 {
				t.Errorf("recovery, stream: answer = %+v, want an invalid_request_error event on a 200 after %d requests", streamed, requests+1)
			}
			want := plain
			want.requests++
			if promptTooLong.MatchString(recovered.message) {
				want.message = recovered.message // it carries the size of its own request
			}
			if recovered != want {
				t.Errorf("recovery, non-stream:\ngot  %+v\nwant %+v", recovered, want)
			}
		})
	}
}

// A recovery request whose reasoning is rejected is resent once without it, as
// a first request is, and the answer goes on.
func TestRecoveryRequestIsResentWithoutRejectedReasoning(t *testing.T) {
	for name, run := range handlerRuns {
		t.Run(name, func(t *testing.T) {
			withRecoveredStore(t)
			log := &bodyLog{}
			backend, _ := stepBackend(log, cutAfter(frameToolStart), rejectWith(400, signatureInvalidBody), writtenAnswer)
			reasoningHandlerSetup(t, backend)
			withRecovery(t, true)
			rememberResponse(t, getKiroModelID(reasoningTestModel), toolAnswer("plan", "SIG-T", "tu_t")...)
			lg := logger.NewLogger(100)

			out := run(t, toolTurnRequest(reasoningTestModel, "tu_t"), lg)
			if !strings.Contains(out, "The file is written.") || strings.Contains(out, `"error"`) {
				t.Errorf("want the recovered answer, got:\n%s", out)
			}
			bodies := log.all()
			if len(bodies) != 3 || !strings.Contains(bodies[1], `"reasoningContent"`) || strings.Contains(bodies[2], `"reasoningContent"`) {
				t.Errorf("want a recovery request with reasoning and then one without; got %d requests:\n%s", len(bodies), strings.Join(bodies, "\n"))
			}
			if !loggedLine(lg, logger.LogTypeInf, "THINKING_SIGNATURE_INVALID", "without") {
				t.Errorf("no info line for the resend; entries: %+v", lg.GetEntries())
			}
		})
	}
}

// Any other failure of a recovery request stays one the client resends. That
// includes a 402 while another identity has credits: the proxy moves to it, so
// the resent request is served.
func TestRecoveryRequestOtherFailuresStayRetryable(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reject   step
		fallback bool
	}{
		{"throttled", rejectWith(429, `{"message":"slow down"}`), false},
		{"overloaded", rejectWith(500, `{"message":"unexpectedly high load, please try again"}`), false},
		{"unknown 400", rejectWith(400, `{"message":"Something else."}`), false},
		{"rejected bearer", rejectWith(403, `{"message":"The bearer token included in the request is invalid."}`), false},
		{"no credits, with a fallback", rejectWith(402, quotaBody), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := func(t *testing.T) {
				withRecoveredStore(t)
				backend, _ := stepBackend(&bodyLog{}, cutAfter(frameToolStart), tc.reject)
				streamTestSetup(t, backend)
				if tc.fallback {
					withIdentities(t, map[string]TokenData{"": primaryToken(), "kiro2": fallbackToken()})
					cfg := *config.Get()
					cfg.Auth.FallbackProfiles = []string{"kiro2"}
					withConfig(t, &cfg)
				}
				withRecovery(t, true)
			}
			check := func(t *testing.T, errType, want string) {
				t.Helper()
				if errType != want {
					t.Errorf("error type = %q, want %q", errType, want)
				}
				if tc.fallback && profile.Active() != "kiro2" {
					t.Errorf("active identity = %q, want kiro2", profile.Active())
				}
			}
			t.Run("stream", func(t *testing.T) {
				setup(t)
				errType, _ := errorEnvelope(t, streamedError(t, runStream(t, testRequest(), logger.NewLogger(50))))
				check(t, errType, "overloaded_error")
			})
			t.Run("non-stream", func(t *testing.T) {
				setup(t)
				rec, status := nonStreamOnce(t)
				if status != http.StatusBadGateway {
					t.Errorf("status = %d, want 502", status)
				}
				errType, _ := errorEnvelope(t, rec.Body.String())
				check(t, errType, "api_error")
			})
		})
	}
}

// A browser client can read every answer, with and without streaming.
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
