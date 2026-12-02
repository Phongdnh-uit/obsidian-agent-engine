package main

import (
	"path/filepath"
	"testing"

	"wiki-engine/internal/config"
)

func TestConfigCLIWorkflow(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))

	if code := run([]string{"config", "add", "or", "--preset", "openrouter"}); code != 0 {
		t.Fatalf("config add failed with code %d", code)
	}
	if code := run([]string{"config", "use", "or"}); code != 0 {
		t.Fatalf("config use failed with code %d", code)
	}
	if code := run([]string{"config", "set", "api_key", "sk-test-12345678"}); code != 0 {
		t.Fatalf("config set api_key failed with code %d", code)
	}
	if code := run([]string{"config", "set", "concurrency", "4"}); code != 0 {
		t.Fatalf("config set concurrency failed with code %d", code)
	}
	vaultPath := filepath.Join(tmp, "vault")
	if code := run([]string{"config", "set", "vault_dir", vaultPath}); code != 0 {
		t.Fatalf("config set vault_dir failed with code %d", code)
	}

	s, exists, err := config.LoadSettings()
	if err != nil || !exists {
		t.Fatalf("LoadSettings: exists=%v err=%v", exists, err)
	}
	if s.ActiveProfile != "or" {
		t.Fatalf("expected active profile 'or', got %q", s.ActiveProfile)
	}
	if s.VaultDir != vaultPath {
		t.Fatalf("expected vault_dir %q, got %q", vaultPath, s.VaultDir)
	}
	p := s.Active()
	if p.APIKey != "sk-test-12345678" || p.Concurrency != 4 {
		t.Fatalf("unexpected active profile: %+v", p)
	}

	// Removing non-last profile succeeds.
	if code := run([]string{"config", "rm", "ollama"}); code != 0 {
		t.Fatalf("config rm ollama failed with code %d", code)
	}
	// Removing last profile must fail.
	if code := run([]string{"config", "rm", "or"}); code == 0 {
		t.Fatalf("expected removing last profile to fail")
	}
}
