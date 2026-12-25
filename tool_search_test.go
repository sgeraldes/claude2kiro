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

// With a cache point after every tool, deferred tools take none of the entries
// the limit allows.
func TestToolSearchWithAggressiveCachePoints(t *testing.T) {
	withToolSearch(t, true).Advanced.AggressiveCachePoints = true
	var tools []string
	for i := range 90 {
		tools = append(tools, toolJSON(fmt.Sprintf("Deferred%d", i), true), toolJSON(fmt.Sprintf("Real%d", i), false))
	}
	cw := buildCodeWhispererRequest(toolSearchRequest(t, tools, noToolsUsed), TokenData{})
	entries := cw.ConversationState.CurrentMessage.UserInputMessage.UserInputMessageContext.Tools
	if len(entries) != 85 || cw.deferredTools != 90 {
		t.Fatalf("entries = %d, deferred = %d, want 85 and 90", len(entries), cw.deferredTools)
	}
	for i, e := range entries {
		if i%2 == 1 {
			if e.CachePoint == nil {
				t.Errorf("entry %d is not a cache point", i)
			}
		} else if e.ToolSpecification == nil || e.ToolSpecification.Name != fmt.Sprintf("Real%d", i/2) {
			t.Errorf("entry %d = %+v, want Real%d", i, e.ToolSpecification, i/2)
		}
	}
}

// A reference names a tool as the client does, so it loads a tool whose name
// Kiro gets shortened.
func TestToolSearchLoadsAToolWithALongName(t *testing.T) {
	withToolSearch(t, true)
	long := "mcp__" + strings.Repeat("long_server_name_", 5) + "tool"
	messages := strings.ReplaceAll(loadedNow, `"Loaded"`, fmt.Sprintf("%q", long))
	got := sentToolNames(buildCodeWhispererRequest(toolSearchRequest(t, []string{toolJSON(long, true)}, messages), TokenData{}))
	if want := []string{sanitizeToolName(long)}; len(long) <= maxToolNameLen || !slices.Equal(got, want) {
		t.Fatalf("tools sent = %v, want %v", got, want)
	}
}

// A tool the model called only in an exchange the client never saw is sent: the
// history Kiro gets contains the call.
func TestToolSearchKeepsAToolCalledInARecoveredTurn(t *testing.T) {
	for _, recovered := range []bool{true, false} {
		withRecoveredStore(t)
		log := &bodyLog{}
		backend, _ := stepBackend(log, answerWith(`{"content":"ok"}`))
		streamTestSetup(t, backend)
		cfg := *config.Get()
		cfg.Advanced.ToolSearch = true
		withConfig(t, &cfg)

		req := toolSearchRequest(t, []string{toolJSON("CutTool", true), toolJSON("Read", false)},
			`[{"role":"user","content":"hi"},{"role":"assistant","content":"Done."},{"role":"user","content":"go on"}]`)
		req.Metadata = map[string]any{"user_id": "user_x_session_ce40736e-1347-467a-9cce-181e245edd92"}
		if recovered {
			recoveredTurns.put(recoveryKeys(recoveryScope(req), nil, "Done."), recoveredExchange{
				Turns: recoveryTurns("", []*heldTool{{id: "tu_cut", name: "CutTool"}}, false, false),
			})
		}
		handleStreamRequestWithLogger(newLiveRecorder(), req, logger.NewLogger(50), "sess", "req", nil)

		sent := log.all()[0]
		if got := strings.Contains(sent, `"toolSpecification":{"name":"CutTool"`); got != recovered {
			t.Errorf("recovered turn %v: CutTool definition sent = %v; body: %s", recovered, got, sent)
		}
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
// backend and the log, streaming or not, with full and compact tools.
func TestToolSearchEndToEnd(t *testing.T) {
	for _, stream := range []bool{true, false} {
		for _, mode := range []string{"full", "compact"} {
			t.Run(fmt.Sprintf("stream %v, %s", stream, mode), func(t *testing.T) {
				log := &bodyLog{}
				backend, _ := stepBackend(log, answerWith(`{"content":"ok"}`))
				streamTestSetup(t, backend)
				cfg := *config.Get()
				cfg.Advanced.ToolSearch = true
				cfg.Advanced.ToolMode = mode
				withConfig(t, &cfg)

				body := fmt.Sprintf(`{"model":"claude-sonnet-4-5","max_tokens":10,"stream":%v,"tools":[%s,%s],"messages":%s}`,
					stream, toolJSON("HiddenTool", true), toolJSON("Read", false), noToolsUsed)
				lg := logger.NewLogger(50)
				rec := httptest.NewRecorder()
				buildServerMux(lg).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body)))

				bodies := log.all()
				if len(bodies) == 0 {
					t.Fatalf("the backend got no request; answer: %s", rec.Body.String())
				}
				sent := bodies[len(bodies)-1]
				if strings.Contains(sent, "HiddenTool") || !strings.Contains(sent, `"name":"Read"`) {
					t.Fatalf("the backend must get Read only; body: %s", sent)
				}
				if !loggedLine(lg, logger.LogTypeInf, "convId=", " tools=1 ", "deferredTools=1") {
					t.Fatalf("no request line with deferredTools=1; entries: %+v", lg.GetEntries())
				}
			})
		}
	}
}
