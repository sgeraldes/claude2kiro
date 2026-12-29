package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/profile"
	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// withFallbackProfile logs in the identity kiro2 and configures it as the
// reserve of primary.
func withFallbackProfile(t *testing.T, primary TokenData) {
	t.Helper()
	withIdentities(t, map[string]TokenData{"": primary, "kiro2": fallbackToken()})
	cfg := *config.Get()
	cfg.Auth.FallbackProfiles = []string{"kiro2"}
	withConfig(t, &cfg)
}

// withRefresh answers every refresh of a Social token with the bearer
// renewed-token, and counts them.
func withRefresh(t *testing.T) *atomic.Int32 {
	t.Helper()
	var refreshes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		io.WriteString(w, `{"accessToken":"renewed-token","refreshToken":"r2","profileArn":"arn:primary","expiresAt":"`+farFuture()+`"}`)
	}))
	t.Cleanup(server.Close)
	cfg := *config.Get()
	cfg.Advanced.KiroRefreshEndpoint = server.URL
	withConfig(t, &cfg)
	return &refreshes
}

// However Kiro says that the token expired, the first request and a recovery
// one refresh it once and go on.
func TestEveryExpiredTokenWordingIsRecovered(t *testing.T) {
	for _, body := range []string{
		`{"message":"The token has expired"}`,
		`{"message":"Access token has expired"}`,
		`{"message":"Please log in","__type":"com.amazon.coral.service#ExpiredTokenException"}`,
	} {
		reject := rejectWith(403, body)
		for path, run := range handlerRuns {
			for request, steps := range map[string][]step{
				"first":    {reject, writtenAnswer},
				"recovery": {cutAfter(frameToolStart), reject, writtenAnswer},
			} {
				t.Run(body+", "+path+", "+request, func(t *testing.T) {
					withRecoveredStore(t)
					sent := &sentRequests{}
					streamTestSetup(t, sent.backend(steps...))
					primary := primaryToken()
					primary.AuthMethod, primary.RefreshToken = "Social", "r"
					withIdentities(t, map[string]TokenData{"": primary})
					refreshes := withRefresh(t)
					withRecovery(t, true)

					if out := run(t, testRequest(), logger.NewLogger(50)); !strings.Contains(out, "The file is written.") {
						t.Errorf("want the answer, got:\n%s", out)
					}
					want := slices.Repeat([]string{"primary-token arn:primary"}, len(steps)-1)
					sent.check(t, append(want, "renewed-token arn:primary")...)
					if got := refreshes.Load(); got != 1 {
						t.Errorf("refreshes = %d, want 1", got)
					}
				})
			}
		}
	}
}

// The resend without reasoning happens once per client request, however many
// recoveries it takes, and no reasoning goes out after the rejection even when
// the store has some again (a parallel request of the session put it back).
func TestReasoningIsResentOncePerClientRequest(t *testing.T) {
	remember := func(t *testing.T) {
		rememberResponse(t, getKiroModelID(reasoningTestModel), toolAnswer("plan", "SIG-T", "tu_t")...)
	}
	rejectSignature := rejectWith(400, signatureInvalidBody)
	cut := cutAfter(frameToolStart)
	for _, tc := range []struct {
		name          string
		steps         func(cutAndRemember step) []step
		withReasoning []bool // per backend request
		fails         bool
	}{
		{"rejected in the second recovery", func(step) []step {
			return []step{cut, cut, rejectSignature, writtenAnswer}
		}, []bool{true, true, true, false}, false},
		{"rejected in the first request and in the second recovery", func(cutAndRemember step) []step {
			return []step{rejectSignature, cutAndRemember, cut, rejectSignature}
		}, []bool{true, false, false, false}, true},
		{"rejected in both recoveries", func(cutAndRemember step) []step {
			return []step{cut, rejectSignature, cutAndRemember, rejectSignature}
		}, []bool{true, true, false, false}, true},
	} {
		for path, run := range handlerRuns {
			t.Run(tc.name+", "+path, func(t *testing.T) {
				withRecoveredStore(t)
				log := &bodyLog{}
				backend, _ := stepBackend(log, tc.steps(func(w http.ResponseWriter) { remember(t); cut(w) })...)
				reasoningHandlerSetup(t, backend)
				withRecovery(t, true)
				remember(t)

				out := run(t, toolTurnRequest(reasoningTestModel, "tu_t"), logger.NewLogger(100))
				if failed := strings.Contains(out, "Kiro rejected a reasoning signature"); failed != tc.fails {
					t.Errorf("failed = %v, want %v; answer:\n%s", failed, tc.fails, out)
				}
				if answered := strings.Contains(out, "The file is written."); answered == tc.fails {
					t.Errorf("answered = %v, want %v; answer:\n%s", answered, !tc.fails, out)
				}
				var got []bool
				for _, body := range log.all() {
					got = append(got, strings.Contains(body, `"reasoningContent"`))
				}
				if !slices.Equal(got, tc.withReasoning) {
					t.Errorf("requests with reasoning = %v, want %v", got, tc.withReasoning)
				}
			})
		}
	}
}

// A recovery request that finds the credits gone moves the proxy to the next
// identity, which serves the client's resend.
func TestRecoveryRequestWithoutCreditsMovesToTheNextIdentity(t *testing.T) {
	for path, run := range handlerRuns {
		t.Run(path, func(t *testing.T) {
			withRecoveredStore(t)
			sent := &sentRequests{}
			streamTestSetup(t, sent.backend(cutAfter(frameToolStart), rejectWith(402, quotaBody), writtenAnswer))
			withFallbackProfile(t, primaryToken())
			withRecovery(t, true)

			out := run(t, testRequest(), logger.NewLogger(50))
			if strings.Contains(out, "invalid_request_error") || !strings.Contains(out, `"error"`) {
				t.Errorf("want an error the client resends, got:\n%s", out)
			}
			if out = run(t, testRequest(), logger.NewLogger(50)); !strings.Contains(out, "The file is written.") {
				t.Errorf("the resend was not served:\n%s", out)
			}
			sent.check(t, "primary-token arn:primary", "primary-token arn:primary", "kiro2-token arn:kiro2")
		})
	}
}

// With no identity left the client gets the error of a first request.
func TestRecoveryRequestWithoutCreditsAndNoIdentityLeft(t *testing.T) {
	for path, run := range handlerRuns {
		t.Run(path, func(t *testing.T) {
			withRecoveredStore(t)
			sent := &sentRequests{}
			streamTestSetup(t, sent.backend(cutAfter(frameToolStart), rejectWith(402, quotaBody)))
			withRecovery(t, true)

			out := run(t, testRequest(), logger.NewLogger(50))
			if !strings.Contains(out, "invalid_request_error") || !strings.Contains(out, "Kiro credits exhausted (MONTHLY_REQUEST_COUNT): every configured identity is unavailable") {
				t.Errorf("want the error for exhausted credits, got:\n%s", out)
			}
			sent.check(t, "primary-token arn:primary", "primary-token arn:primary")
		})
	}
}

func TestClassifyRecoveryError(t *testing.T) {
	kiro := func(status int, body string) error { return &kiroRejection{status, []byte(body)} }
	for _, tc := range []struct {
		name     string
		err      error
		fallback bool
		message  string // of the terminal error; "" when it is retryable
		active   string // identity afterwards
	}{
		{"not an answer from Kiro", errors.New("connection reset"), false, "", ""},
		{"terminal, wrapped", fmt.Errorf("recovery: %w", kiro(403, accessDeniedBody)), false, `Kiro rejected model "claude-x"`, ""},
		{"transient", kiro(429, `{"message":"slow down"}`), false, "", ""},
		{"rejected bearer", kiro(403, invalidBearer), false, "", ""},
		{"402 with another identity", kiro(402, quotaBody), true, "", "kiro2"},
		{"402 with no identity left", kiro(402, quotaBody), false, "Kiro credits exhausted (MONTHLY_REQUEST_COUNT)", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			streamTestSetup(t, func(http.ResponseWriter, *http.Request) { t.Error("nothing is sent to Kiro here") })
			if tc.fallback {
				withFallbackProfile(t, primaryToken())
			}
			got, terminal := classifyRecoveryError(tc.err, currentIdentity(), primaryToken(), rejectedRequest{model: "claude-x", kiroModel: "kiro-x"})
			if terminal != (tc.message != "") || !strings.HasPrefix(got.message, tc.message) {
				t.Errorf("got %+v, terminal %v; want message %q", got, terminal, tc.message)
			}
			if !terminal && got != (clientError{}) {
				t.Errorf("a retryable error carries %+v", got)
			}
			if profile.Active() != tc.active {
				t.Errorf("active identity = %q, want %q", profile.Active(), tc.active)
			}
		})
	}
}

// sentRequests records the bearer and profileArn of every backend request.
type sentRequests struct {
	mu   sync.Mutex
	seen []string
}

func (s *sentRequests) backend(steps ...step) http.HandlerFunc {
	log := &bodyLog{}
	answer, _ := stepBackend(log, steps...)
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_, rest, _ := strings.Cut(string(raw), `"profileArn":"`)
		arn, _, _ := strings.Cut(rest, `"`)
		s.mu.Lock()
		s.seen = append(s.seen, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")+" "+arn)
		s.mu.Unlock()
		answer(w, r)
	}
}

func (s *sentRequests) check(t *testing.T, want ...string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(s.seen, want) {
		t.Errorf("backend requests (bearer and profile) = %q, want %q", s.seen, want)
	}
}

// A recovery request whose bearer Kiro rejects recovers as a first request
// does: refresh once per client request, or take the current identity.
func TestRecoveryRequestRecoversFromARejectedBearer(t *testing.T) {
	const first, renewed, reserve = "primary-token arn:primary", "renewed-token arn:primary", "kiro2-token arn:kiro2"
	reject := rejectWith(403, invalidBearer)
	cut := cutAfter(frameToolStart)
	for _, tc := range []struct {
		name      string
		steps     []step
		fallback  bool
		want      []string // bearer and profile of each backend request
		refreshes int32
		fails     bool
	}{
		{"the refreshed bearer works", []step{cut, reject, writtenAnswer}, false,
			[]string{first, first, renewed}, 1, false},
		{"the refreshed bearer is rejected, another identity works", []step{cut, reject, reject, writtenAnswer}, true,
			[]string{first, first, renewed, reserve}, 1, false},
		{"the proxy moved to another identity meanwhile", []step{cut, func(w http.ResponseWriter) {
			if _, _, err := switchToFallbackIdentity(currentIdentity(), primaryToken()); err != nil {
				t.Error(err)
			}
			reject(w)
		}, writtenAnswer}, true, []string{first, first, reserve}, 0, false},
		{"the first request already refreshed", []step{reject, cut, reject}, false,
			[]string{first, renewed, renewed}, 1, true},
		{"a later recovery uses the refreshed bearer", []step{cut, reject, cut, writtenAnswer}, false,
			[]string{first, first, renewed, renewed}, 1, false},
	} {
		for path, run := range handlerRuns {
			t.Run(tc.name+", "+path, func(t *testing.T) {
				withRecoveredStore(t)
				sent := &sentRequests{}
				streamTestSetup(t, sent.backend(tc.steps...))
				primary := primaryToken()
				primary.AuthMethod, primary.RefreshToken = "Social", "r"
				if tc.fallback {
					withFallbackProfile(t, primary)
				} else {
					withIdentities(t, map[string]TokenData{"": primary})
				}
				refreshes := withRefresh(t)
				withRecovery(t, true)

				out := run(t, testRequest(), logger.NewLogger(100))
				if failed := strings.Contains(out, `"error"`); failed != tc.fails {
					t.Errorf("failed = %v, want %v; answer:\n%s", failed, tc.fails, out)
				}
				if answered := strings.Contains(out, "The file is written."); answered == tc.fails {
					t.Errorf("answered = %v, want %v; answer:\n%s", answered, !tc.fails, out)
				}
				sent.check(t, tc.want...)
				if got := refreshes.Load(); got != tc.refreshes {
					t.Errorf("refreshes = %d, want %d", got, tc.refreshes)
				}
				if tc.fallback && profile.Active() != "kiro2" {
					t.Errorf("active identity = %q, want kiro2", profile.Active())
				}
			})
		}
	}
}

// A first request that changes identity after a rejected bearer logs the
// identity that was rejected, and the one it moved to.
func TestRejectedBearerLogNamesTheRejectedIdentity(t *testing.T) {
	reject := rejectWith(403, invalidBearer)
	for path, run := range handlerRuns {
		t.Run(path, func(t *testing.T) {
			sent := &sentRequests{}
			streamTestSetup(t, sent.backend(reject, reject, writtenAnswer))
			primary := primaryToken()
			primary.AuthMethod, primary.RefreshToken = "Social", "r"
			withFallbackProfile(t, primary)
			withRefresh(t)

			lg := logger.NewLogger(100)
			run(t, testRequest(), lg)
			sent.check(t, "primary-token arn:primary", "renewed-token arn:primary", "kiro2-token arn:kiro2")
			if !loggedLine(lg, logger.LogTypeInf, "Bearer of identity default rejected", "moved to identity kiro2") {
				t.Errorf("the log does not name both identities: %+v", lg.GetEntries())
			}
		})
	}
}
