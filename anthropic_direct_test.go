package main

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// withAnthropicDirect turns direct mode on with upstream in Anthropic's place.
// Every other request fails.
func withAnthropicDirect(t *testing.T, upstream func(*http.Request) (*http.Response, error)) {
	t.Helper()
	streamTestSetup(t, func(w http.ResponseWriter, r *http.Request) { t.Error("Kiro received a request in direct mode") })
	cfg := *config.Get()
	cfg.Advanced.AnthropicDirect = true
	withConfig(t, &cfg)
	orig := proxyHttpClient
	proxyHttpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.anthropic.com" {
			return nil, errors.New("unexpected host " + r.URL.Host)
		}
		return upstream(r)
	})}
	t.Cleanup(func() { proxyHttpClient = orig })
}

// Direct mode forwards both endpoints to the same path at Anthropic and gives
// the client the answer as it came, compressed or not; the log gets it readable.
func TestAnthropicDirectForwardsToTheSamePath(t *testing.T) {
	const body = `{"model":"claude-sonnet-4-5","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	const answer = `{"input_tokens":4321}`
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	if _, err := io.WriteString(zw, answer); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/messages", countTokensPath} {
		for encoding, sent := range map[string]string{"": answer, "gzip": zipped.String()} {
			t.Run(path+" "+encoding, func(t *testing.T) {
				var gotPath, gotKey, gotBody string
				withAnthropicDirect(t, func(r *http.Request) (*http.Response, error) {
					raw, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					gotPath, gotKey, gotBody = r.URL.Path, r.Header.Get("X-Api-Key"), string(raw)
					h := http.Header{"Content-Type": {"application/json"}, "Request-Id": {"up_1"}}
					if encoding != "" {
						h.Set("Content-Encoding", encoding)
					}
					return &http.Response{StatusCode: http.StatusTeapot, Header: h, Body: io.NopCloser(strings.NewReader(sent))}, nil
				})
				lg := logger.NewLogger(20)
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				req.Header.Set("X-Api-Key", "test-key")
				rec := httptest.NewRecorder()
				buildServerMux(lg).ServeHTTP(rec, req)

				if gotPath != path || gotKey != "test-key" || gotBody != body {
					t.Errorf("upstream got path %q, key %q, body %q", gotPath, gotKey, gotBody)
				}
				if rec.Code != http.StatusTeapot || rec.Header().Get("Request-Id") != "up_1" || rec.Header().Get("Content-Encoding") != encoding || rec.Body.String() != sent {
					t.Errorf("client got %d %v %q, want the upstream answer unchanged", rec.Code, rec.Header(), rec.Body.String())
				}
				if !loggedLine(lg, logger.LogTypeRes, answer) {
					t.Errorf("the log lacks the readable answer: %+v", lg.GetEntries())
				}
			})
		}
	}
}

func TestCountTokensDirectModeUpstreamFailure(t *testing.T) {
	withAnthropicDirect(t, func(*http.Request) (*http.Response, error) { return nil, errors.New("no route") })
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, countTokensPath, strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	handleCountTokens(rec, req, logger.NewLogger(10))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"type":"api_error"`) {
		t.Fatalf("got %d %s, want a 502 api_error envelope", rec.Code, rec.Body.String())
	}
}
