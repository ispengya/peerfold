//go:build !windows

package client

import "github.com/fsnotify/fsnotify"

type watchSource = fsnotify.Watcher

func newWatchSource() (*watchSource, error) { return fsnotify.NewWatcher() }
