package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultLLMURL      = "http://localhost:11434/v1"
	DefaultModel       = "qwen3:4b"
	DefaultMaxChars    = 6000
	DefaultTimeoutSec  = 600
	DefaultConcurrency = 1
)

// Config holds runtime configuration for the wiki engine.
type Config struct {
	VaultDir      string
	ActiveProfile string
	LLMURL        string
	Model         string
	APIKey        string
	MaxChars      int
	Timeout       time.Duration
	Concurrency   int
}

// WikiDir returns the path to 20-wiki inside the vault.
func (c Config) WikiDir() string {
	return filepath.Join(c.VaultDir, "20-wiki")
}

// IndexPath returns the path to index.md inside the vault.
func (c Config) IndexPath() string {
	return filepath.Join(c.VaultDir, "index.md")
}

// ReviewDir returns the path to 30-review inside the vault.
func (c Config) ReviewDir() string {
	return filepath.Join(c.VaultDir, "30-review")
}

// ReviewStatePath returns the path to the spaced-repetition state file.
func (c Config) ReviewStatePath() string {
	return filepath.Join(c.ReviewDir(), "state.json")
}

// ReviewCardsDir returns the directory holding the last session's cards.
func (c Config) ReviewCardsDir() string {
	return filepath.Join(c.ReviewDir(), "cards")
}

// LogPath returns the path to log.md inside the vault.
func (c Config) LogPath() string {
	return filepath.Join(c.VaultDir, "log.md")
}

// ChatCompletionsURL returns the OpenAI-compatible chat completions endpoint.
func (c Config) ChatCompletionsURL() string {
	return strings.TrimRight(c.LLMURL, "/") + "/chat/completions"
}

// ModelsURL returns the OpenAI-compatible models listing endpoint.
func (c Config) ModelsURL() string {
	return strings.TrimRight(c.LLMURL, "/") + "/models"
}

// FromProfile builds a Config from an explicit profile and vault directory.
func FromProfile(profileName string, p Profile, vaultDir string) Config {
	return Config{
		VaultDir:      vaultDir,
		ActiveProfile: profileName,
		LLMURL:        strings.TrimRight(strings.TrimSpace(p.LLMURL), "/"),
		Model:         strings.TrimSpace(p.Model),
		APIKey:        strings.TrimSpace(p.APIKey),
		MaxChars:      p.MaxChars,
		Timeout:       time.Duration(p.TimeoutSec) * time.Second,
		Concurrency:   p.Concurrency,
	}
}

// Load resolves the vault directory, loads ~/.config/wiki/settings.json and .env
// files, and constructs a Config with precedence:
// CLI flags > process env > settings.json > .env > defaults.
func Load(vaultOverride string) (Config, error) {
	settings, hasSettings, err := LoadSettings()
	if err != nil {
		return Config{}, err
	}

	vaultDir, err := resolveVaultDir(vaultOverride, settings.VaultDir)
	if err != nil {
		return Config{}, err
	}

	// Read .env files without mutating process env so precedence stays exact:
	// process env > settings.json > .env > defaults.
	dotEnv := make(map[string]string)
	parseDotEnvInto(filepath.Join(filepath.Dir(vaultDir), ".env"), dotEnv)
	if cwd, err := os.Getwd(); err == nil {
		parseDotEnvInto(filepath.Join(cwd, ".env"), dotEnv)
	}

	var active Profile
	activeName := ""
	if hasSettings {
		active = settings.Active()
		activeName = settings.ActiveProfile
	}

	llmURL := resolveStr("LLM_URL", active.LLMURL, hasSettings, dotEnv, DefaultLLMURL)
	model := resolveStr("MODEL_NAME", active.Model, hasSettings, dotEnv, DefaultModel)
	apiKey := resolveStrAllowEmpty("LLM_API_KEY", active.APIKey, hasSettings, dotEnv, "")

	maxChars, err := resolveInt("MAX_CHARS", active.MaxChars, hasSettings, dotEnv, DefaultMaxChars)
	if err != nil || maxChars <= 0 {
		return Config{}, fmt.Errorf("invalid MAX_CHARS: must be > 0")
	}
	timeoutSec, err := resolveInt("LLM_TIMEOUT", active.TimeoutSec, hasSettings, dotEnv, DefaultTimeoutSec)
	if err != nil || timeoutSec <= 0 {
		return Config{}, fmt.Errorf("invalid LLM_TIMEOUT: must be > 0")
	}
	concurrency, err := resolveInt("LLM_CONCURRENCY", active.Concurrency, hasSettings, dotEnv, DefaultConcurrency)
	if err != nil || concurrency < 1 {
		return Config{}, fmt.Errorf("invalid LLM_CONCURRENCY: must be >= 1")
	}

	return Config{
		VaultDir:      vaultDir,
		ActiveProfile: activeName,
		LLMURL:        strings.TrimRight(llmURL, "/"),
		Model:         model,
		APIKey:        apiKey,
		MaxChars:      maxChars,
		Timeout:       time.Duration(timeoutSec) * time.Second,
		Concurrency:   concurrency,
	}, nil
}

// LoadDotEnv loads KEY=VALUE pairs from path into the process environment if
// the variable is not already set. Missing files are ignored.
func LoadDotEnv(path string) error {
	m, err := parseDotEnv(path)
	if err != nil {
		return err
	}
	for k, v := range m {
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
	return nil
}

func parseDotEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	out := make(map[string]string)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		val = strings.Trim(val, `"'`)
		if key == "" {
			continue
		}
		out[key] = val
	}
	return out, sc.Err()
}

func parseDotEnvInto(path string, dst map[string]string) {
	m, err := parseDotEnv(path)
	if err != nil || len(m) == 0 {
		return
	}
	for k, v := range m {
		if _, exists := dst[k]; !exists {
			dst[k] = v
		}
	}
}

func resolveVaultDir(override, settingsVault string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return filepath.Abs(expandHome(strings.TrimSpace(override)))
	}
	if envVault := strings.TrimSpace(os.Getenv("WIKI_VAULT")); envVault != "" {
		return filepath.Abs(expandHome(envVault))
	}

	// Walk upwards from cwd looking for a "vault" directory.
	if cwd, err := os.Getwd(); err == nil {
		if found, ok := findVaultUpwards(cwd); ok {
			return found, nil
		}
	}

	// Fallback to vault_dir saved in ~/.config/wiki/settings.json.
	if sv := strings.TrimSpace(settingsVault); sv != "" {
		return filepath.Abs(expandHome(sv))
	}

	// Fallback: walk upwards from executable directory.
	if exe, err := os.Executable(); err == nil {
		if realExe, err := filepath.EvalSymlinks(exe); err == nil {
			exe = realExe
		}
		if found, ok := findVaultUpwards(filepath.Dir(exe)); ok {
			return found, nil
		}
	}

	return "", fmt.Errorf("vault directory not found (pass --vault, set WIKI_VAULT, or run 'wiki config set vault_dir <path>')")
}

func findVaultUpwards(start string) (string, bool) {
	dir := start
	for {
		candidate := filepath.Join(dir, "vault")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// ExpandHome expands a leading ~ to the user's home directory.
func ExpandHome(p string) string {
	return expandHome(p)
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func resolveStr(envName, settingsVal string, hasSettings bool, dotEnv map[string]string, def string) string {
	if v, ok := os.LookupEnv(envName); ok {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	if hasSettings {
		if v := strings.TrimSpace(settingsVal); v != "" {
			return v
		}
	}
	if v := strings.TrimSpace(dotEnv[envName]); v != "" {
		return v
	}
	return def
}

func resolveStrAllowEmpty(envName, settingsVal string, hasSettings bool, dotEnv map[string]string, def string) string {
	if v, ok := os.LookupEnv(envName); ok {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	if hasSettings {
		if v := strings.TrimSpace(settingsVal); v != "" {
			return v
		}
		// If settings.json exists and active profile explicitly has empty API key,
		// do not leak an unrelated .env API key into a local profile like ollama.
		return ""
	}
	if v := strings.TrimSpace(dotEnv[envName]); v != "" {
		return v
	}
	return def
}

func resolveInt(envName string, settingsVal int, hasSettings bool, dotEnv map[string]string, def int) (int, error) {
	if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
		return strconv.Atoi(v)
	}
	if hasSettings && settingsVal > 0 {
		return settingsVal, nil
	}
	if v := strings.TrimSpace(dotEnv[envName]); v != "" {
		return strconv.Atoi(v)
	}
	return def, nil
}
