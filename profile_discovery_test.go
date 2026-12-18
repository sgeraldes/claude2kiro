package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/config"
)

// profilesServer answers ListAvailableProfiles with a fixed status and body.
func profilesServer(t *testing.T, status int, body string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	cfg := *config.Get()
	cfg.Advanced.ProfilesEndpoint = srv.URL
	withConfig(t, &cfg)
	// readKiroProfileArn looks under HOME; keep it away from the real one.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func liveIdCToken() TokenData {
	return TokenData{AccessToken: "live", AuthMethod: "IdC", StartUrl: "https://d5.awsapps.com/start", ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
}

func TestDiscoverProfileEmptyListWithLiveTokenMeansNoProfile(t *testing.T) {
	profilesServer(t, 200, `{"profiles":[]}`)
	d := discoverProfile(liveIdCToken(), time.Now())
	if d.Outcome != discoveryNoProfile || d.Arn != "" {
		t.Fatalf("outcome %v arn %q, want no profile", d.Outcome, d.Arn)
	}
	for _, want := range []string{"https://d5.awsapps.com/start", "no Kiro profile assigned"} {
		if !strings.Contains(d.Notice("https://d5.awsapps.com/start"), want) {
			t.Errorf("notice lacks %q: %s", want, d.Notice("https://d5.awsapps.com/start"))
		}
	}
}

func TestDiscoverProfileEmptyListWithExpiredTokenIsNotNoProfile(t *testing.T) {
	profilesServer(t, 200, `{"profiles":[]}`)
	tok := liveIdCToken()
	tok.ExpiresAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	d := discoverProfile(tok, time.Now())
	if d.Outcome != discoveryUnverified {
		t.Fatalf("outcome %v, want unverified", d.Outcome)
	}
	if n := d.Notice(""); strings.Contains(n, "no Kiro profile assigned") {
		t.Errorf("an expired token must not produce the no-profile message: %s", n)
	}
}

func TestDiscoverProfileHTTPErrorCarriesStatusAndBody(t *testing.T) {
	profilesServer(t, 500, `{"message":"internal"}`)
	d := discoverProfile(liveIdCToken(), time.Now())
	if d.Outcome != discoveryFailed {
		t.Fatalf("outcome %v, want failed", d.Outcome)
	}
	n := d.Notice("")
	if !strings.Contains(n, "status 500") || !strings.Contains(n, "internal") || strings.Contains(n, "no Kiro profile assigned") {
		t.Errorf("failed notice: %s", n)
	}
}

func TestDiscoverProfileNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	cfg := *config.Get()
	cfg.Advanced.ProfilesEndpoint = url
	withConfig(t, &cfg)
	d := discoverProfile(liveIdCToken(), time.Now())
	if d.Outcome != discoveryFailed || d.Err == nil {
		t.Fatalf("outcome %v err %v, want failed with an error", d.Outcome, d.Err)
	}
	if n := d.Notice(""); !strings.Contains(n, "discovery failed") || strings.Contains(n, "no Kiro profile assigned") {
		t.Errorf("network failure notice: %s", n)
	}
}

func TestDiscoverProfileAmbiguousListsTheNames(t *testing.T) {
	profilesServer(t, 200, `{"profiles":[{"arn":"arn:aws:codewhisperer:us-east-1:111:profile/A","profileName":"alpha"},{"arn":"arn:aws:codewhisperer:us-east-1:222:profile/B","profileName":"beta"}]}`)
	d := discoverProfile(liveIdCToken(), time.Now())
	if d.Outcome != discoveryAmbiguous || d.Arn != "" {
		t.Fatalf("outcome %v arn %q, want ambiguous", d.Outcome, d.Arn)
	}
	if n := d.Notice(""); !strings.Contains(n, "alpha, beta") {
		t.Errorf("ambiguous notice must list the profile names: %s", n)
	}
}

func TestDiscoverProfileSingleProfileIsFound(t *testing.T) {
	profilesServer(t, 200, `{"profiles":[{"arn":"arn:aws:codewhisperer:us-east-1:111:profile/A","profileName":"alpha"}]}`)
	d := discoverProfile(liveIdCToken(), time.Now())
	if d.Outcome != discoveryFound || d.Arn != "arn:aws:codewhisperer:us-east-1:111:profile/A" || d.Notice("") != "" {
		t.Fatalf("found: %+v notice %q", d, d.Notice(""))
	}
}

func TestDiscoverProfileAtLoginSetsTheArnOrReturnsTheNotice(t *testing.T) {
	profilesServer(t, 200, `{"profiles":[{"arn":"arn:aws:codewhisperer:us-east-1:111:profile/A","profileName":"alpha"}]}`)
	tok := liveIdCToken()
	if notice := discoverProfileAtLogin(&tok); notice != "" || tok.ProfileArn != "arn:aws:codewhisperer:us-east-1:111:profile/A" {
		t.Fatalf("found: notice %q arn %q", notice, tok.ProfileArn)
	}

	profilesServer(t, 200, `{"profiles":[]}`)
	tok = liveIdCToken()
	notice := discoverProfileAtLogin(&tok)
	if tok.ProfileArn != "" || !strings.Contains(notice, "https://d5.awsapps.com/start") || !strings.Contains(notice, "no Kiro profile assigned") {
		t.Fatalf("no profile: notice %q arn %q", notice, tok.ProfileArn)
	}
}
