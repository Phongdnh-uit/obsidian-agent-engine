package main

import (
	"flag"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"wiki-engine/internal/config"
)

const configUsage = `Usage:
  wiki config path
  wiki config show
  wiki config use <profile>
  wiki config set <key> <value> [--profile <name>]
  wiki config add <name> [--preset ollama|openai|openrouter|deepseek|groq]
  wiki config rm <name>

Keys for 'set':
  vault_dir      default vault directory path
  llm_url        OpenAI-compatible base URL (http:// or https://)
  model          model name
  api_key        bearer token (empty string "" to clear)
  max_chars      max source characters per ingest call (> 0)
  timeout_sec    HTTP timeout in seconds (> 0)
  concurrency    concurrent worker count (>= 1)
`

func cmdConfig(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(configUsage)
		return nil
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "path":
		p, err := config.SettingsPath()
		if err != nil {
			return err
		}
		fmt.Println(p)
		return nil

	case "show":
		return cmdConfigShow()

	case "use":
		if len(rest) != 1 {
			return fmt.Errorf("usage: wiki config use <profile>")
		}
		return cmdConfigUse(rest[0])

	case "set":
		return cmdConfigSet(rest)

	case "add":
		return cmdConfigAdd(rest)

	case "rm", "remove", "delete":
		if len(rest) != 1 {
			return fmt.Errorf("usage: wiki config rm <name>")
		}
		return cmdConfigRemove(rest[0])

	default:
		return fmt.Errorf("unknown config subcommand %q\n\n%s", sub, configUsage)
	}
}

func cmdConfigShow() error {
	path, err := config.SettingsPath()
	if err != nil {
		return err
	}
	s, exists, err := config.LoadSettings()
	if err != nil {
		return err
	}

	status := "not saved yet (using defaults)"
	if exists {
		status = "loaded"
	}
	fmt.Printf("Settings file:  %s (%s)\n", path, status)
	if s.VaultDir != "" {
		fmt.Printf("Default vault:  %s\n", s.VaultDir)
	} else {
		fmt.Printf("Default vault:  (auto-detect)\n")
	}
	fmt.Printf("Active profile: %s\n\n", s.ActiveProfile)

	fmt.Println("Profiles:")
	for _, name := range s.ProfileNames() {
		p := s.Profiles[name]
		marker := " "
		if name == s.ActiveProfile {
			marker = "*"
		}
		fmt.Printf("  %s %s\n", marker, name)
		fmt.Printf("      llm_url:     %s\n", p.LLMURL)
		fmt.Printf("      model:       %s\n", p.Model)
		fmt.Printf("      api_key:     %s\n", config.MaskAPIKey(p.APIKey))
		fmt.Printf("      max_chars:   %d\n", p.MaxChars)
		fmt.Printf("      timeout_sec: %d\n", p.TimeoutSec)
		fmt.Printf("      concurrency: %d\n", p.Concurrency)
	}
	return nil
}

func cmdConfigUse(name string) error {
	s, _, err := config.LoadSettings()
	if err != nil {
		return err
	}
	if _, ok := s.Profiles[name]; !ok {
		return fmt.Errorf("profile %q not found (available: %s)", name, strings.Join(s.ProfileNames(), ", "))
	}
	s.ActiveProfile = name
	if err := config.SaveSettings(s); err != nil {
		return err
	}
	p := s.Active()
	fmt.Printf("Active profile -> %s (%s @ %s)\n", name, p.Model, p.LLMURL)
	return nil
}

func cmdConfigSet(args []string) error {
	fs := flag.NewFlagSet("config set", flag.ContinueOnError)
	profileFlag := fs.String("profile", "", "profile to modify (default: active profile)")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"profile": true})); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: wiki config set <key> <value> [--profile <name>]")
	}
	key := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	val := fs.Arg(1)

	s, _, err := config.LoadSettings()
	if err != nil {
		return err
	}

	if key == "vault_dir" || key == "vault" {
		if strings.TrimSpace(val) == "" {
			s.VaultDir = ""
		} else {
			abs, err := filepath.Abs(config.ExpandHome(strings.TrimSpace(val)))
			if err != nil {
				return err
			}
			s.VaultDir = abs
		}
		if err := config.SaveSettings(s); err != nil {
			return err
		}
		fmt.Printf("vault_dir = %s\n", s.VaultDir)
		return nil
	}

	target := strings.TrimSpace(*profileFlag)
	if target == "" {
		target = s.ActiveProfile
	}
	p, ok := s.Profiles[target]
	if !ok {
		return fmt.Errorf("profile %q not found", target)
	}

	switch key {
	case "llm_url", "url":
		p.LLMURL = strings.TrimRight(strings.TrimSpace(val), "/")
	case "model", "model_name":
		p.Model = strings.TrimSpace(val)
	case "api_key", "key":
		p.APIKey = strings.TrimSpace(val)
	case "max_chars":
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return fmt.Errorf("invalid max_chars %q: %w", val, err)
		}
		p.MaxChars = n
	case "timeout_sec", "timeout":
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return fmt.Errorf("invalid timeout_sec %q: %w", val, err)
		}
		p.TimeoutSec = n
	case "concurrency":
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return fmt.Errorf("invalid concurrency %q: %w", val, err)
		}
		p.Concurrency = n
	default:
		return fmt.Errorf("unknown key %q\n\n%s", key, configUsage)
	}

	s.Profiles[target] = p
	if err := config.SaveSettings(s); err != nil {
		return err
	}
	displayVal := val
	if key == "api_key" || key == "key" {
		displayVal = config.MaskAPIKey(p.APIKey)
	}
	fmt.Printf("[%s] %s = %s\n", target, key, displayVal)
	return nil
}

func cmdConfigAdd(args []string) error {
	fs := flag.NewFlagSet("config add", flag.ContinueOnError)
	preset := fs.String("preset", "ollama", "provider preset ("+strings.Join(config.PresetNames(), "|")+")")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"preset": true})); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: wiki config add <name> [--preset ollama|openai|openrouter|deepseek|groq]")
	}
	name := strings.TrimSpace(fs.Arg(0))
	if name == "" {
		return fmt.Errorf("profile name cannot be empty")
	}

	s, _, err := config.LoadSettings()
	if err != nil {
		return err
	}
	if _, exists := s.Profiles[name]; exists {
		return fmt.Errorf("profile %q already exists", name)
	}

	p, ok := config.PresetProfile(*preset)
	if !ok {
		return fmt.Errorf("unknown preset %q (available: %s)", *preset, strings.Join(config.PresetNames(), ", "))
	}

	s.Profiles[name] = p
	if err := config.SaveSettings(s); err != nil {
		return err
	}
	fmt.Printf("Added profile %q (preset=%s, url=%s, model=%s)\n", name, *preset, p.LLMURL, p.Model)
	return nil
}

func cmdConfigRemove(name string) error {
	s, _, err := config.LoadSettings()
	if err != nil {
		return err
	}
	if _, ok := s.Profiles[name]; !ok {
		return fmt.Errorf("profile %q not found", name)
	}
	if len(s.Profiles) <= 1 {
		return fmt.Errorf("cannot remove the last remaining profile")
	}
	delete(s.Profiles, name)
	if s.ActiveProfile == name {
		s.ActiveProfile = s.ProfileNames()[0]
	}
	if err := config.SaveSettings(s); err != nil {
		return err
	}
	fmt.Printf("Removed profile %q (active: %s)\n", name, s.ActiveProfile)
	return nil
}
