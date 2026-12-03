package graph

import (
	"path/filepath"
	"sort"
	"strings"

	"wiki-engine/internal/parser"
)

// PageMeta holds a page's path relative to 20-wiki/ and its parsed frontmatter.
type PageMeta struct {
	RelPath string
	Meta    parser.Meta
}

// Graph represents the wiki's directed [[wikilink]] graph.
type Graph struct {
	Titles   map[string]struct{}
	Outgoing map[string][]string
	Metas    map[string]PageMeta

	// byLower maps a lowercased title to its canonical form, so links resolve
	// even when the LLM writes "Routing And Navigation" for "Routing and
	// Navigation". Exact matches always win over a case-insensitive one.
	byLower map[string]string
}

// Resolve maps a [[link]] target to the canonical title of the page it points
// at, matching exactly first and ignoring case second. ok is false when no
// page matches.
func (g *Graph) Resolve(target string) (string, bool) {
	if _, exact := g.Titles[target]; exact {
		return target, true
	}
	canonical, ok := g.byLower[strings.ToLower(target)]
	return canonical, ok
}

// BrokenLink records a link from Source to a non-existent Target page.
type BrokenLink struct {
	Source string
	Target string
}

// Report summarizes link graph health.
type Report struct {
	Total   int
	Links   int
	Orphans []string
	Broken  []BrokenLink
}

// Build scans wikiDir and constructs the page link graph.
func Build(wikiDir string) (*Graph, error) {
	pages, err := parser.Pages(wikiDir)
	if err != nil {
		return nil, err
	}

	g := &Graph{
		Titles:   make(map[string]struct{}, len(pages)),
		Outgoing: make(map[string][]string, len(pages)),
		Metas:    make(map[string]PageMeta, len(pages)),
		byLower:  make(map[string]string, len(pages)),
	}
	for _, p := range pages {
		title := p.Meta.Get("title")
		if title == "" {
			title = strings.TrimSuffix(filepath.Base(p.RelPath), ".md")
		}
		g.Titles[title] = struct{}{}
		if lower := strings.ToLower(title); g.byLower[lower] == "" {
			g.byLower[lower] = title
		}
		g.Outgoing[title] = parser.Links(p.Body)
		g.Metas[title] = PageMeta{
			RelPath: p.RelPath,
			Meta:    p.Meta,
		}
	}
	return g, nil
}

// Analyze computes graph statistics, orphan pages, and broken links.
// A page with only self-links still counts as an orphan.
func Analyze(g *Graph) Report {
	inbound := make(map[string]int, len(g.Titles))
	for t := range g.Titles {
		inbound[t] = 0
	}

	brokenSet := make(map[BrokenLink]struct{})
	totalLinks := 0
	for src, targets := range g.Outgoing {
		totalLinks += len(targets)
		for _, target := range targets {
			if canonical, ok := g.Resolve(target); ok {
				if canonical != src {
					inbound[canonical]++
				}
			} else {
				brokenSet[BrokenLink{Source: src, Target: target}] = struct{}{}
			}
		}
	}

	orphans := make([]string, 0)
	for t, count := range inbound {
		if count == 0 {
			orphans = append(orphans, t)
		}
	}
	sort.Strings(orphans)

	broken := make([]BrokenLink, 0, len(brokenSet))
	for b := range brokenSet {
		broken = append(broken, b)
	}
	sort.Slice(broken, func(i, j int) bool {
		if broken[i].Source != broken[j].Source {
			return broken[i].Source < broken[j].Source
		}
		return broken[i].Target < broken[j].Target
	})

	return Report{
		Total:   len(g.Titles),
		Links:   totalLinks,
		Orphans: orphans,
		Broken:  broken,
	}
}
