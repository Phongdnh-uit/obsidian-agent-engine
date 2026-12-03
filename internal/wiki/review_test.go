package wiki

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"wiki-engine/internal/llm"
	"wiki-engine/internal/parser"
	"wiki-engine/internal/review"
)

// seedReviewVault writes two pages plus index.md so pickPages has an index.
func seedReviewVault(t *testing.T, eng *Engine) {
	t.Helper()
	pages := []struct{ slug, title, body string }{
		{"transactional-propagation", "Transactional Propagation",
			"Propagation mặc định của @Transactional là REQUIRED."},
		{"first-level-cache", "First Level Cache",
			"Persistence context caches entities within one transaction."},
	}
	for _, p := range pages {
		meta := parser.Meta{}
		meta.Set("type", "concept")
		meta.Set("title", p.title)
		meta.Set("sources", []string{"10-raw/notes/spring-transactional.md"})
		path := filepath.Join(eng.Config.WikiDir(), "concepts", p.slug+".md")
		if err := parser.WritePage(path, meta, "# "+p.title+"\n\n"+p.body); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := eng.Reindex(true); err != nil {
		t.Fatal(err)
	}
}

// gradeLikeAModel is a deterministic stand-in for the grading model: it reads
// the batched prompt and scores each card by comparing the learner answer to
// the reference answer, so the fake stays correct whatever order cards arrive in.
func gradeLikeAModel(prompt string) string {
	var out []CardScore
	for _, block := range strings.Split(prompt, "\n\n---\n\n") {
		var idx int
		var ref, ans string
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "index: "):
				idx, _ = strconv.Atoi(strings.TrimPrefix(line, "index: "))
			case strings.HasPrefix(line, "reference answer: "):
				ref = strings.TrimPrefix(line, "reference answer: ")
			case strings.HasPrefix(line, "learner answer: "):
				ans = strings.TrimPrefix(line, "learner answer: ")
			}
		}
		score := CardScore{Index: idx}
		switch {
		case strings.TrimSpace(ans) == "":
			score.Quality = 0
			score.Missing = "không trả lời"
		case strings.EqualFold(strings.TrimSpace(ans), strings.TrimSpace(ref)):
			score.Quality = 5
		default:
			score.Quality = 3
			score.Missing = "thiếu so với " + ref
		}
		out = append(out, score)
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func cardsJSON(t *testing.T, cards []Card) string {
	t.Helper()
	b, err := json.Marshal(cards)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// AC1 + AC2 + AC3 + AC4 + AC5: a whole session, end to end, with exactly two
// LLM calls for generating and grading.
func TestReviewSessionEndToEnd(t *testing.T) {
	var makeCalls, gradeCalls, pickCalls int
	client := &fakeLLM{
		model: "fake-model",
		fn: func(req llm.Request) (string, error) {
			switch {
			case strings.Contains(req.System, "You write recall questions"):
				makeCalls++
				return "```json\n" + cardsJSON(t, []Card{
					{PageTitle: "Transactional Propagation", Question: "Propagation mặc định?", Answer: "REQUIRED"},
					{PageTitle: "Transactional Propagation", Question: "Proxy làm gì?", Answer: "Mở transaction trước khi chạy method"},
					{PageTitle: "First Level Cache", Question: "Cache sống trong phạm vi nào?", Answer: "Một transaction"},
				}) + "\n```", nil
			case strings.Contains(req.System, "You grade a learner"):
				gradeCalls++
				return gradeLikeAModel(req.Prompt), nil
			case strings.Contains(req.Prompt, "Pick the"):
				pickCalls++
				return "Transactional Propagation\nFirst Level Cache\n", nil
			}
			return "", nil
		},
	}

	eng := newTestEngine(t, client)
	seedReviewVault(t, eng)
	ctx := context.Background()

	// AC1: no topic -> every page due today (both are new, so both are due).
	refs, err := eng.ReviewPick(ctx, "", MaxReviewPages)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 {
		t.Fatalf("ReviewPick returned %d pages, want 2", len(refs))
	}
	if pickCalls != 0 {
		t.Errorf("an empty topic must not call the LLM, got %d calls", pickCalls)
	}

	// AC2: one generation call covers every page.
	sess, err := eng.ReviewSession(ctx, refs)
	if err != nil {
		t.Fatal(err)
	}
	if makeCalls != 1 {
		t.Errorf("card generation used %d LLM calls, want exactly 1", makeCalls)
	}
	if len(sess.Cards) != 3 {
		t.Fatalf("got %d cards, want 3", len(sess.Cards))
	}
	// Cards are grouped by the page order ReviewPick returned, so all of one
	// page's cards are adjacent.
	if sess.Cards[0].PageTitle != sess.Refs[0].Title {
		t.Errorf("cards are not grouped by page order: %+v", sess.Cards)
	}
	for i := 1; i < len(sess.Cards); i++ {
		if sess.Cards[i].PageTitle == sess.Cards[0].PageTitle &&
			sess.Cards[i-1].PageTitle != sess.Cards[0].PageTitle {
			t.Errorf("cards of one page are not adjacent: %+v", sess.Cards)
		}
	}

	// AC3: one grading call covers every answer. Answers are positional, so
	// build them from the session's own card order, not the model's.
	answerFor := map[string]string{
		"Propagation mặc định?":         "REQUIRED",
		"Proxy làm gì?":                 "nó bọc service lại",
		"Cache sống trong phạm vi nào?": "",
	}
	answers := make([]string, len(sess.Cards))
	grade := map[string]int{}
	for i, c := range sess.Cards {
		answers[i] = answerFor[c.Question]
		grade[c.Question] = i
	}
	scores, err := eng.ReviewGrade(ctx, sess, answers)
	if err != nil {
		t.Fatal(err)
	}
	if gradeCalls != 1 {
		t.Errorf("grading used %d LLM calls, want exactly 1", gradeCalls)
	}
	if got := scores[grade["Propagation mặc định?"]].Quality; got != 5 {
		t.Errorf("quality for the correct answer = %d, want 5", got)
	}
	if got := scores[grade["Cache sống trong phạm vi nào?"]].Quality; got != 0 {
		t.Errorf("a blank answer must score 0, got %d", got)
	}

	// AC4: SM-2 writes per page, using the average of that page's cards.
	updated, err := eng.FinishSession(sess, answers, scores, len(sess.Cards))
	if err != nil {
		t.Fatal(err)
	}
	// Transactional Propagation gets the average of its two cards, so it
	// advances; First Level Cache was blank, so it resets.
	tp, ok := updated["Transactional Propagation"]
	if !ok {
		t.Fatal("Transactional Propagation missing from updated state")
	}
	if tp.Reps != 1 || tp.IntervalDays != 1 || tp.Due != "2026-12-02" {
		t.Errorf("Transactional Propagation = %+v, want reps 1, 1 day, due 2026-12-02", tp)
	}
	flc := updated["First Level Cache"]
	if flc.Reps != 0 || flc.IntervalDays != 1 {
		t.Errorf("First Level Cache = %+v, want reset to 1 day", flc)
	}

	st, err := review.Load(eng.Config.ReviewStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Pages) != 2 {
		t.Fatalf("state.json holds %d pages, want 2", len(st.Pages))
	}

	// AC5: the session's cards are readable Markdown under 30-review/cards/.
	// Named after RelPath, not Title, so two titles cannot collide.
	cardFile := filepath.Join(eng.Config.ReviewCardsDir(), "concepts-transactional-propagation.md")
	data, err := os.ReadFile(cardFile)
	if err != nil {
		t.Fatalf("session cards not written: %v", err)
	}
	body := string(data)
	for _, want := range []string{"Propagation mặc định?", "REQUIRED", "Điểm: 5/5", "Proxy làm gì?", "Điểm: 3/5"} {
		if !strings.Contains(body, want) {
			t.Errorf("card file missing %q:\n%s", want, body)
		}
	}
}

// AC1: a topic narrows the pages, but cannot pull in a page that is not due.
func TestReviewPickTopicRespectsSchedule(t *testing.T) {
	client := &fakeLLM{
		model: "fake-model",
		fn: func(req llm.Request) (string, error) {
			if strings.Contains(req.Prompt, "Pick the") {
				return "Transactional Propagation\nFirst Level Cache\n", nil
			}
			return "", nil
		},
	}
	eng := newTestEngine(t, client)
	seedReviewVault(t, eng)

	// Park First Level Cache far in the future; it must not come back.
	st, err := review.Load(eng.Config.ReviewStatePath())
	if err != nil {
		t.Fatal(err)
	}
	st.Set(review.PageState{
		RelPath:      "concepts/first-level-cache.md",
		Title:        "First Level Cache",
		Reps:         3,
		Ease:         2.5,
		IntervalDays: 30,
		Due:          "2027-06-01",
	})
	if err := st.Save(eng.Config.ReviewStatePath()); err != nil {
		t.Fatal(err)
	}

	refs, err := eng.ReviewPick(context.Background(), "transaction và cache", MaxReviewPages)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0].Title != "Transactional Propagation" {
		t.Fatalf("ReviewPick = %+v, want only the due page", refs)
	}
}

// A malformed card must be dropped without killing the session.
func TestReviewSessionDropsBadCards(t *testing.T) {
	client := &fakeLLM{
		model: "fake-model",
		fn: func(req llm.Request) (string, error) {
			if strings.Contains(req.System, "You write recall questions") {
				return `[{"page":"Transactional Propagation","question":"Propagation mặc định?","answer":"REQUIRED"},
				         {"page":"Transactional Propagation","question":"","answer":"trống câu hỏi"},
				         {"page":"Không Tồn Tại","question":"page lạ","answer":"x"},
				         {"page":"transactional propagation","question":"lệch hoa thường?","answer":"vẫn nhận"}]`, nil
			}
			return "", nil
		},
	}
	eng := newTestEngine(t, client)
	seedReviewVault(t, eng)

	refs := []review.PageRef{{RelPath: "concepts/transactional-propagation.md", Title: "Transactional Propagation"}}
	sess, err := eng.ReviewSession(context.Background(), refs)
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.Cards) != 2 {
		t.Fatalf("got %d cards, want 2 (blank question and unknown page dropped): %+v", len(sess.Cards), sess.Cards)
	}
	if len(sess.Refs) != 1 {
		t.Fatalf("got %d refs, want 1", len(sess.Refs))
	}
}

// AC3: a card the model forgets to grade scores 0, never silently passes.
func TestReviewGradeFillsMissingScores(t *testing.T) {
	client := &fakeLLM{
		model: "fake-model",
		fn: func(req llm.Request) (string, error) {
			if strings.Contains(req.System, "You grade a learner") {
				// Only grades card 0 of 2.
				return `[{"index":0,"quality":5,"missing":""}]`, nil
			}
			return "", nil
		},
	}
	eng := newTestEngine(t, client)
	sess := Session{
		Refs: []review.PageRef{{RelPath: "concepts/a.md", Title: "A"}},
		Cards: []Card{
			{PageTitle: "A", Question: "q1", Answer: "a1"},
			{PageTitle: "A", Question: "q2", Answer: "a2"},
		},
	}
	scores, err := eng.ReviewGrade(context.Background(), sess, []string{"a1", "a2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(scores) != 2 {
		t.Fatalf("got %d scores, want 2", len(scores))
	}
	if scores[1].Quality != 0 {
		t.Errorf("ungraded card = %d, want 0", scores[1].Quality)
	}
}

// AC6: the review layer is invisible to the wiki graph.
func TestReviewLayerInvisibleToGraph(t *testing.T) {
	eng := newTestEngine(t, &fakeLLM{model: "fake-model", fn: func(llm.Request) (string, error) { return "", nil }})
	seedReviewVault(t, eng)

	before, err := eng.Lint(false)
	if err != nil {
		t.Fatal(err)
	}
	countBefore, err := eng.Reindex(true)
	if err != nil {
		t.Fatal(err)
	}

	// Write a review layer that would be noisy if it were scanned: a page-like
	// file with frontmatter and a [[link]] to a page that does not exist.
	meta := parser.Meta{}
	meta.Set("type", "review")
	meta.Set("title", "Transactional Propagation")
	cardPath := filepath.Join(eng.Config.ReviewCardsDir(), "transactional-propagation.md")
	if err := parser.WritePage(cardPath, meta, "# Ôn tập\n\nXem [[Page Không Tồn Tại]]."); err != nil {
		t.Fatal(err)
	}
	st := &review.State{Pages: map[string]review.PageState{}}
	if err := st.Save(eng.Config.ReviewStatePath()); err != nil {
		t.Fatal(err)
	}

	after, err := eng.Lint(false)
	if err != nil {
		t.Fatal(err)
	}
	if after.Total != before.Total || after.Links != before.Links ||
		len(after.Orphans) != len(before.Orphans) || len(after.Broken) != len(before.Broken) {
		t.Fatalf("30-review/ changed lint: before %d/%d/%d/%d, after %d/%d/%d/%d",
			before.Total, before.Links, len(before.Orphans), len(before.Broken),
			after.Total, after.Links, len(after.Orphans), len(after.Broken))
	}

	countAfter, err := eng.Reindex(true)
	if err != nil {
		t.Fatal(err)
	}
	if countAfter != countBefore {
		t.Fatalf("reindex counted %d pages after adding 30-review/, want %d", countAfter, countBefore)
	}
	indexBody, err := os.ReadFile(eng.Config.IndexPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(indexBody), "30-review") {
		t.Error("index.md must not reference the review layer")
	}
}

// Ending a session early must not touch pages whose cards were never shown:
// they would otherwise be scored 0 for a question nobody asked.
func TestFinishSessionSkipsUnseenPages(t *testing.T) {
	client := &fakeLLM{model: "fake-model", fn: func(req llm.Request) (string, error) {
		if strings.Contains(req.System, "You write recall questions") {
			return cardsJSON(t, []Card{
				{PageTitle: "Transactional Propagation", Question: "q1", Answer: "a1"},
				{PageTitle: "Transactional Propagation", Question: "q2", Answer: "a2"},
				{PageTitle: "First Level Cache", Question: "q3", Answer: "a3"},
			}), nil
		}
		if strings.Contains(req.System, "You grade a learner") {
			return gradeLikeAModel(req.Prompt), nil
		}
		return "", nil
	}}
	eng := newTestEngine(t, client)
	seedReviewVault(t, eng)
	ctx := context.Background()

	refs := []review.PageRef{
		{RelPath: "concepts/transactional-propagation.md", Title: "Transactional Propagation"},
		{RelPath: "concepts/first-level-cache.md", Title: "First Level Cache"},
	}
	sess, err := eng.ReviewSession(ctx, refs)
	if err != nil {
		t.Fatal(err)
	}

	// Only the first card was actually answered before quitting.
	answers := make([]string, len(sess.Cards))
	answers[0] = sess.Cards[0].Answer
	scores, err := eng.ReviewGrade(ctx, sess, answers)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := eng.FinishSession(sess, answers, scores, 1)
	if err != nil {
		t.Fatal(err)
	}

	if len(updated) != 1 {
		t.Fatalf("updated %d pages, want only the one whose card was shown: %v", len(updated), updated)
	}
	shown := sess.Cards[0].PageTitle
	if _, ok := updated[shown]; !ok {
		t.Fatalf("page %q was answered but not scheduled", shown)
	}

	st, err := review.Load(eng.Config.ReviewStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Pages) != 1 {
		t.Fatalf("state.json holds %d pages, want 1", len(st.Pages))
	}

	// presented == 0 must change nothing at all.
	if got, err := eng.FinishSession(sess, answers, scores, 0); err != nil || len(got) != 0 {
		t.Fatalf("FinishSession(presented=0) = %v, %v; want no updates", got, err)
	}
}

// Grading the same session twice must apply one SM-2 step, not two: the TUI
// retries after a failed write, and overriding a score re-runs grading.
func TestFinishSessionIsIdempotent(t *testing.T) {
	client := &fakeLLM{model: "fake-model", fn: func(req llm.Request) (string, error) {
		if strings.Contains(req.System, "You write recall questions") {
			return cardsJSON(t, []Card{
				{PageTitle: "Transactional Propagation", Question: "q1", Answer: "a1"},
			}), nil
		}
		return "", nil
	}}
	eng := newTestEngine(t, client)
	seedReviewVault(t, eng)

	refs := []review.PageRef{{RelPath: "concepts/transactional-propagation.md", Title: "Transactional Propagation"}}
	sess, err := eng.ReviewSession(context.Background(), refs)
	if err != nil {
		t.Fatal(err)
	}
	answers := []string{"a1"}
	scores := []CardScore{{Index: 0, Quality: 5}}

	first, err := eng.FinishSession(sess, answers, scores, 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := eng.FinishSession(sess, answers, scores, 1)
	if err != nil {
		t.Fatal(err)
	}

	a, b := first["Transactional Propagation"], second["Transactional Propagation"]
	if a.Reps != b.Reps || a.IntervalDays != b.IntervalDays || a.Due != b.Due || a.Ease != b.Ease {
		t.Fatalf("second grading advanced the schedule again:\nfirst  %+v\nsecond %+v", a, b)
	}
	if b.Reps != 1 {
		t.Errorf("Reps = %d after grading one session twice, want 1", b.Reps)
	}
}

// One malformed element must not cost the whole session.
func TestReviewParsesPartiallyBadJSON(t *testing.T) {
	client := &fakeLLM{model: "fake-model", fn: func(req llm.Request) (string, error) {
		if strings.Contains(req.System, "You write recall questions") {
			// Second element has a numeric question: wrong type, not wrong JSON.
			return `[{"page":"Transactional Propagation","question":"q1","answer":"a1"},
			         {"page":"Transactional Propagation","question":42,"answer":"a2"},
			         {"page":"Transactional Propagation","question":"q3","answer":"a3"}]`, nil
		}
		if strings.Contains(req.System, "You grade a learner") {
			// Middle score has quality as a string.
			return `[{"index":0,"quality":5},{"index":1,"quality":"4"}]`, nil
		}
		return "", nil
	}}
	eng := newTestEngine(t, client)
	seedReviewVault(t, eng)
	ctx := context.Background()

	refs := []review.PageRef{{RelPath: "concepts/transactional-propagation.md", Title: "Transactional Propagation"}}
	sess, err := eng.ReviewSession(ctx, refs)
	if err != nil {
		t.Fatalf("one bad card killed the session: %v", err)
	}
	if len(sess.Cards) != 2 {
		t.Fatalf("got %d cards, want 2 usable ones", len(sess.Cards))
	}

	scores, err := eng.ReviewGrade(ctx, sess, []string{"a1", "a3"})
	if err != nil {
		t.Fatalf("one bad score killed the grading: %v", err)
	}
	if scores[0].Quality != 5 {
		t.Errorf("scores[0] = %d, want 5", scores[0].Quality)
	}
	if scores[1].Quality != 0 {
		t.Errorf("undecodable score should fall back to 0, got %d", scores[1].Quality)
	}
}

// A response that grades no card at all must fail loudly instead of resetting
// every page in the session to quality 0.
func TestReviewGradeRejectsOffByOneIndices(t *testing.T) {
	client := &fakeLLM{model: "fake-model", fn: func(req llm.Request) (string, error) {
		if strings.Contains(req.System, "You grade a learner") {
			// 1-based indices for a 2-card session: 1 maps, 2 does not.
			return `[{"index":7,"quality":5},{"index":8,"quality":5}]`, nil
		}
		return "", nil
	}}
	eng := newTestEngine(t, client)
	sess := Session{
		Refs:  []review.PageRef{{RelPath: "concepts/a.md", Title: "A"}},
		Cards: []Card{{PageTitle: "A", Question: "q1", Answer: "a1"}, {PageTitle: "A", Question: "q2", Answer: "a2"}},
	}
	if _, err := eng.ReviewGrade(context.Background(), sess, []string{"a1", "a2"}); err == nil {
		t.Fatal("ReviewGrade accepted a response that graded no card")
	}
}

// Card files are named after RelPath, so two pages cannot overwrite each other
// just because their titles slug to the same thing.
func TestSessionCardFilesNamedByRelPath(t *testing.T) {
	eng := newTestEngine(t, &fakeLLM{model: "fake-model", fn: func(llm.Request) (string, error) { return "", nil }})
	sess := Session{
		Refs: []review.PageRef{
			{RelPath: "concepts/alpha.md", Title: "Tiếng Việt"},
			{RelPath: "entities/beta.md", Title: "Tiếng Việt!"},
		},
		Cards: []Card{
			{PageTitle: "Tiếng Việt", Question: "q1", Answer: "a1"},
			{PageTitle: "Tiếng Việt!", Question: "q2", Answer: "a2"},
		},
		Baseline: map[string]review.PageState{},
	}
	answers := []string{"a1", "a2"}
	scores := []CardScore{{Index: 0, Quality: 5}, {Index: 1, Quality: 5}}

	if _, err := eng.FinishSession(sess, answers, scores, 2); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"concepts-alpha.md", "entities-beta.md"} {
		if _, err := os.Stat(filepath.Join(eng.Config.ReviewCardsDir(), name)); err != nil {
			t.Errorf("expected card file %s: %v", name, err)
		}
	}
}
