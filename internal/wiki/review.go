package wiki

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"wiki-engine/internal/graph"
	"wiki-engine/internal/llm"
	"wiki-engine/internal/parser"
	"wiki-engine/internal/review"
)

// Card is one recall question generated for a page in this session.
type Card struct {
	PageTitle string `json:"page"`
	Question  string `json:"question"`
	Answer    string `json:"answer"`
}

// CardScore is the grade the model gave one answer.
type CardScore struct {
	Index   int    `json:"index"`
	Quality int    `json:"quality"`
	Missing string `json:"missing"`
}

// Session is one review sitting: the pages picked and the cards generated for
// them. Cards are regenerated every session, so they are never persisted as
// the source of truth; see internal/review for why scheduling is per page.
type Session struct {
	Refs  []review.PageRef
	Cards []Card

	// Baseline is each page's schedule as it stood BEFORE this session, keyed
	// by RelPath. Grading always starts from it, so re-grading a session (for
	// example after an overridden score, or after a failed write) applies one
	// SM-2 step and not two.
	Baseline map[string]review.PageState
}

// ReviewPick decides which pages to review. With an empty topic it returns
// every page due today; with a topic it asks the model to pick relevant pages
// from index.md and then keeps only those that are actually due, so a topic
// cannot drag forward pages the schedule says are still fresh.
func (e *Engine) ReviewPick(ctx context.Context, topic string, maxPages int) ([]review.PageRef, error) {
	if maxPages <= 0 {
		maxPages = MaxReviewPages
	}

	state, err := review.Load(e.Config.ReviewStatePath())
	if err != nil {
		return nil, err
	}

	var candidates []review.PageRef
	topic = strings.TrimSpace(topic)
	if topic == "" {
		g, err := graph.Build(e.Config.WikiDir())
		if err != nil {
			return nil, err
		}
		if len(g.Titles) == 0 {
			return nil, fmt.Errorf("wiki has no pages yet; run 'wiki ingest <source_file>' first")
		}
		candidates = refsFromTitles(g, sortedTitles(g))
	} else {
		// Ask for more than we need: the due filter below will thin the list.
		g, chosen, err := e.pickPages(ctx, topic, maxPages*3, "step 1/3")
		if err != nil {
			return nil, err
		}
		candidates = refsFromTitles(g, chosen)
	}

	due := state.Due(candidates, e.now())
	if len(due) == 0 {
		return nil, nil
	}
	if len(due) > maxPages {
		due = due[:maxPages]
	}
	return due, nil
}

// ReviewSession generates the session's cards in ONE LLM call for all pages.
func (e *Engine) ReviewSession(ctx context.Context, refs []review.PageRef) (Session, error) {
	if len(refs) == 0 {
		return Session{}, fmt.Errorf("no pages to review")
	}

	byTitle := make(map[string]review.PageRef, len(refs))
	parts := make([]string, 0, len(refs))
	budget := e.Config.MaxChars
	for _, ref := range refs {
		_, body, err := parser.ReadPage(filepath.Join(e.Config.WikiDir(), filepath.FromSlash(ref.RelPath)))
		if err != nil {
			return Session{}, err
		}
		// Cap each page, then stop once the whole prompt would exceed the
		// profile's MaxChars: one request carries every page's content.
		chunk := fmt.Sprintf("## %s\n%s",
			ref.Title, truncateRunes(strings.TrimSpace(body), ReviewMaxPageChars))
		if budget > 0 && len([]rune(chunk)) > budget && len(parts) > 0 {
			e.step("prompt budget reached, reviewing %d of %d pages", len(parts), len(refs))
			break
		}
		budget -= len([]rune(chunk))
		byTitle[ref.Title] = ref
		parts = append(parts, chunk)
	}

	e.step("step 2/3: making cards for %d pages (%s)", len(refs), e.LLM.Model())
	raw, err := e.LLM.Ask(ctx, llm.Request{
		System:      makeCardsSystemPrompt(),
		Prompt:      strings.Join(parts, "\n\n"),
		Think:       false,
		Temperature: ReviewTemperature,
	})
	if err != nil {
		return Session{}, fmt.Errorf("making cards failed: %w", err)
	}

	parsed, err := decodeLenient[Card](raw)
	if err != nil {
		return Session{}, fmt.Errorf("model returned invalid card JSON: %w\n%s", err, truncateRunes(raw, 400))
	}

	// Keep only cards that name a page in this session and carry both sides.
	// A malformed card is dropped; a malformed response is not a dead session.
	cards := make([]Card, 0, len(parsed))
	for _, c := range parsed {
		c.PageTitle = strings.TrimSpace(c.PageTitle)
		c.Question = strings.TrimSpace(c.Question)
		c.Answer = strings.TrimSpace(c.Answer)
		if c.Question == "" || c.Answer == "" {
			continue
		}
		ref, ok := byTitle[c.PageTitle]
		if !ok {
			if ref, ok = resolveRefTitle(byTitle, c.PageTitle); !ok {
				continue
			}
			c.PageTitle = ref.Title
		}
		cards = append(cards, c)
	}
	if len(cards) == 0 {
		return Session{}, fmt.Errorf("model produced no usable cards:\n%s", truncateRunes(raw, 400))
	}

	// Group cards by the page order we asked for, so the session reads page by page.
	order := make(map[string]int, len(refs))
	for i, ref := range refs {
		order[ref.Title] = i
	}
	sort.SliceStable(cards, func(i, j int) bool {
		return order[cards[i].PageTitle] < order[cards[j].PageTitle]
	})

	// Drop pages the model ignored: they were never actually reviewed.
	seen := make(map[string]bool, len(cards))
	for _, c := range cards {
		seen[c.PageTitle] = true
	}
	kept := make([]review.PageRef, 0, len(refs))
	for _, ref := range refs {
		if seen[ref.Title] {
			kept = append(kept, ref)
		}
	}

	state, err := review.Load(e.Config.ReviewStatePath())
	if err != nil {
		return Session{}, err
	}
	baseline := make(map[string]review.PageState, len(kept))
	for _, ref := range kept {
		baseline[ref.RelPath] = state.Get(ref)
	}

	return Session{Refs: kept, Cards: cards, Baseline: baseline}, nil
}

// ReviewGrade grades every answer of the session in ONE LLM call. answers is
// positional: answers[i] belongs to sess.Cards[i]. A card the model skips is
// scored 0, so a short response can never silently inflate the schedule.
func (e *Engine) ReviewGrade(ctx context.Context, sess Session, answers []string) ([]CardScore, error) {
	if len(sess.Cards) == 0 {
		return nil, fmt.Errorf("session has no cards")
	}
	if len(answers) != len(sess.Cards) {
		return nil, fmt.Errorf("got %d answers for %d cards", len(answers), len(sess.Cards))
	}

	parts := make([]string, 0, len(sess.Cards))
	for i, c := range sess.Cards {
		parts = append(parts, fmt.Sprintf(
			"index: %d\nquestion: %s\nreference answer: %s\nlearner answer: %s",
			i, c.Question, c.Answer, strings.TrimSpace(answers[i])))
	}

	e.step("step 3/3: grading %d answers (%s)", len(sess.Cards), e.LLM.Model())
	raw, err := e.LLM.Ask(ctx, llm.Request{
		System:      gradeCardsSystemPrompt,
		Prompt:      strings.Join(parts, "\n\n---\n\n"),
		Think:       false,
		Temperature: DefaultTemperature,
	})
	if err != nil {
		return nil, fmt.Errorf("grading failed: %w", err)
	}

	parsed, err := decodeLenient[CardScore](raw)
	if err != nil {
		return nil, fmt.Errorf("model returned invalid grade JSON: %w\n%s", err, truncateRunes(raw, 400))
	}

	scores := make([]CardScore, len(sess.Cards))
	for i := range scores {
		scores[i] = CardScore{Index: i}
	}
	mapped := 0
	for _, s := range parsed {
		if s.Index < 0 || s.Index >= len(scores) {
			continue
		}
		mapped++
		if s.Quality < 0 {
			s.Quality = 0
		}
		if s.Quality > review.MaxQuality {
			s.Quality = review.MaxQuality
		}
		scores[s.Index] = CardScore{Index: s.Index, Quality: s.Quality, Missing: strings.TrimSpace(s.Missing)}
	}
	// Refuse a response that lands on no card at all (for example 1-based
	// indices, or indices for a different session): scoring every card 0 would
	// silently reset the schedule of every page involved.
	if mapped == 0 {
		return nil, fmt.Errorf("model graded none of the %d cards; response:\n%s",
			len(sess.Cards), truncateRunes(raw, 400))
	}

	// An unanswered card is 0 regardless of what the model said.
	for i, a := range answers {
		if strings.TrimSpace(a) == "" {
			scores[i].Quality = 0
		}
	}
	return scores, nil
}

// decodeLenient parses a JSON array element by element, keeping what decodes
// and dropping what does not. A single malformed element (a quality sent as a
// string, a truncated last card) must not cost a whole session.
func decodeLenient[T any](raw string) ([]T, error) {
	var elems []json.RawMessage
	if err := json.Unmarshal([]byte(StripFence(raw)), &elems); err != nil {
		return nil, err
	}
	out := make([]T, 0, len(elems))
	for _, el := range elems {
		var v T
		if err := json.Unmarshal(el, &v); err != nil {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// FinishSession applies the session's scores: one SM-2 step per page using the
// average quality of that page's cards, then persists the cards and state.
//
// presented is how many of sess.Cards the learner actually saw, counted from
// the start. A page whose cards were never shown (the session ended early) is
// left untouched: scoring it 0 would punish the learner for a page they were
// never asked about.
//
// Grading starts from sess.Baseline, so calling FinishSession twice for one
// session — after an overridden score, or after a failed write — still applies
// exactly one SM-2 step.
func (e *Engine) FinishSession(sess Session, answers []string, scores []CardScore, presented int) (map[string]review.PageState, error) {
	if len(scores) != len(sess.Cards) {
		return nil, fmt.Errorf("got %d scores for %d cards", len(scores), len(sess.Cards))
	}
	if len(answers) != len(sess.Cards) {
		return nil, fmt.Errorf("got %d answers for %d cards", len(answers), len(sess.Cards))
	}
	if presented > len(sess.Cards) {
		presented = len(sess.Cards)
	}
	if presented <= 0 {
		return map[string]review.PageState{}, nil
	}

	// ponytail: quality is averaged per page because cards are regenerated each
	// session and have no stable id; to track which single fact you keep
	// forgetting, give cards stable ids and move SM-2 down to the card level.
	qualities := make(map[string][]int, len(sess.Refs))
	for i := 0; i < presented; i++ {
		qualities[sess.Cards[i].PageTitle] = append(qualities[sess.Cards[i].PageTitle], scores[i].Quality)
	}

	state, err := review.Load(e.Config.ReviewStatePath())
	if err != nil {
		return nil, err
	}

	updated := make(map[string]review.PageState, len(sess.Refs))
	for _, ref := range sess.Refs {
		qs, ok := qualities[ref.Title]
		if !ok {
			continue
		}
		base, ok := sess.Baseline[ref.RelPath]
		if !ok {
			base = state.Get(ref)
		}
		next := review.Grade(base, review.AverageQuality(qs), e.now())
		state.Set(next)
		updated[ref.Title] = next
	}

	// Cards first: if writing them fails the schedule is untouched, so the
	// session can be graded again without double-advancing anything.
	if err := e.saveSessionCards(sess, answers, scores, updated, presented); err != nil {
		return nil, err
	}
	if err := state.Save(e.Config.ReviewStatePath()); err != nil {
		return nil, err
	}

	titles := make([]string, 0, len(updated))
	for t, st := range updated {
		titles = append(titles, fmt.Sprintf("%s -> %s (+%dd)", t, st.Due, st.IntervalDays))
	}
	sort.Strings(titles)
	_ = e.AppendLog("review", fmt.Sprintf("%d pages, %d cards | %s",
		len(updated), len(sess.Cards), strings.Join(titles, ", ")))
	return updated, nil
}

// saveSessionCards writes one Markdown file per reviewed page into
// 30-review/cards/, overwriting the previous session's file for that page.
func (e *Engine) saveSessionCards(sess Session, answers []string, scores []CardScore, updated map[string]review.PageState, presented int) error {
	dir := e.Config.ReviewCardsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create cards dir %s: %w", dir, err)
	}

	byPage := make(map[string][]int, len(sess.Refs))
	for i := 0; i < presented && i < len(sess.Cards); i++ {
		byPage[sess.Cards[i].PageTitle] = append(byPage[sess.Cards[i].PageTitle], i)
	}

	for _, ref := range sess.Refs {
		idxs, ok := byPage[ref.Title]
		if !ok {
			continue
		}
		st := updated[ref.Title]

		meta := parser.Meta{}
		meta.Set("type", "review")
		meta.Set("title", ref.Title)
		meta.Set("reviewed", e.today())
		meta.Set("due", st.Due)
		meta.Set("page", "20-wiki/"+ref.RelPath)

		var b strings.Builder
		fmt.Fprintf(&b, "# %s — ôn ngày %s\n\n", ref.Title, e.today())
		fmt.Fprintf(&b, "> Lịch tiếp theo: %s (%d ngày, ease %.2f)\n\n", st.Due, st.IntervalDays, st.Ease)
		for n, i := range idxs {
			c := sess.Cards[i]
			fmt.Fprintf(&b, "## %d. %s\n\n", n+1, c.Question)
			fmt.Fprintf(&b, "- Đáp án tham chiếu: %s\n", c.Answer)
			fmt.Fprintf(&b, "- Bạn trả lời: %s\n", orDash(answers[i]))
			fmt.Fprintf(&b, "- Điểm: %d/5\n", scores[i].Quality)
			if scores[i].Missing != "" {
				fmt.Fprintf(&b, "- Còn thiếu: %s\n", scores[i].Missing)
			}
			b.WriteString("\n")
		}

		// Named after RelPath, not Title: RelPath is unique, while two titles
		// can share a slug (or both slug to "untitled" when non-ASCII).
		path := filepath.Join(dir, parser.Slug(strings.TrimSuffix(ref.RelPath, ".md"))+".md")
		if err := parser.WritePage(path, meta, strings.TrimRight(b.String(), "\n")); err != nil {
			return err
		}
	}
	return nil
}

// ReviewDue lists the pages due today together with each page's source file,
// for the TUI's due list. It never calls the LLM.
func (e *Engine) ReviewDue() ([]review.PageRef, map[string]string, error) {
	g, err := graph.Build(e.Config.WikiDir())
	if err != nil {
		return nil, nil, err
	}
	state, err := review.Load(e.Config.ReviewStatePath())
	if err != nil {
		return nil, nil, err
	}

	due := state.Due(refsFromTitles(g, sortedTitles(g)), e.now())
	sourceOf := make(map[string]string, len(due))
	for _, ref := range due {
		src := "(không rõ nguồn)"
		if pm, ok := g.Metas[ref.Title]; ok {
			if list := pm.Meta.GetList("sources"); len(list) > 0 {
				src = list[0]
			}
		}
		sourceOf[ref.RelPath] = src
	}
	return due, sourceOf, nil
}

func sortedTitles(g *graph.Graph) []string {
	titles := make([]string, 0, len(g.Titles))
	for t := range g.Titles {
		titles = append(titles, t)
	}
	sort.Strings(titles)
	return titles
}

func refsFromTitles(g *graph.Graph, titles []string) []review.PageRef {
	refs := make([]review.PageRef, 0, len(titles))
	for _, t := range titles {
		pm, ok := g.Metas[t]
		if !ok {
			continue
		}
		refs = append(refs, review.PageRef{RelPath: pm.RelPath, Title: t})
	}
	return refs
}

// resolveRefTitle matches a model-written page title to a session page,
// ignoring case, the same way graph.Resolve does for [[links]].
func resolveRefTitle(byTitle map[string]review.PageRef, name string) (review.PageRef, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	for title, ref := range byTitle {
		if strings.ToLower(title) == lower {
			return ref, true
		}
	}
	return review.PageRef{}, false
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(bỏ trống)"
	}
	return strings.TrimSpace(s)
}
