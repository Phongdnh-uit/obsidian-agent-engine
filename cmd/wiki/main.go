package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"wiki-engine/internal/config"
	"wiki-engine/internal/llm"
	"wiki-engine/internal/tui"
	"wiki-engine/internal/wiki"
)

var version = "0.1.0-dev"

const usageText = `wiki - compile and query the knowledge base with an LLM.

Usage:
  wiki [--vault <dir>] [command] [flags] [args]

Commands:
  tui                   open interactive terminal UI (default when no command given)
  import <file.rnote>   transcribe a handwritten .rnote into 10-raw/notes/
  ingest <source>       extract a raw source file into wiki pages
  query <question...>   ask the wiki (reads index.md first, then drills into pages)
  review [<topic>...]   spaced-repetition review of pages due today
  delete <source>       remove wiki pages generated from a source file
  lint                  check orphans, broken links, and graph statistics
  reindex               rebuild index.md from 20-wiki/
  config                manage ~/.config/wiki/settings.json and LLM profiles
  version               print engine version

Global flags:
  --vault <dir>         path to vault directory (default: auto-detect or $WIKI_VAULT)
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	// Extract global --vault flag if placed before the subcommand.
	var vaultOverride string
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--vault" && i+1 < len(args) {
			vaultOverride = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(args[i], "--vault=") {
			vaultOverride = strings.TrimPrefix(args[i], "--vault=")
			continue
		}
		filtered = append(filtered, args[i])
	}

	if len(filtered) == 0 {
		filtered = []string{"tui"}
	}
	if filtered[0] == "-h" || filtered[0] == "--help" || filtered[0] == "help" {
		fmt.Print(usageText)
		return 0
	}

	cmd := filtered[0]
	rest := filtered[1:]

	if cmd == "version" || cmd == "--version" || cmd == "-v" {
		fmt.Printf("wiki %s\n", version)
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	newEngine := func() (*wiki.Engine, error) {
		cfg, err := config.Load(vaultOverride)
		if err != nil {
			return nil, err
		}
		client := llm.NewOpenAIClient(cfg.ChatCompletionsURL(), cfg.Model, cfg.APIKey, cfg.Timeout)
		client.OnRetry = func(code int, wait time.Duration) {
			fmt.Fprintf(os.Stderr, "   LLM HTTP %d, retry in %s\n", code, wait)
		}
		eng := wiki.New(cfg, client)
		eng.OnStep = func(msg string) {
			fmt.Fprintf(os.Stderr, "-> %s\n", msg)
		}
		return eng, nil
	}

	var err error
	var exitCode int

	switch cmd {
	case "tui":
		eng, engErr := newEngine()
		if engErr != nil {
			err = engErr
		} else {
			err = tui.Run(eng)
		}
	case "import":
		err = cmdImport(ctx, newEngine, rest)
	case "ingest":
		err = cmdIngest(ctx, newEngine, rest)
	case "query":
		err = cmdQuery(ctx, newEngine, rest)
	case "review":
		err = cmdReview(ctx, newEngine, rest)
	case "delete":
		err = cmdDelete(newEngine, rest)
	case "lint":
		exitCode, err = cmdLint(newEngine, rest)
	case "reindex":
		err = cmdReindex(newEngine, rest)
	case "config":
		err = cmdConfig(rest)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usageText)
		return 2
	}

	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return exitCode
}

func cmdImport(ctx context.Context, newEngine func() (*wiki.Engine, error), args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	out := fs.String("out", "", "destination .md path (default 10-raw/notes/<slug>.md)")
	force := fs.Bool("force", false, "overwrite an existing note")
	concurrency := fs.Int("concurrency", 0, "number of concurrent transcription requests (default from LLM_CONCURRENCY)")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"out": true, "concurrency": true})); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: wiki import <file.rnote> [--out <path>] [--force] [--concurrency N]")
	}

	eng, err := newEngine()
	if err != nil {
		return err
	}
	res, err := eng.Import(ctx, wiki.ImportOptions{
		Source:      fs.Arg(0),
		Out:         *out,
		Force:       *force,
		Concurrency: *concurrency,
	})
	if err != nil {
		return err
	}
	fmt.Printf("Review it, then: wiki ingest %s\n", res.RelPath)
	return nil
}

func cmdIngest(ctx context.Context, newEngine func() (*wiki.Engine, error), args []string) error {
	fs := flag.NewFlagSet("ingest", flag.ContinueOnError)
	maxPages := fs.Int("max-pages", wiki.MaxPagesPerSource, "maximum pages to generate")
	concurrency := fs.Int("concurrency", 0, "number of concurrent LLM calls in pass 2 (default from LLM_CONCURRENCY)")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"max-pages": true, "concurrency": true})); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: wiki ingest <source> [--max-pages N] [--concurrency N]")
	}

	eng, err := newEngine()
	if err != nil {
		return err
	}
	_, err = eng.Ingest(ctx, wiki.IngestOptions{
		Source:      fs.Arg(0),
		MaxPages:    *maxPages,
		Concurrency: *concurrency,
	})
	return err
}

func cmdQuery(ctx context.Context, newEngine func() (*wiki.Engine, error), args []string) error {
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	save := fs.Bool("save", false, "save the answer as a synthesis page in 20-wiki/syntheses/")
	noStream := fs.Bool("no-stream", false, "disable streaming output")
	if err := fs.Parse(reorderFlags(args, nil)); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("usage: wiki query [--save] [--no-stream] <question...>")
	}
	question := strings.Join(fs.Args(), " ")

	eng, err := newEngine()
	if err != nil {
		return err
	}

	var onToken func(string)
	streamed := false
	if !*noStream {
		onToken = func(tok string) {
			streamed = true
			fmt.Print(tok)
		}
	}

	res, err := eng.Query(ctx, question, onToken)
	if err != nil {
		return err
	}
	if streamed {
		if !strings.HasSuffix(res.Answer, "\n") {
			fmt.Println()
		}
	} else {
		fmt.Println(res.Answer)
	}

	if *save {
		_, err = eng.SaveSynthesis(ctx, res)
		return err
	}
	return eng.LogQuery(res)
}

func cmdDelete(newEngine func() (*wiki.Engine, error), args []string) error {
	fs := flag.NewFlagSet("delete", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: wiki delete <source>")
	}

	eng, err := newEngine()
	if err != nil {
		return err
	}
	res, err := eng.DeleteSource(fs.Arg(0))
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "-> deleted %d, unlinked %d\n", len(res.Deleted), len(res.Kept))
	return nil
}

func cmdLint(newEngine func() (*wiki.Engine, error), args []string) (int, error) {
	fs := flag.NewFlagSet("lint", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return 0, err
	}
	eng, err := newEngine()
	if err != nil {
		return 0, err
	}
	r, err := eng.Lint(true)
	if err != nil {
		return 0, err
	}

	fmt.Printf("pages: %d    links: %d    orphans: %d    broken: %d\n\n",
		r.Total, r.Links, len(r.Orphans), len(r.Broken))
	if len(r.Orphans) > 0 {
		fmt.Println("ORPHANS (no incoming links from other pages):")
		for _, t := range r.Orphans {
			fmt.Printf("  %s\n", t)
		}
		fmt.Println()
	}
	if len(r.Broken) > 0 {
		fmt.Println("BROKEN LINKS (referenced but page does not exist):")
		for _, b := range r.Broken {
			fmt.Printf("  [[%s]]  <- %s\n", b.Target, b.Source)
		}
		fmt.Println()
	}
	if len(r.Orphans) == 0 && len(r.Broken) == 0 {
		fmt.Println("graph is clean.")
		return 0, nil
	}
	return 1, nil
}

func cmdReindex(newEngine func() (*wiki.Engine, error), args []string) error {
	fs := flag.NewFlagSet("reindex", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	eng, err := newEngine()
	if err != nil {
		return err
	}
	n, err := eng.Reindex(false)
	if err != nil {
		return err
	}
	fmt.Printf("index.md rebuilt: %d pages.\n", n)
	return nil
}

// reorderFlags moves flags before positional arguments so Go's stdlib flag
// package accepts both `wiki query --save "foo"` and `wiki query "foo" --save`.
func reorderFlags(args []string, valueFlags map[string]bool) []string {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flags = append(flags, arg)
			if !strings.Contains(arg, "=") {
				name := strings.TrimLeft(arg, "-")
				if valueFlags[name] && i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
			}
		} else {
			positional = append(positional, arg)
		}
	}
	return append(flags, positional...)
}
