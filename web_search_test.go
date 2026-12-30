package main

import (
	"encoding/json"
	"fmt"
	"net/http"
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
