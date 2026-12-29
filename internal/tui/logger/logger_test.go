package logger

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"
)

func TestReplaceBase64WithPlaceholders(t *testing.T) {
	tests := []struct {
		name           string
		input          string
		maxSizeKB      int
		expectedSubstr string // substring we expect to find in the result
		shouldContain  bool   // whether base64 should be replaced
	}{
		{
			name:           "small base64 kept intact",
			input:          `{"data": "` + strings.Repeat("A", 100) + `"}`,
			maxSizeKB:      1024,
			expectedSubstr: strings.Repeat("A", 100),
			shouldContain:  true,
		},
		{
			name:           "large base64 image replaced",
			input:          `{"type": "image/png", "data": "` + base64.StdEncoding.EncodeToString(make([]byte, 50000)) + `"}`,
			maxSizeKB:      1024,
			expectedSubstr: "[IMAGE: image/png",
			shouldContain:  true,
		},
		{
			name:           "large base64 pdf replaced",
			input:          `{"media_type": "application/pdf", "bytes": "` + base64.StdEncoding.EncodeToString(make([]byte, 100000)) + `"}`,
			maxSizeKB:      1024,
			expectedSubstr: "[PDF: application/pdf",
			shouldContain:  true,
		},
		{
			name:           "large base64 generic attachment",
			input:          `{"content": "` + base64.StdEncoding.EncodeToString(make([]byte, 30000)) + `"}`,
			maxSizeKB:      1024,
			expectedSubstr: "[ATTACHMENT: binary",
			shouldContain:  true,
		},
		{
			name:           "multiple base64 fields",
			input:          `{"type": "image/jpeg", "data": "` + base64.StdEncoding.EncodeToString(make([]byte, 20000)) + `", "thumbnail": "` + base64.StdEncoding.EncodeToString(make([]byte, 15000)) + `"}`,
			maxSizeKB:      1024,
			expectedSubstr: "[IMAGE: image/jpeg",
			shouldContain:  true,
		},
		{
			name:           "no limit - returns original",
			input:          `{"data": "` + base64.StdEncoding.EncodeToString(make([]byte, 100000)) + `"}`,
			maxSizeKB:      0,
			expectedSubstr: "",
			shouldContain:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := replaceBase64WithPlaceholders(tt.input, tt.maxSizeKB)

			if tt.shouldContain {
				if !strings.Contains(result, tt.expectedSubstr) {
					t.Errorf("Expected result to contain %q, but it didn't.\nResult: %s", tt.expectedSubstr, result)
				}

				// Verify that the large base64 was actually replaced (result should be much smaller)
				if tt.maxSizeKB > 0 && len(result) > len(tt.input)/2 && strings.Contains(tt.input, "EncodeToString") {
					// For large base64, result should be significantly smaller
					// (This is a heuristic - if we encoded 50KB+, result should be < 1KB after replacement)
					if strings.Contains(tt.name, "large") && len(result) > 10000 {
						t.Errorf("Expected result to be much smaller after base64 replacement. Got %d bytes", len(result))
					}
				}
			} else {
				// No limit case - should return original
				if result != tt.input {
					t.Errorf("Expected original input when maxSizeKB=0")
				}
			}
		})
	}
}

func TestReplaceBase64PreservesStructure(t *testing.T) {
	// Test that JSON structure is preserved, only base64 is replaced
	input := `{
		"model": "claude-sonnet-4-20250514",
		"messages": [
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "What's in this image?"
					},
					{
						"type": "image",
						"source": {
							"type": "base64",
							"media_type": "image/png",
							"data": "` + base64.StdEncoding.EncodeToString(make([]byte, 50000)) + `"
						}
					}
				]
			}
		]
	}`

	result := replaceBase64WithPlaceholders(input, 1024)

	// Verify structure is intact
	if !strings.Contains(result, `"model": "claude-sonnet-4-20250514"`) {
		t.Error("Model field was lost")
	}
	if !strings.Contains(result, `"role": "user"`) {
		t.Error("Role field was lost")
	}
	if !strings.Contains(result, `"text": "What's in this image?"`) {
		t.Error("Text content was lost")
	}
	if !strings.Contains(result, `"type": "image"`) {
		t.Error("Image type was lost")
	}
	if !strings.Contains(result, `"media_type": "image/png"`) {
		t.Error("Media type was lost")
	}

	// Verify base64 was replaced
	if !strings.Contains(result, "[IMAGE: image/png") {
		t.Error("Base64 was not replaced with placeholder")
	}

	// Verify the original huge base64 is NOT in the result
	if strings.Contains(result, base64.StdEncoding.EncodeToString(make([]byte, 50000))) {
		t.Error("Original large base64 is still present")
	}
}

func TestReplaceBase64MediaTypes(t *testing.T) {
	tests := []struct {
		mediaType    string
		expectedType string
	}{
		{"image/png", "IMAGE"},
		{"image/jpeg", "IMAGE"},
		{"application/pdf", "PDF"},
		{"video/mp4", "VIDEO"},
		{"audio/mp3", "AUDIO"},
		{"application/octet-stream", "ATTACHMENT"},
	}

	for _, tt := range tests {
		t.Run(tt.mediaType, func(t *testing.T) {
			input := `{"type": "` + tt.mediaType + `", "data": "` + base64.StdEncoding.EncodeToString(make([]byte, 20000)) + `"}`
			result := replaceBase64WithPlaceholders(input, 1024)

			expected := "[" + tt.expectedType + ": " + tt.mediaType
			if !strings.Contains(result, expected) {
				t.Errorf("Expected %q in result, got: %s", expected, result)
			}
		})
	}
}

func TestReplaceBase64InvalidBase64Ignored(t *testing.T) {
	// Test that strings that look like base64 but aren't are not replaced
	// Use characters that can appear in base64 but don't form valid base64
	input := `{"data": "` + strings.Repeat("!!!!", 4000) + `"}`
	result := replaceBase64WithPlaceholders(input, 1024)

	// Should not contain placeholder (not valid base64 - has invalid chars)
	if strings.Contains(result, "[ATTACHMENT:") || strings.Contains(result, "[IMAGE:") {
		t.Error("Invalid base64 was incorrectly replaced")
	}

	// The original string should be preserved or truncated normally
	if !strings.Contains(result, "!!!!") && !strings.Contains(result, "TRUNCATED") {
		t.Error("Expected invalid base64 to be kept or truncated normally")
	}
}

func TestCommonPrefixLen(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"", "", 0},
		{"abc", "abc", 3},
		{"abcXYZ", "abcDEF", 3},
		{"abc", "abcdef", 3},
		{"x", "y", 0},
	}
	for _, c := range cases {
		if got := commonPrefixLen(c.a, c.b); got != c.want {
			t.Errorf("commonPrefixLen(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestRequestDelta(t *testing.T) {
	// Build a long shared history so collapsing is worthwhile.
	hist := strings.Repeat("conversation-history-message ", 50) // ~1450 bytes
	prev := `{"messages":[` + hist + `]}`
	// Next request appends a new turn (shares the long prefix).
	body := `{"messages":[` + hist + `new-user-turn]}`

	d := requestDelta(prev, "abc123", body)
	if d == "" {
		t.Fatalf("expected a delta for a long shared prefix, got full-body sentinel")
	}
	if !strings.HasPrefix(d, "@delta prev=abc123 shared=") {
		t.Errorf("delta missing marker: %.60s", d)
	}
	// The delta must be much smaller than the full body.
	if len(d) >= len(body) {
		t.Errorf("delta (%d) not smaller than body (%d)", len(d), len(body))
	}
	// Reconstruct: prev[:shared] + tail == body. The tail follows the second
	// '@' in the marker.
	at := strings.IndexByte(d[1:], '@') // first '@' after the leading one
	tail := d[at+2:]
	sh := commonPrefixLen(prev, body)
	if prev[:sh]+tail != body {
		t.Errorf("reconstruction failed: prev[:%d]+tail != body", sh)
	}
}

func TestRequestDeltaShortPrefixReturnsFull(t *testing.T) {
	// Tiny / low-overlap bodies should NOT be collapsed (return "").
	if d := requestDelta(`{"a":1}`, "id", `{"b":2}`); d != "" {
		t.Errorf("expected full-body sentinel for short prefix, got %q", d)
	}
}

func TestParseRetentionDays(t *testing.T) {
	cases := map[string]int{
		"7d": 7, "30d": 30, "90d": 90, "14": 14,
		"unlimited": 0, "": 0, "0": 0, "garbage": 0, "-5d": 0,
	}
	for in, want := range cases {
		if got := parseRetentionDays(in); got != want {
			t.Errorf("parseRetentionDays(%q)=%d want %d", in, got, want)
		}
	}
}

func TestGzipRoundtripLoadFromFile(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "2026-01-01.log")
	// Write a couple of real log lines via FormatPlain so the parser accepts them.
	e1 := LogEntry{Timestamp: time.Now(), Type: LogTypeInf, Preview: "hello one"}
	e2 := LogEntry{Timestamp: time.Now(), Type: LogTypeInf, Preview: "hello two"}
	content := e1.FormatPlain() + "\n" + e2.FormatPlain() + "\n"
	if err := os.WriteFile(plain, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	// Compress it (simulating startup rotation) and confirm the plain file is gone.
	gzipFile(plain)
	if _, err := os.Stat(plain); !os.IsNotExist(err) {
		t.Fatalf("plain file should be removed after gzip, stat err=%v", err)
	}
	if _, err := os.Stat(plain + ".gz"); err != nil {
		t.Fatalf("gz file should exist: %v", err)
	}

	// LoadFromFile given the PLAIN path must transparently read the .gz.
	lg := NewLogger(100)
	n, err := lg.LoadFromFile(plain)
	if err != nil {
		t.Fatalf("LoadFromFile(plain) should fall back to .gz: %v", err)
	}
	if n != 2 {
		t.Errorf("loaded %d entries from gz, want 2", n)
	}
}

func TestEnforceSizeCapKeepsActive(t *testing.T) {
	dir := t.TempDir()
	// Three files; make the "active" one newest and oversized to prove it's kept.
	write := func(name string, size int, age time.Duration) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, make([]byte, size), 0644)
		mt := time.Now().Add(-age)
		os.Chtimes(p, mt, mt)
		return p
	}
	write("2026-01-01.log", 1000, 72*time.Hour) // oldest
	write("2026-01-02.log", 1000, 48*time.Hour)
	active := write("2026-01-03.log", 5000, 0) // newest + largest = active

	// Cap below total; only non-active oldest files may be deleted.
	enforceSizeCap(dir, filepath.Base(active), 5000)

	if _, err := os.Stat(active); err != nil {
		t.Errorf("active file must never be deleted: %v", err)
	}
}

func TestReconstructDeltaRoundtrip(t *testing.T) {
	hist := strings.Repeat("history ", 200) // long shared prefix
	prevBody := `{"messages":[` + hist + `]}`
	newBody := `{"messages":[` + hist + `tail-with-@-and-stuff]}`

	// Produce the delta the writer would emit.
	d := requestDelta(prevBody, "REQ1", newBody)
	if d == "" {
		t.Fatal("expected a delta")
	}

	// Reconstruct using the prior-body cache (prev REQ1 -> prevBody).
	prior := map[string]string{"REQ1": prevBody}
	got, ok := reconstructDelta(d, prior)
	if !ok {
		t.Fatal("reconstructDelta should recognize the marker")
	}
	if got != newBody {
		t.Errorf("reconstruction mismatch:\n got=%q\nwant=%q", got, newBody)
	}

	// A plain (non-delta) body is returned unchanged with ok=false.
	if out, ok := reconstructDelta(prevBody, prior); ok || out != prevBody {
		t.Errorf("plain body should pass through unchanged")
	}

	// Missing prior reference -> unchanged, ok=false (no crash).
	if out, ok := reconstructDelta(d, map[string]string{}); ok || out != d {
		t.Errorf("missing prior should return input unchanged")
	}
}

func TestDeltaSessionMapBounded(t *testing.T) {
	lg := NewLogger(10000)
	// Drive more sessions than the cap; each session's first request adds a key.
	hist := strings.Repeat("x", 600)
	for i := 0; i < maxDeltaSessions+50; i++ {
		sid := fmt.Sprintf("sess%05d", i)
		lg.LogRequest("m", "POST", "/v1/messages", "", `{"h":"`+hist+`"}`, sid, "", 0, 0)
	}
	lg.mu.RLock()
	n := len(lg.lastReqBody)
	order := len(lg.deltaSessOrder)
	lg.mu.RUnlock()
	if n > maxDeltaSessions {
		t.Errorf("lastReqBody holds %d sessions, want <= %d", n, maxDeltaSessions)
	}
	if order > maxDeltaSessions {
		t.Errorf("deltaSessOrder holds %d, want <= %d", order, maxDeltaSessions)
	}
}

// A warning written to the log file reads back as a warning.
func TestWarnLineRoundTrips(t *testing.T) {
	entry, ok := parsePlainLogLine("[2026-11-20 06:45:27.571] [WRN] Idle cut convId=43fc2462 resent")
	if !ok || entry.Type != LogTypeWrn || entry.Type.String() != "WRN" {
		t.Fatalf("parsed %+v ok=%v, want a WRN entry", entry, ok)
	}
	if entry.Body != "Idle cut convId=43fc2462 resent" {
		t.Fatalf("body = %q", entry.Body)
	}
}

// The headers of a request line read back apart from the path and the body,
// with a session or without one, and the next request's delta still finds its
// history.
func TestRequestHeadersRoundTrip(t *testing.T) {
	dir := t.TempDir()
	lg := NewLogger(10)
	if err := lg.EnableFileLogging(dir); err != nil {
		t.Fatal(err)
	}
	const headers = `beta="a-1,b-2" origin="app://localhost" host="[::1]:8080" ua="Claude: [x] (y)"`
	hist := `{"messages":["` + strings.Repeat("history ", 200)
	want := []LogEntry{
		{SessionID: "sess0001", Headers: headers, Body: hist + `"]}`},
		{SessionID: "sess0001", Headers: headers, Body: hist + `more | text"]}`},
		{SessionID: "", Headers: headers, Body: `{"a":" | "}`},
		{SessionID: "sess0001", Headers: "", Body: `{}`},
	}
	for _, e := range want {
		lg.LogRequest("m", "POST", "/v1/messages", e.Headers, e.Body, e.SessionID, "", 0, 0)
	}
	path := lg.FilePath()
	lg.DisableFileLogging()
	if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), "@delta prev=") {
		t.Fatalf("want a delta in the file (err %v):\n%s", err, data)
	}

	back := NewLogger(10)
	if n, err := back.LoadFromFile(path); err != nil || n != len(want) {
		t.Fatalf("loaded %d entries, err %v", n, err)
	}
	for i, got := range back.GetEntries() {
		if got.Path != "/v1/messages" || got.Method != "POST" || got.Model != "m" ||
			got.SessionID != want[i].SessionID || got.Headers != want[i].Headers || got.Body != want[i].Body {
			t.Errorf("entry %d = %+v\nwant %+v", i, got, want[i])
		}
	}
}

// Logs written before the session and the model were quoted still load.
func TestOldAndNewLinesParseTheSame(t *testing.T) {
	const ts = "[2026-12-29 10:00:00.000] "
	for _, lines := range [][2]string{
		{`[REQ] [aaaa0001:00000a] auto POST /v1/messages | {}`, `[REQ] ["aaaa0001":00000a] "auto" POST /v1/messages | {}`},
		{`[REQ] [00000a] auto POST /v1/messages ua="x: [y] z" | {}`, `[REQ] [00000a] "auto" POST /v1/messages ua="x: [y] z" | {}`},
		{`[REQ] [00000a]  POST /v1/messages | {}`, `[REQ] [00000a] "" POST /v1/messages | {}`},
		{`[RES] [aaaa0001:00000a] 200 /v1/messages (1.5s) | ok`, `[RES] ["aaaa0001":00000a] 200 /v1/messages (1.5s) | ok`},
		{`[CMP] [aaaa0001:00000a] same`, `[CMP] ["aaaa0001":00000a] same`},
	} {
		before, ok1 := parsePlainLogLine(ts + lines[0])
		after, ok2 := parsePlainLogLine(ts + lines[1])
		if !ok1 || !ok2 || before != after || before.RequestID != "00000a" || before.SeqNum != 10 {
			t.Errorf("%s\n%+v\n%s\n%+v", lines[0], before, lines[1], after)
		}
	}
}

// What a client writes in a request reaches the screen and the file escaped.
func TestEntriesCannotActOnTheTerminal(t *testing.T) {
	for _, hostile := range []string{"\x1b[2J", "\x1b]0;pwned\a", "\u009b2J", "\b\x7f"} {
		body, err := json.Marshal(map[string]any{
			"model": hostile, "messages": []any{map[string]any{"role": "user", "content": hostile + "hi"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		l := NewLogger(50)
		if err := l.EnableFileLogging(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		r := l.LogRequest(hostile, "POST", "/v1/messages", "", string(body), hostile, "", 0, 0)
		l.LogResponse(200, "/v1/messages", 0, hostile+"\n[2026-12-29 10:00:00.000] [REQ] [000099] x POST /v1/messages", hostile, "", r.RequestID, r.SeqNum)
		l.LogError(hostile)
		l.LogWarn(hostile)
		l.LogInfo(hostile)
		l.LogComparison(hostile, r.RequestID, hostile)
		file := l.FilePath()
		l.DisableFileLogging()

		written, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		// json.Marshal leaves these two as they are, and the body is not touched
		clean := strings.ReplaceAll(string(written), string(body), "")
		shown := []string{clean}
		for _, e := range l.GetEntries() {
			// Tests have no color, so the styles add no escape codes
			shown = append(shown, e.Format(200), e.Preview)
		}
		for _, s := range shown {
			if i := strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }); i >= 0 {
				t.Errorf("%q reached %q", hostile, s)
			}
		}

		back := NewLogger(50)
		if n, err := back.LoadFromFile(file); err != nil || n != 6 {
			t.Errorf("%q: %d entries read back, err %v; want 6", hostile, n, err)
		}
	}
}
