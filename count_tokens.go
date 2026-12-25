package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/tui/logger"
)

const countTokensPath = "/v1/messages/count_tokens"

// maxRequestBytes bounds the body of a request, so one client cannot exhaust
// the proxy's memory. Legitimate requests with images reach tens of MB; 256 MB
// leaves them ample room. A variable so tests can use a small limit.
var maxRequestBytes int64 = 256 << 20

// readRequestBody reads a request's body up to maxRequestBytes. Past the limit
// the error satisfies isTooLarge.
func readRequestBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	return io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
}

func isTooLarge(err error) bool {
	var tooLarge *http.MaxBytesError
	return errors.As(err, &tooLarge)
}

func tooLargeMessage() string {
	return fmt.Sprintf("Request exceeds the maximum size of %d bytes", maxRequestBytes)
}

// handleCountTokens answers POST /v1/messages/count_tokens with an estimate:
// the bytes of the client's request / 4, without the deferred tools Kiro would
// not receive. It never contacts Kiro and never reads the token. In Anthropic
// direct mode it forwards the request instead, as /v1/messages does.
//
// The estimate is not taken from the translated request, as usage.input_tokens
// is, because buildCodeWhispererRequest has side effects: resolving the model
// can refresh the catalog, which reads the token and calls ListAvailableModels,
// and attachReasoning marks the reasoning it finds as recently used, which
// changes what the store evicts next.
func handleCountTokens(w http.ResponseWriter, r *http.Request, lg *logger.Logger) {
	start := time.Now()
	logError := func(message string) {
		if lg != nil {
			lg.LogError("count_tokens: " + message)
		}
	}
	fail := func(status int, errType, message string) {
		logError(message)
		writeNonStreamError(w, lg, status, errType, message)
	}

	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodOptions {
		answerPreflight(w, r, "POST, OPTIONS")
		return
	}
	if r.Method != http.MethodPost {
		fail(http.StatusMethodNotAllowed, "invalid_request_error", "Only POST requests are supported")
		return
	}
	body, err := readRequestBody(w, r)
	if isTooLarge(err) {
		fail(http.StatusRequestEntityTooLarge, "request_too_large", tooLargeMessage())
		return
	}
	if err != nil {
		fail(http.StatusBadRequest, "invalid_request_error", fmt.Sprintf("Failed to read request body: %v", err))
		return
	}
	// Only the fields the count needs are read, so a field this proxy does not
	// translate never fails a count.
	var req struct {
		Model    string                    `json:"model"`
		Messages []AnthropicRequestMessage `json:"messages"`
		Tools    []json.RawMessage         `json:"tools"`
		Metadata map[string]any            `json:"metadata"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		fail(http.StatusBadRequest, "invalid_request_error", fmt.Sprintf("Failed to parse request body: %v", err))
		return
	}

	logResponse := func(int, string) {}
	if lg != nil {
		sessionID, fullUUID := extractSessionID(req.Metadata)
		logged := lg.LogRequest(req.Model, r.Method, r.URL.Path, string(body), sessionID, fullUUID, 0, time.Since(start))
		logResponse = func(status int, answer string) {
			lg.LogResponse(status, r.URL.Path, time.Since(start), answer, sessionID, fullUUID, logged.RequestID, logged.SeqNum)
		}
	}
	reject := func(status int, errType, message string) {
		fail(status, errType, message)
		logResponse(status, message)
	}

	if req.Model == "" {
		reject(http.StatusBadRequest, "invalid_request_error", "Missing required field: model")
		return
	}
	if len(req.Messages) == 0 {
		reject(http.StatusBadRequest, "invalid_request_error", "Missing required field: messages")
		return
	}

	cfg := config.Get()
	if cfg.Advanced.AnthropicDirect {
		resp, err := forwardToAnthropic(r, countTokensPath, body)
		if err != nil {
			reject(http.StatusBadGateway, "api_error", fmt.Sprintf("Anthropic forward failed: %v", err))
			return
		}
		defer resp.Body.Close()
		answer, err := relayAnthropicResponse(w, resp)
		if err != nil {
			reject(http.StatusBadGateway, "api_error", err.Error())
			return
		}
		logResponse(resp.StatusCode, answer)
		return
	}

	// The turns of a recovered exchange are sent to Kiro too, and so is a tool
	// called only in them. The lookup only reads the store: it neither drops
	// nor reorders entries.
	full, _ := withRecoveredTurns(AnthropicRequest{Messages: req.Messages, Metadata: req.Metadata})
	size := len(body) + addedMessageBytes(req.Messages, full.Messages)
	if cfg.Advanced.ToolSearch {
		size -= deferredToolBytes(req.Tools, full.Messages)
	}
	answer, err := json.Marshal(map[string]int{"input_tokens": estimatedInputTokens(size)})
	if err != nil {
		reject(http.StatusInternalServerError, "api_error", fmt.Sprintf("Failed to encode the count: %v", err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(answer); err != nil {
		logError(fmt.Sprintf("response write failed: %v", err))
	}
	logResponse(http.StatusOK, string(answer))
}

// addedMessageBytes is how many bytes the recovered turns add to the client's
// messages: 0 when none were put back or a list cannot be encoded.
func addedMessageBytes(sent, full []AnthropicRequestMessage) int {
	if len(full) == len(sent) {
		return 0
	}
	before, err := json.Marshal(sent)
	if err != nil {
		return 0
	}
	after, err := json.Marshal(full)
	if err != nil {
		return 0
	}
	return max(len(after)-len(before), 0)
}

// relayAnthropicResponse gives the client a whole Anthropic response as it
// came, still compressed if it was, and returns its body readable for the log.
// It returns an error only when nothing has been written to the client.
func relayAnthropicResponse(w http.ResponseWriter, resp *http.Response) (string, error) {
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read the Anthropic response: %w", err)
	}
	encoding := resp.Header.Get("Content-Encoding")
	maps.Copy(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, writeErr := w.Write(raw)

	resp.Body = io.NopCloser(bytes.NewReader(raw))
	readable, err := decompressResponse(resp)
	text := string(readable)
	if err != nil {
		text = fmt.Sprintf("[%d bytes of %s: %v]", len(raw), encoding, err)
	}
	if writeErr != nil {
		text = fmt.Sprintf("[not delivered: %v] %s", writeErr, text)
	}
	return text, nil
}
