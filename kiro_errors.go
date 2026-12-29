package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"
)

// clientError is an error as the client gets it: the HTTP status, and the type
// and message of the Anthropic envelope.
type clientError struct {
	status  int
	errType string
	message string
	hint    string // advice for a person, for the log only
}

func (e clientError) envelope() map[string]any {
	return map[string]any{
		"type":  "error",
		"error": map[string]any{"type": e.errType, "message": e.message},
	}
}

// nonRetryableError is a 400 invalid_request_error, which the client shows to
// the user. sendErrorEvent uses overloaded_error, which the Anthropic SDK
// auto-retries: correct for transient failures, wrong for permanent ones like
// an unavailable model.
func nonRetryableError(message string) clientError {
	return clientError{status: http.StatusBadRequest, errType: "invalid_request_error", message: message}
}

// rejectedRequest is what the messages say about the request Kiro rejected.
type rejectedRequest struct {
	model      string // as the client named it
	kiroModel  string // as it was sent
	bytes      int    // size of the body Kiro rejected
	inputLimit int    // the model's input limit, 0 when unknown
	quotaErr   error  // why no other identity took over, for a 402
}

// rejected describes sent, a request for the client's model whose body took
// size bytes.
func rejected(model string, sent *CodeWhispererRequest, size, inputLimit int, quotaErr error) rejectedRequest {
	return rejectedRequest{
		model:      model,
		kiroModel:  sent.ConversationState.CurrentMessage.UserInputMessage.ModelId,
		bytes:      size,
		inputLimit: inputLimit,
		quotaErr:   quotaErr,
	}
}

// classifyKiroError turns a rejection that resending cannot fix into the error
// the client gets, the same with and without streaming. It returns false for
// anything else: transient failures, a rejected bearer token and answers it
// does not know, which each path handles on its own.
//
// Any 403 with a JSON object is Kiro's own refusal, whatever name it carries,
// and the client would resend it without end. One without it can come from
// anything on the way (a firewall, a corporate proxy), so it stays transient.
func classifyKiroError(status int, body []byte, req rejectedRequest) (clientError, bool) {
	detail := clientDetail(body)
	switch {
	case isMonthlyQuotaExceeded(status, body):
		reason := detail
		if named := structuredReason(body); named != "" {
			reason = cutDetail(named)
		}
		return nonRetryableError(quotaExhaustedMessage(reason, req.quotaErr)), true
	case status == http.StatusBadRequest && isContextLengthExceeded(body):
		// In the words the client acts on; the advice goes to the log.
		e := nonRetryableError(contextTooLongMessage(req.bytes, req.inputLimit))
		e.hint = contextTooLongHint
		return e, true
	case status == http.StatusBadRequest && isThinkingSignatureInvalid(body):
		// The callers resend once without reasoning before they get here.
		// Before the invalid body, whose exception type it can also carry.
		return nonRetryableError("Kiro rejected a reasoning signature: " + detail), true
	case status == http.StatusBadRequest && isRequestBodyInvalid(body):
		return nonRetryableError("Kiro rejected the request body as invalid: " + detail), true
	case status == http.StatusBadRequest && isInvalidModelID(body):
		// Backstop for when the pre-flight check couldn't run because the
		// catalog was cold.
		return nonRetryableError(modelUnavailableMessage(req.model, req.kiroModel)), true
	case status == http.StatusForbidden && isJSONObject(body) && !isInvalidBearerToken(body):
		if !isAccessDenied(body) {
			return nonRetryableError(fmt.Sprintf("Kiro refused the request for model %q (resolved to %q): %s",
				req.model, req.kiroModel, detail)), true
		}
		// Most commonly a model this Kiro account or plan does not expose.
		return nonRetryableError(fmt.Sprintf(
			"Kiro rejected model %q (resolved to %q): %s — this usually means the model is not available on your Kiro account/plan. Run 'claude2kiro models' to see your account's model list, then switch with /model <id>.",
			req.model, req.kiroModel, detail)), true
	}
	return clientError{}, false
}

// isAccessDenied reports whether a 403 body names an access denial in its type
// or reason, as Kiro does with AccessDeniedException. A 403 without that name
// says nothing about the account's models.
func isAccessDenied(body []byte) bool {
	var parsed struct {
		Reason    string `json:"reason"`
		ErrorType string `json:"__type"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return false
	}
	for _, name := range []string{parsed.ErrorType, parsed.Reason} {
		// The type can be qualified: "namespace#AccessDeniedException".
		name = name[strings.LastIndex(name, "#")+1:]
		if strings.EqualFold(strings.TrimSpace(name), "AccessDeniedException") {
			return true
		}
	}
	return false
}

// isJSONObject reports whether body is one JSON object, as every error of Kiro
// is.
func isJSONObject(body []byte) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(body, &object) == nil && object != nil // null leaves it nil
}

// clientDetailLimit bounds, in bytes, what a client message quotes of Kiro's
// answer.
const clientDetailLimit = 500

// clientDetail is what a client message quotes of Kiro's answer. An answer that
// is not a JSON object is not quoted: it can be the page of a firewall or a
// proxy, with internal names in it. The callers log the whole answer.
func clientDetail(body []byte) string {
	detail := strings.TrimSpace(string(body))
	switch {
	case detail == "":
		return "Kiro gave no detail"
	case !isJSONObject(body):
		return "Kiro's answer was not a JSON object (the proxy's log has it)"
	}
	return cutDetail(detail)
}

// cutDetail cuts s to clientDetailLimit and says so.
func cutDetail(s string) string {
	if short := cutBytes(s, clientDetailLimit); short != s {
		return short + "… (cut; the proxy's log has it all)"
	}
	return s
}

// cutBytes returns the first limit bytes of s, or fewer to end on a rune
// boundary.
func cutBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
