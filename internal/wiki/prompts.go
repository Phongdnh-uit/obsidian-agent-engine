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

// Review limits. MaxReviewPages is deliberately small: a whole session is two
// LLM calls, so every page's content shares one prompt and one JSON response.
const (
	MaxReviewPages     = 5
	MinCardsPerPage    = 3
	MaxCardsPerPage    = 5
	ReviewTemperature  = 0.3
	ReviewMaxPageChars = 4000
)

func makeCardsSystemPrompt() string {
	return fmt.Sprintf(`You write recall questions from wiki pages, for spaced-repetition review.
Rules:
- Output a JSON array ONLY. No prose, no code fence, no trailing commas.
- Each element: {"page": "<exact page title>", "question": "...", "answer": "..."}
- Per page, write %d to %d cards. One card tests exactly ONE fact or idea.
- "page" must be copied exactly from the page heading given to you.
- Write question and answer in the SAME LANGUAGE as that page's content.
- "answer" is the reference answer: short, concrete, enough to grade against.
- Ask what the page actually states. Never invent facts the page does not contain.
- Prefer questions about definitions, defaults, mechanisms, trade-offs and pitfalls.
- Do not ask meta questions about the wiki itself (titles, links, tags).

Example output:
[{"page":"Transactional Propagation","question":"Propagation mặc định của @Transactional là gì?","answer":"REQUIRED"}]`,
		MinCardsPerPage, MaxCardsPerPage)
}

const gradeCardsSystemPrompt = `You grade a learner's recall answers against reference answers.
Rules:
- Output a JSON array ONLY. No prose, no code fence, no trailing commas.
- Each element: {"index": <number>, "quality": <0-5>, "missing": "..."}
- "index" is the card index given in the input. Return one element per card.
- "quality" uses the SuperMemo scale: 5 perfect, 4 correct with hesitation,
  3 correct but barely, 2 wrong yet familiar, 1 wrong, 0 no answer at all.
- Grade the MEANING, not the wording. A correct answer phrased differently is 5.
- An empty answer is always 0.
- "missing" names what the learner left out or got wrong, in the SAME LANGUAGE
  as the card. Empty string when the answer was complete.
- Be strict about facts and forgiving about phrasing.`
