package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

const streamRequestBody = `{"model":"claude-sonnet-4-5","max_tokens":10,"stream":true,"messages":[{"role":"user","content":"hi"}]}`

// postMessages sends one /v1/messages request through the mux on a real HTTP
// connection, so the status and headers are the ones that went out. It comes
// from Claude Desktop's origin.
func postMessages(t *testing.T, lg *logger.Logger, body string) (*http.Response, string) {
	t.Helper()
	proxy := httptest.NewServer(buildServerMux(lg))
	defer proxy.Close()
	req, err := http.NewRequest(http.MethodPost, proxy.URL+"/v1/messages", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", desktopOrigin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(answer)
}

// loggedStatus is the status of the only response the log recorded.
func loggedStatus(t *testing.T, lg *logger.Logger) int {
	t.Helper()
	var statuses []int
	for _, e := range lg.GetEntries() {
		if e.Type == logger.LogTypeRes {
			statuses = append(statuses, e.Status)
		}
	}
	if len(statuses) != 1 {
		t.Fatalf("logged response statuses = %v, want one", statuses)
	}
	return statuses[0]
}

// assertPlainError checks that an error went out as an HTTP 400 with the
// Anthropic envelope and nothing of a stream, and returns its message.
func assertPlainError(t *testing.T, status int, header http.Header, body string) string {
	t.Helper()
	if status != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", status)
	}
	if ct := header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if cc := header.Get("Cache-Control"); cc != "" {
		t.Errorf("Cache-Control = %q, want none", cc)
	}
	assertCORS(t, header, desktopOrigin)
	var got struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	// Unmarshal fails on anything around the envelope, an SSE event included.
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	if got.Type != "error" || got.Error.Type != "invalid_request_error" {
		t.Errorf("envelope = %+v, want an invalid_request_error", got)
	}
	return got.Error.Message
}

func rejectWith(status int, body string) step {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

// An error the client must not resend goes out as a real 400 when nothing was
// written before it, and the log records that status.
func TestStreamFirstErrorIsAnHTTP400(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reject step
		want   string
	}{
		{"context exceeded", rejectAsTooLong, "prompt is too long: "},
		{"unknown model", rejectWith(400, `{"message":"Invalid model.","reason":"INVALID_MODEL_ID"}`), "isn't available"},
		{"invalid body", rejectWith(400, `{"message":"Invalid tool use format.","reason":"REQUEST_BODY_INVALID"}`), "Invalid tool use format"},
		{"access denied", rejectWith(403, accessDeniedBody), "not authorized"},
		{"reasoning signature", rejectWith(400, signatureInvalidBody), "reasoning signature"},
		{"no credits left", rejectWith(402, `{"message":"limit","reason":"MONTHLY_REQUEST_COUNT"}`), "MONTHLY_REQUEST_COUNT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend, _ := stepBackend(&bodyLog{}, tc.reject)
			streamTestSetup(t, backend)
			lg := logger.NewLogger(50)
			resp, body := postMessages(t, lg, streamRequestBody)
			if msg := assertPlainError(t, resp.StatusCode, resp.Header, body); !strings.Contains(msg, tc.want) {
				t.Errorf("message = %q, want it to contain %q", msg, tc.want)
			}
			if got := loggedStatus(t, lg); got != http.StatusBadRequest {
				t.Errorf("logged status = %d, want 400", got)
			}
		})
	}
}

// Once the stream has started the status is already out: the same rejection,
// of the recovery request, rides in an SSE event.
func TestStreamErrorAfterTheStartIsAnEvent(t *testing.T) {
	withRecoveredStore(t)
	backend, _ := stepBackend(&bodyLog{}, cutAfter(frameToolStart), rejectAsTooLong)
	streamTestSetup(t, backend)
	withRecovery(t, true)
	lg := logger.NewLogger(50)

	resp, body := postMessages(t, lg, streamRequestBody)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Errorf("answer = %d %q, want a 200 event stream", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !strings.HasPrefix(body, "event: message_start\n") || !strings.Contains(body, "event: error\ndata: ") || !strings.Contains(body, "prompt is too long: ") {
		t.Errorf("want message_start and then an error event; body:\n%s", body)
	}
	if got := loggedStatus(t, lg); got != http.StatusOK {
		t.Errorf("logged status = %d, want 200", got)
	}
}

// A ping starts the stream too: an error after it is an event.
func TestStreamErrorAfterAPingIsAnEvent(t *testing.T) {
	pinged := make(chan struct{})
	streamTestSetup(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-pinged:
		case <-time.After(30 * time.Second): // no ping came; the test fails below
		}
		rejectAsTooLong(w)
	})
	withKeepaliveInterval(t, 20*time.Millisecond)
	lg := logger.NewLogger(50)
	proxy := httptest.NewServer(buildServerMux(lg))
	defer proxy.Close()

	resp, err := http.Post(proxy.URL+"/v1/messages", "application/json", strings.NewReader(streamRequestBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make([]byte, len(sseKeepalivePing))
	if _, err := io.ReadFull(resp.Body, first); err != nil {
		t.Fatalf("no ping arrived: %v", err)
	}
	close(pinged) // the client has the ping; now the backend rejects
	rest, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	body := string(first) + string(rest)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(body, sseKeepalivePing) || !strings.Contains(body, "event: error\ndata: ") {
		t.Errorf("answer = %d, want a 200 with pings and an error event; body:\n%s", resp.StatusCode, body)
	}
	if got := loggedStatus(t, lg); got != http.StatusOK {
		t.Errorf("logged status = %d, want 200", got)
	}
}

// A retryable error keeps going out as an event, first or not.
func TestStreamRetryableErrorIsStillAnEvent(t *testing.T) {
	for name, reject := range map[string]step{
		"500":                    rejectWith(500, `{"message":"boom"}`),
		"empty 403":              rejectWith(403, ``),
		"HTML 403":               rejectWith(403, htmlForbidden),
		"expired security token": rejectWith(403, `{"message":"The security token included in the request is expired"}`),
	} {
		t.Run(name, func(t *testing.T) {
			backend, _ := stepBackend(&bodyLog{}, reject)
			streamTestSetup(t, backend)
			lg := logger.NewLogger(50)

			resp, body := postMessages(t, lg, streamRequestBody)
			if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
				t.Errorf("answer = %d %q, want a 200 event stream", resp.StatusCode, resp.Header.Get("Content-Type"))
			}
			assertStreamFailed(t, body)
			if got := loggedStatus(t, lg); got != http.StatusOK {
				t.Errorf("logged status = %d, want 200", got)
			}
			// Only a rejected token is explained as one.
			if explained := strings.Contains(body, "bearer token"); explained != (name == "expired security token") {
				t.Errorf("the error blames the token = %v; body:\n%s", explained, body)
			}
		})
	}
}

// Nothing follows an error that went out as the whole response: no ping, no
// event, no second error.
func TestKeepaliveWriterWritesNothingAfterAnErrorResponse(t *testing.T) {
	rec := newLiveRecorder()
	k := newKeepaliveWriter(rec, 0, nil)
	const envelope = `{"type":"error"}`
	if !k.writeError(http.StatusBadRequest, []byte(envelope)) {
		t.Fatal("writeError refused although nothing was written")
	}
	k.pingIfSilent(0) // a ping that is due
	if _, err := k.Write([]byte("event: late\n\n")); err == nil {
		t.Error("a write after the error response must fail")
	}
	k.WriteHeader(http.StatusOK)
	if k.writeError(http.StatusBadRequest, []byte(envelope)) {
		t.Error("a second writeError must be refused")
	}
	if got := rec.String(); got != envelope {
		t.Errorf("body = %q, want only %q", got, envelope)
	}
	if got := k.sentStatus(); got != http.StatusBadRequest {
		t.Errorf("sentStatus() = %d, want 400", got)
	}
}

// Whatever commits the response's status closes the door to an error response.
func TestKeepaliveWriterErrorResponseOnlyBeforeTheStream(t *testing.T) {
	for name, start := range map[string]func(*keepaliveWriter){
		"event":  func(k *keepaliveWriter) { io.WriteString(k, "event: x\n\n") },
		"ping":   func(k *keepaliveWriter) { k.pingIfSilent(0) },
		"header": func(k *keepaliveWriter) { k.WriteHeader(http.StatusOK) },
		"flush":  func(k *keepaliveWriter) { k.Flush() },
	} {
		rec := newLiveRecorder()
		k := newKeepaliveWriter(rec, 0, nil)
		start(k)
		before := rec.String()
		if k.writeError(http.StatusBadRequest, []byte("{}")) || rec.String() != before {
			t.Errorf("%s: writeError wrote an error response over a started stream", name)
		}
		if got := k.sentStatus(); got != http.StatusOK {
			t.Errorf("%s: sentStatus() = %d, want 200", name, got)
		}
	}
}

// A client that left before anything was written got no status; the log says so
// with the code the non-streaming path uses.
func TestStreamStatusWhenTheClientLeavesFirst(t *testing.T) {
	arrived := make(chan struct{})
	streamTestSetup(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(arrived)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	withKeepaliveInterval(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-arrived; cancel() }()

	lg := logger.NewLogger(50)
	_, status := handleStreamRequestCtx(ctx, newLiveRecorder(), testRequest(), lg, "sess", "req", nil)
	timing := streamTimingLine(t, lg)
	if timingField(t, timing, "outcome") != "cancelled" || timingField(t, timing, "client_message_start") != "-" {
		t.Errorf("unexpected timing for cancelled stream: %s", timing)
	}
	if status != statusClientClosedRequest {
		t.Errorf("status = %d, want %d", status, statusClientClosedRequest)
	}
}
