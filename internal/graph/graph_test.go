package graph

import (
	"os"
	"path/filepath"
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

func TestResolveIgnoresCase(t *testing.T) {
	dir := t.TempDir()
	write := func(name, title, body string) {
		t.Helper()
		content := "---\ntitle: " + title + "\n---\n\n" + body
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Hub links to "Routing And Navigation"; the page is titled "...and...".
	write("hub.md", "Hub", "see [[Routing And Navigation]] and [[Nope]]")
	write("routing.md", "Routing and Navigation", "no links here")

	g, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}

	if got, ok := g.Resolve("Routing And Navigation"); !ok || got != "Routing and Navigation" {
		t.Fatalf("Resolve case-insensitive = %q, %v; want canonical title", got, ok)
	}
	if got, ok := g.Resolve("Hub"); !ok || got != "Hub" {
		t.Fatalf("Resolve exact = %q, %v; want Hub", got, ok)
	}
	if _, ok := g.Resolve("Nope"); ok {
		t.Fatal("Resolve resolved a page that does not exist")
	}

	r := Analyze(g)
	// Routing is no longer an orphan, and only [[Nope]] stays broken.
	for _, o := range r.Orphans {
		if o == "Routing and Navigation" {
			t.Fatal("case-only link did not count as an inbound link")
		}
	}
	if len(r.Broken) != 1 || r.Broken[0].Target != "Nope" {
		t.Fatalf("Broken = %+v; want only Nope", r.Broken)
	}
}
