package cmd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/config"
)

// creditsWithAnswer runs GetCreditsInfo against a fake credits endpoint that
// answers every request with the given status and body, using a token file
// with the given contents.
func creditsWithAnswer(t *testing.T, token TokenData, status int, body string) CreditsInfo {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestJSON(t, GetTokenFilePath(), token)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	orig := config.Get()
	cfg := *orig
	cfg.Advanced.CreditsEndpoint = srv.URL
	config.Set(&cfg)
	t.Cleanup(func() { config.Set(orig) })

	return GetCreditsInfo()
}

func inOneHour() string { return time.Now().Add(time.Hour).UTC().Format(time.RFC3339) }

func TestCreditsErrorIdCWithoutProfileSaysThereIsNoProfile(t *testing.T) {
	info := creditsWithAnswer(t,
		TokenData{AccessToken: "a", AuthMethod: "IdC", ExpiresAt: inOneHour()},
		http.StatusBadRequest, `{"message":"Invalid profileArn."}`)
	if info.Error == nil {
		t.Fatal("expected an error")
	}
	got := info.Error.Error()
	for _, want := range []string{"This token has no Kiro profile", "claude2kiro logout && claude2kiro login", "status 400"} {
		if !strings.Contains(got, want) {
			t.Errorf("error %q does not contain %q", got, want)
		}
	}
}

func TestCreditsErrorIdCWithProfileAndValidTokenSaysNoAccess(t *testing.T) {
	arn := "arn:aws:codewhisperer:us-east-1:123456789012:profile/ABC"
	info := creditsWithAnswer(t,
		TokenData{AccessToken: "a", AuthMethod: "IdC", ProfileArn: arn, ExpiresAt: inOneHour()},
		http.StatusForbidden, `{"message":"Invalid token"}`)
	if info.Error == nil {
		t.Fatal("expected an error")
	}
	got := info.Error.Error()
	for _, want := range []string{"This identity has no access to the saved Kiro profile: the Kiro subscription is missing or you signed in with another account.", "status 403"} {
		if !strings.Contains(got, want) {
			t.Errorf("error %q does not contain %q", got, want)
		}
	}
	if strings.Contains(got, arn) || strings.Contains(got, "123456789012") {
		t.Errorf("error names the profile ARN: %q", got)
	}
}

// An expired token explains a 403 by itself, so it keeps the raw form.
func TestCreditsErrorExpiredTokenKeepsRawAnswer(t *testing.T) {
	expired := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	info := creditsWithAnswer(t,
		TokenData{AccessToken: "a", AuthMethod: "IdC", ProfileArn: "arn:p", ExpiresAt: expired},
		http.StatusForbidden, `{"message":"Invalid token"}`)
	if info.Error == nil {
		t.Fatal("expected an error")
	}
	if got, want := info.Error.Error(), `status 403: {"message":"Invalid token"}`; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}
