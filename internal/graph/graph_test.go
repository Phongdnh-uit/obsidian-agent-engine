package graph

import (
	"reflect"
	"testing"
)

func TestAnalyze(t *testing.T) {
	g := &Graph{
		Titles: map[string]struct{}{
			"A": {},
			"B": {},
			"C": {},
		},
		Outgoing: map[string][]string{
			"A": {"B", "Missing"},
			"B": {"A"},
			"C": {"C"}, // self-link only still counts as orphan
		},
	}

	r := Analyze(g)
	if r.Total != 3 {
		t.Fatalf("total: got %d, want 3", r.Total)
	}
	if r.Links != 4 {
		t.Fatalf("links: got %d, want 4", r.Links)
	}
	if !reflect.DeepEqual(r.Orphans, []string{"C"}) {
		t.Fatalf("orphans: got %v, want [C]", r.Orphans)
	}
	wantBroken := []BrokenLink{{Source: "A", Target: "Missing"}}
	if !reflect.DeepEqual(r.Broken, wantBroken) {
		t.Fatalf("broken: got %v, want %v", r.Broken, wantBroken)
	}

	empty := Analyze(&Graph{})
	if empty.Total != 0 || empty.Links != 0 || len(empty.Orphans) != 0 || len(empty.Broken) != 0 {
		t.Fatalf("unexpected empty report: %+v", empty)
	}
}
