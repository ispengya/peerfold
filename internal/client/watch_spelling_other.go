//go:build !darwin

package client

import "os"

func watchSpelling(root *os.Root, rel string, info os.FileInfo, removed bool) (bool, error) {
	if !removed {
		return true, nil
	}
	return hasExactEntry(root, rel)
}
