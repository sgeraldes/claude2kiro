package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Server tools: the Anthropic API runs some tools itself (web search, web
// fetch, code execution). A client asks for one with an entry of tools that has
// a versioned type, such as web_search_20250305, and no input_schema. Kiro has
// none of them and rejects the whole request with "Invalid tool use format.",
// so the proxy takes those entries out before it builds the Kiro request.

// versionedToolType matches the type of a tool Anthropic defines: its kind and
// the date of its version.
var versionedToolType = regexp.MustCompile(`^([a-z][a-z0-9_]*)_\d{8}$`)

// notServerTools are the kinds with a versioned type and no input_schema that
// are left as they came: Anthropic defines the first four but the client runs
// them, and the tool search ones belong to the client's deferred tools
// (tool_search.go).
var notServerTools = []string{
	"bash", "computer", "memory", "text_editor",
	"tool_search_tool_bm25", "tool_search_tool_regex",
}

// serverToolKind is the kind of server tool an entry of tools asks for, without
// its version ("web_search"). Any other tool yields false.
func serverToolKind(tool AnthropicTool) (string, bool) {
	if tool.InputSchema != nil {
		return "", false
	}
	m := versionedToolType.FindStringSubmatch(tool.Type)
	if m == nil || slices.Contains(notServerTools, m[1]) {
		return "", false
	}
	return m[1], true
}

// splitServerTools separates the tools to send to Kiro, in their order, from
// the server tools, given as their distinct kinds. The proxy runs one of them,
// web_search, when it is all the request asks for (web_search.go).
func splitServerTools(tools []AnthropicTool) (kept []AnthropicTool, unsupported []string) {
	for _, tool := range tools {
		kind, ok := serverToolKind(tool)
		if !ok {
			kept = append(kept, tool)
			continue
		}
		if !slices.Contains(unsupported, kind) {
			unsupported = append(unsupported, kind)
		}
	}
	return kept, unsupported
}

// serverToolsUnavailableMessage tells the client which server tools it asked
// for and cannot have.
func serverToolsUnavailableMessage(kinds []string) string {
	if len(kinds) == 1 {
		return fmt.Sprintf("The %s server tool is not available through this gateway", kinds[0])
	}
	return fmt.Sprintf("The %s server tools are not available through this gateway", strings.Join(kinds, ", "))
}
