package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

const desktopOrigin = "app://localhost" // Claude Desktop's bundled UI

// origins are Origin headers and whether the proxy takes requests from them.
// The empty one stands for a request without the header.
var origins = map[string]bool{
	"":                                true,
	desktopOrigin:                     true,
	"http://localhost":                true,
	"http://localhost:5173":           true,
	"https://localhost:8443":          true,
	"http://127.0.0.1:8080":           true,
	"http://[::1]:3000":               true,
	"null":                            false,
	"https://evil.example":            false,
	"http://localhost.evil.example":   false,
	"http://evil.example/localhost":   false,
	"evil.example/localhost":          false,
	"http://localhost@evil.example":   false,
	"http://evil.example@localhost":   false,
	"http://127.0.0.1.evil.example":   false,
	"http://evil.example#localhost":   false,
	"http://notlocalhost":             false,
	"http://127.0.0.2":                false,
	"app://localhost:80":              false,
	"app://evil.example":              false,
	"file://localhost":                false,
	"chrome-extension://localhost":    false,
	"localhost":                       false,
	"http://localhost https://x.test": false,
	"HTTP://localhost":                false,
	"http://localhost/":               false,
	"http://localhost.":               false,
	"http://localhost:":               false,
	"http://localhost:abc":            false,
	"http://localhost:0":              false,
	"http://127.0.0.1:99999":          false,
	"http://127.1":                    false,
	"http://0.0.0.0":                  false,
	"http://[::ffff:127.0.0.1]:80":    false,
	"http://[0:0:0:0:0:0:0:1]":        false,
	"http://user:pw@localhost":        false,
}

// assertCORS checks the CORS headers of an answer to a request from origin:
// that origin and nothing else when it was sent, and none without it.
func assertCORS(t *testing.T, header http.Header, origin string) {
	t.Helper()
	var allow []string
	if origin != "" {
		allow = []string{origin}
	}
	if got := header.Values("Access-Control-Allow-Origin"); !slices.Equal(got, allow) {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, allow)
	}
	if got := slices.Contains(header.Values("Vary"), "Origin"); got != (origin != "") {
		t.Errorf("Vary = %q for the origin %q", header.Values("Vary"), origin)
	}
}

// assertRefused checks the answer to an origin that is not allowed.
func assertRefused(t *testing.T, rec *httptest.ResponseRecorder, origin string) {
	t.Helper()
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
	errType, message := errorEnvelope(t, rec.Body.String())
	if errType != "permission_error" || !strings.Contains(message, origin) {
		t.Errorf("error = %q %q, want a permission_error naming %q", errType, message, origin)
	}
	for name := range rec.Header() {
		if strings.HasPrefix(name, "Access-Control-") {
			t.Errorf("a refused request got the header %s", name)
		}
	}
}

// Only a local page or Claude Desktop may use the proxy from a browser. Any
// other page is refused before anything runs, with or without a preflight.
func TestRequestsAreTakenOnlyFromAllowedOrigins(t *testing.T) {
	const body = `{"model":"claude-sonnet-4-5","max_tokens":10,"stream":%v,"messages":[{"role":"user","content":"hi"}]}`
	for _, tc := range []struct {
		name, method, path, body string
		status, backend          int // answer and backend requests when allowed
	}{
		{"messages, preflight", http.MethodOptions, "/v1/messages", "", http.StatusNoContent, 0},
		{"messages, stream", http.MethodPost, "/v1/messages", fmt.Sprintf(body, true), http.StatusOK, 1},
		{"messages, non-stream", http.MethodPost, "/v1/messages", fmt.Sprintf(body, false), http.StatusOK, 1},
		{"count_tokens, preflight", http.MethodOptions, countTokensPath, "", http.StatusNoContent, 0},
		{"count_tokens", http.MethodPost, countTokensPath, fmt.Sprintf(body, false), http.StatusOK, 0},
		{"models, preflight", http.MethodOptions, "/v1/models", "", http.StatusNoContent, 0},
		{"models", http.MethodGet, "/v1/models", "", http.StatusOK, 0},
	} {
		for origin, allowed := range origins {
			t.Run(fmt.Sprintf("%s from %q", tc.name, origin), func(t *testing.T) {
				log := &bodyLog{}
				backend, _ := stepBackend(log, writtenAnswer)
				streamTestSetup(t, backend)
				req := proxyRequest(tc.method, tc.path, strings.NewReader(tc.body))
				// A simple request: a browser sends it without a preflight.
				req.Header.Set("Content-Type", "text/plain")
				if origin != "" {
					req.Header.Set("Origin", origin)
				}
				lg := logger.NewLogger(50)
				rec := httptest.NewRecorder()
				buildServerMux(lg).ServeHTTP(rec, req)

				if !allowed {
					assertRefused(t, rec, origin)
					if n := len(log.all()); n != 0 {
						t.Errorf("the backend received %d requests from a refused origin", n)
					}
					if !loggedLine(lg, logger.LogTypeErr, origin, tc.path) {
						t.Errorf("the refusal is not in the log: %+v", lg.GetEntries())
					}
					return
				}
				if rec.Code != tc.status || len(log.all()) != tc.backend {
					t.Errorf("status = %d after %d backend requests, want %d after %d", rec.Code, len(log.all()), tc.status, tc.backend)
				}
				assertCORS(t, rec.Header(), origin)
			})
		}
	}
}

// Every Origin header has to be allowed, and one without a value is not.
func TestEveryOriginHeaderMustBeAllowed(t *testing.T) {
	for _, sent := range [][]string{
		{""},
		{desktopOrigin, "https://evil.example"},
		{"https://evil.example", desktopOrigin},
		{desktopOrigin, ""},
	} {
		for _, method := range []string{http.MethodPost, http.MethodOptions} {
			t.Run(fmt.Sprintf("%s %q", method, sent), func(t *testing.T) {
				streamTestSetup(t, func(http.ResponseWriter, *http.Request) { t.Error("the backend received a request") })
				req := proxyRequest(method, "/v1/messages", strings.NewReader(streamRequestBody))
				req.Header["Origin"] = sent
				rec := httptest.NewRecorder()
				buildServerMux(logger.NewLogger(10)).ServeHTTP(rec, req)
				assertRefused(t, rec, strings.Join(sent, ", "))
			})
		}
	}
}

// A page chooses its Origin, its Host and the path, so what the answer and the
// log repeat of them is short and has nothing a terminal would act on.
func TestRefusedValuesAreCutAndQuoted(t *testing.T) {
	long := strings.Repeat("€", 1000) // three bytes each: the limit falls inside one
	for name, set := range map[string]func(*http.Request){
		"origin": func(r *http.Request) { r.Header.Set("Origin", "https://\u202e"+long) },
		"many origins": func(r *http.Request) {
			r.Header["Origin"] = strings.Split(strings.Repeat("https://\u202e.example ", 500), " ")
		},
		"host": func(r *http.Request) { r.Host = "\u202e" + long },
		"path": func(r *http.Request) {
			r.Host = "\u202eevil.example"
			r.URL.Path = "/" + long
		},
	} {
		t.Run(name, func(t *testing.T) {
			req := proxyRequest(http.MethodGet, "/health", nil)
			set(req)
			lg := logger.NewLogger(10)
			rec := httptest.NewRecorder()
			buildServerMux(lg).ServeHTTP(rec, req)
			assertRefused(t, rec, `"`)
			_, message := errorEnvelope(t, rec.Body.String())
			var logged string
			for _, e := range lg.GetEntries() {
				if e.Type == logger.LogTypeErr {
					logged = e.Body
				}
			}
			for where, text := range map[string]string{"answer": message, "log": logged} {
				if text == "" || len(text) > 1000 {
					t.Errorf("%s: %d bytes, want a short text", where, len(text))
				}
				if !strings.Contains(text, `\u202e`) || strings.ContainsAny(text, "\u202e\ufffd") {
					t.Errorf("%s: want the text quoted and cut between characters, got %q", where, text)
				}
			}
		})
	}
}

// Go's client gives canonical names; a map built by hand may not have them.
func TestCopyUpstreamHeadersIgnoresTheCaseOfNames(t *testing.T) {
	dst := http.Header{"Vary": {"Origin"}, "Access-Control-Allow-Origin": {desktopOrigin}}
	copyUpstreamHeaders(dst, http.Header{
		"access-control-allow-origin": {"*"},
		"vary":                        {"Accept-Encoding"},
		"request-id":                  {"up_1"},
	})
	want := http.Header{"Vary": {"Origin", "Accept-Encoding"}, "Access-Control-Allow-Origin": {desktopOrigin}, "Request-Id": {"up_1"}}
	if !reflect.DeepEqual(dst, want) {
		t.Errorf("headers = %v, want %v", dst, want)
	}
}

// No route takes a request from another site, whatever it answers otherwise,
// and none has the wildcard left. /agents never lets another origin read it.
func TestEveryRouteChecksTheOrigin(t *testing.T) {
	streamTestSetup(t, func(http.ResponseWriter, *http.Request) { t.Error("the backend received a request") })
	// /credits asks Kiro for the usage: a local server answers it here.
	usage := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(usage.Close)
	cfg := *config.Get()
	cfg.Advanced.CreditsEndpoint = usage.URL
	withConfig(t, &cfg)
	mux := buildServerMux(logger.NewLogger(100))
	for path, readable := range map[string]bool{
		"/v1/messages": true, countTokensPath: true, "/v1/models": true, "/credits": true,
		"/credits/history": true, "/resolve?model=glm-5": true,
		"/agents": false, "/health": false, "/dashboard": false, "/unknown": false,
	} {
		send := func(origins ...string) *httptest.ResponseRecorder {
			req := proxyRequest(http.MethodGet, path, nil)
			for _, o := range origins {
				req.Header.Add("Origin", o)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			return rec
		}
		t.Run(path, func(t *testing.T) {
			assertRefused(t, send("https://evil.example"), "https://evil.example")
			assertRefused(t, send(desktopOrigin, "https://evil.example"), "https://evil.example")
			assertCORS(t, send().Header(), "")
			rec := send(desktopOrigin)
			if rec.Code == http.StatusForbidden {
				t.Errorf("the allowed origin was refused: %s", rec.Body.String())
			}
			if readable {
				assertCORS(t, rec.Header(), desktopOrigin)
			} else {
				assertCORS(t, rec.Header(), "")
			}
		})
	}
}

// In direct mode Anthropic's own CORS headers do not replace the proxy's.
func TestDirectModeKeepsTheProxysCORSHeaders(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/event-stream"} {
		for _, path := range []string{"/v1/messages", countTokensPath} {
			for _, origin := range []string{"", desktopOrigin} {
				t.Run(fmt.Sprintf("%s %s from %q", path, contentType, origin), func(t *testing.T) {
					withAnthropicDirect(t, func(*http.Request) (*http.Response, error) {
						h := http.Header{"Content-Type": {contentType}, "Request-Id": {"up_1"}, "Vary": {"Accept-Encoding"}}
						h.Set("Access-Control-Allow-Origin", "*")
						h.Set("Access-Control-Expose-Headers", "request-id")
						return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(strings.NewReader("{}"))}, nil
					})
					req := proxyRequest(http.MethodPost, path, strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
					if origin != "" {
						req.Header.Set("Origin", origin)
					}
					rec := httptest.NewRecorder()
					buildServerMux(logger.NewLogger(10)).ServeHTTP(rec, req)
					assertCORS(t, rec.Header(), origin)
					if rec.Header().Get("Request-Id") != "up_1" || !slices.Contains(rec.Header().Values("Vary"), "Accept-Encoding") {
						t.Errorf("Anthropic's other headers are missing: %v", rec.Header())
					}
				})
			}
		}
	}
}

// An allowed origin can read every answer that comes from Kiro, with and
// without streaming.
func TestMessagesAnswersCarryCORS(t *testing.T) {
	for name, tc := range map[string]struct {
		answer step
		status int // without streaming
	}{
		"success":         {writtenAnswer, http.StatusOK},
		"terminal error":  {rejectAsTooLong, http.StatusBadRequest},
		"transient error": {rejectWith(500, `{"message":"boom"}`), http.StatusInternalServerError},
	} {
		for _, stream := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, stream %v", name, stream), func(t *testing.T) {
				backend, _ := stepBackend(&bodyLog{}, tc.answer)
				streamTestSetup(t, backend)
				req := testRequest()
				req.Stream = stream
				raw, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				resp, body := postMessages(t, logger.NewLogger(50), string(raw))
				if !stream && resp.StatusCode != tc.status {
					t.Errorf("status = %d, want %d; body: %s", resp.StatusCode, tc.status, body)
				}
				assertCORS(t, resp.Header, desktopOrigin)
			})
		}
	}
}

// The answers given before Kiro is asked carry the header too.
func TestMessagesEarlyAnswersCarryCORS(t *testing.T) {
	const valid = `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	for _, tc := range []struct {
		name, method, body string
		noToken            bool
		limit              int64
		status             int
	}{
		{name: "not a POST", method: http.MethodGet, status: http.StatusMethodNotAllowed},
		{name: "no token", method: http.MethodPost, body: valid, noToken: true, status: http.StatusInternalServerError},
		{name: "too large", method: http.MethodPost, body: valid, limit: 5, status: http.StatusRequestEntityTooLarge},
		{name: "broken JSON", method: http.MethodPost, body: `{"model":`, status: http.StatusBadRequest},
		{name: "no model", method: http.MethodPost, body: `{"messages":[{"role":"user","content":"hi"}]}`, status: http.StatusBadRequest},
		{name: "no messages", method: http.MethodPost, body: `{"model":"m"}`, status: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := &bodyLog{}
			backend, _ := stepBackend(log, writtenAnswer)
			streamTestSetup(t, backend)
			if tc.noToken {
				withIdentities(t, nil)
			}
			if tc.limit > 0 {
				orig := maxRequestBytes
				maxRequestBytes = tc.limit
				t.Cleanup(func() { maxRequestBytes = orig })
			}
			req := proxyRequest(tc.method, "/v1/messages", strings.NewReader(tc.body))
			req.Header.Set("Origin", desktopOrigin)
			rec := httptest.NewRecorder()
			buildServerMux(logger.NewLogger(10)).ServeHTTP(rec, req)
			if rec.Code != tc.status || len(log.all()) != 0 {
				t.Errorf("status = %d after %d backend requests, want %d after none; body: %s", rec.Code, len(log.all()), tc.status, rec.Body.String())
			}
			assertCORS(t, rec.Header(), desktopOrigin)
		})
	}
}
