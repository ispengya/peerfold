//go:build windows

package main

import (
	"os"
	"path/filepath"
)

func defaultShareDir(clientName string) string {
	root := `D:\`
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			root = home
		} else {
			root = `C:\`
		}
	}
	return filepath.Join(root, "peerfold-shares", clientName)
}
