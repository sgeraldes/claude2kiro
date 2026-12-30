package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/models"
)

// An empty or cold catalog still lists the curated models, like /v1/models.
func TestDesktopModelDiscoveryFallsBackToStaticList(t *testing.T) {
	handler := desktopModelHandler(http.NotFoundHandler(), func() []models.KiroModel { return nil })
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/desktop/v1/models", nil))
	var list desktopModelList
	if err := json.Unmarshal(resp.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if resp.Code != http.StatusOK || len(list.Data) == 0 || len(list.Data) != len(staticModelList()) {
		t.Fatalf("empty catalog gave %d with %d models", resp.Code, len(list.Data))
	}
}

// Rejections from the Desktop wrapper carry the CORS header the normal routes
// set, so a browser-origin caller can read the error.
func TestDesktopModelErrorsAllowTheOrigin(t *testing.T) {
	catalog := desktopTestCatalog()
	handler := desktopModelHandler(http.NotFoundHandler(), func() []models.KiroModel { return catalog })
	for _, body := range []string{`[]`, `{"model":"` + desktopModelPrefix + `ffffffffffffffff"}`} {
		req := httptest.NewRequest(http.MethodPost, "/desktop/v1/messages", strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:3000")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != http.StatusBadRequest || resp.Header().Get("Access-Control-Allow-Origin") == "" {
			t.Errorf("body %s: got %d, CORS %q", body, resp.Code, resp.Header().Get("Access-Control-Allow-Origin"))
		}
	}
}

// The identity rewrite and the model replacement together keep the forwarded
// length equal to the bytes the next handler reads.
func TestDesktopIdentityRewriteKeepsContentLength(t *testing.T) {
	catalog := desktopTestCatalog()
	alias := desktopModels(catalog).Data[1].ID
	body := `{"model":"` + alias + `","system":"You are powered by the model ` + alias + `.","messages":[{"role":"user","content":"You are powered by the model ` + alias + `."}]}`
	var forwarded string
	var length int64
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		forwarded, length = string(raw), r.ContentLength
		if r.Header.Get("Content-Length") != "" && r.Header.Get("Content-Length") != itoa64(length) {
			t.Errorf("Content-Length header %q, body length %d", r.Header.Get("Content-Length"), length)
		}
	})
	handler := desktopModelHandler(next, func() []models.KiroModel { return catalog })
	req := httptest.NewRequest(http.MethodPost, "/desktop/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Length", itoa64(int64(len(body))))
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if int64(len(forwarded)) != length {
		t.Fatalf("forwarded %d bytes with ContentLength %d", len(forwarded), length)
	}
	if !strings.Contains(forwarded, `"model":"gpt-6.2-astra"`) {
		t.Errorf("model not replaced: %s", forwarded)
	}
	if !strings.Contains(forwarded, `"content":"You are powered by the model `+alias+`."`) {
		t.Errorf("user content was altered: %s", forwarded)
	}
	if strings.Contains(forwarded, `"system":"You are powered by the model `+alias+`."`) {
		t.Errorf("system identity was not rewritten: %s", forwarded)
	}
}

// A proxy without /desktop routes is reported as such, so `claude2kiro desktop`
// can fall back to the plain gateway URL instead of exiting.
func TestDesktopModelsConfigDetectsOlderProxy(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	old := httptest.NewServer(http.NotFoundHandler())
	defer old.Close()
	if err := ensureDesktopModelsGatewayConfig(old.URL); !errors.Is(err, errDesktopRoutesMissing) {
		t.Fatalf("older proxy: got %v, want errDesktopRoutesMissing", err)
	}
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
