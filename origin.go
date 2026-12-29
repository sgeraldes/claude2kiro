package main

import (
	"fmt"
	"net/http"
	"net/url"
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
// of this machine's loopback, the only address the proxy listens on. The colons
// inside the brackets of an IPv6 address are not the port's.
func isLoopbackHost(host string) bool {
	if i := strings.LastIndexByte(host, ':'); i > strings.LastIndexByte(host, ']') {
		host = host[:i]
	}
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "[::1]":
		return true
	}
	return false
}

// guardLocal refuses, before any route runs, the requests a page of another
// site can send to the proxy:
//
//   - with that site's Origin. Refusing to answer the preflight is not enough:
//     a browser sends a simple POST without one;
//   - with that site's Host, when it points its own domain at 127.0.0.1. For the
//     browser those are same-origin, so a GET carries no Origin and the page can
//     read the answer.
func guardLocal(next http.Handler, lg *logger.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message string
		switch {
		case !isLoopbackHost(r.Host):
			message = fmt.Sprintf("Requests to the host %q are not allowed; use localhost or 127.0.0.1", r.Host)
		case !allowedOrigin(r):
			message = fmt.Sprintf("Requests from the origin %s are not allowed", strings.Join(r.Header.Values("Origin"), ", "))
		default:
			next.ServeHTTP(w, r)
			return
		}
		lg.LogError(fmt.Sprintf("%s (%s %s)", message, r.Method, r.URL.Path))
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
func copyUpstreamHeaders(dst, src http.Header) {
	for name, values := range src {
		switch {
		case strings.HasPrefix(name, "Access-Control-"):
		case name == "Vary":
			dst[name] = append(dst[name], values...)
		default:
			dst[name] = values
		}
	}
}
