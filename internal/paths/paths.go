// Package paths defines the per-user data layout shared by every entry point.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const DefaultMountName = "Peerfold Drive"

func Root(home string) string { return filepath.Join(home, "Peerfold") }

func ComponentDir(home, component string) (string, error) {
	if component == "" || component == "." || component == ".." || strings.ContainsAny(component, "/\\\x00\r\n:") {
		return "", fmt.Errorf("invalid component name %q", component)
	}
	switch {
	case component == "server", component == "mount":
		return filepath.Join(Root(home), component), nil
	case strings.HasPrefix(component, "client-"):
		name := strings.TrimPrefix(component, "client-")
		if name == "" || name == "." || name == ".." {
			return "", fmt.Errorf("invalid client name %q", name)
		}
		return filepath.Join(Root(home), "clients", name), nil
	default:
		return filepath.Join(Root(home), "runtime", component), nil
	}
}

func UserComponentDir(component string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return ComponentDir(home, component)
}

func ClientDirs(home string) ([]string, error) {
	root := filepath.Join(Root(home), "clients")
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, filepath.Join(root, entry.Name()))
		}
	}
	return dirs, nil
}
