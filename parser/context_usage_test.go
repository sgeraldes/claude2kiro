package parser

import "testing"

func TestContextUsageIsTheLastPercentageSent(t *testing.T) {
	payloads := []string{`{"content":"Hi"}`, `{"contextUsagePercentage":3.5}`, contextFrame, meteringFrame}

	tr := NewStreamTranslator()
	translateAll(t, tr, payloads...)
	if pct, ok := tr.ContextUsage(); !ok || pct != 12.9 {
		t.Errorf("StreamTranslator.ContextUsage() = %v, %v, want 12.9, true", pct, ok)
	}

	_, summary := ParseEventsWithSummary(frames(payloads...))
	if !summary.HasContextUsage || summary.ContextUsagePercentage != 12.9 {
		t.Errorf("summary = %v, %v, want 12.9, true", summary.ContextUsagePercentage, summary.HasContextUsage)
	}
}

// A percentage that is not a number is ignored: the frame's text still reaches
// the client and an earlier percentage stands.
func TestContextUsageOfAnotherTypeIsIgnored(t *testing.T) {
	for _, bad := range []string{`"12"`, `{"value":12}`, `[12]`, `true`, `null`, `1e999`} {
		payloads := []string{contextFrame, `{"content":"Hi","contextUsagePercentage":` + bad + `}`}

		tr := NewStreamTranslator()
		events := translateAll(t, tr, payloads...)
		if got := textOf(events); got != "Hi" {
			t.Errorf("%s: stream text = %q, want Hi", bad, got)
		}
		if pct, ok := tr.ContextUsage(); !ok || pct != 12.9 {
			t.Errorf("%s: ContextUsage() = %v, %v, want 12.9, true", bad, pct, ok)
		}

		events, summary := ParseEventsWithSummary(frames(payloads...))
		if got := textOf(events); got != "Hi" {
			t.Errorf("%s: whole-response text = %q, want Hi", bad, got)
		}
		if !summary.HasContextUsage || summary.ContextUsagePercentage != 12.9 {
			t.Errorf("%s: summary = %v, %v, want 12.9, true", bad, summary.ContextUsagePercentage, summary.HasContextUsage)
		}
	}
}

// textOf joins the text deltas of events.
func textOf(events []SSEEvent) string {
	var text string
	for _, e := range events {
		data, _ := e.Data.(map[string]any)
		delta, _ := data["delta"].(map[string]any)
		s, _ := delta["text"].(string)
		text += s
	}
	return text
}

func TestContextUsageAbsent(t *testing.T) {
	tr := NewStreamTranslator()
	translateAll(t, tr, `{"content":"Hi"}`)
	if pct, ok := tr.ContextUsage(); ok || pct != 0 {
		t.Errorf("ContextUsage() = %v, %v, want 0, false", pct, ok)
	}

	if _, summary := ParseEventsWithSummary(frames(`{"content":"Hi"}`)); summary.HasContextUsage {
		t.Errorf("HasContextUsage = true without a context frame")
	}
}
