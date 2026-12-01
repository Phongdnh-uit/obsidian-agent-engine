package tui

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"wiki-engine/internal/parser"
)

type treeNode struct {
	Name     string
	RelPath  string
	AbsPath  string
	Title    string
	IsDir    bool
	Depth    int
	Expanded bool
	Children []*treeNode
}

type vaultTree struct {
	rootDir  string
	roots    []*treeNode
	allFiles []*treeNode
	filter   string
	cursor   int
	offset   int
}

func newVaultTree(rootDir string) *vaultTree {
	vt := &vaultTree{rootDir: rootDir}
	vt.Reload()
	return vt
}

// Reload rescans the vault directory while preserving expanded directory state
// and trying to keep the cursor on the previously selected path.
func (t *vaultTree) Reload() {
	expanded := make(map[string]bool)
	var prevRel string
	if sel := t.Selected(); sel != nil {
		prevRel = sel.RelPath
	}

	var collectExpanded func(nodes []*treeNode)
	collectExpanded = func(nodes []*treeNode) {
		for _, n := range nodes {
			if n.IsDir {
				expanded[n.RelPath] = n.Expanded
				collectExpanded(n.Children)
			}
		}
	}
	collectExpanded(t.roots)

	firstLoad := len(t.roots) == 0
	t.allFiles = nil
	t.roots = t.scanDir(t.rootDir, 0, expanded, firstLoad)

	if prevRel != "" {
		t.SelectRelPath(prevRel)
	} else {
		t.clampCursor()
	}
}

func (t *vaultTree) scanDir(dir string, depth int, expanded map[string]bool, firstLoad bool) []*treeNode {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	var dirs, files []*treeNode
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		abs := filepath.Join(dir, name)
		rel, err := filepath.Rel(t.rootDir, abs)
		if err != nil {
			continue
		}
		relSlash := filepath.ToSlash(rel)

		if e.IsDir() {
			exp := expanded[relSlash]
			if firstLoad && depth == 0 && (name == "10-raw" || name == "20-wiki") {
				exp = true
			}
			children := t.scanDir(abs, depth+1, expanded, firstLoad)
			if len(children) == 0 {
				continue
			}
			dirs = append(dirs, &treeNode{
				Name:     name,
				RelPath:  relSlash,
				AbsPath:  abs,
				IsDir:    true,
				Depth:    depth,
				Expanded: exp,
				Children: children,
			})
		} else if strings.HasSuffix(name, ".md") {
			meta, _, _ := parser.ReadPage(abs)
			title := meta.Get("title")
			if title == "" {
				title = strings.TrimSuffix(name, ".md")
			}
			node := &treeNode{
				Name:    name,
				RelPath: relSlash,
				AbsPath: abs,
				Title:   title,
				IsDir:   false,
				Depth:   depth,
			}
			files = append(files, node)
			t.allFiles = append(t.allFiles, node)
		}
	}

	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Name < dirs[j].Name })
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return append(dirs, files...)
}

func (t *vaultTree) SetFilter(q string) {
	q = strings.TrimSpace(q)
	if t.filter == q {
		return
	}
	t.filter = q
	t.cursor = 0
	t.offset = 0
	t.clampCursor()
}

func (t *vaultTree) Visible() []*treeNode {
	if t.filter != "" {
		q := strings.ToLower(t.filter)
		out := make([]*treeNode, 0, len(t.allFiles))
		for _, f := range t.allFiles {
			if fuzzyMatch(strings.ToLower(f.RelPath), q) || fuzzyMatch(strings.ToLower(f.Title), q) {
				out = append(out, f)
			}
		}
		return out
	}

	var out []*treeNode
	var walk func(nodes []*treeNode)
	walk = func(nodes []*treeNode) {
		for _, n := range nodes {
			out = append(out, n)
			if n.IsDir && n.Expanded {
				walk(n.Children)
			}
		}
	}
	walk(t.roots)
	return out
}

func (t *vaultTree) Selected() *treeNode {
	vis := t.Visible()
	if len(vis) == 0 || t.cursor < 0 || t.cursor >= len(vis) {
		return nil
	}
	return vis[t.cursor]
}

func (t *vaultTree) Move(delta int) {
	vis := t.Visible()
	if len(vis) == 0 {
		t.cursor = 0
		return
	}
	t.cursor += delta
	t.clampCursor()
}

func (t *vaultTree) Top() {
	t.cursor = 0
	t.offset = 0
}

func (t *vaultTree) Bottom() {
	vis := t.Visible()
	if len(vis) > 0 {
		t.cursor = len(vis) - 1
	}
}

func (t *vaultTree) ToggleSelectedDir() bool {
	sel := t.Selected()
	if sel == nil || !sel.IsDir {
		return false
	}
	sel.Expanded = !sel.Expanded
	t.clampCursor()
	return true
}

// SelectRelPath expands parent directories as needed and moves the cursor to relPath.
func (t *vaultTree) SelectRelPath(relPath string) bool {
	relPath = filepath.ToSlash(relPath)
	t.filter = ""

	var expandPath func(nodes []*treeNode) bool
	expandPath = func(nodes []*treeNode) bool {
		for _, n := range nodes {
			if n.RelPath == relPath {
				return true
			}
			if n.IsDir && expandPath(n.Children) {
				n.Expanded = true
				return true
			}
		}
		return false
	}
	if !expandPath(t.roots) {
		return false
	}

	for i, n := range t.Visible() {
		if n.RelPath == relPath {
			t.cursor = i
			return true
		}
	}
	return false
}

func (t *vaultTree) clampCursor() {
	vis := t.Visible()
	if len(vis) == 0 {
		t.cursor = 0
		t.offset = 0
		return
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor >= len(vis) {
		t.cursor = len(vis) - 1
	}
}

func (t *vaultTree) ensureVisible(height int) {
	if height <= 0 {
		return
	}
	if t.cursor < t.offset {
		t.offset = t.cursor
	}
	if t.cursor >= t.offset+height {
		t.offset = t.cursor - height + 1
	}
	if t.offset < 0 {
		t.offset = 0
	}
}

// fuzzyMatch returns true if all characters of pattern appear in text in order.
func fuzzyMatch(text, pattern string) bool {
	if pattern == "" {
		return true
	}
	if strings.Contains(text, pattern) {
		return true
	}
	pRunes := []rune(pattern)
	pi := 0
	for _, r := range text {
		if r == pRunes[pi] {
			pi++
			if pi == len(pRunes) {
				return true
			}
		}
	}
	return false
}
