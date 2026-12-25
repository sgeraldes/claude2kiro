package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

// handleCountTokens answers POST /v1/messages/count_tokens with an estimate:
// the bytes of the client's request / 4. It never contacts Kiro and never
// reads the token.
//
// The estimate is not taken from the translated request, as usage.input_tokens
// is, because buildCodeWhispererRequest has side effects: resolving the model
// can refresh the catalog, which reads the token and calls ListAvailableModels,
// and attachReasoning marks the reasoning it finds as recently used, which
// changes what the store evicts next.
func handleCountTokens(w http.ResponseWriter, r *http.Request, lg *logger.Logger) {
	fail := func(status int, message string) {
		lg.LogError("count_tokens: " + message)
		writeNonStreamError(w, lg, status, "invalid_request_error", message)
	}
	if r.Method != http.MethodPost {
		fail(http.StatusMethodNotAllowed, "Only POST requests are supported")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		fail(http.StatusBadRequest, fmt.Sprintf("Failed to read request body: %v", err))
		return
	}
	// Only the required fields are read, so a field this proxy does not
	// translate never fails a count.
	var req struct {
		Model    string            `json:"model"`
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		fail(http.StatusBadRequest, fmt.Sprintf("Failed to parse request body: %v", err))
		return
	}
	if req.Model == "" {
		fail(http.StatusBadRequest, "Missing required field: model")
		return
	}
	if len(req.Messages) == 0 {
		fail(http.StatusBadRequest, "Missing required field: messages")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]int{"input_tokens": estimatedInputTokens(len(body))}); err != nil {
		lg.LogError(fmt.Sprintf("count_tokens: response write failed: %v", err))
	}
}
