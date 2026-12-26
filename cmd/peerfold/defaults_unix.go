//go:build !windows

package main

import (
	"os"
	"path/filepath"
)

func defaultShareDir(clientName string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join("/tmp", "peerfold-shares", clientName)
	}
	return filepath.Join(home, "peerfold-shares", clientName)
}
