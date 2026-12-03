package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"wiki-engine/internal/wiki"
)

func cmdReview(ctx context.Context, newEngine func() (*wiki.Engine, error), args []string) error {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	maxPages := fs.Int("max-pages", wiki.MaxReviewPages, "maximum pages to review in one session")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"max-pages": true})); err != nil {
		return err
	}
	topic := strings.Join(fs.Args(), " ")

	eng, err := newEngine()
	if err != nil {
		return err
	}

	refs, err := eng.ReviewPick(ctx, topic, *maxPages)
	if err != nil {
		return err
	}
	if len(refs) == 0 {
		if topic == "" {
			fmt.Println("Không có page nào tới hạn hôm nay.")
		} else {
			fmt.Printf("Không có page nào tới hạn hôm nay trong chủ đề %q.\n", topic)
		}
		return nil
	}

	sess, err := eng.ReviewSession(ctx, refs)
	if err != nil {
		return err
	}

	fmt.Printf("\n%d page, %d thẻ. Trả lời từng thẻ, Enter để qua thẻ sau.\n", len(sess.Refs), len(sess.Cards))
	fmt.Print("Bỏ trống = không nhớ (0 điểm). Chấm điểm diễn ra một lần ở cuối phiên.\n\n")

	in := bufio.NewScanner(os.Stdin)
	answers := make([]string, len(sess.Cards))
	presented := 0
	lastPage := ""
	for i, c := range sess.Cards {
		if c.PageTitle != lastPage {
			fmt.Printf("── %s ──\n", c.PageTitle)
			lastPage = c.PageTitle
		}
		fmt.Printf("\n[%d/%d] %s\n> ", i+1, len(sess.Cards), c.Question)
		if !in.Scan() {
			// Ctrl-D: the remaining cards stay empty and score 0.
			fmt.Println()
			break
		}
		answers[i] = strings.TrimSpace(in.Text())
		presented = i + 1
	}
	if err := in.Err(); err != nil {
		return fmt.Errorf("read answer: %w", err)
	}

	// Grading is one network call at the very end of the session: failing it
	// must not throw away every answer the learner just typed.
	var scores []wiki.CardScore
	for {
		scores, err = eng.ReviewGrade(ctx, sess, answers)
		if err == nil {
			break
		}
		fmt.Fprintf(os.Stderr, "\nChấm điểm lỗi: %v\n", err)
		fmt.Print("Enter để chấm lại, Ctrl-D để bỏ phiên: ")
		if !in.Scan() {
			fmt.Println()
			return err
		}
	}

	fmt.Println("\n=== Kết quả ===")
	for i, c := range sess.Cards {
		fmt.Printf("\n[%d] %s\n", i+1, c.Question)
		fmt.Printf("  bạn:      %s\n", orDashCLI(answers[i]))
		fmt.Printf("  đáp án:   %s\n", c.Answer)
		fmt.Printf("  điểm:     %d/5\n", scores[i].Quality)
		if scores[i].Missing != "" {
			fmt.Printf("  còn thiếu: %s\n", scores[i].Missing)
		}
	}

	updated, err := eng.FinishSession(sess, answers, scores, presented)
	if err != nil {
		return err
	}

	fmt.Println("\n=== Lịch ôn tiếp ===")
	for _, ref := range sess.Refs {
		st, ok := updated[ref.Title]
		if !ok {
			continue
		}
		fmt.Printf("  %-45s %s  (%d ngày)\n", ref.Title, st.Due, st.IntervalDays)
	}
	return nil
}

func orDashCLI(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(bỏ trống)"
	}
	return s
}
