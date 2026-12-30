package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/sgeraldes/claude2kiro/internal/config"
)

// bearerRetriesPerIdentity bounds the resends after a rejected bearer. Every
// one counts (a switch, a refresh, an adoption of credentials another process
// wrote), so a file that keeps changing under the request cannot keep it going.
const bearerRetriesPerIdentity = 3

// recoverySender sends the recovery requests of one client request. It works on
// the variables of the handler that serves it, so what the first request
// already spent (the resend without reasoning, a refresh, an identity switch)
// is not spent again, and what a recovery request changes (token, identity,
// body) holds for the next one.
type recoverySender struct {
	cfg               *config.Config
	token             *TokenData
	ident             *identityRef
	cw                *CodeWhispererRequest
	body              *[]byte // cw, marshalled
	reasoningStripped *bool
	switches          *int
	maxSwitches       int
	refreshedFor      map[string]bool
	adopt             func(TokenData, identityRef) error // sets token and ident, and rebuilds body from cw
	logInfo, logError func(string)

	bearerRetries int
}

// prepare makes the request for req, on the same conversation, the next one to
// send. The store may hold reasoning again after a rejection (another request
// of the session put it back); it is left out, and kept in the store.
func (s *recoverySender) prepare(req AnthropicRequest) error {
	next := buildCodeWhispererRequest(req, *s.token)
	next.ConversationState.ConversationId = s.cw.ConversationState.ConversationId
	if *s.reasoningStripped {
		next.stripReasoning()
	}
	*s.cw = next
	return s.adopt(*s.token, *s.ident)
}

// send sends the current request. As on a first request, a rejected reasoning
// signature is resent once without reasoning, and a rejected bearer is resent
// with the current identity's token or a refreshed one. It returns the response
// when it is a 200 and a *kiroRejection when Kiro answered anything else.
func (s *recoverySender) send(ctx context.Context) (*http.Response, error) {
	return s.sendWith(ctx, proxyHttpClient.Do)
}

func (s *recoverySender) sendWith(ctx context.Context, do func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	for {
		resp, err := postRecoveryRequest(ctx, s.cfg, *s.token, *s.body, do)
		var rejection *kiroRejection
		if !errors.As(err, &rejection) {
			return resp, err
		}
		resend := false
		var rerr error
		switch {
		case rejection.status == http.StatusBadRequest && isThinkingSignatureInvalid(rejection.body):
			resend, rerr = s.dropReasoning()
		case rejection.status == http.StatusForbidden && isInvalidBearerToken(rejection.body):
			resend, rerr = s.renewBearer()
		}
		if rerr != nil {
			return nil, rerr
		}
		if !resend {
			return nil, err
		}
	}
}

// dropReasoning takes the reasoning out of the request and forgets it. It
// reports whether the request is worth resending.
func (s *recoverySender) dropReasoning() (bool, error) {
	if *s.reasoningStripped || s.cw.reasoning.turns == 0 {
		return false, nil
	}
	*s.reasoningStripped = true
	turns, size := s.cw.reasoning.turns, s.cw.reasoning.bytes
	reasoningStore.Evict(s.cw.stripReasoning()...)
	s.logInfo(fmt.Sprintf("THINKING_SIGNATURE_INVALID on a recovery request convId=%s — resending once without the reasoning of %d turns (%d bytes); those turns are forgotten",
		shortID(s.cw.ConversationState.ConversationId), turns, size))
	return true, s.adopt(*s.token, *s.ident)
}

// renewBearer replaces a rejected bearer. It reports whether there is another
// one to resend with; when there is none, the error stays retryable and the
// client's resend gets the answer of a first request.
func (s *recoverySender) renewBearer() (bool, error) {
	if s.bearerRetries >= s.maxSwitches*bearerRetriesPerIdentity {
		return false, nil
	}
	s.bearerRetries++
	conv, from := shortID(s.cw.ConversationState.ConversationId), s.ident.label()
	tok, id, moved, err := recoverFromInvalidBearer(*s.ident, *s.token, s.refreshedFor, *s.switches < s.maxSwitches)
	if err != nil {
		s.logError(fmt.Sprintf("Token refresh on the 403 of a recovery request failed convId=%s: %v", conv, err))
		return false, nil
	}
	if moved {
		*s.switches++
		s.logInfo(fmt.Sprintf("Bearer of identity %s rejected on a recovery request convId=%s — resending with identity %s", from, conv, id.label()))
	} else {
		s.logInfo(fmt.Sprintf("Token renewed after the 403 of a recovery request convId=%s — resending", conv))
	}
	return true, s.adopt(tok, id)
}
