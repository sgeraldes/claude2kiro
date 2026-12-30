package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/kiroide"
	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// Web search. A request whose only tool is Anthropic's web_search server tool
// is answered by the proxy with Kiro's own search, the web_search tool of its
// MCP endpoint. It needs no key or account beyond the Kiro login, and no model
// is called: the client gets the results and reads them itself.

const (
	webSearchKind = "web_search"
	// webSearchPrefix is how Claude Code's WebSearch words its request.
	webSearchPrefix = "Perform a web search for the query:"
	// maxSearchQuery is the longest query Kiro's search takes.
	maxSearchQuery = 200
	// maxSearchAnswer bounds what is read of Kiro's answer.
	maxSearchAnswer = 4 << 20
)

type webSearchResult struct {
	Title         string `json:"title"`
	URL           string `json:"url"`
	Snippet       string `json:"snippet"`
	PublishedDate *int64 `json:"publishedDate"` // milliseconds
}

// searchQuery is what the last user message asks to search for.
func searchQuery(messages []AnthropicRequestMessage) string {
	for _, m := range slices.Backward(messages) {
		if m.Role != "user" {
			continue
		}
		text := getMessageContent(m.Content)
		if _, after, found := strings.Cut(text, webSearchPrefix); found {
			text = after
		}
		query := []rune(strings.TrimSpace(text))
		return string(query[:min(len(query), maxSearchQuery)])
	}
	return ""
}

// mcpURL is Kiro's MCP endpoint, next to the generate one.
func mcpURL(generateEndpoint string) (string, error) {
	u, err := url.Parse(generateEndpoint)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid CodeWhisperer endpoint %q", generateEndpoint)
	}
	u.Path = "/mcp"
	u.RawQuery = ""
	return u.String(), nil
}

// kiroWebSearch runs query on Kiro's search. A rejected bearer and spent credits
// are recovered as in a chat request: the token is renewed or the next fallback
// identity takes over.
func kiroWebSearch(ctx context.Context, query string) ([]webSearchResult, error) {
	cfg := config.Get()
	endpoint, err := mcpURL(cfg.Advanced.CodeWhispererEndpoint)
	if err != nil {
		return nil, err
	}
	token, ident, err := tokenForRequest()
	if err != nil {
		return nil, err
	}
	refreshed := map[string]bool{}
	// One renewal and one switch per fallback identity, at most.
	recoveries := len(cfg.Auth.FallbackProfiles) + 2
	for attempt := 0; ; attempt++ {
		status, answer, err := postWebSearch(ctx, endpoint, token, query, cfg.Network.HTTPTimeout)
		if err != nil {
			return nil, err
		}
		if attempt < recoveries {
			if isMonthlyQuotaExceeded(status, answer) {
				if token, ident, err = switchToFallbackIdentity(ident, token); err != nil {
					return nil, fmt.Errorf("kiro credits exhausted: %w", err)
				}
				continue
			}
			if status == http.StatusUnauthorized || status == http.StatusForbidden && isInvalidBearerToken(answer) {
				if token, ident, _, err = recoverFromInvalidBearer(ident, token, refreshed, true); err != nil {
					return nil, err
				}
				continue
			}
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("kiro search answered %d: %s", status, answer[:min(len(answer), 200)])
		}
		return parseWebSearch(answer)
	}
}

func postWebSearch(ctx context.Context, endpoint string, token TokenData, query string, timeout time.Duration) (int, []byte, error) {
	body, err := json.Marshal(map[string]any{
		"id":         generateUUID(),
		"jsonrpc":    "2.0",
		"method":     "tools/call",
		"params":     map[string]any{"name": webSearchKind, "arguments": map[string]any{"query": query}},
		"profileArn": requestProfileArn(token),
	})
	if err != nil {
		return 0, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", kiroide.UserAgent())
	resp, err := proxyHttpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxSearchAnswer))
	return resp.StatusCode, answer, err
}

// parseWebSearch reads the JSON-RPC answer, whose one text block is itself the
// JSON list of results.
func parseWebSearch(answer []byte) ([]webSearchResult, error) {
	var rpc struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(answer, &rpc); err != nil {
		return nil, fmt.Errorf("unreadable search answer: %w", err)
	}
	if rpc.Error != nil {
		return nil, errors.New(rpc.Error.Message)
	}
	if len(rpc.Result.Content) == 0 {
		return nil, errors.New("the search answer has no content")
	}
	text := rpc.Result.Content[0].Text
	if rpc.Result.IsError {
		return nil, errors.New(text)
	}
	var found struct {
		Results []webSearchResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(text), &found); err != nil {
		return nil, fmt.Errorf("unreadable search results: %w", err)
	}
	return found.Results, nil
}

// hostOf is the host name in a domain list entry or a result address, without
// scheme, port, path or trailing dot, in lower case.
func hostOf(address string) string {
	if !strings.Contains(address, "://") {
		address = "//" + address
	}
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}

// filterByDomain applies the request's allowed_domains or blocked_domains. A
// domain covers its subdomains.
func filterByDomain(results []webSearchResult, allowed, blocked []string) []webSearchResult {
	within := func(host string, domains []string) bool {
		return slices.ContainsFunc(domains, func(d string) bool {
			d = hostOf(d)
			return d != "" && (host == d || strings.HasSuffix(host, "."+d))
		})
	}
	return slices.DeleteFunc(results, func(r webSearchResult) bool {
		host := hostOf(r.URL)
		return host == "" || len(allowed) > 0 && !within(host, allowed) || within(host, blocked)
	})
}

// webSearchBlocks is the content of the answer, as Anthropic's API gives it,
// and the text in it.
func webSearchBlocks(id, query string, results []webSearchResult, searchErr error) ([]map[string]any, string) {
	var text strings.Builder
	var found any
	if searchErr != nil {
		found = map[string]any{"type": "web_search_tool_result_error", "error_code": "unavailable"}
		fmt.Fprintf(&text, "The web search failed: %v", searchErr)
	} else {
		list := []map[string]any{}
		for i, r := range results {
			var age any
			if r.PublishedDate != nil {
				age = time.UnixMilli(*r.PublishedDate).UTC().Format("2006-01-02")
			}
			list = append(list, map[string]any{"type": "web_search_result", "url": r.URL, "title": r.Title, "page_age": age, "encrypted_content": ""})
			fmt.Fprintf(&text, "%d. %s\n%s\n%s\n\n", i+1, r.Title, r.URL, r.Snippet)
		}
		found = list
		if len(results) == 0 {
			text.WriteString("The web search found no results.")
		}
	}
	return []map[string]any{
		{"type": "server_tool_use", "id": id, "name": webSearchKind, "input": map[string]any{"query": query}},
		{"type": "web_search_tool_result", "tool_use_id": id, "content": found},
		{"type": "text", "text": text.String()},
	}, text.String()
}

// serveWebSearch answers a request for the web_search server tool and returns
// the status and the text it sent.
func serveWebSearch(w http.ResponseWriter, r *http.Request, lg *logger.Logger, req AnthropicRequest) (int, string) {
	query := searchQuery(req.Messages)
	if query == "" {
		message := "The web_search request has no text to search for"
		return writeNonStreamError(w, lg, http.StatusBadRequest, "invalid_request_error", message), message
	}
	var allowed, blocked []string
	for _, tool := range req.Tools {
		if kind, ok := serverToolKind(tool); ok && kind == webSearchKind {
			allowed = append(allowed, tool.AllowedDomains...)
			blocked = append(blocked, tool.BlockedDomains...)
		}
	}
	if len(allowed) > 0 && len(blocked) > 0 {
		message := "web_search takes allowed_domains or blocked_domains, not both"
		return writeNonStreamError(w, lg, http.StatusBadRequest, "invalid_request_error", message), message
	}
	results, searchErr := kiroWebSearch(r.Context(), query)
	if r.Context().Err() != nil {
		lg.LogInfo("Client disconnected during a web search")
		return statusClientClosedRequest, ""
	}
	if searchErr != nil {
		lg.LogError(fmt.Sprintf("Web search failed: %v", searchErr))
	}
	results = filterByDomain(results, allowed, blocked)
	lg.LogInfo(fmt.Sprintf("Web search run by Kiro: %d results", len(results)))

	id := "srvtoolu_" + strings.ReplaceAll(generateUUID(), "-", "")
	blocks, text := webSearchBlocks(id, query, results, searchErr)
	usage := usageObject(estimatedInputTokens(len(query)), estimatedOutputTokens(len(text)))
	usage["server_tool_use"] = map[string]any{"web_search_requests": 1}
	message := map[string]any{
		"id": "msg_" + strings.ReplaceAll(generateUUID(), "-", ""), "type": "message", "role": "assistant",
		"model": req.Model, "content": blocks, "stop_reason": "end_turn", "stop_sequence": nil, "usage": usage,
	}

	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(message); err != nil {
			lg.LogError(fmt.Sprintf("Failed to write the search answer: %v", err))
		}
		return http.StatusOK, text
	}
	streamWebSearch(w, message, blocks, usage)
	return http.StatusOK, text
}

// streamWebSearch writes the answer as the events of a streamed message.
func streamWebSearch(w http.ResponseWriter, message map[string]any, blocks []map[string]any, usage map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	flusher, _ := w.(http.Flusher)
	send := func(event string, data map[string]any) {
		data["type"] = event
		sendSSEEvent(w, flusher, event, data, nil)
	}
	start := map[string]any{}
	for k, v := range message {
		start[k] = v
	}
	start["content"], start["stop_reason"] = []any{}, nil
	send("message_start", map[string]any{"message": start})
	for i, block := range blocks {
		opening, delta := block, map[string]any(nil)
		switch block["type"] {
		case "server_tool_use":
			input, _ := json.Marshal(block["input"])
			opening = map[string]any{"type": block["type"], "id": block["id"], "name": block["name"], "input": map[string]any{}}
			delta = map[string]any{"type": "input_json_delta", "partial_json": string(input)}
		case "text":
			opening = map[string]any{"type": "text", "text": ""}
			delta = map[string]any{"type": "text_delta", "text": block["text"]}
		}
		send("content_block_start", map[string]any{"index": i, "content_block": opening})
		if delta != nil {
			send("content_block_delta", map[string]any{"index": i, "delta": delta})
		}
		send("content_block_stop", map[string]any{"index": i})
	}
	send("message_delta", map[string]any{"delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": usage})
	send("message_stop", map[string]any{})
}
