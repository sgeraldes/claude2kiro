package main

import (
	"errors"
	"net/http"
	"sync"
	"time"
)

// How long a streaming response may stay silent before the proxy pings the
// client is network.stream_keepalive_interval (default 15s, 0 = no pings). The
// backend can spend minutes before its first byte; a client that hears nothing
// for that long gives up and resends the whole request while the first one is
// still running.

const sseKeepalivePing = "event: ping\ndata: {\"type\":\"ping\"}\n\n"

// defaultStreamWriteTimeout bounds each write (and flush) of a streaming
// response. The servers have no global write timeout, which would cut long
// streams; without a per-write bound a client that stops reading without
// closing would block a write, and with it the handler, forever.
const defaultStreamWriteTimeout = 60 * time.Second

// streamWriteTimeout is defaultStreamWriteTimeout; tests shorten it.
var streamWriteTimeout = defaultStreamWriteTimeout

// errStreamClientGone is returned by writes after one write failed.
var errStreamClientGone = errors.New("stream client gone: an earlier write failed")

// errResponseEnded is returned by writes after writeError answered the request.
var errResponseEnded = errors.New("the response already ended with an error")

// keepaliveWriter is the ResponseWriter of a streaming response. It serializes
// every write and, from its own goroutine, writes a ping whenever nothing has
// been written for the interval. Every write and flush runs under a write
// deadline of streamWriteTimeout. The first write or flush that fails (the
// deadline passed, or the connection broke) marks the client gone: onGone is
// called once and nothing more is written. Callers must write whole SSE frames
// in one Write, and must call stop before the handler returns. Until something
// is written the response can still be a plain HTTP error (writeError).
type keepaliveWriter struct {
	mu           sync.Mutex
	w            http.ResponseWriter
	rc           *http.ResponseController
	writeTimeout time.Duration
	onGone       func()
	gone         bool
	status       int  // the status the client got, 0 while nothing was sent
	flushed      bool // a flush succeeded, so the status left the buffers
	ended        bool // writeError took the response; nothing more may be written
	lastWrite    time.Time
	pingCount    int       // successful timer pings
	lastPing     time.Time // last successful timer ping flush

	done     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

func newKeepaliveWriter(w http.ResponseWriter, interval time.Duration, onGone func()) *keepaliveWriter {
	k := &keepaliveWriter{
		w:            w,
		rc:           http.NewResponseController(w),
		writeTimeout: streamWriteTimeout,
		onGone:       onGone,
		lastWrite:    time.Now(),
		done:         make(chan struct{}),
	}
	if interval > 0 {
		k.wg.Add(1)
		go k.pingLoop(interval)
	}
	return k
}

func (k *keepaliveWriter) Header() http.Header { return k.w.Header() }

func (k *keepaliveWriter) WriteHeader(status int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.ended {
		return
	}
	k.commit(status)
	k.w.WriteHeader(status)
}

func (k *keepaliveWriter) Write(p []byte) (int, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.gone {
		return 0, errStreamClientGone
	}
	if k.ended {
		return 0, errResponseEnded
	}
	k.lastWrite = time.Now()
	return k.writeLocked(p)
}

// writeError answers the request with a plain HTTP error, a JSON body instead
// of an event stream, when nothing has been sent yet. It runs under the lock
// the pings take, so a ping goes out either before it, and then the stream has
// started and this returns false, or never. True means the response is taken:
// the error went out, or its write failed and the client is gone (sentStatus
// is then 0). Either way the caller must not send an SSE event after it.
func (k *keepaliveWriter) writeError(status int, body []byte) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.gone || k.status != 0 {
		return false
	}
	k.ended = true
	h := k.w.Header()
	h.Set("Content-Type", "application/json")
	h.Del("Cache-Control")
	h.Del("Connection")
	k.commit(status)
	k.w.WriteHeader(status)
	// A failed write marks the client gone, as for a ping, and that takes the
	// status back.
	if _, err := k.writeLocked(body); err == nil {
		k.flushLocked()
	}
	return true
}

// sentStatus is the HTTP status the client got, 0 when nothing was sent.
func (k *keepaliveWriter) sentStatus() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.status
}

// commit records the status of the first thing sent; later ones do not change
// what the client got. Callers hold mu.
func (k *keepaliveWriter) commit(status int) {
	if k.status == 0 {
		k.status = status
	}
}

func (k *keepaliveWriter) Flush() { k.flush() }

func (k *keepaliveWriter) flush() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.flushLocked()
}

// writeLocked writes p under the write deadline. Callers hold mu.
func (k *keepaliveWriter) writeLocked(p []byte) (int, error) {
	if !k.setDeadline(time.Now().Add(k.writeTimeout)) {
		return 0, errStreamClientGone
	}
	n, err := k.w.Write(p)
	if err != nil {
		k.markGone()
		return n, err
	}
	k.commit(http.StatusOK)
	k.setDeadline(time.Time{})
	return n, nil
}

// flushLocked flushes under the write deadline. Callers hold mu.
func (k *keepaliveWriter) flushLocked() bool {
	if k.gone || !k.setDeadline(time.Now().Add(k.writeTimeout)) {
		return false
	}
	if err := k.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		k.markGone()
		return false
	}
	k.commit(http.StatusOK) // a flush sends the headers
	k.flushed = true
	k.setDeadline(time.Time{})
	return true
}

// setDeadline sets (or, with the zero time, clears) the write deadline and
// reports whether writing may go on. A writer without deadlines (a test
// recorder) answers http.ErrNotSupported, which is ignored; any other error
// means the connection is unusable, so the client is gone. Callers hold mu.
func (k *keepaliveWriter) setDeadline(t time.Time) bool {
	if err := k.rc.SetWriteDeadline(t); err != nil && !errors.Is(err, http.ErrNotSupported) {
		k.markGone()
		return false
	}
	return true
}

// markGone records that the client is unreachable and tells the handler once.
// A status that was never flushed did not reach the client, so it is taken
// back: net/http buffers a small write, and only its flush shows the broken
// connection. A write larger than that buffer goes out at once, so when the next
// write fails before any flush, the log says 499 although the client may have
// received a 200. That is accepted: every event is flushed right after it is
// written, the client is gone either way, and net/http does not tell how much
// of the buffer went out. Callers hold mu.
func (k *keepaliveWriter) markGone() {
	if k.gone {
		return
	}
	k.gone = true
	if !k.flushed {
		k.status = 0
	}
	if k.onGone != nil {
		k.onGone()
	}
}

// stop ends the ping goroutine and waits for it, so nothing is written to the
// response after the handler returns. Calling it again does nothing.
func (k *keepaliveWriter) stop() {
	k.stopOnce.Do(func() { close(k.done) })
	k.wg.Wait()
}

func (k *keepaliveWriter) pingLoop(interval time.Duration) {
	defer k.wg.Done()
	// Checking twice per interval keeps the longest silence under 1.5 intervals.
	ticker := time.NewTicker(interval / 2)
	defer ticker.Stop()
	for {
		select {
		case <-k.done:
			return
		case <-ticker.C:
			k.pingIfSilent(interval)
		}
	}
}

func (k *keepaliveWriter) pingIfSilent(interval time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.gone || k.ended || time.Since(k.lastWrite) < interval {
		return
	}
	k.lastWrite = time.Now()
	// A failed write marks the client gone (writeLocked); the handler learns
	// that through onGone, so there is nothing to do with the error here.
	if _, err := k.writeLocked([]byte(sseKeepalivePing)); err == nil && k.flushLocked() {
		k.pingCount++
		k.lastPing = time.Now()
	}
}
