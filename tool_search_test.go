package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// toolSearchRequest is a request as Claude Code sends it: tools (JSON objects)
// and messages (a JSON array).
func toolSearchRequest(t *testing.T, tools []string, messages string) AnthropicRequest {
	t.Helper()
	var req AnthropicRequest
	body := fmt.Sprintf(`{"model":"claude-sonnet-4-5","max_tokens":10,"tools":[%s],"messages":%s}`, strings.Join(tools, ","), messages)
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return req
}

func toolJSON(name string, deferred bool) string {
	if deferred {
		return fmt.Sprintf(`{"name":%q,"description":"d","input_schema":{"type":"object"},"defer_loading":true}`, name)
	}
	return fmt.Sprintf(`{"name":%q,"description":"d","input_schema":{"type":"object"}}`, name)
}

// withToolSearch installs the default config with the switch as given.
func withToolSearch(t *testing.T, on bool) *config.Config {
	t.Helper()
	withOfflineCatalog(t)
	cfg := config.Default()
	cfg.Advanced.ToolSearch = on
	withConfig(t, cfg)
	return cfg
}

func sentToolNames(cw CodeWhispererRequest) []string {
	var names []string
	for _, tool := range cw.ConversationState.CurrentMessage.UserInputMessage.UserInputMessageContext.Tools {
		if tool.ToolSpecification != nil {
			names = append(names, tool.ToolSpecification.Name)
		}
	}
	return names
}

const (
	noToolsUsed = `[{"role":"user","content":"hi"}]`
	// ToolSearch loaded Loaded in the message being answered.
	loadedNow = `[{"role":"user","content":"hi"},
		{"role":"assistant","content":[{"type":"tool_use","id":"tu_s","name":"ToolSearch","input":{"query":"x"}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_s","content":[
			{"type":"tool_reference","tool_name":"Loaded"},{"type":"tool_reference","tool_name":"Also"}]}]}]`
	// The same, some turns ago.
	loadedBefore = `[{"role":"user","content":"hi"},
		{"role":"assistant","content":[{"type":"tool_use","id":"tu_s","name":"ToolSearch","input":{"query":"x"}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_s","content":[
			{"type":"tool_reference","tool_name":"Loaded"},{"type":"tool_reference","tool_name":"Also"}]}]},
		{"role":"assistant","content":"Found it."},
		{"role":"user","content":"go on"}]`
	calledBefore = `[{"role":"user","content":"hi"},
		{"role":"assistant","content":[{"type":"tool_use","id":"tu_c","name":"Called","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_c","content":"ok"}]}]`
)

func TestToolSearchFiltersDeferredTools(t *testing.T) {
	tools := []string{
		toolJSON("Unused", true), toolJSON("Read", false), toolJSON("Loaded", true),
		toolJSON("Called", true), toolJSON("ToolSearch", false),
	}
	for _, tc := range []struct {
		name, messages string
		on             bool
		want           []string
		deferred       int
	}{
		{"no reference", noToolsUsed, true, []string{"Read", "ToolSearch"}, 3},
		{"referenced in the current message", loadedNow, true, []string{"Read", "Loaded", "ToolSearch"}, 2},
		{"referenced in the history", loadedBefore, true, []string{"Read", "Loaded", "ToolSearch"}, 2},
		{"called in the history", calledBefore, true, []string{"Read", "Called", "ToolSearch"}, 2},
		{"switch off", noToolsUsed, false, []string{"Unused", "Read", "Loaded", "Called", "ToolSearch"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := withToolSearch(t, tc.on)
			cw := buildCodeWhispererRequest(toolSearchRequest(t, tools, tc.messages), TokenData{})
			if got := sentToolNames(cw); !slices.Equal(got, tc.want) {
				t.Errorf("tools sent = %v, want %v", got, tc.want)
			}
			want := fmt.Sprintf(" deferredTools=%d", tc.deferred)
			if line := requestMetricsSummary(cw, 0, cfg); !strings.HasSuffix(line, want) {
				t.Errorf("request line %q lacks %q", line, want)
			}
		})
	}
}

// The tool limit counts what is left after the filter: a real tool listed
// after many deferred ones still reaches Kiro.
func TestToolLimitAppliesAfterTheDeferredFilter(t *testing.T) {
	withToolSearch(t, true)
	var tools []string
	for i := range 100 {
		tools = append(tools, toolJSON(fmt.Sprintf("Deferred%d", i), true))
	}
	for i := range 90 {
		tools = append(tools, toolJSON(fmt.Sprintf("Real%d", i), false))
	}
	got := sentToolNames(buildCodeWhispererRequest(toolSearchRequest(t, tools, noToolsUsed), TokenData{}))
	if len(got) != 85 || got[0] != "Real0" || got[84] != "Real84" {
		t.Fatalf("sent %d tools %v, want Real0 to Real84", len(got), got)
	}
}

// Kiro gets the result of a ToolSearch call as text, one line per tool, in the
// current message, in the history and in none_text mode, switch on or off.
func TestToolReferencesBecomeText(t *testing.T) {
	const want = "Tool loaded: Loaded\nTool loaded: Also"
	for _, on := range []bool{true, false} {
		cfg := withToolSearch(t, on)

		cw := buildCodeWhispererRequest(toolSearchRequest(t, nil, loadedNow), TokenData{})
		results := cw.ConversationState.CurrentMessage.UserInputMessage.UserInputMessageContext.ToolResults
		if len(results) != 1 || len(results[0].Content) != 1 || results[0].Content[0].Text != want {
			t.Errorf("current tool results = %+v, want one text %q", results, want)
		}

		cw = buildCodeWhispererRequest(toolSearchRequest(t, nil, loadedBefore), TokenData{})
		var history []ToolResult
		for _, entry := range cw.ConversationState.History {
			history = append(history, historyUserToolResults(entry)...)
		}
		if len(history) != 1 || len(history[0].Content) != 1 || history[0].Content[0].Text != want {
			t.Errorf("history tool results = %+v, want one text %q", history, want)
		}

		cfg.Advanced.ToolMode = "none_text"
		cw = buildCodeWhispererRequest(toolSearchRequest(t, nil, loadedNow), TokenData{})
		if got := cw.ConversationState.CurrentMessage.UserInputMessage.Content; got != "[Tool Result (tu_s)]\n"+want {
			t.Errorf("none_text content = %q, want the references as text", got)
		}
	}
}

func TestToolReferencesKeepTheirPlaceAmongText(t *testing.T) {
	var items []any
	if err := json.Unmarshal([]byte(`[{"type":"text","text":"a"},{"type":"tool_reference","tool_name":"X"},
		{"type":"tool_reference","tool_name":"Y"},{"type":"text","text":"b"},{"type":"tool_reference","tool_name":"Z"}]`), &items); err != nil {
		t.Fatal(err)
	}
	want := []string{"a", "Tool loaded: X\nTool loaded: Y", "b", "Tool loaded: Z"}
	if got := toolResultTexts(items); !slices.Equal(got, want) {
		t.Fatalf("toolResultTexts() = %q, want %q", got, want)
	}
}

// The whole path: the body as Claude Code sends it, through the mux, to the
// backend and the log.
func TestToolSearchEndToEnd(t *testing.T) {
	log := &bodyLog{}
	backend, _ := stepBackend(log, answerWith(`{"content":"ok"}`))
	streamTestSetup(t, backend)
	cfg := *config.Get()
	cfg.Advanced.ToolSearch = true
	withConfig(t, &cfg)

	body := `{"model":"claude-sonnet-4-5","max_tokens":10,"stream":true,"tools":[` +
		toolJSON("HiddenTool", true) + "," + toolJSON("Read", false) + `],"messages":` + noToolsUsed + `}`
	lg := logger.NewLogger(50)
	rec := httptest.NewRecorder()
	buildServerMux(lg).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body)))

	bodies := log.all()
	sent := bodies[len(bodies)-1]
	if strings.Contains(sent, "HiddenTool") || !strings.Contains(sent, `"name":"Read"`) {
		t.Fatalf("the backend must get Read only; body: %s", sent)
	}
	if !loggedLine(lg, logger.LogTypeInf, "Request convId=", " tools=1 ", "deferredTools=1") {
		t.Fatalf("no request line with deferredTools=1; entries: %+v", lg.GetEntries())
	}
}
