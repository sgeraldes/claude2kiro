package diagnostics

import (
	"fmt"
	"strconv"
	"strings"
)

// The Kiro backend answers an IdC identity that has no subscription with
// messages that do not name the cause ("Invalid profileArn.", "Invalid token").
// This file is the one place that turns those answers, and the outcomes of
// profile discovery, into text that says what happened and what to do. Doctor,
// the menu credits line and the login all use it.

// loginFix is the action every no-profile message ends with. It says which
// command goes with which cause, so one message never gives two instructions
// for the same case.
const loginFix = "If the subscription is missing, ask an admin to assign it: once it is assigned, `claude2kiro refresh` is enough. If you signed in with another account, sign out of the portal in the browser and run `claude2kiro logout && claude2kiro login`."

// NoSavedProfileHint is what doctor adds to an IdC token that has no profile
// ARN saved.
const NoSavedProfileHint = "no Kiro profile is saved for this IdC identity: it has no Kiro subscription or discovery failed; once the subscription is assigned `claude2kiro refresh` retries the discovery, and if you signed in with another account run `claude2kiro logout && claude2kiro login`"

// rawAnswerLimit bounds the part of a Kiro response body quoted in a message.
const rawAnswerLimit = 200

// KiroContext is what is known about the token a Kiro request was made with.
type KiroContext struct {
	AuthMethod string
	ProfileArn string
	// TokenValid is true when the access token had not expired at request
	// time. A 403 "Invalid token" from an expired token means the token is
	// expired, not that the identity has no profile.
	TokenValid bool
}

// TranslateKiroError describes a non-200 answer from Kiro. The known IdC
// identity failures get an explanation followed by the raw answer, kept at the
// end for diagnosis. Any other answer is returned as "status N: body", the
// form used before.
func TranslateKiroError(ctx KiroContext, status int, body string) string {
	raw := fmt.Sprintf("status %d: %s", status, body)
	lower := strings.ToLower(body)
	idc := ctx.AuthMethod == "IdC"
	switch {
	case idc && ctx.ProfileArn == "" && status == 400 && strings.Contains(lower, "invalid profilearn"):
		return "This token has no Kiro profile: the identity has no Kiro subscription, or its profile could not be discovered. " +
			loginFix + " (Kiro answered: " + raw + ")"
	case idc && ctx.ProfileArn != "" && ctx.TokenValid && status == 403 && strings.Contains(lower, "invalid token"):
		// The profile ARN is deliberately not named: it holds the AWS account
		// id, and these messages reach logs, the credits endpoint and bug
		// reports. `claude2kiro status` shows what is saved.
		return "This identity has no access to the saved Kiro profile: the Kiro subscription is missing or you signed in with another account. " +
			loginFix + " (Kiro answered: " + raw + ")"
	}
	return raw
}

// NoProfileNotice is printed when ListAvailableProfiles answered with an empty
// list for a valid access token. startUrl may be empty.
func NoProfileNotice(startUrl string) string {
	who := "The identity you signed in with"
	if startUrl != "" {
		who += " at " + startUrl
	}
	return who + " has no Kiro profile assigned. The token was saved. " + loginFix
}

// AmbiguousProfilesNotice is printed when several profiles are available and
// none can be picked safely.
func AmbiguousProfilesNotice(names []string) string {
	return "Several Kiro profiles are available (" + strings.Join(names, ", ") +
		") and none could be chosen safely, so no profile was saved. Requests will not carry a profile until one is selected."
}

// UnverifiedProfilesNotice is printed when the profile list came back empty
// but the access token may have been expired: Kiro answers 200 with an empty
// list in that case, so the list says nothing about the identity.
func UnverifiedProfilesNotice() string {
	return "Kiro listed no profiles, but the access token had expired, and Kiro answers an expired token with an empty list. Nothing is known about the identity yet. Run `claude2kiro refresh` and try again."
}

// DiscoveryRetryTail follows DiscoveryFailedNotice where the discovery runs
// while a token is being issued or renewed. Doctor only reports, so it leaves
// it out.
const DiscoveryRetryTail = " No profile was saved. It is tried again the next time the token is read."

// DiscoveryFailedNotice is printed when ListAvailableProfiles did not answer
// with a list: status and body for an HTTP error (status != 0), err for a
// failure before an answer arrived.
func DiscoveryFailedNotice(status int, body string, err error) string {
	cause := ""
	if status != 0 {
		if len(body) > rawAnswerLimit {
			body = body[:rawAnswerLimit] + "..."
		}
		cause = "status " + strconv.Itoa(status) + ": " + body
	} else if err != nil {
		cause = err.Error()
	}
	return "Kiro profile discovery failed (" + cause + ")."
}
