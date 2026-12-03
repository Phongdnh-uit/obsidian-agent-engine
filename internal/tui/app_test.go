package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"wiki-engine/internal/config"
	"wiki-engine/internal/llm"
	"wiki-engine/internal/parser"
	"wiki-engine/internal/wiki"
)

type stubLLM struct{}

func (s *stubLLM) Model() string { return "stub-model" }
func (s *stubLLM) Ask(_ context.Context, req llm.Request) (string, error) {
	if strings.Contains(req.Prompt, "Pick the") {
		return "Alpha\nBeta\n", nil
	}
	ans := "Alpha links to [[Beta]]."
	if req.OnToken != nil {
		req.OnToken(ans)
	}
	return ans, nil
}

func setupTestModel(t *testing.T) *Model {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))
	wikiDir := filepath.Join(tmp, "20-wiki")
	rawDir := filepath.Join(tmp, "10-raw", "notes")

	if err := parser.WritePage(
		filepath.Join(rawDir, "source.md"),
		parser.NewMeta(parser.Field{Key: "title", Value: "Source Note"}),
		"# Source Note\nraw content",
	); err != nil {
		t.Fatal(err)
	}
	if err := parser.WritePage(
		filepath.Join(wikiDir, "concepts", "alpha.md"),
		parser.NewMeta(
			parser.Field{Key: "type", Value: "concept"},
			parser.Field{Key: "title", Value: "Alpha"},
			parser.Field{Key: "sources", Value: []string{"10-raw/notes/source.md"}},
		),
		"# Alpha\nSee [[Beta]] and [[Missing Page]].",
	); err != nil {
		t.Fatal(err)
	}
	if err := parser.WritePage(
		filepath.Join(wikiDir, "concepts", "beta.md"),
		parser.NewMeta(
			parser.Field{Key: "type", Value: "concept"},
			parser.Field{Key: "title", Value: "Beta"},
			parser.Field{Key: "sources", Value: []string{"10-raw/notes/source.md"}},
		),
		"# Beta\nStandalone target.",
	); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{
		VaultDir:    tmp,
		Model:       "stub-model",
		MaxChars:    6000,
		Timeout:     5 * time.Second,
		Concurrency: 1,
	}
	eng := wiki.New(cfg, &stubLLM{})
	if _, err := eng.Reindex(true); err != nil {
		t.Fatal(err)
	}

	m := NewModel(eng)
	m.width = 120
	m.height = 36
	return m
}

func pressKey(m *Model, s string) tea.Cmd {
	var msg tea.KeyMsg
	switch s {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		msg = tea.KeyMsg{Type: tea.KeyTab}
	case "ctrl+s":
		msg = tea.KeyMsg{Type: tea.KeyCtrlS}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
	_, cmd := m.Update(msg)
	return cmd
}

func TestVaultTreeFuzzyFilterAndJump(t *testing.T) {
	m := setupTestModel(t)

	m.browse.tree.SetFilter("alp")
	vis := m.browse.tree.Visible()
	if len(vis) != 1 || vis[0].Title != "Alpha" {
		t.Fatalf("expected fuzzy filter to match Alpha, got %+v", vis)
	}

	if !m.browse.tree.SelectRelPath("20-wiki/concepts/beta.md") {
		t.Fatalf("expected SelectRelPath to find beta.md")
	}
	if sel := m.browse.tree.Selected(); sel == nil || sel.Title != "Beta" {
		t.Fatalf("expected Beta selected, got %+v", sel)
	}
}

func TestTabsLintJumpAndLinks(t *testing.T) {
	m := setupTestModel(t)

	// Switch to Tab 3 (Lint): Alpha is orphan and has broken link [[Missing Page]].
	pressKey(m, "3")
	if m.tab != tabLint {
		t.Fatalf("expected tabLint, got %v", m.tab)
	}
	if len(m.lint.report.Orphans) != 1 || len(m.lint.report.Broken) != 1 {
		t.Fatalf("unexpected lint report: %+v", m.lint.report)
	}

	// Filter broken links only and press Enter -> jumps to Alpha in Tab 1.
	pressKey(m, "b")
	if len(m.lint.visible()) != 1 {
		t.Fatalf("expected 1 broken link, got %d", len(m.lint.visible()))
	}
	pressKey(m, "enter")
	if m.tab != tabBrowse || m.browse.currentRel != "20-wiki/concepts/alpha.md" {
		t.Fatalf("expected jump to alpha.md in Browse, got tab=%v rel=%q", m.tab, m.browse.currentRel)
	}

	// Open Links panel (o) and jump to [[Beta]].
	pressKey(m, "o")
	if !m.browse.showLinks || m.browse.focus != focusLinks {
		t.Fatalf("expected links panel open and focused")
	}
	pressKey(m, "enter")
	if m.browse.currentRel != "20-wiki/concepts/beta.md" {
		t.Fatalf("expected jump to beta.md via wikilink, got %q", m.browse.currentRel)
	}
}

func TestHelpLogDrawerAndDeleteConfirm(t *testing.T) {
	m := setupTestModel(t)

	pressKey(m, "L")
	if !m.showLogs {
		t.Fatalf("expected log drawer open")
	}
	pressKey(m, "L")
	if m.showLogs {
		t.Fatalf("expected log drawer closed")
	}

	pressKey(m, "?")
	if !m.showHelp {
		t.Fatalf("expected help modal open")
	}
	pressKey(m, "esc")
	if m.showHelp {
		t.Fatalf("expected help modal closed")
	}

	// Select source.md and press d -> confirm modal should appear.
	m.browse.tree.SelectRelPath("10-raw/notes/source.md")
	m.browse.focus = focusTree
	pressKey(m, "d")
	if m.confirm == nil {
		t.Fatalf("expected confirm modal for delete")
	}
	pressKey(m, "n")
	if m.confirm != nil {
		t.Fatalf("expected confirm modal dismissed on 'n'")
	}

	// Smoke-test View() renders without panic across all tabs.
	for _, k := range []string{"1", "2", "3", "4"} {
		pressKey(m, k)
		if out := m.View(); out == "" {
			t.Fatalf("empty view on tab %s", k)
		}
	}
}

func TestYankAndMarkdownRender(t *testing.T) {
	m := setupTestModel(t)
	var yanked string
	m.yankFn = func(s string) error {
		yanked = s
		return nil
	}

	// Render markdown produces formatted output (non-empty, strips raw # heading markers).
	rendered := renderMarkdown("# Heading\n\n- **bold** item\n- `code`", 60)
	if !strings.Contains(rendered, "Heading") || !strings.Contains(rendered, "bold") {
		t.Fatalf("unexpected markdown render: %q", rendered)
	}

	// Chat tab: seed a completed entry, exit Insert mode with Esc, then yank answer (y) and transcript (Y).
	m.chat.entries = []chatEntry{
		{Question: "What is Alpha?", Answer: "## Answer\n\nAlpha uses **Beta**.", Pages: []string{"Alpha", "Beta"}},
	}
	m.chat.refreshHistory(true)
	pressKey(m, "2")
	pressKey(m, "esc") // exit Insert mode -> Normal mode
	pressKey(m, "y")
	if yanked != "## Answer\n\nAlpha uses **Beta**." {
		t.Fatalf("expected answer yanked, got %q", yanked)
	}
	pressKey(m, "Y")
	if !strings.Contains(yanked, "## Q: What is Alpha?") || !strings.Contains(yanked, "Sources: Alpha, Beta") {
		t.Fatalf("expected full transcript yanked, got %q", yanked)
	}

	// Switch to Pages Used column and yank [[Alpha]].
	pressKey(m, "l")
	pressKey(m, "y")
	if yanked != "[[Alpha]]" {
		t.Fatalf("expected [[Alpha]] yanked, got %q", yanked)
	}

	// Help opens via ? in Normal mode and scrolls cleanly.
	pressKey(m, "?")
	if !m.showHelp {
		t.Fatalf("expected help modal open")
	}
	pressKey(m, "j")
	if out := m.View(); !strings.Contains(out, "Hướng dẫn phím tắt") {
		t.Fatalf("expected help modal view")
	}
	pressKey(m, "?")
	if m.showHelp {
		t.Fatalf("expected help modal closed")
	}
}

func TestSettingsTabProfilesAndHotReload(t *testing.T) {
	m := setupTestModel(t)

	// Switch to Tab 4 (Settings).
	pressKey(m, "4")
	if m.tab != tabSettings {
		t.Fatalf("expected tabSettings, got %v", m.tab)
	}

	// Add a new profile "cloud" using OpenAI preset (tab once from ollama -> openai).
	pressKey(m, "a")
	if !m.settings.adding {
		t.Fatalf("expected adding mode active")
	}
	for _, r := range "cloud" {
		pressKey(m, string(r))
	}
	pressKey(m, "tab")
	pressKey(m, "enter")
	if m.settings.adding {
		t.Fatalf("expected adding mode finished, notice=%q", m.notice)
	}
	if _, ok := m.settings.settings.Profiles["cloud"]; !ok {
		t.Fatalf("expected profile 'cloud' added")
	}

	// Activate "cloud" (already selected after add) -> hot-reloads engine.
	pressKey(m, "enter")
	if m.settings.settings.ActiveProfile != "cloud" {
		t.Fatalf("expected active profile 'cloud', got %q", m.settings.settings.ActiveProfile)
	}
	if m.engine.Config.Model != "gpt-4o-mini" || m.engine.LLM.Model() != "gpt-4o-mini" {
		t.Fatalf("expected hot-reloaded model gpt-4o-mini, got cfg=%q llm=%q", m.engine.Config.Model, m.engine.LLM.Model())
	}

	// Switch to Form pane, move to Model field (index 1), edit to custom model, save with ctrl+s.
	pressKey(m, "l")
	pressKey(m, "j")
	pressKey(m, "i")
	m.settings.input.SetValue("gpt-4.1-mini")
	pressKey(m, "ctrl+s")

	if m.engine.Config.Model != "gpt-4.1-mini" || m.engine.LLM.Model() != "gpt-4.1-mini" {
		t.Fatalf("expected saved & hot-reloaded model gpt-4.1-mini, got cfg=%q llm=%q", m.engine.Config.Model, m.engine.LLM.Model())
	}

	// Verify persisted to settings.json.
	saved, exists, err := config.LoadSettings()
	if err != nil || !exists {
		t.Fatalf("LoadSettings failed: exists=%v err=%v", exists, err)
	}
	if saved.ActiveProfile != "cloud" || saved.Active().Model != "gpt-4.1-mini" {
		t.Fatalf("unexpected persisted settings: %+v", saved)
	}
}

// drainCmd runs a tea.Cmd and feeds every resulting message back into the
// model, following batches, so a background job's messages are applied the way
// the Bubble Tea runtime would apply them.
func drainCmd(t *testing.T, m *Model, cmd tea.Cmd, limit int) {
	t.Helper()
	for i := 0; cmd != nil && i < limit; i++ {
		msg := cmd()
		if msg == nil {
			return
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			cmd = nil
			for _, sub := range batch {
				drainCmd(t, m, sub, limit)
			}
			continue
		}
		_, cmd = m.Update(msg)
	}
}

// Tab 5 Review: the due list loads without the LLM, a session runs with one
// generation call and one grading call, and the schedule lands in 30-review/.
func TestReviewTabSessionAndGrading(t *testing.T) {
	m := setupTestModel(t)

	var makeCalls, gradeCalls int
	m.engine.LLM = &reviewStubLLM{make: &makeCalls, grade: &gradeCalls}

	// Switching to the tab scans the due list; both pages are new, so both due.
	drainCmd(t, m, pressKey(m, "5"), 10)
	if m.tab != tabReview {
		t.Fatalf("key 5 did not open the Review tab, got %v", m.tab)
	}
	if len(m.review.due) != 2 {
		t.Fatalf("due = %d pages, want 2", len(m.review.due))
	}
	if makeCalls != 0 || gradeCalls != 0 {
		t.Errorf("scanning the due list must not call the LLM (make=%d grade=%d)", makeCalls, gradeCalls)
	}
	if view := m.View(); !strings.Contains(view, "5 Review") {
		t.Error("header is missing the Review tab")
	}

	// s starts the session: one generation call for every page.
	drainCmd(t, m, pressKey(m, "s"), 20)
	if m.review.phase != reviewAnswering {
		t.Fatalf("phase = %v after starting, want reviewAnswering", m.review.phase)
	}
	if makeCalls != 1 {
		t.Errorf("card generation used %d calls, want 1", makeCalls)
	}
	if len(m.review.sess.Cards) != 3 {
		t.Fatalf("got %d cards, want 3", len(m.review.sess.Cards))
	}

	// ctrl+r reveals the reference answer without leaving answering mode.
	pressKey(m, "ctrl+r")
	if !m.review.showRef {
		t.Error("ctrl+r did not reveal the reference answer")
	}
	if !strings.Contains(m.View(), "Đáp án tham chiếu") {
		t.Error("revealed answer is not rendered")
	}
	pressKey(m, "ctrl+r")

	// Answer the first card, then end early with ctrl+s: the remaining cards
	// stay blank and must score 0.
	for _, r := range "dung roi" {
		pressKey(m, string(r))
	}
	if got := m.review.input.Value(); got != "dung roi" {
		t.Fatalf("typed answer = %q, want %q", got, "dung roi")
	}
	drainCmd(t, m, pressKey(m, "ctrl+s"), 20)

	if gradeCalls != 1 {
		t.Errorf("grading used %d calls, want 1", gradeCalls)
	}
	if m.review.phase != reviewResults {
		t.Fatalf("phase = %v after grading, want reviewResults", m.review.phase)
	}
	if m.review.answers[0] != "dung roi" {
		t.Errorf("answers[0] = %q, want the typed answer", m.review.answers[0])
	}
	for i := 1; i < len(m.review.answers); i++ {
		if m.review.answers[i] != "" {
			t.Errorf("answers[%d] = %q, want blank after ending early", i, m.review.answers[i])
		}
		if m.review.scores[i].Quality != 0 {
			t.Errorf("scores[%d] = %d, want 0 for a blank answer", i, m.review.scores[i].Quality)
		}
	}
	if len(m.review.updated) == 0 {
		t.Error("no page schedule was updated")
	}
	if view := m.View(); !strings.Contains(view, "Lịch ôn tiếp") {
		t.Error("results view is missing the next-review schedule")
	}

	// The schedule is persisted under 30-review/, not in the wiki.
	if _, err := os.Stat(m.engine.Config.ReviewStatePath()); err != nil {
		t.Errorf("state.json not written: %v", err)
	}
	entries, err := os.ReadDir(m.engine.Config.ReviewCardsDir())
	if err != nil || len(entries) == 0 {
		t.Errorf("session cards not written to 30-review/cards: %v", err)
	}
}

// ctrl+x must stay the global job-cancel key, so the Review tab may not claim
// it: this guards the fix for the key that silently did nothing.
func TestReviewTabCtrlXStaysGlobalCancel(t *testing.T) {
	m := setupTestModel(t)
	var makeCalls, gradeCalls int
	m.engine.LLM = &reviewStubLLM{make: &makeCalls, grade: &gradeCalls}

	drainCmd(t, m, pressKey(m, "5"), 10)
	drainCmd(t, m, pressKey(m, "s"), 20)
	if m.review.phase != reviewAnswering {
		t.Fatalf("phase = %v, want reviewAnswering", m.review.phase)
	}

	pressKey(m, "ctrl+x")
	if m.review.phase != reviewAnswering {
		t.Errorf("ctrl+x changed the review phase to %v; it belongs to job cancel", m.review.phase)
	}
	if gradeCalls != 0 {
		t.Errorf("ctrl+x triggered grading (%d calls); the session key is ctrl+s", gradeCalls)
	}

	// The advertised key must be the one that works.
	for _, hint := range []string{m.contextHint(), m.helpContent()} {
		if strings.Contains(hint, "ctrl+x: kết phiên") || strings.Contains(hint, "ctrl+x kết phiên") {
			t.Error("UI still advertises ctrl+x for ending a review session")
		}
	}
}

type reviewStubLLM struct {
	make  *int
	grade *int
}

func (s *reviewStubLLM) Model() string { return "stub-model" }

func (s *reviewStubLLM) Ask(_ context.Context, req llm.Request) (string, error) {
	switch {
	case strings.Contains(req.System, "You write recall questions"):
		*s.make++
		return `[{"page":"Alpha","question":"Alpha la gi?","answer":"mot concept"},
		         {"page":"Alpha","question":"Alpha tro toi dau?","answer":"Beta"},
		         {"page":"Beta","question":"Beta la gi?","answer":"target"}]`, nil
	case strings.Contains(req.System, "You grade a learner"):
		*s.grade++
		var out []string
		for i, block := range strings.Split(req.Prompt, "\n\n---\n\n") {
			q := 4
			if strings.Contains(block, "learner answer: \n") || strings.HasSuffix(block, "learner answer:") {
				q = 0
			}
			out = append(out, fmt.Sprintf(`{"index":%d,"quality":%d,"missing":""}`, i, q))
		}
		return "[" + strings.Join(out, ",") + "]", nil
	}
	return "", nil
}

// Results view: 1-4 override the model's score instead of switching tabs, and
// the schedule is recomputed from the session baseline rather than advanced.
func TestReviewTabScoreOverrideAndOpenPage(t *testing.T) {
	m := setupTestModel(t)
	var makeCalls, gradeCalls int
	m.engine.LLM = &reviewStubLLM{make: &makeCalls, grade: &gradeCalls}

	drainCmd(t, m, pressKey(m, "5"), 10)
	drainCmd(t, m, pressKey(m, "s"), 20)
	for range m.review.sess.Cards {
		for _, r := range "tra loi" {
			pressKey(m, string(r))
		}
		drainCmd(t, m, pressKey(m, "enter"), 20)
	}
	if m.review.phase != reviewResults {
		t.Fatalf("phase = %v, want reviewResults", m.review.phase)
	}
	before := m.review.updated[m.review.sess.Cards[0].PageTitle]

	// Digit keys must not leave the Review tab here.
	drainCmd(t, m, pressKey(m, "1"), 10)
	if m.tab != tabReview {
		t.Fatalf("key 1 switched to tab %v; results view needs it for overrides", m.tab)
	}
	if got := m.review.scores[0].Quality; got != 0 {
		t.Errorf("override key 1 (again) set quality %d, want 0", got)
	}
	if !m.review.overridden {
		t.Error("override was not recorded")
	}
	if gradeCalls != 1 {
		t.Errorf("overriding a score cost %d grading calls, want no extra LLM call", gradeCalls)
	}

	// Recomputed from the baseline: a reset page must be back at 1 day.
	after := m.review.updated[m.review.sess.Cards[0].PageTitle]
	if after.Reps != 0 || after.IntervalDays != 1 {
		t.Errorf("after override = %+v, want reset to 1 day (before: %+v)", after, before)
	}

	// o opens the card's page in Browse.
	pressKey(m, "j")
	pressKey(m, "o")
	if m.tab != tabBrowse {
		t.Errorf("o did not jump to Browse, tab = %v", m.tab)
	}
	if !strings.Contains(m.browse.currentRel, "20-wiki/") {
		t.Errorf("Browse opened %q, want a 20-wiki page", m.browse.currentRel)
	}
}
