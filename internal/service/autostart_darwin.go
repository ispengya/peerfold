package service

import (
	"os"
	"path/filepath"

	"github.com/ispengya/peerfold/internal/launchagent"
)

func autoStartPath(component string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", "com.peerfold."+component+".plist"), nil
}

// RunAtLoad starts the foreground server once at the next login.
func SetAutoStart(component, args string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path, err := autoStartPath(component)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(launchagent.Plist(exe, component, args)), 0600)
}

func RemoveAutoStart(component string) error {
	path, err := autoStartPath(component)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func HasAutoStart(component string) bool {
	path, err := autoStartPath(component)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}
