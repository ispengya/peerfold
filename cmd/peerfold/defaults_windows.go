//go:build windows

package main

import (
	"os"
	"path/filepath"

	"github.com/ispengya/peerfold/internal/paths"
)

func defaultShareDir(clientName string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "Peerfold", "shares", clientName)
	}
	return filepath.Join(paths.Root(home), "shares", clientName)
}
