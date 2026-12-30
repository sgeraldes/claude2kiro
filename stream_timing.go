package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// streamTiming records what the proxy observed. Milestones are elapsed from
// HTTP request entry, and upstream dispatches also have their own elapsed time
// to headers. The body timestamp is the first positive Read on a 200 response.
type streamTiming struct {
	start, handlerStart, queued, queueEnd              time.Time
	acceptedHeaders, firstByte, firstFrame             time.Time
	firstContent, firstDelta, clientStart, clientDelta time.Time
	attempts                                           []streamAttemptTiming
	outcome                                            string
}

type streamAttemptTiming struct {
	recovery             int
	dispatched, returned time.Time
	status               int // zero when Do returned without headers
}

func (t *streamTiming) dispatch(r *http.Request, recovery int) (*http.Response, error) {
	a := streamAttemptTiming{recovery: recovery, dispatched: time.Now()}
	resp, err := proxyHttpClient.Do(r)
	a.returned = time.Now()
	if err == nil {
		a.status = resp.StatusCode
		if a.status == http.StatusOK && t.acceptedHeaders.IsZero() {
			t.acceptedHeaders = a.returned
		}
	}
	t.attempts = append(t.attempts, a)
	return resp, err
}

type streamFirstByteReader struct {
	io.Reader
	firstByte *time.Time
}

func (r streamFirstByteReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 && r.firstByte.IsZero() {
		*r.firstByte = time.Now()
	}
	return n, err
}

func (t *streamTiming) summary(requestID string, status int, at time.Time, pings int, lastPing time.Time) string {
	elapsed := func(at time.Time) string { return streamElapsed(t.start, at) }
	dispatch := time.Time{}
	if len(t.attempts) > 0 {
		dispatch = t.attempts[0].dispatched
	}
	var attempts strings.Builder
	for i, a := range t.attempts {
		if i > 0 {
			attempts.WriteByte(',')
		}
		fmt.Fprintf(&attempts, "%d{recovery=%d dispatch=%s", i+1, a.recovery, elapsed(a.dispatched))
		if a.status == 0 {
			fmt.Fprintf(&attempts, " no_headers_after=%s}", streamElapsed(a.dispatched, a.returned))
		} else {
			fmt.Fprintf(&attempts, " status=%d headers_after=%s}", a.status, streamElapsed(a.dispatched, a.returned))
		}
	}
	return fmt.Sprintf("Stream timing request=%q elapsed_from=request_entry handler_start=%s preflight_end=%s queue_wait=%s first_dispatch=%s accepted_headers=%s first_upstream_byte=%s first_upstream_frame=%s first_translated_content=%s first_translated_delta=%s client_message_start=%s first_client_delta=%s keepalive_pings=%d last_keepalive_ping=%s end=%s outcome=%s client_status=%d attempts=[%s]",
		requestID, elapsed(t.handlerStart), elapsed(t.queued), streamElapsed(t.queued, t.queueEnd), elapsed(dispatch), elapsed(t.acceptedHeaders),
		elapsed(t.firstByte), elapsed(t.firstFrame), elapsed(t.firstContent), elapsed(t.firstDelta),
		elapsed(t.clientStart), elapsed(t.clientDelta), pings, elapsed(lastPing), elapsed(at), t.outcome, status, attempts.String())
}

func streamElapsed(from, to time.Time) string {
	if from.IsZero() || to.IsZero() {
		return "-"
	}
	return to.Sub(from).Round(time.Millisecond).String()
}
