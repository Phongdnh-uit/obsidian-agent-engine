package tui

import (
	"strings"
	"sync"

	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/lipgloss"
)

// Adaptive ANSI-16 palette so the TUI naturally matches the user's terminal colorscheme.
var (
	colorAccent  = lipgloss.Color("4") // blue
	colorCyan    = lipgloss.Color("6") // cyan
	colorGreen   = lipgloss.Color("2") // green
	colorYellow  = lipgloss.Color("3") // yellow
	colorRed     = lipgloss.Color("1") // red
	colorMuted   = lipgloss.Color("8") // bright black / gray
	colorText    = lipgloss.Color("7") // white / foreground
	colorMagenta = lipgloss.Color("5") // magenta
)

var (
	styleActiveTab = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("0")).
			Background(colorAccent).
			Padding(0, 1)

	styleInactiveTab = lipgloss.NewStyle().
				Foreground(colorMuted).
				Padding(0, 1)

	styleHeaderBrand = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorCyan).
				Padding(0, 1)

	styleHeaderMeta = lipgloss.NewStyle().
			Foreground(colorMuted).
			Padding(0, 1)

	stylePane = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorMuted)

	stylePaneFocused = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colorAccent)

	stylePaneTitle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorText)

	stylePaneTitleFocused = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorAccent)

	styleSelectedRow = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("0")).
				Background(colorAccent)

	styleSelectedRowUnfocused = lipgloss.NewStyle().
					Bold(true).
					Foreground(colorAccent)

	styleDir     = lipgloss.NewStyle().Bold(true).Foreground(colorCyan)
	styleMuted   = lipgloss.NewStyle().Foreground(colorMuted)
	styleSuccess = lipgloss.NewStyle().Foreground(colorGreen)
	styleWarn    = lipgloss.NewStyle().Foreground(colorYellow)
	styleError   = lipgloss.NewStyle().Foreground(colorRed)
	styleAccent  = lipgloss.NewStyle().Foreground(colorAccent)
	styleMagenta = lipgloss.NewStyle().Foreground(colorMagenta)

	styleStatusBar = lipgloss.NewStyle().
			Foreground(colorText).
			Padding(0, 1)

	styleModal = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorYellow).
			Padding(1, 2)

	styleHelpModal = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorAccent).
			Padding(1, 2)
)

var (
	mdMu            sync.Mutex
	mdStyleName     = "dark"
	mdRendererCache = make(map[int]*glamour.TermRenderer)
)

// initMarkdownStyle detects dark/light terminal background once before
// Bubble Tea enters alt-screen mode, avoiding WithAutoStyle() falling back
// to plain "notty" inside a running TUI.
func initMarkdownStyle() {
	mdMu.Lock()
	defer mdMu.Unlock()
	if lipgloss.HasDarkBackground() {
		mdStyleName = "dark"
	} else {
		mdStyleName = "light"
	}
	mdRendererCache = make(map[int]*glamour.TermRenderer)
}

func getMarkdownRenderer(width int) (*glamour.TermRenderer, error) {
	if width < 20 {
		width = 20
	}
	mdMu.Lock()
	defer mdMu.Unlock()
	if r, ok := mdRendererCache[width]; ok {
		return r, nil
	}
	r, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(mdStyleName),
		glamour.WithWordWrap(width),
		glamour.WithEmoji(),
	)
	if err != nil {
		return nil, err
	}
	mdRendererCache[width] = r
	return r, nil
}

func renderMarkdown(md string, width int) string {
	md = strings.TrimSpace(md)
	if md == "" {
		return styleMuted.Render("(empty)")
	}
	r, err := getMarkdownRenderer(width)
	if err != nil {
		return md
	}
	out, err := r.Render(md)
	if err != nil {
		return md
	}
	return strings.Trim(out, "\n")
}

func truncateText(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}
