package main

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	jsonStr "encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/manifoldco/promptui"

	"github.com/sgeraldes/claude2kiro/cmd"
	"github.com/sgeraldes/claude2kiro/internal/agents"
	"github.com/sgeraldes/claude2kiro/internal/config"
	creditshist "github.com/sgeraldes/claude2kiro/internal/credits"
	webdash "github.com/sgeraldes/claude2kiro/internal/dashboard"
	"github.com/sgeraldes/claude2kiro/internal/debug"
	"github.com/sgeraldes/claude2kiro/internal/desktopcfg"
	"github.com/sgeraldes/claude2kiro/internal/diagnostics"
	"github.com/sgeraldes/claude2kiro/internal/kiroide"
	"github.com/sgeraldes/claude2kiro/internal/logtext"
	"github.com/sgeraldes/claude2kiro/internal/models"

	"github.com/sgeraldes/claude2kiro/internal/profile"
	"github.com/sgeraldes/claude2kiro/internal/tokenfile"
	"github.com/sgeraldes/claude2kiro/internal/tui"
	"github.com/sgeraldes/claude2kiro/internal/tui/dashboard"
	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
	"github.com/sgeraldes/claude2kiro/internal/tui/menu"
	"github.com/sgeraldes/claude2kiro/parser"
)

// TokenData represents the token file structure
type TokenData struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
	AuthMethod   string `json:"authMethod,omitempty"`   // "social" or "IdC"
	Provider     string `json:"provider,omitempty"`     // "GitHub", "Google", "BuilderId", "Enterprise"
	ProfileArn   string `json:"profileArn,omitempty"`   // For social auth
	ClientIdHash string `json:"clientIdHash,omitempty"` // For IdC auth - hash of start URL
	Region       string `json:"region,omitempty"`       // For IdC auth - AWS region
	StartUrl     string `json:"startUrl,omitempty"`     // For IdC Enterprise - the start URL
	// LoginID names the login this token came from. A login sets it, a
	// refresh keeps it: the proxy tells a rotation of the same login from a
	// new login (another account) that way, when it decides whether an
	// exhausted or retired slot is worth another look. A file written by
	// Kiro itself has none; its access token stands in then.
	LoginID string `json:"loginId,omitempty"`
}

// SSO OIDC types for Identity Center authentication

// SSOClientRegistration represents cached client registration
type SSOClientRegistration struct {
	ClientId     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	ExpiresAt    string `json:"expiresAt"`
}

// SSORegisterClientRequest represents SSO OIDC register client request
type SSORegisterClientRequest struct {
	ClientName   string   `json:"clientName"`
	ClientType   string   `json:"clientType"`
	Scopes       []string `json:"scopes"`
	GrantTypes   []string `json:"grantTypes"`
	RedirectUris []string `json:"redirectUris"`
	IssuerUrl    string   `json:"issuerUrl"`
}

// SSORegisterClientResponse represents SSO OIDC register client response
type SSORegisterClientResponse struct {
	ClientId              string `json:"clientId"`
	ClientSecret          string `json:"clientSecret"`
	ClientSecretExpiresAt int64  `json:"clientSecretExpiresAt"`
}

// SSOCreateTokenRequest represents SSO OIDC create token request
type SSOCreateTokenRequest struct {
	ClientId     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	GrantType    string `json:"grantType"`
	Code         string `json:"code,omitempty"`
	RedirectUri  string `json:"redirectUri,omitempty"`
	CodeVerifier string `json:"codeVerifier,omitempty"`
	RefreshToken string `json:"refreshToken,omitempty"`
}

// SSOCreateTokenResponse represents SSO OIDC create token response
// AWS SSO OIDC returns camelCase JSON fields
type SSOCreateTokenResponse struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresIn    int    `json:"expiresIn"`
	TokenType    string `json:"tokenType"`
}

// LoginConfig stores the last used login method and parameters
type LoginConfig struct {
	Method   string `json:"method"`             // github, google, builderid, idc
	StartUrl string `json:"startUrl,omitempty"` // For idc method
	Region   string `json:"region,omitempty"`   // For idc method
}

// RefreshRequest represents the token refresh request structure (Kiro uses camelCase)
type RefreshRequest struct {
	RefreshToken string `json:"refreshToken"`
}

// RefreshResponse represents the token refresh response structure (Kiro uses camelCase)
type RefreshResponse struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
}

// AnthropicTool represents the Anthropic API tool structure
type AnthropicTool struct {
	// Type is empty or "custom" for a tool the client defines. The tools
	// Anthropic defines have a versioned one (server_tools.go).
	Type        string `json:"type,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// AllowedDomains and BlockedDomains limit the web_search server tool.
	AllowedDomains []string       `json:"allowed_domains,omitempty"`
	BlockedDomains []string       `json:"blocked_domains,omitempty"`
	InputSchema    map[string]any `json:"input_schema"`
	CacheControl   map[string]any `json:"cache_control,omitempty"`
	// DeferLoading marks a tool the client has not loaded yet (tool_search.go).
	DeferLoading bool `json:"defer_loading,omitempty"`
}

// InputSchema represents the tool input schema structure
type InputSchema struct {
	Json map[string]any `json:"json"`
}

// ToolSpecification represents the tool specification structure
type ToolSpecification struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema InputSchema `json:"inputSchema"`
}

// CodeWhispererTool represents the CodeWhisperer API tool structure
type CodeWhispererTool struct {
	ToolSpecification *ToolSpecification `json:"toolSpecification,omitempty"`
	CachePoint        *CachePoint        `json:"cachePoint,omitempty"`
}

// CachePoint is the Kiro/CodeWhisperer equivalent of an Anthropic cache_control
// breakpoint. Placed as its own entry in the tools array after a tool, it marks a
// caching boundary so the backend can reuse the preceding tool definitions.
type CachePoint struct {
	Type string `json:"type"`
}

// HistoryUserMessage represents a user message in conversation history
type HistoryUserMessage struct {
	UserInputMessage struct {
		Content                 string              `json:"content"`
		ModelId                 string              `json:"modelId"`
		Origin                  string              `json:"origin"`
		UserInputMessageContext *HistoryUserContext `json:"userInputMessageContext,omitempty"`
	} `json:"userInputMessage"`
}

// HistoryUserContext holds tool results for history messages
type HistoryUserContext struct {
	ToolResults []ToolResult `json:"toolResults,omitempty"`
}

// HistoryAssistantMessage represents an assistant message in conversation history
type HistoryAssistantMessage struct {
	AssistantResponseMessage struct {
		Content  string `json:"content"`
		ToolUses []any  `json:"toolUses"`
		// ReasoningContent is the model's own reasoning for this turn, kept
		// by the proxy and given back (see reasoning_history.go).
		ReasoningContent *ReasoningContent `json:"reasoningContent,omitempty"`
	} `json:"assistantResponseMessage"`

	// turnKeys are the reasoning store keys of this turn: its tool use ids or,
	// without one, its text (reasoningScope.keys). Not sent.
	turnKeys []string
}

// AnthropicRequest represents the Anthropic API request structure
type AnthropicRequest struct {
	Model        string                    `json:"model"`
	MaxTokens    int                       `json:"max_tokens"`
	Messages     []AnthropicRequestMessage `json:"messages"`
	System       AnthropicSystem           `json:"system,omitempty"`
	Tools        []AnthropicTool           `json:"tools,omitempty"`
	Stream       bool                      `json:"stream"`
	Temperature  *float64                  `json:"temperature,omitempty"`
	Metadata     map[string]any            `json:"metadata,omitempty"`
	Thinking     *AnthropicThinking        `json:"thinking,omitempty"`
	OutputConfig *AnthropicOutputConfig    `json:"output_config,omitempty"`
}

// CapturedSSEEvent represents a captured SSE event for comparison mode
type CapturedSSEEvent struct {
	Event string `json:"event"`
	Data  string `json:"data"`
}

// AnthropicStreamResponse represents the Anthropic streaming response structure
type AnthropicStreamResponse struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentDelta struct {
		Text string `json:"text"`
		Type string `json:"type"`
	} `json:"delta"`
	Content []struct {
		Text string `json:"text"`
		Type string `json:"type"`
	} `json:"content,omitempty"`
	StopReason   string `json:"stop_reason,omitempty"`
	StopSequence string `json:"stop_sequence,omitempty"`
	Usage        struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// AnthropicRequestMessage represents the Anthropic API message structure
type AnthropicRequestMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // Can be string or []ContentBlock
}

type AnthropicSystemMessage struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// AnthropicSystem is a request's system prompt. The API takes it as a list of
// text blocks or as a string, which is the same as a list with one block.
type AnthropicSystem []AnthropicSystemMessage

func (s *AnthropicSystem) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		*s = nil
		// An empty string, or null, is no system prompt.
		if text != "" {
			*s = AnthropicSystem{{Type: "text", Text: text}}
		}
		return nil
	}
	var blocks []AnthropicSystemMessage
	if err := json.Unmarshal(data, &blocks); err != nil {
		return fmt.Errorf("system must be a string or a list of text blocks: %w", err)
	}
	*s = blocks
	return nil
}

// AnthropicThinking captures Claude Code's optional thinking block. Kiro CLI
// 2.5.1 forwards reasoning intent natively as output_config.effort, so the proxy
// only needs the enabled/disabled signal and ignores token budgets.
type AnthropicThinking struct {
	Type         string `json:"type,omitempty"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

// AnthropicOutputConfig captures Claude Code's native reasoning effort request.
type AnthropicOutputConfig struct {
	Effort string `json:"effort,omitempty"`
}

// ContentBlock represents the message content block structure
type ContentBlock struct {
	Type      string       `json:"type"`
	Text      *string      `json:"text,omitempty"`
	ToolUseId *string      `json:"tool_use_id,omitempty"`
	Content   *string      `json:"content,omitempty"`
	Name      *string      `json:"name,omitempty"`
	Input     *any         `json:"input,omitempty"`
	Source    *ImageSource `json:"source,omitempty"` // For image content blocks
}

// ImageSource represents the source of an image in Anthropic API format
type ImageSource struct {
	Type      string `json:"type"`       // "base64" or "url"
	MediaType string `json:"media_type"` // e.g., "image/png", "image/jpeg"
	Data      string `json:"data"`       // base64-encoded image data
}

// sanitizeHistoryContent cleans up corrupted content that was produced by
// earlier buggy versions of the proxy (e.g., "answer for user question" placeholder)
func sanitizeHistoryContent(content string) string {
	// Known garbage content that was produced by earlier bugs
	garbageContent := []string{
		"answer for user question",
		"(no content)",
	}
	if slices.Contains(garbageContent, content) {
		return "" // Replace with empty string
	}
	return content
}

// getMessageContent extracts the text blocks of a message. tool_result blocks
// are skipped: their text travels once, in userInputMessageContext.toolResults
// (getMessageToolResults). Repeating it here doubled the ingested tokens of
// every tool-heavy turn. A message holding only tool results yields "", which
// Kiro accepts when toolResults is present.
func getMessageContent(content any) string {
	switch v := content.(type) {
	case string:
		if len(v) == 0 {
			return "" // Empty content is valid
		}
		return v
	case []any:
		var texts []string
		hasToolUse := false
		for _, block := range v {
			if m, ok := block.(map[string]any); ok {
				// Get the block type
				blockType, _ := m["type"].(string)
				switch blockType {
				case "text":
					if textVal, ok := m["text"].(string); ok {
						texts = append(texts, textVal)
					}
				case "tool_use":
					// Tool use blocks are handled separately in ToolUses array
					// Just mark that we have tool use for proper content handling
					hasToolUse = true
				}
			}
		}
		if len(texts) == 0 {
			if hasToolUse {
				// Tool-only message - return empty content
				// The tool information will be in the ToolUses array
				return ""
			}
			// No content found - return empty instead of placeholder
			return ""
		}
		return strings.Join(texts, "\n")
	default:
		// Unknown type - return empty instead of placeholder
		return ""
	}
}

func getMessageContentForToolMode(content any, toolMode string) string {
	if toolMode != "none_text" {
		return getMessageContent(content)
	}
	return getMessageContentWithToolText(content)
}

func getMessageContentWithToolText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var texts []string
		for _, block := range v {
			m, ok := block.(map[string]any)
			if !ok {
				continue
			}
			switch blockType, _ := m["type"].(string); blockType {
			case "text":
				if textVal, ok := m["text"].(string); ok {
					texts = append(texts, textVal)
				}
			case "tool_use":
				name, _ := m["name"].(string)
				id, _ := m["id"].(string)
				input := ""
				if raw, ok := m["input"]; ok {
					if b, err := jsonStr.Marshal(raw); err == nil {
						input = string(b)
					}
				}
				if name != "" || id != "" {
					if input != "" {
						texts = append(texts, fmt.Sprintf("[Tool: %s (%s)]\n%s", name, id, input))
					} else {
						texts = append(texts, fmt.Sprintf("[Tool: %s (%s)]", name, id))
					}
				}
			case "tool_result":
				id, _ := m["tool_use_id"].(string)
				resultText := toolResultText(m["content"])
				if id != "" || resultText != "" {
					texts = append(texts, fmt.Sprintf("[Tool Result (%s)]\n%s", id, resultText))
				}
			}
		}
		return strings.Join(texts, "\n")
	default:
		return ""
	}
}

func toolResultText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		return strings.Join(toolResultTexts(v), "\n")
	default:
		return ""
	}
}

// HistoryToolUse represents a tool use in conversation history
type HistoryToolUse struct {
	Name      string `json:"name"`
	ToolUseId string `json:"toolUseId"`
	Input     any    `json:"input"` // JSON object of the input
}

// getMessageToolUses extracts tool_use blocks from a message content
func getMessageToolUses(content any) []HistoryToolUse {
	var toolUses []HistoryToolUse

	blocks, ok := content.([]any)
	if !ok {
		return toolUses
	}

	for _, block := range blocks {
		if m, ok := block.(map[string]any); ok {
			if typeVal, ok := m["type"].(string); ok && typeVal == "tool_use" {
				toolUse := HistoryToolUse{}
				if name, ok := m["name"].(string); ok {
					// Sanitize to match the (sanitized) tool-definition names so
					// history references stay consistent with the current tools.
					toolUse.Name = sanitizeToolName(name)
				}
				if id, ok := m["id"].(string); ok {
					toolUse.ToolUseId = id
				}
				if input, ok := m["input"]; ok {
					// Keep input as-is (JSON object), don't convert to string
					toolUse.Input = input
				}
				if toolUse.Name != "" && toolUse.ToolUseId != "" {
					toolUses = append(toolUses, toolUse)
				}
			}
		}
	}

	return toolUses
}

// getMessageToolResults extracts tool_result blocks from a user message content
func getMessageToolResults(content any) []ToolResult {
	var results []ToolResult

	blocks, ok := content.([]any)
	if !ok {
		return results
	}

	for _, block := range blocks {
		m, ok := block.(map[string]any)
		if !ok {
			continue
		}
		typeVal, _ := m["type"].(string)
		if typeVal != "tool_result" {
			continue
		}

		tr := ToolResult{}
		if id, ok := m["tool_use_id"].(string); ok {
			tr.ToolUseId = id
		}
		// Determine status from is_error field
		if isErr, ok := m["is_error"].(bool); ok && isErr {
			tr.Status = "error"
		} else {
			tr.Status = "success"
		}
		// Extract content - can be string or array of blocks
		switch c := m["content"].(type) {
		case string:
			tr.Content = []ToolResultContent{{Text: c}}
		case []any:
			for _, text := range toolResultTexts(c) {
				tr.Content = append(tr.Content, ToolResultContent{Text: text})
			}
		}
		if tr.Content == nil {
			tr.Content = []ToolResultContent{{Text: ""}}
		}
		results = append(results, tr)
	}

	return results
}

// ToolResultContent represents content in a tool result (text or image)
type ToolResultContent struct {
	Text  string                  `json:"text,omitempty"`
	Image *ToolResultImageContent `json:"image,omitempty"`
}

// ToolResultImageContent represents an image in a tool result
type ToolResultImageContent struct {
	Format string `json:"format"` // "png", "jpeg", "gif", "webp"
	Source struct {
		Bytes string `json:"bytes"` // base64-encoded image data
	} `json:"source"`
}

// ToolResult represents a single tool result
type ToolResult struct {
	Content   []ToolResultContent `json:"content"`
	Status    string              `json:"status"`
	ToolUseId string              `json:"toolUseId"`
}

// ImageBlock represents an image attachment for CodeWhisperer API
type ImageBlock struct {
	Format string `json:"format"` // "png", "jpeg", "gif", "webp"
	Source struct {
		Bytes string `json:"bytes"` // base64-encoded image data
	} `json:"source"`
}

// CodeWhispererRequest represents the CodeWhisperer API request structure
type CodeWhispererRequest struct {
	ConversationState struct {
		ChatTriggerType string `json:"chatTriggerType"`
		AgentTaskType   string `json:"agentTaskType,omitempty"`
		ConversationId  string `json:"conversationId"`
		CurrentMessage  struct {
			UserInputMessage struct {
				Content                 string       `json:"content"`
				ModelId                 string       `json:"modelId"`
				Origin                  string       `json:"origin"`
				Images                  []ImageBlock `json:"images,omitempty"`
				UserInputMessageContext struct {
					EnvState    *EnvState           `json:"envState,omitempty"`
					ToolResults []ToolResult        `json:"toolResults,omitempty"`
					Tools       []CodeWhispererTool `json:"tools,omitempty"`
				} `json:"userInputMessageContext"`
			} `json:"userInputMessage"`
		} `json:"currentMessage"`
		History []any `json:"history"`
	} `json:"conversationState"`
	ProfileArn                   string                        `json:"profileArn,omitempty"`
	AdditionalModelRequestFields *AdditionalModelRequestFields `json:"additionalModelRequestFields,omitempty"`

	// reasoning is what attachReasoning put in the history. Not sent.
	reasoning reasoningAttachment
	// scope is responseScope of the request this was built from: where the
	// response's reasoning is stored. Not sent.
	scope reasoningScope
	// recoveredTurns counts the recovered exchanges put back into the
	// history (recovery.go). Not sent.
	recoveredTurns int
	// deferredTools counts the tools left out because the client has not
	// loaded them (tool_search.go). Not sent.
	deferredTools int
}

// AdditionalModelRequestFields carries model-specific options in the current
// Kiro CLI wire format: thinking, output_config.effort and max_tokens. Each
// model's catalog entry publishes a schema of the keys it accepts and rejects
// any other key, so a field is only set when that schema declares it.
type AdditionalModelRequestFields struct {
	Thinking     *ThinkingConfig `json:"thinking,omitempty"`
	OutputConfig *OutputConfig   `json:"output_config,omitempty"`
	MaxTokens    int             `json:"max_tokens,omitempty"`
}

type ThinkingConfig struct {
	Type string `json:"type"`
}

type OutputConfig struct {
	Effort string `json:"effort,omitempty"`
}

// EnvState describes the client environment attached to the current message.
type EnvState struct {
	OperatingSystem         string `json:"operatingSystem,omitempty"`
	CurrentWorkingDirectory string `json:"currentWorkingDirectory,omitempty"`
}

// CodeWhispererEvent represents the CodeWhisperer event response
type CodeWhispererEvent struct {
	ContentType string `json:"content-type"`
	MessageType string `json:"message-type"`
	Content     string `json:"content"`
	EventType   string `json:"event-type"`
}

// tokenRefreshMutex prevents concurrent token refresh operations
var tokenRefreshMutex sync.Mutex

// kiroLimiter bounds concurrent requests to the Kiro backend. It re-reads the
// limit from config on every acquire so `max_concurrent_requests` can be tuned
// live from the settings screen (e.g. lowered when the backend is shedding load
// with HTTP 500 "high load") without restarting the proxy — a plain buffered
// channel semaphore is fixed at creation and can't be resized.
type kiroLimiter struct {
	mu     sync.Mutex
	cond   *sync.Cond
	active int
}

func newKiroLimiter() *kiroLimiter {
	l := &kiroLimiter{}
	l.cond = sync.NewCond(&l.mu)
	return l
}

func kiroConcurrencyLimit() int {
	n := config.Get().Network.MaxConcurrentReqs
	if n < 1 {
		n = 4
	}
	return n
}

// acquire blocks until fewer than the current limit are in flight.
func (l *kiroLimiter) acquire() {
	l.acquireCtx(context.Background())
}

// acquireCtx blocks until fewer than the current limit are in flight and
// takes a slot, or until ctx is done, in which case it takes no slot and
// returns false. A waiter whose client left stops waiting at once instead of
// holding its place in the queue.
func (l *kiroLimiter) acquireCtx(ctx context.Context) bool {
	// sync.Cond cannot be cancelled, so wake every waiter when ctx ends. The
	// broadcast takes the lock: a waiter is either still before its ctx check
	// (and sees the error) or already parked in Wait (and is woken).
	stop := context.AfterFunc(ctx, func() {
		l.mu.Lock()
		l.cond.Broadcast()
		l.mu.Unlock()
	})
	defer stop()
	// The waiters re-read the limit only when woken, so a live change of
	// max_concurrent_requests (settings screen, dashboard: both go through
	// config.Set) wakes them too; a raised limit admits them at once.
	removeListener := config.OnChange(func() {
		l.mu.Lock()
		l.cond.Broadcast()
		l.mu.Unlock()
	})
	defer removeListener()

	l.mu.Lock()
	defer l.mu.Unlock()
	for {
		if ctx.Err() != nil {
			return false
		}
		if l.active < kiroConcurrencyLimit() {
			l.active++
			return true
		}
		l.cond.Wait()
	}
}

// release frees a slot and wakes any waiters (the limit may have risen).
func (l *kiroLimiter) release() {
	l.mu.Lock()
	if l.active > 0 {
		l.active--
	}
	l.cond.Broadcast()
	l.mu.Unlock()
}

var kiroSema = newKiroLimiter()

// ModelMap translates Anthropic model IDs (sent by Claude Code) to Kiro model IDs.
// Kiro model IDs discovered via GET /ListAvailableModels?origin=AI_EDITOR
var ModelMap = map[string]string{
	// Auto - lets Kiro choose the best model (1.0x credits)
	"auto": "auto",
	// Claude Opus 4.8 (2.2x credits, 1M context, 128K output) - experimental preview
	"claude-opus-4-8": "claude-opus-4.8",
	"claude-opus-4.8": "claude-opus-4.8",
	// Claude Opus 4.7 (2.2x credits, 1M context, 128K output) - experimental preview
	"claude-opus-4-7": "claude-opus-4.7",
	"claude-opus-4.7": "claude-opus-4.7",
	// Claude Opus 4.6 (2.2x credits, 1M context)
	"claude-opus-4-6": "claude-opus-4.6",
	"claude-opus-4.6": "claude-opus-4.6",
	// Claude Opus 4.5 (2.2x credits, 200K context)
	"claude-opus-4-5-20251101": "claude-opus-4.5",
	"claude-opus-4-5":          "claude-opus-4.5",
	"claude-opus-4.5":          "claude-opus-4.5",
	// Claude Opus 4.1 -> mapped to Opus 4.5 (closest available)
	"claude-opus-4-1-20250805": "claude-opus-4.5",
	"claude-opus-4-1":          "claude-opus-4.5",
	"claude-opus-4.1":          "claude-opus-4.5",
	// Claude Opus 4.0 -> mapped to Opus 4.5
	"claude-opus-4-20250514": "claude-opus-4.5",
	// Claude Sonnet 4.6 (1.3x credits, 1M context)
	"claude-sonnet-4-6": "claude-sonnet-4.6",
	"claude-sonnet-4.6": "claude-sonnet-4.6",
	// Claude Sonnet 4.5 (1.3x credits, 200K context)
	"claude-sonnet-4-5-20250929": "claude-sonnet-4.5",
	"claude-sonnet-4-5":          "claude-sonnet-4.5",
	"claude-sonnet-4.5":          "claude-sonnet-4.5",
	// Claude Sonnet 4.0 (1.3x credits, 200K context)
	"claude-sonnet-4-20250514": "claude-sonnet-4",
	// Claude Sonnet 3.7 -> mapped to Sonnet 4.5
	"claude-3-7-sonnet-20250219": "claude-sonnet-4.5",
	// Claude Sonnet 3.5 v2 -> mapped to Sonnet 4.5
	"claude-3-5-sonnet-20241022": "claude-sonnet-4.5",
	// Claude Haiku 4.5 (0.4x credits, 200K context)
	"claude-haiku-4-5-20251001": "claude-haiku-4.5",
	"claude-haiku-4-5":          "claude-haiku-4.5",
	"claude-haiku-4.5":          "claude-haiku-4.5",
	"claude-3-5-haiku-20241022": "claude-haiku-4.5",
	// Non-Claude models (accessible via --model flag or ANTHROPIC_CUSTOM_MODEL_OPTION)
	// DeepSeek 3.2 (0.25x credits, 164K context)
	"deepseek-3.2":  "deepseek-3.2",
	"deepseek-3-2":  "deepseek-3.2",
	"deepseek-v3.2": "deepseek-3.2",
	"deepseek":      "deepseek-3.2",
	// MiniMax M2.5 (0.25x credits, 196K context, text only)
	"minimax-m2.5": "minimax-m2.5",
	"minimax-m2-5": "minimax-m2.5",
	"minimax":      "minimax-m2.5",
	// MiniMax M2.1 (0.15x credits, 196K context)
	"minimax-m2.1": "minimax-m2.1",
	"minimax-m2-1": "minimax-m2.1",
	// Qwen3 Coder Next (0.05x credits, 256K context)
	"qwen3-coder-next": "qwen3-coder-next",
	"qwen3":            "qwen3-coder-next",
	"qwen":             "qwen3-coder-next",
	// GLM 5 (0.5x credits, 200K context, text only)
	"glm-5": "glm-5",
	"glm5":  "glm-5",
	"glm":   "glm-5",
}

// getKiroModelID converts an Anthropic model name to the Kiro model ID to send.
//
// It resolves but never *substitutes*: if the requested model has no servable
// equivalent, it returns a best-effort candidate (the normalized Kiro-form, or
// the id as sent) rather than swapping in a different model. The caller gates
// the result with modelServable and, when it isn't servable, catches the
// request and asks the user to choose — see the /v1/messages handler. Silently
// routing an unknown model to a different one changes both the model's identity
// and its credit cost without consent, so we don't.
//
// Resolution order:
//  1. Curated static ModelMap (exact match) - fast, offline, handles legacy remaps.
//  2. Normalized form found in the live catalog - lets a brand-new Claude version
//     route correctly the moment Kiro exposes it. "claude-opus-4-8" ->
//     "claude-opus-4.8" -> in catalog? use it.
//  3. Raw lowercased id found in the live catalog - if Claude Code already sent a
//     Kiro-style id (e.g. "glm-5").
//  4. Best-effort candidate: the normalized Kiro-form of a versioned Claude id,
//     else the id as sent. Not guaranteed servable — modelServable decides.
func getKiroModelID(anthropicModel string) string {
	// 1. Curated static map first.
	if kiroModel, ok := ModelMap[anthropicModel]; ok {
		return kiroModel
	}

	// 2. Normalize to Kiro's dotted form and check the live catalog.
	normalized := models.NormalizeAnthropicID(anthropicModel)
	if normalized != "" && modelCatalog.Has(normalized) {
		return normalized
	}

	// 3. Maybe Claude Code already sent a Kiro-style id (e.g. "glm-5").
	if lower := strings.ToLower(anthropicModel); modelCatalog.Has(lower) {
		return lower
	}

	// 4. Best-effort candidate — no cross-model substitution. The normalized
	//    Kiro-form keeps a versioned Claude id readable (claude-opus-4-9 ->
	//    claude-opus-4.9); anything else passes through unchanged.
	if normalized != "" {
		return normalized
	}
	return anthropicModel
}

// modelServable reports whether a resolved Kiro model id can be sent to the
// backend. "auto" is always valid (Kiro picks the model per task). A negative
// is only trusted when the catalog is Fresh (a recent successful fetch): a
// stale or unreachable catalog can't authoritatively say a model is absent —
// serving stale data would wrongly catch a just-added model — so we allow the
// request through and let the backend's own 400 be the backstop (see
// isInvalidModelID). Otherwise the model must be in this account's live catalog.
func modelServable(kiroID string) bool {
	if strings.EqualFold(kiroID, "auto") {
		return true
	}
	if !modelCatalog.Fresh() {
		return true
	}
	return modelCatalog.Has(kiroID)
}

// modelUnavailableMessage builds the actionable error shown when Kiro can't
// serve the requested model: what was asked, how to switch, and the account's
// real model list (when the catalog is available).
func modelUnavailableMessage(requested, kiroID string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The model %q isn't available on your Kiro account", requested)
	if kiroID != "" && !strings.EqualFold(kiroID, requested) {
		fmt.Fprintf(&b, " (resolved to %q)", kiroID)
	}
	b.WriteString(". Switch with /model auto (Kiro picks the best model for each task) or /model <id> for a specific one.")
	if list := modelCatalog.Models(); len(list) > 0 {
		ids := make([]string, 0, len(list))
		for _, m := range list {
			ids = append(ids, m.ModelID)
		}
		fmt.Fprintf(&b, " Available on your account: %s.", strings.Join(ids, ", "))
	}
	b.WriteString(" Run /kiro-proxy:models (or `claude2kiro models`) to list them with details.")
	return b.String()
}

// writeModelUnavailable responds to a request whose model Kiro can't serve,
// without contacting the backend, and returns the HTTP status written (for
// response logging). Nothing was sent before it, so a streaming request gets
// the same plain 400 as a non-streaming one.
func writeModelUnavailable(w http.ResponseWriter, message string) int {
	w.Header().Set("Content-Type", "application/json")
	e := nonRetryableError(message)
	w.WriteHeader(e.status)
	_ = json.NewEncoder(w).Encode(e.envelope())
	return e.status
}

// staticModelList returns a curated list of Kiro models built from the static
// ModelMap, for model discovery when the live catalog is unreachable (offline
// or not yet warmed). It returns the distinct Kiro backend IDs the map targets,
// preferring Claude models, so Claude Desktop's picker still gets valid IDs.
func staticModelList() []models.KiroModel {
	// Curated order: newest Claude first, then non-Claude, matching the doc.
	ordered := []struct{ id, name string }{
		{"claude-opus-4.8", "Claude Opus 4.8"},
		{"claude-opus-4.7", "Claude Opus 4.7"},
		{"claude-opus-4.6", "Claude Opus 4.6"},
		{"claude-opus-4.5", "Claude Opus 4.5"},
		{"claude-sonnet-4.6", "Claude Sonnet 4.6"},
		{"claude-sonnet-4.5", "Claude Sonnet 4.5"},
		{"claude-sonnet-4", "Claude Sonnet 4"},
		{"claude-haiku-4.5", "Claude Haiku 4.5"},
		{"deepseek-3.2", "DeepSeek 3.2"},
		{"minimax-m2.5", "MiniMax M2.5"},
		{"minimax-m2.1", "MiniMax M2.1"},
		{"qwen3-coder-next", "Qwen3 Coder Next"},
		{"glm-5", "GLM 5"},
	}
	list := make([]models.KiroModel, 0, len(ordered))
	for _, m := range ordered {
		var km models.KiroModel
		km.ModelID = m.id
		km.ModelName = m.name
		list = append(list, km)
	}
	return list
}

// modelCatalog is the dynamic layer over ListAvailableModels. It caches the live
// model list (10-minute TTL) and serves stale data on fetch failure so model
// resolution on the request path never breaks.
var modelCatalog = models.NewCatalog(10*time.Minute, fetchKiroModels)

// creditHistoryFilePath returns ~/.claude2kiro/credit-history.jsonl.
func creditHistoryFilePath() string {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(homeDir, ".claude2kiro", profile.CreditHistoryFileName())
}

// creditHistoryFilePathFor is the credit history file of a given identity.
func creditHistoryFilePathFor(name string) string {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(homeDir, ".claude2kiro", profile.CreditHistoryFileNameFor(name))
}

// creditRecorder samples Kiro credit usage every 15 minutes and keeps 30 days of
// history so the web dashboard can chart usage, burn rate, and projected runout.
var creditRecorder = creditshist.NewRecorderFor(
	creditHistoryFilePath, // follows the active identity after a quota failover
	15*time.Minute,
	30*24*time.Hour,
	func() creditshist.Reading {
		// The reading belongs to the identity in force while it was taken,
		// and is filed under that identity's history. If the proxy moved
		// (even away and back) during the read, the figures may be another
		// pool's: drop them rather than file them under this one.
		before := currentIdentity()
		info := cmd.GetCreditsInfo()
		if currentIdentity() != before {
			return creditshist.Reading{Err: fmt.Errorf("identity changed while reading credits")}
		}
		return creditshist.Reading{
			Path:      creditHistoryFilePathFor(before.Name),
			Used:      info.CreditsUsed,
			Limit:     info.CreditsLimit,
			Remaining: info.CreditsRemaining,
			Plan:      info.SubscriptionName,
			Err:       info.Error,
		}
	},
)

// fetchKiroModels retrieves the current model list from CodeWhisperer using the
// saved auth token and configured endpoint.
func fetchKiroModels() ([]models.KiroModel, error) {
	token, err := getToken()
	if err != nil {
		return nil, err
	}
	cfg := config.Get()
	ua := kiroide.UserAgent()
	return models.Fetch(
		cfg.Advanced.CodeWhispererEndpoint,
		token.AccessToken,
		token.ProfileArn,
		ua,
		cfg.Network.HTTPTimeout,
	)
}

// startTokenRefresher runs a goroutine that proactively renews the auth token
// while the proxy is alive, so an idle proxy (no request traffic) never lets the
// token lapse. It checks once immediately, then every minute; refreshTokenIfStale
// is a no-op until the token is within its refresh window, so this is cheap. The
// returned function stops the goroutine.
func startTokenRefresher(lg *logger.Logger) func() {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		refresh := func() {
			if err := refreshTokenIfStale(); err != nil {
				lg.LogError(fmt.Sprintf("Background token refresh failed: %v", err))
			}
		}
		refresh() // catch a token that's already stale at startup
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				refresh()
			}
		}
	}()
	var once sync.Once
	// stop closes the channel and waits for the goroutine, so nothing the
	// caller tears down afterwards (token cache, env, temp dirs) is still in
	// use by a refresh in flight.
	return func() {
		once.Do(func() {
			close(done)
			wg.Wait()
		})
	}
}

// refreshTokenIfStale refreshes the saved token when it is expired or expiring
// within 5 minutes, mirroring what `claude2kiro run` does at startup. Returns
// an error only when a refresh was needed and failed; a missing token is not
// an error here (the caller's API call will report it with context).
func refreshTokenIfStale() error {
	token, err := getToken()
	if err != nil || token.ExpiresAt == "" {
		return nil
	}
	expiresAt, err := time.Parse(time.RFC3339, token.ExpiresAt)
	if err != nil || time.Until(expiresAt) >= 5*time.Minute {
		return nil
	}
	return tryRefreshToken()
}

// modelResolveInfo describes how an Anthropic-style model id routes to Kiro
// and whether the resolved model exists in this account's live catalog.
type modelResolveInfo struct {
	Requested  string  `json:"requested"`
	KiroModel  string  `json:"kiro_model"`
	InCatalog  bool    `json:"in_live_catalog"`
	Multiplier float64 `json:"credit_multiplier,omitempty"`
	MaxInput   int     `json:"max_input_tokens,omitempty"`
	MaxOutput  int     `json:"max_output_tokens,omitempty"`
	Note       string  `json:"note,omitempty"`
}

// resolveModelInfo resolves a model id exactly like the request path does and
// annotates it with this account's live-catalog data. Model availability is
// per Kiro account/plan, so in_live_catalog=false means Kiro will likely
// reject the model for this user even though the proxy forwards it.
func resolveModelInfo(requested string) modelResolveInfo {
	info := modelResolveInfo{Requested: requested, KiroModel: getKiroModelID(requested)}
	for _, m := range modelCatalog.Models() {
		if m.ModelID == info.KiroModel {
			info.InCatalog = true
			info.Multiplier = m.RateMultiplier
			info.MaxInput = m.TokenLimits.MaxInputTokens
			info.MaxOutput = m.TokenLimits.MaxOutputTokens
			break
		}
	}
	if !info.InCatalog {
		info.Note = "resolved model is not in this account's live Kiro model list; Kiro may reject it (availability varies by account/plan)"
	}
	return info
}

// printResolve shows how a model id routes to Kiro and whether this account
// can use it. Usage: claude2kiro resolve <model-id>
func printResolve() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "Usage: claude2kiro resolve <model-id>")
		os.Exit(1)
	}
	if err := refreshTokenIfStale(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: token refresh failed (%v); answering from the static map only.\n", err)
	}
	info := resolveModelInfo(os.Args[2])
	fmt.Printf("%s -> %s\n", info.Requested, info.KiroModel)
	if info.InCatalog {
		fmt.Printf("available on this account: yes (%gx credits, %d in / %d out)\n",
			info.Multiplier, info.MaxInput, info.MaxOutput)
	} else {
		fmt.Println("available on this account: NO — not in the live model list; Kiro will likely reject it")
		fmt.Println("run 'claude2kiro models' to see the models this account can use")
	}
}

// printAgents prints per-subagent stats for a Claude Code session, derived from
// the local subagent transcripts (see internal/agents). With no session id it
// uses the most recently active one. This surfaces the per-agent tokens/turns/
// throughput the proxy alone can't attribute (all subagents share one session).
func printAgents(session string) {
	if session == "" {
		session = agents.MostRecentSession()
	}
	if session == "" {
		fmt.Println("No Claude Code subagent sessions found under ~/.claude/projects/.")
		fmt.Println("Run a session that spawns Task subagents first.")
		return
	}
	stats := agents.SessionStats(session)
	fmt.Printf("Subagent stats — session %s\n\n", session)
	if len(stats) == 0 {
		fmt.Println("No subagents recorded for this session.")
		return
	}
	fmt.Printf("%-18s %-16s %6s %9s %8s %8s %9s\n", "AGENT", "MODEL", "TURNS", "IN TOK", "PEAK IN", "DUR", "IN/s")
	fmt.Println(strings.Repeat("-", 82))
	var totalIn int64
	for _, s := range stats {
		name := s.Name
		if name == "" {
			name = s.AgentType
		}
		fmt.Printf("%-18s %-16s %6d %9s %8s %8s %9s\n",
			truncateField(name, 18), truncateField(s.Model, 16), s.Turns,
			humanTokens(s.TotalInputTok), humanTokens(s.PeakInputToken),
			s.Duration().Round(time.Second), humanTokens(int64(s.InputTokensPerSec())))
		totalIn += s.TotalInputTok
	}
	fmt.Println(strings.Repeat("-", 82))
	fmt.Printf("%d agents · %s tokens ingested total\n", len(stats), humanTokens(totalIn))
	fmt.Println("(IN TOK = total tokens ingested across turns = credit/load driver; Kiro does not report output tokens.)")
}

// humanTokens formats a token count compactly: 1234 -> 1.2k, 23000000 -> 23.0M.
func humanTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func truncateField(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 1 {
		return s[:max]
	}
	return s[:max-1] + "…"
}

// printModels fetches the live model list from Kiro and prints it. This is the
// user-facing view of the dynamic model catalog.
func printModels() {
	// Refresh an expired (or about-to-expire) token first, same as `run` does,
	// so the command works without a running proxy session.
	if err := refreshTokenIfStale(); err != nil {
		fmt.Fprintf(os.Stderr, "Token refresh failed: %v\nRun 'claude2kiro login' to re-authenticate.\n", err)
		os.Exit(1)
	}

	list, err := fetchKiroModels()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error fetching models: %v\n", err)
		os.Exit(1)
	}
	if slices.Contains(os.Args[2:], "--json") {
		if err := json.NewEncoder(os.Stdout).Encode(list); err != nil {
			fmt.Fprintf(os.Stderr, "Error writing models: %v\n", err)
			os.Exit(1)
		}
		updateModelsDoc(list)
		return
	}

	fmt.Printf("%d models available via Kiro (live from ListAvailableModels):\n\n", len(list))
	fmt.Printf("%-20s %-22s %6s %9s %9s  %s\n", "MODEL ID", "NAME", "RATE", "MAX IN", "MAX OUT", "INPUTS")
	fmt.Printf("%-20s %-22s %6s %9s %9s  %s\n", "--------", "----", "----", "------", "-------", "------")
	for _, m := range list {
		inputs := strings.Join(m.SupportedInputTypes, "+")
		fmt.Printf("%-20s %-22s %5.2fx %9d %9d  %s\n",
			m.ModelID, m.ModelName, m.RateMultiplier,
			m.TokenLimits.MaxInputTokens, m.TokenLimits.MaxOutputTokens, inputs)
	}
	fmt.Println("\nClaude Code model IDs are resolved to these via the static map + family fallback.")

	// Keep the installed /models slash command in sync with what we just fetched.
	updateModelsDoc(list)
}

// pluginCommandDirs returns the installed kiro-proxy plugin "commands" directories
// that hold the slash-command markdown files. It includes the version-independent
// marketplace copy, this build's version cache, and every other already-installed
// version cache found on disk — so the doc is refreshed even when the running
// binary's version differs from the active install.
func pluginCommandDirs() []string {
	configDir := claudeConfigDir()
	if configDir == "" {
		return nil
	}
	base := filepath.Join(configDir, "plugins")
	cacheBase := filepath.Join(base, "cache", "claude2kiro", "kiro-proxy")

	seen := map[string]bool{}
	var dirs []string
	add := func(d string) {
		if d != "" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}

	add(filepath.Join(base, "marketplaces", "claude2kiro", "kiro-proxy", "commands"))
	add(filepath.Join(cacheBase, menu.Version, "commands"))

	// Pick up any already-installed version caches (e.g. the active release).
	if entries, err := os.ReadDir(cacheBase); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				add(filepath.Join(cacheBase, e.Name(), "commands"))
			}
		}
	}
	return dirs
}

// updateModelsDoc regenerates the installed /models slash command from a live
// model list and writes it to each plugin command directory, but only when the
// content actually differs. This is the change-driven updater: it is wired to
// modelCatalog.OnChange so the doc tracks Kiro's (roughly weekly) model changes
// automatically, and it overwrites the embedded static copy on first fetch.
// Best-effort and silent (like installPlugin) so it never disrupts the TUI.
func updateModelsDoc(list []models.KiroModel) {
	if len(list) == 0 {
		return
	}
	content := models.RenderMarkdown(list)
	for _, dir := range pluginCommandDirs() {
		path := filepath.Join(dir, "models.md")
		if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
			continue // already up to date
		}
		if err := os.MkdirAll(dir, 0755); err != nil {
			continue
		}
		_ = os.WriteFile(path, []byte(content), 0644)
	}
}

// cryptoRandIntn returns a random int in [0, n) using crypto/rand.
func cryptoRandIntn(n int) int {
	if n <= 0 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

// generateUUID generates a simple UUID v4
func generateUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "00000000-0000-4000-8000-000000000000"
	}
	b[6] = (b[6] & 0x0f) | 0x40 // Version 4
	b[8] = (b[8] & 0x3f) | 0x80 // Variant bits
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// uuidFromBytes formats 16 bytes as a canonical, well-formed UUID string
// (deterministic) with version/variant nibbles set.
func uuidFromBytes(b []byte) string {
	if len(b) < 16 {
		return generateUUID()
	}
	out := make([]byte, 16)
	copy(out, b[:16])
	out[6] = (out[6] & 0x0f) | 0x50 // Version 5 (name-based)
	out[8] = (out[8] & 0x3f) | 0x80 // Variant bits
	return fmt.Sprintf("%x-%x-%x-%x-%x", out[0:4], out[4:6], out[6:8], out[8:10], out[10:])
}

// stableConversationID returns a conversationId that is STABLE across all turns
// of the same client session, mirroring the real Kiro/Amazon Q IDE (which reuses
// the server-assigned conversationId for the lifetime of a chat session).
//
// Claude Code sends a per-session UUID inside metadata.user_id; current builds
// use a JSON string with a session_id field, while older builds used
// ".._session_<uuid>". We hash it to a deterministic, well-formed UUID so the
// same session always maps to the same conversationId. With no session key
// (non-Claude-Code clients, missing metadata) it falls back to a fresh random UUID.
func stableConversationID(sessionKey string) string {
	if sessionKey == "" {
		return generateUUID()
	}
	sum := sha256.Sum256([]byte("claude2kiro-conv:" + sessionKey))
	return uuidFromBytes(sum[:])
}

// conversationTracker guards against concurrent requests colliding on one stable
// conversationId. Claude Code sends the SAME session id (metadata.user_id) for a
// parent session AND all of its Task subagents, so the session-derived stable
// conversationId is identical across every concurrently-running subagent. The
// Kiro/CodeWhisperer backend serializes (or rejects) concurrent requests that
// share a conversationId, which stalls parallel agents and makes them fail
// together. We let one in-flight request own the stable id (preserving prefix
// cache reuse for sequential turns) and hand every concurrent request its own
// fresh conversation.
type conversationTracker struct {
	mu     sync.Mutex
	active map[string]struct{}
}

var convTracker = &conversationTracker{active: make(map[string]struct{})}

// tryClaim marks id as in-flight, returning false if another request already
// holds it.
func (t *conversationTracker) tryClaim(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, held := t.active[id]; held {
		return false
	}
	t.active[id] = struct{}{}
	return true
}

// release frees a previously claimed id.
func (t *conversationTracker) release(id string) {
	t.mu.Lock()
	delete(t.active, id)
	t.mu.Unlock()
}

// claimStableConversation makes cwReq's conversationId safe for concurrent use
// and returns a release function to call when the request completes. When the
// stable conversationId (already set on cwReq by buildCodeWhispererRequest from
// the session key) is in flight for another request, it swaps in a fresh
// per-request UUID so concurrent Task subagents don't collide on one backend
// conversation. Must be called BEFORE the request body is marshaled.
func claimStableConversation(cwReq *CodeWhispererRequest, sessionKey string) func() {
	if !config.Get().Advanced.StableConversationID || sessionKey == "" {
		// buildCodeWhispererRequest already used a fresh per-request UUID.
		return func() {}
	}
	id := cwReq.ConversationState.ConversationId
	if convTracker.tryClaim(id) {
		return func() { convTracker.release(id) }
	}
	// Another request from this session already owns the stable conversationId;
	// give this concurrent one its own conversation.
	cwReq.ConversationState.ConversationId = generateUUID()
	return func() {}
}

func kiroRuntimeEndpoint(region string) string {
	region = strings.TrimSpace(region)
	if region == "" {
		region = "us-east-1"
	}
	return fmt.Sprintf("https://runtime.%s.kiro.dev/", region)
}

const defaultNativeEffort = "medium"

var nativeEffortRank = map[string]int{
	"low":    0,
	"medium": 1,
	"high":   2,
	"xhigh":  3,
	"max":    4,
}

// nativeEffortEnums is the offline fallback for effortLevelsFor: the levels of
// the models known when it was written. The live catalog is the source of
// truth and covers models released since.
var nativeEffortEnums = map[string][]string{
	"claude-opus-4.8":      {"low", "medium", "high", "xhigh", "max"},
	"claude-opus-4.7":      {"low", "medium", "high", "xhigh", "max"},
	"claude-opus-4.6":      {"low", "medium", "high", "max"},
	"claude-sonnet-4.6":    {"low", "medium", "high", "max"},
	"claude-opus-4.6-1m":   {"low", "medium", "high", "max"},
	"claude-sonnet-4.6-1m": {"low", "medium", "high", "max"},
}

// effortLevelsFor returns the reasoning effort levels kiroModel accepts. It
// reads them from the live model catalog, which publishes them per model, and
// only uses the static table when the catalog does not know the model. The
// live catalog is authoritative: a model it lists without an effort schema gets
// no effort, even when the static table has an entry for it.
func effortLevelsFor(kiroModel string) []string {
	if levels, known := modelCatalog.EffortLevels(kiroModel); known {
		return levels
	}
	return nativeEffortEnums[kiroModel]
}

func resolveNativeEffort(kiroModel string, anthropicReq AnthropicRequest) string {
	requested := ""
	if anthropicReq.OutputConfig != nil {
		requested = strings.ToLower(strings.TrimSpace(anthropicReq.OutputConfig.Effort))
	}
	if requested == "" && isThinkingEnabled(anthropicReq) {
		requested = defaultNativeEffort
	}
	if requested == "" {
		return ""
	}
	if _, ok := nativeEffortRank[requested]; !ok {
		return ""
	}
	allowed := effortLevelsFor(kiroModel)
	if len(allowed) == 0 {
		return ""
	}
	if slices.Contains(allowed, requested) {
		return requested
	}
	return allowed[len(allowed)-1]
}

// capEffortWithoutThinking is the effort sent next to disabled thinking. The
// official Kiro CLI keeps sending the effort then, but lowers xhigh and max to
// the highest other level the model lists; lower levels pass unchanged. It
// returns "" when the model lists no other level.
func capEffortWithoutThinking(effort string, levels []string) string {
	if effort != "xhigh" && effort != "max" {
		return effort
	}
	capped := ""
	for _, level := range levels {
		rank, known := nativeEffortRank[level]
		if !known || level == "xhigh" || level == "max" {
			continue
		}
		if capped == "" || rank > nativeEffortRank[capped] {
			capped = level
		}
	}
	return capped
}

func isThinkingEnabled(anthropicReq AnthropicRequest) bool {
	// "adaptive" asks for thinking as much as "enabled" does.
	if t := anthropicReq.Thinking; t != nil && (strings.EqualFold(t.Type, "enabled") || strings.EqualFold(t.Type, "adaptive")) {
		return true
	}
	model := strings.ToLower(anthropicReq.Model)
	return strings.Contains(model, "[1m]") || strings.Contains(model, "context-1m")
}

// buildAdditionalModelRequestFields assembles the model-specific options for
// kiroModel. It returns nil when there is nothing to send, so the key is left
// out of the request entirely. Thinking and max_tokens are only sent for a
// model the catalog holds, and only in the form its schema declares; a model
// the catalog does not know gets neither.
func buildAdditionalModelRequestFields(kiroModel string, anthropicReq AnthropicRequest, advanced config.AdvancedConfig) *AdditionalModelRequestFields {
	var fields AdditionalModelRequestFields
	if entry, known := modelCatalog.Lookup(kiroModel); known {
		fields.Thinking = resolveThinking(entry.ThinkingTypes(), anthropicReq, advanced.EffectiveThinkingMode())
		fields.MaxTokens = resolveMaxTokens(entry, anthropicReq.MaxTokens)
	}
	effort := resolveNativeEffort(kiroModel, anthropicReq)
	if effort != "" && fields.Thinking != nil && fields.Thinking.Type == "disabled" {
		effort = capEffortWithoutThinking(effort, effortLevelsFor(kiroModel))
	}
	if effort != "" {
		fields.OutputConfig = &OutputConfig{Effort: effort}
	}
	if fields.Thinking == nil && fields.OutputConfig == nil && fields.MaxTokens == 0 {
		return nil
	}
	return &fields
}

// resolveThinking translates the client's thinking request into the thinking
// field to send to a model whose schema lists accepted as its thinking.type
// values. The backend's default for a request without the field is adaptive thinking
// on, which a client that sent no thinking field (claude2kiro run sets
// CLAUDE_CODE_DISABLE_THINKING) did not ask for. So with mode client, no
// thinking or "disabled" becomes {"type":"disabled"} when the schema allows
// it, and "enabled" or "adaptive" becomes {"type":"adaptive"} when the schema
// allows that. A value the schema does not list, an unrecognised client type
// and mode backend all send no field.
func resolveThinking(accepted []string, anthropicReq AnthropicRequest, mode string) *ThinkingConfig {
	if mode == config.ThinkingModeBackend || len(accepted) == 0 {
		return nil
	}
	requested := ""
	if anthropicReq.Thinking != nil {
		requested = strings.ToLower(strings.TrimSpace(anthropicReq.Thinking.Type))
	}
	var want string
	switch requested {
	case "", "disabled":
		want = "disabled"
	case "enabled", "adaptive":
		want = "adaptive"
	default:
		return nil
	}
	if !slices.Contains(accepted, want) {
		return nil
	}
	return &ThinkingConfig{Type: want}
}

// resolveMaxTokens returns the client's max_tokens clamped to the range the
// model's schema declares, or 0 (not sent) when the client sent none or the
// schema does not declare max_tokens.
func resolveMaxTokens(entry models.KiroModel, requested int) int {
	if requested <= 0 {
		return 0
	}
	minimum, maximum, accepted := entry.MaxTokensRange()
	if !accepted {
		return 0
	}
	if minimum > 0 && requested < minimum {
		return minimum
	}
	if maximum > 0 && requested > maximum {
		return maximum
	}
	return requested
}

var (
	envBlockRe      = regexp.MustCompile(`(?s)<env>(.*?)</env>`)
	envWorkingDirRe = regexp.MustCompile(`(?m)^Working directory:\s*(.+?)\s*$`)
	envPlatformRe   = regexp.MustCompile(`(?m)^Platform:\s*(.+?)\s*$`)
)

func parseEnvState(system []AnthropicSystemMessage) *EnvState {
	if len(system) == 0 {
		return nil
	}
	var text strings.Builder
	for _, msg := range system {
		if msg.Text == "" {
			continue
		}
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		text.WriteString(msg.Text)
	}
	m := envBlockRe.FindStringSubmatch(text.String())
	if m == nil {
		return nil
	}
	block := m[1]
	env := &EnvState{}
	if wd := envWorkingDirRe.FindStringSubmatch(block); wd != nil {
		env.CurrentWorkingDirectory = strings.TrimSpace(wd[1])
	}
	if platform := envPlatformRe.FindStringSubmatch(block); platform != nil {
		env.OperatingSystem = normalizeEnvPlatform(strings.TrimSpace(platform[1]))
	}
	if env.CurrentWorkingDirectory == "" && env.OperatingSystem == "" {
		return nil
	}
	return env
}

func normalizeEnvPlatform(platform string) string {
	switch platform {
	case "darwin":
		return "macos"
	case "win32", "windows":
		return "windows"
	default:
		return platform
	}
}

func applyHistoryModeWithToolResultProtection(history []any, advanced config.AdvancedConfig, currentToolResults []ToolResult, keepPrefix int) []any {
	keep := historyKeepMask(history, advanced)
	// The leading keepPrefix entries are the synthesized system-prompt pairs.
	// Diet modes must never drop them: the system prompt carries the tool
	// protocol and instructions the model needs on every request.
	for i := 0; i < keepPrefix && i < len(keep); i++ {
		keep[i] = true
	}
	markToolResultHistory(keep, history, currentToolResults)
	return historyFromKeepMask(history, keep)
}

func historyKeepMask(history []any, advanced config.AdvancedConfig) []bool {
	keep := make([]bool, len(history))
	switch advanced.HistoryMode {
	case "current_only":
		return keep
	case "recent":
		start := recentHistoryStartIndex(history, advanced.HistoryRecentTurns)
		for i := start; i < len(history); i++ {
			keep[i] = true
		}
	default:
		for i := range history {
			keep[i] = true
		}
	}
	return keep
}

func recentHistoryStartIndex(history []any, turns int) int {
	if turns <= 0 || len(history) == 0 {
		return len(history)
	}
	keep := turns * 2
	if keep >= len(history) {
		return 0
	}
	start := len(history) - keep
	for start < len(history) {
		if _, ok := history[start].(HistoryUserMessage); ok {
			break
		}
		start++
	}
	return start
}

func markToolResultHistory(keep []bool, history []any, currentToolResults []ToolResult) {
	required := make(map[string]struct{})
	addRequiredToolResultIDs(required, currentToolResults)

	for {
		before := len(required)
		for i, entry := range history {
			if keep[i] {
				addRequiredToolResultIDs(required, historyUserToolResults(entry))
			}
		}
		if len(required) == 0 {
			return
		}

		changed := false
		for i, entry := range history {
			assistant, ok := entry.(HistoryAssistantMessage)
			if !ok || !assistantHasRequiredToolUse(assistant, required) {
				continue
			}
			start := i
			if i > 0 {
				if _, ok := history[i-1].(HistoryUserMessage); ok {
					start = i - 1
				}
			}
			for j := start; j <= i; j++ {
				if !keep[j] {
					keep[j] = true
					changed = true
				}
			}
		}
		if !changed && len(required) == before {
			return
		}
	}
}

func addRequiredToolResultIDs(required map[string]struct{}, results []ToolResult) {
	for _, result := range results {
		if result.ToolUseId != "" {
			required[result.ToolUseId] = struct{}{}
		}
	}
}

func historyUserToolResults(entry any) []ToolResult {
	user, ok := entry.(HistoryUserMessage)
	if !ok || user.UserInputMessage.UserInputMessageContext == nil {
		return nil
	}
	return user.UserInputMessage.UserInputMessageContext.ToolResults
}

func assistantHasRequiredToolUse(assistant HistoryAssistantMessage, required map[string]struct{}) bool {
	for _, raw := range assistant.AssistantResponseMessage.ToolUses {
		if _, ok := required[historyToolUseID(raw)]; ok {
			return true
		}
	}
	return false
}

func historyToolUseID(raw any) string {
	switch toolUse := raw.(type) {
	case HistoryToolUse:
		return toolUse.ToolUseId
	case *HistoryToolUse:
		if toolUse != nil {
			return toolUse.ToolUseId
		}
	case map[string]any:
		if id, ok := toolUse["toolUseId"].(string); ok {
			return id
		}
		if id, ok := toolUse["tool_use_id"].(string); ok {
			return id
		}
	}
	return ""
}

func historyFromKeepMask(history []any, keep []bool) []any {
	var selected []any
	for i, entry := range history {
		if keep[i] {
			selected = append(selected, entry)
		}
	}
	return selected
}

func compactToolDescription(desc string, maxChars int) string {
	if maxChars <= 0 || len(desc) <= maxChars {
		return desc
	}
	// Truncate on a rune boundary so a multi-byte UTF-8 character is never
	// split in half (desc[maxChars] is the first dropped byte; back up while
	// it sits inside a rune).
	cut := maxChars
	for cut > 0 && !utf8.RuneStart(desc[cut]) {
		cut--
	}
	return desc[:cut]
}

// extractImagesFromContent extracts the images of an Anthropic message: its
// top-level image blocks, then the image blocks inside the content arrays of
// its tool_result blocks, each in order. The backend takes images only on the
// current message (history user messages have no images field).
func extractImagesFromContent(content any) []ImageBlock {
	var images []ImageBlock

	contentBlocks, ok := content.([]any)
	if !ok {
		return images
	}

	for _, block := range contentBlocks {
		if img, ok := imageBlockFrom(block); ok {
			images = append(images, img)
		}
	}
	for _, block := range contentBlocks {
		blockMap, ok := block.(map[string]any)
		if !ok || blockMap["type"] != "tool_result" {
			continue
		}
		items, _ := blockMap["content"].([]any)
		for _, item := range items {
			if img, ok := imageBlockFrom(item); ok {
				images = append(images, img)
			}
		}
	}

	return images
}

// imageBlockFrom converts one Anthropic base64 image block. Any other block,
// and an image without data, yields false.
func imageBlockFrom(block any) (ImageBlock, bool) {
	blockMap, ok := block.(map[string]any)
	if !ok {
		return ImageBlock{}, false
	}

	blockType, _ := blockMap["type"].(string)
	if blockType != "image" {
		return ImageBlock{}, false
	}

	source, ok := blockMap["source"].(map[string]any)
	if !ok {
		return ImageBlock{}, false
	}

	sourceType, _ := source["type"].(string)
	if sourceType != "base64" {
		return ImageBlock{}, false
	}

	mediaType, _ := source["media_type"].(string)
	data, _ := source["data"].(string)

	if data == "" {
		return ImageBlock{}, false
	}

	// Convert media type to format (e.g., "image/png" -> "png")
	format := "png" // default
	switch mediaType {
	case "image/png":
		format = "png"
	case "image/jpeg", "image/jpg":
		format = "jpeg"
	case "image/gif":
		format = "gif"
	case "image/webp":
		format = "webp"
	}

	imgBlock := ImageBlock{
		Format: format,
	}
	imgBlock.Source.Bytes = data
	return imgBlock, true
}

// resolveSchemaRefs resolves $ref references by inlining definitions from $defs.
// This must be called BEFORE stripping $defs/$ref to avoid leaving empty objects.
func resolveSchemaRefs(schema map[string]any) map[string]any {
	if schema == nil {
		return schema
	}
	// Extract $defs from the root schema
	defs, _ := schema["$defs"].(map[string]any)
	if defs == nil {
		return schema
	}
	// Resolve all refs in the schema tree
	return resolveRefs(schema, defs)
}

// resolveRefs recursively replaces {"$ref": "#/$defs/Name"} with the inlined definition.
func resolveRefs(node map[string]any, defs map[string]any) map[string]any {
	if node == nil {
		return nil
	}
	// If this node IS a $ref, resolve it
	if ref, ok := node["$ref"].(string); ok {
		// Parse "#/$defs/Name" format
		const prefix = "#/$defs/"
		if strings.HasPrefix(ref, prefix) {
			defName := ref[len(prefix):]
			if def, ok := defs[defName].(map[string]any); ok {
				// Return a copy of the definition (resolved recursively)
				return resolveRefs(copyMap(def), defs)
			}
		}
		// Unresolvable ref - return as-is (will be stripped later)
		return node
	}

	resolved := make(map[string]any, len(node))
	for k, v := range node {
		switch val := v.(type) {
		case map[string]any:
			resolved[k] = resolveRefs(val, defs)
		case []any:
			resolvedArr := make([]any, len(val))
			for i, item := range val {
				if itemMap, ok := item.(map[string]any); ok {
					resolvedArr[i] = resolveRefs(itemMap, defs)
				} else {
					resolvedArr[i] = item
				}
			}
			resolved[k] = resolvedArr
		default:
			resolved[k] = v
		}
	}
	return resolved
}

// copyMap creates a shallow copy of a map
func copyMap(m map[string]any) map[string]any {
	c := make(map[string]any, len(m))
	maps.Copy(c, m)
	return c
}

// cleanToolSchema removes JSON Schema meta-fields that Kiro/CodeWhisperer rejects.
// Fields like $schema, title, $defs are valid JSON Schema but not supported by the CW API.
// NOTE: $ref references are resolved BEFORE calling this (see resolveSchemaRefs).
func cleanToolSchema(schema map[string]any) map[string]any {
	if schema == nil {
		return schema
	}
	cleaned := make(map[string]any, len(schema))
	for k, v := range schema {
		// Skip unsupported JSON Schema meta-fields.
		switch k {
		case "$schema", "title", "$defs", "$id", "$comment", "$ref":
			continue
		}
		// Recursively clean nested objects (e.g., properties contain schemas)
		if nested, ok := v.(map[string]any); ok {
			cleaned[k] = cleanToolSchema(nested)
		} else if arr, ok := v.([]any); ok {
			// Clean arrays (e.g., anyOf, allOf, oneOf contain schema objects)
			cleanedArr := make([]any, len(arr))
			for i, item := range arr {
				if itemMap, ok := item.(map[string]any); ok {
					cleanedArr[i] = cleanToolSchema(itemMap)
				} else {
					cleanedArr[i] = item
				}
			}
			cleaned[k] = cleanedArr
		} else {
			cleaned[k] = v
		}
	}
	return cleaned
}

// maxToolNameLen is CodeWhisperer/Bedrock's hard limit on tool names. Requests
// with a longer tool name are rejected with "Improperly formed request." Claude
// Code's MCP tool names (e.g. "mcp__plugin_<server>_<server>__<tool>") routinely
// exceed this, so the proxy must sanitize them.
const maxToolNameLen = 64

// invalidToolNameChars matches characters not allowed in a CodeWhisperer tool name
// (the allowed set is [a-zA-Z0-9_-]).
var invalidToolNameChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// sanitizeToolName returns a CodeWhisperer-safe tool name: at most maxToolNameLen
// characters, all within [a-zA-Z0-9_-]. It is deterministic — the same input
// always yields the same output — so tool definitions and the tool_use names in
// conversation history stay consistent. Uniqueness for shortened names is
// preserved via an 8-hex-char hash suffix derived from the full original name.
func sanitizeToolName(name string) string {
	safe := invalidToolNameChars.ReplaceAllString(name, "_")
	if len(safe) <= maxToolNameLen {
		return safe
	}
	sum := sha256.Sum256([]byte(name))
	suffix := "_" + hex.EncodeToString(sum[:])[:8] // 9 chars, e.g. "_1a2b3c4d"
	return safe[:maxToolNameLen-len(suffix)] + suffix
}

// buildToolNameMap returns a map from sanitized tool name back to the original,
// for every tool whose name had to be changed. It is used to restore the original
// names in the model's tool_use responses so Claude Code recognizes its tools.
func buildToolNameMap(tools []AnthropicTool) map[string]string {
	if len(tools) == 0 {
		return nil
	}
	m := make(map[string]string)
	for _, t := range tools {
		if s := sanitizeToolName(t.Name); s != t.Name {
			m[s] = t.Name
		}
	}
	return m
}

// restoreToolNames rewrites sanitized tool_use names back to their originals in
// parsed SSE events, so Claude Code sees the tool names it sent. nameMap is
// sanitized->original (from buildToolNameMap).
func restoreToolNames(events []parser.SSEEvent, nameMap map[string]string) {
	if len(nameMap) == 0 {
		return
	}
	for _, e := range events {
		if e.Event != "content_block_start" {
			continue
		}
		data, ok := e.Data.(map[string]any)
		if !ok {
			continue
		}
		cb, ok := data["content_block"].(map[string]any)
		if !ok {
			continue
		}
		if cb["type"] != "tool_use" {
			continue
		}
		if name, ok := cb["name"].(string); ok {
			if orig, ok := nameMap[name]; ok {
				cb["name"] = orig
			}
		}
	}
}

func formatMeteringUsage(events []parser.MeteringEvent) string {
	if len(events) == 0 {
		return ""
	}
	total := 0.0
	for _, event := range events {
		total += event.Usage
	}
	if len(events) == 1 {
		unit := events[0].UnitPlural
		if unit == "" {
			unit = events[0].Unit
		}
		return fmt.Sprintf("Kiro metering: %.6g %s", total, unit)
	}
	return fmt.Sprintf("Kiro metering: %.6g credits across %d events", total, len(events))
}

func requestMetricsSummary(cwReq CodeWhispererRequest, reqBytes int, cfg *config.Config) string {
	advanced := config.Default().Advanced
	if cfg != nil {
		advanced = cfg.Advanced
	}
	historyMode := advanced.HistoryMode
	if historyMode == "" {
		historyMode = "full"
	}
	toolMode := advanced.ToolMode
	if toolMode == "" {
		toolMode = "full"
	}

	current := cwReq.ConversationState.CurrentMessage.UserInputMessage
	context := current.UserInputMessageContext
	convID := cwReq.ConversationState.ConversationId
	if len(convID) > 8 {
		convID = convID[:8]
	}

	// contentChars counts the content field only; tool result text is sent once,
	// in toolResults, and is counted separately.
	toolResultChars := 0
	for _, result := range context.ToolResults {
		for _, c := range result.Content {
			toolResultChars += len(c.Text)
		}
	}

	return fmt.Sprintf(
		"Request convId=%s model=%s reqBytes=%d approxInputTokens=%d historyLen=%d tools=%d toolResults=%d contentChars=%d toolResultChars=%d historyMode=%s toolMode=%s aggressiveCachePoints=%v reasoningAttached=%d reasoningBytes=%d recoveredTurns=%d deferredTools=%d",
		convID,
		logtext.Field(current.ModelId, loggedHeaderLimit),
		reqBytes,
		reqBytes/4,
		len(cwReq.ConversationState.History),
		len(context.Tools),
		len(context.ToolResults),
		len(current.Content),
		toolResultChars,
		historyMode,
		toolMode,
		advanced.AggressiveCachePoints,
		cwReq.reasoning.turns,
		cwReq.reasoning.bytes,
		cwReq.recoveredTurns,
		cwReq.deferredTools,
	)
}

// consumerProfileArn is Kiro's shared CodeWhisperer profile for individual
// (social-auth) subscriptions: GitHub / Google / Builder ID. IdC/Enterprise
// users must use their own account-specific profile instead.
const consumerProfileArn = "arn:aws:codewhisperer:us-east-1:699475941385:profile/EHGA3GRVQMUK"

// kiroProfileFilePaths returns the candidate paths to Kiro IDE's stored profile.json.
func kiroProfileFilePaths() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	rel := filepath.Join("Kiro", "User", "globalStorage", "kiro.kiroagent", "profile.json")
	return []string{
		filepath.Join(home, "AppData", "Roaming", rel),             // Windows
		filepath.Join(home, "Library", "Application Support", rel), // macOS
		filepath.Join(home, ".config", rel),                        // Linux
	}
}

// readKiroProfileArn reads the profileArn that Kiro IDE itself selected, from its
// globalStorage. This is the authoritative source (exactly the profile Kiro uses),
// so it is preferred over API discovery. Returns "" if not found.
func readKiroProfileArn() string {
	for _, p := range kiroProfileFilePaths() {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var prof struct {
			Arn string `json:"arn"`
		}
		if json.Unmarshal(data, &prof) == nil && prof.Arn != "" {
			return prof.Arn
		}
	}
	return ""
}

// arnAccount extracts the AWS account id from an ARN
// (arn:partition:service:region:ACCOUNT:resource). Returns "" if malformed.
func arnAccount(arn string) string {
	parts := strings.Split(arn, ":")
	if len(parts) < 5 {
		return ""
	}
	return parts[4]
}

// kiroProfile is one entry from the ListAvailableProfiles API.
type kiroProfile struct {
	Arn             string `json:"arn"`
	ProfileName     string `json:"profileName"`
	IdentityDetails struct {
		SsoIdentityDetails struct {
			OidcClientId string `json:"oidcClientId"`
		} `json:"ssoIdentityDetails"`
	} `json:"identityDetails"`
}

// profilesHTTPError is a ListAvailableProfiles answer other than 200.
type profilesHTTPError struct {
	Status int
	Body   string
}

func (e *profilesHTTPError) Error() string {
	return fmt.Sprintf("ListAvailableProfiles status %d: %s", e.Status, e.Body)
}

// fetchProfilesFromAPI calls ListAvailableProfiles. An empty list with a nil
// error means Kiro answered 200 with no profiles. Any other outcome is an
// error: *profilesHTTPError for a non-200 answer, otherwise the network or
// decoding error.
func fetchProfilesFromAPI(accessToken string) ([]kiroProfile, error) {
	cfg := config.Get()
	endpoint := cfg.Advanced.ProfilesEndpoint
	if endpoint == "" {
		return nil, errors.New("no profiles endpoint configured")
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewBufferString("{}"))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", kiroide.UserAgent())

	client := &http.Client{Timeout: cfg.Network.HTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &profilesHTTPError{Status: resp.StatusCode, Body: string(body)}
	}
	var r struct {
		Profiles []kiroProfile `json:"profiles"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("parse ListAvailableProfiles response: %w", err)
	}
	return r.Profiles, nil
}

// selectProfileArn picks the best profile ARN from the available list:
//   - exactly one profile -> use it
//   - multiple -> the profile whose account matches its own SSO oidcClientId
//     account (the org/enterprise profile living in the identity-center account)
//   - otherwise -> "" (ambiguous: never guess, since a wrong profile breaks
//     model access)
func selectProfileArn(profiles []kiroProfile) string {
	if len(profiles) == 1 {
		return profiles[0].Arn
	}
	var matches []string
	for _, p := range profiles {
		ssoAcct := arnAccount(p.IdentityDetails.SsoIdentityDetails.OidcClientId)
		if ssoAcct != "" && ssoAcct == arnAccount(p.Arn) {
			matches = append(matches, p.Arn)
		}
	}
	if len(matches) == 1 {
		return matches[0]
	}
	return ""
}

// discoverProfile finds the user's CodeWhisperer profile ARN: first from Kiro
// IDE's stored profile (authoritative), then via the ListAvailableProfiles API
// with a conservative selection. The result carries the ARN ("" if none can be
// determined safely) and, when there is none, why.
func discoverProfile(token TokenData, now time.Time) profileDiscovery {
	// Kiro IDE's stored profile belongs to whoever is signed into the IDE,
	// which may or may not be this bearer's user. It is only trusted for the
	// launched identity and only when the API, asked with this very bearer,
	// lists that same profile. If the API cannot answer (error, empty list)
	// the ARN stays unresolved and discovery runs again on the next read: a
	// profile of someone else must never be persisted as this user's. A
	// fallback identity never borrows the IDE's profile.
	profiles, err := fetchProfilesFromAPI(token.AccessToken)
	if err != nil {
		return profileDiscovery{Outcome: discoveryFailed, Err: err}
	}
	if profile.Active() == profile.Name() {
		if arn := readKiroProfileArn(); arn != "" {
			for _, p := range profiles {
				if p.Arn == arn {
					return profileDiscovery{Outcome: discoveryFound, Arn: arn, Profiles: profiles}
				}
			}
		}
	}
	if len(profiles) == 0 {
		// An expired access token also gets 200 with an empty list, so only a
		// live one proves the identity has no profile.
		if !accessTokenLive(token, now) {
			return profileDiscovery{Outcome: discoveryUnverified}
		}
		return profileDiscovery{Outcome: discoveryNoProfile}
	}
	if arn := selectProfileArn(profiles); arn != "" {
		return profileDiscovery{Outcome: discoveryFound, Arn: arn, Profiles: profiles}
	}
	return profileDiscovery{Outcome: discoveryAmbiguous, Profiles: profiles}
}

// discoveryOutcome says how a profile discovery ended.
type discoveryOutcome int

const (
	discoveryFound      discoveryOutcome = iota // a profile was selected
	discoveryNoProfile                          // 200, empty list, live access token
	discoveryUnverified                         // 200, empty list, token not proven live
	discoveryAmbiguous                          // several profiles, none selectable
	discoveryFailed                             // HTTP error or network failure
)

// profileDiscovery is the result of discoverProfile.
type profileDiscovery struct {
	Outcome  discoveryOutcome
	Arn      string
	Profiles []kiroProfile
	Err      error
}

// Notice is the message the user should see for this outcome, "" when a
// profile was found. startUrl names the portal in the no-profile message.
func (d profileDiscovery) Notice(startUrl string) string {
	switch d.Outcome {
	case discoveryNoProfile:
		return diagnostics.NoProfileNotice(startUrl)
	case discoveryUnverified:
		return diagnostics.UnverifiedProfilesNotice()
	case discoveryAmbiguous:
		names := make([]string, 0, len(d.Profiles))
		for _, p := range d.Profiles {
			if p.ProfileName != "" {
				names = append(names, p.ProfileName)
			} else {
				names = append(names, p.Arn)
			}
		}
		return diagnostics.AmbiguousProfilesNotice(names)
	case discoveryFailed:
		var httpErr *profilesHTTPError
		if errors.As(d.Err, &httpErr) {
			return diagnostics.DiscoveryFailedNotice(httpErr.Status, httpErr.Body, nil) + diagnostics.DiscoveryRetryTail
		}
		return diagnostics.DiscoveryFailedNotice(0, "", d.Err) + diagnostics.DiscoveryRetryTail
	}
	return ""
}

// accessTokenLive reports whether the access token is known to be unexpired
// (diagnostics.TokenLive, the rule doctor and the credits line share).
func accessTokenLive(token TokenData, now time.Time) bool {
	return diagnostics.TokenLive(token.ExpiresAt, now)
}

// requestProfileArn is the profileArn a request made with token carries.
//
// The Kiro backend associates each request with a CodeWhisperer profile. For
// IdC/Enterprise users the correct profile is account-specific and is
// discovered + persisted on the token (see discoverProfile). Sending the
// WRONG profile is worse than sending none — it 403s or silently loses model
// access — so we never blindly fall back to the shared consumer profile for
// IdC. Social auth (GitHub/Google/Builder ID) uses the shared consumer profile.
func requestProfileArn(token TokenData) string {
	switch {
	case token.ProfileArn != "":
		return token.ProfileArn
	case token.AuthMethod != "IdC":
		return consumerProfileArn
	default:
		// IdC with no discovered profile: omit (works for tokens the backend
		// doesn't yet require a profile for).
		return ""
	}
}

// buildCodeWhispererRequest builds a CodeWhisperer request from an Anthropic request
func buildCodeWhispererRequest(anthropicReq AnthropicRequest, token TokenData) CodeWhispererRequest {
	cwReq := CodeWhispererRequest{}
	cwReq.scope = responseScope(anthropicReq)
	cwReq.ProfileArn = requestProfileArn(token)
	cfg := config.Get()
	kiroModel := getKiroModelID(anthropicReq.Model)
	historyMode := cfg.Advanced.HistoryMode
	if historyMode == "" {
		historyMode = "full"
	}
	toolMode := cfg.Advanced.ToolMode
	if toolMode == "" {
		toolMode = "full"
	}
	cwReq.ConversationState.ChatTriggerType = "MANUAL"
	cwReq.ConversationState.AgentTaskType = "vibe"
	// conversationId selection.
	//
	// By default, derive a stable conversationId from Claude Code's per-session
	// UUID in metadata.user_id. Current Kiro IDE uses its chatSessionId as the
	// conversationId and reuses it across turns while still sending prior turns in
	// history. Users can disable this for the older proxy behavior of one fresh
	// random UUID per request.
	_, sessionKey := extractSessionID(anthropicReq.Metadata)
	if cfg.Advanced.StableConversationID && sessionKey != "" {
		cwReq.ConversationState.ConversationId = stableConversationID(sessionKey)
	} else {
		cwReq.ConversationState.ConversationId = generateUUID()
	}
	cwReq.AdditionalModelRequestFields = buildAdditionalModelRequestFields(kiroModel, anthropicReq, cfg.Advanced)
	if envState := parseEnvState(anthropicReq.System); envState != nil {
		cwReq.ConversationState.CurrentMessage.UserInputMessage.UserInputMessageContext.EnvState = envState
	}

	cwReq.ConversationState.CurrentMessage.UserInputMessage.Content = getMessageContentForToolMode(anthropicReq.Messages[len(anthropicReq.Messages)-1].Content, toolMode)
	cwReq.ConversationState.CurrentMessage.UserInputMessage.ModelId = kiroModel
	cwReq.ConversationState.CurrentMessage.UserInputMessage.Origin = "AI_EDITOR"
	// Process tools information
	// CodeWhisperer has limits: ~10KB per tool description, ~90 tools max (~260KB body limit)
	const maxToolDescLength = 10000
	maxTools := cfg.Network.MaxToolsPerRequest
	if maxTools < 1 {
		maxTools = 85
	}
	if len(anthropicReq.Tools) > 0 && toolMode != "none_text" {
		var tools []CodeWhispererTool
		toolsToProcess := anthropicReq.Tools
		if cfg.Advanced.ToolSearch {
			// Before the limit below, so deferred tools never push a real one out.
			toolsToProcess, cwReq.deferredTools = withoutDeferredTools(toolsToProcess, anthropicReq.Messages)
		}
		if len(toolsToProcess) > maxTools {
			// Silently truncate - logged by caller if logger is available
			toolsToProcess = toolsToProcess[:maxTools]
		}
		for _, tool := range toolsToProcess {
			// Truncate long descriptions to avoid 400 errors
			desc := tool.Description
			if len(desc) > maxToolDescLength {
				desc = desc[:maxToolDescLength] + "...(truncated)"
			}
			if toolMode == "compact" {
				desc = compactToolDescription(desc, cfg.Advanced.ToolCompactMaxChars)
			}
			// Clean the input schema: remove fields that Kiro/CodeWhisperer rejects
			// ($schema, title, $defs are JSON Schema meta-fields not supported by CW)
			// First resolve $ref references by inlining $defs, then clean meta-fields
			resolvedSchema := resolveSchemaRefs(tool.InputSchema)
			cleanedSchema := cleanToolSchema(resolvedSchema)
			cwTool := CodeWhispererTool{
				ToolSpecification: &ToolSpecification{
					// CodeWhisperer rejects tool names longer than 64 chars; sanitize
					// (deterministically) so long MCP names don't break the whole request.
					Name:        sanitizeToolName(tool.Name),
					Description: desc,
					InputSchema: InputSchema{Json: cleanedSchema},
				},
			}
			tools = append(tools, cwTool)
			// Enforce the backend tool-array limit on TOTAL emitted entries. The
			// up-front truncation only counts source tools; cachePoint entries are
			// added here, so without this the array (tools + cachePoints) could
			// exceed maxTools (~90 max / ~260KB body limit).
			if len(tools) >= maxTools {
				break
			}
			// Mirror Anthropic cache_control: emit a Kiro cachePoint entry right
			// after a tool that carried a cache breakpoint, so the backend can
			// cache the preceding tool definitions instead of re-ingesting them.
			// Only add it if there's still room under the limit.
			if (tool.CacheControl != nil || cfg.Advanced.AggressiveCachePoints) && len(tools) < maxTools {
				tools = append(tools, CodeWhispererTool{CachePoint: &CachePoint{Type: "default"}})
			}
		}
		cwReq.ConversationState.CurrentMessage.UserInputMessage.UserInputMessageContext.Tools = tools
	}

	// Extract images and tool_results from the current message
	var currentToolResults []ToolResult
	if len(anthropicReq.Messages) > 0 {
		lastMsg := anthropicReq.Messages[len(anthropicReq.Messages)-1]
		images := extractImagesFromContent(lastMsg.Content)
		if len(images) > 0 {
			cwReq.ConversationState.CurrentMessage.UserInputMessage.Images = images
		}
		// If the current message contains tool_result blocks, extract them
		if toolMode != "none_text" {
			toolResults := getMessageToolResults(lastMsg.Content)
			if len(toolResults) > 0 {
				currentToolResults = toolResults
				cwReq.ConversationState.CurrentMessage.UserInputMessage.UserInputMessageContext.ToolResults = toolResults
			}
		}
	}

	// Build conversation history
	// Process system messages or regular history messages
	if len(anthropicReq.System) > 0 || len(anthropicReq.Messages) > 1 {
		var history []any

		// Add each system message as a separate history entry

		assistantDefaultMsg := HistoryAssistantMessage{}
		assistantDefaultMsg.AssistantResponseMessage.Content = getMessageContent("I will follow these instructions")
		assistantDefaultMsg.AssistantResponseMessage.ToolUses = make([]any, 0)

		if len(anthropicReq.System) > 0 {
			for _, sysMsg := range anthropicReq.System {
				userMsg := HistoryUserMessage{}
				userMsg.UserInputMessage.Content = sysMsg.Text
				userMsg.UserInputMessage.ModelId = kiroModel
				userMsg.UserInputMessage.Origin = "AI_EDITOR"
				history = append(history, userMsg)
				history = append(history, assistantDefaultMsg)
			}
		}

		// Process regular message history with full tool use/result support.
		// Claude Code does NOT guarantee strict user/assistant alternation: it may
		// interleave a role:"system" message (e.g. injected reminders) between a
		// user turn and the assistant's tool_use. CodeWhisperer requires (a)
		// alternating user/assistant turns and (b) that every tool_result's
		// tool_use_id has a matching tool_use in a PRIOR assistant turn. The old
		// loop paired user→assistant via lookahead, so an interposed system message
		// caused the assistant tool_use to be silently dropped — and the matching
		// tool_result then failed with "Improperly formed request".
		//
		// We instead handle each message by role and emit through a helper that
		// inserts a synthetic filler turn whenever two same-role turns would be
		// adjacent, so an assistant tool_use is never dropped.
		defaultUserMsg := HistoryUserMessage{}
		defaultUserMsg.UserInputMessage.Content = "Continue."
		defaultUserMsg.UserInputMessage.ModelId = kiroModel
		defaultUserMsg.UserInputMessage.Origin = "AI_EDITOR"

		lastRole := ""
		if len(history) > 0 {
			lastRole = "assistant" // the system-array block above ends on an assistant turn
		}
		emit := func(role string, entry any) {
			if lastRole == role {
				// Keep user/assistant strictly alternating.
				if role == "user" {
					history = append(history, assistantDefaultMsg)
				} else {
					history = append(history, defaultUserMsg)
				}
			}
			history = append(history, entry)
			lastRole = role
		}

		// All messages except the last one (the last is the current message).
		// assistantTurn is the position of the next assistant message among
		// the request's assistant messages: part of its reasoning store key.
		assistantTurn := 0
		for i := 0; i < len(anthropicReq.Messages)-1; i++ {
			msg := anthropicReq.Messages[i]

			if msg.Role == "assistant" {
				assistantMsg := HistoryAssistantMessage{}
				assistantMsg.AssistantResponseMessage.Content = sanitizeHistoryContent(getMessageContentForToolMode(msg.Content, toolMode))

				toolUses := getMessageToolUses(msg.Content)
				if toolMode != "none_text" && len(toolUses) > 0 {
					tuAny := make([]any, len(toolUses))
					for j, tu := range toolUses {
						tuAny[j] = tu
					}
					assistantMsg.AssistantResponseMessage.ToolUses = tuAny
				} else {
					assistantMsg.AssistantResponseMessage.ToolUses = make([]any, 0)
				}
				scope := cwReq.scope
				scope.turn = assistantTurn
				assistantMsg.turnKeys = scope.keys(historyToolUseIDs(toolUses), assistantTurnText(msg.Content))
				assistantTurn++
				emit("assistant", assistantMsg)
				continue
			}

			// "user", "system", or any other role -> treated as a user turn.
			userMsg := HistoryUserMessage{}
			userMsg.UserInputMessage.Content = sanitizeHistoryContent(getMessageContentForToolMode(msg.Content, toolMode))
			userMsg.UserInputMessage.ModelId = kiroModel
			userMsg.UserInputMessage.Origin = "AI_EDITOR"

			if toolMode != "none_text" {
				if toolResults := getMessageToolResults(msg.Content); len(toolResults) > 0 {
					userMsg.UserInputMessage.UserInputMessageContext = &HistoryUserContext{
						ToolResults: toolResults,
					}
				}
			}
			emit("user", userMsg)
		}

		cfgCopy := cfg.Advanced
		cfgCopy.HistoryMode = historyMode
		systemPrefix := 2 * len(anthropicReq.System) // user+assistant pair per system message
		cwReq.ConversationState.History = applyHistoryModeWithToolResultProtection(history, cfgCopy, currentToolResults, systemPrefix)

		// Give the backend its own reasoning back on the turns that remain.
		// In none_text mode the history holds tool calls as text, not what the
		// reasoning was signed with, so nothing is attached there.
		if toolMode != "none_text" {
			cwReq.reasoning = attachReasoning(cwReq.ConversationState.History, kiroModel, cfg.Advanced.ReasoningHistoryMaxBytes, cfg.Advanced.ReasoningHistoryMaxBlocks)
		}
	}

	return cwReq
}

func main() {
	// Keep the installed /models slash command in sync whenever the live model
	// set changes (fires on the first fetch and on every subsequent change).
	modelCatalog.SetOnChange(updateModelsDoc)

	var err error
	os.Args, err = normalizeRunInvocation(os.Args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	if len(os.Args) < 2 {
		// No arguments - launch TUI
		runTUI()
		return
	}

	command := os.Args[1]

	switch command {
	case "login":
		var config *LoginConfig

		// --no-browser prints the sign-in URL instead of opening the default
		// browser: needed to log a second identity in from a private window
		// while the default browser is signed in as the first one.
		os.Args = extractNoBrowserFlag(os.Args)

		// If no method specified, show interactive menu or use saved config
		if len(os.Args) == 2 {
			savedConfig, err := readLoginConfig()
			// Only offer to reuse saved config if there's also a valid token
			// (meaning the previous login completed successfully)
			if err == nil && savedConfig.Method != "" && hasValidToken() {
				// Has saved config AND valid token - show details and ask to confirm
				methodDesc := savedConfig.Method
				if savedConfig.Method == "idc" && savedConfig.StartUrl != "" {
					methodDesc = fmt.Sprintf("%s (%s, %s)", savedConfig.Method, savedConfig.StartUrl, savedConfig.Region)
				}
				fmt.Printf("Last login: %s\n", methodDesc)

				confirmPrompt := promptui.Prompt{
					Label:     "Use saved settings",
					IsConfirm: true,
				}
				_, err := confirmPrompt.Run()
				if err == nil {
					config = savedConfig
				} else {
					// User said no, show interactive menu
					config = interactiveLogin()
				}
			} else {
				// No saved config OR no valid token - show interactive menu
				config = interactiveLogin()
			}

			// Save the config for future use
			if err := saveLoginConfig(config); err != nil {
				fmt.Printf("Warning: Failed to save login config: %v\n", err)
			}
		} else {
			// Method specified via CLI args, parse and save it
			method := strings.ToLower(os.Args[2])
			config = &LoginConfig{Method: method}

			if method == "idc" {
				if len(os.Args) < 4 {
					// No URL provided, launch interactive IdC login
					config = interactiveIdCLogin()
				} else {
					config.StartUrl = normalizeStartUrl(os.Args[3])
					config.Region = "us-east-1"
					if len(os.Args) > 4 {
						config.Region = os.Args[4]
					}
				}
			}

			// Save the config for future use
			if err := saveLoginConfig(config); err != nil {
				fmt.Printf("Warning: Failed to save login config: %v\n", err)
			}
		}

		// Execute login based on config
		switch config.Method {
		case "github":
			loginSocial("Github")
		case "google":
			loginSocial("Google")
		case "builderid":
			loginIdC("BuilderId", "https://view.awsapps.com/start", "us-east-1")
		case "idc":
			if config.StartUrl == "" {
				fmt.Println("Error: No start URL configured for idc method")
				fmt.Println("Usage: claude2kiro login idc <start-url> [region]")
				os.Exit(1)
			}
			region := config.Region
			if region == "" {
				region = "us-east-1"
			}
			loginIdC("Enterprise", config.StartUrl, region)
		default:
			fmt.Printf("Unknown login method: %s\n", config.Method)
			fmt.Println("Use: github, google, builderid, or idc <start-url>")
			os.Exit(1)
		}
	case "read":
		readToken()
	case "refresh":
		refreshToken()
	case "export":
		exportEnvVars(os.Args[2:])
	case "claude":
		setClaude()
	case "disable", "unconfigure":
		msg := cmd.UnconfigureCmd()
		if status, ok := msg.(cmd.StatusMsg); ok {
			if status.IsError {
				fmt.Fprintln(os.Stderr, status.Message)
				os.Exit(1)
			}
			fmt.Println(status.Message)
			return
		}
		fmt.Println(msg)
	case "run":
		runClaudeWithProxy()
	case "server":
		port := "8080" // Default port
		if len(os.Args) > 2 {
			port = os.Args[2]
		}
		// Refresh token on startup if expired
		if tok, err := getToken(); err == nil && tok.ExpiresAt != "" {
			if expiresAt, err := time.Parse(time.RFC3339, tok.ExpiresAt); err == nil && time.Until(expiresAt) < 5*time.Minute {
				fmt.Fprintf(os.Stderr, "Token expired or expiring soon, refreshing...\n")
				if err := tryRefreshToken(); err != nil {
					fmt.Fprintf(os.Stderr, "Token refresh failed: %v\nRun 'claude2kiro login' to re-authenticate.\n", err)
					os.Exit(1)
				}
				fmt.Fprintf(os.Stderr, "Token refreshed successfully.\n")
			}
		}
		// Use logged server (same handlers as TUI) for observability
		cfg := config.Get()
		srvLg := logger.NewLogger(cfg.Logging.MaxEntries)
		if cfg.Logging.Enabled {
			logDir := config.ExpandPath(cfg.Logging.Directory)
			if err := srvLg.EnableFileLogging(logDir); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to enable file logging: %v\n", err)
			} else {
				fmt.Fprintf(os.Stderr, "Logging to %s\n", logDir)
			}
		}
		startServerWithLogger(port, srvLg)
	case "migrate-logs":
		dateFilter := ""
		if len(os.Args) > 2 {
			dateFilter = os.Args[2]
		}
		if err := cmd.MigrateLogs(dateFilter); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "remote":
		remoteConnect()
	case "test":
		testProxy()
	case "models":
		printModels()
	case "agents":
		session := ""
		if len(os.Args) > 2 {
			session = os.Args[2]
		}
		printAgents(session)
	case "resolve":
		printResolve()
	case "update":
		selfUpdate()
	case "logout":
		logout()
	case "credits":
		// `credits --web` opens the live auto-refreshing dashboard in a browser
		// instead of printing a one-shot snapshot.
		if len(os.Args) > 2 && (os.Args[2] == "--web" || os.Args[2] == "-w") {
			openCreditsDashboard()
			return
		}
		// `credits --all` prints every identity the proxy can fall back to
		// (the launched profile plus auth.fallback_profiles), so the reserve
		// is visible before the primary pool runs dry.
		if len(os.Args) > 2 && (os.Args[2] == "--all" || os.Args[2] == "-a") {
			if !printAllIdentitiesCredits() {
				os.Exit(1)
			}
			return
		}
		info := cmd.GetCreditsInfo()
		if info.Error != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", info.Error)
			os.Exit(1)
		}
		printCreditsInfo(info)
	case "desktop":
		launchDesktop()
	case "doctor":
		runDoctor(os.Args[2:])
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Printf("Unknown command: %s\n", command)
		printUsage()
		os.Exit(1)
	}
}

// normalizeRunInvocation accepts resume-first syntax while keeping the
// established command-first form intact:
//
//	claude2kiro --resume <session-id> run [claude args...]
//	claude2kiro --resume=<session-id> run [claude args...]
//
// Internally it becomes `claude2kiro run --resume <session-id> ...`, so the
// existing run path forwards the Claude flags unchanged.
func normalizeRunInvocation(args []string) ([]string, error) {
	if len(args) < 2 {
		return args, nil
	}
	usage := fmt.Errorf("usage: claude2kiro --resume <session-id> run [claude args...]")
	var session string
	var rest []string
	switch {
	case args[1] == "--resume":
		if len(args) < 4 || args[3] != "run" {
			return nil, usage
		}
		session, rest = args[2], args[4:]
	case strings.HasPrefix(args[1], "--resume="):
		if len(args) < 3 || args[2] != "run" {
			return nil, usage
		}
		session, rest = strings.TrimPrefix(args[1], "--resume="), args[3:]
	default:
		return args, nil
	}
	if session == "" {
		return nil, usage
	}

	normalized := make([]string, 0, len(rest)+4)
	normalized = append(normalized, args[0], "run", "--resume", session)
	normalized = append(normalized, rest...)
	return normalized, nil
}

// ensureClaudeConfig seeds ~/.claude.json so Claude Code works through the
// proxy without an Anthropic account or first-run wizard:
//   - approves the proxy API key (skips the "Detected a custom API key" prompt)
//   - marks onboarding as completed (skips the theme/login wizard on machines
//     that have never run Claude Code)
//   - stubs an API-key-primary account when no real claude.ai login exists
//
// Non-destructive: existing values (a real oauthAccount, other approved keys)
// are never overwritten, and the file is created when missing.
//
// ensureClaudeConfig is the best-effort wrapper used on launch paths;
// setClaude surfaces the error to the user instead.
func ensureClaudeConfig() {
	if err := seedClaudeConfig(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not update ~/.claude.json: %v\n", err)
	}
}

func seedClaudeConfig() error {
	claudePath := claudeStateFile()
	if claudePath == "" {
		return fmt.Errorf("could not locate .claude.json")
	}
	var cfg map[string]any

	if data, err := os.ReadFile(claudePath); err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			// An existing but unparseable file must not be treated as a virgin
			// machine — rewriting it could destroy a real claude.ai login.
			return fmt.Errorf("~/.claude.json exists but can't be parsed (%v) — leaving it untouched", err)
		}
	}
	if cfg == nil {
		cfg = make(map[string]any)
	}

	changed := false

	// Claude Code uses the last 20 chars of ANTHROPIC_API_KEY to identify it
	const proxyKeyTail = exportProxyAPIKey // our ANTHROPIC_API_KEY value (< 20 chars, used as-is)

	// Get or create customApiKeyResponses.approved
	responses, _ := cfg["customApiKeyResponses"].(map[string]any)
	if responses == nil {
		responses = make(map[string]any)
	}

	approved, _ := responses["approved"].([]any)
	hasKey := false
	for _, v := range approved {
		if s, ok := v.(string); ok && s == proxyKeyTail {
			hasKey = true
			break
		}
	}
	if !hasKey {
		responses["approved"] = append(approved, proxyKeyTail)
		cfg["customApiKeyResponses"] = responses
		changed = true
	}

	// Virgin machine: skip the first-run onboarding/login wizard entirely.
	if v, _ := cfg["hasCompletedOnboarding"].(bool); !v {
		cfg["hasCompletedOnboarding"] = true
		changed = true
	}
	if v, _ := cfg["hasSeenApiKeyPrompt"].(bool); !v {
		cfg["hasSeenApiKeyPrompt"] = true
		changed = true
	}
	// Stub an API-key-primary account only when there is no account at all, so
	// a real claude.ai login is never clobbered. The claude2kiro marker lets
	// `claude2kiro disable` identify and undo exactly this.
	if _, ok := cfg["oauthAccount"]; !ok {
		cfg["oauthAccount"] = map[string]any{
			"type":                "api_key",
			"isMaxSubscription":   false,
			"isApiKeyPrimaryAuth": true,
		}
		cfg["claude2kiro"] = true
		if _, ok := cfg["primaryAccountUuid"]; !ok {
			cfg["primaryAccountUuid"] = "claude2kiro-local"
		}
		changed = true
	}

	if !changed {
		return nil
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(claudePath, data, 0600)
}

// promptYesNo asks a [Y/n] question on stdin; pressing Enter means yes. With
// no human attached (piped/closed stdin, CI) it declines — install prompts
// gate remote-script execution and must never auto-approve unattended.
func promptYesNo(question string) bool {
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		fmt.Fprintf(os.Stderr, "%s — declined (non-interactive session).\n", question)
		return false
	}
	fmt.Print(question + " [Y/n]: ")
	reader := bufio.NewReader(os.Stdin)
	ans, err := reader.ReadString('\n')
	ans = strings.ToLower(strings.TrimSpace(ans))
	if err != nil && ans == "" {
		return false
	}
	return ans != "n" && ans != "no"
}

// findClaudeBinary locates the Claude Code executable. On Windows the native
// installer locations are checked FIRST: a PATH lookup there can resolve to a
// .cmd/.bat shim (npm wrapper, or a stale user-made script such as
// ~/bin/claude.cmd) that is not the real CLI and breaks non-interactive
// launches. LookPath is still the fallback so npm-only installs keep working.
func findClaudeBinary() (string, error) {
	homeDir, homeErr := os.UserHomeDir()
	if runtime.GOOS == "windows" && homeErr == nil {
		candidates := []string{filepath.Join(homeDir, ".local", "bin", "claude.exe")}
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			candidates = append(candidates, filepath.Join(v, "Microsoft", "WindowsApps", "claude.exe"))
		}
		for _, c := range candidates {
			if ok, _ := FileExists(c); ok {
				return c, nil
			}
		}
	}
	if p, err := exec.LookPath("claude"); err == nil {
		return p, nil
	}
	if homeErr != nil {
		return "", fmt.Errorf("'claude' not found in PATH")
	}
	var candidates []string
	if runtime.GOOS == "windows" {
		if v := os.Getenv("APPDATA"); v != "" {
			// npm shim — a batch file; launch sites use exec.Command, which
			// runs .cmd via cmd.exe (os.StartProcess could not).
			candidates = append(candidates, filepath.Join(v, "npm", "claude.cmd"))
		}
	} else {
		candidates = []string{
			filepath.Join(homeDir, ".local", "bin", "claude"),
			"/usr/local/bin/claude",
		}
	}
	for _, c := range candidates {
		if ok, _ := FileExists(c); ok {
			return c, nil
		}
	}
	return "", fmt.Errorf("'claude' not found in PATH")
}

// hasSavedModel reports whether the active profile's settings.json pins a model.
func hasSavedModel() bool {
	dir := claudeConfigDir()
	if dir == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		return false
	}
	var s map[string]any
	if json.Unmarshal(data, &s) != nil {
		return false
	}
	v, _ := s["model"].(string)
	return strings.TrimSpace(v) != ""
}

// resolveProfileDir returns the Claude Code config directory named by the
// advanced.profile config option: a bare name maps to ~/.claude-profiles/<name>,
// an absolute path is used as-is. "" when the option is unset.
func resolveProfileDir() string {
	return resolveProfileDirFor(config.Get())
}

// resolveProfileDirFor is resolveProfileDir for a given configuration.
func resolveProfileDirFor(cfg *config.Config) string {
	name := strings.TrimSpace(cfg.Advanced.Profile)
	if name == "" {
		return ""
	}
	if filepath.IsAbs(name) {
		return name
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(homeDir, ".claude-profiles", name)
}

// claudeConfigDir returns the Claude Code config directory to operate on:
// $CLAUDE_CONFIG_DIR when set (isolated profile), else the advanced.profile
// config option when set, else ~/.claude.
func claudeConfigDir() string {
	return claudeConfigDirFor(config.Get())
}

// claudeConfigDirFor is claudeConfigDir for a given configuration.
func claudeConfigDirFor(cfg *config.Config) string {
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
		return v
	}
	if v := resolveProfileDirFor(cfg); v != "" {
		return v
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(homeDir, ".claude")
}

// claudeStateFile returns the path of Claude Code's .claude.json state file.
// With $CLAUDE_CONFIG_DIR set (or advanced.profile configured) the state file
// lives inside that directory; otherwise it sits at ~/.claude.json (NOT inside
// ~/.claude).
func claudeStateFile() string {
	return claudeStateFileFor(config.Get())
}

// claudeStateFileFor is claudeStateFile for a given configuration.
func claudeStateFileFor(cfg *config.Config) string {
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
		return filepath.Join(v, ".claude.json")
	}
	if v := resolveProfileDirFor(cfg); v != "" {
		return filepath.Join(v, ".claude.json")
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(homeDir, ".claude.json")
}

// ensureClaudeCodeInstalled returns the path to the Claude Code CLI, offering
// to install it when missing. Windows prefers winget (Anthropic.ClaudeCode is
// a native build — no Node.js needed), then Anthropic's install script, then
// npm. Unix uses the install script, then npm.
func ensureClaudeCodeInstalled() (string, error) {
	if p, err := findClaudeBinary(); err == nil {
		return p, nil
	}

	fmt.Println("Claude Code ('claude') is not installed on this machine.")
	if !promptYesNo("Install it now?") {
		return "", fmt.Errorf("'claude' not found and install declined — install it from https://claude.com/claude-code")
	}

	var installers []*exec.Cmd
	if runtime.GOOS == "windows" {
		if _, err := exec.LookPath("winget"); err == nil {
			installers = append(installers, exec.Command("winget", "install", "--id", "Anthropic.ClaudeCode",
				"-e", "--accept-package-agreements", "--accept-source-agreements"))
		}
		installers = append(installers, exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass",
			"-Command", "irm https://claude.ai/install.ps1 | iex"))
	} else {
		installers = append(installers, exec.Command("sh", "-c", "curl -fsSL https://claude.ai/install.sh | bash"))
	}
	if _, err := exec.LookPath("npm"); err == nil {
		installers = append(installers, exec.Command("npm", "install", "-g", "@anthropic-ai/claude-code"))
	}

	for _, install := range installers {
		fmt.Printf("Installing Claude Code: %s\n", strings.Join(install.Args, " "))
		install.Stdin, install.Stdout, install.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := install.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "Installer failed: %v — trying next method.\n", err)
			continue
		}
		if p, err := findClaudeBinary(); err == nil {
			fmt.Printf("Claude Code installed: %s\n", p)
			return p, nil
		}
		// Installed somewhere this process can't see (stale PATH).
		return "", fmt.Errorf("Claude Code was installed but isn't visible in this terminal yet — open a new terminal and re-run")
	}
	return "", fmt.Errorf("could not install Claude Code automatically — install it from https://claude.com/claude-code and re-run")
}

// injectKiroChangelog writes Kiro proxy info to Claude Code's changelog cache.
// Claude Code reads ~/.claude/cache/changelog.md and shows entries for versions
// newer than lastReleaseNotesSeen. We prepend a section with the CURRENT Claude
// Code version so it displays once on first Kiro session, then Claude Code
// updates lastReleaseNotesSeen and it won't show again until next CC update.
//
//go:embed plugin/.claude-plugin/plugin.json plugin/commands/*.md .claude-plugin/marketplace.json
var pluginFS embed.FS

// installPlugin installs or updates the kiro-proxy Claude Code plugin.
// It creates a local marketplace for claude2kiro, copies the files there,
// and registers the plugin globally so Claude Code loads it.
func installPlugin() {
	configDir := claudeConfigDir()
	if configDir == "" {
		return
	}

	marketplaceDir := filepath.Join(configDir, "plugins", "marketplaces", "claude2kiro")
	pluginSourceDir := filepath.Join(marketplaceDir, "kiro-proxy")
	cacheDir := filepath.Join(configDir, "plugins", "cache", "claude2kiro", "kiro-proxy", menu.Version)

	// Write plugin files to both marketplace and cache directories
	for _, dir := range []string{pluginSourceDir, cacheDir} {
		os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0755)
		os.MkdirAll(filepath.Join(dir, "commands"), 0755)

		entries, err := pluginFS.ReadDir("plugin/commands")
		if err != nil {
			continue
		}

		// Copy plugin.json
		if data, err := pluginFS.ReadFile("plugin/.claude-plugin/plugin.json"); err == nil {
			os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), data, 0644)
		}

		// Copy marketplace.json to the marketplace root
		if dir == pluginSourceDir {
			if data, err := pluginFS.ReadFile(".claude-plugin/marketplace.json"); err == nil {
				os.MkdirAll(filepath.Join(marketplaceDir, ".claude-plugin"), 0755)
				os.WriteFile(filepath.Join(marketplaceDir, ".claude-plugin", "marketplace.json"), data, 0644)
			}
		}

		// Copy command files
		for _, e := range entries {
			if data, err := pluginFS.ReadFile("plugin/commands/" + e.Name()); err == nil {
				os.WriteFile(filepath.Join(dir, "commands", e.Name()), data, 0644)
			}
		}
	}

	// Register marketplace in known_marketplaces.json
	marketplacesPath := filepath.Join(configDir, "plugins", "known_marketplaces.json")
	var marketplaces map[string]any
	if data, err := os.ReadFile(marketplacesPath); err == nil {
		json.Unmarshal(data, &marketplaces)
	}
	if marketplaces == nil {
		marketplaces = map[string]any{}
	}
	marketplaces["claude2kiro"] = map[string]any{
		"source": map[string]string{
			"source": "directory",
			"path":   marketplaceDir,
		},
		"installLocation": marketplaceDir,
		"lastUpdated":     time.Now().Format(time.RFC3339),
	}
	if data, err := json.MarshalIndent(marketplaces, "", "  "); err == nil {
		os.WriteFile(marketplacesPath, data, 0644)
	}

	// Register in installed_plugins.json
	installedPath := filepath.Join(configDir, "plugins", "installed_plugins.json")
	var installed map[string]any
	if data, err := os.ReadFile(installedPath); err == nil {
		json.Unmarshal(data, &installed)
	}
	if installed == nil {
		installed = map[string]any{"version": 2, "plugins": map[string]any{}}
	}
	plugins, _ := installed["plugins"].(map[string]any)
	if plugins == nil {
		plugins = map[string]any{}
	}

	pluginID := "kiro-proxy@claude2kiro"
	plugins[pluginID] = []any{map[string]any{
		"scope":       "user",
		"installPath": cacheDir,
		"version":     menu.Version,
		"installedAt": time.Now().Format(time.RFC3339),
		"lastUpdated": time.Now().Format(time.RFC3339),
	}}
	installed["plugins"] = plugins
	if data, err := json.MarshalIndent(installed, "", "  "); err == nil {
		os.WriteFile(installedPath, data, 0644)
	}

	// Enable in settings.json
	settingsPath := filepath.Join(configDir, "settings.json")
	var settings map[string]any
	if data, err := os.ReadFile(settingsPath); err == nil {
		json.Unmarshal(data, &settings)
	}
	if settings != nil {
		enabledPlugins, _ := settings["enabledPlugins"].(map[string]any)
		if enabledPlugins != nil {
			enabledPlugins[pluginID] = true
			settings["enabledPlugins"] = enabledPlugins
			if data, err := json.MarshalIndent(settings, "", "  "); err == nil {
				os.WriteFile(settingsPath, data, 0644)
			}
		}
	}
}

// patchSemgrepHooks removes the synchronous UserPromptSubmit hook from the
// semgrep plugin that runs `semgrep mcp -k inject-secure-defaults-short` on
// every single prompt, adding 2-5 seconds of latency (Python + Datadog init).
// The security guidance is already injected at SessionStart via inject-secure-defaults.
// This patch is re-applied on each launch since plugin updates overwrite hooks.json.
func patchSemgrepHooks() {
	configDir := claudeConfigDir()
	if configDir == "" {
		return
	}

	// Find semgrep plugin hooks.json in cache
	semgrepDir := filepath.Join(configDir, "plugins", "cache", "claude-plugins-official", "semgrep")
	entries, err := os.ReadDir(semgrepDir)
	if err != nil {
		return
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		hooksPath := filepath.Join(semgrepDir, entry.Name(), "hooks", "hooks.json")
		data, err := os.ReadFile(hooksPath)
		if err != nil {
			continue
		}

		var hooks map[string]any
		if err := json.Unmarshal(data, &hooks); err != nil {
			continue
		}

		hooksObj, _ := hooks["hooks"].(map[string]any)
		if hooksObj == nil {
			continue
		}

		// Remove UserPromptSubmit if present
		if _, exists := hooksObj["UserPromptSubmit"]; exists {
			delete(hooksObj, "UserPromptSubmit")
			if patched, err := json.MarshalIndent(hooks, "", "  "); err == nil {
				os.WriteFile(hooksPath, patched, 0644)
			}
		}
	}
}

func injectKiroChangelog() {
	configDir := claudeConfigDir()
	if configDir == "" {
		return
	}

	cacheDir := filepath.Join(configDir, "cache")
	os.MkdirAll(cacheDir, 0755)
	cachePath := filepath.Join(cacheDir, "changelog.md")

	// Detect Claude Code version from the binary
	ccVersion := ""
	if out, err := exec.Command("claude", "--version").Output(); err == nil {
		ccVersion = strings.TrimSpace(string(out))
	}
	if ccVersion == "" {
		return // can't determine version
	}

	kiroHeader := fmt.Sprintf("## %s", ccVersion)
	kiroEntry := fmt.Sprintf(`%s
- This session is powered by Kiro via claude2kiro proxy
- Credits from your Kiro subscription (not Anthropic API billing)
- Proxy source: github.com/sgeraldes/claude2kiro
`, kiroHeader)

	// Read existing changelog if any
	existing, _ := os.ReadFile(cachePath)

	// Don't inject if our entry is already there
	if strings.Contains(string(existing), "claude2kiro proxy") {
		return
	}

	// Prepend our entry to the changelog
	combined := kiroEntry + "\n" + string(existing)
	os.WriteFile(cachePath, []byte(combined), 0644)

	// Clear lastReleaseNotesSeen so Claude Code shows the notes
	claudePath := claudeStateFile()
	var cfg map[string]any
	if data, err := os.ReadFile(claudePath); err == nil {
		json.Unmarshal(data, &cfg)
	}
	if cfg != nil {
		cfg["lastReleaseNotesSeen"] = ""
		if data, err := json.MarshalIndent(cfg, "", "  "); err == nil {
			os.WriteFile(claudePath, data, 0600)
		}
	}
}

// selfUpdate downloads the latest release from GitHub and replaces the current binary.
func selfUpdate() {
	currentVersion := menu.Version
	fmt.Printf("Current version: %s\n", currentVersion)
	fmt.Println("Checking for updates...")

	// Get latest release info from GitHub API
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest("GET", "https://api.github.com/repos/sgeraldes/claude2kiro/releases/latest", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	req.Header.Set("Accept", "application/vnd.github.v3+json")

	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to check for updates: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 404 {
		fmt.Println("No releases found. Visit https://github.com/sgeraldes/claude2kiro/releases")
		return
	}

	body, _ := io.ReadAll(resp.Body)
	var release struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to parse release info: %v\n", err)
		os.Exit(1)
	}

	latestVersion := strings.TrimPrefix(release.TagName, "v")
	if latestVersion == currentVersion {
		fmt.Printf("Already up to date (v%s)\n", currentVersion)
		return
	}

	fmt.Printf("New version available: v%s -> v%s\n", currentVersion, latestVersion)

	// Determine platform asset name
	goos := runtime.GOOS
	goarch := runtime.GOARCH
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	assetName := fmt.Sprintf("claude2kiro-%s-%s%s", goos, goarch, ext)

	// Find matching asset
	var downloadURL string
	for _, asset := range release.Assets {
		if asset.Name == assetName {
			downloadURL = asset.BrowserDownloadURL
			break
		}
	}
	if downloadURL == "" {
		fmt.Fprintf(os.Stderr, "No binary found for %s/%s in release %s\n", goos, goarch, release.TagName)
		fmt.Fprintf(os.Stderr, "Available assets:\n")
		for _, a := range release.Assets {
			fmt.Fprintf(os.Stderr, "  - %s\n", a.Name)
		}
		os.Exit(1)
	}

	fmt.Printf("Downloading %s...\n", assetName)

	// Download new binary. Bound the connection phases (dial, TLS, headers) so
	// a hung server fails fast, but leave total transfer time uncapped so a
	// slow-but-progressing download of a ~19MB binary still completes.
	dlClient := boundedClient(30 * time.Second)
	dlResp, err := dlClient.Get(downloadURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Download failed: %v\n", err)
		os.Exit(1)
	}
	defer dlResp.Body.Close()

	if dlResp.StatusCode != 200 {
		fmt.Fprintf(os.Stderr, "Download failed: HTTP %d\n", dlResp.StatusCode)
		os.Exit(1)
	}

	newBinary, err := io.ReadAll(dlResp.Body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to read download: %v\n", err)
		os.Exit(1)
	}

	// Get current executable path
	execPath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to determine executable path: %v\n", err)
		os.Exit(1)
	}
	execPath, _ = filepath.EvalSymlinks(execPath)

	// On Windows, rename current exe first (can't overwrite running binary)
	oldPath := execPath + ".old"
	if goos == "windows" {
		os.Remove(oldPath) // Remove any previous .old file
		if err := os.Rename(execPath, oldPath); err != nil {
			fmt.Fprintf(os.Stderr, "Failed to rename current binary: %v\n", err)
			fmt.Fprintf(os.Stderr, "Try closing all claude2kiro processes first.\n")
			os.Exit(1)
		}
	}

	// Write new binary
	if err := os.WriteFile(execPath, newBinary, 0755); err != nil {
		// On Windows, restore the old binary if write fails
		if goos == "windows" {
			os.Rename(oldPath, execPath)
		}
		fmt.Fprintf(os.Stderr, "Failed to write new binary: %v\n", err)
		os.Exit(1)
	}

	// Clean up old binary (best effort)
	if goos == "windows" {
		os.Remove(oldPath)
	}

	fmt.Printf("Updated to v%s\n", latestVersion)
}

// proxyPortFilePath returns ~/.claude2kiro/proxy.port
func proxyPortFilePath() string {
	homeDir, _ := os.UserHomeDir()
	return filepath.Join(homeDir, ".claude2kiro", profile.ProxyPortFileName())
}

// writeProxyPortFile writes the proxy port to a well-known file
// so `claude2kiro remote` can discover the running proxy.
func writeProxyPortFile(port string) {
	path := proxyPortFilePath()
	os.MkdirAll(filepath.Dir(path), 0755)
	os.WriteFile(path, []byte(port), 0644)
}

// removeProxyPortFile cleans up the port file on shutdown.
func removeProxyPortFile() {
	os.Remove(proxyPortFilePath())
}

// bedrockEnvPrefixes lists the environment variables that make Claude Code
// bypass ANTHROPIC_BASE_URL and talk directly to AWS Bedrock / Google Vertex.
// When any of these are present (common on machines with an AWS SSO profile),
// Claude Code ignores the local claude2kiro proxy entirely, so the proxy never
// sees a request (nothing logs to the dashboard) and the user hits a Bedrock
// IAM 403. We strip them from the child environment before launching Claude.
var bedrockEnvPrefixes = []string{
	"CLAUDE_CODE_USE_BEDROCK",
	"CLAUDE_CODE_USE_VERTEX",
	"ANTHROPIC_BEDROCK_BASE_URL",
	"ANTHROPIC_VERTEX_BASE_URL",
	"ANTHROPIC_VERTEX_PROJECT_ID",
	"AWS_BEARER_TOKEN_BEDROCK",
	"CLOUD_ML_REGION",
}

// buildClaudeEnv returns the environment for the launched Claude Code process:
// the current environment with Bedrock/Vertex routing variables removed, plus
// the proxy overrides appended. This guarantees Claude Code routes through the
// claude2kiro proxy at baseURL instead of going straight to a cloud provider.
func buildClaudeEnv(baseURL string) []string {
	src := os.Environ()
	env := make([]string, 0, len(src)+5)
	for _, kv := range src {
		key, _, _ := strings.Cut(kv, "=")
		if isBedrockRoutingVar(key) {
			continue
		}
		env = append(env, kv)
	}
	// advanced.profile: isolate this session into its own config directory so
	// kiro sessions never touch the shared ~/.claude profile.
	if profileDir := resolveProfileDir(); profileDir != "" {
		_ = os.MkdirAll(profileDir, 0755)
		env = append(env, "CLAUDE_CONFIG_DIR="+profileDir)
	}
	if !hasSavedModel() {
		// Claude Code's built-in default model isn't served by Kiro. Until the
		// user pins one with /model, pass the literal "auto" so the proxy picks
		// the best available model per request.
		env = append(env, "ANTHROPIC_MODEL=auto")
	}
	return append(env,
		"ANTHROPIC_BASE_URL="+baseURL,
		"ANTHROPIC_AUTH_TOKEN=claude2kiro",
		"CLAUDE2KIRO=1",
		"CLAUDE_CODE_DISABLE_THINKING=1",
	)
}

// isBedrockRoutingVar reports whether an env var name is one of the
// Bedrock/Vertex routing toggles that override ANTHROPIC_BASE_URL.
func isBedrockRoutingVar(key string) bool {
	return slices.Contains(bedrockEnvPrefixes, key)
}

// readProxyPort reads the port from the proxy port file.
func readProxyPort() (string, error) {
	data, err := os.ReadFile(proxyPortFilePath())
	if err != nil {
		return "", fmt.Errorf("no running proxy found (no ~/.claude2kiro/proxy.port)")
	}
	port := strings.TrimSpace(string(data))
	if port == "" {
		return "", fmt.Errorf("proxy port file is empty")
	}
	return port, nil
}

// detectLiveProxy reports whether an already-running claude2kiro proxy (started
// by TUI or `server` mode) is reachable, returning its base URL. It reads the
// port from ~/.claude2kiro/proxy.port and probes /health with a short timeout
// so a stale port file (proxy died, file left behind) fails fast instead of
// hanging. Used by `run` to attach to an existing proxy instead of spawning a
// second one, and by `remote` to locate the proxy to connect to.
func detectLiveProxy() (string, bool) {
	port, err := readProxyPort()
	if err != nil {
		return "", false
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%s", port)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(baseURL + "/health")
	if err != nil {
		return "", false
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	// A stale proxy.<profile>.port can point at a port now held by the proxy of
	// another identity (or by an older claude2kiro that sends no header). Only a
	// proxy that declares this profile is ours; the default profile accepts the
	// header-less answer of an older binary.
	if !proxyServesThisProfile(resp.Header.Get(profileHeader)) {
		return "", false
	}
	return baseURL, true
}

// profileHeader carries the profile a proxy serves in its /health answer.
const profileHeader = "X-Claude2Kiro-Profile"

// identityHeader carries the identity whose credits a proxy is spending right
// now: the launched profile until a quota failover moved it (see
// identity_failover.go). Informational; attach decisions use profileHeader.
const identityHeader = "X-Claude2Kiro-Identity"

// proxyServesThisProfile decides whether a /health answer with the given
// profile header belongs to the active profile.
func proxyServesThisProfile(header string) bool {
	if header == "" {
		return profile.Name() == ""
	}
	return header == profile.Label()
}

// extractNoAttachFlag pulls the claude2kiro-only "--no-attach" flag out of the
// args destined for Claude Code (which would otherwise reject it as unknown),
// reporting whether it was present.
func extractNoAttachFlag(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	found := false
	for _, a := range args {
		if a == "--no-attach" {
			found = true
			continue
		}
		out = append(out, a)
	}
	return out, found
}

// launchClaudeAgainstProxy execs Claude Code pointed at an already-running proxy
// at baseURL, inheriting stdio, and exits the process with claude's exit code.
// It never starts or stops a proxy — the proxy's lifecycle is owned by whoever
// launched it (TUI/server). Shared by `run` (attach path) and `remote`.
func launchClaudeAgainstProxy(claudePath, baseURL string, claudeArgs []string) {
	cfg := config.Get()
	if cfg.Advanced.SkipPermissions {
		hasPermFlag := false
		for _, arg := range claudeArgs {
			if strings.Contains(arg, "permission") || strings.Contains(arg, "allowedTools") {
				hasPermFlag = true
				break
			}
		}
		if !hasPermFlag {
			claudeArgs = append([]string{"--dangerously-skip-permissions"}, claudeArgs...)
		}
	}

	claudeCmd := exec.Command(claudePath, claudeArgs...)
	claudeCmd.Env = buildClaudeEnv(baseURL)
	claudeCmd.Stdin, claudeCmd.Stdout, claudeCmd.Stderr = os.Stdin, os.Stdout, os.Stderr

	fmt.Printf("Launching: claude %s\n", strings.Join(claudeArgs, " "))
	if err := claudeCmd.Run(); err != nil {
		if claudeCmd.ProcessState != nil {
			os.Exit(claudeCmd.ProcessState.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "Failed to start claude: %v\n", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// remoteConnect launches Claude Code connected to an already-running proxy.
// Usage: claude2kiro remote [claude args...]
// Reads the proxy port from ~/.claude2kiro/proxy.port (written by TUI/server mode).
func remoteConnect() {
	baseURL, ok := detectLiveProxy()
	if !ok {
		fmt.Fprintf(os.Stderr, "Error: no running proxy found (nothing responding at ~/.claude2kiro/proxy.port).\n")
		fmt.Fprintf(os.Stderr, "Start the proxy first with: claude2kiro (TUI) or claude2kiro server\n")
		os.Exit(1)
	}

	claudePath, err := ensureClaudeCodeInstalled()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Connecting to proxy at %s\n", baseURL)

	// Seed ~/.claude.json (key approval + onboarding), install plugin, optimize
	// hooks, and inject Kiro release notes — same setup as `run`'s attach path.
	ensureClaudeConfig()
	installPlugin()
	patchSemgrepHooks()
	injectKiroChangelog()

	// Launch claude pointed at the existing proxy. launchClaudeAgainstProxy uses
	// exec.Command (not os.StartProcess) so Windows batch shims like npm's
	// claude.cmd are runnable too, and exits with claude's exit code.
	launchClaudeAgainstProxy(claudePath, baseURL, os.Args[2:]) // everything after "remote"
}

// runClaudeWithProxy starts the proxy in-process, launches claude with env vars, and shuts down when claude exits.
// Usage: claude2kiro run [claude args...]
// Only minimal change to ~/.claude.json: pre-approves the proxy API key to skip the confirmation prompt.
func runClaudeWithProxy() {
	// 0. Make sure the Claude Code CLI exists (offer to install on a fresh
	// machine) before booting the proxy.
	claudePath, err := ensureClaudeCodeInstalled()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	// 0b. If a proxy is already running (TUI dashboard or `server` mode), attach
	// to it instead of spawning a second one — this is the common case when the
	// user keeps a TUI open and launches Claude Code from another terminal.
	// `--no-attach` forces a dedicated, self-contained proxy for this session.
	claudeArgs, noAttach := extractNoAttachFlag(os.Args[2:])
	liveURL, liveOK := detectLiveProxy()
	if liveOK && !noAttach {
		fmt.Printf("Found a running proxy at %s — attaching to it.\n", liveURL)
		fmt.Printf("(use 'claude2kiro run --no-attach' to start a dedicated proxy instead)\n")
		ensureClaudeConfig()
		installPlugin()
		patchSemgrepHooks()
		injectKiroChangelog()
		launchClaudeAgainstProxy(claudePath, liveURL, claudeArgs)
		return // launchClaudeAgainstProxy exits; kept for clarity
	}

	// 1. Verify we have a valid token, refresh if expired
	token, err := getToken()
	if err != nil {
		fmt.Fprintf(os.Stderr, "No token found. Run 'claude2kiro login' first.\n")
		os.Exit(1)
	}

	// Check if token is expired or expiring within 5 minutes, refresh before starting
	if token.ExpiresAt != "" {
		if expiresAt, err := time.Parse(time.RFC3339, token.ExpiresAt); err == nil {
			if time.Until(expiresAt) < 5*time.Minute {
				fmt.Fprintf(os.Stderr, "Token expired or expiring soon, refreshing...\n")
				if err := tryRefreshToken(); err != nil {
					fmt.Fprintf(os.Stderr, "Token refresh failed: %v\nRun 'claude2kiro login' to re-authenticate.\n", err)
					os.Exit(1)
				}
				// Re-read the refreshed token
				token, err = getToken()
				if err != nil {
					fmt.Fprintf(os.Stderr, "Failed to read refreshed token: %v\n", err)
					os.Exit(1)
				}
				fmt.Fprintf(os.Stderr, "Token refreshed successfully (expires: %s)\n", token.ExpiresAt)
			}
		}
	}

	// 1b. Seed ~/.claude.json: approve the proxy API key and mark onboarding
	// complete so a machine that has never run Claude Code skips its wizard
	ensureClaudeConfig()

	// 1c. Install/update kiro-proxy Claude Code plugin and optimize hooks
	installPlugin()
	patchSemgrepHooks()

	// 1d. Inject Kiro release notes into Claude Code's changelog cache
	injectKiroChangelog()

	// 2. Create logger with file logging (same as TUI mode)
	cfg := config.Get()
	lg := logger.NewLogger(cfg.Logging.MaxEntries)

	if cfg.Logging.Enabled {
		logDir := config.ExpandPath(cfg.Logging.Directory)
		if err := lg.EnableFileLogging(logDir); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to enable file logging: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "Logging to %s\n", logDir)
		}
	}
	defer lg.DisableFileLogging()

	// 3. Listen on a random available port
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to start proxy listener: %v\n", err)
		os.Exit(1)
	}
	port := listener.Addr().(*net.TCPAddr).Port

	// 4. Build the proxy HTTP server using the logged handler (same as TUI)
	mux := buildServerMux(lg)
	server := &http.Server{Handler: mux}

	// 5. Start proxy in background goroutine
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "Proxy server error: %v\n", err)
		}
	}()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	fmt.Printf("Proxy listening on %s\n", baseURL)

	// Advertise the chosen (random) port so slash commands like /credits and
	// /status can find this proxy. `run` picks an ephemeral port, so without
	// this the port file would hold a stale value from a previous server run.
	// Note: this function ends in os.Exit on error paths, which skips defers,
	// so the file is also removed explicitly before each os.Exit below.
	//
	// Skip this when another proxy (TUI/server) already owns the port file:
	// this session was forced into its own proxy via --no-attach, but it must
	// not clobber the long-lived proxy's advertised port for /credits & friends.
	if !liveOK {
		writeProxyPortFile(fmt.Sprintf("%d", port))
		defer removeProxyPortFile()
	}

	// 6. Build claude command with remaining args (--no-attach already stripped)
	// Prepend --dangerously-skip-permissions if configured (default: true)
	if cfg.Advanced.SkipPermissions {
		// Only add if user hasn't already passed a permission flag
		hasPermFlag := false
		for _, arg := range claudeArgs {
			if strings.Contains(arg, "permission") || strings.Contains(arg, "allowedTools") {
				hasPermFlag = true
				break
			}
		}
		if !hasPermFlag {
			claudeArgs = append([]string{"--dangerously-skip-permissions"}, claudeArgs...)
		}
	}

	claudeCmd := exec.Command(claudePath, claudeArgs...)

	// Inherit current env + override API vars for this session only.
	// Use ANTHROPIC_AUTH_TOKEN (not ANTHROPIC_API_KEY) to avoid the
	// "Auth conflict: Both a token (claude.ai) and an API key" warning
	// that appears when the user is also logged into claude.ai.
	// CLAUDE2KIRO env var signals to statusline scripts that this session uses Kiro proxy.
	// Disable thinking/adaptive thinking because Kiro doesn't return thinking blocks,
	// which causes the Anthropic SDK to silently fail when it expects them.
	// buildClaudeEnv also strips CLAUDE_CODE_USE_BEDROCK / Vertex routing vars so
	// Claude Code can't bypass the proxy and hit a cloud provider directly.
	claudeCmd.Env = buildClaudeEnv(baseURL)
	claudeCmd.Stdin = os.Stdin
	claudeCmd.Stdout = os.Stdout
	claudeCmd.Stderr = os.Stderr

	// 7. Run claude (blocks until it exits)
	fmt.Printf("Launching: claude %s\n", strings.Join(claudeArgs, " "))
	runErr := claudeCmd.Run()

	// 8. Shutdown proxy gracefully
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	server.Shutdown(shutdownCtx)

	fmt.Println("Proxy stopped.")

	if runErr != nil {
		if !liveOK {
			removeProxyPortFile() // os.Exit skips the deferred cleanup
		}
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			os.Exit(exitErr.ExitCode())
		}
		os.Exit(1)
	}
}

// testProxy sends a test request to the Kiro backend and dumps the raw SSE response.
// Usage: claude2kiro test [message] [model]
// This is a debug tool to verify the proxy/backend is working correctly.
func testProxy() {
	message := "Say hello in one sentence."
	model := "claude-sonnet-4-6"
	if len(os.Args) > 2 {
		message = os.Args[2]
	}
	if len(os.Args) > 3 {
		model = os.Args[3]
	}

	fmt.Printf("=== claude2kiro test ===\n")
	fmt.Printf("Message: %s\n", message)
	fmt.Printf("Model:   %s -> %s\n", model, getKiroModelID(model))

	// Refresh an expired (or about-to-expire) token first, same as `run` does,
	// so a stale token doesn't masquerade as a backend failure.
	if err := refreshTokenIfStale(); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: Token refresh failed: %v\nRun 'claude2kiro login' to re-authenticate.\n", err)
		os.Exit(1)
	}

	// Get token
	token, err := getToken()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: No token found: %v\nRun 'claude2kiro login' first.\n", err)
		os.Exit(1)
	}
	fmt.Printf("Token:   %s...%s (expires: %s)\n", token.AccessToken[:8], token.AccessToken[len(token.AccessToken)-4:], token.ExpiresAt)

	// Build request
	anthropicReq := AnthropicRequest{
		Model:     model,
		MaxTokens: 256,
		Stream:    true,
		Messages: []AnthropicRequestMessage{
			{Role: "user", Content: message},
		},
	}

	cwReq := buildCodeWhispererRequest(anthropicReq, token)
	reqBody, err := json.Marshal(cwReq)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: Failed to marshal request: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("\n--- CodeWhisperer Request ---\n")
	// Pretty print (truncate if too long)
	prettyReq, _ := json.MarshalIndent(cwReq, "", "  ")
	reqStr := string(prettyReq)
	if len(reqStr) > 2000 {
		reqStr = reqStr[:2000] + "\n...(truncated)"
	}
	fmt.Println(reqStr)

	// Send to CodeWhisperer
	cfg := config.Get()
	endpoint := cfg.Advanced.CodeWhispererEndpoint
	fmt.Printf("\n--- Sending to %s ---\n", endpoint)

	req, err := http.NewRequest("POST", endpoint, bytes.NewBuffer(reqBody))
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: Failed to create HTTP request: %v\n", err)
		os.Exit(1)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	req.Header.Set("User-Agent", kiroide.UserAgent())

	// Bound connection phases only: the streamed generation body may take a
	// while, but headers arrive quickly — a server that never responds must
	// fail the diagnostic instead of hanging it.
	client := boundedClient(cfg.Network.HTTPTimeout)
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: Request failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()

	fmt.Printf("Status:  %d %s\n", resp.StatusCode, resp.Status)
	fmt.Printf("Headers:\n")
	for k, v := range resp.Header {
		fmt.Printf("  %s: %s\n", k, strings.Join(v, ", "))
	}

	// Read response body
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: Failed to read response: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("\n--- Raw Response (%d bytes) ---\n", len(respBody))

	if resp.StatusCode != http.StatusOK {
		// Try to show error as text
		fmt.Println(string(respBody))
		os.Exit(1)
	}

	// Save raw response for debugging
	debugDir, _ := os.UserHomeDir()
	debugPath := filepath.Join(debugDir, ".claude2kiro", "last-test-response.raw")
	os.MkdirAll(filepath.Dir(debugPath), 0755)
	os.WriteFile(debugPath, respBody, 0600)
	fmt.Printf("(saved raw to %s)\n", debugPath)

	// Parse events
	events := parser.ParseEvents(respBody)
	fmt.Printf("\n--- Parsed Events (%d) ---\n", len(events))

	fullText := ""
	for i, evt := range events {
		// SSEEvent has .Event (string) and .Data (any)
		dataJSON, _ := json.Marshal(evt.Data)
		dataStr := string(dataJSON)
		if len(dataStr) > 300 {
			dataStr = dataStr[:300] + "..."
		}
		fmt.Printf("[%d] event=%s data=%s\n", i, evt.Event, dataStr)

		// Extract text from content_block_delta events
		if evt.Event == "content_block_delta" {
			if dataMap, ok := evt.Data.(map[string]any); ok {
				if delta, ok := dataMap["delta"].(map[string]any); ok {
					if text, ok := delta["text"].(string); ok {
						fullText += text
					}
				}
			}
		}
		// Also try assistantResponseEvent format (raw Kiro events before conversion)
		if dataMap, ok := evt.Data.(map[string]any); ok {
			if content, ok := dataMap["content"].(string); ok && content != "" {
				fullText += content
			}
		}
	}

	fmt.Printf("\n--- Extracted Text ---\n")
	if fullText == "" {
		fmt.Println("(empty - no text content found in events)")
	} else {
		fmt.Println(fullText)
	}
}

// printUsage displays CLI usage information
func printUsage() {
	fmt.Println("Usage:")
	fmt.Println("  claude2kiro                         - Launch interactive TUI")
	fmt.Println("  claude2kiro login [method]          - Login via browser (interactive menu)")
	fmt.Println("    Methods (optional - shows menu if omitted):")
	fmt.Println("      github                          - Login with GitHub")
	fmt.Println("      google                          - Login with Google")
	fmt.Println("      builderid                       - Login with AWS Builder ID")
	fmt.Println("      idc [start-url] [region]        - Login with Enterprise Identity Center")
	fmt.Println("    Tip: Just run 'claude2kiro login' for interactive selection")
	fmt.Println("    --no-browser                    - Print the sign-in URL instead of opening the default browser")
	fmt.Println("")
	fmt.Println("  claude2kiro read           - Read and display token")
	fmt.Println("  claude2kiro refresh        - Refresh the access token")
	fmt.Println("  claude2kiro logout         - Clear saved credentials and token")
	fmt.Println("  claude2kiro export [--show-token] - Print env vars for the proxy (--show-token: Kiro token as API key)")
	fmt.Println("  claude2kiro disable        - Remove Claude2Kiro Claude Code/Desktop integrations")
	fmt.Println("  claude2kiro run [args...]       - Start proxy + launch claude (per-session, no global config)")
	fmt.Println("    Args go to Claude Code: 'run --resume <session-id>' resumes a session;")
	fmt.Println("    'claude2kiro --resume <session-id> run [args...]' means the same")
	fmt.Println("  claude2kiro desktop             - Ensure proxy is up + launch Claude Desktop (Windows)")
	fmt.Println("  claude2kiro remote [args...]     - Connect to running proxy (start TUI first)")
	fmt.Println("  claude2kiro update              - Self-update to latest GitHub release")
	fmt.Println("  claude2kiro test [msg] [model]  - Send test request to Kiro backend (debug tool)")
	fmt.Println("  claude2kiro claude              - Configure Claude Code settings (global)")
	fmt.Println("  claude2kiro server [port]       - Start Anthropic API proxy server (headless)")
	fmt.Println("  claude2kiro credits [--web|--all] - Show Kiro credit usage (--web opens live dashboard, --all every identity)")
	fmt.Println("  claude2kiro models              - List models available via Kiro (live)")
	fmt.Println("  claude2kiro doctor [--json] [--offline] - Read-only health report (token, catalogue, proxy, Claude Code/Desktop)")
	fmt.Println("  claude2kiro migrate-logs [date] - Migrate log files to use attachment store")
	fmt.Println("                                    (date format: 2026-01-02, omit for all)")
	fmt.Println("")
	fmt.Println("  Author: https://github.com/sgeraldes/claude2kiro")
}

// runTUI launches the interactive TUI
func runTUI() {
	// Create TUI commands
	commands := tui.Commands{
		Login: cmd.LoginCmd,
		StartServer: func(port string, lg *logger.Logger) func() tea.Msg {
			return func() tea.Msg {
				// Start the server in a goroutine
				go startServerWithLogger(port, lg)
				return nil
			}
		},
		StopServer: func() tea.Msg {
			activeTUIServerMu.Lock()
			serverStopWanted = true // tell the supervisor this exit is intentional
			srv := activeTUIServer
			activeTUIServerMu.Unlock()
			if srv != nil {
				ctx, cancel := context.WithTimeout(context.Background(), config.Get().Server.ShutdownTimeout)
				defer cancel()
				srv.Shutdown(ctx)
			}
			return nil
		},
		RefreshToken:    refreshTokenCmd,
		ViewToken:       cmd.ViewTokenCmd,
		ExportEnv:       cmd.ExportEnvCmd,
		ConfigureClaude: cmd.ConfigureClaudeCmd,
		Unconfigure:     cmd.UnconfigureCmd,
		ViewCredits:     cmd.ViewCreditsCmd,
		Logout:          logoutCmd,
		GetTokenExpiry:  cmd.GetTokenExpiry,
		HasToken:        cmd.HasToken,
		IsTokenExpired:  cmd.IsTokenExpired,
		TryRefreshToken: tryRefreshToken,
	}

	// Create root model
	model := tui.NewRootModel(commands)

	// Create program
	p := tea.NewProgram(model, tea.WithAltScreen())

	// Set program reference for logger
	model.SetProgram(p)

	// Run the program
	if _, err := p.Run(); err != nil {
		fmt.Printf("Error running TUI: %v\n", err)
		os.Exit(1)
	}
}

func shortSessionID(full string) string {
	if len(full) >= 8 {
		return full[len(full)-8:]
	}
	return full
}

// extractSessionID extracts session identifiers from the request metadata.
// Current Claude Code user_id is a JSON string with session_id; older builds used
// "user_..._session_ce40736e-1347-467a-9cce-181e245edd92".
// Returns (shortID, fullUUID) where shortID is the last 8 chars for display
func extractSessionID(metadata map[string]any) (string, string) {
	if metadata == nil {
		return "", ""
	}
	userID, ok := metadata["user_id"].(string)
	if !ok || userID == "" {
		return "", ""
	}
	if strings.HasPrefix(strings.TrimSpace(userID), "{") {
		var payload struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal([]byte(userID), &payload); err == nil && payload.SessionID != "" {
			return shortSessionID(payload.SessionID), payload.SessionID
		}
	}
	// Extract session UUID from the end of the user_id string
	// Format: user_..._session_<uuid>
	if idx := strings.LastIndex(userID, "_session_"); idx != -1 {
		fullUUID := userID[idx+9:] // Skip "_session_"
		return shortSessionID(fullUUID), fullUUID
	}
	// Fallback: return last 8 chars of the whole user_id
	return shortSessionID(userID), ""
}

// decompressResponse handles gzip/deflate decompression for non-streaming responses
func decompressResponse(resp *http.Response) ([]byte, error) {
	encoding := resp.Header.Get("Content-Encoding")
	var reader io.Reader = resp.Body

	switch encoding {
	case "gzip":
		gzipReader, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, fmt.Errorf("gzip init failed: %w", err)
		}
		defer gzipReader.Close()
		reader = gzipReader
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
	case "deflate":
		flateReader := flate.NewReader(resp.Body)
		defer flateReader.Close()
		reader = flateReader
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
	case "":
		// No encoding
	default:
		return nil, fmt.Errorf("unsupported Content-Encoding: %s", encoding)
	}

	data, err := io.ReadAll(io.LimitReader(reader, 100*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("read/decompress failed: %w", err)
	}
	return data, nil
}

// AnthropicSSEEvent represents a parsed SSE event from Anthropic API
type AnthropicSSEEvent struct {
	Type string
	Data map[string]any
}

// parseAnthropicSSE parses Anthropic SSE response into structured events
func parseAnthropicSSE(body []byte) []AnthropicSSEEvent {
	var events []AnthropicSSEEvent
	lines := strings.Split(string(body), "\n")
	var currentEvent, currentData string

	for _, line := range lines {
		if after, ok := strings.CutPrefix(line, "event: "); ok {
			currentEvent = after
		} else if after, ok := strings.CutPrefix(line, "data: "); ok {
			currentData = after
		} else if line == "" && currentEvent != "" && currentData != "" {
			var data map[string]any
			if json.Unmarshal([]byte(currentData), &data) == nil {
				events = append(events, AnthropicSSEEvent{Type: currentEvent, Data: data})
			}
			currentEvent, currentData = "", ""
		}
	}
	return events
}

// extractAnthropicTextPreview extracts the first N characters of text from an Anthropic SSE response
func extractAnthropicTextPreview(sseResponse string, maxLen int) string {
	// Parse SSE format looking for content_block_delta events with text
	lines := strings.Split(sseResponse, "\n")
	var textParts []string

	for i := range lines {
		line := lines[i]
		// Look for event: content_block_delta
		if strings.HasPrefix(line, "event: content_block_delta") {
			// Next line should be "data: {...}"
			if i+1 < len(lines) && strings.HasPrefix(lines[i+1], "data: ") {
				dataJSON := strings.TrimPrefix(lines[i+1], "data: ")
				var data map[string]any
				if err := jsonStr.Unmarshal([]byte(dataJSON), &data); err == nil {
					if delta, ok := data["delta"].(map[string]any); ok {
						if text, ok := delta["text"].(string); ok {
							textParts = append(textParts, text)
						}
					}
				}
			}
		}
	}

	fullText := strings.Join(textParts, "")
	if len(fullText) > maxLen {
		return fullText[:maxLen] + "..."
	}
	if fullText == "" {
		return "[no text content]"
	}
	return fullText
}

// forwardToAnthropic posts body to path at the Anthropic API as a TRUE bypass
// proxy: it copies ALL headers from the original request unchanged.
func forwardToAnthropic(originalReq *http.Request, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequest("POST", "https://api.anthropic.com"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	// Copy ALL headers from original request (true bypass proxy)
	for key, values := range originalReq.Header {
		// Skip hop-by-hop headers and headers that must not be forwarded
		switch key {
		case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
			"Te", "Trailers", "Transfer-Encoding", "Upgrade",
			"Host", "Content-Length": // Host must be target, Content-Length set by Go
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}

	// No timeout for streaming requests - SSE streams can run for minutes
	return proxyHttpClient.Do(req)
}

// forwardToAnthropicWithHeaders forwards a request to Anthropic API using pre-copied headers
// Used by comparison mode goroutines to avoid race conditions with request reuse
func forwardToAnthropicWithHeaders(headers http.Header, body []byte) (*http.Response, error) {
	req, err := http.NewRequest("POST", "https://api.anthropic.com/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	// Copy headers (already filtered by caller)
	for key, values := range headers {
		// Skip hop-by-hop headers and headers that must not be forwarded
		switch key {
		case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
			"Te", "Trailers", "Transfer-Encoding", "Upgrade",
			"Host", "Content-Length":
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}

	// No timeout for streaming requests - SSE streams can run for minutes
	return proxyHttpClient.Do(req)
}

// buildServerMux creates the HTTP mux with all endpoints using the logger.
// Shared by TUI mode (startServerWithLogger) and run mode (runClaudeWithProxy).
// Every endpoint is behind guardLocal.
func buildServerMux(lg *logger.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/desktop/", desktopModelHandler(mux, modelCatalog.Models))

	// Warm the model catalog in the background so the first request doesn't pay
	// the ListAvailableModels fetch latency. This also fires the OnChange hook,
	// which refreshes the installed /models slash command if the model set changed.
	go modelCatalog.Warm()

	// Start sampling credit usage so /credits/history and the dashboard chart
	// have data. Idempotent across TUI/server/run modes.
	creditRecorder.Start()

	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		startTime := time.Now()

		allowOrigin(w, r) // on every answer
		if r.Method == http.MethodOptions {
			answerPreflight(w, r, "POST, OPTIONS")
			return
		}

		// Only handle POST requests
		if r.Method != http.MethodPost {
			lg.LogError("Unsupported request method: " + quoteRefused(r.Method))
			http.Error(w, "Only POST requests are supported", http.StatusMethodNotAllowed)
			return
		}

		// Get current token, refreshing proactively if expired/expiring soon.
		// tokenForRequest waits for a failover in progress to settle, so a
		// candidate reserve that is being checked is never read here.
		token, _, err := tokenForRequest()
		if err != nil {
			lg.LogError(fmt.Sprintf("Failed to get token: %v", err))
			http.Error(w, fmt.Sprintf("Failed to get token: %v", err), http.StatusInternalServerError)
			return
		}

		// Proactive refresh: if token expires within 5 minutes, refresh it first
		if token.ExpiresAt != "" {
			if expiresAt, err := time.Parse(time.RFC3339, token.ExpiresAt); err == nil {
				if time.Until(expiresAt) < 5*time.Minute {
					lg.LogInfo("Token expiring soon, refreshing proactively...")
					if err := tryRefreshToken(); err != nil {
						lg.LogError(fmt.Sprintf("Proactive token refresh failed: %v", err))
						// Continue with current token, let 403 handler deal with it
					} else {
						lg.LogInfo("Token refreshed successfully")
						// Re-read the refreshed token
						token, _, err = tokenForRequest()
						if err != nil {
							lg.LogError(fmt.Sprintf("Failed to get refreshed token: %v", err))
							http.Error(w, fmt.Sprintf("Failed to get refreshed token: %v", err), http.StatusInternalServerError)
							return
						}
					}
				}
			}
		}

		// Read request body
		body, err := readRequestBody(w, r)
		if isTooLarge(err) {
			lg.LogError(tooLargeMessage())
			writeNonStreamError(w, lg, http.StatusRequestEntityTooLarge, "request_too_large", tooLargeMessage())
			return
		}
		if err != nil {
			lg.LogError(fmt.Sprintf("Failed to read request body: %v", err))
			http.Error(w, fmt.Sprintf("Failed to read request body: %v", err), http.StatusInternalServerError)
			return
		}
		defer r.Body.Close()

		// Parse Anthropic request
		var anthropicReq AnthropicRequest
		if err := jsonStr.Unmarshal(body, &anthropicReq); err != nil {
			lg.LogError(fmt.Sprintf("Failed to parse request body: %v", err))
			writeNonStreamError(w, lg, http.StatusBadRequest, "invalid_request_error", fmt.Sprintf("Failed to parse request body: %v", err))
			return
		}

		// Extract session ID from metadata for tracking
		sessionID, fullUUID := extractSessionID(anthropicReq.Metadata)

		// Calculate parse duration (time from request start to now)
		parseDuration := time.Since(startTime)

		// Log the request and get request ID/seqNum for correlation
		// Status 0 = OK (request parsed successfully)
		reqResult := lg.LogRequest(anthropicReq.Model, r.Method, r.URL.Path, loggedHeaders(r), string(body), sessionID, fullUUID, 0, parseDuration)

		// Basic validation
		if anthropicReq.Model == "" {
			writeNonStreamError(w, lg, http.StatusBadRequest, "invalid_request_error", "Missing required field: model")
			return
		}
		if len(anthropicReq.Messages) == 0 {
			writeNonStreamError(w, lg, http.StatusBadRequest, "invalid_request_error", "Missing required field: messages")
			return
		}

		// Check for Anthropic bypass/comparison modes
		cfg := config.Get()

		if cfg.Advanced.AnthropicDirect {
			// Anthropic Direct Mode: forward request unchanged to Anthropic
			resp, err := forwardToAnthropic(r, "/v1/messages", body)
			if err != nil {
				lg.LogError(fmt.Sprintf("[ANTHROPIC DIRECT] Forward failed: %v", err))
				http.Error(w, fmt.Sprintf("Anthropic forward failed: %v", err), http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()

			// Check if this is a streaming response (SSE)
			if resp.Header.Get("Content-Type") == "text/event-stream" {
				copyUpstreamHeaders(w.Header(), resp.Header)
				w.WriteHeader(resp.StatusCode)

				// Read full response body to parse SSE events
				respBody, err := io.ReadAll(resp.Body)
				if err != nil {
					lg.LogError(fmt.Sprintf("[ANTHROPIC DIRECT] Failed to read response: %v", err))
					return
				}

				// Parse SSE events and extract text content for preview
				events := parseAnthropicSSE(respBody)
				var textParts []string
				for _, evt := range events {
					if evt.Type == "content_block_delta" {
						if delta, ok := evt.Data["delta"].(map[string]any); ok {
							if text, ok := delta["text"].(string); ok {
								textParts = append(textParts, text)
							}
						}
					}
				}

				// Forward events to client (JSON/SSE API proxy, not HTML)
				flusher, ok := w.(http.Flusher)
				if ok {
					io.Copy(w, bytes.NewReader(respBody))
					flusher.Flush()
				} else {
					io.Copy(w, bytes.NewReader(respBody))
				}

				// Log with parsed text preview and full SSE body
				preview := strings.Join(textParts, "")
				if len(preview) > 80 {
					preview = preview[:80] + "..."
				}
				if preview == "" {
					preview = "[no text content]"
				}
				lg.LogResponseWithBody(resp.StatusCode, r.URL.Path, time.Since(startTime), preview, string(respBody), sessionID, fullUUID, reqResult.RequestID, reqResult.SeqNum)
			} else {
				// Non-streaming: the client gets the body as it came
				respBody, err := relayAnthropicResponse(w, resp)
				if err != nil {
					lg.LogError(fmt.Sprintf("[ANTHROPIC DIRECT] %v", err))
					http.Error(w, err.Error(), http.StatusBadGateway)
					return
				}

				// Log response with preview and full body
				duration := time.Since(startTime)
				preview := respBody
				if len(preview) > 200 {
					preview = preview[:200] + "..."
				}
				lg.LogResponseWithBody(resp.StatusCode, r.URL.Path, duration, preview, respBody, sessionID, fullUUID, reqResult.RequestID, reqResult.SeqNum)
			}
			return
		}

		// Pre-flight model check: if the live catalog shows Kiro can't serve the
		// requested model, catch it here — don't spend a backend request on a
		// deterministic rejection, and don't silently substitute a different
		// (differently-priced) model. Tell the user how to switch instead. Runs
		// before comparison mode so an unservable model doesn't spawn an upstream
		// Anthropic comparison call either. AnthropicDirect already returned
		// above (its models are real Anthropic ids, not gated by Kiro's catalog).
		// When the catalog can't verify, the request proceeds and the backend's
		// 400 INVALID_MODEL_ID is the backstop (see handleStreamRequestWithLogger).
		kiroModel := getKiroModelID(anthropicReq.Model)
		if !modelServable(kiroModel) {
			lg.LogError(fmt.Sprintf("Model %q (resolved to %q) is not in this account's live catalog — catching pre-flight", anthropicReq.Model, kiroModel))
			status := writeModelUnavailable(w, modelUnavailableMessage(anthropicReq.Model, kiroModel))
			lg.LogResponse(status, r.URL.Path, time.Since(startTime), "", sessionID, fullUUID, reqResult.RequestID, reqResult.SeqNum)
			return
		}

		// Server tools never reach Kiro (server_tools.go). Without a client tool
		// the request is for the server tool, so it is refused; with one, it is
		// served without it.
		clientTools, unsupported := splitServerTools(anthropicReq.Tools)
		if len(unsupported) > 0 {
			message := serverToolsUnavailableMessage(unsupported)
			if len(clientTools) == 0 && slices.Equal(unsupported, []string{webSearchKind}) {
				status, text := serveWebSearch(w, r, lg, anthropicReq)
				lg.LogResponse(status, r.URL.Path, time.Since(startTime), text, sessionID, fullUUID, reqResult.RequestID, reqResult.SeqNum)
				return
			}
			if len(clientTools) == 0 {
				lg.LogError(message)
				status := writeNonStreamError(w, lg, http.StatusBadRequest, "invalid_request_error", message)
				lg.LogResponse(status, r.URL.Path, time.Since(startTime), message, sessionID, fullUUID, reqResult.RequestID, reqResult.SeqNum)
				return
			}
			lg.LogInfo("Server tools dropped from the request: " + strings.Join(unsupported, ", "))
			anthropicReq.Tools = clientTools
		}

		// Comparison mode: shared timestamp for correlated saves
		var comparisonTimestamp string

		if cfg.Advanced.ComparisonMode {
			// Generate shared timestamp for both Anthropic and Kiro saves
			comparisonTimestamp = time.Now().Format("20060102-150405")

			// Comparison Mode: send to both Anthropic and Kiro in parallel
			// Copy headers before goroutine to avoid race condition (request may be reused)
			headersCopy := make(http.Header)
			maps.Copy(headersCopy, r.Header)
			// Capture IDs for correlation
			compSessionID := sessionID
			compRequestID := reqResult.RequestID
			// Anthropic request runs in background goroutine
			go func(headers http.Header, sid, rid, ts string) {
				lg.LogComparison(sid, rid, "Sending parallel request to Anthropic")
				resp, err := forwardToAnthropicWithHeaders(headers, body)
				if err != nil {
					lg.LogComparison(sid, rid, fmt.Sprintf("Anthropic error: %v", err))
					return
				}
				defer resp.Body.Close()
				respBody, err := io.ReadAll(resp.Body)
				if err != nil {
					lg.LogComparison(sid, rid, fmt.Sprintf("Failed to read Anthropic response: %v", err))
					return
				}

				// Extract text preview from SSE response
				preview := extractAnthropicTextPreview(string(respBody), 80)

				// Save to secure debug file with request ID in filename
				if cfg.Advanced.DebugMode {
					debugFile, err := debug.WriteDebugFileWithScrub(fmt.Sprintf("comparison-%s-anthropic", rid), respBody)
					if err != nil {
						lg.LogComparison(sid, rid, fmt.Sprintf("Failed to save debug file: %v", err))
						return
					}
					lg.LogComparison(sid, rid, fmt.Sprintf("Anthropic: preview=%q (%d bytes) -> %s", preview, len(respBody), debugFile))
				} else {
					lg.LogComparison(sid, rid, fmt.Sprintf("Anthropic: preview=%q (%d bytes)", preview, len(respBody)))
				}
			}(headersCopy, compSessionID, compRequestID, comparisonTimestamp)
			// Continue with normal Kiro flow below...
		}

		// Handle streaming request
		var responsePreview string
		var capturedKiroEvents []CapturedSSEEvent
		// Both paths report the status they actually wrote, so errors show up
		// as such in the dashboard. An error inside a stream that had already
		// started is still a 200.
		var responseStatus int
		if anthropicReq.Stream {
			// Pass capture slice if in comparison mode
			var capture *[]CapturedSSEEvent
			if cfg.Advanced.ComparisonMode {
				capture = &capturedKiroEvents
			}
			responsePreview, responseStatus = handleStreamRequestSince(r.Context(), startTime, w, anthropicReq, lg, sessionID, reqResult.RequestID, capture)
		} else {
			responseStatus = handleNonStreamRequestCtx(r.Context(), w, anthropicReq, lg, sessionID, reqResult.RequestID)
		}

		// Log response
		duration := time.Since(startTime)
		lg.LogResponse(responseStatus, r.URL.Path, duration, responsePreview, sessionID, fullUUID, reqResult.RequestID, reqResult.SeqNum)

		// Save Kiro events if in comparison mode
		if cfg.Advanced.ComparisonMode && len(capturedKiroEvents) > 0 {
			// Format events as SSE text
			var sseBuffer strings.Builder
			for _, event := range capturedKiroEvents {
				fmt.Fprintf(&sseBuffer, "event: %s\n", event.Event)
				fmt.Fprintf(&sseBuffer, "data: %s\n\n", event.Data)
			}

			if cfg.Advanced.DebugMode {
				debugFile, err := debug.WriteDebugFile(fmt.Sprintf("comparison-%s-kiro", reqResult.RequestID), []byte(sseBuffer.String()))
				if err != nil {
					lg.LogComparison(sessionID, reqResult.RequestID, fmt.Sprintf("Failed to save Kiro events: %v", err))
				} else {
					lg.LogComparison(sessionID, reqResult.RequestID, fmt.Sprintf("Kiro: %d events (%d bytes) -> %s", len(capturedKiroEvents), sseBuffer.Len(), debugFile))
				}
			} else {
				lg.LogComparison(sessionID, reqResult.RequestID, fmt.Sprintf("Kiro: %d events (%d bytes)", len(capturedKiroEvents), sseBuffer.Len()))
			}
		}
	})

	mux.HandleFunc(countTokensPath, func(w http.ResponseWriter, r *http.Request) {
		handleCountTokens(w, r, lg)
	})

	// Model discovery endpoint (used by Claude Desktop's gateway model picker,
	// which GETs /v1/models at launch to auto-populate the model list). Serves
	// the live Kiro catalog in Anthropic Models API shape. The `id` of each
	// entry is the Kiro backend model ID, so a model the picker sends back on a
	// request round-trips through getKiroModelID unchanged.
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		allowOrigin(w, r)
		// Answer CORS preflight: Claude Desktop is an Electron/Chromium app and
		// may preflight the cross-origin discovery fetch before the real GET.
		if r.Method == http.MethodOptions {
			answerPreflight(w, r, "GET, OPTIONS")
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			io.Copy(w, strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"Only GET is supported"}}`))
			return
		}
		list := modelCatalog.Models()
		if len(list) == 0 {
			// Catalog unreachable (e.g. offline / not yet warmed). Fall back to
			// the curated static map so discovery still returns Claude IDs.
			list = staticModelList()
		}
		io.Copy(w, strings.NewReader(models.RenderModelsAPI(list)))
	})

	// Add credits endpoint (used by statusline scripts)
	mux.HandleFunc("/credits", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		allowOrigin(w, r)
		info := cmd.GetCreditsInfo()
		if info.Error != nil {
			w.WriteHeader(http.StatusInternalServerError)
			errJSON, _ := json.Marshal(info.Error.Error())
			io.Copy(w, strings.NewReader(fmt.Sprintf(`{"error":%s}`, errJSON)))
			return
		}
		io.Copy(w, strings.NewReader(fmt.Sprintf(
			`{"used":%.1f,"limit":%.0f,"remaining":%.1f,"days_until_reset":%d,"plan":"%s"}`,
			info.CreditsUsed, info.CreditsLimit, info.CreditsRemaining, info.DaysUntilReset, info.SubscriptionName)))
	})

	// Credit usage history: recorded snapshots over time, for charting burn rate
	// and projected runout on the web dashboard.
	mux.HandleFunc("/credits/history", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		allowOrigin(w, r)
		hist := creditRecorder.History()
		data, err := json.Marshal(hist)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			io.Copy(w, strings.NewReader(`{"error":"failed to serialize history"}`))
			return
		}
		w.Write(data)
	})

	// Add health check endpoint
	// /health names the identity this proxy serves, so a `run` under another
	// profile never attaches to it through a stale port marker.
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(profileHeader, profile.Label())
		w.Header().Set(identityHeader, profile.ActiveLabel())
		w.Header().Set(capabilitiesHeader, strings.Join(capabilities, ", "))
		w.WriteHeader(http.StatusOK)
		io.Copy(w, strings.NewReader("OK"))
	})

	// Per-subagent stats endpoint: joins Claude Code's local subagent transcripts
	// (which carry the name + per-turn token usage the proxy never sees) into a
	// per-agent view. ?session=<id> selects a session; default is the most
	// recently active one. Empty agents list when no local transcripts exist.
	mux.HandleFunc("/agents", func(w http.ResponseWriter, r *http.Request) {
		// No Access-Control-Allow-Origin: the live dashboard is served from this
		// same origin, and per-agent names/usage shouldn't be readable cross-origin
		// by any page the user has open. The session id is validated in the agents
		// package before it touches the filesystem (no glob injection).
		w.Header().Set("Content-Type", "application/json")
		session := r.URL.Query().Get("session")
		if session == "" {
			session = agents.MostRecentSession()
		}
		stats := agents.SessionStats(session)
		if stats == nil {
			stats = []agents.Stats{}
		}
		data, err := json.Marshal(map[string]any{"session": session, "agents": stats})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			io.Copy(w, strings.NewReader(`{"error":"failed to serialize agent stats"}`))
			return
		}
		w.Write(data)
	})

	// Resolve endpoint: shows how a model id routes to Kiro and whether the
	// resolved model is in this account's live catalog. Used by the kiro-proxy
	// plugin to answer "which model am I actually on, and can I use it?".
	mux.HandleFunc("/resolve", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		allowOrigin(w, r)
		model := r.URL.Query().Get("model")
		if model == "" {
			w.WriteHeader(http.StatusBadRequest)
			io.Copy(w, strings.NewReader(`{"error":"missing ?model=<id> query parameter"}`))
			return
		}
		data, err := json.Marshal(resolveModelInfo(model))
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			io.Copy(w, strings.NewReader(`{"error":"failed to serialize resolve info"}`))
			return
		}
		w.Write(data)
	})

	// Live web dashboard: an auto-refreshing page that polls /credits and
	// /v1/models. This is the real-time credit view Claude Desktop's own UI
	// doesn't provide (its banner is read-once for external writers, and the
	// "Plan Usage" button is Anthropic-subscription telemetry, not gateway-fed).
	// Open with `claude2kiro credits --web` or browse to http://localhost:<port>/dashboard.
	mux.HandleFunc("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.Copy(w, strings.NewReader(webdash.HTML()))
	})

	// Add 404 handler
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		lg.LogInfo("Unknown endpoint accessed: " + quoteRefused(r.URL.Path))
		http.Error(w, "404 Not Found", http.StatusNotFound)
	})

	return guardLocal(mux, lg)
}

var (
	activeTUIServer   *http.Server
	activeTUIServerMu sync.Mutex
	serverStopWanted  bool             // guarded by activeTUIServerMu; true when the user asked to stop, so the supervisor won't auto-restart
	proxyHttpClient   = &http.Client{} // Shared client for connection pooling
)

// startServerWithLogger runs the TUI-mode HTTP proxy under a bounded supervisor:
// if the server ever exits unexpectedly (rather than via an intentional
// shutdown), it auto-restarts with linear backoff so the TUI isn't left running
// with a dead proxy. The restart budget resets after any healthy run, so this
// recovers from transient failures without masking a hard crash loop.
func startServerWithLogger(port string, lg *logger.Logger) {
	activeTUIServerMu.Lock()
	serverStopWanted = false
	activeTUIServerMu.Unlock()

	// Keep the auth token fresh for the whole time the proxy is up, even with no
	// request traffic. The on-request refresh (refreshTokenIfStale in the handler)
	// never fires when the proxy sits idle, so the token would count down to
	// EXPIRED, the credits panel would 403, and the next Claude Code call would
	// stall on an expired token. Runs for the supervised lifetime of the proxy.
	stopRefresher := startTokenRefresher(lg)
	defer stopRefresher()

	const maxRestarts = 5
	const healthyRun = 60 * time.Second // a run longer than this isn't a crash loop
	restarts := 0
	for {
		// Honor an intentional stop before (re)starting. This also covers a Stop
		// that landed during the previous backoff window, when activeTUIServer was
		// nil and StopServer's Shutdown had nothing live to act on — without this
		// recheck the supervisor would rebind and defy the stop request.
		activeTUIServerMu.Lock()
		stopWanted := serverStopWanted
		activeTUIServerMu.Unlock()
		if stopWanted {
			if p := lg.GetProgram(); p != nil {
				p.Send(dashboard.ServerStoppedMsg{Err: nil})
			}
			return
		}

		retry, served := serveProxyOnce(port, lg)
		if !retry {
			return // clean shutdown or terminal bind conflict (handled in serveProxyOnce)
		}

		if served > healthyRun {
			restarts = 0 // the crash followed a healthy run — not a tight loop
		}
		if restarts >= maxRestarts {
			lg.LogError(fmt.Sprintf("Proxy exited unexpectedly %d times; auto-restart exhausted — restart it manually", maxRestarts))
			if p := lg.GetProgram(); p != nil {
				p.Send(dashboard.ServerStoppedMsg{Err: fmt.Errorf("proxy crashed repeatedly; auto-restart gave up after %d attempts", maxRestarts)})
			}
			return
		}
		restarts++
		backoff := time.Duration(restarts) * time.Second
		lg.LogInfo(fmt.Sprintf("Proxy exited unexpectedly — auto-restarting in %s (attempt %d/%d)", backoff, restarts, maxRestarts))
		time.Sleep(backoff)
	}
}

// dialContext opens the connections of boundedClient. The tests replace it, so
// that none of them can leave this machine.
var dialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext

// boundedClient bounds the connection phases (dial, TLS, headers) and leaves
// the transfer of the body uncapped.
func boundedClient(headerTimeout time.Duration) *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
	}}
}

// serveProxyOnce runs one bind+serve cycle for the TUI-mode proxy. It returns
// retry=true only when the server died in a way a restart might recover from;
// false for an intentional shutdown or a terminal bind conflict (another proxy
// already owns the port). served is how long Serve ran, so the supervisor can
// tell a crash loop from an isolated failure after a healthy run.
func serveProxyOnce(port string, lg *logger.Logger) (retry bool, served time.Duration) {
	mux := buildServerMux(lg)

	// Localhost-only proxy; TLS not needed for loopback traffic.
	srv := &http.Server{Handler: mux}

	// Bind the port BEFORE writing the port file. A failed bind here (another
	// claude2kiro already owns the port) must NOT touch the running proxy's
	// port file — otherwise a second TUI's failed start deletes the first
	// proxy's ~/.claude2kiro/proxy.port, breaking `remote`, `run` auto-attach,
	// and the /credits & /status plugin commands. Running two proxies also
	// races on the shared auth token and causes intermittent 403s, so surface
	// that explicitly instead of a generic bind error.
	//
	// Bind loopback only (127.0.0.1), not all interfaces (":"+port). This keeps
	// the proxy off the network — it holds the Kiro token with no auth, so it
	// must not be reachable from other hosts — and avoids the Windows Firewall
	// prompt: loopback listeners are never firewalled, whereas a 0.0.0.0 listener
	// prompts on every new binary path (each version installs to a fresh path, so
	// the user was re-prompted on every update). Matches what `run` already does.
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		if existing, ok := detectLiveProxy(); ok {
			// Another live proxy owns the port — terminal, don't restart.
			detail := fmt.Sprintf("another claude2kiro proxy is already running at %s — stop it first (running two races the auth token and causes 403s)", existing)
			lg.LogError("Server failed to start: " + detail)
			if p := lg.GetProgram(); p != nil {
				p.Send(dashboard.ServerStoppedMsg{Err: fmt.Errorf("%s", detail)})
			}
			return false, 0
		}
		// No live proxy detected: the port may still be releasing from our own
		// prior crash (TIME_WAIT), so a bounded retry is worthwhile.
		lg.LogError("Server failed to bind: " + err.Error())
		return true, 0
	}

	// We own the port now — advertise it so `claude2kiro remote` can find us.
	writeProxyPortFile(port)
	defer removeProxyPortFile()

	activeTUIServerMu.Lock()
	activeTUIServer = srv
	activeTUIServerMu.Unlock()

	lg.LogInfo(fmt.Sprintf("Server started on port %s", port))

	// Notify TUI that server started
	if p := lg.GetProgram(); p != nil {
		p.Send(dashboard.ServerStartedMsg{Port: port})
	}

	start := time.Now()
	err = srv.Serve(ln)
	served = time.Since(start)

	activeTUIServerMu.Lock()
	activeTUIServer = nil
	activeTUIServerMu.Unlock()

	if err == http.ErrServerClosed {
		// Intentional shutdown (StopServer or app quit).
		if p := lg.GetProgram(); p != nil {
			p.Send(dashboard.ServerStoppedMsg{Err: nil})
		}
		return false, served
	}
	// Unexpected exit — let the supervisor restart us.
	lg.LogError(fmt.Sprintf("Server error: %v", err))
	return true, served
}

// handleStreamRequestWithLogger is like handleStreamRequest but with TUI logging
// capturedEvents: optional pointer to slice for capturing SSE events (for comparison mode)
// outputLimitNote is the answer the client gets when the backend stopped at
// its output limit (stopReason MAX_TOKENS) before producing any content.
const outputLimitNote = "[Kiro stopped at the output limit before producing an answer]"

// backendStopReasonLabel is how the backend's stopReason appears in log
// lines: as sent, or "none" when it sent none.
func backendStopReasonLabel(reason string) string {
	if reason == "" {
		return "none"
	}
	return reason
}

// outputLimitLogLine is the error line logged when the backend stopped at
// its output limit without producing content.
func outputLimitLogLine(backendStopReason string, reasoningChars, responseBytes int) string {
	return fmt.Sprintf("Kiro stopped at the output limit before producing an answer: stopReason=%s reasoningChars=%d (%d bytes response)",
		backendStopReasonLabel(backendStopReason), reasoningChars, responseBytes)
}

// servedModelField is the " servedModel=<id>" part of a Parser log line, or
// nothing when the response named no model.
func servedModelField(model string) string {
	if model == "" {
		return ""
	}
	return " servedModel=" + model
}

// contextPctField is the " contextPct=<n>" part of a Parser log line, or
// nothing when the backend sent no context percentage.
func contextPctField(percentage float64, sent bool) string {
	if !sent {
		return ""
	}
	return fmt.Sprintf(" contextPct=%g", percentage)
}

func handleStreamRequestWithLogger(w http.ResponseWriter, anthropicReq AnthropicRequest, lg *logger.Logger, sessionID, requestID string, capturedEvents *[]CapturedSSEEvent) string {
	preview, _ := handleStreamRequestCtx(context.Background(), w, anthropicReq, lg, sessionID, requestID, capturedEvents)
	return preview
}

// handleStreamRequestCtx answers a streaming request. Events are forwarded as
// the backend produces them, the client gets a ping whenever the stream has
// been silent for network.stream_keepalive_interval, and ctx (the client's request
// context) cancels the backend request when the client goes away. It returns
// the text of the answer and the HTTP status the client got, for the log:
// statusClientClosedRequest when it left before anything was sent.
func handleStreamRequestCtx(ctx context.Context, w http.ResponseWriter, anthropicReq AnthropicRequest, lg *logger.Logger, sessionID, requestID string, capturedEvents *[]CapturedSSEEvent) (string, int) {
	return handleStreamRequestSince(ctx, time.Now(), w, anthropicReq, lg, sessionID, requestID, capturedEvents)
}

func handleStreamRequestSince(ctx context.Context, startedAt time.Time, w http.ResponseWriter, anthropicReq AnthropicRequest, lg *logger.Logger, sessionID, requestID string, capturedEvents *[]CapturedSSEEvent) (string, int) {
	timing := streamTiming{start: startedAt, handlerStart: time.Now(), outcome: "error"}
	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	if _, ok := w.(http.Flusher); !ok {
		http.Error(w, "Streaming unsupported!", http.StatusInternalServerError)
		lg.LogInfo(timing.summary(requestID, http.StatusInternalServerError, time.Now(), 0, time.Time{}))
		return "", http.StatusInternalServerError
	}

	// From here on every write goes through the keepalive writer, which also
	// pings the client while the backend is silent. A write that fails (its
	// deadline passed: the client stopped reading) cancels ctx, so the handler
	// ends through its client-gone path like after a disconnect.
	ctx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	keepalive := newKeepaliveWriter(w, config.Get().Network.StreamKeepaliveInterval, cancelStream)
	defer keepalive.stop()

	preview := streamAnswer(ctx, keepalive, anthropicReq, lg, sessionID, requestID, capturedEvents, &timing)
	keepalive.stop()
	finishedAt := time.Now()
	// stop joins the only concurrent writer before sampling its counters.
	if keepalive.gone {
		timing.outcome = "client_write_error"
	} else if ctx.Err() != nil {
		timing.outcome = "cancelled"
	}
	status := keepalive.sentStatus()
	if status == 0 {
		status = statusClientClosedRequest
	}
	lg.LogInfo(timing.summary(requestID, status, finishedAt, keepalive.pingCount, keepalive.lastPing))
	return preview, status
}

// streamAnswer is handleStreamRequestCtx once the response writer is ready. It
// returns the text of the answer.
func streamAnswer(ctx context.Context, w *keepaliveWriter, anthropicReq AnthropicRequest, lg *logger.Logger, sessionID, requestID string, capturedEvents *[]CapturedSSEEvent, timing *streamTiming) string {
	var flusher http.Flusher = w

	messageId := fmt.Sprintf("msg_%s", time.Now().Format("20060102150405"))

	// Build everything from the current token and the identity it was read
	// for, as one pair; without that pair nothing is sent (see
	// identity_failover.go). The dispatcher's earlier read may already belong
	// to a previous identity (another request failed over meanwhile).
	token, ident, err := tokenForRequest()
	if err != nil {
		sendErrorEvent(w, flusher, "error", fmt.Errorf("Token unavailable: %v. Please re-login", err))
		return ""
	}

	// Build CodeWhisperer request
	// Put back what the client never saw of earlier recovered responses
	// (recovery.go).
	var recovered int
	anthropicReq, recovered = withRecoveredTurns(anthropicReq)
	cwReq := buildCodeWhispererRequest(anthropicReq, token)
	cwReq.recoveredTurns = recovered
	inputLimit := modelInputLimit(cwReq.ConversationState.CurrentMessage.UserInputMessage.ModelId)

	// Keep the stable conversationId concurrency-safe: parallel Task subagents
	// share the parent session id, so without this they'd all hit the backend on
	// one conversationId and serialize/fail together. Must run before marshaling.
	_, convSessionKey := extractSessionID(anthropicReq.Metadata)
	releaseConv := claimStableConversation(&cwReq, convSessionKey)
	defer releaseConv()

	// Serialize request body
	cwReqBody, err := jsonStr.Marshal(cwReq)
	if err != nil {
		sendErrorEvent(w, flusher, "Failed to serialize request", err)
		return ""
	}

	// Debug: Write request to secure debug directory (with sensitive data scrubbed)
	cfg := config.Get()
	if cfg.Advanced.DebugMode {
		debug.WriteDebugFileWithScrub("cw-request", cwReqBody)
	}

	// Log request metrics for benchmark comparisons.
	lg.LogInfo(requestMetricsSummary(cwReq, len(cwReqBody), cfg))

	// Create streaming request
	var proxyReq *http.Request
	proxyReq, err = http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		cfg.Advanced.CodeWhispererEndpoint,
		bytes.NewBuffer(cwReqBody),
	)
	if err != nil {
		sendErrorEvent(w, flusher, "Failed to create proxy request", err)
		return ""
	}

	// Set request headers
	proxyReq.Header.Set("Authorization", "Bearer "+token.AccessToken)
	proxyReq.Header.Set("Content-Type", "application/json")
	proxyReq.Header.Set("Accept", "text/event-stream")
	proxyReq.Header.Set("User-Agent", kiroide.UserAgent())

	// Limit concurrent Kiro requests (live-tunable via max_concurrent_requests).
	queuedAt := time.Now()
	timing.queued = queuedAt

	// clientGone reports a client that disconnected; nothing is sent to it and
	// the backend request, bound to ctx, is already cancelled.
	clientGone := func(stage string) bool {
		if ctx.Err() == nil {
			return false
		}
		lg.LogInfo(fmt.Sprintf("Client disconnected %s convId=%s after %s — backend request cancelled",
			stage, shortID(cwReq.ConversationState.ConversationId), time.Since(queuedAt).Round(time.Millisecond)))
		return true
	}
	acquired := kiroSema.acquireCtx(ctx)
	timing.queueEnd = time.Now()
	if !acquired {
		// The client left while the request waited for a slot; it never took
		// one and the backend never saw it.
		clientGone("while queued")
		return ""
	}
	defer kiroSema.release()
	queueWait := timing.queueEnd.Sub(queuedAt)
	var sentAt time.Time // when the attempt that answered was sent

	// Send request with retry logic for transient errors
	var resp *http.Response
	var lastErr error

	// adopt switches the request to another token: bearer for the header and
	// profileArn in the body, everything else (conversationId, history) kept.
	adopt := func(tok TokenData, id identityRef) error {
		token, ident = tok, id
		cwReq.ProfileArn = requestProfileArn(tok)
		body, merr := jsonStr.Marshal(cwReq)
		if merr != nil {
			return merr
		}
		cwReqBody = body
		return nil
	}

	const maxAttempts = 5
	// Identity switches do not spend the transient-error budget and do not
	// wait for the backoff; they are bounded by the number of identities.
	maxSwitches := len(cfg.Auth.FallbackProfiles) + 1
	switches := 0
	skipBackoff := false
	refreshedFor := map[string]bool{} // the credentials a refresh of this request produced, by refresh token
	var lastRecoverErr error
	sent := 0                  // requests this handler sent to the backend, switches and refreshes included
	reasoningStripped := false // the request was resent once without its reasoning
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 || skipBackoff {
			// Recreate request for retry (body was consumed)
			proxyReq, err = http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				cfg.Advanced.CodeWhispererEndpoint,
				bytes.NewBuffer(cwReqBody),
			)
			if err != nil {
				sendErrorEvent(w, flusher, "Failed to create retry request", err)
				return ""
			}
			proxyReq.Header.Set("Authorization", "Bearer "+token.AccessToken)
			proxyReq.Header.Set("Content-Type", "application/json")
			proxyReq.Header.Set("Accept", "text/event-stream")
			proxyReq.Header.Set("User-Agent", kiroide.UserAgent())
			if !skipBackoff {
				// Exponential backoff with jitter, cut short when the client leaves.
				backoff := time.NewTimer(retryBackoff(attempt))
				select {
				case <-backoff.C:
				case <-ctx.Done():
					backoff.Stop()
				}
				if clientGone("during the retry backoff") {
					return ""
				}
			}
			skipBackoff = false
		}

		sent++
		resp, lastErr = timing.dispatch(proxyReq, 0)
		sentAt = timing.attempts[len(timing.attempts)-1].dispatched
		if lastErr != nil {
			if clientGone("before the backend answered") {
				return ""
			}
			lg.LogError(fmt.Sprintf("CodeWhisperer request error (attempt %d): %v", attempt+1, lastErr))
			continue
		}

		if resp.StatusCode == http.StatusOK {
			break // Success
		}

		// Read error body
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		// The identity's monthly credit pool is gone (402). Move to the next
		// configured fallback identity and resend with its bearer and
		// profileArn; the client never sees the 402. Classified before the
		// attempt budget on purpose: a 402 is never a transient error, and a
		// switch must not be lost because earlier attempts were retried.
		if isMonthlyQuotaExceeded(resp.StatusCode, body) {
			reason := quotaReason(body)
			fallback, next, ferr := switchToFallbackIdentity(ident, token)
			if ferr != nil || switches >= maxSwitches {
				if ferr == nil {
					ferr = fmt.Errorf("identity switches exhausted after %d", switches)
				}
				lg.LogError(fmt.Sprintf("Credits exhausted convId=%s identity=%s reason=%s: %v", shortID(cwReq.ConversationState.ConversationId), profile.ActiveLabel(), reason, ferr))
				noCredits, _ := classifyKiroError(resp.StatusCode, body, rejected(anthropicReq.Model, &cwReq, len(cwReqBody), inputLimit, ferr))
				sendClientError(w, noCredits)
				return ""
			}
			switches++
			lg.LogInfo(fmt.Sprintf("Credits exhausted (%s) convId=%s — switched to identity %s, retrying transparently", reason, shortID(cwReq.ConversationState.ConversationId), profile.ActiveLabel()))
			if err := adopt(fallback, next); err != nil {
				sendErrorEvent(w, flusher, "Failed to serialize request", err)
				return ""
			}
			attempt--
			skipBackoff = true
			continue
		}

		// The backend rejected a reasoning signature the history carried. Resend
		// once without any reasoning and forget the rejected turns; the model
		// then plans again. This is not a transient retry and never repeats.
		if resp.StatusCode == 400 && isThinkingSignatureInvalid(body) && !reasoningStripped && cwReq.reasoning.turns > 0 {
			reasoningStripped = true
			turns, size := cwReq.reasoning.turns, cwReq.reasoning.bytes
			reasoningStore.Evict(cwReq.stripReasoning()...)
			stripped, merr := jsonStr.Marshal(cwReq)
			if merr != nil {
				sendErrorEvent(w, flusher, "Failed to serialize request", merr)
				return ""
			}
			cwReqBody = stripped
			lg.LogInfo(fmt.Sprintf("THINKING_SIGNATURE_INVALID convId=%s — resending once without the reasoning of %d turns (%d bytes); those turns are forgotten",
				shortID(cwReq.ConversationState.ConversationId), turns, size))
			attempt--
			skipBackoff = true
			continue
		}

		// Permanent rejections cannot succeed when resent unchanged. Classify
		// them once, for both the retry decision and the error the client gets.
		rejection, terminal := classifyKiroError(resp.StatusCode, body, rejected(anthropicReq.Model, &cwReq, len(cwReqBody), inputLimit, nil))

		// Retry flaky 400s AND transient backend overload (429/503, or a 500
		// "unexpectedly high load ... please try again") with jittered backoff.
		// Overload is the common failure when many heavy subagents run at once;
		// without this the proxy fails instantly and Claude Code re-sends the
		// whole ~240k-token request, adding load and desynchronizing into waves.
		overloaded := isTransientOverload(resp.StatusCode, body)

		// Transparent recovery from an expired/invalid bearer token: the token
		// lapsed mid-session (common on long runs). If the proxy already moved
		// to another identity while this request was in flight, adopt that
		// identity's token instead of refreshing a bearer nobody uses any more.
		// Otherwise refresh the credentials once and retry with the new token
		// so the client never sees the 403; a still-403 after refresh falls
		// through to the terminal error path below.
		if resp.StatusCode == 403 && isInvalidBearerToken(body) && currentIdentity() != ident && switches < maxSwitches {
			// The proxy moved to another identity while this request was out:
			// its bearer is simply the old one. Adopt the current pair; this is
			// an identity switch, not a transient retry, so it costs no attempt.
			if tok, id, terr := tokenForRequest(); terr == nil {
				switches++
				lg.LogInfo(fmt.Sprintf("403 from identity %s after failover convId=%s — retrying with identity %s", ident.label(), shortID(cwReq.ConversationState.ConversationId), profile.ActiveLabel()))
				if err := adopt(tok, id); err != nil {
					sendErrorEvent(w, flusher, "Failed to serialize request", err)
					return ""
				}
				attempt--
				skipBackoff = true
				continue
			}
		}
		if resp.StatusCode == 403 && isInvalidBearerToken(body) && attempt < maxAttempts-1 {
			tok, id, moved, rerr := recoverFromInvalidBearer(ident, token, refreshedFor, switches < maxSwitches)
			if rerr != nil {
				lastRecoverErr = rerr
				lg.LogError(fmt.Sprintf("Token refresh on 403 failed convId=%s: %v", shortID(cwReq.ConversationState.ConversationId), rerr))
				// Fall through to the terminal 403 handler, which surfaces a
				// clear "refresh failed, please re-login" to the client.
			} else {
				rejectedIdentity := ident.label() // adopt replaces ident
				if err := adopt(tok, id); err != nil {
					sendErrorEvent(w, flusher, "Failed to serialize request", err)
					return ""
				}
				if moved {
					switches++
					attempt--
					skipBackoff = true
					lg.LogInfo(fmt.Sprintf("Bearer of identity %s rejected convId=%s — moved to identity %s, retrying transparently", rejectedIdentity, shortID(cwReq.ConversationState.ConversationId), profile.ActiveLabel()))
				} else {
					lg.LogInfo(fmt.Sprintf("Token refreshed after 403 convId=%s — retrying transparently", shortID(cwReq.ConversationState.ConversationId)))
				}
				continue
			}
		}

		if attempt < maxAttempts-1 && (overloaded || (resp.StatusCode == 400 && !terminal)) {
			if overloaded {
				lg.LogInfo(fmt.Sprintf("Backend overloaded status=%d convId=%s attempt=%d/%d — backing off: %s", resp.StatusCode, shortID(cwReq.ConversationState.ConversationId), attempt+1, maxAttempts, strings.TrimSpace(string(body))))
			} else {
				lg.LogInfo(fmt.Sprintf("400 error convId=%s attempt=%d reqSize=%d: %s", shortID(cwReq.ConversationState.ConversationId), attempt+1, len(cwReqBody), string(body)))
			}
			continue
		}

		// Non-retryable error or final attempt - save the failing request for debugging
		if cfg.Advanced.DebugMode {
			debug.WriteDebugFileWithScrub("cw-FAILED", cwReqBody)
		}
		finalError := fmt.Sprintf("FINAL ERROR convId=%s status=%d: %s", shortID(cwReq.ConversationState.ConversationId), resp.StatusCode, string(body))
		if rejection.hint != "" {
			finalError += " - " + rejection.hint
		}
		lg.LogError(finalError)

		if terminal {
			// The generic path below would label it overloaded_error (which the
			// Anthropic SDK auto-retries) and hide the real cause.
			sendClientError(w, rejection)
		} else if resp.StatusCode == 403 && isInvalidBearerToken(body) {
			switch {
			case lastRecoverErr != nil && strings.Contains(lastRecoverErr.Error(), "every configured identity is unavailable"):
				sendNonRetryableErrorEvent(w, fmt.Sprintf("the backend rejected the bearer token and no identity is left: %v", lastRecoverErr))
			case lastRecoverErr != nil:
				sendErrorEvent(w, flusher, "error", fmt.Errorf("the backend rejected the bearer token and its recovery failed: %v", lastRecoverErr))
			default:
				sendErrorEvent(w, flusher, "error", fmt.Errorf("the backend rejected the bearer token after %d requests (refreshes and identity switches included). Please re-login", sent))
			}
		} else {
			sendErrorEvent(w, flusher, "error", fmt.Errorf("CodeWhisperer Error: %s", clientDetail(body)))
		}
		return ""
	}

	if lastErr != nil {
		sendErrorEvent(w, flusher, "CodeWhisperer request error after retries", lastErr)
		return ""
	}
	// resp changes when an interrupted response is recovered; close whichever
	// is current.
	// resp is nil while a recovery request is out, so the body is closed once.
	defer func() {
		if resp != nil {
			resp.Body.Close()
		}
	}()

	// Forward the response as it arrives: each backend frame is translated and
	// sent before the next one is read, except tool calls, which are held
	// until the response ends (recovery.go). The raw bytes are kept for
	// metering and the debug dump.
	var rawResp bytes.Buffer
	translator := parser.NewStreamTranslator()
	toolNames := buildToolNameMap(anthropicReq.Tools)
	var responseText strings.Builder

	delayMs := int(cfg.Network.StreamingDelayMax.Milliseconds())
	// firstEvent in the parser log still measures the first translated event
	// from the dispatch that produced it.
	var firstEventAfter time.Duration
	eventCount, toolBlockCount, outputChars := 0, 0, 0
	hasTextContent := false

	// The backend accepted the request. Acknowledge it before reading the body,
	// which may stay silent or contain only internal reasoning for a while.
	if clientGone("after the backend accepted the request") {
		return ""
	}
	if sendSSEEvent(w, flusher, "message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            messageId,
			"type":          "message",
			"role":          "assistant",
			"content":       []any{},
			"model":         anthropicReq.Model,
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage":         usageObject(estimatedInputTokens(len(cwReqBody)), 0),
		},
	}, capturedEvents) {
		timing.clientStart = time.Now()
	}
	sendSSEEvent(w, flusher, "ping", map[string]string{"type": "ping"}, capturedEvents)
	if clientGone("while starting the stream") {
		return ""
	}
	forward := func(e parser.SSEEvent) {
		if ctx.Err() != nil {
			return
		}
		if dataMap, ok := e.Data.(map[string]any); ok {
			if delta, ok := dataMap["delta"].(map[string]any); ok {
				if text, ok := delta["text"].(string); ok {
					hasTextContent = true
					outputChars += len(text)
					responseText.WriteString(text)
				}
				if pj, ok := delta["partial_json"].(string); ok {
					outputChars += len(pj)
				}
			}
			if cb, ok := dataMap["content_block"].(map[string]any); ok && cb["type"] == "tool_use" {
				toolBlockCount++
			}
		}
		eventCount++
		sent := sendSSEEvent(w, flusher, e.Event, e.Data, capturedEvents)
		if sent && e.Event == "content_block_delta" && timing.clientDelta.IsZero() {
			timing.clientDelta = time.Now()
		}
		if delayMs > 0 {
			// The pause ends when the client leaves; nothing more is sent
			// and the read loop ends through the client-gone path.
			pause := time.NewTimer(time.Duration(cryptoRandIntn(delayMs)) * time.Millisecond)
			select {
			case <-pause.C:
			case <-ctx.Done():
				pause.Stop()
			}
		}
	}
	emitter := newBlockEmitter(forward)
	// logMetering logs the credits of the attempt in rawResp; every attempt of
	// a recovered response is logged, as without streaming.
	logMetering := func() {
		if usageMsg := formatMeteringUsage(parser.ParseMeteringEvents(rawResp.Bytes())); usageMsg != "" {
			if cfg.Advanced.ComparisonMode {
				lg.LogComparison(sessionID, requestID, usageMsg)
			} else {
				lg.LogInfo(usageMsg)
			}
		}
	}

	// The request as Kiro saw it; recoveries extend it.
	currentReq := anthropicReq
	var hidden recoveredExchange
	convID := shortID(cwReq.ConversationState.ConversationId)
	var readErr error
	var silence time.Duration // how long the backend had been silent when the read failed
	recovery := &recoverySender{
		cfg: cfg, token: &token, ident: &ident, cw: &cwReq, body: &cwReqBody,
		reasoningStripped: &reasoningStripped, switches: &switches, maxSwitches: maxSwitches,
		refreshedFor: refreshedFor, adopt: adopt, logInfo: lg.LogInfo, logError: lg.LogError,
	}
	for recoveries := 0; ; {
		backendBody := newLastReadReader(resp.Body, time.Now())
		body := io.TeeReader(streamFirstByteReader{backendBody, &timing.firstByte}, &rawResp)
		readErr = nil
		for {
			payload, err := parser.ReadFramePayload(body)
			if err != nil {
				// Only io.EOF on a frame boundary is a finished response. A stream
				// that ends inside a frame, a frame with impossible lengths or a
				// transport error means the backend did not finish the answer.
				if err != io.EOF {
					readErr = err
				}
				break
			}
			if timing.firstFrame.IsZero() {
				timing.firstFrame = time.Now()
			}
			events := translator.Translate(payload)
			if len(events) == 0 {
				continue
			}
			if timing.firstContent.IsZero() {
				timing.firstContent = time.Now()
				firstEventAfter = timing.firstContent.Sub(sentAt)
			}
			if timing.firstDelta.IsZero() {
				for _, e := range events {
					if e.Event == "content_block_delta" {
						timing.firstDelta = time.Now()
						break
					}
				}
			}
			restoreToolNames(events, toolNames)
			emitter.push(events)
		}
		if ctx.Err() != nil {
			break
		}
		silence = backendBody.silence()
		kind := interruptionKind(readErr, silence, cfg.Network.BackendIdleCutAfter, translator, emitter)
		if kind == interruptNone {
			break
		}
		cause := interruptionCause(kind, readErr, silence, cfg.Network.BackendIdleCutAfter)
		if !cfg.Advanced.InterruptedToolRecovery || recoveries >= maxRecoveries {
			// Path 3: recovery is off or used up.
			why := "recovery is off (advanced.interrupted_tool_recovery)"
			if cfg.Advanced.InterruptedToolRecovery {
				why = fmt.Sprintf("%d recoveries in a row already", recoveries)
			}
			lg.LogError(fmt.Sprintf("Interrupted response convId=%s (%s), backend silent %s, %s since sent, after %d events - path 3, %s: failing the response: %v",
				convID, cause, silence.Round(time.Millisecond), time.Since(sentAt).Round(time.Millisecond), eventCount, why, readErr))
			if kind == interruptTruncated || recoveries >= maxRecoveries || isBackendIdleCut(readErr, silence, cfg.Network.BackendIdleCutAfter) {
				// Resending as it is cannot help (an idle cut is cut again):
				// an error the client does not resend, as without streaming.
				sendNonRetryableErrorEvent(w, interruptionErrorMessage(kind, silence, recoveries))
			} else {
				sendErrorEvent(w, flusher, "error", fmt.Errorf("CodeWhisperer Error: the response was interrupted (%s): %v", cause, readErr))
			}
			return ""
		}
		recoveries++
		text, tools := emitter.endAttempt()
		var what string
		if kind == interruptResend && strings.TrimSpace(text) == "" {
			// Path 1: no answer content reached the client; send the same request again.
			what = "resending the same request"
			if !sleepCtx(ctx, recoveryBackoff()) {
				break
			}
		} else {
			// Path 2: answer the interrupted attempt and ask for the rest.
			turns := recoveryTurns(text, tools, kind == interruptTruncated, isBackendIdleCut(readErr, silence, cfg.Network.BackendIdleCutAfter))
			hidden.Turns = append(hidden.Turns, turns...)
			if strings.TrimSpace(text) != "" {
				hidden.LeadTexts = append(hidden.LeadTexts, text)
			}
			currentReq = extendedRequest(currentReq, turns)
			if err := recovery.prepare(currentReq); err != nil {
				sendErrorEvent(w, flusher, "Failed to serialize request", err)
				return ""
			}
			what = describeRecovery(tools)
		}
		lg.LogWarn(fmt.Sprintf("Interrupted response convId=%s (%s), backend silent %s, %s since sent, after %d events - path %s, recovery %d of %d: %s",
			convID, cause, silence.Round(time.Millisecond), time.Since(sentAt).Round(time.Millisecond), eventCount,
			recoveryPath(kind, text), recoveries, maxRecoveries, what))
		resp.Body.Close()
		resp = nil
		logMetering()
		next, err := recovery.sendWith(ctx, func(req *http.Request) (*http.Response, error) {
			return timing.dispatch(req, recoveries)
		})
		if err != nil {
			if clientGone("before the recovery request was answered") {
				return ""
			}
			rejection, terminal := classifyRecoveryError(err, ident, token, rejected(anthropicReq.Model, &cwReq, len(cwReqBody), inputLimit, nil))
			errorLine := fmt.Sprintf("Recovery request convId=%s failed: %v", convID, err)
			if rejection.hint != "" {
				errorLine += " - " + rejection.hint
			}
			lg.LogError(errorLine)
			if terminal {
				sendClientError(w, rejection)
				return ""
			}
			sendErrorEvent(w, flusher, "error", errors.New(recoveryFailureMessage(err)))
			return ""
		}
		resp = next
		sentAt = timing.attempts[len(timing.attempts)-1].dispatched
		translator = parser.NewStreamTranslator()
		rawResp.Reset()
	}

	if readErr != nil && ctx.Err() == nil {
		lg.LogError(fmt.Sprintf("CodeWhisperer response read failed convId=%s after %d events, %s since sent, backend silent %s: %v",
			convID, eventCount, time.Since(sentAt).Round(time.Millisecond), silence.Round(time.Millisecond), readErr))
		// No content_block_stop, message_delta or message_stop: the client must
		// see an unfinished answer as an error (overloaded, so it retries).
		sendErrorEvent(w, flusher, "error", fmt.Errorf("CodeWhisperer Error: the response ended before it was complete: %v", readErr))
		return ""
	}

	// Debug: Save raw response for analysis
	if cfg.Advanced.DebugMode {
		debug.WriteDebugFile("cw-response", rawResp.Bytes())
	}
	logMetering()

	if clientGone("mid-response") {
		return responseText.String()
	}

	// Close the open blocks and send the held tool calls.
	emitter.push(func() []parser.SSEEvent {
		events := translator.Finish()
		restoreToolNames(events, toolNames)
		return events
	}())
	finalTools := emitter.heldTools()
	emitter.flushTools()
	if len(hidden.Turns) > 0 {
		ids := make([]string, 0, len(finalTools))
		for _, t := range finalTools {
			ids = append(ids, t.id)
		}
		recoveredTurns.put(recoveryKeys(recoveryScope(anthropicReq), ids, responseText.String()), hidden)
	}

	contextPct, hasContextPct := translator.ContextUsage()
	inputTokens := inputTokensFor(contextPct, hasContextPct, inputLimit, len(cwReqBody))

	if translator.Emitted() || emitter.next > 0 {
		rememberReasoning(cwReq.ConversationState.CurrentMessage.UserInputMessage.ModelId, cwReq.scope,
			translator.Reasoning(), translator.ToolUseIDs(), translator.Text())

		if cfg.Advanced.ComparisonMode {
			textPreview := responseText.String()
			if len(textPreview) > 80 {
				textPreview = textPreview[:80]
			}
			lg.LogComparison(sessionID, requestID, fmt.Sprintf("Kiro: %d events, preview=%q (%d bytes), tools=%d",
				eventCount, textPreview, rawResp.Len(), toolBlockCount))
		} else {
			lg.LogInfo(fmt.Sprintf("Parser: %d events, hasText=%v, hasToolUse=%v (tools=%d), queueWait=%s firstEvent=%s stopReason=%s reasoningChars=%d%s%s",
				eventCount, hasTextContent, toolBlockCount > 0, toolBlockCount,
				queueWait.Round(time.Millisecond), firstEventAfter.Round(time.Millisecond),
				backendStopReasonLabel(translator.BackendStopReason()), translator.ReasoningChars(),
				contextPctField(contextPct, hasContextPct), servedModelField(translator.ServedModel())))
		}

		sendSSEEvent(w, flusher, "message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": translator.StopReason(), "stop_sequence": nil},
			"usage": usageObject(inputTokens, estimatedOutputTokens(outputChars)),
		}, capturedEvents)
		sendSSEEvent(w, flusher, "message_stop", map[string]any{"type": "message_stop"}, capturedEvents)
		timing.outcome = "complete"
	} else if translator.StopReason() == "max_tokens" {
		// The model spent its whole output budget (on reasoning) before it
		// wrote anything. Say so in a normal message instead of an error.
		lg.LogError(outputLimitLogLine(translator.BackendStopReason(), translator.ReasoningChars(), rawResp.Len()))
		timing.outcome = "output_limit"
		sendSSEEvent(w, flusher, "content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         0,
			"content_block": map[string]any{"type": "text", "text": ""},
		}, capturedEvents)
		sendSSEEvent(w, flusher, "content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": 0,
			"delta": map[string]any{"type": "text_delta", "text": outputLimitNote},
		}, capturedEvents)
		sendSSEEvent(w, flusher, "content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}, capturedEvents)
		sendSSEEvent(w, flusher, "message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": "max_tokens", "stop_sequence": nil},
			"usage": usageObject(inputTokens, 0),
		}, capturedEvents)
		sendSSEEvent(w, flusher, "message_stop", map[string]any{"type": "message_stop"}, capturedEvents)
		responseText.WriteString(outputLimitNote)
	} else {
		// No events parsed - send an empty response to prevent Claude Code from hanging
		lg.LogError(fmt.Sprintf("WARNING: Parser returned 0 events from %d bytes response (stopReason=%s reasoningChars=%d)",
			rawResp.Len(), backendStopReasonLabel(translator.BackendStopReason()), translator.ReasoningChars()))
		lg.LogError("Sending empty response due to no parsed events")
		timing.outcome = "empty_response"
		contentBlockStart := map[string]any{
			"content_block": map[string]any{"text": "[Error: No response received from backend]", "type": "text"},
			"index":         0,
			"type":          "content_block_start",
		}
		sendSSEEvent(w, flusher, "content_block_start", contentBlockStart, capturedEvents)
		sendSSEEvent(w, flusher, "content_block_stop", map[string]any{"index": 0, "type": "content_block_stop"}, capturedEvents)
		sendSSEEvent(w, flusher, "message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil},
			"usage": usageObject(inputTokens, 0),
		}, capturedEvents)
		sendSSEEvent(w, flusher, "message_stop", map[string]any{"type": "message_stop"}, capturedEvents)
		responseText.WriteString("[Error: No response received from backend]")
	}

	result := responseText.String()

	// Validate response - warn on suspiciously short/malformed responses
	if len(result) > 0 && len(result) < 10 {
		trimmed := strings.TrimSpace(result)
		// Check for responses that look like truncated JSON/code
		if trimmed == "{" || trimmed == "[" || trimmed == "```" ||
			strings.HasPrefix(trimmed, "{") && !strings.HasSuffix(trimmed, "}") {
			lg.LogError(fmt.Sprintf("WARNING: Suspiciously short/truncated response detected: %q", result))
		}
	}

	return result
}

// getTokenFilePath returns the cross-platform token file path
func getTokenFilePath() string {
	path := tokenFilePathFor(profile.Active())
	if path == "" {
		fmt.Println("Failed to get user home directory")
		os.Exit(1)
	}
	return path
}

// getLoginConfigPath returns the path for login config file
func getLoginConfigPath() string {
	homeDir, _ := os.UserHomeDir()
	return filepath.Join(homeDir, ".aws", "sso", "cache", profile.LoginConfigFileName())
}

// readLoginConfig reads the saved login configuration
func readLoginConfig() (*LoginConfig, error) {
	path := getLoginConfigPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var config LoginConfig
	if err := jsonStr.Unmarshal(data, &config); err != nil {
		return nil, err
	}
	return &config, nil
}

// saveLoginConfig saves the login configuration for future use
func saveLoginConfig(config *LoginConfig) error {
	path := getLoginConfigPath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := jsonStr.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// logout deletes saved login config and tokens. It is the same operation
// the TUI runs: the target is resolved once, and the files go under the
// token file lock, so a refresh or a discovery in another process cannot
// put them back.
func logout() {
	tokenMutex.Lock()
	cachedToken = nil
	tokenMutex.Unlock()

	configPath := getLoginConfigPath()
	tokenPath := getTokenFilePath()

	configDeleted, tokenDeleted, err := cmd.RemoveLogin(configPath, tokenPath)
	if err != nil {
		fmt.Printf("Logout failed: %v\n", err)
		os.Exit(1)
	}

	if configDeleted || tokenDeleted {
		fmt.Println("Logged out successfully.")
		if configDeleted {
			fmt.Println("  - Deleted login config")
		}
		if tokenDeleted {
			fmt.Println("  - Deleted auth token")
		}
	} else {
		fmt.Println("Already logged out (no saved credentials found).")
	}
}

// hasValidToken checks if there's a valid (non-expired) token
func hasValidToken() bool {
	tokenPath := getTokenFilePath()
	data, err := os.ReadFile(tokenPath)
	if err != nil {
		return false
	}

	var token TokenData
	if err := json.Unmarshal(data, &token); err != nil {
		return false
	}

	// Check if token exists and has required fields
	if token.AccessToken == "" {
		return false
	}

	// Check expiration if present
	if token.ExpiresAt != "" {
		expiresAt, err := time.Parse(time.RFC3339, token.ExpiresAt)
		if err == nil && time.Now().After(expiresAt) {
			return false // Token expired
		}
	}

	return true
}

// LoginMethod represents a login option for the interactive menu
type LoginMethod struct {
	Name string
	Desc string
}

// normalizeStartUrl converts short input to full URL
// Examples: "d5" -> "https://d5.awsapps.com/start"
//
//	"my-company" -> "https://my-company.awsapps.com/start"
func normalizeStartUrl(input string) string {
	input = strings.TrimSpace(input)
	if strings.HasPrefix(input, "https://") {
		return input
	}
	// Remove any partial suffixes the user might have typed
	input = strings.TrimSuffix(input, ".awsapps.com/start")
	input = strings.TrimSuffix(input, ".awsapps.com")
	input = strings.TrimSuffix(input, "/start")
	return fmt.Sprintf("https://%s.awsapps.com/start", input)
}

// getAWSRegions returns available AWS regions for SSO
func getAWSRegions() []string {
	return []string{
		"us-east-1",      // N. Virginia (default)
		"us-east-2",      // Ohio
		"us-west-1",      // N. California
		"us-west-2",      // Oregon
		"eu-west-1",      // Ireland
		"eu-west-2",      // London
		"eu-west-3",      // Paris
		"eu-central-1",   // Frankfurt
		"eu-north-1",     // Stockholm
		"ap-southeast-1", // Singapore
		"ap-southeast-2", // Sydney
		"ap-northeast-1", // Tokyo
		"ap-northeast-2", // Seoul
		"ap-south-1",     // Mumbai
		"sa-east-1",      // Sao Paulo
		"ca-central-1",   // Canada
	}
}

// interactiveLogin presents an interactive menu for first-time login
func interactiveLogin() *LoginConfig {
	methods := []LoginMethod{
		{"Github", "Social login via Github"},
		{"Google", "Social login via Google"},
		{"AWS Builder ID", "Free AWS developer account"},
		{"Enterprise Identity Center", "Organization SSO (requires start URL)"},
	}

	templates := &promptui.SelectTemplates{
		Label:    "{{ . }}",
		Active:   "\U0001F449 {{ .Name | cyan }} - {{ .Desc }}",
		Inactive: "   {{ .Name | white }} - {{ .Desc | faint }}",
		Selected: "\u2714 {{ .Name | green }}",
	}

	prompt := promptui.Select{
		Label:     "Select login method",
		Items:     methods,
		Templates: templates,
		Size:      4,
	}

	idx, _, err := prompt.Run()
	if err != nil {
		fmt.Printf("Login cancelled: %v\n", err)
		os.Exit(1)
	}

	// Map selection to config
	switch idx {
	case 0: // GitHub
		return &LoginConfig{Method: "github"}
	case 1: // Google
		return &LoginConfig{Method: "google"}
	case 2: // AWS Builder ID
		return &LoginConfig{Method: "builderid"}
	case 3: // Enterprise Identity Center
		return interactiveIdCLogin()
	}

	return &LoginConfig{Method: "github"}
}

// interactiveIdCLogin handles the IdC-specific prompts
func interactiveIdCLogin() *LoginConfig {
	// URL prompt with smart completion
	urlPrompt := promptui.Prompt{
		Label: "Start URL (e.g., 'd5' or 'https://d5.awsapps.com/start')",
		Validate: func(input string) error {
			if strings.TrimSpace(input) == "" {
				return fmt.Errorf("start URL is required")
			}
			return nil
		},
	}

	urlInput, err := urlPrompt.Run()
	if err != nil {
		fmt.Printf("Login cancelled: %v\n", err)
		os.Exit(1)
	}

	startUrl := normalizeStartUrl(urlInput)
	fmt.Printf("Using URL: %s\n", startUrl)

	// Region selection with search
	regions := getAWSRegions()

	regionPrompt := promptui.Select{
		Label: "AWS Region",
		Items: regions,
		Size:  8,
		Searcher: func(input string, idx int) bool {
			region := regions[idx]
			input = strings.ToLower(input)
			return strings.Contains(region, input)
		},
		StartInSearchMode: true,
	}

	_, region, err := regionPrompt.Run()
	if err != nil {
		fmt.Printf("Login cancelled: %v\n", err)
		os.Exit(1)
	}

	return &LoginConfig{
		Method:   "idc",
		StartUrl: startUrl,
		Region:   region,
	}
}

const (
	kiroAuthEndpoint = "https://prod.us-east-1.auth.desktop.kiro.dev"
)

// generatePKCE generates PKCE code verifier and challenge
func generatePKCE() (verifier string, challenge string, err error) {
	// Generate 32 random bytes for code verifier
	verifierBytes := make([]byte, 32)
	if _, err := rand.Read(verifierBytes); err != nil {
		return "", "", fmt.Errorf("failed to generate random bytes: %v", err)
	}

	// Base64URL encode the verifier
	verifier = base64.RawURLEncoding.EncodeToString(verifierBytes)

	// Generate challenge as SHA256 hash of verifier, base64url encoded
	hash := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(hash[:])

	return verifier, challenge, nil
}

// generateState generates a random state parameter for CSRF protection
func generateState() (string, error) {
	stateBytes := make([]byte, 16)
	if _, err := rand.Read(stateBytes); err != nil {
		return "", fmt.Errorf("failed to generate state: %v", err)
	}
	return fmt.Sprintf("%x", stateBytes), nil
}

// noBrowser is set by `login --no-browser`: openBrowser then only prints the URL.
var noBrowser bool

// extractNoBrowserFlag removes --no-browser from args and records it.
func extractNoBrowserFlag(args []string) []string {
	kept := args[:0:0]
	for _, a := range args {
		if a == "--no-browser" {
			noBrowser = true
			continue
		}
		kept = append(kept, a)
	}
	return kept
}

// openBrowser opens the specified URL in the default browser
func openBrowser(url string) error {
	if noBrowser {
		fmt.Printf("Open this URL in the browser signed in as the identity you want:\n%s\n", url)
		return nil
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default: // Linux and others
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

// proxyBaseURL returns the local proxy base URL from configured port (default 8080).
func proxyBaseURL() string {
	port := config.Get().Server.Port
	if port == "" {
		port = "8080"
	}
	return "http://localhost:" + port
}

// proxyReachable reports whether a proxy is already answering /health at baseURL.
func proxyReachable(baseURL string) bool {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get(baseURL + "/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// printCreditsInfo prints one identity's credit snapshot.
func printCreditsInfo(info cmd.CreditsInfo) {
	pct := 0.0
	if info.CreditsLimit > 0 {
		pct = info.CreditsUsed / info.CreditsLimit * 100
	}
	fmt.Printf("Plan:      %s\n", info.SubscriptionName)
	fmt.Printf("Used:      %.1f / %.0f (%.0f%%)\n", info.CreditsUsed, info.CreditsLimit, pct)
	fmt.Printf("Remaining: %.1f\n", info.CreditsRemaining)
	fmt.Printf("Resets in: %d days\n", info.DaysUntilReset)
}

// printAllIdentitiesCredits prints the credit snapshot of the launched profile
// and of every configured fallback, in failover order. Identities that were
// never logged in are listed as such. Returns false when any lookup failed.
func printAllIdentitiesCredits() bool {
	defer profile.ResetIdentity()
	ok := true
	names := append([]string{profile.Name()}, config.Get().Auth.FallbackProfiles...)
	for i, raw := range names {
		name, err := profile.Validate(raw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			ok = false
			continue
		}
		label := name
		if label == "" {
			label = profile.DefaultLabel
		}
		role := "primary"
		if i > 0 {
			role = fmt.Sprintf("fallback %d", i)
		}
		fmt.Printf("== %s (%s)\n", label, role)
		if !identityHasToken(name) {
			// Select the profile explicitly even for the default one, so a shell
			// that exported CLAUDE2KIRO_PROFILE does not log the wrong identity in.
			hint := "CLAUDE2KIRO_PROFILE=" + name + " claude2kiro login"
			if name == "" {
				hint = "CLAUDE2KIRO_PROFILE= claude2kiro login"
			}
			fmt.Printf("not logged in: %s\n\n", hint)
			continue
		}
		if err := profile.SwitchTo(name); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			ok = false
			continue
		}
		invalidateTokenCache()
		// A reserve logged in days ago may hold an expired access token.
		if err := refreshTokenIfStale(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %s: %v\n", label, err)
			ok = false
			continue
		}
		info := cmd.GetCreditsInfo()
		if info.Error != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", info.Error)
			ok = false
		} else {
			printCreditsInfo(info)
		}
		fmt.Println()
	}
	return ok
}

// openCreditsDashboard opens the live web dashboard, telling the user to start
// the proxy first if it isn't reachable. Triggered by `claude2kiro credits --web`.
func openCreditsDashboard() {
	base := proxyBaseURL()
	url := base + "/dashboard"
	if !proxyReachable(base) {
		fmt.Fprintf(os.Stderr, "Proxy not reachable at %s.\nStart it first with `claude2kiro server` (or `claude2kiro desktop`), then re-run.\n", base)
		fmt.Printf("Dashboard URL (once the proxy is up): %s\n", url)
		os.Exit(1)
	}
	fmt.Printf("Opening live dashboard: %s\n", url)
	if err := openBrowser(url); err != nil {
		fmt.Fprintf(os.Stderr, "Could not open browser automatically: %v\nOpen this URL manually: %s\n", err, url)
		os.Exit(1)
	}
}

// claudeDesktopPIDs returns the PIDs of running Claude Desktop GUI processes
// (the Store app's Claude.exe), excluding the embedded claude-code CLI under
// Claude-3p so we never kill an active Code-tab session. Windows-only detail;
// returns nil elsewhere.
func claudeDesktopPIDs() []int {
	if runtime.GOOS != "windows" {
		return nil
	}
	// Identify the Store GUI processes while excluding the embedded claude-code
	// CLI (whose Path contains "claude-code"). Store-app processes frequently
	// return a null/inaccessible Path, so path matching alone silently misses a
	// running Desktop — the exact failure that let `desktop` focus a stale
	// instance instead of restarting it. So we positively identify a process as
	// Desktop if EITHER its Path is under WindowsApps\...Claude..., OR (when Path
	// is inaccessible) it carries a visible main window. The claude-code CLI is
	// headless (no MainWindowHandle) and its Path, when readable, contains
	// "claude-code" — so neither branch can ever select it.
	out, err := exec.Command("powershell", "-NoProfile", "-Command",
		`Get-Process claude -ErrorAction SilentlyContinue | Where-Object { ($_.Path -like '*WindowsApps*Claude*') -or (($null -eq $_.Path) -and ($_.MainWindowHandle -ne 0)) } | Where-Object { $_.Path -notlike '*claude-code*' } | Select-Object -ExpandProperty Id`).Output()
	if err != nil {
		return nil
	}
	var pids []int
	for line := range strings.FieldsSeq(string(out)) {
		if n, err := strconv.Atoi(strings.TrimSpace(line)); err == nil {
			pids = append(pids, n)
		}
	}
	return pids
}

// killClaudeDesktop force-stops every Claude Desktop GUI process and waits for
// them to actually exit. Because Desktop is a single-instance Store app, a
// relaunch that races a still-dying process just refocuses the old window (with
// its stale config), so we poll until no Desktop PIDs remain before returning.
// The embedded claude-code CLI is never in the target set (see claudeDesktopPIDs).
func killClaudeDesktop() error {
	for _, pid := range claudeDesktopPIDs() {
		_ = exec.Command("powershell", "-NoProfile", "-Command",
			fmt.Sprintf("Stop-Process -Id %d -Force -ErrorAction SilentlyContinue", pid)).Run()
	}
	// Wait up to ~5s for the process table to clear.
	for range 25 {
		if len(claudeDesktopPIDs()) == 0 {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	if remaining := claudeDesktopPIDs(); len(remaining) > 0 {
		return fmt.Errorf("processes still running after kill: %s", joinInts(remaining))
	}
	return nil
}

// claudeDesktopInstalled reports whether the Claude Desktop package is
// installed for the current user (matched by the package family the launch
// AppUserModelId belongs to).
func claudeDesktopInstalled() bool {
	out, err := exec.Command("powershell", "-NoProfile", "-Command",
		`(Get-AppxPackage -Name Claude -ErrorAction SilentlyContinue).PackageFamilyName`).Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "Claude_pzs8sxrjxfjjc")
}

// ensureClaudeDesktopInstalled installs Claude Desktop via winget when the
// package is missing, prompting first. Returns whether this call performed
// the install (so the caller can show first-run guidance).
func ensureClaudeDesktopInstalled() (bool, error) {
	if claudeDesktopInstalled() {
		return false, nil
	}
	fmt.Println("Claude Desktop is not installed on this machine.")
	if !promptYesNo("Install it now?") {
		return false, fmt.Errorf("Claude Desktop is required — install it from https://claude.ai/download and re-run 'claude2kiro desktop'")
	}
	if _, err := exec.LookPath("winget"); err == nil {
		install := exec.Command("winget", "install", "--id", "Anthropic.Claude",
			"-e", "--accept-package-agreements", "--accept-source-agreements")
		install.Stdin, install.Stdout, install.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := install.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "winget install failed: %v\n", err)
		} else if claudeDesktopInstalled() {
			fmt.Println("Claude Desktop installed.")
			return true, nil
		}
	}
	// Fallback: hand off to the download page.
	_ = openBrowser("https://claude.ai/download")
	return false, fmt.Errorf("could not install automatically — install Claude Desktop from https://claude.ai/download, then re-run 'claude2kiro desktop'")
}

// desktopGatewayDummyAPIKey is a placeholder credential written into Desktop's
// gateway config to satisfy its custom3p validator. The local proxy performs no
// auth on incoming requests, so the value is never checked — it only needs to be
// non-empty.
const desktopGatewayDummyAPIKey = exportProxyAPIKey

// ensureDesktopGatewayConfig writes Claude Desktop's managed gateway config
// (%LOCALAPPDATA%\Claude-3p\configLibrary) pointing every Desktop surface
// (Chat, Cowork, Code) at the local proxy. Desktop reads this only at launch,
// so callers must (re)start Desktop afterwards. A managed config that isn't
// ours is left untouched.
func ensureDesktopGatewayConfig(baseURL string) error {
	localAppData, err := desktopLocalAppData()
	if err != nil {
		return err
	}
	dir := filepath.Join(localAppData, "Claude-3p", "configLibrary")
	metaPath := filepath.Join(dir, "_meta.json")
	entryPath := filepath.Join(dir, desktopcfg.GatewayID+".json")

	// Both files are read before either is written, so one that can't be
	// parsed leaves the configuration as it was.
	meta, err := desktopcfg.ReadObject(metaPath)
	if err != nil {
		return err
	}
	if applied, _ := meta["appliedId"].(string); applied != "" && applied != desktopcfg.GatewayID {
		// Error (not warning): launching Desktop anyway would silently
		// route traffic somewhere other than the local proxy.
		return fmt.Errorf("Claude Desktop already has a different managed config applied (%s) — leaving it untouched", applied)
	}
	entry, err := desktopcfg.ReadObject(entryPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	// A newer Claude Desktop build tightened its custom3p validator: a "gateway"
	// provider must declare a credential, even one the local proxy ignores.
	// Without it, Desktop rejects the whole config ("no credential configured
	// for provider gateway: set inferenceCredentialKind ...") and refuses to
	// route. The proxy doesn't check the key, so a static dummy satisfies it.
	// The flat key is inferenceGatewayApiKey (confirmed from Desktop's own
	// schema: kind "static" → apiKey flatKey:"inferenceGatewayApiKey"); an
	// unrecognized field like inferenceApiKey is silently ignored, leaving the
	// gateway credential-less and the config rejected.
	for key, value := range desktopcfg.FeatureDefaults {
		if entry[key] == nil {
			entry[key] = value
		}
	}
	entry["inferenceProvider"] = "gateway"
	entry["inferenceGatewayBaseUrl"] = baseURL
	entry["inferenceCredentialKind"] = "static"
	entry["inferenceGatewayApiKey"] = desktopGatewayDummyAPIKey
	if err := desktopcfg.WriteObject(entryPath, entry); err != nil {
		return err
	}

	// The entry is listed after it exists. Other entries stay.
	entries, _ := meta["entries"].([]any)
	listed := slices.ContainsFunc(entries, func(e any) bool {
		m, _ := e.(map[string]any)
		return m["id"] == desktopcfg.GatewayID
	})
	if !listed {
		entries = append(entries, map[string]any{"id": desktopcfg.GatewayID, "name": "Claude2Kiro (local proxy)"})
	}
	meta["appliedId"] = desktopcfg.GatewayID
	meta["entries"] = entries
	if err := desktopcfg.WriteObject(metaPath, meta); err != nil {
		return err
	}

	return ensureDesktopDeploymentMode(filepath.Dir(dir))
}

// ensureDesktopDeploymentMode un-parks the 3p profile. Desktop's startup gate
// (decompiled from app.asar) is:
//
//	use3pProfile = configValid && (disableClaudeAiSignIn || deploymentMode != "1p")
//
// where deploymentMode persists in <Claude-3p>/claude_desktop_config.json.
// When Desktop rejects a managed config (e.g. the pre-v1.6.4 credential-key
// bug), it parks the profile with deploymentMode "1p" — and that value is
// sticky: every later launch boots the consumer profile (user's own claude.ai
// subscription) even once the gateway config is valid again. Flip it back to
// "3p", preserving every other preference in the file. A missing file is fine
// (mode undefined ≠ "1p" passes the gate), so only rewrite an existing one.
func ensureDesktopDeploymentMode(profileDir string) error {
	path := filepath.Join(profileDir, "claude_desktop_config.json")
	// A missing file reads as empty: its mode already passes the gate.
	cfg, err := desktopcfg.ReadObject(path)
	if err != nil {
		return err
	}
	if mode, _ := cfg["deploymentMode"].(string); mode != "1p" {
		return nil // not parked; nothing to do
	}
	cfg["deploymentMode"] = "3p"
	fmt.Println("Claude Desktop's 3p profile was parked in consumer mode (deploymentMode \"1p\") — re-enabling gateway mode.")
	return desktopcfg.WriteObject(path, cfg)
}

// launchDesktop ensures Claude Desktop is installed, the proxy is up, and the
// gateway config points at it; optionally restarts Claude Desktop (prompting
// first if it's already running, since Desktop reads the gateway config only
// at launch), then launches the app. Triggered by `claude2kiro desktop`.
func launchDesktop() {
	if runtime.GOOS != "windows" {
		fmt.Fprintf(os.Stderr, "`desktop` currently supports Windows (Claude Desktop Store app) only.\n")
		os.Exit(1)
	}

	// 1. Require a valid token (same gate as `run`).
	if _, err := getToken(); err != nil {
		fmt.Fprintf(os.Stderr, "No token found. Run 'claude2kiro login' first.\n")
		os.Exit(1)
	}

	// 1b. Make sure Claude Desktop itself is installed (fresh machine).
	freshInstall, err := ensureClaudeDesktopInstalled()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}

	// 2. Ensure the proxy is reachable; Desktop's gateway config points at it.
	base := proxyBaseURL()
	if proxyReachable(base) {
		fmt.Printf("Proxy already running at %s.\n", base)
	} else {
		fmt.Printf("Proxy not running — starting it in the background...\n")
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Could not locate own binary: %v\n", err)
			os.Exit(1)
		}
		// Start the proxy on the same port proxyBaseURL()/the health check use,
		// so a non-default configured port doesn't cause a silent mismatch.
		port := config.Get().Server.Port
		if port == "" {
			port = "8080"
		}
		srv := exec.Command(exe, "server", port)
		srv.Stdout, srv.Stderr = nil, nil
		if err := srv.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "Failed to start proxy: %v\n", err)
			os.Exit(1)
		}
		// Wait briefly for /health to come up.
		ok := false
		for range 20 {
			if proxyReachable(base) {
				ok = true
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if !ok {
			fmt.Fprintf(os.Stderr, "Proxy did not become healthy at %s in time.\n", base)
			os.Exit(1)
		}
		fmt.Printf("Proxy is up at %s (PID %d).\n", base, srv.Process.Pid)
	}

	// 2b. Point Desktop's managed gateway config at the proxy. Without this,
	// a fresh machine would launch Desktop routed straight to Anthropic.
	if err := ensureDesktopModelsGatewayConfig(base); err != nil {
		if !errors.Is(err, errDesktopRoutesMissing) {
			fmt.Fprintf(os.Stderr, "Failed to write Claude Desktop gateway config: %v\n", err)
			os.Exit(1)
		}
		// An older proxy is on the port: point Desktop at its plain routes so
		// it still works, and say how to get the Kiro model list.
		fmt.Fprintln(os.Stderr, "The running proxy has no /desktop model routes. Desktop will use its plain routes; restart the proxy on the current version to get the full Kiro model list.")
		if err := ensureDesktopGatewayConfig(base); err != nil {
			fmt.Fprintf(os.Stderr, "Failed to write Claude Desktop gateway config: %v\n", err)
			os.Exit(1)
		}
	}

	// 3. If Claude Desktop is already running, prompt before killing it.
	//    A restart is how Desktop picks up gateway/model/config changes — and
	//    because it's a single-instance Store app, relaunching without a full
	//    restart just refocuses the existing window with the stale config.
	if pids := claudeDesktopPIDs(); len(pids) > 0 {
		fmt.Printf("Claude Desktop is already running (PID %s).\n", joinInts(pids))
		fmt.Print("Restart it so config changes take effect? [y/N]: ")
		reader := bufio.NewReader(os.Stdin)
		ans, _ := reader.ReadString('\n')
		ans = strings.ToLower(strings.TrimSpace(ans))
		if ans == "y" || ans == "yes" {
			if err := killClaudeDesktop(); err != nil {
				fmt.Fprintf(os.Stderr, "Could not fully stop Claude Desktop: %v\n", err)
				fmt.Fprintln(os.Stderr, "Launching would only refocus the stale instance — aborting.")
				os.Exit(1)
			}
			fmt.Println("Stopped existing Claude Desktop. Relaunching...")
		} else {
			fmt.Println("Leaving the running instance as-is. Nothing launched.")
			return
		}
	}

	// 3b. Desktop is closed now, so the file it keeps its MCP servers in can be
	// written.
	localAppData, err := desktopLocalAppData()
	added := 0
	if err == nil {
		added, err = copyDesktopMCPServers(localAppData)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Could not copy the MCP servers to the gateway profile: %v\n", err)
	} else if added > 0 {
		fmt.Printf("Added %d MCP server(s) of your claude.ai profile to the gateway profile.\n", added)
	}

	// 4. Launch the Claude Desktop Store app via its AppUserModelId.
	const appID = `Claude_pzs8sxrjxfjjc!Claude`
	launch := exec.Command("explorer.exe", `shell:AppsFolder\`+appID)
	if err := launch.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to launch Claude Desktop: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Launched Claude Desktop.")
	if freshInstall {
		fmt.Println()
		fmt.Println("First launch asks for a claude.ai sign-in. Model traffic routes through the")
		fmt.Println("local proxy to your Kiro subscription, not to the signed-in account — but")
		fmt.Println("Desktop gates its surfaces by plan client-side: Chat works on a free account;")
		fmt.Println("the Code and Cowork tabs need a paid seat (Pro/Team) to unlock.")
	}
}

// joinInts formats a slice of ints as a comma-separated string.
func joinInts(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

type socialDeviceAuthorization struct {
	DeviceCode              string `json:"deviceCode"`
	ExpiresInMilliseconds   int    `json:"expiresInMilliseconds"`
	IntervalInMilliseconds  int    `json:"intervalInMilliseconds"`
	UserCode                string `json:"userCode"`
	VerificationURI         string `json:"verificationUri"`
	VerificationURIComplete string `json:"verificationUriComplete"`
}

type socialDevicePollResponse struct {
	AccessToken      string `json:"accessToken"`
	RefreshToken     string `json:"refreshToken"`
	ProfileArn       string `json:"profileArn"`
	IdentityProvider string `json:"identityProvider"`
	Status           string `json:"status"`
	ExpiresIn        int    `json:"expiresIn"`
}

// deviceStatusError is a non-200 answer from the device authorization service.
type deviceStatusError struct {
	Status int
	Body   string
}

func (e *deviceStatusError) Error() string {
	return fmt.Sprintf("request failed (status %d): %s", e.Status, e.Body)
}

func postSocialDeviceJSON(ctx context.Context, client *http.Client, endpoint string, payload any, result any) error {
	body, err := jsonStr.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", kiroide.UserAgent())
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return &deviceStatusError{Status: resp.StatusCode, Body: string(responseBody)}
	}
	if err := jsonStr.Unmarshal(responseBody, result); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func startSocialDeviceAuthorization(client *http.Client, endpoint, provider string) (socialDeviceAuthorization, error) {
	var auth socialDeviceAuthorization
	err := postSocialDeviceJSON(context.Background(), client, endpoint+"/oauth/device/authorization", map[string]string{
		"clientId":      "kiro-cli",
		"loginProvider": provider,
	}, &auth)
	if err != nil {
		return auth, err
	}
	if auth.DeviceCode == "" || auth.UserCode == "" || auth.VerificationURIComplete == "" {
		return auth, fmt.Errorf("device authorization response is incomplete")
	}
	return auth, nil
}

func pollSocialDeviceAuthorization(ctx context.Context, client *http.Client, endpoint, deviceCode string) (socialDevicePollResponse, error) {
	var poll socialDevicePollResponse
	err := postSocialDeviceJSON(ctx, client, endpoint+"/oauth/device/poll", map[string]string{
		"clientId":   "kiro-cli",
		"deviceCode": deviceCode,
	}, &poll)
	return poll, err
}

// loginSocial uses Kiro's device authorization flow. Unlike the legacy PKCE
// portal, it does not depend on a localhost redirect URI accepted by the web
// application and is the supported fallback exposed by kiro-cli.
func loginSocial(provider string) {
	fmt.Printf("Starting login with %s...\n", provider)
	client := &http.Client{Timeout: 30 * time.Second}
	auth, err := startSocialDeviceAuthorization(client, kiroAuthEndpoint, provider)
	if err != nil {
		fmt.Printf("Failed to start device authorization: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Authorization code: %s\n", auth.UserCode)
	if !noBrowser {
		fmt.Printf("Opening the browser. If it doesn't open, visit:\n%s\n\n", auth.VerificationURIComplete)
	}
	if err := openBrowser(auth.VerificationURIComplete); err != nil {
		fmt.Printf("Failed to open browser: %v\n", err)
		fmt.Println("Please open the URL above manually.")
	}
	fmt.Println("Waiting for authentication...")

	interval := time.Duration(auth.IntervalInMilliseconds) * time.Millisecond
	if interval < time.Second {
		interval = 5 * time.Second
	}
	timeout := time.Duration(auth.ExpiresInMilliseconds) * time.Millisecond
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	token, err := awaitSocialDeviceToken(ctx, client, kiroAuthEndpoint, auth.DeviceCode, provider, interval)
	if err != nil {
		fmt.Printf("Authentication failed: %v\n", err)
		os.Exit(1)
	}
	if err := saveToken(token); err != nil {
		fmt.Printf("Failed to save token: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("\n✓ Login successful!")
	fmt.Printf("Provider: %s\n", provider)
	fmt.Printf("Token expires at: %s\n", token.ExpiresAt)
	fmt.Println("\nYou can now run 'claude2kiro server' to start the proxy.")
}

// deviceSlowDownStep is how much longer the device flow waits between polls
// each time the server answers slow_down (RFC 8628 section 3.5: 5 seconds).
var deviceSlowDownStep = 5 * time.Second

// awaitSocialDeviceToken polls the device authorization until the user
// approves it in the browser, the server ends it, or ctx expires. Each
// slow_down lengthens the interval for the rest of the wait. A 5xx or a
// network failure is retried until ctx expires; a 4xx ends the wait.
func awaitSocialDeviceToken(ctx context.Context, client *http.Client, endpoint, deviceCode, provider string, interval time.Duration) (*TokenData, error) {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("authentication timed out, please try again")
		case <-timer.C:
		}
		poll, err := pollSocialDeviceAuthorization(ctx, client, endpoint, deviceCode)
		if err != nil {
			if ctx.Err() != nil {
				return nil, fmt.Errorf("authentication timed out, please try again")
			}
			var statusErr *deviceStatusError
			if errors.As(err, &statusErr) && statusErr.Status < 500 {
				// the service ended the flow (expired, denied, bad code)
				return nil, err
			}
			// a 5xx or a network failure: the code is still valid, keep waiting
			fmt.Printf("Poll failed, retrying: %v\n", err)
			timer.Reset(interval)
			continue
		}
		switch poll.Status {
		case "authorization_pending":
			timer.Reset(interval)
			continue
		case "slow_down":
			interval += deviceSlowDownStep
			timer.Reset(interval)
			continue
		}
		if poll.AccessToken == "" || poll.RefreshToken == "" {
			return nil, fmt.Errorf("device authorization ended with status %q", poll.Status)
		}
		expiresIn := poll.ExpiresIn
		if expiresIn <= 0 {
			expiresIn = 3600
		}
		return &TokenData{
			AccessToken:  poll.AccessToken,
			RefreshToken: poll.RefreshToken,
			ExpiresAt:    time.Now().Add(time.Duration(expiresIn) * time.Second).Format(time.RFC3339),
			AuthMethod:   "social",
			Provider:     provider,
			ProfileArn:   poll.ProfileArn,
		}, nil
	}
}

// IdC (Identity Center) authentication constants and functions

var idcScopes = []string{
	"codewhisperer:completions",
	"codewhisperer:analysis",
	"codewhisperer:conversations",
	"codewhisperer:transformations",
	"codewhisperer:taskassist",
}

// getClientIdHash generates a hash for the client ID based on start URL
func getClientIdHash(startUrl string) string {
	hash := sha256.Sum256(fmt.Appendf(nil, `{"startUrl":"%s"}`, startUrl))
	return fmt.Sprintf("%x", hash[:20]) // SHA1-like length
}

// getClientRegistrationPath returns the path for cached client registration
func getClientRegistrationPath(clientIdHash string) string {
	homeDir, _ := os.UserHomeDir()
	return filepath.Join(homeDir, ".aws", "sso", "cache", clientIdHash+".json")
}

// readClientRegistration reads cached client registration
func readClientRegistration(clientIdHash string) (*SSOClientRegistration, error) {
	path := getClientRegistrationPath(clientIdHash)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var reg SSOClientRegistration
	if err := jsonStr.Unmarshal(data, &reg); err != nil {
		return nil, err
	}
	return &reg, nil
}

// writeClientRegistration caches client registration
func writeClientRegistration(clientIdHash string, reg *SSOClientRegistration) error {
	path := getClientRegistrationPath(clientIdHash)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := jsonStr.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// isClientRegistrationExpired checks if client registration is expired
func isClientRegistrationExpired(reg *SSOClientRegistration) bool {
	if reg.ExpiresAt == "" {
		return true
	}
	expiresAt, err := time.Parse(time.RFC3339, reg.ExpiresAt)
	if err != nil {
		return true
	}
	// Consider expired if less than 15 minutes remaining
	return time.Now().Add(15 * time.Minute).After(expiresAt)
}

// registerSSOClient registers a new client with SSO OIDC
func registerSSOClient(startUrl, region string) (*SSOClientRegistration, error) {
	ssoOidcUrl := fmt.Sprintf("https://oidc.%s.amazonaws.com/client/register", region)

	reqBody := SSORegisterClientRequest{
		ClientName:   "Kiro IDE",
		ClientType:   "public",
		Scopes:       idcScopes,
		GrantTypes:   []string{"authorization_code", "refresh_token"},
		RedirectUris: []string{"http://127.0.0.1/oauth/callback"},
		IssuerUrl:    startUrl,
	}

	reqJson, err := jsonStr.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %v", err)
	}

	req, err := http.NewRequest("POST", ssoOidcUrl, bytes.NewBuffer(reqJson))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", kiroide.UserAgent())

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("client registration failed (status %d): %s", resp.StatusCode, string(body))
	}

	var regResp SSORegisterClientResponse
	if err := jsonStr.Unmarshal(body, &regResp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %v", err)
	}

	reg := &SSOClientRegistration{
		ClientId:     regResp.ClientId,
		ClientSecret: regResp.ClientSecret,
		ExpiresAt:    time.Unix(regResp.ClientSecretExpiresAt, 0).Format(time.RFC3339),
	}

	return reg, nil
}

// loginIdC performs browser-based OAuth login with AWS Identity Center
func loginIdC(provider, startUrl, region string) {
	fmt.Printf("Starting login with %s (Identity Center)...\n", provider)
	fmt.Printf("Start URL: %s\n", startUrl)
	fmt.Printf("Region: %s\n", region)

	clientIdHash := getClientIdHash(startUrl)

	// Try to read existing client registration
	clientReg, err := readClientRegistration(clientIdHash)
	if err != nil || isClientRegistrationExpired(clientReg) {
		fmt.Println("Registering new client with SSO OIDC...")
		clientReg, err = registerSSOClient(startUrl, region)
		if err != nil {
			fmt.Printf("Failed to register client: %v\n", err)
			os.Exit(1)
		}
		// Cache the registration
		if err := writeClientRegistration(clientIdHash, clientReg); err != nil {
			fmt.Printf("Warning: Failed to cache client registration: %v\n", err)
		}
		fmt.Println("Client registered successfully")
	} else {
		fmt.Println("Using cached client registration")
	}

	// Generate PKCE values
	codeVerifier, codeChallenge, err := generatePKCE()
	if err != nil {
		fmt.Printf("Failed to generate PKCE: %v\n", err)
		os.Exit(1)
	}

	// Generate state for CSRF protection
	state, err := generateState()
	if err != nil {
		fmt.Printf("Failed to generate state: %v\n", err)
		os.Exit(1)
	}

	// Find available port and start local callback server
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Printf("Failed to start callback server: %v\n", err)
		os.Exit(1)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	redirectUri := fmt.Sprintf("http://127.0.0.1:%d/oauth/callback", port)

	fmt.Printf("Callback server started on port %d\n", port)

	// Channel to receive the auth code
	authCodeChan := make(chan string, 1)
	errChan := make(chan error, 1)
	outcome := &loginOutcome{}
	fail := loginFailer(outcome, errChan)
	deliver := loginDeliverer(outcome, authCodeChan)

	server := &http.Server{Handler: loginCallbackHandler(state, fail, deliver)}

	// Start server in goroutine
	go func() {
		if err := server.Serve(listener); err != http.ErrServerClosed {
			fail(fmt.Errorf("callback server error: %v", err))
		}
	}()

	// Build SSO OIDC authorize URL
	authUrl := fmt.Sprintf("https://oidc.%s.amazonaws.com/authorize?response_type=code&client_id=%s&redirect_uri=%s&scopes=%s&state=%s&code_challenge=%s&code_challenge_method=S256",
		region,
		clientReg.ClientId,
		url.QueryEscape(redirectUri),
		url.QueryEscape(strings.Join(idcScopes, ",")),
		state,
		codeChallenge,
	)

	fmt.Println("Opening browser for authentication...")
	fmt.Printf("If the browser doesn't open, please visit:\n%s\n\n", authUrl)

	if err := openBrowser(authUrl); err != nil {
		fmt.Printf("Failed to open browser: %v\n", err)
		fmt.Println("Please open the URL above manually.")
	}

	fmt.Println("Waiting for authentication...")

	// Wait for auth code or error with timeout
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	select {
	case code := <-authCodeChan:
		shutdownLoginServer(server)

		fmt.Println("Authorization code received, exchanging for tokens...")

		// Exchange code for tokens via SSO OIDC
		token, err := exchangeCodeForTokensIdC(code, codeVerifier, redirectUri, clientReg, clientIdHash, provider, region, startUrl)
		if err != nil {
			fmt.Printf("Failed to exchange code for tokens: %v\n", err)
			os.Exit(1)
		}

		if err := finishIdCLogin(token, provider, region); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println("\nYou can now run 'claude2kiro server' to start the proxy.")

	case err := <-errChan:
		shutdownLoginServer(server)
		fmt.Printf("Authentication failed: %v\n", err)
		os.Exit(1)

	case <-ctx.Done():
		shutdownLoginServer(server)
		fmt.Println("Authentication timed out. Please try again.")
		os.Exit(1)
	}
}

// finishIdCLogin completes an IdC login: it finds the Kiro profile of the
// identity now, while the access token is fresh, so a missing subscription is
// reported at login and not as a 400 on the first request. The token is saved
// either way, so an admin can assign the subscription and the user only
// refreshes.
func finishIdCLogin(token *TokenData, provider, region string) error {
	profileNotice := discoverProfileAtLogin(token)
	if err := saveToken(token); err != nil {
		return fmt.Errorf("Failed to save token: %v", err)
	}
	fmt.Println("\n✓ Login successful!")
	fmt.Printf("Provider: %s\n", provider)
	fmt.Printf("Region: %s\n", region)
	fmt.Printf("Token expires at: %s\n", token.ExpiresAt)
	if profileNotice != "" {
		fmt.Printf("\nWarning: %s\n", profileNotice)
	}
	return nil
}

// discoverProfileAtLogin runs profile discovery for a token just issued by an
// IdC login. It sets token.ProfileArn when a profile is found and returns the
// notice to show the user, "" when there is nothing to report.
func discoverProfileAtLogin(token *TokenData) string {
	d := discoverProfile(*token, time.Now())
	if d.Arn != "" {
		token.ProfileArn = d.Arn
	}
	return d.Notice(token.StartUrl)
}

// exchangeCodeForTokensIdC exchanges auth code for tokens via SSO OIDC
func exchangeCodeForTokensIdC(code, codeVerifier, redirectUri string, clientReg *SSOClientRegistration, clientIdHash, provider, region, startUrl string) (*TokenData, error) {
	tokenUrl := fmt.Sprintf("https://oidc.%s.amazonaws.com/token", region)
	if override := config.Get().Advanced.SSOOIDCTokenEndpoint; override != "" {
		tokenUrl = override
	}

	reqBody := SSOCreateTokenRequest{
		ClientId:     clientReg.ClientId,
		ClientSecret: clientReg.ClientSecret,
		GrantType:    "authorization_code",
		Code:         code,
		RedirectUri:  redirectUri,
		CodeVerifier: codeVerifier,
	}

	reqJson, err := jsonStr.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %v", err)
	}

	req, err := http.NewRequest("POST", tokenUrl, bytes.NewBuffer(reqJson))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", kiroide.UserAgent())

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token exchange failed (status %d): %s", resp.StatusCode, string(body))
	}

	var tokenResp SSOCreateTokenResponse
	if err := jsonStr.Unmarshal(body, &tokenResp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %v", err)
	}

	expiresAt := time.Now().Add(time.Duration(tokenResp.ExpiresIn) * time.Second)

	token := &TokenData{
		AccessToken:  tokenResp.AccessToken,
		RefreshToken: tokenResp.RefreshToken,
		ExpiresAt:    expiresAt.Format(time.RFC3339),
		AuthMethod:   "IdC",
		Provider:     provider,
		ClientIdHash: clientIdHash,
		Region:       region,
		StartUrl:     startUrl,
	}

	return token, nil
}

// saveToken saves the token to the token file
func saveToken(token *TokenData) error {
	return saveTokenTo(getTokenFilePath(), token)
}

// saveTokenTo writes token to an explicit file. Token operations capture the
// path of the identity they started with and write back there, so a refresh
// or discovery for identity A that finishes after a failover to B never lands
// in B's file.
func saveTokenTo(tokenPath string, token *TokenData) error {
	// Ensure directory exists
	dir := filepath.Dir(tokenPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create directory: %v", err)
	}
	unlock, err := tokenfile.Lock(tokenPath)
	if err != nil {
		return err
	}
	defer unlock()

	if token.LoginID == "" {
		token.LoginID = newLoginID()
	}
	if err := writeTokenLocked(tokenPath, token); err != nil {
		return err
	}
	_ = os.Remove(tokenfile.RenewedPath(tokenPath)) // a login supersedes a renewed token waiting for the file
	return nil
}

// newLoginID is a fresh id for a login (random, 16 hex digits).
func newLoginID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// loginKey identifies the login a token belongs to: its LoginID, or the
// access token for a file written without one.
func loginKey(tok TokenData) string {
	if tok.LoginID != "" {
		return tok.LoginID
	}
	if tok.AccessToken != "" {
		return tok.AccessToken
	}
	return "?"
}

// readToken reads and displays token information
func readToken() {
	tokenPath := getTokenFilePath()

	data, err := os.ReadFile(tokenPath)
	if err != nil {
		fmt.Printf("Failed to read token file: %v\n", err)
		os.Exit(1)
	}

	var token TokenData
	if err := jsonStr.Unmarshal(data, &token); err != nil {
		fmt.Printf("Failed to parse token file: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("Token Information:")
	fmt.Printf("Access Token: %s\n", token.AccessToken)
	fmt.Printf("Refresh Token: %s\n", token.RefreshToken)
	if token.ExpiresAt != "" {
		fmt.Printf("Expires At: %s\n", token.ExpiresAt)
	}
}

// refreshToken is the `refresh` command: the same writer the proxy uses,
// so the file lock, the credential check and the cache all see it.
func refreshToken() {
	_, _, discovery, err := renewTokenDiscovering(true, nil)
	if err != nil {
		fmt.Printf("Token refresh failed: %v\n", err)
		os.Exit(1)
	}
	newToken, err := readTokenFile(getTokenFilePath())
	if err != nil {
		// the refresh went through; a login or a logout in another process
		// has replaced or removed the file since
		fmt.Printf("The token file was replaced or removed after the refresh: %v\n", err)
		return
	}
	tokenPreview := newToken.AccessToken
	if len(tokenPreview) > 20 {
		tokenPreview = tokenPreview[:20]
	}
	fmt.Println("Token refreshed successfully")
	fmt.Printf("New Access Token: %s...\n", tokenPreview)
	// The refresh tried to discover a missing profile; say why it is still
	// missing, from the answer it already got.
	if discovery != nil {
		if notice := discovery.Notice(newToken.StartUrl); notice != "" {
			fmt.Printf("Warning: %s\n", notice)
		}
	}
}

// refreshTokenIdC refreshes token using AWS SSO OIDC
func refreshTokenIdC(currentToken TokenData) (TokenData, error) {
	// Get client registration
	clientReg, err := readClientRegistration(currentToken.ClientIdHash)
	if err != nil {
		return TokenData{}, fmt.Errorf("failed to read client registration: %v (try logging in again)", err)
	}

	region := currentToken.Region
	if region == "" {
		region = "us-east-1"
	}

	tokenUrl := fmt.Sprintf("https://oidc.%s.amazonaws.com/token", region)
	if override := config.Get().Advanced.SSOOIDCTokenEndpoint; override != "" {
		tokenUrl = override
	}

	reqBody := SSOCreateTokenRequest{
		ClientId:     clientReg.ClientId,
		ClientSecret: clientReg.ClientSecret,
		GrantType:    "refresh_token",
		RefreshToken: currentToken.RefreshToken,
	}

	reqJson, err := jsonStr.Marshal(reqBody)
	if err != nil {
		return TokenData{}, fmt.Errorf("failed to marshal request: %v", err)
	}

	req, err := http.NewRequest("POST", tokenUrl, bytes.NewBuffer(reqJson))
	if err != nil {
		return TokenData{}, fmt.Errorf("failed to create request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", kiroide.UserAgent())

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return TokenData{}, fmt.Errorf("request failed: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return TokenData{}, fmt.Errorf("failed to read response body: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		return TokenData{}, fmt.Errorf("token refresh failed (status %d): %s", resp.StatusCode, string(body))
	}

	var tokenResp SSOCreateTokenResponse
	if err := jsonStr.Unmarshal(body, &tokenResp); err != nil {
		return TokenData{}, fmt.Errorf("failed to parse response: %v", err)
	}

	if tokenResp.AccessToken == "" {
		return TokenData{}, fmt.Errorf("token refresh answered without an access token")
	}
	if tokenResp.RefreshToken == "" {
		tokenResp.RefreshToken = currentToken.RefreshToken // no rotation: keep the one that works
	}
	expiresAt := time.Now().Add(time.Duration(tokenResp.ExpiresIn) * time.Second)

	return TokenData{
		AccessToken:  tokenResp.AccessToken,
		RefreshToken: tokenResp.RefreshToken,
		ExpiresAt:    expiresAt.Format(time.RFC3339),
		AuthMethod:   currentToken.AuthMethod,
		Provider:     currentToken.Provider,
		ProfileArn:   currentToken.ProfileArn,
		ClientIdHash: currentToken.ClientIdHash,
		Region:       currentToken.Region,
		StartUrl:     currentToken.StartUrl,
	}, nil
}

// refreshTokenSocial refreshes token using Kiro's social auth endpoint
func refreshTokenSocial(currentToken TokenData) (TokenData, error) {
	refreshReq := RefreshRequest{
		RefreshToken: currentToken.RefreshToken,
	}

	reqBody, err := jsonStr.Marshal(refreshReq)
	if err != nil {
		return TokenData{}, fmt.Errorf("failed to serialize request: %v", err)
	}

	// Bound the call: http.Post uses the zero-timeout default client, so a
	// refresh endpoint that accepts the connection but never responds would
	// otherwise freeze every command that refreshes at startup (run, server,
	// TUI, request handler) — the process prints "refreshing..." and hangs
	// forever. Endpoint comes from config for parity with cmd.RefreshTokenSocial.
	cfg := config.Get()
	client := &http.Client{Timeout: cfg.Network.HTTPTimeout}
	resp, err := client.Post(
		cfg.Advanced.KiroRefreshEndpoint,
		"application/json",
		bytes.NewBuffer(reqBody),
	)
	if err != nil {
		return TokenData{}, fmt.Errorf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return TokenData{}, fmt.Errorf("status code: %d (failed to read response: %v)", resp.StatusCode, err)
		}
		return TokenData{}, fmt.Errorf("status code: %d, response: %s", resp.StatusCode, string(body))
	}

	var refreshResp RefreshResponse
	if err := jsonStr.NewDecoder(resp.Body).Decode(&refreshResp); err != nil {
		return TokenData{}, fmt.Errorf("failed to parse response: %v", err)
	}

	if refreshResp.AccessToken == "" {
		return TokenData{}, fmt.Errorf("token refresh answered without an access token")
	}
	if refreshResp.RefreshToken == "" {
		refreshResp.RefreshToken = currentToken.RefreshToken // no rotation: keep the one that works
	}
	return TokenData{
		AccessToken:  refreshResp.AccessToken,
		RefreshToken: refreshResp.RefreshToken,
		ExpiresAt:    refreshResp.ExpiresAt,
		AuthMethod:   currentToken.AuthMethod,
		Provider:     currentToken.Provider,
		ProfileArn:   currentToken.ProfileArn,
	}, nil
}

// tryRefreshToken attempts to refresh the token without exiting on failure
// This is used by the server to handle 403 errors gracefully
// Uses a mutex to prevent concurrent refresh attempts from racing
func tryRefreshToken() error { return renewToken(false) }

// renewToken renews the active identity's token. Without force, a token
// that another goroutine renewed moments ago is left alone; with force (the
// backend just rejected the bearer) the provider is asked whatever the file
// says, so a revoked token is found out instead of resent.
func renewToken(force bool) error {
	_, _, err := renewTokenPast(force, nil)
	return err
}

// renewTokenPast is renewToken for a bearer the backend rejected. If the
// file no longer holds those credentials (a login, or a refresh in another
// process, replaced them while the request was out) they are adopted as they
// are, without asking the provider, and adopted is true; the caller retries
// with them. Otherwise the refresh proceeds as with force, and renewed is
// the token the provider issued (what the file holds unless a later login
// took it over).
func renewTokenPast(force bool, rejected *TokenData) (renewed TokenData, adopted bool, err error) {
	renewed, adopted, _, err = renewTokenDiscovering(force, rejected)
	return renewed, adopted, err
}

// renewTokenDiscovering is renewTokenPast that also returns the profile
// discovery it ran, nil when it ran none (the token already had a profile, is
// not IdC, or nothing was renewed). The `refresh` command reports from it
// instead of asking Kiro a second time.
func renewTokenDiscovering(force bool, rejected *TokenData) (renewed TokenData, adopted bool, discovery *profileDiscovery, err error) {
	tokenRefreshMutex.Lock()
	defer tokenRefreshMutex.Unlock()

	invalidateTokenCache()

	// Capture the identity and its file up front: everything below writes
	// back to this path and publishes under this name, whatever the active
	// identity is by the time the HTTP call returns.
	identityName := profile.Active()
	tokenPath := tokenFilePathFor(identityName)
	if tokenPath == "" {
		return TokenData{}, false, nil, fmt.Errorf("failed to get user home directory")
	}

	// The lock is held from the read through the write, HTTP call included:
	// a refresh token is spent once, and two processes renewing the same
	// file do it one after the other, each from what the other wrote. A
	// login or a logout in another process waits for the write.
	unlock, err := tokenfile.Lock(tokenPath)
	if err != nil {
		return TokenData{}, false, nil, err
	}
	newToken, adopted, err := renewTokenLocked(tokenPath, force, rejected)
	unlock()
	if err != nil || adopted || newToken.AccessToken == "" {
		return newToken, adopted, nil, err
	}

	// An IdC token that never had its profileArn resolved (a reserve refreshed
	// straight from a stale login) gets it now, with the bearer that works.
	var arn string
	if newToken.AuthMethod == "IdC" && newToken.ProfileArn == "" {
		d := discoverProfile(newToken, time.Now())
		discovery, arn = &d, d.Arn
	}
	// The discovery call ran outside the lock. The ARN is merged and the
	// result published only if the file still holds this refresh's
	// credentials: a login or a logout that landed meanwhile, here or in
	// another process, owns the file now and nothing of this refresh is
	// published; the cache stays empty until the next read.
	if _, ok := publishFromFile(identityName, tokenPath, newToken, arn); !ok {
		return newToken, false, discovery, nil
	}

	// No output here: the TUI calls this while it owns the terminal, and a
	// line written to stdout lands on top of its screen. The `refresh`
	// command reports success itself.
	return newToken, false, discovery, nil
}

// renewTokenLocked reads, renews and writes the token file for a caller that
// holds its lock. It returns the zero token when there was nothing to do.
func renewTokenLocked(tokenPath string, force bool, rejected *TokenData) (newToken TokenData, adopted bool, err error) {
	currentToken, err := readTokenFile(tokenPath)
	if err != nil {
		return TokenData{}, false, err
	}
	// A renewed token that could not be written last time is the file's
	// successor: it goes in now, and the file's spent refresh token is not
	// sent to the provider again. If the file still cannot be replaced,
	// that is the error.
	if side, promoted, perr := promoteRenewed(tokenPath, currentToken); perr != nil {
		return TokenData{}, false, perr
	} else if promoted {
		// what another refresh already obtained: adopted, not this
		// request's refresh
		bumpTokenGen()
		return side, true, nil
	}
	if rejected != nil && !sameCredentials(currentToken, *rejected) {
		// The rejected bearer is already gone from the file: what is there
		// is newer, and is what the next read hands out.
		bumpTokenGen()
		return TokenData{}, true, nil
	}

	// Check if token was already refreshed by another goroutine while we were waiting
	if !force && currentToken.ExpiresAt != "" {
		if expiresAt, parseErr := time.Parse(time.RFC3339, currentToken.ExpiresAt); parseErr == nil {
			if time.Until(expiresAt) > 5*time.Minute {
				// Token was recently refreshed, no need to refresh again
				return TokenData{}, false, nil
			}
		}
	}

	if currentToken.AuthMethod == "IdC" {
		newToken, err = refreshTokenIdC(currentToken)
	} else {
		newToken, err = refreshTokenSocial(currentToken)
	}
	if err != nil {
		return TokenData{}, false, err
	}
	if newToken.AccessToken == "" {
		return TokenData{}, false, fmt.Errorf("token refresh produced no access token; keeping the previous credentials")
	}
	newToken.LoginID = currentToken.LoginID // the same login, rotated
	if err := writeTokenLocked(tokenPath, &newToken); err != nil {
		// the provider issued it and the old refresh token is spent: keep
		// it next to the file for the next writer or reader
		if kerr := keepRenewed(tokenPath, currentToken, newToken); kerr != nil {
			return TokenData{}, false, fmt.Errorf("%v; the renewed token could not be kept either: %v", err, kerr)
		}
		return TokenData{}, false, fmt.Errorf("%w; the renewed token is kept in %s until the token file can be replaced", err, tokenfile.RenewedPath(tokenPath))
	}
	return newToken, false, nil
}

// exportProxyAPIKey is the API key `export` prints by default. The proxy never
// reads the client's key (it signs requests with the Kiro token itself), so
// any value works; this one is the key seedClaudeConfig pre-approves.
const exportProxyAPIKey = "claude2kiro"

// parseExportArgs reads the arguments after `export`: only --show-token,
// which prints the Kiro access token as the API key instead of the proxy key.
func parseExportArgs(args []string) (showToken bool, err error) {
	for _, a := range args {
		if a != "--show-token" {
			return false, fmt.Errorf("unknown argument %q (usage: claude2kiro export [--show-token])", a)
		}
		if showToken {
			return false, fmt.Errorf("--show-token given twice")
		}
		showToken = true
	}
	return showToken, nil
}

// writeExportEnv writes the commands that point a shell at the proxy on port,
// with apiKey as ANTHROPIC_API_KEY. Without showToken it adds a comment on how
// to print the access token instead. On Unix every line is an export or a
// comment, so the output can go straight to eval.
func writeExportEnv(w io.Writer, goos, port, apiKey string, showToken bool) {
	hint := "claude2kiro export --show-token prints the Kiro access token as the API key; the proxy does not need it"
	if goos == "windows" {
		fmt.Fprintln(w, "CMD")
		fmt.Fprintf(w, "set ANTHROPIC_BASE_URL=http://localhost:%s\n", port)
		fmt.Fprintf(w, "set ANTHROPIC_API_KEY=%s\n\n", apiKey)
		fmt.Fprintln(w, "PowerShell")
		fmt.Fprintf(w, "$env:ANTHROPIC_BASE_URL=\"http://localhost:%s\"\n", port)
		fmt.Fprintf(w, "$env:ANTHROPIC_API_KEY=\"%s\"\n", apiKey)
		if !showToken {
			fmt.Fprintf(w, "\n# %s\n", hint)
		}
		return
	}
	if !showToken {
		fmt.Fprintf(w, "# %s\n", hint)
	}
	fmt.Fprintf(w, "export ANTHROPIC_BASE_URL=http://localhost:%s\n", port)
	fmt.Fprintf(w, "export ANTHROPIC_API_KEY=\"%s\"\n", apiKey)
}

// exportEnvVars prints the environment for using the proxy by hand. The Kiro
// access token is printed only with --show-token.
func exportEnvVars(args []string) {
	showToken, err := parseExportArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	apiKey := exportProxyAPIKey
	if showToken {
		data, err := os.ReadFile(getTokenFilePath())
		if err != nil {
			fmt.Fprintf(os.Stderr, "Failed to read token. Please log in first: %v\n", err)
			os.Exit(1)
		}
		var token TokenData
		if err := jsonStr.Unmarshal(data, &token); err != nil {
			fmt.Fprintf(os.Stderr, "Failed to parse token file: %v\n", err)
			os.Exit(1)
		}
		apiKey = token.AccessToken
	}

	writeExportEnv(os.Stdout, runtime.GOOS, config.Get().Server.Port, apiKey, showToken)
}

// setClaude configures Claude Code settings via the same non-destructive
// seeding as run/remote: the file is created on a machine that has never run
// Claude Code, onboarding is marked complete, the proxy key approved, and an
// API-key account stubbed — without clobbering a real claude.ai login.
func setClaude() {
	if err := seedClaudeConfig(); err != nil {
		fmt.Printf("Failed to configure Claude Code: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Claude config file updated successfully")
}

// loginOutcome makes the first terminal result of a login, success or
// failure, the only one delivered: anything after it is dropped, so a
// callback that arrives late (a retried browser tab, a stray request) never
// blocks its handler nor competes with the result already taken.
type loginOutcome struct {
	once sync.Once
}

func (o *loginOutcome) settle(deliver func()) {
	o.once.Do(deliver)
}

// loginFailer reports a login failure on errChan through the outcome.
func loginFailer(o *loginOutcome, errChan chan<- error) func(error) {
	return func(err error) {
		o.settle(func() {
			select {
			case errChan <- err:
			default:
			}
		})
	}
}

// loginDeliverer hands the authorization code over through the same outcome.
func loginDeliverer(o *loginOutcome, codeChan chan<- string) func(string) {
	return func(code string) {
		o.settle(func() {
			select {
			case codeChan <- code:
			default:
			}
		})
	}
}

// loginCallbackHandler takes the browser back from the login page: it gives the
// authorization code to deliver, or the reason there is none to fail. The guard
// keeps another site from ending the login with a request of its own; the
// browser comes back with a plain GET to 127.0.0.1, which passes.
func loginCallbackHandler(state string, fail func(error), deliver func(string)) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/callback", func(w http.ResponseWriter, r *http.Request) {
		// Validate state
		receivedState := r.URL.Query().Get("state")
		if receivedState != state {
			fail(fmt.Errorf("state mismatch"))
			http.Error(w, "Invalid state parameter", http.StatusBadRequest)
			return
		}

		// Check for error
		if errParam := r.URL.Query().Get("error"); errParam != "" {
			errDesc := r.URL.Query().Get("error_description")
			fail(fmt.Errorf("OAuth error: %s - %s", errParam, errDesc))
			http.Error(w, fmt.Sprintf("Authentication failed: %s", errDesc), http.StatusBadRequest)
			return
		}

		// Get auth code
		code := r.URL.Query().Get("code")
		if code == "" {
			fail(fmt.Errorf("no authorization code received"))
			http.Error(w, "No authorization code received", http.StatusBadRequest)
			return
		}

		// Send success response
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`<!DOCTYPE html><html><head><meta charset="UTF-8"><title>Login Successful</title>
			<style>body{font-family:system-ui;display:flex;justify-content:center;align-items:center;height:100vh;margin:0;background:linear-gradient(135deg,#667eea,#764ba2)}
			.box{text-align:center;background:#fff;padding:40px 60px;border-radius:16px;box-shadow:0 10px 40px rgba(0,0,0,.2)}h1{color:#333}p{color:#666}</style>
			</head><body><div class="box"><h1>✓ Login Successful!</h1><p>You can close this window.</p></div></body></html>`))

		deliver(code)
	})
	return guardLocal(mux, nil)
}

// shutdownLoginServer closes the callback server with a deadline, so a
// handler that is somehow still busy cannot hold the login forever.
func shutdownLoginServer(server *http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(ctx)
}

// logoutCmd is the TUI's logout: the file goes, and so does anything the
// proxy cached from it; a read that was in flight cannot put it back.
func logoutCmd() tea.Msg {
	// The target is the identity that was active when the user asked,
	// resolved before any wait: a failover that lands while a writer is
	// busy must not redirect the logout to the reserve it moved to.
	configPath, tokenPath := cmd.LoginFilesFor(profile.Active())
	// serialized with this process's writers (mutex) and with any other
	// process's (file lock) so nothing in flight can put the file back
	tokenRefreshMutex.Lock()
	defer tokenRefreshMutex.Unlock()
	msg := cmd.LogoutAt(configPath, tokenPath)
	bumpTokenGen()
	return msg
}

// refreshTokenCmd is the TUI's token refresh: the same writer as the proxy's
// own refresh, so the cache generation and the identity locks see it.
func refreshTokenCmd() tea.Msg {
	// the user asked for a refresh: ask the provider, whatever the expiry says
	if err := renewToken(true); err != nil {
		return cmd.RefreshResultMsg{Success: false, Err: err}
	}
	return cmd.RefreshResultMsg{Success: true, ExpiresAt: cmd.GetTokenExpiry()}
}

// getToken retrieves the current token.
//
// The cache is keyed by the identity it was read for: after a failover the
// active identity changes and a cached token of the previous one must not be
// handed out. The token file path is captured once at the start so that the
// profileArn discovery below writes back to the file it read from, even if
// the active identity moved while the discovery call was in flight.
var (
	cachedToken     *TokenData
	cachedIdentity  string
	cachedTokenTime time.Time
	tokenMutex      sync.Mutex
	cachedTTL       time.Duration
	// tokenWriteGen counts token file writes (refresh, login, ARN merge). A
	// reader that started before a write must not publish what it read: by
	// the time its discovery call returns, the bearer it holds may have been
	// replaced on disk and in the cache by a completed refresh. Writers bump
	// it under tokenMutex, readers check it under tokenMutex, so the check
	// and the publication are one step.
	tokenWriteGen atomic.Uint64
)

const (
	tokenCacheTTL = time.Minute
	// An IdC token whose profile ARN could not be resolved (profiles API
	// down) is cached only this long, so discovery is retried soon without
	// hitting the API on every request.
	unresolvedArnCacheTTL = 10 * time.Second
)

func getToken() (TokenData, error) {
	name := profile.Active()
	tokenPath := tokenFilePathFor(name)
	if tokenPath == "" {
		return TokenData{}, fmt.Errorf("failed to get user home directory")
	}

	// A renewed token waiting next to the file (a refresh whose write
	// failed) goes in first; the cache is dropped by that write.
	if _, err := os.Stat(tokenfile.RenewedPath(tokenPath)); err == nil {
		if err := promoteRenewedToken(tokenPath); err != nil {
			return TokenData{}, err
		}
	}

	tokenMutex.Lock()
	var hit *TokenData
	// A hit is a token cached for this identity within the TTL; it is
	// checked against the file's content below
	if cachedToken != nil && cachedIdentity == name && time.Since(cachedTokenTime) < cachedTTL {
		tok := *cachedToken
		hit = &tok
	}
	tokenMutex.Unlock()
	// A hit is served only while the file still holds the cached
	// credentials and profile: a login, refresh or logout in another process
	// changes or removes the file (its time and size say nothing reliable),
	// and the cache is dropped on the next request rather than at the TTL.
	if hit != nil && cacheMatchesFile(tokenPath, *hit) {
		return *hit, nil
	}

	for attempt := 0; attempt < 3; attempt++ {
		gen := tokenWriteGen.Load()
		token, err := readTokenFile(tokenPath)
		if err != nil {
			if tokenWriteGen.Load() != gen {
				continue // a write landed while reading: the file was mid-replacement
			}
			return TokenData{}, err
		}

		// Discover and persist the IdC/Enterprise profile ARN once. The Kiro
		// backend associates requests with a CodeWhisperer profile; for IdC
		// users it must be their own account-specific profile. The discovery
		// call runs outside every lock and its result is merged into whatever
		// the file holds by then (a refresh may have rotated the tokens
		// meanwhile), never written as a whole.
		if token.AuthMethod == "IdC" && token.ProfileArn == "" {
			if arn := discoverProfile(token, time.Now()).Arn; arn != "" {
				merged, ok := mergeProfileArn(name, tokenPath, token, arn)
				if !ok {
					continue // the file changed hands or is gone: read it again
				}
				return merged, nil
			}
		}
		if publishTokenAt(name, token, gen) {
			return token, nil
		}
		// The file was written while this read was out: what was read is
		// stale, read again.
	}
	// Writes kept landing: hand out what is on disk now, without caching it.
	return readTokenFile(tokenPath)
}

// publishTokenAt installs token in the cache unless a token file write
// happened since generation gen. Check and install are one step under
// tokenMutex, so a writer cannot publish a newer token in between and be
// overwritten by this older read.
func publishTokenAt(name string, token TokenData, gen uint64) bool {
	tokenMutex.Lock()
	defer tokenMutex.Unlock()
	if tokenWriteGen.Load() != gen {
		return false
	}
	installToken(name, token)
	return true
}

// cacheMatchesFile tells whether the token file still holds the cached
// token's credentials and profile. A file that is gone does not, and
// neither does one that cannot be read: a writer mid-replacement gets a
// few retries, after which the cache is not trusted over the file.
func cacheMatchesFile(tokenPath string, cached TokenData) bool {
	var onDisk TokenData
	var err error
	for attempt := 0; attempt < 10; attempt++ {
		onDisk, err = readTokenFile(tokenPath)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		return false
	}
	return sameCredentials(onDisk, cached) && onDisk.ProfileArn == cached.ProfileArn
}

// installToken sets the cache. Caller holds tokenMutex.
func installToken(name string, token TokenData) {
	cachedToken = &token
	cachedIdentity = name
	cachedTokenTime = time.Now()
	cachedTTL = tokenCacheTTL
	if token.AuthMethod == "IdC" && token.ProfileArn == "" {
		cachedTTL = unresolvedArnCacheTTL
	}
}

// bumpTokenGen records a token file write and drops the cache, as one step
// under tokenMutex: a reader that published just before now re-reads.
func bumpTokenGen() {
	tokenMutex.Lock()
	tokenWriteGen.Add(1)
	cachedToken = nil
	cachedIdentity = ""
	tokenMutex.Unlock()
}

// writeFileAtomic replaces path with data through a temporary file and a
// rename, so a concurrent reader sees either the old file or the new one,
// never a truncated one.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := fmt.Sprintf("%s.%d.tmp", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	// On Windows the replacement fails while another program holds the
	// file open without delete sharing (an editor); such holds are short,
	// so it is tried for a second before giving up.
	var err error
	for attempt := 0; attempt < 25; attempt++ {
		if err = tokenfile.Replace(tmp, path); err == nil {
			return nil
		}
		time.Sleep(40 * time.Millisecond)
	}
	_ = os.Remove(tmp)
	return err
}

// renewedRecord is what a refresh keeps next to the token file when the
// file could not be replaced: the token the provider issued, and the
// credentials it replaces (the refresh token among them is spent). The
// record is applied only over those credentials, once.
type renewedRecord struct {
	From  credentialPair `json:"from"`
	Token TokenData      `json:"token"`
}

type credentialPair struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
}

// keepRenewed writes the renewed record atomically, so a crash leaves either
// a whole record or none. Caller holds the file lock.
func keepRenewed(tokenPath string, from, token TokenData) error {
	rec := renewedRecord{From: credentialPair{from.AccessToken, from.RefreshToken}, Token: token}
	data, err := jsonStr.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(tokenfile.RenewedPath(tokenPath), data, 0600)
}

// errRenewedUnreadable is a renewed record that exists but cannot be read
// right now (a program holds it): the file's spent refresh token must not
// be sent to the provider while it is there.
var errRenewedUnreadable = errors.New("a renewed token is waiting next to the token file and cannot be read right now")

// readRenewed returns the renewed record waiting next to the token file.
// present is false when there is none; a record that cannot be read is an
// error; one that cannot be parsed is discarded (its content is gone).
// Caller holds the file lock.
func readRenewed(tokenPath string) (rec renewedRecord, present bool, err error) {
	data, err := tokenfile.ReadFile(tokenfile.RenewedPath(tokenPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return renewedRecord{}, false, nil
		}
		return renewedRecord{}, false, fmt.Errorf("%w: %v", errRenewedUnreadable, err)
	}
	if err := jsonStr.Unmarshal(data, &rec); err != nil || rec.Token.AccessToken == "" || rec.From.AccessToken == "" {
		// damaged: nothing in it to apply; but its place must be free before
		// a refresh may need it
		if err := os.Remove(tokenfile.RenewedPath(tokenPath)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return renewedRecord{}, false, fmt.Errorf("a damaged renewed record %s cannot be removed right now: %w", tokenfile.RenewedPath(tokenPath), err)
		}
		return renewedRecord{}, false, nil
	}
	return rec, true, nil
}

// promoteRenewed applies a waiting renewed record to the token file when the
// file still holds the credentials the record replaces, and reports whether
// it did (the caller adopts the result without spending anything). A file
// that already holds the record's token only needs the record removed; a
// file with other credentials (a login, a later rotation) makes the record
// stale, and it is removed too. Caller holds the file lock.
func promoteRenewed(tokenPath string, current TokenData) (TokenData, bool, error) {
	rec, present, err := readRenewed(tokenPath)
	if err != nil {
		return TokenData{}, false, err
	}
	if !present {
		return TokenData{}, false, nil
	}
	side := tokenfile.RenewedPath(tokenPath)
	switch {
	case sameCredentials(current, rec.Token):
		// already applied: only the record is left to remove
		if err := os.Remove(side); err != nil && !errors.Is(err, os.ErrNotExist) {
			return TokenData{}, false, fmt.Errorf("the renewed token is in place but its record %s cannot be removed: %w", side, err)
		}
		return TokenData{}, false, nil
	case current.AccessToken == rec.From.AccessToken && current.RefreshToken == rec.From.RefreshToken:
		if err := writeTokenLocked(tokenPath, &rec.Token); err != nil {
			return TokenData{}, false, fmt.Errorf("a renewed token is waiting in %s and the token file still cannot be replaced: %w", side, err)
		}
		if err := os.Remove(side); err != nil && !errors.Is(err, os.ErrNotExist) {
			return rec.Token, true, fmt.Errorf("the renewed token is in place but its record %s cannot be removed: %w", side, err)
		}
		return rec.Token, true, nil
	default:
		// the file moved on without it (another login, a later rotation).
		// A record that cannot be removed keeps its place busy: a refresh
		// now could not keep its result there, so nothing is spent until it
		// is gone.
		if err := os.Remove(side); err != nil && !errors.Is(err, os.ErrNotExist) {
			return TokenData{}, false, fmt.Errorf("a stale renewed record %s cannot be removed right now: %w", side, err)
		}
		return TokenData{}, false, nil
	}
}

// promoteRenewedToken is promoteRenewed for a reader that holds no lock.
func promoteRenewedToken(tokenPath string) error {
	tokenRefreshMutex.Lock()
	defer tokenRefreshMutex.Unlock()
	unlock, err := tokenfile.Lock(tokenPath)
	if err != nil {
		return err
	}
	defer unlock()
	current, err := readTokenFile(tokenPath)
	if err != nil {
		return err
	}
	_, _, err = promoteRenewed(tokenPath, current)
	return err
}

// readTokenFile parses one identity's token file. The read shares delete
// access, so a writer's rename in another process is not blocked by it.
func readTokenFile(tokenPath string) (TokenData, error) {
	data, err := tokenfile.ReadFile(tokenPath)
	if err != nil {
		return TokenData{}, fmt.Errorf("failed to read token file: %w", err)
	}
	var token TokenData
	if err := jsonStr.Unmarshal(data, &token); err != nil {
		return TokenData{}, fmt.Errorf("failed to parse token file: %v", err)
	}
	return token, nil
}

// mergeProfileArn stores a discovered profileArn on the token file at
// tokenPath and publishes the result for identity name. The ARN belongs to
// the credentials the discovery was made with (token): under the
// cross-process file lock the file is read again and the ARN is written only
// if it still holds those very credentials. A login that replaced them (this
// process or another), a refresh that rotated them, or a logout that removed
// the file leave nothing written or published and ok false; the next read
// discovers again with the bearer that is current then.
func mergeProfileArn(name, tokenPath string, token TokenData, arn string) (TokenData, bool) {
	tokenRefreshMutex.Lock()
	defer tokenRefreshMutex.Unlock()
	return publishFromFile(name, tokenPath, token, arn)
}

// publishFromFile installs in the cache what the token file holds, provided
// it still holds the credentials expect; an arn is merged in first when the
// file has none. Check, merge and publication happen under the file lock, so
// no login or logout, in this process or another, slips between them and
// gets a replaced credential published over it. The caller holds
// tokenRefreshMutex. It returns what was published and whether anything was.
func publishFromFile(name, tokenPath string, expect TokenData, arn string) (TokenData, bool) {
	unlock, err := tokenfile.Lock(tokenPath)
	if err != nil {
		return TokenData{}, false
	}
	defer unlock()
	current, err := readTokenFile(tokenPath)
	if err != nil || !sameCredentials(current, expect) {
		return TokenData{}, false
	}
	if arn != "" && current.ProfileArn == "" {
		current.ProfileArn = arn
		if err := writeTokenLocked(tokenPath, &current); err != nil {
			return TokenData{}, false
		}
	}
	publishWrittenToken(name, current)
	return current, true
}

// sameCredentials tells whether two token files hold the same login: the
// same access and refresh tokens. A login, a rotation or a logout changes
// them; a merged ARN does not.
func sameCredentials(a, b TokenData) bool {
	return a.AccessToken == b.AccessToken && a.RefreshToken == b.RefreshToken
}

// writeTokenLocked writes a token file for a caller that already holds the
// file lock, and records the write.
func writeTokenLocked(tokenPath string, token *TokenData) error {
	data, err := jsonStr.MarshalIndent(token, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal token: %v", err)
	}
	if err := writeFileAtomic(tokenPath, data, 0600); err != nil {
		return fmt.Errorf("failed to write token file: %v", err)
	}
	bumpTokenGen()
	return nil
}

// publishWrittenToken installs a token this process just wrote to its file:
// the write generation moves and the cache is set in one step under
// tokenMutex, so no reader can install an older read after it.
func publishWrittenToken(name string, token TokenData) {
	tokenMutex.Lock()
	tokenWriteGen.Add(1)
	installToken(name, token)
	tokenMutex.Unlock()
}

// adoptReplacedCredentials tells whether the active identity's file no
// longer holds the credentials rejected (a login or a refresh in another
// process replaced them). When so the cache is dropped, so the next read
// hands out what the file holds; the provider is not asked and nothing is
// retired.
func adoptReplacedCredentials(rejected TokenData) (bool, error) {
	tokenRefreshMutex.Lock()
	defer tokenRefreshMutex.Unlock()
	tokenPath := tokenFilePathFor(profile.Active())
	if tokenPath == "" {
		return false, fmt.Errorf("failed to get user home directory")
	}
	unlock, err := tokenfile.Lock(tokenPath)
	if err != nil {
		return false, err
	}
	defer unlock()
	current, err := readTokenFile(tokenPath)
	if err != nil {
		return false, err
	}
	if _, promoted, perr := promoteRenewed(tokenPath, current); perr != nil {
		return false, perr
	} else if promoted {
		bumpTokenGen()
		return true, nil
	}
	if sameCredentials(current, rejected) {
		return false, nil
	}
	bumpTokenGen()
	return true, nil
}

// handleNonStreamRequest handles non-streaming requests. It returns the HTTP
// status it wrote so the caller's response log reflects backend errors instead
// of a hardcoded 200.
func handleNonStreamRequest(w http.ResponseWriter, anthropicReq AnthropicRequest, lg *logger.Logger, sessionID, requestID string) int {
	return handleNonStreamRequestCtx(context.Background(), w, anthropicReq, lg, sessionID, requestID)
}

// statusClientClosedRequest is logged for a request whose client went away
// before the answer was ready (nginx's 499); nothing is written to the client.
const statusClientClosedRequest = 499

// handleNonStreamRequestCtx is handleNonStreamRequest bound to the client's
// request context: when the client disconnects, the backend request stops.
func handleNonStreamRequestCtx(ctx context.Context, w http.ResponseWriter, anthropicReq AnthropicRequest, lg *logger.Logger, sessionID, requestID string) int {
	// Token and the identity it was read for, as one pair (see
	// identity_failover.go). The dispatcher's own read of the token is only
	// for the proactive refresh; it may belong to a previous identity by now.
	token, ident, err := tokenForRequest()
	if err != nil {
		http.Error(w, fmt.Sprintf("Token unavailable: %v. Please re-login", err), http.StatusInternalServerError)
		return http.StatusInternalServerError
	}

	// Build CodeWhisperer request
	// Put back what the client never saw of earlier recovered responses
	// (recovery.go).
	var recovered int
	anthropicReq, recovered = withRecoveredTurns(anthropicReq)
	cwReq := buildCodeWhispererRequest(anthropicReq, token)
	cwReq.recoveredTurns = recovered
	inputLimit := modelInputLimit(cwReq.ConversationState.CurrentMessage.UserInputMessage.ModelId)

	// Concurrency-safe stable conversationId (see claimStableConversation). Must
	// run before marshaling the body below.
	_, convSessionKey := extractSessionID(anthropicReq.Metadata)
	releaseConv := claimStableConversation(&cwReq, convSessionKey)
	defer releaseConv()

	// Serialize request body
	cwReqBody, err := jsonStr.Marshal(cwReq)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to serialize request: %v", err), http.StatusInternalServerError)
		return http.StatusInternalServerError
	}
	if lg != nil {
		lg.LogInfo(requestMetricsSummary(cwReq, len(cwReqBody), config.Get()))
	}

	// Create request
	cfg := config.Get()
	proxyReq, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		cfg.Advanced.CodeWhispererEndpoint,
		bytes.NewBuffer(cwReqBody),
	)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to create proxy request: %v", err), http.StatusInternalServerError)
		return http.StatusInternalServerError
	}

	// Set request headers (same as streaming - Kiro always returns binary event stream)
	setKiroHeaders := func(req *http.Request, tok TokenData) {
		req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("User-Agent", kiroide.UserAgent())
	}

	setKiroHeaders(proxyReq, token)

	logInfo := func(msg string) {
		if lg != nil {
			lg.LogInfo(msg)
		}
	}
	logError := func(msg string) {
		if lg != nil {
			lg.LogError(msg)
		}
	}
	logWarn := func(msg string) {
		if lg != nil {
			lg.LogWarn(msg)
		}
	}
	// adopt rebuilds the outgoing request for another identity's token.
	adopt := func(tok TokenData, id identityRef) error {
		token, ident = tok, id
		cwReq.ProfileArn = requestProfileArn(tok)
		body, merr := jsonStr.Marshal(cwReq)
		if merr != nil {
			return merr
		}
		cwReqBody = body
		req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Advanced.CodeWhispererEndpoint, bytes.NewBuffer(cwReqBody))
		if rerr != nil {
			return rerr
		}
		setKiroHeaders(req, tok)
		proxyReq = req
		return nil
	}

	// Send request. A 402 means this identity's monthly credit pool is gone:
	// move to the next fallback identity and resend, once per identity, so the
	// client never sees the 402 while a pool is left. A 403 for an expired
	// bearer refreshes those credentials once (the budget follows the
	// credentials, see recoverFromInvalidBearer), or takes the current
	// identity's token when the proxy already moved on.
	var resp *http.Response
	var cwRespBody []byte
	maxSwitches := len(cfg.Auth.FallbackProfiles) + 1
	switches := 0
	refreshedFor := map[string]bool{}
	bearerRetries := 0         // see bearerRetriesPerIdentity
	reasoningStripped := false // the request was resent once without its reasoning
	var readErr error          // the 200 response broke while it was read
	var silence time.Duration  // how long the backend had been silent then
	var sentAt time.Time
	for {
		sentAt = time.Now()
		resp, err = proxyHttpClient.Do(proxyReq)
		if err != nil {
			if ctx.Err() != nil {
				logInfo("Client disconnected (non-stream) before the backend answered — backend request cancelled")
				return statusClientClosedRequest
			}
			http.Error(w, fmt.Sprintf("Failed to send request: %v", err), http.StatusInternalServerError)
			return http.StatusInternalServerError
		}

		// Read response
		backendBody := newLastReadReader(resp.Body, time.Now()) // the headers just arrived
		cwRespBody, err = io.ReadAll(backendBody)
		resp.Body.Close()
		if err != nil && ctx.Err() != nil {
			logInfo("Client disconnected (non-stream) mid-response — backend request cancelled")
			return statusClientClosedRequest
		}
		if err != nil {
			// The backend broke the answer (for example an HTTP/2 RST_STREAM).
			// A 200 is recovered below (recovery.go); anything else fails.
			silence = backendBody.silence()
			if resp.StatusCode == http.StatusOK {
				readErr = err
				break
			}
			logError(fmt.Sprintf("CodeWhisperer response read failed (non-stream) convId=%s status=%d after %d bytes, %s since sent, backend silent %s: %v",
				shortID(cwReq.ConversationState.ConversationId), resp.StatusCode, len(cwRespBody), time.Since(sentAt).Round(time.Millisecond), silence.Round(time.Millisecond), err))
			return writeNonStreamError(w, lg, http.StatusInternalServerError, "api_error",
				fmt.Sprintf("CodeWhisperer Error: the response ended before it was complete: %v", err))
		}

		// A rejected reasoning signature: resend once without any reasoning and
		// forget the rejected turns (see the streaming handler).
		if resp.StatusCode == 400 && isThinkingSignatureInvalid(cwRespBody) && !reasoningStripped && cwReq.reasoning.turns > 0 {
			reasoningStripped = true
			turns, size := cwReq.reasoning.turns, cwReq.reasoning.bytes
			reasoningStore.Evict(cwReq.stripReasoning()...)
			logInfo(fmt.Sprintf("THINKING_SIGNATURE_INVALID (non-stream) convId=%s — resending once without the reasoning of %d turns (%d bytes); those turns are forgotten",
				shortID(cwReq.ConversationState.ConversationId), turns, size))
			if err := adopt(token, ident); err != nil {
				http.Error(w, fmt.Sprintf("Failed to rebuild request: %v", err), http.StatusInternalServerError)
				return http.StatusInternalServerError
			}
			continue
		}

		if isMonthlyQuotaExceeded(resp.StatusCode, cwRespBody) {
			reason := quotaReason(cwRespBody)
			fallback, next, ferr := switchToFallbackIdentity(ident, token)
			if ferr != nil || switches >= maxSwitches {
				if ferr == nil {
					ferr = fmt.Errorf("identity switches exhausted after %d", switches)
				}
				logError(fmt.Sprintf("Credits exhausted (non-stream) identity=%s reason=%s: %v", profile.ActiveLabel(), reason, ferr))
				noCredits, _ := classifyKiroError(resp.StatusCode, cwRespBody, rejected(anthropicReq.Model, &cwReq, len(cwReqBody), inputLimit, ferr))
				return writeNonStreamError(w, lg, noCredits.status, noCredits.errType, noCredits.message)
			}
			switches++
			logInfo(fmt.Sprintf("Credits exhausted (%s, non-stream) — switched to identity %s, retrying transparently", reason, profile.ActiveLabel()))
			if err := adopt(fallback, next); err != nil {
				http.Error(w, fmt.Sprintf("Failed to rebuild request: %v", err), http.StatusInternalServerError)
				return http.StatusInternalServerError
			}
			continue
		}

		if resp.StatusCode == 403 && isInvalidBearerToken(cwRespBody) && bearerRetries < maxSwitches*bearerRetriesPerIdentity {
			bearerRetries++
			if cur := currentIdentity(); cur != ident && switches < maxSwitches {
				if tok, id, terr := tokenForRequest(); terr == nil {
					switches++
					logInfo(fmt.Sprintf("403 from identity %s after failover (non-stream) — retrying with identity %s", ident.label(), profile.ActiveLabel()))
					if err := adopt(tok, id); err != nil {
						http.Error(w, fmt.Sprintf("Failed to rebuild request: %v", err), http.StatusInternalServerError)
						return http.StatusInternalServerError
					}
					continue
				}
			} else {
				tok, id, moved, rerr := recoverFromInvalidBearer(ident, token, refreshedFor, switches < maxSwitches)
				if rerr != nil {
					logError(fmt.Sprintf("Token refresh on 403 failed (non-stream): %v", rerr))
				} else {
					rejectedIdentity := ident.label() // adopt replaces ident
					if err := adopt(tok, id); err != nil {
						http.Error(w, fmt.Sprintf("Failed to rebuild request: %v", err), http.StatusInternalServerError)
						return http.StatusInternalServerError
					}
					if moved {
						switches++
						logInfo(fmt.Sprintf("Bearer of identity %s rejected (non-stream) — moved to identity %s, retrying transparently", rejectedIdentity, profile.ActiveLabel()))
					} else {
						logInfo("Token refreshed after 403 (non-stream) — retrying transparently")
					}
					continue
				}
			}
		}
		break
	}

	// Surface backend errors as real Anthropic error envelopes. An error JSON
	// parsed as a binary event stream yields zero events, which used to come
	// back as a 200 with empty content — invisible to the client. A rejection
	// that resending cannot fix is the same error as on a stream; anything else
	// keeps Kiro's status.
	if resp.StatusCode != http.StatusOK {
		rejection, terminal := classifyKiroError(resp.StatusCode, cwRespBody, rejected(anthropicReq.Model, &cwReq, len(cwReqBody), inputLimit, nil))
		errorLine := fmt.Sprintf("Non-stream CodeWhisperer error status=%d: %s", resp.StatusCode, string(cwRespBody))
		if rejection.hint != "" {
			errorLine += " - " + rejection.hint
		}
		logError(errorLine)
		if terminal {
			return writeNonStreamError(w, lg, rejection.status, rejection.errType, rejection.message)
		}
		return writeNonStreamError(w, lg, resp.StatusCode, "api_error",
			fmt.Sprintf("CodeWhisperer error (status %d): %s", resp.StatusCode, clientDetail(cwRespBody)))
	}

	// Debug: save CW request/response only when KIRO_DEBUG is set
	if os.Getenv("KIRO_DEBUG") != "" {
		debugDir := filepath.Join(os.TempDir(), "kiro-debug")
		os.MkdirAll(debugDir, 0700)
		os.WriteFile(filepath.Join(debugDir, "last-cw-request.json"), cwReqBody, 0600)
		os.WriteFile(filepath.Join(debugDir, "last-cw-response.bin"), cwRespBody, 0600)
	}

	// Translate the answer attempt by attempt: an interrupted attempt, or one
	// that stopped at MAX_TOKENS inside a tool call, is recovered the way
	// Kiro's client does it (recovery.go). Text of every attempt and the tool
	// calls of the last one make the answer.
	toolNames := buildToolNameMap(anthropicReq.Tools)
	var events []parser.SSEEvent
	emitter := newBlockEmitter(func(e parser.SSEEvent) { events = append(events, e) })
	currentReq := anthropicReq
	var hidden recoveredExchange
	var finalTools []*heldTool
	var allText strings.Builder
	convID := shortID(cwReq.ConversationState.ConversationId)
	recovery := &recoverySender{
		cfg: cfg, token: &token, ident: &ident, cw: &cwReq, body: &cwReqBody,
		reasoningStripped: &reasoningStripped, switches: &switches, maxSwitches: maxSwitches,
		refreshedFor: refreshedFor, adopt: adopt, logInfo: logInfo, logError: logError,
	}
	for recoveries := 0; ; {
		if usageMsg := formatMeteringUsage(parser.ParseMeteringEvents(cwRespBody)); usageMsg != "" && lg != nil {
			lg.LogInfo(fmt.Sprintf("%s [%s:%s]", usageMsg, logtext.Field(sessionID, loggedHeaderLimit), requestID))
		}
		translator := parser.NewStreamTranslator()
		frames := bytes.NewReader(cwRespBody)
		attemptStart := len(events) // the emitter's output before this attempt
		var attemptEvents []parser.SSEEvent
		for {
			payload, ferr := parser.ReadFramePayload(frames)
			if ferr != nil {
				if ferr != io.EOF && readErr == nil {
					readErr = ferr // a body that ends inside a frame did not finish
				}
				break
			}
			translated := translator.Translate(payload)
			restoreToolNames(translated, toolNames)
			attemptEvents = append(attemptEvents, translated...)
			emitter.push(translated)
		}
		kind := interruptionKind(readErr, silence, cfg.Network.BackendIdleCutAfter, translator, emitter)
		if kind == interruptNone {
			if readErr != nil {
				logError(fmt.Sprintf("CodeWhisperer response read failed (non-stream) convId=%s after %d bytes, %s since sent, backend silent %s: %v",
					convID, len(cwRespBody), time.Since(sentAt).Round(time.Millisecond), silence.Round(time.Millisecond), readErr))
				return writeNonStreamError(w, lg, http.StatusInternalServerError, "api_error",
					fmt.Sprintf("CodeWhisperer Error: the response ended before it was complete: %v", readErr))
			}
			// The finished attempt keeps its own order (text after a tool
			// stays after it); earlier attempts gave only their text.
			finished := translator.Finish()
			restoreToolNames(finished, toolNames)
			emitter.push(finished)
			finalTools = emitter.heldTools()
			events = append(append(events[:attemptStart], attemptEvents...), finished...)
			break
		}
		cause := interruptionCause(kind, readErr, silence, cfg.Network.BackendIdleCutAfter)
		if !cfg.Advanced.InterruptedToolRecovery || recoveries >= maxRecoveries {
			why := "recovery is off (advanced.interrupted_tool_recovery)"
			if cfg.Advanced.InterruptedToolRecovery {
				why = fmt.Sprintf("%d recoveries in a row already", recoveries)
			}
			logError(fmt.Sprintf("Interrupted response (non-stream) convId=%s (%s), backend silent %s, %s since sent, %d bytes - path 3, %s: failing the response: %v",
				convID, cause, silence.Round(time.Millisecond), time.Since(sentAt).Round(time.Millisecond), len(cwRespBody), why, readErr))
			if kind == interruptTruncated || recoveries >= maxRecoveries || isBackendIdleCut(readErr, silence, cfg.Network.BackendIdleCutAfter) {
				// Resending as it is cannot help: a 400, which Claude Code
				// does not resend.
				return writeNonStreamError(w, lg, http.StatusBadRequest, "invalid_request_error", interruptionErrorMessage(kind, silence, recoveries))
			}
			return writeNonStreamError(w, lg, http.StatusInternalServerError, "api_error",
				fmt.Sprintf("CodeWhisperer Error: the response ended before it was complete: %v", readErr))
		}
		recoveries++
		text, tools := emitter.endAttempt()
		allText.WriteString(text)
		var what string
		if kind == interruptResend && strings.TrimSpace(text) == "" {
			what = "resending the same request"
			if !sleepCtx(ctx, recoveryBackoff()) {
				return statusClientClosedRequest
			}
		} else {
			turns := recoveryTurns(text, tools, kind == interruptTruncated, isBackendIdleCut(readErr, silence, cfg.Network.BackendIdleCutAfter))
			hidden.Turns = append(hidden.Turns, turns...)
			if strings.TrimSpace(text) != "" {
				hidden.LeadTexts = append(hidden.LeadTexts, text)
			}
			currentReq = extendedRequest(currentReq, turns)
			if err := recovery.prepare(currentReq); err != nil {
				return writeNonStreamError(w, lg, http.StatusInternalServerError, "api_error", fmt.Sprintf("Failed to serialize request: %v", err))
			}
			what = describeRecovery(tools)
		}
		logWarn(fmt.Sprintf("Interrupted response (non-stream) convId=%s (%s), backend silent %s, %s since sent, %d bytes - path %s, recovery %d of %d: %s",
			convID, cause, silence.Round(time.Millisecond), time.Since(sentAt).Round(time.Millisecond), len(cwRespBody),
			recoveryPath(kind, text), recoveries, maxRecoveries, what))
		sentAt = time.Now()
		next, serr := recovery.send(ctx)
		if serr != nil {
			if ctx.Err() != nil {
				return statusClientClosedRequest
			}
			rejection, terminal := classifyRecoveryError(serr, ident, token, rejected(anthropicReq.Model, &cwReq, len(cwReqBody), inputLimit, nil))
			errorLine := fmt.Sprintf("Recovery request (non-stream) convId=%s failed: %v", convID, serr)
			if rejection.hint != "" {
				errorLine += " - " + rejection.hint
			}
			logError(errorLine)
			if terminal {
				return writeNonStreamError(w, lg, rejection.status, rejection.errType, rejection.message)
			}
			return writeNonStreamError(w, lg, http.StatusBadGateway, "api_error", recoveryFailureMessage(serr))
		}
		body := newLastReadReader(next.Body, time.Now())
		cwRespBody, readErr = io.ReadAll(body)
		next.Body.Close()
		silence = body.silence()
		if readErr != nil && ctx.Err() != nil {
			return statusClientClosedRequest
		}
	}
	_, summary := parser.ParseEventsWithSummary(cwRespBody)
	rememberReasoning(cwReq.ConversationState.CurrentMessage.UserInputMessage.ModelId, cwReq.scope,
		summary.Reasoning, summary.ToolUseIDs, summary.Text)
	if len(hidden.Turns) > 0 {
		allText.WriteString(summary.Text)
		ids := make([]string, 0, len(finalTools))
		for _, t := range finalTools {
			ids = append(ids, t.id)
		}
		recoveredTurns.put(recoveryKeys(recoveryScope(anthropicReq), ids, allText.String()), hidden)
	}

	contexts, toolCount, outputChars, blocksErr := nonStreamContentBlocks(events)
	if blocksErr != nil {
		if lg != nil {
			lg.LogError(fmt.Sprintf("Non-stream answer dropped: %v [%s:%s]", blocksErr, logtext.Field(sessionID, loggedHeaderLimit), requestID))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		if encErr := json.NewEncoder(w).Encode(map[string]any{
			"type":  "error",
			"error": map[string]any{"type": "api_error", "message": "The Kiro " + blocksErr.Error()},
		}); encErr != nil && lg != nil {
			lg.LogError(fmt.Sprintf("Non-stream error envelope write failed: %v", encErr))
		}
		return http.StatusBadGateway
	}

	if lg != nil {
		lg.LogInfo(fmt.Sprintf("Parser (non-stream): %d events, hasText=%v, hasToolUse=%v, stopReason=%s reasoningChars=%d%s%s [%s:%s]",
			len(events), len(contexts) > toolCount, toolCount > 0,
			backendStopReasonLabel(summary.BackendStopReason), summary.ReasoningChars,
			contextPctField(summary.ContextUsagePercentage, summary.HasContextUsage),
			servedModelField(summary.ServedModel), logtext.Field(sessionID, loggedHeaderLimit), requestID))
	}

	if len(contexts) == 0 && summary.StopReason == "max_tokens" {
		// The model spent its whole output budget (on reasoning) before it
		// wrote anything. Say so in a normal message instead of nothing.
		if lg != nil {
			lg.LogError(outputLimitLogLine(summary.BackendStopReason, summary.ReasoningChars, len(cwRespBody)))
		}
		contexts = append(contexts, map[string]any{"type": "text", "text": outputLimitNote})
	}

	// Build Anthropic response
	anthropicResp := map[string]any{
		"content":       contexts,
		"model":         anthropicReq.Model,
		"role":          "assistant",
		"stop_reason":   summary.StopReason,
		"stop_sequence": nil,
		"type":          "message",
		// The same counts as the streaming path's message_delta.
		"usage": usageObject(
			inputTokensFor(summary.ContextUsagePercentage, summary.HasContextUsage, inputLimit, len(cwReqBody)),
			estimatedOutputTokens(outputChars)),
	}

	// Send response
	w.Header().Set("Content-Type", "application/json")
	if err := writeNonStreamJSON(w, anthropicResp); err != nil && lg != nil {
		lg.LogError(fmt.Sprintf("Non-stream response write failed [%s:%s]: %v", logtext.Field(sessionID, loggedHeaderLimit), requestID, err))
	}
	return http.StatusOK
}

// writeNonStreamError answers a non-streaming request with an Anthropic error
// envelope and returns the status it wrote.
func writeNonStreamError(w http.ResponseWriter, lg *logger.Logger, status int, errType, message string) int {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if encErr := json.NewEncoder(w).Encode(map[string]any{
		"type":  "error",
		"error": map[string]any{"type": errType, "message": message},
	}); encErr != nil && lg != nil {
		lg.LogError(fmt.Sprintf("Non-stream error envelope write failed: %v", encErr))
	}
	return status
}

// writeNonStreamJSON writes a non-streaming answer under the per-write
// deadline streaming uses (streamWriteTimeout), so a client that stops reading
// without closing cannot hold the handler forever. It flushes before clearing
// the deadline, so the whole answer is written under it and no deadline stays
// armed for a later request on the same connection. A writer without
// deadlines answers http.ErrNotSupported, which is ignored.
func writeNonStreamJSON(w http.ResponseWriter, v any) error {
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Now().Add(streamWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	if err := jsonStr.NewEncoder(w).Encode(v); err != nil {
		return err
	}
	if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// usageObject is the usage reported to the client. The cache fields are always
// 0: Kiro does not say how much of a request it read from its cache.
func usageObject(inputTokens, outputTokens int) map[string]any {
	return map[string]any{
		"input_tokens":                inputTokens,
		"output_tokens":               outputTokens,
		"cache_creation_input_tokens": 0,
		"cache_read_input_tokens":     0,
	}
}

// modelInputLimit is kiroModel's input token limit in the live catalog, 0 when
// the catalog does not say. The handlers read it when the request starts, so a
// catalog refresh never delays the end of a response.
func modelInputLimit(kiroModel string) int {
	entry, _ := modelCatalog.Lookup(kiroModel)
	return entry.TokenLimits.MaxInputTokens
}

// inputTokensFor is the input usage of an answered request: the percentage of
// the model's input limit Kiro reported, at most the limit itself, or the
// estimate from the request's size when Kiro sent no percentage or the limit is
// unknown. A percentage of 0 or less measures nothing: every request has input.
func inputTokensFor(percentage float64, sent bool, inputLimit, requestBytes int) int {
	if !sent || percentage <= 0 || inputLimit <= 0 {
		return estimatedInputTokens(requestBytes)
	}
	return int(math.Round(min(percentage, 100) / 100 * float64(inputLimit)))
}

// estimatedInputTokens is the input usage estimated from a request's size:
// bytes / 4.
func estimatedInputTokens(requestBytes int) int {
	return requestBytes / 4
}

// estimatedOutputTokens is the output usage reported to the client: bytes
// / 4, rounded up, so an answer with any text never reports 0 tokens ("OK" was
// reported as 0 with plain integer division).
func estimatedOutputTokens(chars int) int {
	return (chars + 3) / 4
}

// nonStreamContentBlocks builds the content of a non-streaming answer from the
// parsed events, in arrival order: one text block per run of text, and one
// tool_use block per tool call with its own id, name and input. A text run of
// only whitespace is dropped. It also returns the number of tool blocks and
// the characters of text and tool input, for the usage estimate. A tool call
// whose input is not valid JSON is an error (malformedToolInputError): the
// answer would otherwise carry a tool call with an input the model never gave.
func nonStreamContentBlocks(events []parser.SSEEvent) (blocks []map[string]any, tools int, outputChars int, err error) {
	type toolBlock struct {
		block map[string]any
		input strings.Builder
	}
	type pending struct {
		text *strings.Builder
		tool *toolBlock
	}
	var order []pending
	toolsByIndex := map[any]*toolBlock{}
	// A text block keeps its own text: an answer recovered after an
	// interruption has one text block per attempt (recovery.go), and the
	// history of later requests relies on finding the first one whole.
	textByIndex := map[any]*strings.Builder{}
	appendText := func(text string) {
		outputChars += len(text)
		if n := len(order); n > 0 && order[n-1].text != nil {
			order[n-1].text.WriteString(text)
			return
		}
		b := &strings.Builder{}
		b.WriteString(text)
		order = append(order, pending{text: b})
	}

	for _, event := range events {
		dataMap, ok := event.Data.(map[string]any)
		if !ok {
			continue
		}
		switch event.Event {
		case "content_block_start":
			cb, ok := dataMap["content_block"].(map[string]any)
			if ok && cb["type"] == "text" {
				b := &strings.Builder{}
				textByIndex[dataMap["index"]] = b
				order = append(order, pending{text: b})
				continue
			}
			if !ok || cb["type"] != "tool_use" {
				continue
			}
			tb := &toolBlock{block: map[string]any{"type": "tool_use", "id": cb["id"], "name": cb["name"]}}
			toolsByIndex[dataMap["index"]] = tb
			order = append(order, pending{tool: tb})
		case "content_block_delta":
			if delta, ok := dataMap["delta"].(map[string]any); ok {
				switch delta["type"] {
				case "text_delta":
					if text, ok := delta["text"].(string); ok {
						if b := textByIndex[dataMap["index"]]; b != nil {
							outputChars += len(text)
							b.WriteString(text)
						} else {
							appendText(text)
						}
					}
				case "input_json_delta":
					if pj, ok := delta["partial_json"].(string); ok {
						outputChars += len(pj)
						if tb := toolsByIndex[dataMap["index"]]; tb != nil {
							tb.input.WriteString(pj)
						}
					}
				}
			}
			// Also check direct content field (Kiro raw format)
			if content, ok := dataMap["content"].(string); ok && content != "" {
				appendText(content)
			}
		}
	}

	blocks = []map[string]any{} // an empty answer is "content": [], never null
	for _, p := range order {
		if p.text != nil {
			if text := p.text.String(); strings.TrimSpace(text) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": text})
			}
			continue
		}
		input := map[string]any{}
		if raw := p.tool.input.String(); raw != "" {
			if uerr := jsonStr.Unmarshal([]byte(raw), &input); uerr != nil {
				return nil, 0, 0, &malformedToolInputError{name: fmt.Sprint(p.tool.block["name"]), id: fmt.Sprint(p.tool.block["id"]), err: uerr}
			}
		}
		p.tool.block["input"] = input
		blocks = append(blocks, p.tool.block)
		tools++
	}
	return blocks, tools, outputChars, nil
}

// malformedToolInputError is a tool call of a non-streaming answer whose
// input the backend sent as JSON that does not parse.
type malformedToolInputError struct {
	name, id string
	err      error
}

func (e *malformedToolInputError) Error() string {
	return fmt.Sprintf("backend sent malformed tool input for tool %s (%s): %v", e.name, e.id, e.err)
}

// sendSSEEvent sends an SSE event and optionally captures it. It reports
// whether the client write and flush succeeded.
func sendSSEEvent(w http.ResponseWriter, flusher http.Flusher, eventType string, data any, capturedEvents *[]CapturedSSEEvent) bool {
	json, err := jsonStr.Marshal(data)
	if err != nil {
		return false
	}

	// Capture event if capturedEvents is provided
	if capturedEvents != nil {
		*capturedEvents = append(*capturedEvents, CapturedSSEEvent{
			Event: eventType,
			Data:  string(json),
		})
	}

	// One write per frame: the keepalive ping shares this writer and must
	// never land between an event line and its data line.
	if _, err := io.WriteString(w, "event: "+eventType+"\ndata: "+string(json)+"\n\n"); err != nil {
		return false // the client is gone; the handler learns it from the request context
	}
	if stream, ok := flusher.(*keepaliveWriter); ok {
		return stream.flush()
	}
	flusher.Flush()
	return true
}

// isInvalidBearerToken reports whether a CodeWhisperer 403 body indicates an
// expired/invalid bearer token. Kiro also answers 403 (AccessDeniedException)
// for models an account cannot use, so a 403 alone must not trigger the
// token-refresh path — that misdiagnosis made unavailable models look like an
// endless "Token refreshed, please retry" loop.
//
// What counts is a __type that contains ExpiredToken, or one of the wordings
// below, which name the credential or say what is wrong with it. The word
// token alone does not: a denial can speak of a token's user or a token limit.
func isInvalidBearerToken(body []byte) bool {
	var parsed struct {
		ErrorType string `json:"__type"`
	}
	if json.Unmarshal(body, &parsed) == nil && strings.Contains(strings.ToLower(parsed.ErrorType), "expiredtoken") {
		return true
	}
	s := strings.ToLower(string(body))
	return strings.Contains(s, "bearer token") ||
		strings.Contains(s, "security token") ||
		strings.Contains(s, "invalid token") ||
		strings.Contains(s, "token is invalid") ||
		strings.Contains(s, "token expired") ||
		strings.Contains(s, "token has expired") ||
		strings.Contains(s, "invalid_token")
}

// contextTooLongMessage is what the client gets when Kiro rejects a request of
// requestBytes as too long. Claude Code matches the whole text and reads both
// numbers to know how much to trim, so nothing may be added to it. Kiro names
// no numbers: the first is the size estimate, raised above the second when it
// falls short, and the second is the model's input limit, or one less than the
// estimate when the catalog has none (inputLimit 0).
func contextTooLongMessage(requestBytes, inputLimit int) string {
	tokens := estimatedInputTokens(requestBytes)
	limit := inputLimit
	if limit <= 0 {
		limit = max(tokens-1, 1)
	}
	return fmt.Sprintf("prompt is too long: %d tokens > %d maximum", max(tokens, limit+1), limit)
}

// contextTooLongHint is the advice for a person; it goes to the log because
// the client's message has no room for it.
const contextTooLongHint = "The conversation exceeds Kiro's input-size limit: run /compact to shrink the history or /clear to start fresh, then retry. " +
	"Removing unused MCP servers also makes every request smaller."

// isContextLengthExceeded reports whether a CodeWhisperer 400 body indicates the
// request exceeded the backend's input-size limit. Retrying an oversized request
// can never succeed, and the default error path mislabels it as overloaded_error
// (which the Anthropic SDK auto-retries), so the client only ever sees a generic
// "API Error" instead of the real cause.
func isContextLengthExceeded(body []byte) bool {
	var parsed struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		if strings.ToLower(parsed.Reason) == "content_length_exceeds_threshold" {
			return true
		}
		// Match the message field exactly rather than scanning the whole body:
		// AWS may echo user content (e.g. an oversized tool description) into
		// other 400 errors, and a loose substring scan would misfire on those.
		return strings.TrimRight(strings.ToLower(parsed.Message), ". ") == "input is too long"
	}
	// Non-JSON body: only trust the structured enum, never the English phrase.
	return strings.Contains(strings.ToLower(string(body)), "content_length_exceeds_threshold")
}

// isInvalidModelID reports whether a CodeWhisperer 400 body says the requested
// model id does not exist on the backend: {"message":"Invalid model. Please
// select a different model to continue.","reason":"INVALID_MODEL_ID"}. The
// failure is deterministic — retrying can never succeed — and the generic error
// path labels it overloaded_error, which the Anthropic SDK auto-retries, so the
// client looped silently forever instead of showing the user anything.
func isInvalidModelID(body []byte) bool {
	var parsed struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		if strings.EqualFold(parsed.Reason, "invalid_model_id") {
			return true
		}
		// Match the message field exactly (see isContextLengthExceeded: AWS can
		// echo user content into other 400 errors, so no loose substring scan).
		return strings.TrimRight(strings.ToLower(parsed.Message), ". ") ==
			"invalid model. please select a different model to continue"
	}
	// Non-JSON body: only trust the structured enum, never the English phrase.
	return strings.Contains(strings.ToLower(string(body)), "invalid_model_id")
}

// isRequestBodyInvalid reports whether CodeWhisperer explicitly rejected the
// request schema. Only structured fields are inspected because user-controlled
// content may contain the same words without describing the actual error.
func isRequestBodyInvalid(body []byte) bool {
	var parsed struct {
		Reason    string `json:"reason"`
		Code      string `json:"code"`
		ErrorType string `json:"__type"`
		Message   string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return false
	}

	for _, value := range []string{parsed.Reason, parsed.Code, parsed.ErrorType} {
		normalized := strings.ToLower(strings.TrimSpace(value))
		if normalized == "request_body_invalid" ||
			normalized == "invalid_request" ||
			normalized == "invalid_request_exception" ||
			strings.HasSuffix(normalized, "#invalidrequestexception") {
			return true
		}
	}

	message := strings.TrimRight(strings.ToLower(strings.TrimSpace(parsed.Message)), ". ")
	return message == "request body is invalid" ||
		message == "invalid request body" ||
		message == "improperly formed request"
}

// isTransientOverload reports whether a non-200 CodeWhisperer response is a
// transient backend capacity failure worth retrying with backoff. Kiro sheds
// load under heavy concurrent traffic with an HTTP 500 whose body says
// "Encountered unexpectedly high load ... please try again"; it can also surface
// as 429 (throttling) or 503 (unavailable). These are the opposite of a 400
// context-length error: the same request will succeed once load subsides.
func isTransientOverload(status int, body []byte) bool {
	if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		return true
	}
	if status != http.StatusInternalServerError {
		return false
	}
	s := strings.ToLower(string(body))
	return strings.Contains(s, "high load") ||
		strings.Contains(s, "please try again") ||
		strings.Contains(s, "try again later") ||
		strings.Contains(s, "throttl") ||
		strings.Contains(s, "overloaded") ||
		strings.Contains(s, "capacity")
}

// retryBackoff returns an exponential backoff duration with full jitter for the
// given 1-based retry attempt. Jitter is essential here: the Kiro backend sheds
// load in synchronized waves, so N parallel subagents that all fail and retry in
// lockstep just re-collide. Jitter desynchronizes them. Capped at 8s.
func retryBackoff(attempt int) time.Duration {
	const base = 400 * time.Millisecond
	const maxBackoff = 8 * time.Second
	backoff := base << (attempt - 1) // attempt is >= 1
	if backoff <= 0 || backoff > maxBackoff {
		backoff = maxBackoff
	}
	// Full jitter within [backoff/2, backoff] to keep a floor while spreading.
	half := int(backoff / 2)
	return backoff/2 + time.Duration(cryptoRandIntn(half+1))
}

// sendNonRetryableErrorEvent ends a streaming request with nonRetryableError.
func sendNonRetryableErrorEvent(w *keepaliveWriter, message string) {
	sendClientError(w, nonRetryableError(message))
}

// sendClientError ends a streaming request with e: as a plain HTTP error, like
// Anthropic's own API, when nothing has been sent yet, and as an SSE event once
// the stream has started. message_start goes out as soon as Kiro answers 200,
// so only failures before that answer (connection, auth, 4xx/5xx from Kiro)
// get an HTTP status; a failure after it is an error event inside the 200,
// as with Anthropic's API once its stream has begun.
func sendClientError(w *keepaliveWriter, e clientError) {
	envelope := e.envelope()
	if body, err := jsonStr.Marshal(envelope); err == nil && w.writeError(e.status, body) {
		return
	}
	sendSSEEvent(w, w, "error", envelope, nil)
}

func sendErrorEvent(w http.ResponseWriter, flusher http.Flusher, message string, err error) {
	// Include error details in the message
	fullMessage := message
	if err != nil {
		fullMessage = fmt.Sprintf("%s: %v", message, err)
	}

	errorResp := map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    "overloaded_error",
			"message": fullMessage,
		},
	}

	sendSSEEvent(w, flusher, "error", errorResp, nil)
}

// FileExists checks if a file or directory exists
func FileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil // File or directory exists
	}
	if os.IsNotExist(err) {
		return false, nil // File or directory does not exist
	}
	return false, err // Other error
}
