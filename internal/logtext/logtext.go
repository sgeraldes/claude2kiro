// Package logtext writes text a client chose into a log line or an error
// message, so that it cannot act on a terminal nor pass for another line or
// another field.
package logtext

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// cutMark follows the closing quote of a value that was cut.
const cutMark = "… (cut)"

// Cut returns the first limit bytes of s, or fewer to end on a rune boundary.
func Cut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

// Quote quotes a value, cut to limit bytes and with whatever a terminal or a
// log would act on escaped.
func Quote(value string, limit int) string {
	short := Cut(value, limit)
	if short != value {
		return strconv.Quote(short) + cutMark
	}
	return strconv.Quote(short)
}

// Field is Quote for a line of the log. The first " | " of a line starts the
// body, so a "|" is written as its Go escape.
func Field(value string, limit int) string {
	return strings.ReplaceAll(Quote(value, limit), "|", `\x7c`)
}

// ReadField reads the value Field wrote at the start of s, and what follows it.
// ok is false when s does not start with one. A value that was cut comes back
// without the mark.
func ReadField(s string) (value, rest string, ok bool) {
	quoted, err := strconv.QuotedPrefix(s)
	if err != nil || quoted[0] != '"' {
		return "", s, false
	}
	value, err = strconv.Unquote(quoted)
	if err != nil {
		return "", s, false
	}
	return value, strings.TrimPrefix(s[len(quoted):], cutMark), true
}
