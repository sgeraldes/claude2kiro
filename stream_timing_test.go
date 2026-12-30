package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

func streamTimingLine(t *testing.T, lg *logger.Logger) string {
	t.Helper()
	for _, entry := range lg.GetEntries() {
		if strings.HasPrefix(entry.Body, "Stream timing ") {
			return entry.Body
		}
	}
	t.Fatal("missing stream timing summary")
	return ""
}

func timingField(t *testing.T, line, name string) string {
	t.Helper()
	for _, field := range strings.Fields(line) {
		if value, ok := strings.CutPrefix(field, name+"="); ok {
			return value
		}
	}
	t.Fatalf("missing %s in %s", name, line)
	return ""
}

func TestStreamStartsOnAcceptedHeadersBeforeBackendBody(t *testing.T) {
	release := make(chan struct{})
	streamTestSetup(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-release:
			w.Write(cwFrame(`{"content":"VISIBLE_CONTENT"}`))
		case <-r.Context().Done():
		}
	})
	withKeepaliveInterval(t, 0)
	lg := logger.NewLogger(50)
	proxy := httptest.NewServer(buildServerMux(lg))
	defer proxy.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, proxy.URL+"/v1/messages", strings.NewReader(streamRequestBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body := bufio.NewReader(resp.Body)
	event, err := body.ReadString('\n')
	if event != "event: message_start\n" || err != nil {
		t.Fatalf("first event before releasing body = %q, %v", event, err)
	}
	data, err := body.ReadString('\n')
	if err != nil || !strings.Contains(data, `"id":"msg_`) || !strings.Contains(data, `"input_tokens":`) {
		t.Fatalf("message_start data = %q, %v", data, err)
	}
	close(release)
	rest, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rest), "VISIBLE_CONTENT") || !strings.Contains(string(rest), "event: message_stop") ||
		strings.Contains(string(rest), "event: message_start") {
		t.Fatalf("unexpected stream after message_start: %s", rest)
	}

	timing := streamTimingLine(t, lg)
	for _, field := range []string{"preflight_end", "first_dispatch", "accepted_headers", "client_message_start",
		"first_upstream_byte", "first_upstream_frame", "first_translated_content", "first_translated_delta", "first_client_delta", "end"} {
		if _, err := time.ParseDuration(timingField(t, timing, field)); err != nil {
			t.Errorf("expected a duration for %s in %s", field, timing)
		}
	}
	if strings.Contains(timing, "VISIBLE_CONTENT") || timingField(t, timing, "outcome") != "complete" {
		t.Fatalf("unexpected stream timing: %s", timing)
	}
}

func TestStreamDoesNotStartOnRejectedRetry(t *testing.T) {
	retried := make(chan struct{})
	release := make(chan struct{})
	backend, _ := stepBackend(&bodyLog{}, rejectWith(http.StatusServiceUnavailable, `{"message":"overloaded"}`),
		func(w http.ResponseWriter) {
			close(retried)
			<-release
			w.Write(cwFrame(`{"content":"RETRY_OK"}`))
		})
	streamTestSetup(t, backend)
	defer close(release)
	withKeepaliveInterval(t, 0)

	rec := newLiveRecorder()
	lg := logger.NewLogger(50)
	done := make(chan struct{})
	go func() {
		handleStreamRequestWithLogger(rec, testRequest(), lg, "sess", "req", nil)
		close(done)
	}()
	select {
	case <-retried:
		if body := rec.String(); body != "" {
			t.Errorf("received client data before the retry was accepted: %q", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backend did not receive the retry")
	}
	// Unblock the backend now and wait for the handler before changing config.
	release <- struct{}{}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not finish")
	}
	if body := rec.String(); strings.Count(body, "event: message_start\n") != 1 || !strings.Contains(body, "RETRY_OK") {
		t.Fatalf("unexpected client stream: %s", body)
	}
	timing := streamTimingLine(t, lg)
	for _, want := range []string{"1{recovery=0", "status=503", "2{recovery=0", "status=200", "outcome=complete"} {
		if !strings.Contains(timing, want) {
			t.Errorf("timing lacks %q: %s", want, timing)
		}
	}
}

func TestStreamTimingSeparatesReasoningFramesFromContent(t *testing.T) {
	for _, tc := range []struct {
		name, payload, wantFrame, outcome string
	}{
		{"reasoning only", `{"text":"PRIVATE_REASONING"}`, "present", "empty_response"},
		{"partial frame", `{"content":"PARTIAL_CONTENT"}`, "-", "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			streamTestSetup(t, func(w http.ResponseWriter, r *http.Request) {
				frame := cwFrame(tc.payload)
				if tc.wantFrame == "-" {
					frame = frame[:3]
				}
				w.Write(frame)
			})
			withKeepaliveInterval(t, 0)
			withRecovery(t, false)
			lg := logger.NewLogger(50)
			handleStreamRequestWithLogger(newLiveRecorder(), testRequest(), lg, "sess", "req", nil)

			timing := streamTimingLine(t, lg)
			for _, field := range []string{"first_translated_content", "first_translated_delta", "first_client_delta"} {
				if got := timingField(t, timing, field); got != "-" {
					t.Errorf("%s = %s, want absent", field, got)
				}
			}
			if got := timingField(t, timing, "first_upstream_byte"); got == "-" {
				t.Error("want first upstream byte")
			}
			if got := timingField(t, timing, "first_upstream_frame"); (got == "-") != (tc.wantFrame == "-") {
				t.Errorf("first_upstream_frame = %s, want %s", got, tc.wantFrame)
			}
			if strings.Contains(timing, tc.payload) || strings.Contains(timing, "PRIVATE_REASONING") ||
				timingField(t, timing, "outcome") != tc.outcome {
				t.Errorf("unexpected stream timing: %s", timing)
			}
		})
	}
}

func TestKeepaliveWriterCountsOnlyFlushedTimerPings(t *testing.T) {
	w := &failingWriter{liveRecorder: newLiveRecorder()}
	k := newKeepaliveWriter(w, 0, nil)
	defer k.stop()

	k.pingIfSilent(0)
	last := k.lastPing
	if k.pingCount != 1 || last.IsZero() {
		t.Fatalf("successful ping not recorded: count=%d last=%s", k.pingCount, last)
	}

	w.failFlush = true
	k.pingIfSilent(0)
	if k.pingCount != 1 || k.lastPing != last {
		t.Fatalf("failed ping was counted: count=%d last=%s", k.pingCount, k.lastPing)
	}
}
