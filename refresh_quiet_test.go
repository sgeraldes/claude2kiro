package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/cmd"
	"github.com/sgeraldes/claude2kiro/internal/config"
)

// The TUI runs the refresh while it owns the terminal: anything written to
// stdout lands on top of its screen.
func TestMenuRefreshWritesNothingToStdout(t *testing.T) {
	stale := TokenData{AccessToken: "old", RefreshToken: "r", AuthMethod: "IdC", ClientIdHash: "x",
		ProfileArn: "arn:p", ExpiresAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}
	home := withIdentities(t, map[string]TokenData{"": stale})
	reg := filepath.Join(home, ".aws", "sso", "cache", "x.json")
	if err := os.WriteFile(reg, []byte(`{"clientId":"c","clientSecret":"s"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	oidc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"accessToken":"new","refreshToken":"r2","expiresIn":3600}`)
	}))
	t.Cleanup(oidc.Close)
	cfg := *config.Get()
	cfg.Advanced.SSOOIDCTokenEndpoint = oidc.URL
	withConfig(t, &cfg)

	var msg any
	out := captureStdout(t, func() { msg = refreshTokenCmd() })
	if out != "" {
		t.Errorf("refresh wrote to stdout: %q", out)
	}
	if res, ok := msg.(interface{ String() string }); ok {
		t.Logf("result: %s", res)
	}
	if disk := readIdentityToken(t, ""); disk.AccessToken != "new" {
		t.Fatalf("the refresh did not run: %+v", disk)
	}
}

// captureStreams runs fn and returns what it wrote to stdout and stderr.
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

// The menu shows the result of a refresh in its status box, so a refresh that
// succeeds or fails must return it as a message and write nothing to stdout or
// stderr.
func TestMenuRefreshReturnsTheResultAndWritesNothing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		success bool
	}{
		{"success", http.StatusOK, `{"accessToken":"new","refreshToken":"r2","expiresIn":3600}`, true},
		{"failure", http.StatusBadRequest, `{"error":"invalid_grant"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stale := TokenData{AccessToken: "old", RefreshToken: "r", AuthMethod: "IdC", ClientIdHash: "x",
				ProfileArn: "arn:p", ExpiresAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}
			home := withIdentities(t, map[string]TokenData{"": stale})
			reg := filepath.Join(home, ".aws", "sso", "cache", "x.json")
			if err := os.WriteFile(reg, []byte(`{"clientId":"c","clientSecret":"s"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			oidc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			t.Cleanup(oidc.Close)
			cfg := *config.Get()
			cfg.Advanced.SSOOIDCTokenEndpoint = oidc.URL
			withConfig(t, &cfg)

			var msg any
			stdout, stderr := captureStreams(t, func() { msg = refreshTokenCmd() })
			if stdout != "" || stderr != "" {
				t.Errorf("refresh wrote to the terminal: stdout=%q stderr=%q", stdout, stderr)
			}
			res, ok := msg.(cmd.RefreshResultMsg)
			if !ok {
				t.Fatalf("refresh returned %T, want cmd.RefreshResultMsg", msg)
			}
			if res.Success != tc.success || (res.Err == nil) != tc.success {
				t.Errorf("result = %+v, want success=%v", res, tc.success)
			}
		})
	}
}
