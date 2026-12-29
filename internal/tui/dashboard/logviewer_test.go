package dashboard

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/charmbracelet/lipgloss"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// The result of a ToolSearch call shows the tools it loaded.
func TestFormatToolResultBlockShowsToolReferences(t *testing.T) {
	plain := lipgloss.NewStyle()
	lines := formatToolResultBlock(map[string]any{
		"type":        "tool_result",
		"tool_use_id": "tu_1",
		"content": []any{
			map[string]any{"type": "tool_reference", "tool_name": "WebFetch"},
			map[string]any{"type": "text", "text": "done"},
		},
	}, 80, false, plain, plain, plain)
	got := strings.Join(lines, "\n")
	for _, want := range []string{"│ Tool loaded: WebFetch", "│ done"} {
		if !strings.Contains(got, want) {
			t.Errorf("block lacks %q:\n%s", want, got)
		}
	}
}

// Nothing a client or a model writes acts on the terminal of whoever looks at
// the log, in any view.
func TestViewsCannotActOnTheTerminal(t *testing.T) {
	for _, hostile := range []string{"\x1b[2J", "\x1b]0;pwned\a", "\u009b2J", "\b\x7f\rx"} {
		block := func(kind string) map[string]any {
			return map[string]any{"type": kind, "id": hostile, "name": hostile, "text": "# " + hostile, "content": hostile, "input": map[string]any{hostile: hostile}}
		}
		long := strings.Repeat("palabra ", 40) + hostile
		body, err := json.Marshal(map[string]any{
			"model": hostile, "id": hostile, "type": hostile, "stop_reason": hostile, "system": hostile,
			"tools":    []any{map[string]any{"name": hostile}},
			"content":  []any{block("text"), block("tool_use"), block(hostile)},
			"error":    map[string]any{"type": hostile, "message": long},
			"messages": []any{map[string]any{"role": hostile, "content": long}, map[string]any{"role": "user", "content": []any{block("text"), block("tool_use"), block("tool_result")}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		m := NewLogViewerModel(200, 60)
		for _, e := range []logger.LogEntry{
			{Type: logger.LogTypeReq, Body: string(body)},
			{Type: logger.LogTypeRes, Body: string(body)},
			{Type: logger.LogTypeRes, Body: hostile},
			{Type: logger.LogTypeInf, Body: hostile},
		} {
			e.Model, e.SessionID, e.Path, e.Headers, e.Preview, e.RequestID = hostile, hostile, hostile, hostile, hostile, "000001"
			m.AddEntry(e)
		}
		for i := range m.entries {
			m.selectedIndex = i
			for _, m.viewMode = range []ViewMode{ViewModeParsed, ViewModeJSON, ViewModeRaw} {
				for _, m.expandContent = range []bool{true, false} {
					m.updateDetailContent()
					m.detailView.Height = 1000
					checkShown(t, hostile, m.detailView.View())
				}
			}
			checkShown(t, hostile, m.renderListPanel(40))
			checkShown(t, hostile, strings.Join(m.getExportParsedContent(m.entries[i], ""), "\n"))
		}

		d := Model{logViewer: m}
		d.logViewer.selectedSession = 1
		checkShown(t, hostile, d.renderSessionStatsPanel(80))
		d.logViewer.sessionMetadataMap[hostile] = &SessionMetadata{SessionID: hostile, WorkingDir: hostile, Title: hostile}
		checkShown(t, hostile, d.renderSessionStatsPanel(80))
		d.logViewer.sessionMetadataMap[hostile].FolderName = hostile
		d.logViewer.sessionNameMap[hostile] = hostile
		checkShown(t, hostile, d.renderSessionStatsPanel(80))
		checkShown(t, hostile, d.logViewer.renderListPanel(40))
	}
}

// styleCode is what lipgloss and glamour write around a text.
var styleCode = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func checkShown(t *testing.T, hostile, shown string) {
	t.Helper()
	if shown == "" {
		t.Error("nothing is shown")
	}
	plain := styleCode.ReplaceAllString(shown, "")
	if i := strings.IndexFunc(plain, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }); i >= 0 {
		t.Errorf("%q reached the screen: %q", hostile, plain[max(0, i-40):min(len(plain), i+40)])
	}
}
