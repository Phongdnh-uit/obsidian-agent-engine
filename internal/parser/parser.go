package parser

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	reWikilink    = regexp.MustCompile(`\[\[([^\]|#]+)`)
	reSlugStrip   = regexp.MustCompile(`[^a-z0-9]+`)
	reYAMLSpecial = regexp.MustCompile(`[:#\[\]{}&*!|>'"%@` + "`" + `]|^\s|\s$`)
	reMultiSpace  = regexp.MustCompile(`\s+`)
)

// Field represents a single frontmatter key-value entry.
// Value is either a string or []string.
type Field struct {
	Key   string
	Value any
}

// Meta stores YAML frontmatter fields while preserving insertion order.
type Meta struct {
	Fields []Field
}

// NewMeta creates a Meta from a slice of fields.
func NewMeta(fields ...Field) Meta {
	return Meta{Fields: fields}
}

// Get returns the string value for key, or "" if absent or not a string.
func (m Meta) Get(key string) string {
	for _, f := range m.Fields {
		if f.Key == key {
			if s, ok := f.Value.(string); ok {
				return s
			}
			return ""
		}
	}
	return ""
}

// GetList returns the string slice for key. If the stored value is a non-empty
// string, it returns a single-element slice.
func (m Meta) GetList(key string) []string {
	for _, f := range m.Fields {
		if f.Key == key {
			switch v := f.Value.(type) {
			case []string:
				out := make([]string, len(v))
				copy(out, v)
				return out
			case string:
				if v == "" {
					return nil
				}
				return []string{v}
			}
		}
	}
	return nil
}

// Set updates an existing key in place or appends a new field.
func (m *Meta) Set(key string, val any) {
	for i := range m.Fields {
		if m.Fields[i].Key == key {
			m.Fields[i].Value = val
			return
		}
	}
	m.Fields = append(m.Fields, Field{Key: key, Value: val})
}

// Len returns the number of frontmatter fields.
func (m Meta) Len() int {
	return len(m.Fields)
}

// Page represents a markdown file loaded from the vault.
type Page struct {
	RelPath string
	Meta    Meta
	Body    string
}

func yamlScalar(val string) string {
	s := strings.Join(strings.Fields(val), " ")
	if s == "" || reYAMLSpecial.MatchString(s) {
		escaped := strings.ReplaceAll(s, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		return `"` + escaped + `"`
	}
	return s
}

func unquote(val string) string {
	if len(val) >= 2 && val[0] == val[len(val)-1] && (val[0] == '"' || val[0] == '\'') {
		inner := val[1 : len(val)-1]
		inner = strings.ReplaceAll(inner, `\"`, `"`)
		inner = strings.ReplaceAll(inner, `\\`, `\`)
		return inner
	}
	return val
}

// SplitFrontmatter parses leading YAML frontmatter and returns (Meta, body).
// If no valid frontmatter block exists, returns (empty Meta, original text).
func SplitFrontmatter(text string) (Meta, string) {
	if !strings.HasPrefix(text, "---") {
		return Meta{}, text
	}
	parts := strings.SplitN(text, "---", 3)
	if len(parts) < 3 {
		return Meta{}, text
	}

	var meta Meta
	var currentKey string
	for _, line := range strings.Split(parts[1], "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") && currentKey != "" {
			item := unquote(strings.TrimSpace(trimmed[2:]))
			existing := meta.GetList(currentKey)
			meta.Set(currentKey, append(existing, item))
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		currentKey = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
			inner := strings.TrimSpace(val[1 : len(val)-1])
			var items []string
			if inner != "" {
				for _, part := range strings.Split(inner, ",") {
					p := strings.TrimSpace(part)
					if p != "" {
						items = append(items, unquote(p))
					}
				}
			}
			meta.Set(currentKey, items)
		} else {
			meta.Set(currentKey, unquote(val))
		}
	}
	return meta, parts[2]
}

// DumpFrontmatter serializes Meta into a YAML frontmatter block including --- delimiters.
func DumpFrontmatter(meta Meta) string {
	var b strings.Builder
	b.WriteString("---\n")
	for _, f := range meta.Fields {
		switch v := f.Value.(type) {
		case []string:
			if len(v) == 0 {
				b.WriteString(f.Key + ": []\n")
			} else {
				b.WriteString(f.Key + ":\n")
				for _, item := range v {
					b.WriteString("  - " + yamlScalar(item) + "\n")
				}
			}
		case string:
			b.WriteString(f.Key + ": " + yamlScalar(v) + "\n")
		}
	}
	b.WriteString("---\n")
	return b.String()
}

// Links extracts target page titles from [[wikilinks]], stripping aliases and anchors.
func Links(text string) []string {
	matches := reWikilink.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if t := strings.TrimSpace(m[1]); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// Slug converts a title like "Audit Log!" into "audit-log".
func Slug(title string) string {
	s := reSlugStrip.ReplaceAllString(strings.ToLower(title), "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "untitled"
	}
	return s
}

// CleanTitle strips markdown formatting wrappers models attach to titles.
func CleanTitle(raw string) string {
	t := strings.TrimSpace(raw)
	for range 4 {
		before := t
		t = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(t), "#"))
		t = strings.TrimSpace(strings.Trim(t, "*_`\"'‘’“”"))
		if t == before {
			break
		}
	}
	return reMultiSpace.ReplaceAllString(t, " ")
}

// StripTitleEcho removes leading lines that merely repeat the page title.
func StripTitleEcho(body, title string) string {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	want := strings.ToLower(strings.TrimSpace(title))
	for len(lines) > 0 {
		first := strings.ToLower(CleanTitle(lines[0]))
		if first == "" || first == want {
			lines = lines[1:]
		} else {
			break
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// ReadPage reads a markdown page and parses its frontmatter.
// If the file does not exist, it returns an empty Meta, empty body, and nil error.
func ReadPage(path string) (Meta, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Meta{}, "", nil
		}
		return Meta{}, "", err
	}
	meta, body := SplitFrontmatter(string(data))
	return meta, body, nil
}

// WritePage writes a markdown page with YAML frontmatter, creating parent directories.
func WritePage(path string, meta Meta, body string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	content := DumpFrontmatter(meta) + strings.TrimSpace(body) + "\n"
	return os.WriteFile(path, []byte(content), 0o644)
}

// Pages walks root and returns all non-hidden .md files sorted by relative path.
func Pages(root string) ([]Page, error) {
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var pages []Page
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".md") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		meta, body, err := ReadPage(path)
		if err != nil {
			return err
		}
		pages = append(pages, Page{
			RelPath: filepath.ToSlash(rel),
			Meta:    meta,
			Body:    body,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(pages, func(i, j int) bool {
		return pages[i].RelPath < pages[j].RelPath
	})
	return pages, nil
}
