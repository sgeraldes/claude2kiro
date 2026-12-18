package menu

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/cmd"
)

func captureStreams(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origOut, origErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW
	defer func() { os.Stdout, os.Stderr = origOut, origErr }()
	fn()
	outW.Close()
	errW.Close()
	o, _ := io.ReadAll(outR)
	e, _ := io.ReadAll(errR)
	return string(o), string(e)
}

func writeMenuToken(t *testing.T, expiresAt time.Time) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := cmd.GetTokenFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(cmd.TokenData{
		AccessToken: "a", RefreshToken: "r", AuthMethod: "IdC",
		ExpiresAt: expiresAt.UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// What the root model does when the refresh result arrives: it shows the
// result as the menu status and reloads the token info. None of it may write
// to the terminal the TUI owns, and the status box must not repeat lines.
func TestMenuAfterRefreshWritesNothingAndDoesNotRepeatLines(t *testing.T) {
	prev := Version
	Version = "9.9.9-test"
	t.Cleanup(func() { Version = prev })

	writeMenuToken(t, time.Now().Add(-time.Hour))
	m := New(120, 40)
	m.RefreshTokenInfo()
	before := m.View()
	if !strings.Contains(before, "EXPIRED") {
		t.Fatalf("the stale token should show as EXPIRED before the refresh:\n%s", before)
	}

	writeMenuToken(t, time.Now().Add(time.Hour))
	expires := cmd.GetTokenExpiry()
	stdout, stderr := captureStreams(t, func() {
		m.SetStatus("Token refreshed! Expires: "+expires.Format("15:04:05"), false)
		m.RefreshTokenInfo()
	})
	if stdout != "" || stderr != "" {
		t.Errorf("the refresh wrote to the terminal: stdout=%q stderr=%q", stdout, stderr)
	}

	after := m.View()
	for _, line := range []string{"Credentials:", "v9.9.9-test"} {
		if got := strings.Count(after, line); got != 1 {
			t.Errorf("%q appears %d times after the refresh, want 1:\n%s", line, got, after)
		}
	}
	if !strings.Contains(after, "Token refreshed! Expires: ") {
		t.Errorf("the refresh result is not shown in the status box:\n%s", after)
	}
	if strings.Contains(after, "EXPIRED") {
		t.Errorf("the menu still shows the old expiry after the refresh:\n%s", after)
	}
}
