# wiki-engine

Standalone Go engine, CLI, and interactive TUI for compiling, indexing, linting, and querying a Markdown knowledge base with an LLM.

## Features

- **Single binary, zero Python/runtime setup**: fast startup and millisecond-level graph/lint scans.
- **OpenAI-compatible LLM client**: works with Ollama, `llama-server`, OpenAI, OpenRouter, DeepSeek, Groq, etc. via `.env`.
- **Two-pass concurrent ingest**: pass 1 enumerates topics, pass 2 generates pages concurrently (`--concurrency` / `LLM_CONCURRENCY`) with retry backoff and `context.Context` cancellation.
- **Index-first streaming query**: reads `index.md`, selects relevant pages, and streams answers live via SSE (filtering `<think>...</think>` reasoning blocks).
- **Interactive Bubble Tea TUI**: Lazygit/Neovim-inspired workspace with 4 dedicated tabs (`Browse`, `Chat`, `Lint`, `Settings`), live Markdown rendering (`glamour`), Neovim-style yank (`y`/`Y` with Wayland `wl-copy` / X11 / OSC 52), `$EDITOR` integration, multi-profile LLM settings with live hot-reload, and a collapsible background job log drawer.

## Project Layout

```text
engine/
├── cmd/wiki/            # CLI & TUI entrypoint
├── internal/
│   ├── config/          # .env & env config, vault auto-discovery (--vault / WIKI_VAULT)
│   ├── parser/          # YAML frontmatter, [[wikilink]] extraction, slug & title cleanup
│   ├── graph/           # directed link graph, orphan & broken-link analysis
│   ├── llm/             # OpenAI-compatible HTTP client (retry, vision base64, SSE stream)
│   ├── wiki/            # core engine (import, ingest, query, delete, lint, reindex)
│   └── tui/             # Bubble Tea TUI (Browse, Chat, Lint, clipboard yank, modals)
├── Taskfile.yml         # build, check, test, fmt, vet, lint, install (go-task)
└── go.mod
```

## Requirements

- **Go** 1.24+
- **go-task** (`task` / `go-task`) for build & verification tasks
- Optional:
  - `rnote-cli` for `wiki import <file.rnote>`
  - `wl-copy` (Wayland) or `xclip`/`xsel` (X11) for clipboard yank (falls back to OSC 52)
  - `golangci-lint` for extended linting in `go-task lint`

## Build & Install

```bash
# Build binary into ./bin/wiki
go-task build

# Install locally into ~/.local/bin/wiki (also initializes ~/.config/wiki/settings.json)
./install.sh

# Or via go-task (override destination with INSTALL_DIR=/path/to/bin)
go-task install
go-task uninstall
```

## Configuration

Settings are stored in `~/.config/wiki/settings.json` (honoring `$XDG_CONFIG_HOME`, saved with `0600` permissions) and support multiple LLM profiles (`ollama`, `openai`, `openrouter`, `deepseek`, `groq`, or custom).

Precedence (highest to lowest): CLI flags (`--vault`) > environment variables > `~/.config/wiki/settings.json` > `.env` > defaults.

Manage settings from the TUI (`4 Settings` tab) or via CLI:

```bash
wiki config path                                   # show settings.json path
wiki config show                                   # show active config & profiles
wiki config add openrouter --preset openrouter     # add profile from preset
wiki config use openrouter                         # switch active profile
wiki config set api_key sk-...                     # set field on active profile
wiki config set vault_dir ~/Documents/kb/vault     # set default vault for global use
wiki config rm openrouter                          # remove a profile
```

| Variable | Default | Description |
|---|---|---|
| `WIKI_VAULT` | auto-detect `vault/` | Path to the vault directory (overridable via `--vault`) |
| `LLM_URL` | `http://localhost:11434/v1` | OpenAI-compatible base URL |
| `MODEL_NAME` | `qwen3:4b` | Model name |
| `LLM_API_KEY` | *(empty)* | Bearer token for cloud providers |
| `MAX_CHARS` | `6000` | Max source characters per ingest call (`2x` for query context) |
| `LLM_TIMEOUT` | `600` | HTTP timeout per LLM request (seconds) |
| `LLM_CONCURRENCY` | `1` | Worker pool size for pass-2 ingest & `.rnote` transcription |

## CLI Usage

```bash
wiki                                        # open interactive TUI (same as `wiki tui`)
wiki --help                                 # show help

wiki import ~/notes/eng.rnote               # transcribe handwriting -> 10-raw/notes/eng.md
wiki ingest 10-raw/notes/audit-log.md       # extract raw source -> wiki pages
wiki ingest 10-raw/notes/foo.md --concurrency 4 --max-pages 30
wiki query "compare A and B"                # index-first query with live streaming
wiki query "compare A and B" --save         # save answer to 20-wiki/syntheses/
wiki query "compare A and B" --no-stream    # disable streaming output
wiki delete 10-raw/notes/audit-log.md       # remove/unlink wiki pages from a source
wiki lint                                   # detect orphans, broken links, graph stats
wiki reindex                                # rebuild vault/index.md from 20-wiki/
wiki version                                # print version
```

Pass `--vault <dir>` before any subcommand to target a specific vault.

## TUI Quick Reference

Press `?` in Normal mode (or `F1` from anywhere, including Insert mode) to open the scrollable help modal inside the TUI.

| Scope | Key | Action |
|---|---|---|
| **Global** | `1` / `2` / `3` / `4` | Switch tabs: Browse / Chat / Lint / Settings |
| | `L` | Toggle background job log drawer |
| | `ctrl+x` | Cancel running LLM / ingest job |
| | `?` / `F1` | Toggle scrollable help modal |
| | `q` | Quit |
| **Browse** | `j`/`k`, `g`/`G`, `ctrl+d`/`ctrl+u` | Navigate tree or scroll preview |
| | `h`/`l`, `Tab` | Switch focus (Tree / Preview / Links) |
| | `/` | Fuzzy filter files & titles (`Enter` apply, `Esc` clear) |
| | `o` | Toggle Links & Backlinks panel (`Enter` jumps to target) |
| | `y` / `Y` | Yank page body / path / `[[Title]]` |
| | `e` | Open current file in `$EDITOR` and reload on exit |
| | `i` / `d` / `r` | Ingest file / Delete pages (with confirm) / Reindex |
| **Chat** | `i` or `/` | Focus chat input (`Esc` returns to Normal mode) |
| | `Enter` | Send question (Input) or jump to page (Pages Used) |
| | `y` / `Y` | Yank latest answer (raw Markdown) / full transcript |
| | `s` / `c` | Save latest answer as synthesis / Clear chat |
| **Lint** | `a` / `o` / `b` | Filter All / Orphans / Broken links |
| | `Enter` / `e` / `r` | Jump to page in Browse / Edit in `$EDITOR` / Rescan |
| **Settings** | `h`/`l`, `Tab` | Switch focus (Profiles / Form) |
| | `Enter` / `a` / `d` | Activate profile / Add profile (preset via `Tab`) / Delete |
| | `i` / `v` / `ctrl+s` / `t` | Edit field / Toggle API key visibility / Save & hot-reload / Test connection |

## Development

```bash
go-task fmt         # format Go sources (gofmt -s -w .)
go-task check       # fmt:check + vet + lint + test -race
go-task test        # run unit tests with -race
go-task test:cover  # run tests with coverage report
go-task clean       # remove bin/ and coverage.out
```
