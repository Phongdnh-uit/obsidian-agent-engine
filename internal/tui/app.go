package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"wiki-engine/internal/config"
	"wiki-engine/internal/graph"
	"wiki-engine/internal/llm"
	"wiki-engine/internal/review"
	"wiki-engine/internal/wiki"
)

type activeTab int

const (
	tabBrowse activeTab = iota
	tabChat
	tabLint
	tabSettings
	tabReview
)

// Async messages from background jobs and external processes.
type (
	jobStepMsg  struct{ line string }
	chatTokMsg  struct{ token string }
	chatDoneMsg struct {
		res wiki.QueryResult
		err error
	}
	jobDoneMsg struct {
		label   string
		summary string
		err     error
		reload  bool
	}
	editorDoneMsg struct{ err error }
	reviewScanMsg struct {
		due      []review.PageRef
		sourceOf map[string]string
		err      error
	}
	reviewSessionMsg struct {
		sess wiki.Session
		err  error
	}
	reviewGradedMsg struct {
		scores  []wiki.CardScore
		updated map[string]review.PageState
		err     error
		regrade bool
	}
)

type confirmModal struct {
	message string
	onYes   func(*Model) tea.Cmd
}

// Model is the root Bubble Tea model for the wiki TUI.
type Model struct {
	engine *wiki.Engine
	graph  *graph.Graph

	tab      activeTab
	browse   browseState
	chat     chatState
	lint     lintState
	settings settingsState
	review   reviewState

	width  int
	height int

	// Background job state
	spinner   spinner.Model
	jobActive bool
	jobLabel  string
	jobLast   string
	jobCancel context.CancelFunc
	jobCh     chan tea.Msg

	// Log drawer & status
	showLogs bool
	logs     []string
	notice   string

	// Overlays
	confirm      *confirmModal
	showHelp     bool
	helpViewport viewport.Model

	// Clipboard helper (overridable in tests)
	yankFn func(string) error
}

// NewModel constructs the TUI model backed by eng.
func NewModel(eng *wiki.Engine) *Model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = styleAccent

	m := &Model{
		engine:       eng,
		tab:          tabBrowse,
		browse:       newBrowseState(eng.Config.VaultDir),
		chat:         newChatState(),
		lint:         newLintState(),
		settings:     newSettingsState(eng.Config),
		review:       newReviewState(),
		spinner:      sp,
		width:        100,
		height:       32,
		helpViewport: viewport.New(68, 20),
		yankFn:       yankToClipboard,
	}
	// The CLI wires OnStep/OnRetry to stderr; under the TUI those writes land
	// on top of the rendered frame and look like a crash. startJob rewires
	// both to the job channel.
	eng.OnStep = nil
	if c, ok := eng.LLM.(*llm.OpenAIClient); ok {
		c.OnRetry = nil
	}

	m.reloadVault()
	m.chat.refreshHistory(false)
	m.appendLog(fmt.Sprintf("vault: %s | model: %s", eng.Config.VaultDir, eng.Config.Model))
	return m
}

// Run launches the interactive TUI in alt-screen mode.
func Run(eng *wiki.Engine) error {
	initMarkdownStyle()
	p := tea.NewProgram(NewModel(eng), tea.WithAltScreen())
	_, err := p.Run()
	return err
}

func (m *Model) Init() tea.Cmd {
	return m.spinner.Tick
}

func (m *Model) reloadVault() {
	m.browse.tree.Reload()
	g, err := graph.Build(m.engine.Config.WikiDir())
	if err != nil {
		m.appendLog("graph error: " + err.Error())
		return
	}
	m.graph = g
	m.lint.update(g)

	if m.browse.currentAbs != "" {
		m.browse.openFile(m.browse.currentAbs, m.browse.currentRel, m.graph)
	} else if sel := m.browse.tree.Selected(); sel != nil && !sel.IsDir {
		m.browse.openFile(sel.AbsPath, sel.RelPath, m.graph)
	}
}

func (m *Model) appendLog(line string) {
	ts := time.Now().Format("15:04:05")
	m.logs = append(m.logs, fmt.Sprintf("[%s] %s", ts, line))
	if len(m.logs) > 300 {
		m.logs = m.logs[len(m.logs)-300:]
	}
}

func (m *Model) isTextInputActive() bool {
	if m.tab == tabBrowse && m.browse.filtering {
		return true
	}
	if m.tab == tabChat && m.chat.focus == focusChatInput {
		return true
	}
	if m.tab == tabSettings && (m.settings.editing || m.settings.adding) {
		return true
	}
	if m.tab == tabReview && (m.review.editTopic || m.review.phase == reviewAnswering) {
		return true
	}
	return false
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case jobStepMsg:
		m.jobLast = msg.line
		m.appendLog(msg.line)
		return m, waitJobMsg(m.jobCh)

	case chatTokMsg:
		if n := len(m.chat.entries); n > 0 && m.chat.entries[n-1].Streaming {
			m.chat.entries[n-1].Answer += msg.token
			m.chat.refreshHistory(true)
		}
		return m, waitJobMsg(m.jobCh)

	case chatDoneMsg:
		if n := len(m.chat.entries); n > 0 && m.chat.entries[n-1].Streaming {
			e := &m.chat.entries[n-1]
			e.Streaming = false
			if msg.err != nil {
				e.Err = msg.err.Error()
			} else {
				e.Answer = msg.res.Answer
				e.Pages = msg.res.Pages
				m.chat.pagesCursor = 0
				m.chat.pagesOffset = 0
			}
			m.chat.refreshHistory(true)
		}
		return m, waitJobMsg(m.jobCh)

	case jobDoneMsg:
		m.jobActive = false
		m.jobCancel = nil
		m.jobCh = nil
		if msg.err != nil {
			m.notice = fmt.Sprintf("%s failed: %v", msg.label, msg.err)
			m.appendLog("ERROR: " + m.notice)
		} else {
			m.notice = msg.summary
			if msg.summary != "" {
				m.appendLog("DONE: " + msg.summary)
			}
		}
		if msg.reload {
			m.reloadVault()
		}
		return m, nil

	case reviewScanMsg:
		if msg.err != nil {
			m.notice = fmt.Sprintf("review scan failed: %v", msg.err)
			return m, nil
		}
		m.review.setDue(msg.due, msg.sourceOf)
		return m, nil

	case reviewSessionMsg:
		if msg.err != nil {
			m.notice = msg.err.Error()
			m.review.lastErr = msg.err.Error()
			m.review.phase = reviewIdle
			return m, waitJobMsg(m.jobCh)
		}
		m.review.startSession(msg.sess)
		return m, waitJobMsg(m.jobCh)

	case reviewGradedMsg:
		if msg.err != nil {
			m.notice = msg.err.Error()
			m.review.lastErr = msg.err.Error()
			if msg.regrade {
				return m, nil
			}
			// The schedule was not written, so pressing Enter grades again;
			// FinishSession recomputes from the session baseline, so a retry
			// cannot double-advance a page.
			m.notice += " — Enter để chấm lại"
			return m, waitJobMsg(m.jobCh)
		}
		m.review.lastErr = ""
		if msg.regrade {
			// Keep the cursor and the overridden scores; only the schedule moved.
			m.review.updated = msg.updated
			m.review.refreshResults()
			m.notice = "đã tính lại lịch theo điểm bạn chấm"
			return m, m.startReviewScan()
		}
		m.review.setResults(msg.scores, msg.updated)
		return m, tea.Batch(waitJobMsg(m.jobCh), m.startReviewScan())

	case editorDoneMsg:
		if msg.err != nil {
			m.notice = fmt.Sprintf("editor error: %v", msg.err)
		} else {
			m.notice = "reloaded after editor"
		}
		m.reloadVault()
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// Help overlay takes priority (scrollable with j/k/g/G/ctrl+d/ctrl+u).
	if m.showHelp {
		switch key {
		case "?", "esc", "q", "f1":
			m.showHelp = false
		case "j", "down":
			m.helpViewport.ScrollDown(1)
		case "k", "up":
			m.helpViewport.ScrollUp(1)
		case "g":
			m.helpViewport.GotoTop()
		case "G":
			m.helpViewport.GotoBottom()
		case "ctrl+d":
			m.helpViewport.HalfPageDown()
		case "ctrl+u":
			m.helpViewport.HalfPageUp()
		}
		return m, nil
	}

	// Confirm modal takes priority.
	if m.confirm != nil {
		switch key {
		case "y", "Y":
			action := m.confirm.onYes
			m.confirm = nil
			if action != nil {
				return m, action(m)
			}
		case "n", "N", "esc", "q":
			m.confirm = nil
			m.notice = "cancelled"
		}
		return m, nil
	}

	// Global cancel for running job.
	if key == "ctrl+x" {
		if m.jobActive && m.jobCancel != nil {
			m.jobCancel()
			m.notice = "cancelling " + m.jobLabel + "..."
			m.appendLog(m.notice)
		}
		return m, nil
	}

	if key == "ctrl+c" {
		if m.jobActive && m.jobCancel != nil {
			m.jobCancel()
			m.notice = "cancelling " + m.jobLabel + "..."
			return m, nil
		}
		return m, tea.Quit
	}

	// F1 opens help from anywhere, including Insert/Filter mode.
	if key == "f1" {
		m.openHelp()
		return m, nil
	}

	// Route keys to active text input if typing.
	if m.isTextInputActive() {
		return m.handleTextInputKey(msg)
	}

	// The Review results view claims 1-4 for score overrides, so it must be
	// asked before the global digit-to-tab bindings below.
	if m.tab == tabReview && m.review.phase == reviewResults {
		switch key {
		case "1", "2", "3", "4":
			return m.handleReviewKey(key)
		}
	}

	// Global Normal-mode keys.
	switch key {
	case "q":
		if m.jobActive && m.jobCancel != nil {
			m.jobCancel()
		}
		return m, tea.Quit
	case "?":
		m.openHelp()
		return m, nil
	case "L":
		m.showLogs = !m.showLogs
		return m, nil
	case "1":
		m.tab = tabBrowse
		return m, nil
	case "2":
		m.tab = tabChat
		return m, nil
	case "3":
		m.tab = tabLint
		return m, nil
	case "4":
		m.tab = tabSettings
		return m, nil
	case "5":
		m.tab = tabReview
		return m, m.startReviewScan()
	}

	switch m.tab {
	case tabBrowse:
		return m.handleBrowseKey(key)
	case tabChat:
		return m.handleChatKey(key)
	case tabLint:
		return m.handleLintKey(key)
	case tabSettings:
		return m.handleSettingsKey(key)
	case tabReview:
		return m.handleReviewKey(key)
	}
	return m, nil
}

func (m *Model) handleTextInputKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.tab == tabBrowse && m.browse.filtering {
		switch key {
		case "esc":
			m.browse.filtering = false
			m.browse.filterInput.Blur()
			m.browse.filterInput.SetValue("")
			m.browse.tree.SetFilter("")
			return m, nil
		case "enter":
			m.browse.filtering = false
			m.browse.filterInput.Blur()
			if sel := m.browse.tree.Selected(); sel != nil && !sel.IsDir {
				m.browse.openFile(sel.AbsPath, sel.RelPath, m.graph)
			}
			return m, nil
		}
		var cmd tea.Cmd
		m.browse.filterInput, cmd = m.browse.filterInput.Update(msg)
		m.browse.tree.SetFilter(m.browse.filterInput.Value())
		return m, cmd
	}

	if m.tab == tabChat && m.chat.focus == focusChatInput {
		switch key {
		case "esc":
			m.chat.focus = focusChatHistory
			m.chat.input.Blur()
			return m, nil
		case "enter":
			q := strings.TrimSpace(m.chat.input.Value())
			if q == "" {
				return m, nil
			}
			if m.jobActive {
				m.notice = "a job is still running (ctrl+x to cancel)"
				return m, nil
			}
			m.chat.input.SetValue("")
			return m, m.startQuery(q)
		}
		var cmd tea.Cmd
		m.chat.input, cmd = m.chat.input.Update(msg)
		return m, cmd
	}

	if m.tab == tabSettings {
		return m.handleSettingsTextInput(msg)
	}

	if m.tab == tabReview {
		return m.handleReviewTextInput(msg)
	}

	return m, nil
}

func (m *Model) handleBrowseKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "h":
		if m.browse.focus == focusPreview || m.browse.focus == focusLinks {
			m.browse.focus = focusTree
		}
	case "l":
		if m.browse.focus == focusTree {
			m.browse.focus = focusPreview
		}
	case "tab":
		switch m.browse.focus {
		case focusTree:
			m.browse.focus = focusPreview
		case focusPreview:
			if m.browse.showLinks {
				m.browse.focus = focusLinks
			} else {
				m.browse.focus = focusTree
			}
		case focusLinks:
			m.browse.focus = focusTree
		}
	case "/":
		m.browse.focus = focusTree
		m.browse.filtering = true
		m.browse.filterInput.Focus()
		return m, nil
	case "o":
		m.browse.showLinks = !m.browse.showLinks
		if m.browse.showLinks {
			m.browse.focus = focusLinks
		} else if m.browse.focus == focusLinks {
			m.browse.focus = focusPreview
		}
		return m, nil
	case "e":
		if m.browse.currentAbs != "" {
			return m, m.openInEditor(m.browse.currentAbs)
		}
		if sel := m.browse.tree.Selected(); sel != nil && !sel.IsDir {
			return m, m.openInEditor(sel.AbsPath)
		}
	case "r":
		return m, m.startReindex()
	case "i":
		sel := m.browse.tree.Selected()
		if sel == nil || sel.IsDir {
			m.notice = "select a markdown file to ingest"
			return m, nil
		}
		return m, m.startIngest(sel.RelPath)
	case "y":
		switch m.browse.focus {
		case focusPreview:
			m.yank(strings.TrimSpace(m.browse.currentBody), "page body")
		case focusTree:
			if sel := m.browse.tree.Selected(); sel != nil {
				m.yank(sel.RelPath, "path")
			}
		case focusLinks:
			if lnk := m.browse.selectedLink(); lnk != nil {
				m.yank("[["+lnk.Title+"]]", "wikilink")
			}
		}
		return m, nil
	case "Y":
		if m.browse.focus == focusPreview && m.browse.currentRel != "" {
			title := m.browse.currentMeta.Get("title")
			if title == "" {
				title = strings.TrimSuffix(filepath.Base(m.browse.currentRel), ".md")
			}
			m.yank("[["+title+"]]", "wikilink")
		} else if sel := m.browse.tree.Selected(); sel != nil && !sel.IsDir {
			m.yank("[["+sel.Title+"]]", "wikilink")
		}
		return m, nil
	case "d":
		sel := m.browse.tree.Selected()
		if sel == nil || sel.IsDir {
			m.notice = "select a markdown file to delete ingested pages"
			return m, nil
		}
		count := m.countPagesCiting(sel.RelPath)
		if count == 0 {
			m.notice = fmt.Sprintf("no wiki page cites %s", sel.RelPath)
			return m, nil
		}
		rel := sel.RelPath
		m.confirm = &confirmModal{
			message: fmt.Sprintf("Delete/unlink %d wiki page(s) ingested from %s?", count, rel),
			onYes: func(m *Model) tea.Cmd {
				return m.startDelete(rel)
			},
		}
		return m, nil
	}

	// Focus-specific navigation.
	switch m.browse.focus {
	case focusTree:
		switch key {
		case "j", "down":
			m.browse.tree.Move(1)
		case "k", "up":
			m.browse.tree.Move(-1)
		case "g":
			m.browse.tree.Top()
		case "G":
			m.browse.tree.Bottom()
		case "ctrl+d":
			m.browse.tree.Move(10)
		case "ctrl+u":
			m.browse.tree.Move(-10)
		case "enter", " ":
			if sel := m.browse.tree.Selected(); sel != nil {
				if sel.IsDir {
					m.browse.tree.ToggleSelectedDir()
				} else {
					m.browse.openFile(sel.AbsPath, sel.RelPath, m.graph)
				}
			}
		}
	case focusPreview:
		switch key {
		case "j", "down":
			m.browse.preview.ScrollDown(1)
		case "k", "up":
			m.browse.preview.ScrollUp(1)
		case "g":
			m.browse.preview.GotoTop()
		case "G":
			m.browse.preview.GotoBottom()
		case "ctrl+d":
			m.browse.preview.HalfPageDown()
		case "ctrl+u":
			m.browse.preview.HalfPageUp()
		}
	case focusLinks:
		switch key {
		case "j", "down":
			m.browse.moveLinks(1)
		case "k", "up":
			m.browse.moveLinks(-1)
		case "enter":
			if lnk := m.browse.selectedLink(); lnk != nil {
				if lnk.RelPath == "" {
					m.notice = fmt.Sprintf("broken link: [[%s]] does not exist", lnk.Title)
				} else {
					m.jumpToRelPath(lnk.RelPath)
				}
			}
		case "esc":
			m.browse.focus = focusPreview
		}
	}
	return m, nil
}

func (m *Model) handleChatKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "i", "/", "enter":
		if m.chat.focus == focusChatPages && key == "enter" {
			if title := m.chat.selectedPage(); title != "" {
				m.jumpToTitle(title)
			}
			return m, nil
		}
		m.chat.focus = focusChatInput
		m.chat.input.Focus()
		return m, nil
	case "h":
		if m.chat.focus == focusChatPages {
			m.chat.focus = focusChatHistory
		}
	case "l":
		if m.chat.focus == focusChatHistory {
			m.chat.focus = focusChatPages
		}
	case "tab":
		switch m.chat.focus {
		case focusChatHistory:
			m.chat.focus = focusChatPages
		case focusChatPages:
			m.chat.focus = focusChatInput
			m.chat.input.Focus()
		}
	case "y":
		if m.chat.focus == focusChatPages {
			if title := m.chat.selectedPage(); title != "" {
				m.yank("[["+title+"]]", "wikilink")
			}
			return m, nil
		}
		last := m.chat.latestCompleted()
		if last == nil {
			m.notice = "no answer to yank"
			return m, nil
		}
		m.yank(last.Answer, "answer")
		return m, nil
	case "Y":
		if len(m.chat.entries) == 0 {
			m.notice = "no chat history to yank"
			return m, nil
		}
		var sb strings.Builder
		for i, e := range m.chat.entries {
			if i > 0 {
				sb.WriteString("\n\n---\n\n")
			}
			fmt.Fprintf(&sb, "## Q: %s\n\n%s", e.Question, strings.TrimSpace(e.Answer))
			if len(e.Pages) > 0 {
				fmt.Fprintf(&sb, "\n\nSources: %s", strings.Join(e.Pages, ", "))
			}
		}
		m.yank(sb.String(), "chat transcript")
		return m, nil
	case "s":
		last := m.chat.latestCompleted()
		if last == nil {
			m.notice = "no completed answer to save"
			return m, nil
		}
		return m, m.startSaveSynthesis(wiki.QueryResult{
			Question: last.Question,
			Answer:   last.Answer,
			Pages:    last.Pages,
		})
	case "c":
		if m.jobActive {
			m.notice = "cannot clear while a job is running"
			return m, nil
		}
		m.chat.entries = nil
		m.chat.pagesCursor = 0
		m.chat.refreshHistory(false)
		m.notice = "chat cleared"
		return m, nil
	}

	switch m.chat.focus {
	case focusChatHistory:
		switch key {
		case "j", "down":
			m.chat.viewport.ScrollDown(1)
		case "k", "up":
			m.chat.viewport.ScrollUp(1)
		case "g":
			m.chat.viewport.GotoTop()
		case "G":
			m.chat.viewport.GotoBottom()
		case "ctrl+d":
			m.chat.viewport.HalfPageDown()
		case "ctrl+u":
			m.chat.viewport.HalfPageUp()
		}
	case focusChatPages:
		switch key {
		case "j", "down":
			m.chat.movePages(1)
		case "k", "up":
			m.chat.movePages(-1)
		case "g":
			m.chat.pagesCursor = 0
		case "G":
			if pages := m.chat.activePages(); len(pages) > 0 {
				m.chat.pagesCursor = len(pages) - 1
			}
		}
	}
	return m, nil
}

func (m *Model) handleLintKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "j", "down":
		m.lint.move(1)
	case "k", "up":
		m.lint.move(-1)
	case "g":
		m.lint.top()
	case "G":
		m.lint.bottom()
	case "ctrl+d":
		m.lint.move(10)
	case "ctrl+u":
		m.lint.move(-10)
	case "a":
		m.lint.setFilter(lintFilterAll)
	case "o":
		m.lint.setFilter(lintFilterOrphans)
	case "b":
		m.lint.setFilter(lintFilterBroken)
	case "r":
		m.reloadVault()
		m.notice = fmt.Sprintf("lint refreshed: %d orphans, %d broken", len(m.lint.report.Orphans), len(m.lint.report.Broken))
	case "enter":
		if it := m.lint.selected(); it != nil && it.RelPath != "" {
			m.jumpToRelPath(it.RelPath)
		}
	case "y":
		if it := m.lint.selected(); it != nil {
			if it.Kind == "broken" {
				m.yank("[["+it.Target+"]]", "broken link")
			} else {
				m.yank("[["+it.PageTitle+"]]", "wikilink")
			}
		}
		return m, nil
	case "Y":
		if it := m.lint.selected(); it != nil && it.RelPath != "" {
			m.yank(it.RelPath, "path")
		}
		return m, nil
	case "e":
		if it := m.lint.selected(); it != nil && it.RelPath != "" {
			abs := filepath.Join(m.engine.Config.VaultDir, filepath.FromSlash(it.RelPath))
			return m, m.openInEditor(abs)
		}
	}
	return m, nil
}

func (m *Model) jumpToTitle(title string) {
	if m.graph == nil {
		return
	}
	pm, ok := m.graph.Metas[title]
	if !ok {
		m.notice = fmt.Sprintf("page not found: %s", title)
		return
	}
	rel := filepath.ToSlash(filepath.Join("20-wiki", pm.RelPath))
	m.jumpToRelPath(rel)
}

func (m *Model) jumpToRelPath(relPath string) {
	abs := filepath.Join(m.engine.Config.VaultDir, filepath.FromSlash(relPath))
	m.browse.tree.SelectRelPath(relPath)
	m.browse.openFile(abs, relPath, m.graph)
	m.browse.focus = focusPreview
	m.tab = tabBrowse
}

func (m *Model) countPagesCiting(relSource string) int {
	if m.graph == nil {
		return 0
	}
	n := 0
	for _, pm := range m.graph.Metas {
		for _, s := range pm.Meta.GetList("sources") {
			if s == relSource {
				n++
				break
			}
		}
	}
	return n
}

func (m *Model) openInEditor(absPath string) tea.Cmd {
	editor := strings.TrimSpace(os.Getenv("VISUAL"))
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	if editor == "" {
		editor = "vi"
	}
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], absPath)...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return editorDoneMsg{err: err}
	})
}

// ---------------------------------------------------------------- background jobs

func waitJobMsg(ch <-chan tea.Msg) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}

func (m *Model) startJob(label string, reloadOnDone bool, fn func(ctx context.Context, ch chan<- tea.Msg) (string, error)) tea.Cmd {
	if m.jobActive {
		m.notice = "a job is still running (ctrl+x to cancel)"
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan tea.Msg, 64)

	m.jobActive = true
	m.jobLabel = label
	m.jobLast = ""
	m.jobCancel = cancel
	m.jobCh = ch
	m.notice = ""
	m.appendLog("=== " + label)

	// Wire engine progress callback to the job channel.
	m.engine.OnStep = func(stepMsg string) {
		select {
		case ch <- jobStepMsg{line: stepMsg}:
		default:
		}
	}
	// Backoff between LLM retries is minutes long; without this the spinner
	// sits on the same step and the app looks hung.
	if c, ok := m.engine.LLM.(*llm.OpenAIClient); ok {
		c.OnRetry = func(code int, wait time.Duration) {
			select {
			case ch <- jobStepMsg{line: fmt.Sprintf("LLM HTTP %d, thử lại sau %s (ctrl+x để huỷ)", code, wait)}:
			default:
			}
		}
	}

	go func() {
		defer close(ch)
		summary, err := fn(ctx, ch)
		ch <- jobDoneMsg{
			label:   label,
			summary: summary,
			err:     err,
			reload:  reloadOnDone,
		}
	}()

	return waitJobMsg(ch)
}

func (m *Model) startIngest(relSource string) tea.Cmd {
	return m.startJob("ingest "+relSource, true, func(ctx context.Context, _ chan<- tea.Msg) (string, error) {
		res, err := m.engine.Ingest(ctx, wiki.IngestOptions{
			Source:      relSource,
			MaxPages:    wiki.MaxPagesPerSource,
			Concurrency: m.engine.Config.Concurrency,
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("ingest %s: %d created, %d appended", relSource, len(res.Created), len(res.Appended)), nil
	})
}

func (m *Model) startDelete(relSource string) tea.Cmd {
	return m.startJob("delete "+relSource, true, func(_ context.Context, _ chan<- tea.Msg) (string, error) {
		res, err := m.engine.DeleteSource(relSource)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("delete %s: %d deleted, %d unlinked", relSource, len(res.Deleted), len(res.Kept)), nil
	})
}

func (m *Model) startReindex() tea.Cmd {
	return m.startJob("reindex", true, func(_ context.Context, _ chan<- tea.Msg) (string, error) {
		n, err := m.engine.Reindex(false)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("index.md rebuilt: %d pages", n), nil
	})
}

func (m *Model) startQuery(question string) tea.Cmd {
	m.chat.entries = append(m.chat.entries, chatEntry{
		Question:  question,
		Streaming: true,
	})
	m.chat.refreshHistory(true)

	return m.startJob("query", false, func(ctx context.Context, ch chan<- tea.Msg) (string, error) {
		res, err := m.engine.Query(ctx, question, func(tok string) {
			ch <- chatTokMsg{token: tok}
		})
		ch <- chatDoneMsg{res: res, err: err}
		if err != nil {
			return "", err
		}
		_ = m.engine.LogQuery(res)
		return fmt.Sprintf("query answered (%d pages)", len(res.Pages)), nil
	})
}

func (m *Model) startSaveSynthesis(res wiki.QueryResult) tea.Cmd {
	return m.startJob("save synthesis", true, func(ctx context.Context, _ chan<- tea.Msg) (string, error) {
		relPath, err := m.engine.SaveSynthesis(ctx, res)
		if err != nil {
			return "", err
		}
		return "saved " + relPath, nil
	})
}

func (m *Model) startTestConnection(p config.Profile) tea.Cmd {
	return m.startJob("test LLM", false, func(ctx context.Context, _ chan<- tea.Msg) (string, error) {
		return testLLMConnection(ctx, p)
	})
}

func (m *Model) handleSettingsTextInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.settings.adding {
		presets := config.PresetNames()
		switch key {
		case "esc":
			m.settings.cancelAddProfile()
			return m, nil
		case "tab", "right":
			m.settings.presetIdx = (m.settings.presetIdx + 1) % len(presets)
			return m, nil
		case "shift+tab", "left":
			m.settings.presetIdx = (m.settings.presetIdx - 1 + len(presets)) % len(presets)
			return m, nil
		case "enter":
			name := strings.TrimSpace(m.settings.input.Value())
			if name == "" {
				m.notice = "profile name cannot be empty"
				return m, nil
			}
			if _, exists := m.settings.settings.Profiles[name]; exists {
				m.notice = fmt.Sprintf("profile %q already exists", name)
				return m, nil
			}
			presetName := presets[m.settings.presetIdx%len(presets)]
			p, _ := config.PresetProfile(presetName)
			m.settings.settings.Profiles[name] = p
			if err := config.SaveSettings(m.settings.settings); err != nil {
				delete(m.settings.settings.Profiles, name)
				m.notice = fmt.Sprintf("save failed: %v", err)
				return m, nil
			}
			m.settings.cancelAddProfile()
			m.settings.syncNames(name)
			m.settings.loadFieldsFromSelected()
			m.notice = fmt.Sprintf("added profile %q (%s)", name, presetName)
			m.appendLog(m.notice)
			return m, nil
		}
		var cmd tea.Cmd
		m.settings.input, cmd = m.settings.input.Update(msg)
		return m, cmd
	}

	if m.settings.editing {
		switch key {
		case "esc":
			m.settings.cancelEditField()
			return m, nil
		case "enter":
			m.settings.commitEditField()
			return m, nil
		case "ctrl+s":
			m.settings.commitEditField()
			m.saveSettingsDraft()
			return m, nil
		}
		var cmd tea.Cmd
		m.settings.input, cmd = m.settings.input.Update(msg)
		return m, cmd
	}

	return m, nil
}

func (m *Model) handleSettingsKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "ctrl+s":
		m.saveSettingsDraft()
		return m, nil
	case "t":
		if m.jobActive {
			m.notice = "a job is still running (ctrl+x to cancel)"
			return m, nil
		}
		p, _, err := m.settings.buildDraftProfile()
		if err != nil {
			m.notice = err.Error()
			return m, nil
		}
		return m, m.startTestConnection(p)
	case "v":
		m.settings.revealKey = !m.settings.revealKey
		return m, nil
	case "tab":
		if m.settings.focus == focusProfiles {
			m.settings.focus = focusForm
		} else {
			m.settings.focus = focusProfiles
		}
		return m, nil
	case "h", "left":
		m.settings.focus = focusProfiles
		return m, nil
	case "l", "right":
		m.settings.focus = focusForm
		return m, nil
	}

	if m.settings.focus == focusProfiles {
		switch key {
		case "j", "down":
			if m.settings.profileCursor < len(m.settings.names)-1 {
				m.settings.profileCursor++
				m.settings.loadFieldsFromSelected()
			}
		case "k", "up":
			if m.settings.profileCursor > 0 {
				m.settings.profileCursor--
				m.settings.loadFieldsFromSelected()
			}
		case "enter":
			sel := m.settings.selectedProfileName()
			m.settings.settings.ActiveProfile = sel
			if err := config.SaveSettings(m.settings.settings); err != nil {
				m.notice = fmt.Sprintf("save failed: %v", err)
				return m, nil
			}
			m.applyActiveProfile()
			m.notice = fmt.Sprintf("active profile -> %s (%s)", sel, m.engine.Config.Model)
			m.appendLog(m.notice)
		case "a":
			m.settings.startAddProfile()
		case "d":
			if len(m.settings.names) <= 1 {
				m.notice = "cannot delete the last remaining profile"
				return m, nil
			}
			sel := m.settings.selectedProfileName()
			m.confirm = &confirmModal{
				message: fmt.Sprintf("Delete profile %q?", sel),
				onYes: func(m *Model) tea.Cmd {
					delete(m.settings.settings.Profiles, sel)
					wasActive := m.settings.settings.ActiveProfile == sel
					if wasActive {
						m.settings.settings.ActiveProfile = m.settings.settings.ProfileNames()[0]
					}
					if err := config.SaveSettings(m.settings.settings); err != nil {
						m.notice = fmt.Sprintf("save failed: %v", err)
						return nil
					}
					m.settings.syncNames(m.settings.settings.ActiveProfile)
					m.settings.loadFieldsFromSelected()
					if wasActive {
						m.applyActiveProfile()
					}
					m.notice = fmt.Sprintf("deleted profile %q", sel)
					m.appendLog(m.notice)
					return nil
				},
			}
		}
		return m, nil
	}

	// Right pane: form navigation and editing.
	switch key {
	case "j", "down":
		if m.settings.fieldCursor < fieldCount-1 {
			m.settings.fieldCursor++
		}
	case "k", "up":
		if m.settings.fieldCursor > 0 {
			m.settings.fieldCursor--
		}
	case "i", "enter":
		m.settings.startEditField()
	}
	return m, nil
}

func (m *Model) saveSettingsDraft() {
	p, vaultDir, err := m.settings.buildDraftProfile()
	if err != nil {
		m.notice = err.Error()
		return
	}
	sel := m.settings.selectedProfileName()
	m.settings.settings.Profiles[sel] = p
	m.settings.settings.VaultDir = vaultDir
	if err := config.SaveSettings(m.settings.settings); err != nil {
		m.notice = fmt.Sprintf("save failed: %v", err)
		return
	}
	m.settings.dirty = false
	if sel == m.settings.settings.ActiveProfile {
		m.applyActiveProfile()
		m.notice = fmt.Sprintf("saved & applied %q (%s)", sel, p.Model)
	} else {
		m.notice = fmt.Sprintf("saved profile %q (press Enter on profile to activate)", sel)
	}
	m.appendLog(m.notice)
}

func (m *Model) applyActiveProfile() {
	activeName := m.settings.settings.ActiveProfile
	p := m.settings.settings.Active()

	vaultDir := m.engine.Config.VaultDir
	vaultChanged := false
	if v := strings.TrimSpace(m.settings.settings.VaultDir); v != "" && v != vaultDir {
		if info, err := os.Stat(v); err == nil && info.IsDir() {
			vaultDir = v
			vaultChanged = true
		}
	}

	newCfg := config.FromProfile(activeName, p, vaultDir)
	m.engine.Config = newCfg
	m.engine.LLM = llm.NewOpenAIClient(newCfg.ChatCompletionsURL(), newCfg.Model, newCfg.APIKey, newCfg.Timeout)

	if vaultChanged {
		m.browse = newBrowseState(vaultDir)
		m.reloadVault()
	}
}

// ---------------------------------------------------------------- rendering

func (m *Model) View() string {
	if m.width < 40 || m.height < 10 {
		return styleMuted.Render("Resize terminal to at least 40x10")
	}

	header := m.renderHeader()
	status := m.renderStatusBar()

	drawerH := 0
	var drawer string
	if m.showLogs {
		drawerH = min(9, max(5, m.height/4))
		drawer = m.renderLogDrawer(m.width, drawerH)
	}

	bodyH := max(6, m.height-2-drawerH)
	var body string
	switch m.tab {
	case tabBrowse:
		body = m.browse.render(m.width, bodyH)
	case tabChat:
		body = m.chat.render(m.width, bodyH)
	case tabLint:
		body = m.lint.render(m.width, bodyH)
	case tabSettings:
		body = m.settings.render(m.width, bodyH)
	case tabReview:
		body = m.review.render(m.width, bodyH)
	}

	parts := []string{header, body}
	if m.showLogs {
		parts = append(parts, drawer)
	}
	parts = append(parts, status)
	screen := lipgloss.JoinVertical(lipgloss.Left, parts...)

	if m.confirm != nil {
		return m.overlayCenter(m.renderConfirmModal())
	}
	if m.showHelp {
		return m.overlayCenter(m.renderHelpModal())
	}
	return screen
}

func (m *Model) renderHeader() string {
	tabBtn := func(t activeTab, label string) string {
		if m.tab == t {
			return styleActiveTab.Render(label)
		}
		return styleInactiveTab.Render(label)
	}

	left := lipgloss.JoinHorizontal(lipgloss.Center,
		styleHeaderBrand.Render("wiki"),
		tabBtn(tabBrowse, "1 Browse"),
		tabBtn(tabChat, "2 Chat"),
		tabBtn(tabLint, "3 Lint"),
		tabBtn(tabSettings, "4 Settings"),
		tabBtn(tabReview, "5 Review"),
	)
	meta := styleHeaderMeta.Render(fmt.Sprintf("%s · %d pages", m.engine.Config.Model, m.lint.report.Total))
	gap := max(1, m.width-lipgloss.Width(left)-lipgloss.Width(meta))
	return left + strings.Repeat(" ", gap) + meta
}

func (m *Model) renderLogDrawer(width, height int) string {
	innerW := width - 2
	innerH := max(2, height-2)

	var lines []string
	lines = append(lines, stylePaneTitle.Render(fmt.Sprintf("Logs (%d)  [L close · ctrl+x cancel job]", len(m.logs))))
	maxRows := max(1, innerH-1)
	start := 0
	if len(m.logs) > maxRows {
		start = len(m.logs) - maxRows
	}
	for _, l := range m.logs[start:] {
		lines = append(lines, styleMuted.Render(truncateText(l, innerW)))
	}
	return stylePane.Width(innerW).Height(innerH).Render(strings.Join(lines, "\n"))
}

func (m *Model) renderStatusBar() string {
	var left string
	switch {
	case m.jobActive:
		detail := m.jobLabel
		if m.jobLast != "" {
			detail += " · " + m.jobLast
		}
		left = m.spinner.View() + " " + styleAccent.Render(truncateText(detail, m.width/2)) + styleMuted.Render("  (ctrl+x cancel)")
	case m.notice != "":
		left = styleSuccess.Render(truncateText(m.notice, m.width/2))
	default:
		left = m.contextHint()
	}

	right := styleMuted.Render("L logs · ? help · q quit")
	gap := max(1, m.width-lipgloss.Width(left)-lipgloss.Width(right)-2)
	return styleStatusBar.Width(m.width).Render(left + strings.Repeat(" ", gap) + right)
}

func (m *Model) yank(text, label string) {
	if strings.TrimSpace(text) == "" {
		m.notice = "nothing to yank"
		return
	}
	fn := m.yankFn
	if fn == nil {
		fn = yankToClipboard
	}
	if err := fn(text); err != nil {
		m.notice = fmt.Sprintf("yank failed: %v", err)
		m.appendLog(m.notice)
		return
	}
	m.notice = fmt.Sprintf("yanked %s (%d chars)", label, len([]rune(text)))
}

func (m *Model) openHelp() {
	m.showHelp = true
	m.helpViewport.SetContent(m.helpContent())
	m.helpViewport.GotoTop()
}

func (m *Model) contextHint() string {
	switch m.tab {
	case tabBrowse:
		if m.browse.filtering {
			return styleAccent.Render("FILTER: type to search · Enter apply · Esc clear")
		}
		return styleMuted.Render("j/k move · h/l pane · / filter · o links · y yank · e edit · i ingest · d delete · ? help")
	case tabChat:
		if m.chat.focus == focusChatInput {
			return styleAccent.Render("INSERT: Enter send · Esc normal mode (y yank / ? help) · F1 help")
		}
		return styleMuted.Render("i type · h/l pane · j/k scroll · y/Y yank · Enter open page · s save · c clear · ? help")
	case tabLint:
		return styleMuted.Render("j/k move · a/o/b filter · Enter jump · y yank · e edit · r rescan · ? help")
	case tabSettings:
		if m.settings.adding {
			return styleAccent.Render("ADD PROFILE: type name · Tab preset · Enter add · Esc cancel")
		}
		if m.settings.editing {
			return styleAccent.Render("EDIT: Enter commit · ctrl+s save & apply · Esc cancel")
		}
		return styleMuted.Render("h/l pane · j/k move · Enter activate/edit · a add · d del · v key · ctrl+s save · t test")
	case tabReview:
		switch m.review.phase {
		case reviewAnswering:
			return styleAccent.Render("TRẢ LỜI: Enter thẻ sau · ctrl+r đáp án · ctrl+s kết phiên & chấm")
		case reviewResults:
			return styleMuted.Render("j/k chọn thẻ · 1-4 tự chấm lại · o mở page · s phiên mới · ? help")
		}
		if m.review.editTopic {
			return styleAccent.Render("CHỦ ĐỀ: Enter bắt đầu · Esc huỷ")
		}
		return styleMuted.Render("s bắt đầu phiên · t chủ đề · r quét lại · j/k move · ? help")
	}
	return ""
}

func (m *Model) renderConfirmModal() string {
	body := styleWarn.Bold(true).Render("Confirm") + "\n\n" +
		m.confirm.message + "\n\n" +
		styleAccent.Bold(true).Render("y") + " confirm   " +
		styleMuted.Bold(true).Render("n / Esc") + " cancel"
	return styleModal.Width(min(64, m.width-6)).Render(body)
}

func (m *Model) helpContent() string {
	return strings.Join([]string{
		styleAccent.Bold(true).Render("Global (Normal mode)"),
		"  1 / 2 / 3 / 4    Chuyển tab: Browse (1), Chat (2), Lint (3), Settings (4)",
		"  L                Bật/tắt Log Drawer xem tiến trình job chạy ngầm",
		"  ctrl+x           Hủy job LLM/ingest đang chạy mà không thoát TUI",
		"  ?  (hoặc F1)     Mở/đóng bảng hướng dẫn này (F1 dùng được cả khi đang gõ)",
		"  q                Thoát TUI",
		"",
		styleAccent.Bold(true).Render("Tab 1 · Browse (Đọc & quản lý Vault)"),
		"  j/k, g/G, ^d/^u  Di chuyển trong cây file hoặc cuộn nội dung Markdown",
		"  h/l, Tab         Chuyển focus giữa Tree / Preview / Links",
		"  Enter / Space    Mở thư mục, mở file Markdown, hoặc nhảy theo [[wikilink]]",
		"  /                Fuzzy filter tìm nhanh theo đường dẫn hoặc tiêu đề trang",
		"  o                Bật/tắt bảng Links & Backlinks của trang đang xem",
		"  y / Y            Yank (copy): Preview=nội dung / Tree=path / Y=[[Title]]",
		"  e                Mở file hiện tại trong $EDITOR (đóng là tự reload)",
		"  i                Ingest: trích xuất file raw thành các trang wiki (2-pass LLM)",
		"  d                Delete: xóa/gỡ liên kết các trang wiki sinh ra từ file nguồn",
		"  r                Reindex: quét 20-wiki/ và dựng lại vault/index.md",
		"",
		styleAccent.Bold(true).Render("Tab 2 · Chat (Hỏi đáp Knowledge Base)"),
		"  i hoặc /         Vào chế độ nhập câu hỏi (Insert mode)",
		"  Esc              Thoát Insert mode về Normal mode để cuộn, yank, mở help",
		"  Enter            Gửi câu hỏi (ô nhập) hoặc mở trang nguồn (cột Pages Used)",
		"  h/l, Tab         Chuyển focus giữa khung Chat / cột Pages Used / ô nhập",
		"  j/k, g/G, ^d/^u  Cuộn lịch sử hội thoại hoặc chọn trang trong Pages Used",
		"  y                Yank câu trả lời cuối (Markdown gốc) hoặc [[Page]] đang chọn",
		"  Y                Yank toàn bộ cuộc hội thoại trong phiên vào clipboard",
		"  s                Save synthesis: lưu câu trả lời cuối vào 20-wiki/syntheses/",
		"  c                Xóa lịch sử chat của phiên hiện tại",
		"",
		styleAccent.Bold(true).Render("Tab 3 · Lint (Kiểm tra đồ thị liên kết)"),
		"  a / o / b        Lọc tất cả (All) / trang mồ côi (Orphans) / link gãy (Broken)",
		"  Enter            Nhảy thẳng tới trang tương ứng trong Tab 1 (Browse)",
		"  y / Y            Yank [[Title]] hoặc đường dẫn file",
		"  e / r            Mở trang trong $EDITOR / Quét lại đồ thị",
		"",
		styleAccent.Bold(true).Render("Tab 4 · Settings (Cấu hình LLM ~/.config/wiki/settings.json)"),
		"  h/l, Tab         Chuyển focus giữa danh sách Profiles và Form cấu hình",
		"  Enter (Profiles) Kích hoạt profile đang chọn & áp dụng ngay vào engine",
		"  a / d            Thêm profile mới (chọn preset bằng Tab) / Xóa profile",
		"  i / Enter (Form) Sửa trường đang chọn (Esc hủy, Enter xác nhận)",
		"  v                Hiện/ẩn API Key",
		"  ctrl+s           Lưu vào ~/.config/wiki/settings.json & áp dụng ngay",
		"  t                Kiểm tra kết nối tới endpoint LLM hiện tại",
		"",
		styleAccent.Bold(true).Render("Tab 5 · Review (Ôn lại kiến thức - spaced repetition)"),
		"  Mỗi phiên: 1 lượt LLM sinh thẻ + 1 lượt gom chấm ở cuối phiên.",
		"  Đặt chủ đề (t) thì tốn thêm 1 lượt nữa để LLM chọn page từ index.md.",
		"  Lịch ôn theo SM-2, tính cho từng PAGE, lưu ở vault/30-review/state.json",
		"  s                Bắt đầu phiên ôn (tối đa 5 page tới hạn mỗi phiên)",
		"  t                Đặt chủ đề muốn ôn (LLM chọn page từ index.md, rồi lọc theo lịch)",
		"  r                Quét lại danh sách page tới hạn (không gọi LLM)",
		"  Enter            Lưu câu trả lời, qua thẻ sau; thẻ cuối thì chấm cả phiên",
		"  ctrl+r           Hiện/ẩn đáp án tham chiếu của thẻ đang trả lời",
		"  ctrl+s           Kết phiên sớm và chấm; thẻ chưa trả lời tính 0 điểm",
		"                   (ctrl+x không dùng được: nó là phím huỷ job toàn cục)",
		"  j/k              Chọn thẻ trong bảng kết quả · g/G, ^d/^u cuộn",
		"  1/2/3/4          Tự chấm lại thẻ đang chọn (again/hard/good/easy)",
		"                   Lịch tính lại từ mốc đầu phiên nên không bị cộng dồn",
		"  o                Mở page của thẻ đang chọn trong Tab 1 (Browse)",
	}, "\n")
}

func (m *Model) renderHelpModal() string {
	modalW := min(78, m.width-4)
	modalH := min(26, m.height-4)
	innerW := max(30, modalW-6)
	innerH := max(6, modalH-6)

	m.helpViewport.Width = innerW
	m.helpViewport.Height = innerH

	header := stylePaneTitleFocused.Render("Wiki TUI — Hướng dẫn phím tắt & lệnh") +
		styleMuted.Render(fmt.Sprintf("  (%d%%)", int(m.helpViewport.ScrollPercent()*100)))
	footer := styleMuted.Render("j/k cuộn · g/G đầu/cuối · ? / Esc / q đóng")

	body := header + "\n\n" + m.helpViewport.View() + "\n\n" + footer
	return styleHelpModal.Width(modalW).Render(body)
}

func (m *Model) overlayCenter(modal string) string {
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, modal)
}
