package logtext

import (
	"strings"
	"testing"
)

func TestFieldRoundTrip(t *testing.T) {
	const limit = 20
	for _, tc := range []struct{ name, value, field, back string }{
		{"empty", "", `""`, ""},
		{"plain", "auto", `"auto"`, "auto"},
		{"separators", "a | b] x:y", `"a \x7c b] x:y"`, "a | b] x:y"},
		{"escaped separator", `\|`, `"\\\x7c"`, `\|`},
		{"control characters", "a\"b\r\n\x1b[31m", `"a\"b\r\n\x1b[31m"`, "a\"b\r\n\x1b[31m"},
		{"line separators", "a\u2028b\u0085", `"a\u2028b\u0085"`, "a\u2028b\u0085"},
		{"invalid UTF-8", "a\xff\xc3", `"a\xff\xc3"`, "a\xff\xc3"},
		{"at the limit", strings.Repeat("x", limit), `"` + strings.Repeat("x", limit) + `"`, strings.Repeat("x", limit)},
		{"cut", strings.Repeat("x", limit+1), `"` + strings.Repeat("x", limit) + `"… (cut)`, strings.Repeat("x", limit)},
		{"cut on a rune", strings.Repeat("x", limit-1) + "ñ", `"` + strings.Repeat("x", limit-1) + `"… (cut)`, strings.Repeat("x", limit-1)},
	} {
		got := Field(tc.value, limit)
		if got != tc.field {
			t.Errorf("%s: Field = %s, want %s", tc.name, got, tc.field)
		}
		if strings.Contains(got, "|") {
			t.Errorf("%s: %s has a separator", tc.name, got)
		}
		value, rest, ok := ReadField(got + ` next="1"`)
		if value != tc.back || rest != ` next="1"` || !ok {
			t.Errorf("%s: ReadField = %q, %q, %v; want %q", tc.name, value, rest, ok, tc.back)
		}
	}
	for _, s := range []string{"", "auto", "`auto`", "'a'", `"open`} {
		if value, rest, ok := ReadField(s); ok || value != "" || rest != s {
			t.Errorf("ReadField(%s) = %q, %q, %v; want it untouched", s, value, rest, ok)
		}
	}
}
