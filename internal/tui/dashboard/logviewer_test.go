package dashboard

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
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
