package parser

import (
	"reflect"
	"testing"
)

func TestSplitAndDumpFrontmatter(t *testing.T) {
	input := "---\ntype: concept\ntitle: Audit Log\ntags:\n  - backend\n  - log\n---\nSee [[Outbox Pattern]] and [[Audit Event|event]] and [[Testing#Unit]]."
	meta, body := SplitFrontmatter(input)

	if meta.Get("type") != "concept" || meta.Get("title") != "Audit Log" {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	wantTags := []string{"backend", "log"}
	if !reflect.DeepEqual(meta.GetList("tags"), wantTags) {
		t.Fatalf("tags: got %v, want %v", meta.GetList("tags"), wantTags)
	}

	wantLinks := []string{"Outbox Pattern", "Audit Event", "Testing"}
	if got := Links(body); !reflect.DeepEqual(got, wantLinks) {
		t.Fatalf("links: got %v, want %v", got, wantLinks)
	}

	if m, b := SplitFrontmatter("no frontmatter"); m.Len() != 0 || b != "no frontmatter" {
		t.Fatalf("expected no frontmatter, got %+v %q", m, b)
	}
	if m, _ := SplitFrontmatter("---\nonly one delimiter"); m.Len() != 0 {
		t.Fatalf("expected empty meta for unclosed frontmatter")
	}
	if m, _ := SplitFrontmatter("---\ntags: [a, b]\n---\nx"); !reflect.DeepEqual(m.GetList("tags"), []string{"a", "b"}) {
		t.Fatalf("inline list parse failed: %v", m.GetList("tags"))
	}

	// Round-trip special YAML characters.
	special := NewMeta(
		Field{Key: "type", Value: "synthesis"},
		Field{Key: "title", Value: "Timefold: A vs B"},
		Field{Key: "sources", Value: []string{"query: What is #1?"}},
		Field{Key: "tags", Value: []string{}},
	)
	dumped := DumpFrontmatter(special)
	rt, _ := SplitFrontmatter(dumped + "content")
	if rt.Get("title") != "Timefold: A vs B" {
		t.Fatalf("round-trip title failed: %q", rt.Get("title"))
	}
	if !reflect.DeepEqual(rt.GetList("sources"), []string{"query: What is #1?"}) {
		t.Fatalf("round-trip sources failed: %v", rt.GetList("sources"))
	}
	if len(rt.GetList("tags")) != 0 {
		t.Fatalf("round-trip empty tags failed: %v", rt.GetList("tags"))
	}

	newline := DumpFrontmatter(NewMeta(Field{Key: "s", Value: "a\nb"}))
	if newline != "---\ns: a b\n---\n" {
		t.Fatalf("unexpected newline dump: %q", newline)
	}
}

func TestSlugAndCleanTitle(t *testing.T) {
	if got := Slug("Audit Log!"); got != "audit-log" {
		t.Fatalf("Slug: got %q", got)
	}
	if got := Slug("@Transactional / JPA"); got != "transactional-jpa" {
		t.Fatalf("Slug: got %q", got)
	}
	if got := Slug("***"); got != "untitled" {
		t.Fatalf("Slug: got %q", got)
	}

	cases := map[string]string{
		"**SQL Injection**":  "SQL Injection",
		"## `Rate Limiting`": "Rate Limiting",
		`  "Audit Log"  `:    "Audit Log",
		"**_Timefold_**":     "Timefold",
		"Plain Title":        "Plain Title",
	}
	for in, want := range cases {
		if got := CleanTitle(in); got != want {
			t.Fatalf("CleanTitle(%q) = %q, want %q", in, got, want)
		}
	}

	if got := StripTitleEcho("**SQL Injection**\n\nActual content.", "SQL Injection"); got != "Actual content." {
		t.Fatalf("StripTitleEcho: got %q", got)
	}
	if got := StripTitleEcho("# Rate Limiting\nLine 2", "Rate Limiting"); got != "Line 2" {
		t.Fatalf("StripTitleEcho: got %q", got)
	}
	if got := StripTitleEcho("Immediate content.", "SQL Injection"); got != "Immediate content." {
		t.Fatalf("StripTitleEcho: got %q", got)
	}
}
