package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"wiki-engine/internal/llm"
)

// failGradeLLM makes cards but always fails grading.
type failGradeLLM struct{ gradeCalls int }

func (f *failGradeLLM) Model() string { return "fail" }
func (f *failGradeLLM) Ask(_ context.Context, req llm.Request) (string, error) {
	if strings.Contains(req.System, "You write recall questions") {
		return `[{"page":"Alpha","question":"Alpha la gi?","answer":"mot concept"}]`, nil
	}
	f.gradeCalls++
	return "", errors.New("LLM HTTP 500")
}

// A failed grading call must stay on screen with a retry key, and retrying must
// not walk the card index past the end of the session.
func TestReviewGradeFailureIsRecoverable(t *testing.T) {
	m := setupTestModel(t)
	stub := &failGradeLLM{}
	m.engine.LLM = stub
	m.width, m.height = 120, 40

	drainCmd(t, m, pressKey(m, "5"), 10)
	drainCmd(t, m, pressKey(m, "s"), 30)
	if m.review.phase != reviewAnswering {
		t.Fatalf("phase = %v, want reviewAnswering", m.review.phase)
	}
	for _, r := range "abc" {
		pressKey(m, string(r))
	}
	drainCmd(t, m, pressKey(m, "enter"), 30)

	if stub.gradeCalls != 1 {
		t.Fatalf("grade calls = %d, want 1", stub.gradeCalls)
	}
	if m.review.lastErr == "" {
		t.Error("the grading failure was not kept for display")
	}
	view := m.View()
	if !strings.Contains(view, "HTTP 500") || !strings.Contains(view, "chấm điểm lại") {
		t.Errorf("failure and retry key are not on screen:\n%s", view)
	}

	// Enter retries. The answers and the card index must survive it.
	card := m.review.card
	drainCmd(t, m, pressKey(m, "enter"), 30)
	if stub.gradeCalls != 2 {
		t.Errorf("Enter did not retry grading (calls = %d)", stub.gradeCalls)
	}
	if m.review.card != card {
		t.Errorf("card index drifted to %d on retry, want %d", m.review.card, card)
	}
	if m.review.answers[0] != "abc" {
		t.Errorf("answers[0] = %q, want it preserved across the retry", m.review.answers[0])
	}
}
