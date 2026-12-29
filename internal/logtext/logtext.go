// Package logtext writes text a client chose into a log line or an error
// message, so that it cannot act on a terminal nor pass for another line or
// another field.
package logtext

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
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

// Text escapes, in a text that is shown without quotes, what a terminal would
// act on: control characters other than a line break and a tab, and the ones that
// change the writing direction. The escapes are those of JSON, so a JSON text
// stays valid. Applying it twice changes nothing.
func Text(s string) string {
	if strings.IndexFunc(s, acts) < 0 && utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for _, r := range strings.ReplaceAll(s, "\r\n", "\n") {
		if acts(r) {
			fmt.Fprintf(&b, `\u%04x`, r)
		} else {
			b.WriteRune(r) // U+FFFD for a byte that is not UTF-8
		}
	}
	return b.String()
}

func acts(r rune) bool {
	return unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Bidi_Control, r)
}

// Decoded applies Text to every string of a decoded JSON value, keys included.
func Decoded(v any) any {
	switch v := v.(type) {
	case string:
		return Text(v)
	case []any:
		for i := range v {
			v[i] = Decoded(v[i])
		}
	case map[string]any:
		for key, value := range v {
			clean := Text(key)
			if clean != key {
				delete(v, key)
			}
			v[clean] = Decoded(value)
		}
	}
	return v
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
