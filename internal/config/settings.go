package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Profile defines connection and runtime settings for one LLM provider/model.
type Profile struct {
	LLMURL      string `json:"llm_url"`
	Model       string `json:"model"`
	APIKey      string `json:"api_key"`
	MaxChars    int    `json:"max_chars"`
	TimeoutSec  int    `json:"timeout_sec"`
	Concurrency int    `json:"concurrency"`
}

// Settings is the persistent user configuration stored at ~/.config/wiki/settings.json.
type Settings struct {
	VaultDir      string             `json:"vault_dir,omitempty"`
	ActiveProfile string             `json:"active_profile"`
	Profiles      map[string]Profile `json:"profiles"`
}

var presetOrder = []string{"ollama", "openai", "openrouter", "deepseek", "groq"}

var presets = map[string]Profile{
	"ollama": {
		LLMURL:      DefaultLLMURL,
		Model:       DefaultModel,
		MaxChars:    DefaultMaxChars,
		TimeoutSec:  DefaultTimeoutSec,
		Concurrency: DefaultConcurrency,
	},
	"openai": {
		LLMURL:      "https://api.openai.com/v1",
		Model:       "gpt-4o-mini",
		MaxChars:    DefaultMaxChars,
		TimeoutSec:  DefaultTimeoutSec,
		Concurrency: DefaultConcurrency,
	},
	"openrouter": {
		LLMURL:      "https://openrouter.ai/api/v1",
		Model:       "anthropic/claude-3.5-sonnet",
		MaxChars:    DefaultMaxChars,
		TimeoutSec:  DefaultTimeoutSec,
		Concurrency: DefaultConcurrency,
	},
	"deepseek": {
		LLMURL:      "https://api.deepseek.com/v1",
		Model:       "deepseek-chat",
		MaxChars:    DefaultMaxChars,
		TimeoutSec:  DefaultTimeoutSec,
		Concurrency: DefaultConcurrency,
	},
	"groq": {
		LLMURL:      "https://api.groq.com/openai/v1",
		Model:       "llama-3.3-70b-versatile",
		MaxChars:    DefaultMaxChars,
		TimeoutSec:  DefaultTimeoutSec,
		Concurrency: DefaultConcurrency,
	},
}

// PresetNames returns the list of built-in provider preset names in display order.
func PresetNames() []string {
	out := make([]string, len(presetOrder))
	copy(out, presetOrder)
	return out
}

// PresetProfile returns a copy of the named built-in preset.
func PresetProfile(name string) (Profile, bool) {
	p, ok := presets[strings.ToLower(strings.TrimSpace(name))]
	return p, ok
}

// DefaultSettings returns a fresh Settings populated with the default ollama profile.
func DefaultSettings() Settings {
	return Settings{
		ActiveProfile: "ollama",
		Profiles: map[string]Profile{
			"ollama": presets["ollama"],
		},
	}
}

// SettingsPath returns the path to settings.json, honoring $XDG_CONFIG_HOME.
func SettingsPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(expandHome(xdg), "wiki", "settings.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".config", "wiki", "settings.json"), nil
}

// LoadSettings reads ~/.config/wiki/settings.json. If the file does not exist,
// it returns (DefaultSettings(), false, nil).
func LoadSettings() (Settings, bool, error) {
	path, err := SettingsPath()
	if err != nil {
		return DefaultSettings(), false, err
	}
	return LoadSettingsFrom(path)
}

// LoadSettingsFrom reads settings from a specific path.
func LoadSettingsFrom(path string) (Settings, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultSettings(), false, nil
		}
		return Settings{}, false, fmt.Errorf("read settings %s: %w", path, err)
	}

	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, true, fmt.Errorf("parse settings %s: %w", path, err)
	}
	if s.Profiles == nil {
		s.Profiles = make(map[string]Profile)
	}
	for name, p := range s.Profiles {
		p.LLMURL = strings.TrimRight(strings.TrimSpace(p.LLMURL), "/")
		p.Model = strings.TrimSpace(p.Model)
		p.APIKey = strings.TrimSpace(p.APIKey)
		if p.MaxChars == 0 {
			p.MaxChars = DefaultMaxChars
		}
		if p.TimeoutSec == 0 {
			p.TimeoutSec = DefaultTimeoutSec
		}
		if p.Concurrency == 0 {
			p.Concurrency = DefaultConcurrency
		}
		s.Profiles[name] = p
	}
	if len(s.Profiles) == 0 {
		s.Profiles["ollama"] = presets["ollama"]
		s.ActiveProfile = "ollama"
	} else if _, ok := s.Profiles[s.ActiveProfile]; !ok {
		names := s.ProfileNames()
		s.ActiveProfile = names[0]
	}
	return s, true, nil
}

// SaveSettings validates and atomically writes settings to ~/.config/wiki/settings.json
// with 0600 permissions.
func SaveSettings(s Settings) error {
	path, err := SettingsPath()
	if err != nil {
		return err
	}
	return SaveSettingsTo(path, s)
}

// SaveSettingsTo validates and atomically writes settings to path with 0600 permissions.
func SaveSettingsTo(path string, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}

	// Normalize URLs before persisting.
	clean := Settings{
		VaultDir:      strings.TrimSpace(s.VaultDir),
		ActiveProfile: strings.TrimSpace(s.ActiveProfile),
		Profiles:      make(map[string]Profile, len(s.Profiles)),
	}
	for name, p := range s.Profiles {
		p.LLMURL = strings.TrimRight(strings.TrimSpace(p.LLMURL), "/")
		p.Model = strings.TrimSpace(p.Model)
		p.APIKey = strings.TrimSpace(p.APIKey)
		clean.Profiles[name] = p
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp settings file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("chmod temp settings file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("write temp settings file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close temp settings file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("replace settings file: %w", err)
	}
	return nil
}

// Validate checks that s has at least one valid profile and a valid active profile.
func (s Settings) Validate() error {
	if len(s.Profiles) == 0 {
		return fmt.Errorf("settings must define at least one profile")
	}
	if _, ok := s.Profiles[s.ActiveProfile]; !ok {
		return fmt.Errorf("active profile %q does not exist", s.ActiveProfile)
	}
	for name, p := range s.Profiles {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("profile name cannot be empty")
		}
		if err := p.Validate(); err != nil {
			return fmt.Errorf("profile %q: %w", name, err)
		}
	}
	return nil
}

// Validate checks a single Profile's fields.
func (p Profile) Validate() error {
	url := strings.TrimSpace(p.LLMURL)
	if url == "" || (!strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://")) {
		return fmt.Errorf("llm_url must start with http:// or https://")
	}
	if strings.TrimSpace(p.Model) == "" {
		return fmt.Errorf("model cannot be empty")
	}
	if p.MaxChars <= 0 {
		return fmt.Errorf("max_chars must be > 0")
	}
	if p.TimeoutSec <= 0 {
		return fmt.Errorf("timeout_sec must be > 0")
	}
	if p.Concurrency < 1 {
		return fmt.Errorf("concurrency must be >= 1")
	}
	return nil
}

// ProfileNames returns all profile names sorted alphabetically.
func (s Settings) ProfileNames() []string {
	names := make([]string, 0, len(s.Profiles))
	for k := range s.Profiles {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// Active returns the active Profile (or the default ollama preset if missing).
func (s Settings) Active() Profile {
	if p, ok := s.Profiles[s.ActiveProfile]; ok {
		return p
	}
	return presets["ollama"]
}

// MaskAPIKey returns a display-safe masked version of an API key.
func MaskAPIKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return "(none)"
	}
	if len(key) >= 8 {
		return "••••" + key[len(key)-4:]
	}
	return "••••"
}
