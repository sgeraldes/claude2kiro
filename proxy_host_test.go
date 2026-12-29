package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// proxyRequest is httptest.NewRequest for a request to the proxy's server: it
// carries a loopback Host, as a client's does, instead of example.com.
func proxyRequest(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Host = "127.0.0.1:8080"
	return r
}

// A page can point its own domain at 127.0.0.1 and then send requests that are
// same-origin for the browser, a GET without an Origin among them. Its Host is
// still that domain, so it is refused before anything runs.
func TestRequestsAreTakenOnlyForALoopbackHost(t *testing.T) {
	for host, allowed := range map[string]bool{
		"127.0.0.1:8080":            true,
		"127.0.0.1":                 true,
		"localhost:8080":            true,
		"localhost":                 true,
		"LOCALHOST:8080":            true,
		"[::1]:8080":                true,
		"[::1]":                     true,
		"":                          false,
		":8080":                     false,
		"::1":                       false,
		"evil.example:8080":         false,
		"localhost.evil.example":    false,
		"127.0.0.1.evil.example:80": false,
		"evil.example:127.0.0.1":    false,
		"notlocalhost:8080":         false,
		"[::2]:8080":                false,
		"[::1].evil.example:80":     false,
		"192.168.1.10:8080":         false,
	} {
		for _, tc := range []struct{ method, path, body string }{
			{http.MethodGet, "/credits", ""},
			{http.MethodPost, "/v1/messages", streamRequestBody},
		} {
			t.Run(fmt.Sprintf("%s %s on %q", tc.method, tc.path, host), func(t *testing.T) {
				var hits atomic.Int32 // of both simulated backends
				streamTestSetup(t, func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					writtenAnswer(w)
				})
				usage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					io.WriteString(w, `{}`)
				}))
				t.Cleanup(usage.Close)
				cfg := *config.Get()
				cfg.Advanced.CreditsEndpoint = usage.URL
				withConfig(t, &cfg)

				req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
				req.Host = host
				lg := logger.NewLogger(50)
				rec := httptest.NewRecorder()
				buildServerMux(lg).ServeHTTP(rec, req)

				if allowed {
					if rec.Code == http.StatusForbidden || hits.Load() != 1 {
						t.Errorf("status = %d after %d backend requests, want it served after 1; body: %s", rec.Code, hits.Load(), rec.Body.String())
					}
					return
				}
				assertRefused(t, rec, fmt.Sprintf("%q", host))
				if n := hits.Load(); n != 0 {
					t.Errorf("the backend received %d requests for a refused host", n)
				}
				if !loggedLine(lg, logger.LogTypeErr, fmt.Sprintf("%q", host), tc.path) {
					t.Errorf("the refusal is not in the log: %+v", lg.GetEntries())
				}
			})
		}
	}
}

// Over a real connection, as Claude Code and the attach check reach the proxy.
func TestProxyServesARealLoopbackConnection(t *testing.T) {
	proxy := httptest.NewServer(buildServerMux(logger.NewLogger(10)))
	defer proxy.Close()
	for _, url := range []string{proxy.URL, strings.Replace(proxy.URL, "127.0.0.1", "localhost", 1)} {
		resp, err := http.Get(url + "/health")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s/health = %d, want 200", url, resp.StatusCode)
		}
	}
}
