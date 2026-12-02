package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadDotEnvAndConfig(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))

	vaultDir := filepath.Join(tmp, "vault")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	envContent := "LLM_URL=http://localhost:11434/v1/\nMODEL_NAME=qwen3:8b\nMAX_CHARS=8000\nLLM_CONCURRENCY=4\n"
	if err := os.WriteFile(filepath.Join(tmp, ".env"), []byte(envContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Real env var takes precedence over .env.
	t.Setenv("MODEL_NAME", "override-model")
	t.Setenv("LLM_URL", "")
	t.Setenv("MAX_CHARS", "")
	t.Setenv("LLM_CONCURRENCY", "")
	t.Setenv("LLM_TIMEOUT", "")
	t.Setenv("LLM_API_KEY", "")
	_ = os.Unsetenv("LLM_URL")
	_ = os.Unsetenv("MAX_CHARS")
	_ = os.Unsetenv("LLM_CONCURRENCY")

	cfg, err := Load(vaultDir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Model != "override-model" {
		t.Fatalf("expected override-model, got %q", cfg.Model)
	}
	if cfg.ChatCompletionsURL() != "http://localhost:11434/v1/chat/completions" {
		t.Fatalf("unexpected url: %q", cfg.ChatCompletionsURL())
	}
	if cfg.MaxChars != 8000 {
		t.Fatalf("expected MaxChars 8000, got %d", cfg.MaxChars)
	}
	if cfg.Concurrency != 4 {
		t.Fatalf("expected Concurrency 4, got %d", cfg.Concurrency)
	}
}

func TestSettingsSaveLoadPermissionsAndPrecedence(t *testing.T) {
	tmp := t.TempDir()
	xdg := filepath.Join(tmp, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)

	vaultDir := filepath.Join(tmp, "my-vault")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Put a .env next to vault with lower-priority values.
	envContent := "LLM_URL=http://dotenv:1234/v1\nMODEL_NAME=dotenv-model\nLLM_API_KEY=dotenv-secret\nMAX_CHARS=4000\n"
	if err := os.WriteFile(filepath.Join(tmp, ".env"), []byte(envContent), 0o644); err != nil {
		t.Fatal(err)
	}

	s := Settings{
		VaultDir:      vaultDir,
		ActiveProfile: "openrouter",
		Profiles: map[string]Profile{
			"ollama": {
				LLMURL:      "http://localhost:11434/v1",
				Model:       "qwen3:4b",
				MaxChars:    6000,
				TimeoutSec:  600,
				Concurrency: 1,
			},
			"openrouter": {
				LLMURL:      "https://openrouter.ai/api/v1/",
				Model:       "anthropic/claude-3.5-sonnet",
				APIKey:      "sk-or-1234567890",
				MaxChars:    12000,
				TimeoutSec:  120,
				Concurrency: 3,
			},
		},
	}
	if err := SaveSettings(s); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}

	path, err := SettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 permissions on settings.json, got %o", perm)
	}

	// Clear env vars so settings.json wins over .env, except MODEL_NAME which overrides settings.json.
	for _, k := range []string{"WIKI_VAULT", "LLM_URL", "LLM_API_KEY", "MAX_CHARS", "LLM_TIMEOUT", "LLM_CONCURRENCY"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	t.Setenv("MODEL_NAME", "env-wins-model")

	// Run Load from an unrelated directory to verify vault_dir fallback from settings.json.
	otherDir := filepath.Join(tmp, "elsewhere")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origWD, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(otherDir); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.VaultDir != vaultDir {
		t.Fatalf("expected vaultDir %q from settings.json, got %q", vaultDir, cfg.VaultDir)
	}
	if cfg.ActiveProfile != "openrouter" {
		t.Fatalf("expected ActiveProfile openrouter, got %q", cfg.ActiveProfile)
	}
	if cfg.Model != "env-wins-model" {
		t.Fatalf("expected env override model, got %q", cfg.Model)
	}
	if cfg.LLMURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("expected settings.json URL, got %q", cfg.LLMURL)
	}
	if cfg.APIKey != "sk-or-1234567890" {
		t.Fatalf("expected settings.json APIKey, got %q", cfg.APIKey)
	}
	if cfg.MaxChars != 12000 || cfg.Timeout != 120*time.Second || cfg.Concurrency != 3 {
		t.Fatalf("unexpected numeric settings: %+v", cfg)
	}
}

func TestSettingsValidation(t *testing.T) {
	bad := Settings{
		ActiveProfile: "missing",
		Profiles: map[string]Profile{
			"ollama": {LLMURL: "http://localhost:11434/v1", Model: "qwen3:4b", MaxChars: 6000, TimeoutSec: 60, Concurrency: 1},
		},
	}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for missing active profile")
	}

	badURL := Profile{LLMURL: "localhost:11434", Model: "qwen3:4b", MaxChars: 6000, TimeoutSec: 60, Concurrency: 1}
	if err := badURL.Validate(); err == nil {
		t.Fatal("expected error for URL without scheme")
	}

	badConc := Profile{LLMURL: "http://localhost:11434/v1", Model: "qwen3:4b", MaxChars: 6000, TimeoutSec: 60, Concurrency: 0}
	if err := badConc.Validate(); err == nil {
		t.Fatal("expected error for concurrency < 1")
	}
}
