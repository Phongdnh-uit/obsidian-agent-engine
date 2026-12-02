package wiki

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"wiki-engine/internal/config"
	"wiki-engine/internal/llm"
	"wiki-engine/internal/parser"
)

type fakeLLM struct {
	model string
	fn    func(req llm.Request) (string, error)
}

func (f *fakeLLM) Model() string { return f.model }
func (f *fakeLLM) Ask(_ context.Context, req llm.Request) (string, error) {
	ans, err := f.fn(req)
	if err == nil && req.OnToken != nil {
		req.OnToken(ans)
	}
	return ans, err
}

func newTestEngine(t *testing.T, client llm.Client) *Engine {
	t.Helper()
	tmp := t.TempDir()
	cfg := config.Config{
		VaultDir:    tmp,
		Model:       "fake-model",
		MaxChars:    6000,
		Timeout:     5 * time.Second,
		Concurrency: 2,
	}
	eng := New(cfg, client)
	eng.Now = func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) }
	return eng
}

func TestIngestQueryAndDeleteSource(t *testing.T) {
	client := &fakeLLM{
		model: "fake-model",
		fn: func(req llm.Request) (string, error) {
			switch {
			case strings.Contains(req.System, "list the distinct topics"):
				return "concept | Audit Log\nentity | Postgres\n", nil
			case strings.Contains(req.Prompt, "Write the page for: Audit Log"):
				return "# Audit Log\n\nTracks changes using [[Postgres]].", nil
			case strings.Contains(req.Prompt, "Write the page for: Postgres"):
				return "Relational database referenced by [[Audit Log]].", nil
			case strings.Contains(req.Prompt, "Pick the"):
				return "Audit Log\nPostgres\n", nil
			case strings.Contains(req.Prompt, "Answer in the same language"):
				if strings.Contains(req.Prompt, "### [[") {
					t.Errorf("query context should not wrap page headers in [[...]]: %s", req.Prompt)
				}
				if strings.Contains(req.Prompt, "Cite the source page for every claim as [[Page Title]]") {
					t.Errorf("query prompt should not instruct [[Page Title]] citations")
				}
				return "Audit Log stores events in Postgres.", nil
			default:
				return "Audit Log Overview", nil
			}
		},
	}

	eng := newTestEngine(t, client)

	srcRel := "10-raw/notes/audit.md"
	srcAbs := filepath.Join(eng.Config.VaultDir, filepath.FromSlash(srcRel))
	if err := parser.WritePage(srcAbs, parser.NewMeta(parser.Field{Key: "title", Value: "Audit"}), "# Audit\nSome raw content."); err != nil {
		t.Fatal(err)
	}

	// Concurrent ingest (concurrency=2).
	ingRes, err := eng.Ingest(context.Background(), IngestOptions{
		Source:      srcRel,
		MaxPages:    10,
		Concurrency: 2,
	})
	if err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}
	if !reflect.DeepEqual(ingRes.Created, []string{"Audit Log", "Postgres"}) {
		t.Fatalf("created: got %v", ingRes.Created)
	}

	// Lint should be clean (Audit Log <-> Postgres).
	rep, err := eng.Lint(false)
	if err != nil {
		t.Fatalf("Lint failed: %v", err)
	}
	if rep.Total != 2 || len(rep.Orphans) != 0 || len(rep.Broken) != 0 {
		t.Fatalf("unexpected lint report: %+v", rep)
	}

	// Streaming query.
	var streamed strings.Builder
	qRes, err := eng.Query(context.Background(), "How does audit log work?", func(tok string) {
		streamed.WriteString(tok)
	})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if !strings.Contains(qRes.Answer, "Postgres") || strings.Contains(qRes.Answer, "[[") || streamed.String() != qRes.Answer {
		t.Fatalf("unexpected query result: %+v (streamed=%q)", qRes, streamed.String())
	}

	// Add a second source to Postgres so DeleteSource unlinks Postgres and deletes Audit Log.
	pgPath := eng.pagePath("entity", "Postgres")
	meta, body, err := parser.ReadPage(pgPath)
	if err != nil {
		t.Fatal(err)
	}
	meta.Set("sources", []string{srcRel, "10-raw/notes/other.md"})
	body = body + "\n\n## Added from " + srcRel + " (2026-12-01)\n\ndrop me"
	if err := parser.WritePage(pgPath, meta, body); err != nil {
		t.Fatal(err)
	}

	delRes, err := eng.DeleteSource(srcRel)
	if err != nil {
		t.Fatalf("DeleteSource failed: %v", err)
	}
	if !reflect.DeepEqual(delRes.Deleted, []string{"Audit Log"}) || !reflect.DeepEqual(delRes.Kept, []string{"Postgres"}) {
		t.Fatalf("unexpected delete result: %+v", delRes)
	}
	if _, err := os.Stat(eng.pagePath("concept", "Audit Log")); !os.IsNotExist(err) {
		t.Fatalf("expected Audit Log to be deleted")
	}
	meta, body, err = parser.ReadPage(pgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(meta.GetList("sources"), []string{"10-raw/notes/other.md"}) {
		t.Fatalf("unexpected remaining sources: %v", meta.GetList("sources"))
	}
	if strings.Contains(body, "drop me") {
		t.Fatalf("expected appended section to be removed, got:\n%s", body)
	}
}
