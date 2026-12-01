package wiki

import "fmt"

const (
	MaxQueryPages      = 8
	MaxPagesPerSource  = 30
	DefaultTemperature = 0.2
	QueryTemperature   = 0.3
)

func titlesSystemPrompt(maxPages int) string {
	return fmt.Sprintf(`You are a knowledge base editor. Read the source document and list the distinct topics that deserve their own wiki page.
Rules:
- One line per page. Nothing else: no numbering, no commentary, no blank lines.
- Each line is exactly: kind | Title
- kind is 'concept' for ideas, theories, patterns, algorithms.
  kind is 'entity' for tools, libraries, frameworks, projects, people.
- Title is in English, title case, at most 6 words, no quotes.
- One topic per page. Split broad topics into separate pages.
- Cover the WHOLE document. Every distinct section, list, cheatsheet or template in the source must belong to some page. Do not stop early.
- At most %d lines.

Example output:
concept | SQL Injection
entity | PreparedStatement
concept | Rate Limiting`, maxPages)
}

const transcribeSystemPrompt = `You transcribe one page of a handwritten note into Markdown.
Rules:
- Output the transcription only. No preamble, no commentary, no code fence.
- Keep the original language. Do NOT translate.
- Preserve structure: headings, bullet lists, tables. Write arrows as '->'.
- Plain text only: no LaTeX, no $...$ math.
- Mark unreadable writing as [illegible].
- Summarize a drawing in one bracketed line, e.g. [diagram: A -> B].
- If the page is blank, output nothing.`

const pageSystemPrompt = `You are a knowledge base editor writing ONE wiki page. Markdown.
Rules:
- Use ONLY information present in the source document. Add nothing from outside knowledge. If the document says little, write a short page.
- PRESERVE DETAIL VERBATIM. Copy sentence templates, example sentences, vocabulary lists, formulas, code, commands, numbers and table rows exactly as the source writes them. They are the whole point of the page: never paraphrase, merge or shorten them.
- Keep the source document's language. Do not translate quoted material.
- No length limit. A detailed topic gets a long page. Never pad with filler sentences about how the topic relates to other topics.
- Start with one summary sentence, then the detail.
- Link related pages as [[Page Title]], using titles from the page list.
- Do not repeat the page title as a heading. Do not add frontmatter.
- Output the page body only. No preamble, no closing remarks.`
