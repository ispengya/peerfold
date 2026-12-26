//go:build windows

package service

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ── Auto-start (Windows registry) ───────────────────────────

const autoStartRegPath = `Software\Microsoft\Windows\CurrentVersion\Run`

// SetAutoStart registers a component to start on login.
func SetAutoStart(component, args string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	value := fmt.Sprintf(`"%s" %s`, exe, args)
	return writeRegistry(autoStartRegPath, "peerfold-"+component, value)
}

// RemoveAutoStart removes the auto-start registration.
func RemoveAutoStart(component string) error {
	return deleteRegistry(autoStartRegPath, "peerfold-"+component)
}

// HasAutoStart checks if a component is registered for auto-start.
func HasAutoStart(component string) bool {
	_, err := readRegistry(autoStartRegPath, "peerfold-"+component)
	return err == nil
}

// ── Registry helpers (via reg.exe) ──────────────────────────

func writeRegistry(path, name, value string) error {
	cmd := exec.Command("reg", "add",
		`HKCU\`+path, "/v", name, "/t", "REG_SZ", "/d", value, "/f")
	return cmd.Run()
}

func readRegistry(path, name string) (string, error) {
	cmd := exec.Command("reg", "query",
		`HKCU\`+path, "/v", name)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	// Parse output: "name    REG_SZ    value"
	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, name) {
			parts := strings.SplitN(line, "REG_SZ", 2)
			if len(parts) == 2 {
				return strings.TrimSpace(parts[1]), nil
			}
		}
	}
	return "", fmt.Errorf("not found")
}

func deleteRegistry(path, name string) error {
	cmd := exec.Command("reg", "delete",
		`HKCU\`+path, "/v", name, "/f")
	return cmd.Run()
}
