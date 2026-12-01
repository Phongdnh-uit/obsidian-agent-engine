package tui

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/aymanbagabas/go-osc52/v2"
)

// yankToClipboard copies text to the system clipboard using Wayland (wl-copy),
// X11 (xclip/xsel), macOS (pbcopy), or falls back to OSC 52 terminal escape.
func yankToClipboard(text string) error {
	if text == "" {
		return fmt.Errorf("nothing to yank")
	}

	candidates := [][]string{}
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		candidates = append(candidates, []string{"wl-copy"})
	}
	if os.Getenv("DISPLAY") != "" {
		candidates = append(candidates,
			[]string{"xclip", "-selection", "clipboard"},
			[]string{"xsel", "--clipboard", "--input"},
		)
	}
	candidates = append(candidates,
		[]string{"wl-copy"},
		[]string{"xclip", "-selection", "clipboard"},
		[]string{"xsel", "--clipboard", "--input"},
		[]string{"pbcopy"},
	)

	seen := make(map[string]bool)
	for _, args := range candidates {
		bin := args[0]
		if seen[bin] {
			continue
		}
		seen[bin] = true
		if _, err := exec.LookPath(bin); err != nil {
			continue
		}
		cmd := exec.Command(bin, args[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}

	// Fallback: OSC 52 works over SSH / modern terminals without local tools.
	_, err := osc52.New(text).WriteTo(os.Stderr)
	return err
}
