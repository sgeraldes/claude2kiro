package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
		"localhost.":                false,
		"localhost:":                false,
		"localhost:abc":             false,
		"localhost:0":               false,
		"localhost:+80":             false,
		"localhost:65535":           true,
		"127.0.0.1:65536":           false,
		"127.0.0.1:99999":           false,
		"[::1]:":                    false,
		"[localhost]:8080":          false,
		"127.1":                     false,
		"0.0.0.0:8080":              false,
		"[::ffff:127.0.0.1]":        false,
		"[0:0:0:0:0:0:0:1]":         false,
		"user@localhost":            false,
		"2130706433":                false,
		"0x7f.0.0.1":                false,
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

// What Go's server makes of requests no browser sends, written by hand on a
// real connection.
func TestRawRequestsOnARealConnection(t *testing.T) {
	streamTestSetup(t, func(http.ResponseWriter, *http.Request) { t.Error("Kiro received a request") })
	usage := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the credits were read") }))
	t.Cleanup(usage.Close)
	cfg := *config.Get()
	cfg.Advanced.CreditsEndpoint = usage.URL
	withConfig(t, &cfg)
	proxy := httptest.NewServer(buildServerMux(logger.NewLogger(50)))
	t.Cleanup(proxy.Close)

	for _, tc := range []struct {
		name, request string
		status        int
	}{
		{"plain", "GET /health HTTP/1.1\r\nHost: localhost\r\n", http.StatusOK},
		// The host of an absolute target replaces the Host header.
		{"absolute target on another host", "GET http://evil.example/credits HTTP/1.1\r\nHost: localhost\r\n", http.StatusForbidden},
		{"absolute target on this host", "GET http://localhost/health HTTP/1.1\r\nHost: evil.example\r\n", http.StatusOK},
		{"HTTP/1.0 without Host", "GET /credits HTTP/1.0\r\n", http.StatusForbidden},
		{"HTTP/1.1 without Host", "GET /credits HTTP/1.1\r\n", http.StatusBadRequest},
		{"two Hosts, the local one first", "GET /credits HTTP/1.1\r\nHost: localhost\r\nHost: evil.example\r\n", http.StatusBadRequest},
		{"two Hosts, the local one last", "GET /credits HTTP/1.1\r\nHost: evil.example\r\nHost: localhost\r\n", http.StatusBadRequest},
		{"two Origins", "GET /credits HTTP/1.1\r\nHost: localhost\r\nOrigin: app://localhost\r\nOrigin: https://evil.example\r\n", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := net.Dial("tcp", proxy.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(conn, tc.request+"Connection: close\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				body, _ := io.ReadAll(resp.Body)
				t.Errorf("status = %d, want %d; body: %s", resp.StatusCode, tc.status, body)
			}
		})
	}
}

// The browser comes back from the login with a plain GET. Another site that
// points its domain here cannot end the login in progress.
func TestLoginCallbackIsGuarded(t *testing.T) {
	const good = "/oauth/callback?state=s1&code=c1"
	for _, tc := range []struct {
		name, host, origin, target string
		status                     int
		code                       string
		failed                     bool
	}{
		{"the browser comes back", "127.0.0.1:50123", "", good, http.StatusOK, "c1", false},
		{"another host", "evil.example:50123", "", good, http.StatusForbidden, "", false},
		{"another host, wrong state", "evil.example:50123", "", "/oauth/callback?state=x", http.StatusForbidden, "", false},
		{"another origin, wrong state", "127.0.0.1:50123", "https://evil.example", "/oauth/callback?state=x", http.StatusForbidden, "", false},
		{"wrong state", "127.0.0.1:50123", "", "/oauth/callback?state=x&code=c1", http.StatusBadRequest, "", true},
		{"the login was refused", "127.0.0.1:50123", "", "/oauth/callback?state=s1&error=access_denied", http.StatusBadRequest, "", true},
		{"no code", "127.0.0.1:50123", "", "/oauth/callback?state=s1", http.StatusBadRequest, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var code string
			failed := false
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			loginCallbackHandler("s1", func(error) { failed = true }, func(c string) { code = c }).ServeHTTP(rec, req)
			if rec.Code != tc.status || code != tc.code || failed != tc.failed {
				t.Errorf("status %d, code %q, failed %v; want %d, %q, %v", rec.Code, code, failed, tc.status, tc.code, tc.failed)
			}
		})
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
