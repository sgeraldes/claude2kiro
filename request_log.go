package main

import (
	"net/http"
	"strings"
)

// loggedHeaderLimit bounds, in bytes, what the log keeps of a header. The betas
// have their own limit: Claude Code sends a long list of them, and the one being
// looked for can be the last.
const (
	loggedHeaderLimit = 300
	loggedBetaLimit   = 2000
)

// capabilities names what this build can do that a program relying on it has to
// know beforehand. `doctor --json` lists them for the binary, and /health for the
// proxy that is running, in capabilitiesHeader.
var capabilities = []string{
	"request-log-headers", // the request's log line has the fields of loggedHeaders
}

const capabilitiesHeader = "X-Claude2Kiro-Capabilities"

// loggedHeaders returns the headers of a request that its log line shows, as
// name="value" fields, and "" when it has none of them. It is a list of what to
// log, so a credential (Authorization, X-Api-Key) never gets there.
//
// The log viewer takes the first " | " of a line as the start of the body, so a
// "|" inside a value is written as its Go escape.
func loggedHeaders(r *http.Request) string {
	header := func(name string) string { return strings.Join(r.Header.Values(name), ", ") }
	var fields []string
	for _, f := range []struct {
		name, value string
		limit       int
	}{
		{"beta", header("Anthropic-Beta"), loggedBetaLimit},
		{"origin", header("Origin"), loggedHeaderLimit},
		{"host", r.Host, loggedHeaderLimit}, // net/http takes it out of Header
		{"ua", header("User-Agent"), loggedHeaderLimit},
	} {
		if f.value != "" {
			quoted := quoteCut(f.value, f.limit)
			fields = append(fields, f.name+"="+strings.ReplaceAll(quoted, "|", `\x7c`))
		}
	}
	return strings.Join(fields, " ")
}
