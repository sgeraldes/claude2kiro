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
