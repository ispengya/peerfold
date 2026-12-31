//go:build !darwin

package client

import "os"

func syncBeforeRename(f *os.File, _ *os.Root) (*os.File, error) { return nil, f.Sync() }
func syncAfterRename(dir *os.File) error                        { return dir.Sync() }
