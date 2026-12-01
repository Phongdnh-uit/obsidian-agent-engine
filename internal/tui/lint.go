package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"wiki-engine/internal/graph"
)

type lintFilter int

const (
	lintFilterAll lintFilter = iota
	lintFilterOrphans
	lintFilterBroken
)

type lintItem struct {
	Kind      string // "orphan" or "broken"
	PageTitle string // the page to open (orphan page, or source page of broken link)
	Target    string // broken target title (when Kind == "broken")
	RelPath   string // path relative to vault/
}

type lintState struct {
	report graph.Report
	items  []lintItem
	filter lintFilter
	cursor int
	offset int
}

func newLintState() lintState {
	return lintState{}
}

func (l *lintState) update(g *graph.Graph) {
	if g == nil {
		l.report = graph.Report{}
		l.items = nil
		l.cursor = 0
		return
	}
	l.report = graph.Analyze(g)
	items := make([]lintItem, 0, len(l.report.Orphans)+len(l.report.Broken))

	for _, title := range l.report.Orphans {
		var rel string
		if pm, ok := g.Metas[title]; ok {
			rel = filepath.ToSlash(filepath.Join("20-wiki", pm.RelPath))
		}
		items = append(items, lintItem{
			Kind:      "orphan",
			PageTitle: title,
			RelPath:   rel,
		})
	}
	for _, b := range l.report.Broken {
		var rel string
		if pm, ok := g.Metas[b.Source]; ok {
			rel = filepath.ToSlash(filepath.Join("20-wiki", pm.RelPath))
		}
		items = append(items, lintItem{
			Kind:      "broken",
			PageTitle: b.Source,
			Target:    b.Target,
			RelPath:   rel,
		})
	}
	l.items = items
	l.clampCursor()
}

func (l *lintState) visible() []lintItem {
	if l.filter == lintFilterAll {
		return l.items
	}
	want := "orphan"
	if l.filter == lintFilterBroken {
		want = "broken"
	}
	out := make([]lintItem, 0, len(l.items))
	for _, it := range l.items {
		if it.Kind == want {
			out = append(out, it)
		}
	}
	return out
}

func (l *lintState) selected() *lintItem {
	vis := l.visible()
	if len(vis) == 0 || l.cursor < 0 || l.cursor >= len(vis) {
		return nil
	}
	return &vis[l.cursor]
}

func (l *lintState) setFilter(f lintFilter) {
	l.filter = f
	l.cursor = 0
	l.offset = 0
	l.clampCursor()
}

func (l *lintState) move(delta int) {
	vis := l.visible()
	if len(vis) == 0 {
		l.cursor = 0
		return
	}
	l.cursor += delta
	l.clampCursor()
}

func (l *lintState) top() {
	l.cursor = 0
	l.offset = 0
}

func (l *lintState) bottom() {
	vis := l.visible()
	if len(vis) > 0 {
		l.cursor = len(vis) - 1
	}
}

func (l *lintState) clampCursor() {
	vis := l.visible()
	if len(vis) == 0 {
		l.cursor = 0
		l.offset = 0
		return
	}
	if l.cursor < 0 {
		l.cursor = 0
	}
	if l.cursor >= len(vis) {
		l.cursor = len(vis) - 1
	}
}

func (l *lintState) render(width, height int) string {
	if width < 40 || height < 8 {
		return styleMuted.Render("Terminal too small")
	}

	innerW := width - 2
	innerH := height - 2

	stats := fmt.Sprintf(
		"Pages: %d   Links: %d   Orphans: %d   Broken: %d",
		l.report.Total, l.report.Links, len(l.report.Orphans), len(l.report.Broken),
	)

	filterLabel := func(f lintFilter, text string) string {
		if l.filter == f {
			return styleActiveTab.Render(text)
		}
		return styleInactiveTab.Render(text)
	}
	filterBar := strings.Join([]string{
		filterLabel(lintFilterAll, "a: All"),
		filterLabel(lintFilterOrphans, "o: Orphans"),
		filterLabel(lintFilterBroken, "b: Broken"),
		styleMuted.Render("  Enter: open in Browse · e: $EDITOR · r: rescan"),
	}, " ")

	var lines []string
	lines = append(lines, stylePaneTitleFocused.Render("Graph & Lint")+"   "+styleAccent.Render(stats))
	lines = append(lines, filterBar)
	lines = append(lines, styleMuted.Render(strings.Repeat("─", max(1, innerW))))

	vis := l.visible()
	listH := max(1, innerH-3)
	if l.cursor < l.offset {
		l.offset = l.cursor
	}
	if l.cursor >= l.offset+listH {
		l.offset = l.cursor - listH + 1
	}

	if len(vis) == 0 {
		if len(l.items) == 0 {
			lines = append(lines, styleSuccess.Render("  Graph is clean! No orphans or broken links."))
		} else {
			lines = append(lines, styleMuted.Render("  No issues in this filter."))
		}
	} else {
		end := min(len(vis), l.offset+listH)
		for i := l.offset; i < end; i++ {
			it := vis[i]
			var raw string
			if it.Kind == "orphan" {
				raw = fmt.Sprintf(" [orphan] %s", it.PageTitle)
			} else {
				raw = fmt.Sprintf(" [broken] [[%s]]  <-  %s", it.Target, it.PageTitle)
			}
			raw = truncateText(raw, innerW)
			if pad := innerW - lipgloss.Width(raw); pad > 0 {
				raw += strings.Repeat(" ", pad)
			}

			switch {
			case i == l.cursor:
				lines = append(lines, styleSelectedRow.Render(raw))
			case it.Kind == "orphan":
				lines = append(lines, styleWarn.Render(raw))
			default:
				lines = append(lines, styleError.Render(raw))
			}
		}
	}

	return stylePaneFocused.
		Width(innerW).
		Height(innerH).
		Render(strings.Join(lines, "\n"))
}
