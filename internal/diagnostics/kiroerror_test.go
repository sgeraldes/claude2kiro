package diagnostics

import (
	"strconv"
	"strings"
	"testing"
)

const invalidProfileBody = `{"message":"Invalid profileArn.","reason":null}`
const invalidTokenBody = `{"message":"Invalid token"}`

func TestTranslateKiroErrorIdCWithoutProfile(t *testing.T) {
	ctx := KiroContext{AuthMethod: "IdC", TokenValid: true}
	got := TranslateKiroError(ctx, 400, invalidProfileBody)
	for _, want := range []string{
		"no Kiro profile",
		"no Kiro subscription",
		"claude2kiro logout && claude2kiro login",
		"Kiro answered: status 400: " + invalidProfileBody,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("message lacks %q:\n%s", want, got)
		}
	}
	if !strings.HasSuffix(got, invalidProfileBody+")") {
		t.Errorf("the raw answer must come last: %s", got)
	}
}

func TestTranslateKiroErrorIdCWithProfileAndLiveToken(t *testing.T) {
	ctx := KiroContext{AuthMethod: "IdC", ProfileArn: "arn:aws:codewhisperer:us-east-1:111:profile/X", TokenValid: true}
	got := TranslateKiroError(ctx, 403, invalidTokenBody)
	for _, want := range []string{
		"This identity has no access to the saved Kiro profile: the Kiro subscription is missing or you signed in with another account.",
		"subscription is missing or you signed in with another account",
		"claude2kiro logout && claude2kiro login",
		"Kiro answered: status 403: " + invalidTokenBody,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("message lacks %q:\n%s", want, got)
		}
	}
	for _, secret := range []string{ctx.ProfileArn, "arn:aws", "111"} {
		if strings.Contains(got, secret) {
			t.Errorf("message names the profile ARN (%q): %s", secret, got)
		}
	}
}

func TestTranslateKiroErrorLeavesOtherCasesAsTheyWere(t *testing.T) {
	cases := []struct {
		name   string
		ctx    KiroContext
		status int
		body   string
	}{
		{"expired token keeps the raw message", KiroContext{AuthMethod: "IdC", ProfileArn: "arn:x", TokenValid: false}, 403, invalidTokenBody},
		{"social auth is not translated", KiroContext{AuthMethod: "social", TokenValid: true}, 400, invalidProfileBody},
		{"IdC with a profile and a 400 is not the no-profile case", KiroContext{AuthMethod: "IdC", ProfileArn: "arn:x", TokenValid: true}, 400, invalidProfileBody},
		{"another 403 body", KiroContext{AuthMethod: "IdC", ProfileArn: "arn:x", TokenValid: true}, 403, `{"message":"quota"}`},
		{"500", KiroContext{AuthMethod: "IdC", TokenValid: true}, 500, "boom"},
	}
	for _, c := range cases {
		want := "status " + strconv.Itoa(c.status) + ": " + c.body
		if got := TranslateKiroError(c.ctx, c.status, c.body); got != want {
			t.Errorf("%s: got %q, want %q", c.name, got, want)
		}
	}
}

func TestProfileNotices(t *testing.T) {
	none := NoProfileNotice("https://d5.awsapps.com/start")
	for _, want := range []string{"https://d5.awsapps.com/start", "no Kiro profile assigned", "claude2kiro logout && claude2kiro login"} {
		if !strings.Contains(none, want) {
			t.Errorf("no-profile notice lacks %q: %s", want, none)
		}
	}
	if got := NoProfileNotice(""); strings.Contains(got, "\n") || strings.Contains(got, "  ") || !strings.Contains(got, "no Kiro profile assigned") {
		t.Errorf("no-profile notice without a start URL: %s", got)
	}

	amb := AmbiguousProfilesNotice([]string{"alpha", "beta"})
	for _, want := range []string{"alpha, beta", "none could be chosen", "no profile was saved"} {
		if !strings.Contains(amb, want) {
			t.Errorf("ambiguous notice lacks %q: %s", want, amb)
		}
	}

	failed := DiscoveryFailedNotice(500, strings.Repeat("x", 500), nil)
	if !strings.Contains(failed, "status 500") || len(failed) > 600 {
		t.Errorf("failed notice must carry the status and a trimmed body: %d bytes: %s", len(failed), failed)
	}
	if strings.Contains(failed, "tried again") {
		t.Errorf("the notice alone must not promise a retry, doctor reuses it: %s", failed)
	}
	if strings.Contains(failed, "no Kiro profile assigned") {
		t.Errorf("a failed discovery must not claim there is no profile: %s", failed)
	}
	net := DiscoveryFailedNotice(0, "", errString("dial tcp: refused"))
	if !strings.Contains(net, "dial tcp: refused") {
		t.Errorf("network error missing: %s", net)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
