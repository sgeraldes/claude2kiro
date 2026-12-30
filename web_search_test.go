package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// searchBackend answers Kiro's MCP endpoint with status and answer, recording
// what it got.
func searchBackend(t *testing.T, log *bodyLog, status int, answer string) {
	t.Helper()
	streamTestSetup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" {
			t.Errorf("request to %s, want /mcp", r.URL.Path)
		}
		log.add(r)
		w.WriteHeader(status)
		w.Write([]byte(answer))
	})
}

// searchAnswer is the JSON-RPC answer that carries results.
func searchAnswer(t *testing.T, results string) string {
	t.Helper()
	answer, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "result": map[string]any{
		"content": []any{map[string]any{"type": "text", "text": `{"results":` + results + `}`}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(answer)
}

const twoResults = `[{"title":"One","url":"https://go.dev/a","snippet":"FIRST","publishedDate":1787097600000},
	{"title":"Two","url":"https://blog.example.com/b","snippet":"SECOND","publishedDate":null}]`

func searchRequest(stream bool, tool string) string {
	return fmt.Sprintf(`{"model":"claude-sonnet-4-5","max_tokens":10,"stream":%v,"tools":[%s],
		"messages":[{"role":"user","content":[{"type":"text","text":"Perform a web search for the query: go release"}]}]}`, stream, tool)
}

func TestWebSearchIsRunByKiro(t *testing.T) {
	for _, stream := range []bool{true, false} {
		t.Run(fmt.Sprintf("stream %v", stream), func(t *testing.T) {
			log := &bodyLog{}
			searchBackend(t, log, http.StatusOK, searchAnswer(t, twoResults))
			rec := postToMux(searchRequest(stream, webSearchTool))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
			}
			sent := log.all()
			if len(sent) != 1 || !strings.Contains(sent[0], `"arguments":{"query":"go release"}`) || !strings.Contains(sent[0], `"method":"tools/call"`) {
				t.Fatalf("Kiro got %v", sent)
			}
			for _, want := range []string{`"server_tool_use"`, `"web_search_tool_result"`, `https://go.dev/a`, `FIRST`, `SECOND`, `2026-08-19`, `"web_search_requests":1`, `end_turn`} {
				if !strings.Contains(rec.Body.String(), want) {
					t.Errorf("the answer lacks %s: %s", want, rec.Body.String())
				}
			}
			if got := strings.Contains(rec.Body.String(), "event: message_stop"); got != stream {
				t.Errorf("streamed = %v, want %v", got, stream)
			}
		})
	}
}

func TestWebSearchAppliesTheDomainLists(t *testing.T) {
	for _, tc := range []struct{ name, list, kept, left string }{
		{"allowed", `"allowed_domains":["example.com"]`, "SECOND", "FIRST"},
		{"blocked", `"blocked_domains":["example.com"]`, "FIRST", "SECOND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			searchBackend(t, &bodyLog{}, http.StatusOK, searchAnswer(t, twoResults))
			rec := postToMux(searchRequest(false, `{"type":"web_search_20250305","name":"web_search",`+tc.list+`}`))
			if body := rec.Body.String(); !strings.Contains(body, tc.kept) || strings.Contains(body, tc.left) {
				t.Errorf("want %s and not %s: %s", tc.kept, tc.left, body)
			}
		})
	}
}

// A search that fails is reported inside the answer, as Anthropic does.
func TestWebSearchFailureIsReportedInTheAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		answer string
	}{
		"http error": {http.StatusInternalServerError, `{"message":"boom"}`},
		"rpc error":  {http.StatusOK, `{"error":{"message":"boom"}}`},
		"tool error": {http.StatusOK, `{"result":{"isError":true,"content":[{"text":"boom"}]}}`},
	} {
		t.Run(name, func(t *testing.T) {
			searchBackend(t, &bodyLog{}, tc.status, tc.answer)
			rec := postToMux(searchRequest(false, webSearchTool))
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.Contains(body, "web_search_tool_result_error") || !strings.Contains(body, "boom") {
				t.Errorf("status = %d, body %s", rec.Code, body)
			}
		})
	}
}

// Spent credits move the search to the fallback identity, and a bearer replaced
// on disk while the search was out is adopted.
func TestWebSearchRecoversTheIdentity(t *testing.T) {
	renewed := primaryToken()
	renewed.AccessToken = "renewed-token"
	for name, tc := range map[string]struct {
		status int
		body   string
		before func(t *testing.T)
		want   string
	}{
		"credits spent": {http.StatusPaymentRequired, `{"reason":"MONTHLY_REQUEST_COUNT"}`, func(*testing.T) {}, "kiro2-token"},
		"bearer rejected": {http.StatusForbidden, `{"message":"The bearer token included in the request is invalid."}`,
			func(t *testing.T) { writeIdentityToken(t, "", renewed) }, "renewed-token"},
	} {
		t.Run(name, func(t *testing.T) {
			var bearers []string
			answer := searchAnswer(t, twoResults)
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				bearers = append(bearers, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
				if len(bearers) == 1 {
					tc.before(t)
					w.WriteHeader(tc.status)
					w.Write([]byte(tc.body))
					return
				}
				w.Write([]byte(answer))
			}))
			t.Cleanup(backend.Close)
			withIdentities(t, map[string]TokenData{"": primaryToken(), "kiro2": fallbackToken()})
			failoverConfig(t, backend.URL, "kiro2")
			rec := postToMux(searchRequest(false, webSearchTool))
			if !strings.Contains(rec.Body.String(), "FIRST") || len(bearers) != 2 || bearers[1] != tc.want {
				t.Fatalf("bearers = %v, want the second to be %s; body %s", bearers, tc.want, rec.Body.String())
			}
		})
	}
}

func TestFilterByDomainNormalizesBothSides(t *testing.T) {
	for _, entry := range []string{"example.com", "EXAMPLE.com", "https://example.com/path", "example.com:443", "example.com."} {
		got := filterByDomain([]webSearchResult{{URL: "https://Blog.Example.COM./a"}, {URL: "https://evilexample.com/b"}}, nil, []string{entry})
		if len(got) != 1 || got[0].URL != "https://evilexample.com/b" {
			t.Errorf("blocked %q left %v", entry, got)
		}
	}
}

func TestWebSearchRefusesBothDomainLists(t *testing.T) {
	searchBackend(t, &bodyLog{}, http.StatusOK, searchAnswer(t, twoResults))
	rec := postToMux(searchRequest(false, `{"type":"web_search_20250305","name":"web_search","allowed_domains":["a.com"],"blocked_domains":["b.com"]}`))
	if got := assertInvalidRequest(t, rec); !strings.Contains(got, "not both") {
		t.Errorf("message = %q", got)
	}
}
