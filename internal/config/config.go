package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/sgeraldes/claude2kiro/internal/profile"
)

// Config holds all application configuration
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Logging  LoggingConfig  `yaml:"logging"`
	Display  DisplayConfig  `yaml:"display"`
	Network  NetworkConfig  `yaml:"network"`
	Advanced AdvancedConfig `yaml:"advanced"`
	Auth     AuthConfig     `yaml:"auth,omitempty"`
	Filter   FilterConfig   `yaml:"filter,omitempty"`
}

// AuthConfig holds identity settings. One Kiro subscription is one Identity
// Center user and one monthly credit pool; FallbackProfiles lists the profiles
// (see internal/profile, logged in with CLAUDE2KIRO_PROFILE=<name>) the proxy
// switches to, in order, when the active pool answers 402 MONTHLY_REQUEST_COUNT.
type AuthConfig struct {
	FallbackProfiles []string `yaml:"fallback_profiles,omitempty"`
}

// ServerConfig holds server-related settings
type ServerConfig struct {
	Port             string        `yaml:"port"`
	AutoStart        bool          `yaml:"auto_start"`
	AutoLaunchClaude bool          `yaml:"auto_launch_claude"` // Launch Claude Code in new terminal when server starts
	StartView        string        `yaml:"start_view"`         // "menu" or "dashboard" - initial TUI view
	ShutdownTimeout  time.Duration `yaml:"shutdown_timeout"`
}

// LoggingConfig holds logging-related settings
type LoggingConfig struct {
	Enabled            bool   `yaml:"enabled"`
	Directory          string `yaml:"directory"`
	DashboardRetention string `yaml:"dashboard_retention"` // "24h", "48h", "72h", "unlimited" - in-memory session display
	FileRetention      string `yaml:"file_retention"`      // "7d", "30d", "90d", "unlimited" - log file retention on disk
	MaxLogSizeMB       int    `yaml:"max_log_size_mb"`     // Max total log directory size in MB (0 = unlimited)
	MaxEntries         int    `yaml:"max_entries"`         // Max entries in memory
	FileContentLen     int    `yaml:"file_content_length"` // Max chars per entry in file (0 = unlimited)
	MaxBodySizeKB      int    `yaml:"max_body_size_kb"`    // Max body size to store in memory per entry in KB (0 = unlimited, default 1024)
	PreviewLength      int    `yaml:"preview_length"`      // Preview length in list view
	AttachmentMode     string `yaml:"attachment_mode"`     // "full", "placeholder", "separate" - how to handle base64 attachments
	RequestDeltas      bool   `yaml:"request_deltas"`      // Log only the NEW tail of each request body vs the previous request in the same session (avoids O(n^2) re-logging of conversation history). Default true.
	CompressRotated    bool   `yaml:"compress_rotated"`    // Gzip rotated (non-today) .log files to .log.gz on startup. Default true.
}

// DisplayConfig holds UI display settings
type DisplayConfig struct {
	ShowStatusInList   bool   `yaml:"show_status_in_list"`
	ShowDurationInList bool   `yaml:"show_duration_in_list"`
	ShowPathInList     bool   `yaml:"show_path_in_list"`
	ShowRequestNumber  bool   `yaml:"show_request_number"`   // Show #01, #02 to correlate req/res pairs
	ShowBodySize       bool   `yaml:"show_body_size"`        // Show body size column (2.1K, 1.5M)
	ShowSystemMessages bool   `yaml:"show_system_messages"`  // Show INF/ERR entries in log list
	MouseClickToSelect bool   `yaml:"mouse_click_to_select"` // Enable mouse click to select entries
	ListWidthPercent   int    `yaml:"list_width_percent"`
	Theme              string `yaml:"theme"`               // "default", "light", "dark"
	HelpPanelPosition  string `yaml:"help_panel_position"` // "right" or "bottom"
	DefaultViewMode    string `yaml:"default_view_mode"`   // "last", "parsed", "json", "raw"
	DefaultExpandMode  string `yaml:"default_expand_mode"` // "last", "compact", "expanded"
	MaxDisplaySizeKB   int    `yaml:"max_display_size_kb"` // Max content size to display in KB (0 = unlimited, default 1024)
	TruncateBase64     bool   `yaml:"truncate_base64"`     // Replace base64 blobs with size placeholders (default true)
}

// NetworkConfig holds network-related settings
type NetworkConfig struct {
	HTTPTimeout             time.Duration `yaml:"http_timeout"`
	TokenRefreshThreshold   time.Duration `yaml:"token_refresh_threshold"`
	StreamingDelayMax       time.Duration `yaml:"streaming_delay_max"`
	MaxConcurrentReqs       int           `yaml:"max_concurrent_requests"`   // Max parallel requests to Kiro backend
	MaxToolsPerRequest      int           `yaml:"max_tools_per_request"`     // Max tools sent per request (Kiro limit)
	StreamKeepaliveInterval time.Duration `yaml:"stream_keepalive_interval"` // Ping a streaming client after this much silence (0 = no pings)
	// BackendIdleCutAfter is the backend silence after which a broken
	// response is taken for Kiro's idle cut (Kiro closes a response after
	// 240 s without output). Default 230s; 0 or less means the default.
	BackendIdleCutAfter time.Duration `yaml:"backend_idle_cut_after"`
}

// AdvancedConfig holds advanced/API settings
type AdvancedConfig struct {
	CodeWhispererEndpoint string `yaml:"codewhisperer_endpoint"`
	CreditsEndpoint       string `yaml:"credits_endpoint"`
	ProfilesEndpoint      string `yaml:"profiles_endpoint"` // ListAvailableProfiles (IdC profileArn discovery)
	KiroAuthEndpoint      string `yaml:"kiro_auth_endpoint"`
	KiroRefreshEndpoint   string `yaml:"kiro_refresh_endpoint"`
	SSOOIDCTokenEndpoint  string `yaml:"sso_oidc_token_endpoint,omitempty"` // Override for the IdC token refresh URL (default https://oidc.<region>.amazonaws.com/token); tests point it at a local server
	KiroUsageURL          string `yaml:"kiro_usage_url"`
	AWSRegion             string `yaml:"aws_region"`
	ComparisonMode        bool   `yaml:"comparison_mode"`         // Debug: send to both Anthropic and Kiro
	AnthropicDirect       bool   `yaml:"anthropic_direct"`        // Bypass: send only to Anthropic
	AnthropicApiKey       string `yaml:"anthropic_api_key"`       // API key for Anthropic (required for comparison/direct modes)
	SkipPermissions       bool   `yaml:"skip_permissions"`        // Pass --dangerously-skip-permissions to claude (default: true)
	DebugMode             bool   `yaml:"debug_mode"`              // Write debug files per request
	StableConversationID  bool   `yaml:"stable_conversation_id"`  // Reuse a session-derived conversationId across turns instead of a fresh UUID per request (default: true, matching Kiro IDE behavior)
	HistoryMode           string `yaml:"history_mode"`            // Request diet history mode: full, recent, current_only (default: full)
	HistoryRecentTurns    int    `yaml:"history_recent_turns"`    // Number of recent user/assistant turns kept when history_mode=recent
	ToolMode              string `yaml:"tool_mode"`               // Request diet tool mode: full, compact, none_text (default: full)
	ToolCompactMaxChars   int    `yaml:"tool_compact_max_chars"`  // Max description chars when tool_mode=compact
	AggressiveCachePoints bool   `yaml:"aggressive_cache_points"` // Add cachePoint boundaries after tools even without Anthropic cache_control (default: false)
	ThinkingMode          string `yaml:"thinking_mode"`           // Who decides the model's thinking: client (translate the client's thinking field, default) or backend (send none, the backend default applies)
	// ReasoningHistoryMaxBytes caps the reasoning the proxy gives back to the
	// backend in one request's history, newest turns first (default 4 MiB). 0
	// turns the feature off: no reasoning is kept or sent back.
	ReasoningHistoryMaxBytes int `yaml:"reasoning_history_max_bytes"`
	// ReasoningHistoryMaxBlocks caps how many turns' reasoning one request
	// carries, newest first. 0 (the default) means no limit.
	ReasoningHistoryMaxBlocks int `yaml:"reasoning_history_max_blocks"`
	// InterruptedToolRecovery: when a response is interrupted (Kiro's idle
	// cut, a broken stream) or stops at its output limit inside a tool call,
	// the proxy answers the interrupted tool calls with failed tool results
	// and asks Kiro again, as Kiro's own client does, at most 3 times per
	// response. Default true. Off: such a response fails as an error.
	InterruptedToolRecovery bool `yaml:"interrupted_tool_recovery"`
	// ToolSearch: a tool the client marks with defer_loading is sent to Kiro
	// only once a ToolSearch result named it or the model called it. Default
	// true. Off: every tool is sent, up to network.max_tools_per_request.
	ToolSearch bool   `yaml:"tool_search"`
	Profile    string `yaml:"profile"` // Isolate Claude Code into ~/.claude-profiles/<name> (absolute path also accepted); empty = shared default ~/.claude
}

// DefaultReasoningHistoryMaxBytes is the default of
// AdvancedConfig.ReasoningHistoryMaxBytes, 4 MiB.
const DefaultReasoningHistoryMaxBytes = 4 << 20

// DefaultBackendIdleCutAfter is the default of
// NetworkConfig.BackendIdleCutAfter: a little under Kiro's 240 s, so the
// measured cuts (240.0 s after the last frame) fall above it.
const DefaultBackendIdleCutAfter = 230 * time.Second

// Values of AdvancedConfig.ThinkingMode.
const (
	ThinkingModeClient  = "client"  // translate what the client asked for
	ThinkingModeBackend = "backend" // never send a thinking field
)

// EffectiveThinkingMode returns ThinkingMode, or client when it is empty or
// not a known value. Case and surrounding spaces are ignored.
func (a AdvancedConfig) EffectiveThinkingMode() string {
	if strings.EqualFold(strings.TrimSpace(a.ThinkingMode), ThinkingModeBackend) {
		return ThinkingModeBackend
	}
	return ThinkingModeClient
}

// FilterConfig holds log filter settings (persisted across sessions)
type FilterConfig struct {
	ClearAfter     time.Time `yaml:"clear_after,omitempty"`      // Show only entries after this timestamp
	ShowReq        *bool     `yaml:"show_req,omitempty"`         // Show request entries (nil = use default true)
	ShowRes        *bool     `yaml:"show_res,omitempty"`         // Show response entries (nil = use default true)
	ShowInf        *bool     `yaml:"show_inf,omitempty"`         // Show info entries (nil = use default false)
	ShowErr        *bool     `yaml:"show_err,omitempty"`         // Show error entries (nil = use default false)
	LastViewMode   string    `yaml:"last_view_mode,omitempty"`   // Last used view mode: "parsed", "json", "raw"
	LastExpandMode string    `yaml:"last_expand_mode,omitempty"` // Last used expand mode: "compact", "expanded"
}

// Default returns the default configuration
func Default() *Config {
	return &Config{
		Server: ServerConfig{
			Port:             "8080",
			AutoStart:        false,
			AutoLaunchClaude: false,  // Set to true to auto-launch Claude Code when server starts
			StartView:        "menu", // "menu" or "dashboard"
			ShutdownTimeout:  5 * time.Second,
		},
		Logging: LoggingConfig{
			Enabled:            true,
			Directory:          "~/.claude2kiro/logs/",
			DashboardRetention: "48h",
			FileRetention:      "unlimited",
			MaxLogSizeMB:       100,
			MaxEntries:         500,
			FileContentLen:     0,          // 0 = unlimited
			MaxBodySizeKB:      1024,       // 1MB default limit for in-memory body storage
			PreviewLength:      10000,      // 0 = unlimited, max 200000
			AttachmentMode:     "separate", // "full", "placeholder", "separate"
			RequestDeltas:      true,       // collapse re-sent conversation history in request logs
			CompressRotated:    true,       // gzip old day-files on startup
		},
		Display: DisplayConfig{
			ShowStatusInList:   true,
			ShowDurationInList: true,
			ShowPathInList:     false,
			ShowRequestNumber:  true,
			ShowBodySize:       true,
			ShowSystemMessages: true,
			MouseClickToSelect: true,
			ListWidthPercent:   35,
			Theme:              "default",
			HelpPanelPosition:  "right",
			DefaultViewMode:    "last",    // "last", "parsed", "json", "raw"
			DefaultExpandMode:  "compact", // "last", "compact", "expanded"
			MaxDisplaySizeKB:   1024,      // 1MB default limit for display
			TruncateBase64:     true,      // Replace base64 blobs with placeholders
		},
		Network: NetworkConfig{
			HTTPTimeout:             30 * time.Second,
			TokenRefreshThreshold:   5 * time.Minute,
			StreamingDelayMax:       0,                // No artificial delay - Claude Code handles rendering pacing
			MaxConcurrentReqs:       4,                // Max parallel requests to Kiro backend
			MaxToolsPerRequest:      85,               // Kiro rejects requests with ~95+ tools
			StreamKeepaliveInterval: 15 * time.Second, // Keeps a client from giving up while Kiro is silent
			BackendIdleCutAfter:     DefaultBackendIdleCutAfter,
		},
		Advanced: AdvancedConfig{
			CodeWhispererEndpoint: "https://codewhisperer.us-east-1.amazonaws.com/generateAssistantResponse",
			CreditsEndpoint:       "https://q.us-east-1.amazonaws.com/getUsageLimits",
			ProfilesEndpoint:      "https://codewhisperer.us-east-1.amazonaws.com/ListAvailableProfiles",
			KiroAuthEndpoint:      "https://prod.us-east-1.auth.desktop.kiro.dev",
			KiroRefreshEndpoint:   "https://prod.us-east-1.auth.desktop.kiro.dev/refreshToken",
			KiroUsageURL:          "https://kiro.dev/usage",
			AWSRegion:             "us-east-1",
			SkipPermissions:       true,
			DebugMode:             false,
			StableConversationID:  true, // Match Kiro IDE: reuse one conversationId for all turns in a Claude Code session
			HistoryMode:           "full",
			HistoryRecentTurns:    4,
			ToolMode:              "full",
			ToolCompactMaxChars:   1024,
			AggressiveCachePoints: false,
			ThinkingMode:          ThinkingModeClient,

			ReasoningHistoryMaxBytes: DefaultReasoningHistoryMaxBytes,
			InterruptedToolRecovery:  true,
			ToolSearch:               true,
		},
	}
}

// configPath returns the path the active profile reads its config from: its
// own config.<profile>.yaml when it exists, else the shared config.yaml.
func configPath() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return profile.ConfigReadPath(homeDir), nil
}

// savePath returns the path the active profile writes its config to. A named
// profile always gets its own file, so a Settings change under one identity
// never lands in the other's config.
func savePath() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return profile.ConfigSavePath(homeDir), nil
}

// Load loads configuration from file, returning defaults if file doesn't exist
func Load() (*Config, error) {
	cfg := Default()

	path, err := configPath()
	if err != nil {
		return cfg, nil // Return defaults on error
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil // Return defaults if file doesn't exist
		}
		return cfg, err
	}

	if err := yaml.Unmarshal(data, cfg); err != nil {
		return Default(), err // Return defaults on parse error
	}
	cfg.normalize()

	return cfg, nil
}

// normalize replaces values that would break the proxy with their defaults.
// An HTTP timeout of zero means no timeout at all for net/http, and the
// failover holds the identity lock during a refresh: with no timeout a stuck
// identity provider would hold every request.
func (c *Config) normalize() {
	if c.Network.HTTPTimeout <= 0 {
		c.Network.HTTPTimeout = Default().Network.HTTPTimeout
	}
	if c.Network.BackendIdleCutAfter <= 0 {
		c.Network.BackendIdleCutAfter = DefaultBackendIdleCutAfter
	}
	if c.Advanced.ReasoningHistoryMaxBlocks < 0 {
		c.Advanced.ReasoningHistoryMaxBlocks = 0
	}
}

// Save saves the configuration to file
func (c *Config) Save() error {
	path, err := savePath()
	if err != nil {
		return err
	}

	// Ensure directory exists
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0600)
}

// ExpandPath expands ~ to home directory
func ExpandPath(path string) string {
	if len(path) > 0 && path[0] == '~' {
		if homeDir, err := os.UserHomeDir(); err == nil {
			return filepath.Join(homeDir, path[1:])
		}
	}
	return path
}

// Global config instance, guarded by currentMu. The proxy hot path reads it on
// every request (e.g. the concurrency limiter reads max_concurrent_requests),
// while the TUI settings screen and dashboard swap it live via Set — so access
// must be synchronized. Callers must treat the returned *Config as read-only and
// install changes by building a new *Config and calling Set (never mutate the
// pointed-to struct in place while it's live).
var (
	currentMu sync.RWMutex
	current   *Config
)

// Get returns the current configuration (loads defaults if not yet loaded).
func Get() *Config {
	currentMu.RLock()
	c := current
	currentMu.RUnlock()
	if c != nil {
		return c
	}
	currentMu.Lock()
	defer currentMu.Unlock()
	if current == nil {
		current, _ = Load()
	}
	return current
}

// Set installs a new current configuration (atomic pointer swap).
func Set(cfg *Config) {
	if cfg != nil {
		cfg.normalize()
	}
	currentMu.Lock()
	current = cfg
	currentMu.Unlock()

	changeMu.Lock()
	fns := make([]func(), 0, len(changeFns))
	for _, fn := range changeFns {
		fns = append(fns, fn)
	}
	changeMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// Change listeners, called after every Set. A reader that parks on a value from
// the config (the concurrency limiter's waiters) registers one so a live change
// reaches it at once instead of at its next unrelated wake-up.
var (
	changeMu   sync.Mutex
	changeNext int
	changeFns  = map[int]func(){}
)

// OnChange registers fn to run after every Set, outside the config lock, and
// returns a function that removes it.
func OnChange(fn func()) (remove func()) {
	changeMu.Lock()
	id := changeNext
	changeNext++
	changeFns[id] = fn
	changeMu.Unlock()
	return func() {
		changeMu.Lock()
		delete(changeFns, id)
		changeMu.Unlock()
	}
}

// Reload reloads configuration from file
func Reload() error {
	cfg, err := Load()
	if err != nil {
		return err
	}
	Set(cfg)
	return nil
}

// GetLogDirSize returns the total size of the log directory in bytes
func GetLogDirSize() (int64, error) {
	cfg := Get()
	dir := ExpandPath(cfg.Logging.Directory)

	var totalSize int64
	err := filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // Ignore errors (e.g., permission denied)
		}
		if !info.IsDir() {
			totalSize += info.Size()
		}
		return nil
	})
	return totalSize, err
}

// FormatBytes formats bytes into human-readable string
func FormatBytes(bytes int64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)

	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.2f GB", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.2f MB", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.2f KB", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
