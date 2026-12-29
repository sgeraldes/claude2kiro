package main

import (
	"net/http"
	"strings"
)

// loggedHeaderLimit bounds, in bytes, what the log keeps of a header.
const loggedHeaderLimit = 300

// loggedHeaders returns the headers of a request that its log line shows, as
// name="value" fields, and "" when it has none of them. It is a list of what to
// log, so a credential (Authorization, X-Api-Key) never gets there.
//
// The log viewer takes the first " | " of a line as the start of the body, so a
// "|" inside a value is written as its Go escape.
func loggedHeaders(h http.Header) string {
	var fields []string
	for _, f := range []struct{ name, header string }{
		{"beta", "Anthropic-Beta"},
		{"origin", "Origin"},
		{"ua", "User-Agent"},
	} {
		if value := strings.Join(h.Values(f.header), ", "); value != "" {
			quoted := quoteCut(value, loggedHeaderLimit)
			fields = append(fields, f.name+"="+strings.ReplaceAll(quoted, "|", `\x7c`))
		}
	}
	return strings.Join(fields, " ")
}
