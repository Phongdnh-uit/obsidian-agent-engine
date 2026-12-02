package tui

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/lipgloss"

	"wiki-engine/internal/config"
)

type settingsFocus int

const (
	focusProfiles settingsFocus = iota
	focusForm
)

const (
	fieldLLMURL = iota
	fieldModel
	fieldAPIKey
	fieldMaxChars
	fieldTimeoutSec
	fieldConcurrency
	fieldVaultDir
	fieldCount
)

var fieldLabels = [fieldCount]string{
	"LLM URL",
	"Model",
	"API Key",
	"Max Chars",
	"Timeout (s)",
	"Concurrency",
	"Default Vault",
}

type settingsState struct {
	settings      config.Settings
	settingsPath  string
	names         []string
	profileCursor int
	fieldCursor   int
	focus         settingsFocus

	editing   bool
	adding    bool
	presetIdx int
	revealKey bool
	dirty     bool

	fields [fieldCount]string
	input  textinput.Model
}

func newSettingsState(runtimeCfg config.Config) settingsState {
	path, _ := config.SettingsPath()
	s, exists, err := config.LoadSettings()
	if err != nil {
		s = config.DefaultSettings()
	}
	if !exists {
		// Seed initial profile with the effective runtime config so the form
		// accurately reflects what the engine is currently using.
		timeoutSec := int(runtimeCfg.Timeout / time.Second)
		if timeoutSec <= 0 {
			timeoutSec = config.DefaultTimeoutSec
		}
		maxChars := runtimeCfg.MaxChars
		if maxChars <= 0 {
			maxChars = config.DefaultMaxChars
		}
		conc := runtimeCfg.Concurrency
		if conc < 1 {
			conc = config.DefaultConcurrency
		}
		url := runtimeCfg.LLMURL
		if url == "" {
			url = config.DefaultLLMURL
		}
		model := runtimeCfg.Model
		if model == "" {
			model = config.DefaultModel
		}
		s = config.Settings{
			VaultDir:      runtimeCfg.VaultDir,
			ActiveProfile: "ollama",
			Profiles: map[string]config.Profile{
				"ollama": {
					LLMURL:      url,
					Model:       model,
					APIKey:      runtimeCfg.APIKey,
					MaxChars:    maxChars,
					TimeoutSec:  timeoutSec,
					Concurrency: conc,
				},
			},
		}
	}

	ti := textinput.New()
	ti.Prompt = ""
	ti.CharLimit = 512

	st := settingsState{
		settings:     s,
		settingsPath: path,
		focus:        focusProfiles,
		input:        ti,
	}
	st.syncNames(s.ActiveProfile)
	st.loadFieldsFromSelected()
	return st
}

func (st *settingsState) syncNames(selectName string) {
	st.names = st.settings.ProfileNames()
	st.profileCursor = 0
	for i, n := range st.names {
		if n == selectName {
			st.profileCursor = i
			break
		}
	}
}

func (st *settingsState) selectedProfileName() string {
	if len(st.names) == 0 || st.profileCursor < 0 || st.profileCursor >= len(st.names) {
		return st.settings.ActiveProfile
	}
	return st.names[st.profileCursor]
}

func (st *settingsState) loadFieldsFromSelected() {
	name := st.selectedProfileName()
	p := st.settings.Profiles[name]
	st.fields[fieldLLMURL] = p.LLMURL
	st.fields[fieldModel] = p.Model
	st.fields[fieldAPIKey] = p.APIKey
	st.fields[fieldMaxChars] = strconv.Itoa(p.MaxChars)
	st.fields[fieldTimeoutSec] = strconv.Itoa(p.TimeoutSec)
	st.fields[fieldConcurrency] = strconv.Itoa(p.Concurrency)
	st.fields[fieldVaultDir] = st.settings.VaultDir
	st.dirty = false
}

func (st *settingsState) startEditField() {
	st.editing = true
	st.input.SetValue(st.fields[st.fieldCursor])
	st.input.CursorEnd()
	st.input.Focus()
}

func (st *settingsState) commitEditField() {
	if !st.editing {
		return
	}
	val := strings.TrimSpace(st.input.Value())
	if val != st.fields[st.fieldCursor] {
		st.fields[st.fieldCursor] = val
		st.dirty = true
	}
	st.editing = false
	st.input.Blur()
}

func (st *settingsState) cancelEditField() {
	st.editing = false
	st.input.Blur()
}

func (st *settingsState) startAddProfile() {
	st.adding = true
	st.presetIdx = 0
	st.input.SetValue("")
	st.input.Placeholder = "profile name (e.g. openai, work)"
	st.input.Focus()
}

func (st *settingsState) cancelAddProfile() {
	st.adding = false
	st.input.Placeholder = ""
	st.input.Blur()
}

func (st *settingsState) buildDraftProfile() (config.Profile, string, error) {
	maxChars, err := strconv.Atoi(strings.TrimSpace(st.fields[fieldMaxChars]))
	if err != nil {
		return config.Profile{}, "", fmt.Errorf("invalid Max Chars: %w", err)
	}
	timeoutSec, err := strconv.Atoi(strings.TrimSpace(st.fields[fieldTimeoutSec]))
	if err != nil {
		return config.Profile{}, "", fmt.Errorf("invalid Timeout (s): %w", err)
	}
	conc, err := strconv.Atoi(strings.TrimSpace(st.fields[fieldConcurrency]))
	if err != nil {
		return config.Profile{}, "", fmt.Errorf("invalid Concurrency: %w", err)
	}

	p := config.Profile{
		LLMURL:      strings.TrimRight(strings.TrimSpace(st.fields[fieldLLMURL]), "/"),
		Model:       strings.TrimSpace(st.fields[fieldModel]),
		APIKey:      strings.TrimSpace(st.fields[fieldAPIKey]),
		MaxChars:    maxChars,
		TimeoutSec:  timeoutSec,
		Concurrency: conc,
	}
	if err := p.Validate(); err != nil {
		return config.Profile{}, "", err
	}

	vault := strings.TrimSpace(st.fields[fieldVaultDir])
	if vault != "" {
		abs, err := filepath.Abs(config.ExpandHome(vault))
		if err != nil {
			return config.Profile{}, "", fmt.Errorf("invalid Vault path: %w", err)
		}
		vault = abs
	}
	return p, vault, nil
}

func (st *settingsState) render(width, height int) string {
	leftW := max(26, min(34, width*28/100))
	rightW := max(30, width-leftW)

	left := st.renderProfilesPane(leftW, height)
	right := st.renderFormPane(rightW, height)
	return lipgloss.JoinHorizontal(lipgloss.Top, left, right)
}

func (st *settingsState) renderProfilesPane(width, height int) string {
	innerW := max(10, width-2)
	innerH := max(4, height-2)

	focused := st.focus == focusProfiles && !st.editing
	title := stylePaneTitle.Render("Profiles")
	if focused {
		title = stylePaneTitleFocused.Render("Profiles")
	}

	var lines []string
	lines = append(lines, title, "")

	for i, name := range st.names {
		marker := "  "
		if name == st.settings.ActiveProfile {
			marker = "* "
		}
		p := st.settings.Profiles[name]
		label := truncateText(fmt.Sprintf("%s%s", marker, name), innerW)
		if i == st.profileCursor {
			if focused {
				lines = append(lines, styleSelectedRow.Width(innerW).Render(label))
			} else {
				lines = append(lines, styleSelectedRowUnfocused.Render(label))
			}
		} else {
			lines = append(lines, label)
		}
		sub := truncateText("    "+p.Model, innerW)
		lines = append(lines, styleMuted.Render(sub))
	}

	if st.adding {
		presets := config.PresetNames()
		presetName := presets[st.presetIdx%len(presets)]
		lines = append(lines,
			"",
			styleAccent.Bold(true).Render("New Profile"),
			styleMuted.Render("Name: ")+st.input.View(),
			styleMuted.Render("Preset (Tab): ")+styleSuccess.Render(presetName),
			styleMuted.Render("Enter add · Esc cancel"),
		)
	} else {
		lines = append(lines,
			"",
			styleMuted.Render("* active profile"),
			styleMuted.Render("Enter activate · a add · d del"),
		)
	}

	box := stylePane
	if focused {
		box = stylePaneFocused
	}
	return box.Width(innerW).Height(innerH).Render(strings.Join(lines, "\n"))
}

func (st *settingsState) renderFormPane(width, height int) string {
	innerW := max(20, width-2)
	innerH := max(4, height-2)

	focused := st.focus == focusForm || st.editing
	selName := st.selectedProfileName()
	titleText := fmt.Sprintf("Settings · %s", selName)
	if selName == st.settings.ActiveProfile {
		titleText += " (active)"
	}
	if st.dirty {
		titleText += " [modified]"
	}
	title := stylePaneTitle.Render(titleText)
	if focused {
		title = stylePaneTitleFocused.Render(titleText)
	}

	var lines []string
	lines = append(lines,
		title,
		styleMuted.Render(truncateText("File: "+st.settingsPath, innerW)),
		"",
	)

	labelW := 15
	valW := max(12, innerW-labelW-3)

	for i := 0; i < fieldCount; i++ {
		if i == fieldVaultDir {
			lines = append(lines, styleMuted.Render(strings.Repeat("─", min(innerW, 48))))
		}
		lbl := fmt.Sprintf("%-*s", labelW, fieldLabels[i]+":")
		val := st.fields[i]
		if i == fieldAPIKey && !st.revealKey && !(st.editing && st.fieldCursor == i) {
			val = config.MaskAPIKey(val)
		}

		isSelected := i == st.fieldCursor
		if st.editing && isSelected {
			st.input.Width = valW
			row := styleAccent.Bold(true).Render(lbl) + " " + st.input.View()
			lines = append(lines, row)
			continue
		}

		displayVal := truncateText(val, valW)
		if displayVal == "" {
			displayVal = styleMuted.Render("(empty)")
		}
		rowText := lbl + " " + displayVal
		if isSelected {
			if focused {
				lines = append(lines, styleSelectedRow.Width(innerW).Render(truncateText(lbl+" "+val, innerW)))
			} else {
				lines = append(lines, styleSelectedRowUnfocused.Render(truncateText(lbl+" "+val, innerW)))
			}
		} else {
			lines = append(lines, rowText)
		}
	}

	lines = append(lines,
		"",
		styleMuted.Render("i / Enter edit field · v show/hide API key · ctrl+s save & apply · t test connection"),
	)

	box := stylePane
	if focused {
		box = stylePaneFocused
	}
	return box.Width(innerW).Height(innerH).Render(strings.Join(lines, "\n"))
}

// testLLMConnection performs a lightweight GET /models request against the profile endpoint.
func testLLMConnection(ctx context.Context, p config.Profile) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	endpoint := strings.TrimRight(p.LLMURL, "/") + "/models"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	if p.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.APIKey)
	}

	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP %d from %s", resp.StatusCode, endpoint)
	}
	return fmt.Sprintf("connection OK (%s · HTTP %d)", p.Model, resp.StatusCode), nil
}
