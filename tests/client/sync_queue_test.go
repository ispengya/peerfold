package client

import (
	"errors"
	"os"
	"testing"
)

func TestGroupedDirectorySyncBoundaries(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	start := make(chan struct{})
	resume := make(chan struct{})
	calls := 0
	failure := errors.New("injected directory sync error")
	q := syncQueue{syncDir: func(*os.File) error {
		calls++
		switch calls {
		case 1:
			close(start)
			<-resume
		case 2:
			return failure
		}
		return nil
	}}
	results := make(chan error, 5)
	add := func(path string, barrier bool) {
		dir, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		q.submit(pendingSync{dir, barrier, func(err error) { results <- err }})
	}
	add(a, true)
	<-start
	add(a, true)
	add(a, true)
	add(b, true)
	add(b, false)
	if len(results) != 0 {
		t.Fatal("ack before sync")
	}
	close(resume)
	q.wait()
	if calls != 4 || q.merged.Load() != 1 || len(results) != 5 {
		t.Fatalf("%d syncs, %d merged, %d replies", calls, q.merged.Load(), len(results))
	}
	for i, want := range []error{nil, failure, failure, nil, nil} {
		if got := <-results; !errors.Is(got, want) {
			t.Fatalf("reply %d: %v", i, got)
		}
	}
}
