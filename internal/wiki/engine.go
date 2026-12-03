package wiki

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"wiki-engine/internal/config"
	"wiki-engine/internal/graph"
	"wiki-engine/internal/llm"
	"wiki-engine/internal/parser"
)

var kinds = []string{"concepts", "entities", "syntheses"}

// Engine encapsulates all knowledge-base operations with no global state.
// Both CLI and future TUI callers interact with Engine directly.
type Engine struct {
	Config config.Config
	LLM    llm.Client
	OnStep func(msg string)
	Now    func() time.Time

	stepMu sync.Mutex
}

// New creates an Engine from Config and an llm.Client.
func New(cfg config.Config, client llm.Client) *Engine {
	return &Engine{
		Config: cfg,
		LLM:    client,
		Now:    time.Now,
	}
}

func (e *Engine) today() string {
	return e.now().Format("2006-01-02")
}

// now returns the engine's clock, which tests override via Now.
func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) step(format string, args ...any) {
	if e.OnStep == nil {
		return
	}
	msg := fmt.Sprintf(format, args...)
	e.stepMu.Lock()
	defer e.stepMu.Unlock()
	e.OnStep(msg)
}

func (e *Engine) rel(path string) string {
	r, err := filepath.Rel(e.Config.VaultDir, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(r)
}

func (e *Engine) pagePath(kind, title string) string {
	folder := "concepts"
	switch kind {
	case "entity":
		folder = "entities"
	case "synthesis":
		folder = "syntheses"
	}
	return filepath.Join(e.Config.WikiDir(), folder, parser.Slug(title)+".md")
}

// AppendLog appends an entry to vault/log.md.
func (e *Engine) AppendLog(action, detail string) error {
	logPath := e.Config.LogPath()
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		header := "---\ntype: log\ntitle: Log\n---\n\n# Editorial Log\n\nAppend-only. Do not edit past entries.\n\n"
		if _, err := f.WriteString(header); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(f, "## [%s] %s | %s\n", e.today(), action, detail)
	return err
}

// StripFence removes a leading/trailing ``` code fence wrapping a model response.
func StripFence(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > 0 && strings.HasPrefix(lines[0], "```") {
		lines = lines[1:]
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "```" {
			lines = lines[:len(lines)-1]
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// ---------------------------------------------------------------- import

type ImportOptions struct {
	Source      string
	Out         string
	Force       bool
	Concurrency int
}

type ImportResult struct {
	DestPath     string
	RelPath      string
	TotalPages   int
	WrittenPages int
}

// Import transcribes a handwritten .rnote file into a raw markdown note.
func (e *Engine) Import(ctx context.Context, opts ImportOptions) (ImportResult, error) {
	src := expandHome(opts.Source)
	if _, err := os.Stat(src); err != nil {
		return ImportResult{}, fmt.Errorf("source file not found: %s", src)
	}
	if _, err := exec.LookPath("rnote-cli"); err != nil {
		return ImportResult{}, fmt.Errorf("rnote-cli not found; install the 'rnote' package")
	}

	base := filepath.Base(src)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	dest := opts.Out
	if dest == "" {
		dest = filepath.Join(e.Config.VaultDir, "10-raw", "notes", parser.Slug(stem)+".md")
	}
	if !opts.Force {
		if _, err := os.Stat(dest); err == nil {
			return ImportResult{}, fmt.Errorf("%s already exists (use --force to overwrite)", e.rel(dest))
		}
	}

	tmpDir, err := os.MkdirTemp("", "wiki-rnote-*")
	if err != nil {
		return ImportResult{}, err
	}
	defer os.RemoveAll(tmpDir)

	e.step("exporting %s to png", base)
	cmd := exec.CommandContext(ctx, "rnote-cli", "export", "doc-pages",
		"--output-dir", tmpDir,
		"--export-format", "png",
		"--on-conflict", "overwrite",
		src)
	if out, err := cmd.CombinedOutput(); err != nil {
		return ImportResult{}, fmt.Errorf("rnote-cli failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}

	pngs, err := filepath.Glob(filepath.Join(tmpDir, "*.png"))
	if err != nil {
		return ImportResult{}, err
	}
	sort.Strings(pngs)
	if len(pngs) == 0 {
		return ImportResult{}, fmt.Errorf("rnote-cli exported no pages")
	}

	concurrency := opts.Concurrency
	if concurrency < 1 {
		concurrency = e.Config.Concurrency
	}
	if concurrency < 1 {
		concurrency = 1
	}

	e.step("%d pages, transcribing with %s (concurrency=%d)", len(pngs), e.LLM.Model(), concurrency)
	transcriptions := make([]string, len(pngs))

	if err := runPool(ctx, len(pngs), concurrency, func(ctx context.Context, i int) error {
		resp, err := e.LLM.Ask(ctx, llm.Request{
			System:      transcribeSystemPrompt,
			Prompt:      fmt.Sprintf("Transcribe page %d of %d.", i+1, len(pngs)),
			Think:       false,
			Temperature: 0,
			Images:      []string{pngs[i]},
		})
		if err != nil {
			return fmt.Errorf("page %d: %w", i+1, err)
		}
		text := StripFence(resp)
		suffix := ""
		if text == "" {
			suffix = " (blank)"
		}
		e.step("  [%d/%d] %d chars%s", i+1, len(pngs), len([]rune(text)), suffix)
		transcriptions[i] = text
		return nil
	}); err != nil {
		return ImportResult{}, err
	}

	sections := make([]string, 0, len(pngs))
	for i, text := range transcriptions {
		if text != "" {
			sections = append(sections, fmt.Sprintf("## Page %d\n\n%s", i+1, text))
		}
	}
	if len(sections) == 0 {
		return ImportResult{}, fmt.Errorf("no page produced any text")
	}

	title := parser.CleanTitle(titleCaseWords(strings.ReplaceAll(stem, "-", " ")))
	meta := parser.NewMeta(
		parser.Field{Key: "type", Value: "raw"},
		parser.Field{Key: "title", Value: title},
		parser.Field{Key: "source", Value: base},
		parser.Field{Key: "created", Value: e.today()},
		parser.Field{Key: "updated", Value: e.today()},
		parser.Field{Key: "tags", Value: []string{"raw", "handwritten"}},
	)
	body := fmt.Sprintf("# %s\n\n%s", title, strings.Join(sections, "\n\n"))
	if err := parser.WritePage(dest, meta, body); err != nil {
		return ImportResult{}, err
	}

	relDest := e.rel(dest)
	_ = e.AppendLog("import", fmt.Sprintf("%s -> %s (%d pages)", base, relDest, len(sections)))
	e.step("wrote %s (%d/%d pages with text)", relDest, len(sections), len(pngs))

	return ImportResult{
		DestPath:     dest,
		RelPath:      relDest,
		TotalPages:   len(pngs),
		WrittenPages: len(sections),
	}, nil
}

// ---------------------------------------------------------------- ingest

type IngestOptions struct {
	Source      string
	MaxPages    int
	Concurrency int
}

type IngestResult struct {
	Created  []string
	Appended []string
	Skipped  []string
}

type plannedPage struct {
	kind  string
	title string
}

// Ingest runs the two-pass LLM extraction pipeline on a raw source note.
// Pass 2 runs concurrently up to opts.Concurrency (default Config.Concurrency).
func (e *Engine) Ingest(ctx context.Context, opts IngestOptions) (IngestResult, error) {
	src := opts.Source
	if !filepath.IsAbs(src) {
		src = filepath.Join(e.Config.VaultDir, src)
	}
	if _, err := os.Stat(src); err != nil {
		return IngestResult{}, fmt.Errorf("source file not found: %s", src)
	}

	maxPages := opts.MaxPages
	if maxPages <= 0 {
		maxPages = MaxPagesPerSource
	}
	concurrency := opts.Concurrency
	if concurrency < 1 {
		concurrency = e.Config.Concurrency
	}
	if concurrency < 1 {
		concurrency = 1
	}

	_, body, err := parser.ReadPage(src)
	if err != nil {
		return IngestResult{}, err
	}
	text := llm.Clip(strings.TrimSpace(body), e.Config.MaxChars)
	relSrc := e.rel(src)
	e.step("ingest %s (%d chars, loaded %d) using %s",
		relSrc, len([]rune(body)), len([]rune(text)), e.LLM.Model())

	// Pass 1: enumerate page titles.
	e.step("pass 1/2: listing page titles")
	listing, err := e.LLM.Ask(ctx, llm.Request{
		System:      titlesSystemPrompt(maxPages),
		Prompt:      fmt.Sprintf("Source document (%s):\n\n%s", relSrc, text),
		Think:       false,
		Temperature: DefaultTemperature,
	})
	if err != nil {
		return IngestResult{}, fmt.Errorf("pass 1 failed: %w", err)
	}

	planned := parsePlannedPages(listing, maxPages)
	if len(planned) == 0 {
		return IngestResult{}, fmt.Errorf("model failed to list any pages; response:\n%s", truncateRunes(listing, 800))
	}

	titleNames := make([]string, len(planned))
	for i, p := range planned {
		titleNames[i] = p.title
	}
	e.step("%d pages: %s", len(planned), strings.Join(titleNames, ", "))
	if len(planned) >= maxPages {
		e.step("  WARNING: hit the %d-page cap; later topics may have no page. Re-run with --max-pages higher.", maxPages)
	}

	// Pass 2: generate each page concurrently, then commit in deterministic order.
	var listBuilder strings.Builder
	for i, p := range planned {
		if i > 0 {
			listBuilder.WriteByte('\n')
		}
		fmt.Fprintf(&listBuilder, "- [[%s]] (%s)", p.title, p.kind)
	}
	pageList := listBuilder.String()

	e.step("pass 2/2: writing pages (concurrency=%d)", concurrency)
	bodies := make([]string, len(planned))

	if err := runPool(ctx, len(planned), concurrency, func(ctx context.Context, i int) error {
		p := planned[i]
		e.step("  [%d/%d] %s", i+1, len(planned), p.title)
		prompt := fmt.Sprintf("Source document (%s):\n\n%s\n\nPages planned for this source (link to these where relevant):\n%s\n\nWrite the page for: %s",
			relSrc, text, pageList, p.title)
		resp, err := e.LLM.Ask(ctx, llm.Request{
			System:      pageSystemPrompt,
			Prompt:      prompt,
			Think:       false,
			Temperature: DefaultTemperature,
		})
		if err != nil {
			return fmt.Errorf("write page %q: %w", p.title, err)
		}
		bodies[i] = parser.StripTitleEcho(resp, p.title)
		return nil
	}); err != nil {
		return IngestResult{}, err
	}

	var res IngestResult
	today := e.today()
	for i, p := range planned {
		pageBody := bodies[i]
		if pageBody == "" {
			e.step("      skipped %s: empty model response", p.title)
			res.Skipped = append(res.Skipped, p.title)
			continue
		}

		path := e.pagePath(p.kind, p.title)
		meta, old, err := parser.ReadPage(path)
		if err != nil {
			return IngestResult{}, err
		}

		var newBody string
		if strings.TrimSpace(old) != "" {
			sources := meta.GetList("sources")
			if !containsString(sources, relSrc) {
				sources = append(sources, relSrc)
			}
			meta.Set("sources", sources)
			meta.Set("updated", today)
			newBody = strings.TrimRight(old, " \t\r\n") +
				fmt.Sprintf("\n\n## Added from %s (%s)\n\n%s", relSrc, today, pageBody)
			res.Appended = append(res.Appended, p.title)
			e.step("      appended -> %s", e.rel(path))
		} else {
			firstLine := strings.SplitN(pageBody, "\n", 2)[0]
			summary := truncateRunes(parser.CleanTitle(firstLine), 200)
			meta = parser.NewMeta(
				parser.Field{Key: "type", Value: p.kind},
				parser.Field{Key: "title", Value: p.title},
				parser.Field{Key: "summary", Value: summary},
				parser.Field{Key: "created", Value: today},
				parser.Field{Key: "updated", Value: today},
				parser.Field{Key: "sources", Value: []string{relSrc}},
				parser.Field{Key: "tags", Value: []string{p.kind}},
			)
			newBody = fmt.Sprintf("# %s\n\n%s", p.title, pageBody)
			res.Created = append(res.Created, p.title)
			e.step("      created -> %s", e.rel(path))
		}
		if err := parser.WritePage(path, meta, newBody); err != nil {
			return IngestResult{}, err
		}
	}

	if len(res.Created) == 0 && len(res.Appended) == 0 {
		return res, fmt.Errorf("no pages were written")
	}

	if _, err := e.Reindex(true); err != nil {
		return res, err
	}
	allWritten := append(append([]string{}, res.Created...), res.Appended...)
	_ = e.AppendLog("ingest", fmt.Sprintf("%s -> new: %d, appended: %d | %s",
		relSrc, len(res.Created), len(res.Appended), strings.Join(allWritten, ", ")))
	e.step("done: %d created, %d appended.", len(res.Created), len(res.Appended))
	return res, nil
}

func parsePlannedPages(listing string, maxPages int) []plannedPage {
	var planned []plannedPage
	seen := make(map[string]struct{})
	for _, rawLine := range strings.Split(listing, "\n") {
		line := strings.TrimSpace(rawLine)
		line = strings.TrimSpace(strings.TrimLeft(line, "-*0123456789. "))
		kind, title, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		kind = strings.ToLower(strings.TrimSpace(kind))
		title = parser.CleanTitle(title)
		if title == "" || len([]rune(title)) > 80 {
			continue
		}
		if strings.HasPrefix(kind, "entit") {
			kind = "entity"
		} else {
			kind = "concept"
		}
		s := parser.Slug(title)
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		planned = append(planned, plannedPage{kind: kind, title: title})
		if len(planned) >= maxPages {
			break
		}
	}
	return planned
}

// ---------------------------------------------------------------- reindex

type indexEntry struct {
	title   string
	summary string
}

// BuildIndex generates the markdown content of index.md from 20-wiki/.
func (e *Engine) BuildIndex() (string, int, error) {
	groups := make(map[string][]indexEntry, len(kinds))
	total := 0
	for _, folder := range kinds {
		root := filepath.Join(e.Config.WikiDir(), folder)
		pages, err := parser.Pages(root)
		if err != nil {
			return "", 0, err
		}
		for _, p := range pages {
			title := p.Meta.Get("title")
			if title == "" {
				title = strings.TrimSuffix(filepath.Base(p.RelPath), ".md")
			}
			groups[folder] = append(groups[folder], indexEntry{
				title:   title,
				summary: strings.TrimSpace(p.Meta.Get("summary")),
			})
			total++
		}
		sort.Slice(groups[folder], func(i, j int) bool {
			return groups[folder][i].title < groups[folder][j].title
		})
	}

	headings := map[string]string{
		"concepts":  "Concepts",
		"entities":  "Entities",
		"syntheses": "Syntheses",
	}

	fm := parser.DumpFrontmatter(parser.NewMeta(
		parser.Field{Key: "type", Value: "index"},
		parser.Field{Key: "title", Value: "Index"},
		parser.Field{Key: "updated", Value: e.today()},
	))

	var lines []string
	lines = append(lines,
		strings.TrimRight(fm, "\n"),
		"",
		"# Index",
		"",
		"Full wiki table of contents. **Auto-generated by `wiki reindex`** - do not edit manually.",
		"",
	)
	for _, folder := range kinds {
		items := groups[folder]
		lines = append(lines, fmt.Sprintf("## %s (%d)", headings[folder], len(items)), "")
		if len(items) == 0 {
			lines = append(lines, "_No pages yet._", "")
			continue
		}
		for _, item := range items {
			if item.summary != "" {
				lines = append(lines, fmt.Sprintf("- [[%s]] - %s", item.title, item.summary))
			} else {
				lines = append(lines, fmt.Sprintf("- [[%s]]", item.title))
			}
		}
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n"), total, nil
}

// Reindex rebuilds vault/index.md from 20-wiki/.
func (e *Engine) Reindex(quiet bool) (int, error) {
	if !quiet {
		e.step("scanning 20-wiki/")
	}
	content, count, err := e.BuildIndex()
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(e.Config.IndexPath()), 0o755); err != nil {
		return 0, err
	}
	if err := os.WriteFile(e.Config.IndexPath(), []byte(content), 0o644); err != nil {
		return 0, err
	}
	if !quiet {
		_ = e.AppendLog("reindex", fmt.Sprintf("%d pages", count))
	}
	return count, nil
}

// ---------------------------------------------------------------- query

type QueryResult struct {
	Question string
	Answer   string
	Pages    []string
}

// pickPages runs index-first page selection: it reads index.md, asks the model
// which pages are relevant to question, and resolves the answer back to
// canonical page titles. Shared by Query and ReviewPick, which differ only in
// what they do with the chosen pages.
func (e *Engine) pickPages(ctx context.Context, question string, maxPages int, stepLabel string) (*graph.Graph, []string, error) {
	if _, err := os.Stat(e.Config.IndexPath()); err != nil {
		return nil, nil, fmt.Errorf("index.md not found; run 'wiki reindex' first")
	}

	_, indexBody, err := parser.ReadPage(e.Config.IndexPath())
	if err != nil {
		return nil, nil, err
	}

	e.step("reading index.md and page graph")
	g, err := graph.Build(e.Config.WikiDir())
	if err != nil {
		return nil, nil, err
	}
	if len(g.Titles) == 0 {
		return nil, nil, fmt.Errorf("wiki has no pages yet; run 'wiki ingest <source_file>' first")
	}

	e.step("%s: picking pages from %d (%s)", stepLabel, len(g.Titles), e.LLM.Model())
	pickPrompt := fmt.Sprintf(
		"Wiki index:\n\n%s\n\n---\nQuestion: %s\n\n"+
			"Pick the %d most relevant pages (fewer only if the index has fewer). "+
			"Do not match on title wording alone: also include pages that supply "+
			"supporting detail the question needs, such as templates, example sentences, "+
			"vocabulary, formulas or related sub-topics. Output ONE PAGE TITLE PER LINE, "+
			"copied exactly from the index. No numbering, no explanation.",
		indexBody, question, maxPages,
	)
	pick, err := e.LLM.Ask(ctx, llm.Request{
		Prompt:      pickPrompt,
		Think:       false,
		Temperature: DefaultTemperature,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("picking pages failed: %w", err)
	}

	var chosen []string
	for _, line := range strings.Split(pick, "\n") {
		name := strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "-*[]# "))
		if realTitle, ok := g.Resolve(name); ok && !containsString(chosen, realTitle) {
			chosen = append(chosen, realTitle)
			if len(chosen) >= maxPages {
				break
			}
		}
	}
	if len(chosen) == 0 {
		return nil, nil, fmt.Errorf("model failed to pick any page from index; response:\n%s", truncateRunes(pick, 400))
	}
	return g, chosen, nil
}

// Query answers a question using index-first page selection and streams the
// answer tokens via onToken (if non-nil).
func (e *Engine) Query(ctx context.Context, question string, onToken func(string)) (QueryResult, error) {
	if _, err := os.Stat(e.Config.IndexPath()); err != nil {
		return QueryResult{}, fmt.Errorf("index.md not found; run 'wiki reindex' first")
	}

	g, chosen, err := e.pickPages(ctx, question, MaxQueryPages, "step 1/2")
	if err != nil {
		return QueryResult{}, err
	}

	// Step 2: load chosen pages and answer.
	parts := make([]string, 0, len(chosen))
	for _, title := range chosen {
		pm := g.Metas[title]
		_, body, err := parser.ReadPage(filepath.Join(e.Config.WikiDir(), filepath.FromSlash(pm.RelPath)))
		if err != nil {
			return QueryResult{}, err
		}
		parts = append(parts, fmt.Sprintf("### %s\n%s", title, strings.TrimSpace(body)))
	}
	contextText := llm.Clip(strings.Join(parts, "\n\n"), e.Config.MaxChars*2)
	e.step("pages: %s", strings.Join(chosen, ", "))
	e.step("step 2/2: answering (%d chars of context)", len([]rune(contextText)))

	answerPrompt := fmt.Sprintf(
		"%s\n\n---\nQuestion: %s\n\n"+
			"Answer in the same language as the question, using ONLY the pages above. "+
			"If they lack the information, state clearly what is missing. "+
			"Write a clean, direct answer without [[...]] wiki link brackets (referenced pages are already shown separately).",
		contextText, question,
	)
	answer, err := e.LLM.Ask(ctx, llm.Request{
		Prompt:      answerPrompt,
		Think:       true,
		Temperature: QueryTemperature,
		OnToken:     onToken,
	})
	if err != nil {
		return QueryResult{}, fmt.Errorf("step 2 (answer) failed: %w", err)
	}

	return QueryResult{
		Question: question,
		Answer:   answer,
		Pages:    chosen,
	}, nil
}

// LogQuery appends a query log entry to log.md.
func (e *Engine) LogQuery(res QueryResult) error {
	return e.AppendLog("query", fmt.Sprintf("%s | pages: %s", res.Question, strings.Join(res.Pages, ", ")))
}

// SaveSynthesis writes a query answer as a synthesis page in 20-wiki/syntheses/.
func (e *Engine) SaveSynthesis(ctx context.Context, res QueryResult) (string, error) {
	e.step("generating synthesis title")
	rawTitle, err := e.LLM.Ask(ctx, llm.Request{
		Prompt: fmt.Sprintf(
			"Give a short English title (at most 8 words, title case, no quotes) for a synthesis page answering: %s\nOutput the title only.",
			res.Question,
		),
		Think:       false,
		Temperature: DefaultTemperature,
	})
	if err != nil {
		return "", err
	}

	title := strings.Trim(strings.TrimSpace(rawTitle), `"`)
	if first, _, ok := strings.Cut(title, "\n"); ok {
		title = strings.TrimSpace(first)
	}
	title = truncateRunes(title, 80)
	if title == "" {
		title = truncateRunes(res.Question, 80)
	}

	path := e.pagePath("synthesis", title)
	today := e.today()
	meta := parser.NewMeta(
		parser.Field{Key: "type", Value: "synthesis"},
		parser.Field{Key: "title", Value: title},
		parser.Field{Key: "summary", Value: res.Question},
		parser.Field{Key: "created", Value: today},
		parser.Field{Key: "updated", Value: today},
		parser.Field{Key: "sources", Value: []string{"query: " + res.Question}},
		parser.Field{Key: "tags", Value: []string{"synthesis"}},
	)

	var usedLines []string
	for _, p := range res.Pages {
		usedLines = append(usedLines, fmt.Sprintf("- [[%s]]", p))
	}
	body := fmt.Sprintf("# %s\n\n> Question: %s\n\n%s\n\n## Pages used\n\n%s",
		title, res.Question, res.Answer, strings.Join(usedLines, "\n"))

	if err := parser.WritePage(path, meta, body); err != nil {
		return "", err
	}
	if _, err := e.Reindex(true); err != nil {
		return "", err
	}
	relPath := e.rel(path)
	_ = e.AppendLog("query --save", fmt.Sprintf("%s -> %s", res.Question, relPath))
	e.step("saved: %s", relPath)
	return relPath, nil
}

// ---------------------------------------------------------------- delete

type DeleteResult struct {
	Deleted []string
	Kept    []string
}

// DeleteSource removes wiki pages produced solely by relSource and unlinks
// pages that also cite other sources.
func (e *Engine) DeleteSource(relSource string) (DeleteResult, error) {
	relSource = filepath.ToSlash(relSource)
	g, err := graph.Build(e.Config.WikiDir())
	if err != nil {
		return DeleteResult{}, err
	}

	titles := make([]string, 0, len(g.Metas))
	for title := range g.Metas {
		titles = append(titles, title)
	}
	sort.Strings(titles)

	var res DeleteResult
	today := e.today()
	for _, title := range titles {
		pm := g.Metas[title]
		sources := pm.Meta.GetList("sources")
		if !containsString(sources, relSource) {
			continue
		}
		fullPath := filepath.Join(e.Config.WikiDir(), filepath.FromSlash(pm.RelPath))
		if len(sources) == 1 {
			if err := os.Remove(fullPath); err != nil {
				return res, err
			}
			res.Deleted = append(res.Deleted, title)
			e.step("deleted %s", pm.RelPath)
		} else {
			remaining := make([]string, 0, len(sources)-1)
			for _, s := range sources {
				if s != relSource {
					remaining = append(remaining, s)
				}
			}
			meta := pm.Meta
			meta.Set("sources", remaining)
			meta.Set("updated", today)
			_, body, err := parser.ReadPage(fullPath)
			if err != nil {
				return res, err
			}
			marker := fmt.Sprintf("## Added from %s (", relSource)
			if cut := strings.Index(body, marker); cut != -1 {
				body = strings.TrimRight(body[:cut], " \t\r\n") + "\n"
			}
			if err := parser.WritePage(fullPath, meta, body); err != nil {
				return res, err
			}
			res.Kept = append(res.Kept, title)
			e.step("unlinked %s (other sources remain)", pm.RelPath)
		}
	}

	if len(res.Deleted) > 0 || len(res.Kept) > 0 {
		if _, err := e.Reindex(true); err != nil {
			return res, err
		}
		_ = e.AppendLog("delete", fmt.Sprintf("%s -> deleted: %d, unlinked: %d",
			relSource, len(res.Deleted), len(res.Kept)))
	}
	return res, nil
}

// ---------------------------------------------------------------- lint

// Lint analyzes the wiki link graph for orphans and broken links.
func (e *Engine) Lint(writeLog bool) (graph.Report, error) {
	e.step("building link graph from 20-wiki/")
	g, err := graph.Build(e.Config.WikiDir())
	if err != nil {
		return graph.Report{}, err
	}
	report := graph.Analyze(g)
	if writeLog {
		_ = e.AppendLog("lint", fmt.Sprintf("%d pages, %d orphans, %d broken",
			report.Total, len(report.Orphans), len(report.Broken)))
	}
	return report, nil
}

// ---------------------------------------------------------------- helpers

func runPool(ctx context.Context, n, concurrency int, fn func(context.Context, int) error) error {
	if concurrency <= 1 || n <= 1 {
		for i := range n {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := fn(ctx, i); err != nil {
				return err
			}
		}
		return nil
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan int, n)
	for i := range n {
		jobs <- i
	}
	close(jobs)

	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)

	workers := concurrency
	if workers > n {
		workers = n
	}

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				if err := fn(ctx, idx); err != nil {
					errOnce.Do(func() {
						firstErr = err
						cancel()
					})
					return
				}
			}
		}()
	}
	wg.Wait()
	return firstErr
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func titleCaseWords(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		r := []rune(w)
		if len(r) > 0 {
			words[i] = strings.ToUpper(string(r[0])) + strings.ToLower(string(r[1:]))
		}
	}
	return strings.Join(words, " ")
}
