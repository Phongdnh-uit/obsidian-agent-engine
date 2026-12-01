package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnvAndConfig(t *testing.T) {
	tmp := t.TempDir()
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
