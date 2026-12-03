package review

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// State is the whole review schedule, keyed by page RelPath.
type State struct {
	Pages map[string]PageState `json:"pages"`
}

// Load reads state from path. A missing file is an empty state, not an error:
// the first review session creates it.
func Load(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &State{Pages: map[string]PageState{}}, nil
		}
		return nil, fmt.Errorf("read review state %s: %w", path, err)
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parse review state %s: %w", path, err)
	}
	if s.Pages == nil {
		s.Pages = map[string]PageState{}
	}
	return &s, nil
}

// Save atomically writes state to path, creating parent directories.
func (s *State) Save(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create review dir %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode review state: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp review state: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("write temp review state: %w", err)
	}
	// Flush to disk before the rename, so a crash cannot leave an empty file
	// where the schedule used to be.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("sync temp review state: %w", err)
	}
	// CreateTemp makes 0600; the review layer is ordinary vault content.
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("chmod temp review state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("close temp review state: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("replace review state %s: %w", path, err)
	}
	return nil
}

// Get returns the page's schedule, or a fresh one if it was never reviewed.
func (s *State) Get(ref PageRef) PageState {
	if st, ok := s.Pages[ref.RelPath]; ok {
		// Title may have changed since the last review; follow the page.
		st.Title = ref.Title
		return st
	}
	return NewPageState(ref)
}

// Set stores a page's schedule.
func (s *State) Set(st PageState) {
	if s.Pages == nil {
		s.Pages = map[string]PageState{}
	}
	s.Pages[st.RelPath] = st
}

// Due filters candidates down to the pages worth reviewing today: never
// reviewed, or scheduled on or before today. Result order is by due date
// (oldest first, new pages first of all) then title, so a capped session
// reviews the most overdue pages.
func (s *State) Due(candidates []PageRef, today time.Time) []PageRef {
	cutoff := today.Format(DateLayout)
	due := make([]PageRef, 0, len(candidates))
	for _, ref := range candidates {
		st, seen := s.Pages[ref.RelPath]
		if !seen || st.Due == "" || st.Due <= cutoff {
			due = append(due, ref)
		}
	}
	sort.SliceStable(due, func(i, j int) bool {
		di := s.Pages[due[i].RelPath].Due
		dj := s.Pages[due[j].RelPath].Due
		if di != dj {
			return di < dj
		}
		return due[i].Title < due[j].Title
	})
	return due
}
