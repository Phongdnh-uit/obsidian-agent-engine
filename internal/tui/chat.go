package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"
)

type chatFocus int

const (
	focusChatInput chatFocus = iota
	focusChatHistory
	focusChatPages
)

type chatEntry struct {
	Question  string
	Answer    string
	Pages     []string
	Streaming bool
	Err       string
}

type chatState struct {
	entries      []chatEntry
	viewport     viewport.Model
	input        textinput.Model
	focus        chatFocus
	pagesCursor  int
	pagesOffset  int
	contentWidth int
}

func newChatState() chatState {
	ti := textinput.New()
	ti.Placeholder = "Ask the wiki... (Enter to send, Esc for Normal mode)"
	ti.Prompt = "> "
	ti.CharLimit = 500
	ti.Focus()

	return chatState{
		viewport: viewport.New(60, 20),
		input:    ti,
		focus:    focusChatInput,
	}
}

func (c *chatState) latestCompleted() *chatEntry {
	for i := len(c.entries) - 1; i >= 0; i-- {
		if !c.entries[i].Streaming && c.entries[i].Err == "" && c.entries[i].Answer != "" {
			return &c.entries[i]
		}
	}
	return nil
}

func (c *chatState) activePages() []string {
	for i := len(c.entries) - 1; i >= 0; i-- {
		if len(c.entries[i].Pages) > 0 {
			return c.entries[i].Pages
		}
	}
	return nil
}

func (c *chatState) selectedPage() string {
	pages := c.activePages()
	if len(pages) == 0 || c.pagesCursor < 0 || c.pagesCursor >= len(pages) {
		return ""
	}
	return pages[c.pagesCursor]
}

func (c *chatState) movePages(delta int) {
	pages := c.activePages()
	if len(pages) == 0 {
		c.pagesCursor = 0
		return
	}
	c.pagesCursor += delta
	if c.pagesCursor < 0 {
		c.pagesCursor = 0
	}
	if c.pagesCursor >= len(pages) {
		c.pagesCursor = len(pages) - 1
	}
}

func (c *chatState) refreshHistory(scrollBottom bool) {
	if len(c.entries) == 0 {
		c.viewport.SetContent(styleMuted.Render(
			"Ask a question about your knowledge base.\n" +
				"The engine reads index.md, selects relevant pages, and streams the answer.\n\n" +
				"Tips: Enter to send · Esc to scroll/navigate · s to save synthesis · c to clear",
		))
		return
	}

	w := c.contentWidth
	if w < 24 {
		w = 60
	}

	var blocks []string
	for _, e := range c.entries {
		var sb strings.Builder
		qText := lipgloss.NewStyle().Width(w).Render(styleAccent.Bold(true).Render("You: ") + e.Question)
		sb.WriteString(qText)
		sb.WriteString("\n\n")

		switch {
		case e.Err != "":
			sb.WriteString(styleError.Render("Error: " + e.Err))
		case e.Streaming:
			if strings.TrimSpace(e.Answer) == "" {
				sb.WriteString(styleMuted.Render("Thinking..."))
			} else {
				sb.WriteString(renderMarkdown(e.Answer, w))
				sb.WriteString(" " + styleAccent.Render("▌"))
			}
		default:
			sb.WriteString(renderMarkdown(e.Answer, w))
			if len(e.Pages) > 0 {
				sb.WriteString("\n\n")
				sb.WriteString(styleMuted.Render("Sources: " + strings.Join(e.Pages, ", ")))
			}
		}
		blocks = append(blocks, sb.String())
	}

	sep := "\n\n" + styleMuted.Render(strings.Repeat("─", min(w, 60))) + "\n\n"
	c.viewport.SetContent(strings.Join(blocks, sep))
	if scrollBottom {
		c.viewport.GotoBottom()
	}
}

func (c *chatState) render(width, height int) string {
	if width < 44 || height < 8 {
		return styleMuted.Render("Terminal too small")
	}

	pagesOuterW := max(24, min(34, width*28/100))
	leftOuterW := width - pagesOuterW

	inputOuterH := 3
	histOuterH := max(5, height-inputOuterH)

	// Left top: chat history viewport.
	histInnerW := leftOuterW - 2
	histInnerH := max(2, histOuterH-2)
	if histInnerW-2 != c.contentWidth && histInnerW > 20 {
		c.contentWidth = histInnerW - 2
		c.refreshHistory(false)
	}
	c.viewport.Width = histInnerW
	c.viewport.Height = max(1, histInnerH-1)

	hTitleStyle := stylePaneTitle
	hPaneStyle := stylePane
	if c.focus == focusChatHistory {
		hTitleStyle = stylePaneTitleFocused
		hPaneStyle = stylePaneFocused
	}
	histHeader := hTitleStyle.Render(fmt.Sprintf("Chat (%d)", len(c.entries)))
	histPane := hPaneStyle.
		Width(histInnerW).
		Height(histInnerH).
		Render(histHeader + "\n" + c.viewport.View())

	// Left bottom: chat input box.
	inputInnerW := leftOuterW - 2
	c.input.Width = max(10, inputInnerW-4)
	iPaneStyle := stylePane
	if c.focus == focusChatInput {
		iPaneStyle = stylePaneFocused
	}
	inputPane := iPaneStyle.
		Width(inputInnerW).
		Height(1).
		Render(c.input.View())

	leftCol := lipgloss.JoinVertical(lipgloss.Left, histPane, inputPane)

	// Right column: Pages used.
	pagesInnerW := pagesOuterW - 2
	pagesInnerH := height - 2
	pTitleStyle := stylePaneTitle
	pPaneStyle := stylePane
	if c.focus == focusChatPages {
		pTitleStyle = stylePaneTitleFocused
		pPaneStyle = stylePaneFocused
	}

	pages := c.activePages()
	var pLines []string
	pLines = append(pLines, pTitleStyle.Render(fmt.Sprintf("Pages Used (%d)", len(pages))))
	rowsH := max(1, pagesInnerH-1)
	if c.pagesCursor < c.pagesOffset {
		c.pagesOffset = c.pagesCursor
	}
	if c.pagesCursor >= c.pagesOffset+rowsH {
		c.pagesOffset = c.pagesCursor - rowsH + 1
	}

	if len(pages) == 0 {
		pLines = append(pLines, styleMuted.Render("  (run a query to see cited pages)"))
	} else {
		end := min(len(pages), c.pagesOffset+rowsH)
		for i := c.pagesOffset; i < end; i++ {
			row := truncateText(" "+pages[i], pagesInnerW)
			if pad := pagesInnerW - lipgloss.Width(row); pad > 0 {
				row += strings.Repeat(" ", pad)
			}
			switch {
			case i == c.pagesCursor && c.focus == focusChatPages:
				pLines = append(pLines, styleSelectedRow.Render(row))
			case i == c.pagesCursor:
				pLines = append(pLines, styleSelectedRowUnfocused.Render(row))
			default:
				pLines = append(pLines, styleSuccess.Render(row))
			}
		}
	}

	rightCol := pPaneStyle.
		Width(pagesInnerW).
		Height(pagesInnerH).
		Render(strings.Join(pLines, "\n"))

	return lipgloss.JoinHorizontal(lipgloss.Top, leftCol, rightCol)
}
