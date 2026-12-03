package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"

	"wiki-engine/internal/review"
	"wiki-engine/internal/wiki"
)

type reviewPhase int

const (
	// reviewIdle shows what is due and waits for the session to start.
	reviewIdle reviewPhase = iota
	// reviewAnswering walks the session's cards one by one.
	reviewAnswering
	// reviewResults shows the grades after the single grading call.
	reviewResults
)

type reviewState struct {
	phase reviewPhase

	due      []review.PageRef
	sourceOf map[string]string
	bySource map[string]int
	cursor   int

	// resultCursor selects a card in the results view, for score overrides.
	resultCursor int
	overridden   bool

	sess    wiki.Session
	answers []string
	scores  []wiki.CardScore
	updated map[string]review.PageState
	card    int
	showRef bool

	// lastErr is the last failure (card generation or grading), kept on screen
	// so a failed session shows what happened and which key retries it.
	lastErr string

	input     textinput.Model
	viewport  viewport.Model
	topic     textinput.Model
	editTopic bool
}

func newReviewState() reviewState {
	ti := textinput.New()
	ti.Placeholder = "Câu trả lời của bạn... (Enter: thẻ sau)"
	ti.Prompt = "> "
	ti.CharLimit = 1000

	tp := textinput.New()
	tp.Placeholder = "Chủ đề muốn ôn (bỏ trống = mọi page tới hạn)"
	tp.Prompt = "? "
	tp.CharLimit = 200

	return reviewState{
		input:    ti,
		topic:    tp,
		viewport: viewport.New(60, 20),
	}
}

// setDue stores the due list, ordered by source file then title so the left
// pane groups pages under the note they came from.
func (r *reviewState) setDue(due []review.PageRef, sourceOf map[string]string) {
	r.sourceOf = sourceOf
	r.bySource = make(map[string]int, len(sourceOf))
	for _, ref := range due {
		r.bySource[sourceOf[ref.RelPath]]++
	}

	r.due = append([]review.PageRef(nil), due...)
	sort.SliceStable(r.due, func(i, j int) bool {
		si, sj := sourceOf[r.due[i].RelPath], sourceOf[r.due[j].RelPath]
		if ci, cj := r.bySource[si], r.bySource[sj]; ci != cj {
			return ci > cj // biggest topic first
		}
		if si != sj {
			return si < sj
		}
		return r.due[i].Title < r.due[j].Title
	})
	if r.cursor >= len(r.due) {
		r.cursor = max(0, len(r.due)-1)
	}
}

// selected is the due page under the left-pane cursor.
func (r *reviewState) selected() (review.PageRef, bool) {
	if r.cursor < 0 || r.cursor >= len(r.due) {
		return review.PageRef{}, false
	}
	return r.due[r.cursor], true
}

// startSession switches to answering mode for a freshly generated session.
func (r *reviewState) startSession(sess wiki.Session) {
	r.sess = sess
	r.answers = make([]string, len(sess.Cards))
	r.scores = nil
	r.updated = nil
	r.card = 0
	r.showRef = false
	r.lastErr = ""
	r.phase = reviewAnswering
	r.input.SetValue("")
	r.input.Focus()
}

// commitAnswer stores the current answer and reports whether cards remain.
func (r *reviewState) commitAnswer() bool {
	if r.card < len(r.answers) {
		r.answers[r.card] = strings.TrimSpace(r.input.Value())
	}
	r.input.SetValue("")
	r.showRef = false
	if r.card < len(r.sess.Cards) {
		r.card++
	}
	return r.card < len(r.sess.Cards)
}

func (r *reviewState) currentCard() (wiki.Card, bool) {
	if r.card < 0 || r.card >= len(r.sess.Cards) {
		return wiki.Card{}, false
	}
	return r.sess.Cards[r.card], true
}

// setResults switches to the results view after grading.
func (r *reviewState) setResults(scores []wiki.CardScore, updated map[string]review.PageState) {
	r.scores = scores
	r.updated = updated
	r.phase = reviewResults
	r.resultCursor = 0
	r.overridden = false
	r.input.Blur()
	r.viewport.SetContent(r.resultsContent())
	r.viewport.GotoTop()
}

// refreshResults re-renders the results view, keeping the cursor visible.
func (r *reviewState) refreshResults() {
	r.viewport.SetContent(r.resultsContent())
}

// overrideScore replaces the model's quality for the card under the cursor.
// Returns false when there is nothing to override.
func (r *reviewState) overrideScore(key string) bool {
	q, err := strconv.Atoi(key)
	if err != nil || q < 1 || q > 4 {
		return false
	}
	if r.resultCursor < 0 || r.resultCursor >= len(r.scores) {
		return false
	}
	// Map the 1-4 keys onto the SuperMemo scale the same way Anki does:
	// again/hard/good/easy -> 0/3/4/5.
	scale := map[int]int{1: 0, 2: 3, 3: 4, 4: 5}
	r.scores[r.resultCursor].Quality = scale[q]
	r.scores[r.resultCursor].Missing = "điểm do bạn tự chấm lại"
	r.overridden = true
	return true
}

// cardPage is the wiki page of the card under the results cursor.
func (r *reviewState) cardPage() (review.PageRef, bool) {
	if r.resultCursor < 0 || r.resultCursor >= len(r.sess.Cards) {
		return review.PageRef{}, false
	}
	title := r.sess.Cards[r.resultCursor].PageTitle
	for _, ref := range r.sess.Refs {
		if ref.Title == title {
			return ref, true
		}
	}
	return review.PageRef{}, false
}

func (r *reviewState) resultsContent() string {
	var b strings.Builder
	total := 0
	for i, c := range r.sess.Cards {
		q := 0
		missing := ""
		if i < len(r.scores) {
			q = r.scores[i].Quality
			missing = r.scores[i].Missing
		}
		total += q

		style := styleError
		switch {
		case q >= 4:
			style = styleSuccess
		case q >= review.MinPassQuality:
			style = styleWarn
		}
		marker := "  "
		if i == r.resultCursor {
			marker = styleAccent.Render("> ")
		}
		fmt.Fprintf(&b, "%s%s %s\n", marker, style.Render(fmt.Sprintf("[%d/5]", q)), c.Question)
		fmt.Fprintf(&b, "   %s %s\n", styleMuted.Render("bạn:"), orDashTUI(r.answers[i]))
		fmt.Fprintf(&b, "   %s %s\n", styleMuted.Render("đáp án:"), c.Answer)
		if missing != "" {
			fmt.Fprintf(&b, "   %s %s\n", styleMuted.Render("còn thiếu:"), missing)
		}
		b.WriteString("\n")
	}

	if len(r.sess.Cards) > 0 {
		avg := float64(total) / float64(len(r.sess.Cards))
		fmt.Fprintf(&b, "%s %.1f/5 trên %d thẻ\n\n",
			stylePaneTitleFocused.Render("Trung bình:"), avg, len(r.sess.Cards))
	}

	b.WriteString(styleMuted.Render("j/k chọn thẻ · 1 again / 2 hard / 3 good / 4 easy để tự chấm lại · o mở page") + "\n\n")

	if len(r.updated) > 0 {
		title := "Lịch ôn tiếp"
		if r.overridden {
			title += " (đã tính lại theo điểm bạn chấm)"
		}
		b.WriteString(stylePaneTitleFocused.Render(title) + "\n")
		titles := make([]string, 0, len(r.updated))
		for t := range r.updated {
			titles = append(titles, t)
		}
		sort.Strings(titles)
		for _, t := range titles {
			st := r.updated[t]
			fmt.Fprintf(&b, "  %s  %s %s\n", t,
				styleAccent.Render(st.Due),
				styleMuted.Render(fmt.Sprintf("(%d ngày, ease %.2f)", st.IntervalDays, st.Ease)))
		}
	}
	return b.String()
}

func (r *reviewState) render(width, height int) string {
	if width < 40 || height < 8 {
		return styleMuted.Render("Terminal too small")
	}

	leftW := max(24, width/3)
	rightW := width - leftW - 2
	innerH := height - 2

	left := stylePane.Width(leftW).Height(innerH).Render(r.renderDue(leftW-2, innerH))

	var rightBody string
	switch r.phase {
	case reviewAnswering:
		rightBody = r.renderCard(rightW-2, innerH)
	case reviewResults:
		r.viewport.Width = rightW - 2
		r.viewport.Height = innerH
		rightBody = r.viewport.View()
	default:
		rightBody = r.renderIdle(rightW - 2)
	}
	right := stylePaneFocused.Width(rightW).Height(innerH).Render(rightBody)

	return lipgloss.JoinHorizontal(lipgloss.Top, left, right)
}

func (r *reviewState) renderDue(w, h int) string {
	var lines []string
	lines = append(lines, stylePaneTitle.Render("Due today")+"  "+
		styleAccent.Render(fmt.Sprintf("%d page", len(r.due))))
	lines = append(lines, styleMuted.Render(strings.Repeat("─", max(1, w))))

	if len(r.due) == 0 {
		lines = append(lines, styleSuccess.Render(" Không còn gì tới hạn."))
		return strings.Join(lines, "\n")
	}

	// Scroll so the cursor stays visible in a tall-but-finite pane.
	listH := max(1, h-2)
	start := 0
	if r.cursor >= listH {
		start = r.cursor - listH + 1
	}

	lastSource := ""
	for i := start; i < len(r.due) && len(lines) < h; i++ {
		ref := r.due[i]
		src := r.sourceOf[ref.RelPath]
		if src != lastSource {
			lastSource = src
			header := fmt.Sprintf(" %s (%d)", shortSource(src), r.bySource[src])
			lines = append(lines, styleDir.Render(truncateText(header, w)))
			if len(lines) >= h {
				break
			}
		}
		row := truncateText("   "+ref.Title, w)
		if pad := w - lipgloss.Width(row); pad > 0 {
			row += strings.Repeat(" ", pad)
		}
		if i == r.cursor {
			row = styleSelectedRow.Render(row)
		}
		lines = append(lines, row)
	}
	return strings.Join(lines, "\n")
}

func (r *reviewState) renderIdle(w int) string {
	var lines []string
	lines = append(lines, stylePaneTitleFocused.Render("Ôn lại kiến thức"))
	lines = append(lines, "")
	lines = append(lines, r.errorLines(w)...)
	if len(r.due) == 0 {
		lines = append(lines, styleSuccess.Render("Không có page nào tới hạn hôm nay."))
		lines = append(lines, "")
		lines = append(lines, styleMuted.Render("r: quét lại"))
		return strings.Join(lines, "\n")
	}

	lines = append(lines, fmt.Sprintf("%d page tới hạn. Mỗi phiên tối đa %d page.",
		len(r.due), wiki.MaxReviewPages))
	lines = append(lines, "")
	lines = append(lines, styleMuted.Render("Mỗi phiên: 1 lượt LLM sinh thẻ + 1 lượt gom chấm ở cuối"))
	lines = append(lines, styleMuted.Render("(đặt chủ đề thì thêm 1 lượt nữa để chọn page)."))
	lines = append(lines, "")
	if r.editTopic {
		lines = append(lines, styleAccent.Render("Chủ đề:"))
		lines = append(lines, r.topic.View())
		lines = append(lines, "")
		lines = append(lines, styleMuted.Render("Enter: bắt đầu · Esc: huỷ"))
	} else {
		if v := strings.TrimSpace(r.topic.Value()); v != "" {
			lines = append(lines, styleAccent.Render("Chủ đề: ")+v)
			lines = append(lines, "")
		}
		lines = append(lines, styleMuted.Render("s: bắt đầu phiên · t: đặt chủ đề · o: mở page · r: quét lại"))
	}
	return strings.Join(lines, "\n")
}

func (r *reviewState) renderCard(w, h int) string {
	card, ok := r.currentCard()
	if !ok {
		lines := []string{stylePaneTitleFocused.Render("Hết thẻ"), ""}
		lines = append(lines, r.errorLines(w)...)
		lines = append(lines, styleMuted.Render("Enter hoặc ctrl+s: chấm điểm lại · ctrl+x: huỷ job đang chạy"))
		return strings.Join(lines, "\n")
	}

	var lines []string
	lines = append(lines, stylePaneTitleFocused.Render(
		fmt.Sprintf("Thẻ %d/%d", r.card+1, len(r.sess.Cards)))+"  "+
		styleMuted.Render(card.PageTitle))
	lines = append(lines, styleMuted.Render(strings.Repeat("─", max(1, w))))
	lines = append(lines, "")
	lines = append(lines, r.errorLines(w)...)
	lines = append(lines, wrapText(card.Question, w)...)
	lines = append(lines, "")

	if r.showRef {
		lines = append(lines, styleWarn.Render("Đáp án tham chiếu:"))
		lines = append(lines, wrapText(card.Answer, w)...)
		lines = append(lines, "")
		lines = append(lines, styleMuted.Render("Xem trước đáp án vẫn phải tự trả lời; LLM chấm theo câu bạn gõ."))
		lines = append(lines, "")
	}

	used := len(lines) + 3
	for i := used; i < h; i++ {
		lines = append(lines, "")
	}
	lines = append(lines, r.input.View())
	lines = append(lines, styleMuted.Render("Enter: thẻ sau · ctrl+r: hiện đáp án · ctrl+s: kết phiên & chấm"))
	return strings.Join(lines, "\n")
}

// errorLines renders the last failure, wrapped, so the full message is readable
// instead of being truncated into the one-line status bar.
func (r *reviewState) errorLines(w int) []string {
	if r.lastErr == "" {
		return nil
	}
	lines := []string{styleError.Render("Lỗi:")}
	lines = append(lines, wrapText(r.lastErr, w)...)
	return append(lines, "")
}

func shortSource(src string) string {
	return strings.TrimPrefix(src, "10-raw/notes/")
}

func orDashTUI(s string) string {
	if strings.TrimSpace(s) == "" {
		return styleMuted.Render("(bỏ trống)")
	}
	return s
}

// wrapText breaks s into lines of at most w columns, splitting on spaces.
func wrapText(s string, w int) []string {
	if w < 8 {
		w = 8
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		line := ""
		for _, word := range strings.Fields(para) {
			switch {
			case line == "":
				line = word
			case lipgloss.Width(line)+1+lipgloss.Width(word) <= w:
				line += " " + word
			default:
				out = append(out, line)
				line = word
			}
		}
		out = append(out, line)
	}
	return out
}

// --------------------------------------------------------------- key handling

func (m *Model) handleReviewKey(key string) (tea.Model, tea.Cmd) {
	switch m.review.phase {
	// reviewAnswering is a text-input mode: isTextInputActive routes every key
	// to handleReviewTextInput, so it never reaches this switch.
	case reviewResults:
		switch key {
		case "j", "down":
			if m.review.resultCursor < len(m.review.sess.Cards)-1 {
				m.review.resultCursor++
			}
			m.review.refreshResults()
		case "k", "up":
			if m.review.resultCursor > 0 {
				m.review.resultCursor--
			}
			m.review.refreshResults()
		case "ctrl+d":
			m.review.viewport.HalfPageDown()
		case "ctrl+u":
			m.review.viewport.HalfPageUp()
		case "g":
			m.review.viewport.GotoTop()
		case "G":
			m.review.viewport.GotoBottom()
		case "1", "2", "3", "4":
			// Override what the model scored. SM-2 recomputes from the
			// session baseline, so overriding never double-advances a page.
			if !m.review.overrideScore(key) {
				return m, nil
			}
			return m, m.startReviewRegrade()
		case "o":
			if ref, ok := m.review.cardPage(); ok {
				m.jumpToRelPath(filepath.ToSlash(filepath.Join("20-wiki", ref.RelPath)))
			}
		case "s", "r":
			m.review.phase = reviewIdle
			return m, m.startReviewScan()
		}
		return m, nil
	}

	switch key {
	case "j", "down":
		if m.review.cursor < len(m.review.due)-1 {
			m.review.cursor++
		}
	case "k", "up":
		if m.review.cursor > 0 {
			m.review.cursor--
		}
	case "r":
		return m, m.startReviewScan()
	case "t":
		m.review.editTopic = true
		m.review.topic.Focus()
	case "o":
		if ref, ok := m.review.selected(); ok {
			m.jumpToRelPath(filepath.ToSlash(filepath.Join("20-wiki", ref.RelPath)))
		}
	case "s", "enter":
		if len(m.review.due) == 0 {
			m.notice = "không có page nào tới hạn"
			return m, nil
		}
		return m, m.startReviewSession()
	}
	return m, nil
}

func (m *Model) handleReviewTextInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.review.editTopic {
		switch key {
		case "esc":
			m.review.editTopic = false
			m.review.topic.Blur()
			return m, nil
		case "enter":
			m.review.editTopic = false
			m.review.topic.Blur()
			if len(m.review.due) == 0 && strings.TrimSpace(m.review.topic.Value()) == "" {
				return m, nil
			}
			return m, m.startReviewSession()
		}
		var cmd tea.Cmd
		m.review.topic, cmd = m.review.topic.Update(msg)
		return m, cmd
	}

	// Answering a card. Note: ctrl+x cannot be used here, it is reserved
	// globally for cancelling the running job before key routing happens.
	switch key {
	case "ctrl+r":
		m.review.showRef = !m.review.showRef
		return m, nil
	case "ctrl+s":
		m.review.commitAnswer()
		return m, m.startReviewGrade()
	case "enter":
		if more := m.review.commitAnswer(); !more {
			return m, m.startReviewGrade()
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.review.input, cmd = m.review.input.Update(msg)
	return m, cmd
}

// ------------------------------------------------------------------- commands

// startReviewScan refreshes the due list. It never calls the LLM.
func (m *Model) startReviewScan() tea.Cmd {
	return func() tea.Msg {
		due, sourceOf, err := m.engine.ReviewDue()
		return reviewScanMsg{due: due, sourceOf: sourceOf, err: err}
	}
}

// startReviewSession spends the session's first LLM call: card generation.
func (m *Model) startReviewSession() tea.Cmd {
	topic := strings.TrimSpace(m.review.topic.Value())
	m.review.lastErr = ""
	return m.startJob("review: sinh thẻ", false, func(ctx context.Context, ch chan<- tea.Msg) (string, error) {
		refs, err := m.engine.ReviewPick(ctx, topic, wiki.MaxReviewPages)
		if err != nil {
			return "", err
		}
		if len(refs) == 0 {
			ch <- reviewSessionMsg{err: errNoPagesDue}
			return "không có page nào tới hạn", nil
		}
		sess, err := m.engine.ReviewSession(ctx, refs)
		ch <- reviewSessionMsg{sess: sess, err: err}
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%d page, %d thẻ", len(sess.Refs), len(sess.Cards)), nil
	})
}

// startReviewGrade spends the session's second LLM call: one batched grading
// request for every answer, then persists the schedule. presented is how many
// cards the learner actually saw, so ending early cannot penalise pages that
// were never asked about.
func (m *Model) startReviewGrade() tea.Cmd {
	sess := m.review.sess
	answers := append([]string(nil), m.review.answers...)
	presented := m.review.card
	m.review.lastErr = ""
	return m.startJob("review: chấm điểm", false, func(ctx context.Context, ch chan<- tea.Msg) (string, error) {
		scores, err := m.engine.ReviewGrade(ctx, sess, answers)
		if err != nil {
			ch <- reviewGradedMsg{err: err}
			return "", err
		}
		updated, err := m.engine.FinishSession(sess, answers, scores, presented)
		ch <- reviewGradedMsg{scores: scores, updated: updated, err: err}
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("đã chấm %d thẻ, cập nhật %d page", len(scores), len(updated)), nil
	})
}

// startReviewRegrade re-applies SM-2 with the overridden scores. It calls no
// LLM: FinishSession grades from the session baseline, so this is idempotent.
func (m *Model) startReviewRegrade() tea.Cmd {
	sess := m.review.sess
	answers := append([]string(nil), m.review.answers...)
	scores := append([]wiki.CardScore(nil), m.review.scores...)
	presented := len(sess.Cards)
	if m.review.card < presented {
		presented = m.review.card
	}
	return func() tea.Msg {
		updated, err := m.engine.FinishSession(sess, answers, scores, presented)
		return reviewGradedMsg{scores: scores, updated: updated, err: err, regrade: true}
	}
}

var errNoPagesDue = errors.New("không có page nào tới hạn hôm nay")
