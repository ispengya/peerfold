package main

import "os"

func mergeStop(signals <-chan os.Signal, done <-chan struct{}) <-chan struct{} {
	out := make(chan struct{})
	go func() {
		select {
		case <-signals:
		case <-done:
		}
		close(out)
	}()
	return out
}
