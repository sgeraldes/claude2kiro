package settings

import (
	"strings"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/config"
)

func TestStableConversationIDSettingDefaultsOnAndCanDisable(t *testing.T) {
	orig := config.Get()
	config.Set(config.Default())
	t.Cleanup(func() { config.Set(orig) })

	m := New(120, 40, false)
	var stable *Setting
	for i := range m.settings[TabAdvanced] {
		if m.settings[TabAdvanced][i].Key == "advanced.stable_conversation_id" {
			stable = &m.settings[TabAdvanced][i]
			break
		}
	}
	if stable == nil {
		t.Fatal("advanced.stable_conversation_id setting not found")
	}
	if stable.Type != TypeToggle {
		t.Fatalf("stable conversation setting type = %v, want TypeToggle", stable.Type)
	}
	if stable.Value != "true" {
		t.Fatalf("stable conversation setting value = %q, want true", stable.Value)
	}
	if stable.ExtendedHelp.DefaultValue != "true" {
		t.Fatalf("stable conversation default help = %q, want true", stable.ExtendedHelp.DefaultValue)
	}
	if stable.ExtendedHelp.RecommendedValue != "true" {
		t.Fatalf("stable conversation recommended help = %q, want true", stable.ExtendedHelp.RecommendedValue)
	}
	if strings.Contains(strings.ToLower(stable.ExtendedHelp.DetailedDesc), "experimental") {
		t.Fatalf("stable conversation help should no longer call the default behavior experimental: %q", stable.ExtendedHelp.DetailedDesc)
	}

	m.applySetting(Setting{Key: "advanced.stable_conversation_id", Value: "false"})
	if m.config.Advanced.StableConversationID {
		t.Fatal("stable conversation setting should be disableable from the TUI")
	}
}

func TestStreamKeepaliveIntervalSettingDefaultsAndApplies(t *testing.T) {
	orig := config.Get()
	config.Set(config.Default())
	t.Cleanup(func() { config.Set(orig) })

	m := New(120, 40, false)
	var keepalive *Setting
	for i := range m.settings[TabNetwork] {
		if m.settings[TabNetwork][i].Key == "network.stream_keepalive_interval" {
			keepalive = &m.settings[TabNetwork][i]
			break
		}
	}
	if keepalive == nil {
		t.Fatal("network.stream_keepalive_interval setting not found")
	}
	if keepalive.Value != "15s" || keepalive.ExtendedHelp.DefaultValue != "15s" {
		t.Fatalf("value = %q, default help = %q, want 15s", keepalive.Value, keepalive.ExtendedHelp.DefaultValue)
	}

	m.applySetting(Setting{Key: "network.stream_keepalive_interval", Value: "5s"})
	if m.config.Network.StreamKeepaliveInterval != 5*time.Second {
		t.Fatalf("applied interval = %v, want 5s", m.config.Network.StreamKeepaliveInterval)
	}
	m.applySetting(Setting{Key: "network.stream_keepalive_interval", Value: "0s"})
	if m.config.Network.StreamKeepaliveInterval != 0 {
		t.Fatalf("applied interval = %v, want 0 (pings off)", m.config.Network.StreamKeepaliveInterval)
	}
}

func findAdvancedSetting(m Model, key string) *Setting {
	for i := range m.settings[TabAdvanced] {
		if m.settings[TabAdvanced][i].Key == key {
			return &m.settings[TabAdvanced][i]
		}
	}
	return nil
}

func TestRequestDietSettingsDefaultConservativeAndApply(t *testing.T) {
	orig := config.Get()
	config.Set(config.Default())
	t.Cleanup(func() { config.Set(orig) })

	m := New(120, 40, false)

	history := findAdvancedSetting(m, "advanced.history_mode")
	if history == nil {
		t.Fatal("advanced.history_mode setting not found")
	}
	if history.Type != TypeSelect {
		t.Fatalf("history mode setting type = %v, want TypeSelect", history.Type)
	}
	if history.Value != "full" {
		t.Fatalf("history mode value = %q, want full", history.Value)
	}
	if !strings.Contains(strings.Join(history.Options, ","), "current_only") {
		t.Fatalf("history mode options = %v, want current_only option", history.Options)
	}

	toolMode := findAdvancedSetting(m, "advanced.tool_mode")
	if toolMode == nil {
		t.Fatal("advanced.tool_mode setting not found")
	}
	if toolMode.Type != TypeSelect {
		t.Fatalf("tool mode setting type = %v, want TypeSelect", toolMode.Type)
	}
	if toolMode.Value != "full" {
		t.Fatalf("tool mode value = %q, want full", toolMode.Value)
	}
	if !strings.Contains(strings.Join(toolMode.Options, ","), "none_text") {
		t.Fatalf("tool mode options = %v, want none_text option", toolMode.Options)
	}

	cachePoints := findAdvancedSetting(m, "advanced.aggressive_cache_points")
	if cachePoints == nil {
		t.Fatal("advanced.aggressive_cache_points setting not found")
	}
	if cachePoints.Type != TypeToggle {
		t.Fatalf("aggressive cache points type = %v, want TypeToggle", cachePoints.Type)
	}
	if cachePoints.Value != "false" {
		t.Fatalf("aggressive cache points value = %q, want false", cachePoints.Value)
	}

	m.applySetting(Setting{Key: "advanced.history_mode", Value: "current_only"})
	m.applySetting(Setting{Key: "advanced.history_recent_turns", Value: "2"})
	m.applySetting(Setting{Key: "advanced.tool_mode", Value: "none_text"})
	m.applySetting(Setting{Key: "advanced.tool_compact_max_chars", Value: "256"})
	m.applySetting(Setting{Key: "advanced.aggressive_cache_points", Value: "true"})

	if m.config.Advanced.HistoryMode != "current_only" {
		t.Fatalf("applied history mode = %q, want current_only", m.config.Advanced.HistoryMode)
	}
	if m.config.Advanced.HistoryRecentTurns != 2 {
		t.Fatalf("applied history recent turns = %d, want 2", m.config.Advanced.HistoryRecentTurns)
	}
	if m.config.Advanced.ToolMode != "none_text" {
		t.Fatalf("applied tool mode = %q, want none_text", m.config.Advanced.ToolMode)
	}
	if m.config.Advanced.ToolCompactMaxChars != 256 {
		t.Fatalf("applied compact chars = %d, want 256", m.config.Advanced.ToolCompactMaxChars)
	}
	if !m.config.Advanced.AggressiveCachePoints {
		t.Fatal("aggressive cache points should apply true")
	}
}

func TestReasoningHistoryMaxBytesSettingDefaultsAndApplies(t *testing.T) {
	orig := config.Get()
	config.Set(config.Default())
	t.Cleanup(func() { config.Set(orig) })

	m := New(120, 40, false)
	s := findAdvancedSetting(m, "advanced.reasoning_history_max_bytes")
	if s == nil {
		t.Fatal("advanced.reasoning_history_max_bytes setting not found")
	}
	if s.Type != TypeNumber {
		t.Fatalf("setting type = %v, want TypeNumber", s.Type)
	}
	if s.Value != "4194304" || s.ExtendedHelp.DefaultValue != "4194304" {
		t.Fatalf("value = %q default = %q, want 4194304", s.Value, s.ExtendedHelp.DefaultValue)
	}

	m.applySetting(Setting{Key: "advanced.reasoning_history_max_bytes", Value: "0"})
	if m.config.Advanced.ReasoningHistoryMaxBytes != 0 {
		t.Fatalf("applied value = %d, want 0", m.config.Advanced.ReasoningHistoryMaxBytes)
	}
	m.applySetting(Setting{Key: "advanced.reasoning_history_max_bytes", Value: "-5"})
	if m.config.Advanced.ReasoningHistoryMaxBytes != 0 {
		t.Fatalf("a negative value must be ignored, got %d", m.config.Advanced.ReasoningHistoryMaxBytes)
	}
}

func TestThinkingModeSettingDefaultsToClientAndApplies(t *testing.T) {
	orig := config.Get()
	config.Set(config.Default())
	t.Cleanup(func() { config.Set(orig) })

	m := New(120, 40, false)
	thinking := findAdvancedSetting(m, "advanced.thinking_mode")
	if thinking == nil {
		t.Fatal("advanced.thinking_mode setting not found")
	}
	if thinking.Type != TypeSelect {
		t.Fatalf("thinking mode setting type = %v, want TypeSelect", thinking.Type)
	}
	if thinking.Value != "client" || thinking.ExtendedHelp.DefaultValue != "client" {
		t.Fatalf("thinking mode value = %q default = %q, want client", thinking.Value, thinking.ExtendedHelp.DefaultValue)
	}
	if strings.Join(thinking.Options, ",") != "client,backend" {
		t.Fatalf("thinking mode options = %v, want client,backend", thinking.Options)
	}

	m.applySetting(Setting{Key: "advanced.thinking_mode", Value: "backend"})
	if m.config.Advanced.ThinkingMode != "backend" {
		t.Fatalf("applied thinking mode = %q, want backend", m.config.Advanced.ThinkingMode)
	}
}

func TestToolSearchSettingDefaultsOnAndApplies(t *testing.T) {
	orig := config.Get()
	config.Set(config.Default())
	t.Cleanup(func() { config.Set(orig) })

	m := New(120, 40, false)
	s := findAdvancedSetting(m, "advanced.tool_search")
	if s == nil {
		t.Fatal("advanced.tool_search setting not found")
	}
	if s.Type != TypeToggle || s.Value != "true" || s.ExtendedHelp.DefaultValue != "true" {
		t.Fatalf("type = %v, value = %q, default = %q, want a toggle that is on", s.Type, s.Value, s.ExtendedHelp.DefaultValue)
	}
	m.applySetting(Setting{Key: "advanced.tool_search", Value: "false"})
	if m.config.Advanced.ToolSearch {
		t.Fatal("the setting must turn tool search off")
	}
}

// max_concurrent_requests accepts any value from 1 up, like config.yaml: the
// screen neither caps it nor claims a range it does not enforce.
func TestMaxConcurrentRequestsSettingHasNoUpperBound(t *testing.T) {
	orig := config.Get()
	config.Set(config.Default())
	t.Cleanup(func() { config.Set(orig) })

	m := New(120, 40, false)
	var conc *Setting
	for i := range m.settings[TabNetwork] {
		if m.settings[TabNetwork][i].Key == "network.max_concurrent_requests" {
			conc = &m.settings[TabNetwork][i]
			break
		}
	}
	if conc == nil {
		t.Fatal("network.max_concurrent_requests setting not found")
	}
	if got := clampNumber(*conc, 40); got != 40 {
		t.Fatalf("clampNumber(40) = %d, want 40 (no upper bound)", got)
	}
	if got := clampNumber(*conc, 0); got != 1 {
		t.Fatalf("clampNumber(0) = %d, want the minimum 1", got)
	}
	if strings.Contains(conc.ExtendedHelp.DetailedDesc, "32") {
		t.Fatalf("help still claims an upper bound: %q", conc.ExtendedHelp.DetailedDesc)
	}

	m.applySetting(Setting{Key: "network.max_concurrent_requests", Value: "40"})
	if m.config.Network.MaxConcurrentReqs != 40 {
		t.Fatalf("applied limit = %d, want 40", m.config.Network.MaxConcurrentReqs)
	}
}

// A bounded number setting is still clamped on both sides.
func TestClampNumberKeepsABoundedRange(t *testing.T) {
	s := Setting{Type: TypeNumber, Min: 1, Max: 200}
	if got := clampNumber(s, 500); got != 200 {
		t.Fatalf("clampNumber(500) = %d, want 200", got)
	}
	if got := clampNumber(s, -3); got != 1 {
		t.Fatalf("clampNumber(-3) = %d, want 1", got)
	}
}
