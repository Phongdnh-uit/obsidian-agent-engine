package tui

import (
	"context"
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
