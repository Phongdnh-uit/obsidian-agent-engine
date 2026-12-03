package review

import (
	"path/filepath"
	"testing"
	"time"
)

var today = time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)

// AC4: a page recalled well stretches out; a forgotten page comes back tomorrow.
func TestGradeSchedule(t *testing.T) {
	cases := []struct {
		name         string
		in           PageState
		quality      int
		wantInterval int
		wantReps     int
		wantDue      string
	}{
		{"first pass", NewPageState(PageRef{RelPath: "concepts/a.md"}), 5, 1, 1, "2026-12-04"},
		{"second pass", PageState{Reps: 1, Ease: 2.5, IntervalDays: 1}, 4, 6, 2, "2026-12-09"},
		{"third pass multiplies", PageState{Reps: 2, Ease: 2.5, IntervalDays: 6}, 5, 16, 3, "2026-12-19"},
		// quality 3 lowers ease 2.0 -> 1.86 first, then 6 * 1.86 rounds to 11.
		{"barely recalled still advances", PageState{Reps: 2, Ease: 2.0, IntervalDays: 6}, 3, 11, 3, "2026-12-14"},
		{"forgotten resets to tomorrow", PageState{Reps: 5, Ease: 2.3, IntervalDays: 40}, 2, 1, 0, "2026-12-04"},
		{"blank answer resets", PageState{Reps: 3, Ease: 2.5, IntervalDays: 15}, 0, 1, 0, "2026-12-04"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Grade(tc.in, tc.quality, today)
			if got.IntervalDays != tc.wantInterval {
				t.Errorf("IntervalDays = %d, want %d", got.IntervalDays, tc.wantInterval)
			}
			if got.Reps != tc.wantReps {
				t.Errorf("Reps = %d, want %d", got.Reps, tc.wantReps)
			}
			if got.Due != tc.wantDue {
				t.Errorf("Due = %q, want %q", got.Due, tc.wantDue)
			}
			if got.LastReviewed != "2026-12-03" {
				t.Errorf("LastReviewed = %q, want 2026-12-03", got.LastReviewed)
			}
			if got.Ease < MinEase {
				t.Errorf("Ease = %v, must never drop below %v", got.Ease, MinEase)
			}
		})
	}
}

// Repeated failures must not drive ease below the SM-2 floor.
func TestGradeEaseFloor(t *testing.T) {
	st := NewPageState(PageRef{RelPath: "concepts/a.md"})
	for i := 0; i < 20; i++ {
		st = Grade(st, 0, today)
	}
	if st.Ease != MinEase {
		t.Fatalf("Ease = %v after 20 failures, want exactly %v", st.Ease, MinEase)
	}
	if st.IntervalDays != 1 {
		t.Fatalf("IntervalDays = %d, want 1", st.IntervalDays)
	}
}

func TestAverageQualityRoundsDown(t *testing.T) {
	if got := AverageQuality([]int{5, 4, 4}); got != 4 {
		t.Errorf("AverageQuality([5 4 4]) = %d, want 4", got)
	}
	// 13/3 = 4.33 -> 4, never rounded up to 5.
	if got := AverageQuality([]int{5, 5, 3}); got != 4 {
		t.Errorf("AverageQuality([5 5 3]) = %d, want 4", got)
	}
	if got := AverageQuality(nil); got != 0 {
		t.Errorf("AverageQuality(nil) = %d, want 0", got)
	}
}

// AC4: state survives a round trip, and a missing file is an empty state.
func TestStateRoundTripAndMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "state.json")

	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load of missing file must not fail: %v", err)
	}
	if len(s.Pages) != 0 {
		t.Fatalf("missing file should load as empty state, got %d pages", len(s.Pages))
	}

	ref := PageRef{RelPath: "concepts/transactional-propagation.md", Title: "Transactional Propagation"}
	s.Set(Grade(s.Get(ref), 5, today))
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}

	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := again.Get(ref)
	if got.Due != "2026-12-04" || got.Reps != 1 {
		t.Fatalf("round trip lost schedule: %+v", got)
	}
}

// AC1: due = never reviewed, or scheduled on/before today; most overdue first.
func TestDueFiltersAndOrders(t *testing.T) {
	s := &State{Pages: map[string]PageState{
		"concepts/overdue.md": {RelPath: "concepts/overdue.md", Due: "2026-11-20"},
		"concepts/today.md":   {RelPath: "concepts/today.md", Due: "2026-12-03"},
		"concepts/future.md":  {RelPath: "concepts/future.md", Due: "2027-01-01"},
	}}
	candidates := []PageRef{
		{RelPath: "concepts/future.md", Title: "Future"},
		{RelPath: "concepts/today.md", Title: "Today"},
		{RelPath: "concepts/new.md", Title: "New"},
		{RelPath: "concepts/overdue.md", Title: "Overdue"},
	}

	due := s.Due(candidates, today)
	var titles []string
	for _, d := range due {
		titles = append(titles, d.Title)
	}

	// New pages have no due date at all, so they sort first.
	want := []string{"New", "Overdue", "Today"}
	if len(titles) != len(want) {
		t.Fatalf("Due = %v, want %v", titles, want)
	}
	for i := range want {
		if titles[i] != want[i] {
			t.Fatalf("Due = %v, want %v", titles, want)
		}
	}
}
