package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/cmd"
	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/tui/menu"
)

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

// refreshFixture stores a stale IdC token and points the token endpoint and
// the profiles endpoint at local stubs, never at AWS or Kiro. It returns the
// number of ListAvailableProfiles calls the code under test made.
func refreshFixture(t *testing.T, stale TokenData, oidcStatus int, oidcBody, profilesBody string) *atomic.Int32 {
	t.Helper()
	stale.ClientIdHash = "x"
	stale.ExpiresAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	home := withIdentities(t, map[string]TokenData{"": stale})
	reg := filepath.Join(home, ".aws", "sso", "cache", "x.json")
	if err := os.WriteFile(reg, []byte(`{"clientId":"c","clientSecret":"s"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	oidc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(oidcStatus)
		io.WriteString(w, oidcBody)
	}))
	t.Cleanup(oidc.Close)
	calls := new(atomic.Int32)
	profiles := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, profilesBody)
	}))
	t.Cleanup(profiles.Close)
	cfg := *config.Get()
	cfg.Advanced.SSOOIDCTokenEndpoint = oidc.URL
	cfg.Advanced.ProfilesEndpoint = profiles.URL
	withConfig(t, &cfg)
	return calls
}

const refreshedBody = `{"accessToken":"new","refreshToken":"r2","expiresIn":3600}`

func idcStale(arn string) TokenData {
	return TokenData{AccessToken: "old", RefreshToken: "r", AuthMethod: "IdC", Provider: "Enterprise",
		StartUrl: "https://d5.awsapps.com/start", ProfileArn: arn}
}

// The menu runs the refresh while it owns the terminal: anything written to
// stdout or stderr lands on top of its screen. This runs the real refresh and
// then what the root model does with the result, and fails if the refresh
// prints (for example a fmt.Println in renewTokenPast) or if the status box
// repeats a line.
func TestMenuRefreshWritesNothingAndTheStatusBoxDoesNotRepeatLines(t *testing.T) {
	refreshFixture(t, idcStale("arn:p"), http.StatusOK, refreshedBody, `{"profiles":[]}`)
	prev := menu.Version
	menu.Version = "9.9.9-test"
	t.Cleanup(func() { menu.Version = prev })

	m := menu.New(120, 40)
	m.RefreshTokenInfo()
	if before := m.View(); !strings.Contains(before, "EXPIRED") {
		t.Fatalf("the stale token should show as EXPIRED before the refresh:\n%s", before)
	}

	var msg any
	stdout, stderr := captureStreams(t, func() {
		msg = refreshTokenCmd()
		m.SetStatus("Token refreshed!", false)
		m.RefreshTokenInfo()
	})
	if stdout != "" || stderr != "" {
		t.Errorf("refresh wrote to the terminal: stdout=%q stderr=%q", stdout, stderr)
	}
	if res, ok := msg.(cmd.RefreshResultMsg); !ok || !res.Success {
		t.Fatalf("refresh returned %#v, want a successful cmd.RefreshResultMsg", msg)
	}
	if disk := readIdentityToken(t, ""); disk.AccessToken != "new" {
		t.Fatalf("the refresh did not run: %+v", disk)
	}

	after := m.View()
	for _, line := range []string{"Credentials:", "v9.9.9-test"} {
		if got := strings.Count(after, line); got != 1 {
			t.Errorf("%q appears %d times after the refresh, want 1:\n%s", line, got, after)
		}
	}
	if !strings.Contains(after, "Token refreshed!") || strings.Contains(after, "EXPIRED") {
		t.Errorf("the menu does not show the refreshed state:\n%s", after)
	}
}

// A failed refresh is returned as a message too, with nothing written.
func TestMenuRefreshFailureIsReturnedAndWritesNothing(t *testing.T) {
	refreshFixture(t, idcStale("arn:p"), http.StatusBadRequest, `{"error":"invalid_grant"}`, `{"profiles":[]}`)
	var msg any
	stdout, stderr := captureStreams(t, func() { msg = refreshTokenCmd() })
	if stdout != "" || stderr != "" {
		t.Errorf("refresh wrote to the terminal: stdout=%q stderr=%q", stdout, stderr)
	}
	res, ok := msg.(cmd.RefreshResultMsg)
	if !ok {
		t.Fatalf("refresh returned %T, want cmd.RefreshResultMsg", msg)
	}
	if res.Success || res.Err == nil {
		t.Errorf("result = %+v, want a failure", res)
	}
}

// An IdC token with no saved profile makes the refresh run profile discovery.
// Whatever it finds, nothing may be printed from the menu's refresh path: the
// answer is for the `refresh` command to report.
func TestMenuRefreshOfATokenWithoutProfileWritesNothing(t *testing.T) {
	for _, tc := range []struct {
		name, profiles string
	}{
		{"empty list", `{"profiles":[]}`},
		{"one profile", `{"profiles":[{"arn":"arn:aws:codewhisperer:us-east-1:111:profile/A","profileName":"A"}]}`},
		{"ambiguous", `{"profiles":[{"arn":"arn:a","profileName":"A"},{"arn":"arn:b","profileName":"B"}]}`},
		{"not json", `not json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := refreshFixture(t, idcStale(""), http.StatusOK, refreshedBody, tc.profiles)
			var msg any
			stdout, stderr := captureStreams(t, func() { msg = refreshTokenCmd() })
			if stdout != "" || stderr != "" {
				t.Errorf("refresh wrote to the terminal: stdout=%q stderr=%q", stdout, stderr)
			}
			if res, ok := msg.(cmd.RefreshResultMsg); !ok || !res.Success {
				t.Fatalf("refresh returned %#v, want a successful cmd.RefreshResultMsg", msg)
			}
			if calls.Load() != 1 {
				t.Errorf("discovery was not run once: %d calls", calls.Load())
			}
		})
	}
}

// `claude2kiro refresh` says why a profile is still missing, from the one
// discovery the refresh ran.
func TestRefreshCommandWarnsOnceWhenTheIdentityHasNoProfile(t *testing.T) {
	calls := refreshFixture(t, idcStale(""), http.StatusOK, refreshedBody, `{"profiles":[]}`)
	stdout, stderr := captureStreams(t, refreshToken)
	if stderr != "" {
		t.Errorf("stderr: %q", stderr)
	}
	for _, want := range []string{"Token refreshed successfully", "Warning: ", "https://d5.awsapps.com/start", "has no Kiro profile assigned"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("refresh output lacks %q:\n%s", want, stdout)
		}
	}
	if got := strings.Count(stdout, "Warning: "); got != 1 {
		t.Errorf("%d warnings, want 1:\n%s", got, stdout)
	}
	if calls.Load() != 1 {
		t.Errorf("ListAvailableProfiles was called %d times, want 1", calls.Load())
	}
}

func TestRefreshCommandHasNoWarningWhenTheProfileIsFoundOrAlreadySaved(t *testing.T) {
	found := `{"profiles":[{"arn":"arn:aws:codewhisperer:us-east-1:111:profile/A","profileName":"A"}]}`
	for _, tc := range []struct {
		name, arn string
		calls     int32
	}{
		{"discovered", "", 1},
		{"already saved", "arn:p", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := refreshFixture(t, idcStale(tc.arn), http.StatusOK, refreshedBody, found)
			stdout, _ := captureStreams(t, refreshToken)
			if strings.Contains(stdout, "Warning") {
				t.Errorf("unexpected warning:\n%s", stdout)
			}
			if !strings.Contains(stdout, "Token refreshed successfully") {
				t.Errorf("success line missing:\n%s", stdout)
			}
			if calls.Load() != tc.calls {
				t.Errorf("ListAvailableProfiles calls = %d, want %d", calls.Load(), tc.calls)
			}
		})
	}
}

// The login saves the token whatever discovery finds, and prints the warning.
func TestIdCLoginPrintsTheWarningAndStillSavesTheToken(t *testing.T) {
	for _, tc := range []struct {
		name, profiles, warning string
		wantArn                 bool
	}{
		{"no profile", `{"profiles":[]}`, "has no Kiro profile assigned", false},
		{"ambiguous", `{"profiles":[{"arn":"arn:a","profileName":"A"},{"arn":"arn:b","profileName":"B"}]}`, "none could be chosen safely", false},
		{"found", `{"profiles":[{"arn":"arn:aws:codewhisperer:us-east-1:111:profile/A","profileName":"A"}]}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refreshFixture(t, idcStale(""), http.StatusOK, refreshedBody, tc.profiles)
			token := liveIdCToken()
			var err error
			stdout, stderr := captureStreams(t, func() { err = finishIdCLogin(&token, "Enterprise", "us-east-1") })
			if err != nil || stderr != "" {
				t.Fatalf("err=%v stderr=%q", err, stderr)
			}
			if !strings.Contains(stdout, "Login successful") {
				t.Errorf("success line missing:\n%s", stdout)
			}
			if tc.warning == "" {
				if strings.Contains(stdout, "Warning") {
					t.Errorf("unexpected warning:\n%s", stdout)
				}
			} else if !strings.Contains(stdout, "Warning: ") || !strings.Contains(stdout, tc.warning) {
				t.Errorf("warning %q missing:\n%s", tc.warning, stdout)
			}
			saved := readIdentityToken(t, "")
			if saved.AccessToken != token.AccessToken {
				t.Errorf("the token was not saved: %+v", saved)
			}
			if (saved.ProfileArn != "") != tc.wantArn {
				t.Errorf("saved profileArn = %q, want present=%v", saved.ProfileArn, tc.wantArn)
			}
		})
	}
}
