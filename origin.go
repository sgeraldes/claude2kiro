package main

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// allowedOrigin reports whether the proxy takes requests from the page a
// request comes from. Any page open in the user's browser can reach a local
// port, and a request to this one can spend credits, so only Claude Desktop's
// bundled UI and pages served by this machine are allowed. A request without
// an Origin does not come from a page's script: Claude Code, curl, an SDK.
func allowedOrigin(r *http.Request) bool {
	for _, origin := range r.Header.Values("Origin") {
		if !isLocalOrigin(origin) {
			return false
		}
	}
	return true
}

// isLocalOrigin compares the whole host, so localhost.evil.example is not
// local. An origin is only scheme, host and port: anything more is refused.
func isLocalOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme+"://"+u.Host != origin {
		return false
	}
	switch u.Scheme {
	case "app":
		return u.Host == "localhost"
	case "http", "https":
		return isLoopbackHost(u.Host)
	}
	return false
}

// isLoopbackHost reports whether host, with a port or without one, is a name
// of this machine's loopback, the only address the proxy listens on. A port has
// to be a number from 1 to 65535.
func isLoopbackHost(host string) bool {
	if _, port, err := net.SplitHostPort(host); err == nil {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return false
		}
		// Not the name SplitHostPort gives, which has lost its brackets:
		// [localhost]:80 is not a host.
		host = strings.TrimSuffix(host, ":"+port)
	}
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "[::1]":
		return true
	}
	return false
}

// refusedValueLimit bounds, in bytes, what the refusal repeats of a request.
const refusedValueLimit = 200

func quoteRefused(value string) string {
	return quoteCut(value, refusedValueLimit)
}

// quoteCut quotes a value the sender chose, cut to limit bytes and with
// whatever a terminal or a log would act on escaped.
func quoteCut(value string, limit int) string {
	short := cutBytes(value, limit)
	if short != value {
		return strconv.Quote(short) + "… (cut)"
	}
	return strconv.Quote(short)
}

// guardLocal refuses, before any route runs, the requests a page of another
// site can send to the proxy:
//
//   - with that site's Origin. Refusing to answer the preflight is not enough:
//     a browser sends a simple POST without one;
//   - with that site's Host, when it points its own domain at 127.0.0.1. For the
//     browser those are same-origin, so a GET carries no Origin and the page can
//     read the answer.
//
// lg can be nil: the login callback has no log.
func guardLocal(next http.Handler, lg *logger.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message string
		switch {
		case !isLoopbackHost(r.Host):
			message = fmt.Sprintf("Requests to the host %s are not allowed; use localhost or 127.0.0.1", quoteRefused(r.Host))
		case !allowedOrigin(r):
			message = fmt.Sprintf("Requests from the origin %s are not allowed", quoteRefused(strings.Join(r.Header.Values("Origin"), ", ")))
		default:
			next.ServeHTTP(w, r)
			return
		}
		if lg != nil {
			lg.LogError(fmt.Sprintf("%s (%s)", message, quoteRefused(r.Method+" "+r.URL.Path)))
		}
		writeNonStreamError(w, lg, http.StatusForbidden, "permission_error", message)
	})
}

// allowOrigin lets the page the request comes from read the answer. Without an
// Origin nothing reads the header, so none is sent.
func allowOrigin(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); origin != "" && allowedOrigin(r) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
	}
}

// answerPreflight answers a CORS preflight: the methods the endpoint takes and
// the headers the browser asked for, or the ones Anthropic clients send when it
// named none. The caller has called allowOrigin, as for every answer.
func answerPreflight(w http.ResponseWriter, r *http.Request, methods string) {
	if r.Header.Get("Origin") != "" && allowedOrigin(r) {
		headers := r.Header.Get("Access-Control-Request-Headers")
		if headers == "" {
			headers = "content-type, authorization, x-api-key, anthropic-version, anthropic-beta"
		}
		w.Header().Set("Access-Control-Allow-Methods", methods)
		w.Header().Set("Access-Control-Allow-Headers", headers)
	}
	w.WriteHeader(http.StatusNoContent)
}

// copyUpstreamHeaders copies the headers of an Anthropic response, except its
// CORS headers: who may read an answer of this proxy is decided by allowOrigin.
// Only a map that did not come from net/http can have names in another case.
func copyUpstreamHeaders(dst, src http.Header) {
	for name, values := range src {
		name = http.CanonicalHeaderKey(name)
		switch {
		case strings.HasPrefix(name, "Access-Control-"):
		case name == "Vary":
			dst[name] = append(dst[name], values...)
		default:
			dst[name] = values
		}
	}
}
