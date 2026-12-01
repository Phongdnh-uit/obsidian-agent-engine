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
	VaultDir    string
	LLMURL      string
	Model       string
	APIKey      string
	MaxChars    int
	Timeout     time.Duration
	Concurrency int
}

// WikiDir returns the path to 20-wiki inside the vault.
func (c Config) WikiDir() string {
	return filepath.Join(c.VaultDir, "20-wiki")
}

// IndexPath returns the path to index.md inside the vault.
func (c Config) IndexPath() string {
	return filepath.Join(c.VaultDir, "index.md")
}

// LogPath returns the path to log.md inside the vault.
func (c Config) LogPath() string {
	return filepath.Join(c.VaultDir, "log.md")
}

// ChatCompletionsURL returns the OpenAI-compatible chat completions endpoint.
func (c Config) ChatCompletionsURL() string {
	return strings.TrimRight(c.LLMURL, "/") + "/chat/completions"
}

// Load resolves the vault directory, loads .env files (without overriding real
// environment variables), and constructs a Config.
func Load(vaultOverride string) (Config, error) {
	vaultDir, err := resolveVaultDir(vaultOverride)
	if err != nil {
		return Config{}, err
	}

	// Load .env from vault's parent directory first, then current working directory.
	// Existing process environment variables always take precedence.
	loadDotEnv(filepath.Join(filepath.Dir(vaultDir), ".env"))
	if cwd, err := os.Getwd(); err == nil {
		loadDotEnv(filepath.Join(cwd, ".env"))
	}

	maxChars, err := envInt("MAX_CHARS", DefaultMaxChars)
	if err != nil {
		return Config{}, fmt.Errorf("invalid MAX_CHARS: %w", err)
	}
	timeoutSec, err := envInt("LLM_TIMEOUT", DefaultTimeoutSec)
	if err != nil {
		return Config{}, fmt.Errorf("invalid LLM_TIMEOUT: %w", err)
	}
	concurrency, err := envInt("LLM_CONCURRENCY", DefaultConcurrency)
	if err != nil || concurrency < 1 {
		return Config{}, fmt.Errorf("invalid LLM_CONCURRENCY: must be >= 1")
	}

	return Config{
		VaultDir:    vaultDir,
		LLMURL:      strings.TrimRight(envStr("LLM_URL", DefaultLLMURL), "/"),
		Model:       envStr("MODEL_NAME", DefaultModel),
		APIKey:      envStr("LLM_API_KEY", ""),
		MaxChars:    maxChars,
		Timeout:     time.Duration(timeoutSec) * time.Second,
		Concurrency: concurrency,
	}, nil
}

// LoadDotEnv loads KEY=VALUE pairs from path into the process environment if
// the variable is not already set. Missing files are ignored.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()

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
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
	return sc.Err()
}

func loadDotEnv(path string) {
	_ = LoadDotEnv(path)
}

func resolveVaultDir(override string) (string, error) {
	if override != "" {
		return filepath.Abs(expandHome(override))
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

	// Fallback: walk upwards from executable directory.
	if exe, err := os.Executable(); err == nil {
		if realExe, err := filepath.EvalSymlinks(exe); err == nil {
			exe = realExe
		}
		if found, ok := findVaultUpwards(filepath.Dir(exe)); ok {
			return found, nil
		}
	}

	return "", fmt.Errorf("vault directory not found (pass --vault or set WIKI_VAULT)")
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

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func envStr(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		v = strings.TrimSpace(v)
		if v != "" {
			return v
		}
	}
	return def
}

func envInt(name string, def int) (int, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def, nil
	}
	return strconv.Atoi(v)
}
