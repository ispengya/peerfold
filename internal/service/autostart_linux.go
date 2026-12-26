//go:build linux

package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ── Auto-start (XDG autostart) ──────────────────────────────
//
// Desktop Linux reads ~/.config/autostart/*.desktop on login. That is the
// portable user-level hook across GNOME, KDE, XFCE and friends.
//
// Headless servers have no desktop session; the README documents a systemd
// user unit for that case rather than inventing a second installer here.

func autoStartDesktopPath(component string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "autostart", "peerfold-"+component+".desktop"), nil
}

// SetAutoStart writes an XDG autostart entry for a component.
func SetAutoStart(component, args string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path, err := autoStartDesktopPath(component)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	execLine := quoteDesktopArg(exe)
	for _, a := range strings.Fields(args) {
		execLine += " " + quoteDesktopArg(a)
	}
	content := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=peerfold %s
Comment=peerfold federated filesystem
Exec=%s
Terminal=false
X-GNOME-Autostart-enabled=true
`, component, execLine)
	return os.WriteFile(path, []byte(content), 0o644)
}

// RemoveAutoStart deletes the XDG autostart entry.
func RemoveAutoStart(component string) error {
	path, err := autoStartDesktopPath(component)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// HasAutoStart reports whether an XDG autostart entry exists.
func HasAutoStart(component string) bool {
	path, err := autoStartDesktopPath(component)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// quoteDesktopArg quotes one Exec= argument if it contains spaces or quotes.
// The Desktop Entry spec has its own escaping rules; this covers the paths a
// peerfold install actually produces.
func quoteDesktopArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"'\\") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
