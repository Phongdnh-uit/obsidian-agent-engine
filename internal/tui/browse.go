package tui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"

	"wiki-engine/internal/graph"
	"wiki-engine/internal/parser"
)

type browseFocus int

const (
	focusTree browseFocus = iota
	focusPreview
	focusLinks
)

type pageLink struct {
	Kind    string // "out" or "back"
	Title   string
	RelPath string // empty if broken link
}

type browseState struct {
	tree        *vaultTree
	filterInput textinput.Model
	filtering   bool
	focus       browseFocus

	preview     viewport.Model
	currentRel  string
	currentAbs  string
	currentBody string
	currentMeta parser.Meta

	links       []pageLink
	linksCursor int
	linksOffset int
	showLinks   bool

	previewWidth int
}

func newBrowseState(vaultDir string) browseState {
	ti := textinput.New()
	ti.Placeholder = "filter files or titles..."
	ti.Prompt = "/ "
	ti.CharLimit = 120

	return browseState{
		tree:        newVaultTree(vaultDir),
		filterInput: ti,
		focus:       focusTree,
		preview:     viewport.New(60, 20),
	}
}

func (b *browseState) openFile(absPath, relPath string, g *graph.Graph) {
	meta, body, err := parser.ReadPage(absPath)
	if err != nil {
		b.currentRel = relPath
		b.currentAbs = absPath
		b.currentBody = fmt.Sprintf("Failed to read %s: %v", relPath, err)
		b.currentMeta = parser.Meta{}
		b.links = nil
		b.refreshPreviewContent()
		return
	}
	b.currentRel = filepath.ToSlash(relPath)
	b.currentAbs = absPath
	b.currentMeta = meta
	b.currentBody = body
	b.linksCursor = 0
	b.linksOffset = 0
	b.links = collectPageLinks(meta, body, relPath, g)
	b.refreshPreviewContent()
	b.preview.GotoTop()
}

func (b *browseState) refreshPreviewContent() {
	if b.currentRel == "" {
		b.preview.SetContent(styleMuted.Render("Select a markdown file from the tree and press Enter to read."))
		return
	}
	w := b.previewWidth
	if w < 24 {
		w = 60
	}
	b.preview.SetContent(renderMarkdown(b.currentBody, w))
}

func collectPageLinks(meta parser.Meta, body, relPath string, g *graph.Graph) []pageLink {
	if g == nil {
		return nil
	}
	title := meta.Get("title")
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(relPath), ".md")
	}

	var result []pageLink
	seenOut := make(map[string]bool)
	for _, target := range parser.Links(body) {
		if seenOut[target] {
			continue
		}
		seenOut[target] = true
		var targetRel string
		if canonical, ok := g.Resolve(target); ok {
			targetRel = filepath.ToSlash(filepath.Join("20-wiki", g.Metas[canonical].RelPath))
		}
		result = append(result, pageLink{
			Kind:    "out",
			Title:   target,
			RelPath: targetRel,
		})
	}

	var backlinks []pageLink
	for srcTitle, targets := range g.Outgoing {
		if srcTitle == title {
			continue
		}
		for _, t := range targets {
			if canonical, ok := g.Resolve(t); ok && canonical == title {
				if pm, ok := g.Metas[srcTitle]; ok {
					backlinks = append(backlinks, pageLink{
						Kind:    "back",
						Title:   srcTitle,
						RelPath: filepath.ToSlash(filepath.Join("20-wiki", pm.RelPath)),
					})
				}
				break
			}
		}
	}
	sort.Slice(backlinks, func(i, j int) bool { return backlinks[i].Title < backlinks[j].Title })
	return append(result, backlinks...)
}

func (b *browseState) selectedLink() *pageLink {
	if len(b.links) == 0 || b.linksCursor < 0 || b.linksCursor >= len(b.links) {
		return nil
	}
	return &b.links[b.linksCursor]
}

func (b *browseState) moveLinks(delta int) {
	if len(b.links) == 0 {
		b.linksCursor = 0
		return
	}
	b.linksCursor += delta
	if b.linksCursor < 0 {
		b.linksCursor = 0
	}
	if b.linksCursor >= len(b.links) {
		b.linksCursor = len(b.links) - 1
	}
}

func (b *browseState) render(width, height int) string {
	if width < 40 || height < 8 {
		return styleMuted.Render("Terminal too small")
	}

	treeOuterW := max(28, min(38, width*30/100))
	rightOuterW := width - treeOuterW

	// Left pane: vault tree (+ optional filter input).
	treeInnerW := treeOuterW - 2
	treeInnerH := height - 2
	treeHeader := "Vault"
	if b.tree.filter != "" && !b.filtering {
		treeHeader = fmt.Sprintf("Vault [/%s]", b.tree.filter)
	}
	titleStyle := stylePaneTitle
	paneStyle := stylePane
	if b.focus == focusTree {
		titleStyle = stylePaneTitleFocused
		paneStyle = stylePaneFocused
	}

	var treeLines []string
	treeLines = append(treeLines, titleStyle.Render(truncateText(treeHeader, treeInnerW)))
	listHeight := treeInnerH - 1
	if b.filtering {
		b.filterInput.Width = max(10, treeInnerW-3)
		treeLines = append(treeLines, b.filterInput.View())
		listHeight--
	}

	vis := b.tree.Visible()
	if listHeight < 1 {
		listHeight = 1
	}
	b.tree.ensureVisible(listHeight)

	if len(vis) == 0 {
		treeLines = append(treeLines, styleMuted.Render("  (no matching files)"))
	} else {
		end := min(len(vis), b.tree.offset+listHeight)
		for i := b.tree.offset; i < end; i++ {
			n := vis[i]
			var label string
			if b.tree.filter != "" {
				label = "  " + n.RelPath
			} else {
				indent := strings.Repeat("  ", n.Depth)
				if n.IsDir {
					glyph := "▸ "
					if n.Expanded {
						glyph = "▾ "
					}
					label = indent + glyph + n.Name + "/"
				} else {
					label = indent + "  " + n.Name
				}
			}
			label = truncateText(label, treeInnerW)
			// Pad to inner width for clean highlight bar.
			pad := treeInnerW - lipgloss.Width(label)
			if pad > 0 {
				label += strings.Repeat(" ", pad)
			}

			switch {
			case i == b.tree.cursor && b.focus == focusTree:
				treeLines = append(treeLines, styleSelectedRow.Render(label))
			case i == b.tree.cursor:
				treeLines = append(treeLines, styleSelectedRowUnfocused.Render(label))
			case n.IsDir:
				treeLines = append(treeLines, styleDir.Render(label))
			default:
				treeLines = append(treeLines, label)
			}
		}
	}

	leftPane := paneStyle.
		Width(treeInnerW).
		Height(treeInnerH).
		Render(strings.Join(treeLines, "\n"))

	// Right side: Markdown preview + optional Links/Backlinks sub-pane.
	linksOuterH := 0
	if b.showLinks {
		linksOuterH = min(10, max(6, height/3))
	}
	previewOuterH := height - linksOuterH
	previewInnerW := rightOuterW - 2
	previewInnerH := max(3, previewOuterH-2)

	// Re-wrap markdown if width changed meaningfully.
	if previewInnerW-2 != b.previewWidth && previewInnerW > 20 {
		b.previewWidth = previewInnerW - 2
		b.refreshPreviewContent()
	}
	b.preview.Width = previewInnerW
	b.preview.Height = max(1, previewInnerH-1)

	previewTitle := "Preview"
	if b.currentRel != "" {
		pct := int(b.preview.ScrollPercent() * 100)
		linkHint := ""
		if len(b.links) > 0 {
			linkHint = fmt.Sprintf(" · %d links (o)", len(b.links))
		}
		previewTitle = fmt.Sprintf("%s  %d%%%s", b.currentRel, pct, linkHint)
	}
	pTitleStyle := stylePaneTitle
	pPaneStyle := stylePane
	if b.focus == focusPreview {
		pTitleStyle = stylePaneTitleFocused
		pPaneStyle = stylePaneFocused
	}
	previewContent := pTitleStyle.Render(truncateText(previewTitle, previewInnerW)) + "\n" + b.preview.View()
	rightPane := pPaneStyle.
		Width(previewInnerW).
		Height(previewInnerH).
		Render(previewContent)

	if b.showLinks {
		linksInnerW := rightOuterW - 2
		linksInnerH := max(2, linksOuterH-2)
		lTitleStyle := stylePaneTitle
		lPaneStyle := stylePane
		if b.focus == focusLinks {
			lTitleStyle = stylePaneTitleFocused
			lPaneStyle = stylePaneFocused
		}

		var lLines []string
		lLines = append(lLines, lTitleStyle.Render(fmt.Sprintf("Links & Backlinks (%d)  [Enter jump · o close]", len(b.links))))
		rowsH := max(1, linksInnerH-1)
		if b.linksCursor < b.linksOffset {
			b.linksOffset = b.linksCursor
		}
		if b.linksCursor >= b.linksOffset+rowsH {
			b.linksOffset = b.linksCursor - rowsH + 1
		}
		if len(b.links) == 0 {
			lLines = append(lLines, styleMuted.Render("  (no outgoing links or backlinks)"))
		} else {
			end := min(len(b.links), b.linksOffset+rowsH)
			for i := b.linksOffset; i < end; i++ {
				lnk := b.links[i]
				tag := "-> "
				if lnk.Kind == "back" {
					tag = "<- "
				}
				suffix := ""
				if lnk.RelPath == "" {
					suffix = " (broken)"
				}
				row := truncateText(" "+tag+lnk.Title+suffix, linksInnerW)
				if pad := linksInnerW - lipgloss.Width(row); pad > 0 {
					row += strings.Repeat(" ", pad)
				}
				switch {
				case i == b.linksCursor && b.focus == focusLinks:
					lLines = append(lLines, styleSelectedRow.Render(row))
				case i == b.linksCursor:
					lLines = append(lLines, styleSelectedRowUnfocused.Render(row))
				case lnk.RelPath == "":
					lLines = append(lLines, styleError.Render(row))
				case lnk.Kind == "back":
					lLines = append(lLines, styleSuccess.Render(row))
				default:
					lLines = append(lLines, row)
				}
			}
		}

		linksPane := lPaneStyle.
			Width(linksInnerW).
			Height(linksInnerH).
			Render(strings.Join(lLines, "\n"))
		rightPane = lipgloss.JoinVertical(lipgloss.Left, rightPane, linksPane)
	}

	return lipgloss.JoinHorizontal(lipgloss.Top, leftPane, rightPane)
}
