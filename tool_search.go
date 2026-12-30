package main

import (
	"encoding/json"
	"strings"
)

// Tool search: Claude Code marks tools it has not loaded yet with
// defer_loading and gives the model a ToolSearch tool to load them. The result
// of a ToolSearch call is a list of tool_reference blocks. The Anthropic API
// keeps a deferred tool's definition out of the model's context until a
// tool_reference names it; Kiro has no such notion, so the proxy does it.

// withoutDeferredTools returns the tools whose definitions the model needs, in
// their order, and how many were left out: every tool that is not deferred, and
// a deferred one that a tool_reference named or that was already called.
func withoutDeferredTools(tools []AnthropicTool, messages []AnthropicRequestMessage) (kept []AnthropicTool, deferred int) {
	loaded := loadedToolNames(messages)
	for _, tool := range tools {
		if notLoaded(tool, loaded) {
			deferred++
			continue
		}
		kept = append(kept, tool)
	}
	return kept, deferred
}

// notLoaded reports whether tool is deferred and not among the loaded names.
func notLoaded(tool AnthropicTool, loaded map[string]bool) bool {
	return tool.DeferLoading && !loaded[tool.Name]
}

// unsentToolBytes is how many bytes of a request's JSON are the tools Kiro does
// not receive, each with its comma: the server tools and, with toolSearch on,
// those withoutDeferredTools would leave out.
func unsentToolBytes(tools []json.RawMessage, messages []AnthropicRequestMessage, toolSearch bool) int {
	loaded := loadedToolNames(messages)
	bytes := 0
	for _, raw := range tools {
		var tool AnthropicTool
		// A tool that does not decode is counted: it only makes the estimate
		// higher.
		if err := json.Unmarshal(raw, &tool); err != nil {
			continue
		}
		if _, server := serverToolKind(tool); server || toolSearch && notLoaded(tool, loaded) {
			bytes += len(raw) + 1
		}
	}
	return bytes
}

// loadedToolNames are the names of the tools that messages reference in a tool
// result or call.
func loadedToolNames(messages []AnthropicRequestMessage) map[string]bool {
	loaded := map[string]bool{}
	for _, message := range messages {
		blocks, _ := message.Content.([]any)
		for _, raw := range blocks {
			block, _ := raw.(map[string]any)
			switch block["type"] {
			case "tool_use":
				if name, ok := block["name"].(string); ok {
					loaded[name] = true
				}
			case "tool_result":
				items, _ := block["content"].([]any)
				for _, item := range items {
					if name, ok := toolReferenceName(item); ok {
						loaded[name] = true
					}
				}
			}
		}
	}
	return loaded
}

// toolReferenceName is the tool a tool_reference block names. Any other block
// yields false.
func toolReferenceName(item any) (string, bool) {
	block, _ := item.(map[string]any)
	if block["type"] != "tool_reference" {
		return "", false
	}
	name, ok := block["tool_name"].(string)
	return name, ok
}

// toolResultTexts are the texts of a tool result's content blocks, in order.
// Consecutive tool_reference blocks make one text with a line per tool. Other
// blocks have no text (images travel apart, see extractImagesFromContent).
func toolResultTexts(items []any) []string {
	var texts, references []string
	flush := func() {
		if len(references) > 0 {
			texts = append(texts, strings.Join(references, "\n"))
			references = nil
		}
	}
	for _, item := range items {
		if name, ok := toolReferenceName(item); ok {
			references = append(references, "Tool loaded: "+name)
			continue
		}
		block, _ := item.(map[string]any)
		if text, ok := block["text"].(string); ok {
			flush()
			texts = append(texts, text)
		}
	}
	flush()
	return texts
}
