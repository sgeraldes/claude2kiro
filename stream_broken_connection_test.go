package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// failingWriter is a ResponseWriter on a broken connection: writes, or the
// flushes after them, fail while the matching field is set.
type failingWriter struct {
	*liveRecorder
	failWrite, failFlush bool
	writes               int
}

func (f *failingWriter) Write(p []byte) (int, error) {
	f.writes++
	if f.failWrite {
		return 0, io.ErrClosedPipe
	}
	return f.liveRecorder.Write(p)
}

func (f *failingWriter) FlushError() error {
	if f.failFlush {
		return io.ErrClosedPipe
	}
	return nil
}

// brokenConnections are the two ways the first thing sent can fail: net/http
// buffers a small write, so a broken connection often shows only in the flush.
func brokenConnections() map[string]*failingWriter {
	return map[string]*failingWriter{
		"write fails": {liveRecorder: newLiveRecorder(), failWrite: true},
		"flush fails": {liveRecorder: newLiveRecorder(), failFlush: true},
	}
}

// A first write or flush that fails gave the client no status.
func TestKeepaliveWriterFailedStartSendsNoStatus(t *testing.T) {
	for start, send := range map[string]func(*keepaliveWriter){
		"event": func(k *keepaliveWriter) { io.WriteString(k, "event: x\n\n"); k.Flush() },
		"ping":  func(k *keepaliveWriter) { k.pingIfSilent(0) },
	} {
		for name, w := range brokenConnections() {
			k := newKeepaliveWriter(w, 0, nil)
			send(k)
			if got := k.sentStatus(); got != 0 {
				t.Errorf("%s, %s: sentStatus() = %d, want 0", start, name, got)
			}
		}
	}
}

// A connection that breaks later does not take back the status the client got.
func TestKeepaliveWriterKeepsTheStatusOfAStartedStream(t *testing.T) {
	w := &failingWriter{liveRecorder: newLiveRecorder()}
	k := newKeepaliveWriter(w, 0, nil)
	k.pingIfSilent(0)
	w.failWrite = true
	k.pingIfSilent(0)
	if got := k.sentStatus(); got != http.StatusOK || !k.gone {
		t.Errorf("sentStatus() = %d, gone = %v; want 200 and the client gone", got, k.gone)
	}
}

// A write larger than net/http's buffer reaches the client without a flush. If
// the next write fails before any flush, the status is taken back all the same
// (see markGone).
func TestKeepaliveWriterForgetsAStatusItNeverFlushed(t *testing.T) {
	w := &failingWriter{liveRecorder: newLiveRecorder()}
	k := newKeepaliveWriter(w, 0, nil)
	if _, err := io.WriteString(k, "data: "+strings.Repeat("x", 64<<10)+"\n\n"); err != nil {
		t.Fatal(err)
	}
	if got := k.sentStatus(); got != http.StatusOK {
		t.Fatalf("sentStatus() after a write = %d, want 200", got)
	}
	w.failWrite = true
	if _, err := io.WriteString(k, "data: y\n\n"); err == nil {
		t.Fatal("the second write must fail")
	}
	if got := k.sentStatus(); got != 0 || !k.gone {
		t.Errorf("sentStatus() = %d, gone = %v; want 0 and the client gone", got, k.gone)
	}
}

// An error response that did not go out still takes the response, so the
// caller adds nothing to it, and leaves no status.
func TestKeepaliveWriterFailedErrorResponse(t *testing.T) {
	for name, w := range brokenConnections() {
		gone := 0
		k := newKeepaliveWriter(w, 0, func() { gone++ })
		if !k.writeError(http.StatusBadRequest, []byte("{}")) {
			t.Errorf("%s: writeError = false, want true: the response is taken", name)
		}
		if got := k.sentStatus(); got != 0 || gone != 1 {
			t.Errorf("%s: sentStatus() = %d, onGone calls = %d; want 0 and 1", name, got, gone)
		}
		k.pingIfSilent(0)
		k.Flush()
		if _, err := k.Write([]byte("event: late\n\n")); err == nil || w.writes != 1 {
			t.Errorf("%s: write error = %v after %d writes, want an error and only the first write", name, err, w.writes)
		}
	}
}

// A request whose first write failed is logged as 499, whether an answer or an
// error was on its way.
func TestStreamStatusWhenTheFirstWriteFails(t *testing.T) {
	for what, answer := range map[string]step{
		"answer": answerWith(`{"content":"Hello"}`, `{"stopReason":"END_TURN"}`),
		"error":  rejectAsTooLong,
	} {
		for name, w := range brokenConnections() {
			t.Run(what+", "+name, func(t *testing.T) {
				backend, _ := stepBackend(&bodyLog{}, answer)
				streamTestSetup(t, backend)
				withKeepaliveInterval(t, 0)
				_, status := handleStreamRequestCtx(context.Background(), w, testRequest(), logger.NewLogger(50), "sess", "req", nil)
				if status != statusClientClosedRequest || w.writes != 1 {
					t.Errorf("status = %d after %d writes, want %d after 1", status, w.writes, statusClientClosedRequest)
				}
			})
		}
	}
}
