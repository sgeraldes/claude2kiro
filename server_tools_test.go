package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

const (
	webSearchTool = `{"type":"web_search_20250305","name":"web_search","max_uses":8}`
	webFetchTool  = `{"type":"web_fetch_20250910","name":"web_fetch"}`
)

// serverToolsBody is a request with tools (JSON objects).
func serverToolsBody(stream bool, tools ...string) string {
	return fmt.Sprintf(`{"model":"claude-sonnet-4-5","max_tokens":10,"stream":%v,"tools":[%s],"tool_choice":{"type":"auto"},"messages":%s}`,
		stream, strings.Join(tools, ","), noToolsUsed)
}

func TestServerToolKind(t *testing.T) {
	for tool, want := range map[string]string{
		webSearchTool: "web_search",
		`{"type":"web_search_20260209","name":"web_search"}`: "web_search",
		webFetchTool: "web_fetch",
		`{"type":"code_execution_20250825","name":"code_execution"}`: "code_execution",
		// A kind that does not exist yet.
		`{"type":"new_thing_20990101","name":"new_thing"}`: "new_thing",
		// The client runs these.
		`{"name":"web_search","description":"d","input_schema":{"type":"object"}}`:                  "",
		`{"type":"custom","name":"web_search","input_schema":{"type":"object"}}`:                    "",
		`{"type":"web_search_20250305","name":"mine","input_schema":{"type":"object"}}`:             "",
		`{"type":"custom","name":"no_schema"}`:                                                      "",
		`{"type":"bash_20250124","name":"bash"}`:                                                    "",
		`{"type":"text_editor_20250728","name":"str_replace_based_edit_tool"}`:                      "",
		`{"type":"computer_20250124","name":"computer","display_width_px":1,"display_height_px":1}`: "",
		`{"type":"memory_20250818","name":"memory"}`:                                                "",
		`{"type":"tool_search_tool_regex_20251119","name":"tool_search_tool_regex"}`:                "",
		`{"type":"tool_search_tool_bm25_20251119","name":"tool_search_tool_bm25"}`:                  "",
	} {
		var decoded AnthropicTool
		if err := json.Unmarshal([]byte(tool), &decoded); err != nil {
			t.Fatal(err)
		}
		if got, ok := serverToolKind(decoded); got != want || ok != (want != "") {
			t.Errorf("serverToolKind(%s) = %q, %v, want %q", tool, got, ok, want)
		}
	}
}

// A request for a server tool alone, as Claude Code's WebSearch makes it, is
// refused by name without asking Kiro.
func TestServerToolAloneIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		tools         []string
	}{
		{"one", "The web_fetch server tool is not available through this gateway", []string{webFetchTool}},
		{"two", "The web_search, web_fetch server tools are not available through this gateway", []string{webSearchTool, webFetchTool, webSearchTool}},
	} {
		for _, stream := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, stream %v", tc.name, stream), func(t *testing.T) {
				rec, sent, lg := postRequest(t, serverToolsBody(stream, tc.tools...))
				if got := assertInvalidRequest(t, rec); got != tc.message {
					t.Errorf("message = %q, want %q", got, tc.message)
				}
				if len(sent) != 0 {
					t.Errorf("the backend received %d requests, want none", len(sent))
				}
				if !loggedLine(lg, logger.LogTypeErr, tc.message) {
					t.Errorf("the refusal is not logged; entries: %+v", lg.GetEntries())
				}
				if !slices.ContainsFunc(lg.GetEntries(), func(e logger.LogEntry) bool {
					return e.Type == logger.LogTypeRes && e.Status == http.StatusBadRequest
				}) {
					t.Errorf("no response entry with status 400; entries: %+v", lg.GetEntries())
				}
			})
		}
	}
}

// Client tools in the same request keep working.
func TestServerToolIsDroppedBesideClientTools(t *testing.T) {
	for _, stream := range []bool{true, false} {
		t.Run(fmt.Sprintf("stream %v", stream), func(t *testing.T) {
			rec, sent, lg := postRequest(t, serverToolsBody(stream, webSearchTool, toolJSON("Read", false), webFetchTool))
			if rec.Code != http.StatusOK || len(sent) != 1 {
				t.Fatalf("status = %d with %d backend requests, want 200 and 1; body %s", rec.Code, len(sent), rec.Body.String())
			}
			if strings.Contains(sent[0], "web_") || !strings.Contains(sent[0], `"name":"Read"`) {
				t.Errorf("Kiro must get Read only; body: %s", sent[0])
			}
			lines := strings.Split(linesOf(lg, logger.LogTypeInf), "\n")
			dropped := slices.DeleteFunc(lines, func(l string) bool { return !strings.Contains(l, "dropped") })
			if want := []string{"Server tools dropped from the request: web_search, web_fetch"}; !slices.Equal(dropped, want) {
				t.Errorf("dropped lines = %q, want %q", dropped, want)
			}
		})
	}
}

// The proxy leaves a tool search tool as it came, with nothing in the log.
func TestToolSearchToolIsNotAServerTool(t *testing.T) {
	const search = `{"type":"tool_search_tool_regex_20251119","name":"tool_search_tool_regex"}`
	_, sent, lg := postRequest(t, serverToolsBody(false, search, toolJSON("Read", false)))
	if len(sent) != 1 || !strings.Contains(sent[0], `"name":"tool_search_tool_regex"`) {
		t.Fatalf("the tool was not passed on: %v", sent)
	}
	if loggedLine(lg, logger.LogTypeInf, "dropped") {
		t.Errorf("the tool is logged as dropped")
	}
}

// Anthropic runs its own server tools, so direct mode forwards them.
func TestServerToolIsForwardedInDirectMode(t *testing.T) {
	var sent string
	withAnthropicDirect(t, func(r *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		sent = string(raw)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"type":"message"}`))}, nil
	})

	body := serverToolsBody(false, webSearchTool)
	rec := postToMux(body)
	if rec.Code != http.StatusOK || sent != body {
		t.Fatalf("status = %d, Anthropic got %q, want the body unchanged", rec.Code, sent)
	}
}

// Kiro never receives a server tool, so it does not count, deferred or not and
// with tool search on or off.
func TestCountTokensLeavesOutServerTools(t *testing.T) {
	read := toolJSON("Read", false)
	deferred := `{"type":"web_fetch_20250910","name":"web_fetch","defer_loading":true}`
	for _, on := range []bool{true, false} {
		withToolSearch(t, on)
		rec := httptest.NewRecorder()
		handleCountTokens(rec, httptest.NewRequest(http.MethodPost, countTokensPath,
			strings.NewReader(serverToolsBody(false, webSearchTool, deferred, read))), logger.NewLogger(10))
		var got map[string]int
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode %q: %v", rec.Body.String(), err)
		}
		if want := len(serverToolsBody(false, read)) / 4; got["input_tokens"] != want {
			t.Errorf("tool search %v: input_tokens = %d, want %d", on, got["input_tokens"], want)
		}
	}
}
