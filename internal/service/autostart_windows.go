//go:build windows

package service

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows/registry"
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

// Status is polled by the desktop tray. Access the registry in-process so
// queries never create reg.exe console windows during background refresh.

func writeRegistry(path, name, value string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue(name, value)
}

func readRegistry(path, name string) (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer key.Close()
	value, _, err := key.GetStringValue(name)
	return value, err
}

func deleteRegistry(path, name string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close()
	err = key.DeleteValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}
