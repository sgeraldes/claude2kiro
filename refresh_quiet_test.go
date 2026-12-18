package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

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
