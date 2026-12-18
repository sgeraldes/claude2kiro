package menu

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
)

const longNoProfileError = "This token has no Kiro profile: the identity has no Kiro subscription, or its profile could not be discovered. " +
	"If the subscription is missing, ask an admin to assign it: once it is assigned, `claude2kiro refresh` is enough. " +
	"If you signed in with another account, sign out of the portal in the browser and run `claude2kiro logout && claude2kiro login`. " +
	`(Kiro answered: status 400: {"message":"Invalid profileArn.","reason":"` + "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" + `"})`

func menuWithCreditsError(width int, err error) Model {
	m := New(width, 40)
	m.tokenInfo = TokenInfo{Present: true, AuthMethod: "IdC", Provider: "Enterprise"}
	m.credits = CreditsInfo{Error: err, LastUpdated: time.Now()}
	return m
}

// The translated Kiro messages are several hundred characters. In the status
// panel they must stay on one line that fits, with the panel border intact,
// and the full text must stay available.
func TestCreditsErrorFitsThePanelAndKeepsTheFullTextAvailable(t *testing.T) {
	for _, width := range []int{60, 80, 120} {
		m := menuWithCreditsError(width, errors.New(longNoProfileError))
		view := m.View()

		found := false
		for _, line := range strings.Split(view, "\n") {
			if w := lipgloss.Width(line); w > width {
				t.Errorf("width %d: a line is %d columns wide: %q", width, w, line)
			}
			if strings.Contains(line, "Credits:") {
				found = true
				want := "no Kiro profile: run `claude2kiro doctor`"
				if width < 80 {
					want = "no Kiro profile" // cut to the width, ending in an ellipsis
				}
				if !strings.Contains(line, want) {
					t.Errorf("width %d: credits line lacks %q: %q", width, want, line)
				}
				// Panel border: the line is closed by the panel's right border
				// and then the outer box's.
				if strings.Count(line, "│") < 3 {
					t.Errorf("width %d: the credits line lost a border: %q", width, line)
				}
			}
		}
		if !found {
			t.Fatalf("width %d: no credits line:\n%s", width, view)
		}
		if strings.Contains(view, "Kiro answered") {
			t.Errorf("width %d: the raw answer is in the panel:\n%s", width, view)
		}
		if got := m.CreditsErrorDetail(); got != longNoProfileError {
			t.Errorf("width %d: the full text is not available: %q", width, got)
		}
	}
}

func TestCreditsErrorSummaryTruncatesOtherErrorsToTheWidth(t *testing.T) {
	err := errors.New("status 500: " + strings.Repeat("y", 300))
	got := creditsErrorSummary(err, 40)
	if lipgloss.Width(got) > 40 || !strings.HasSuffix(got, "…") || !strings.HasPrefix(got, "status 500: ") {
		t.Errorf("summary = %q (%d columns)", got, lipgloss.Width(got))
	}
	if got := creditsErrorSummary(errors.New("short"), 40); got != "short" {
		t.Errorf("a short error is kept as is: %q", got)
	}
	if got := creditsErrorSummary(errors.New("line one\nline two"), 40); strings.Contains(got, "\n") {
		t.Errorf("summary spans lines: %q", got)
	}
	noAccess := errors.New("This identity has no access to the saved Kiro profile: the Kiro subscription is missing or you signed in with another account. Fix.")
	if got := creditsErrorSummary(noAccess, 80); got != "no access to the saved Kiro profile: run `claude2kiro doctor`" {
		t.Errorf("no-access summary = %q", got)
	}
}
