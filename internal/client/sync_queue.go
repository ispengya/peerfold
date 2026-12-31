package client

import (
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Each entry owns a pinned directory descriptor. All file barriers and
// renames precede enqueue. Never add an entry to a sync already in progress.
type pendingSync struct {
	dir      *os.File
	barrier  bool
	complete func(error)
}
type syncQueue struct {
	mu      sync.Mutex
	pending []pendingSync
	running bool
	overlap time.Time
	wake    chan struct{}
	idle    chan struct{}
	slots   chan struct{}
	merged  atomic.Uint64
	syncDir func(*os.File) error // optional fault injection
}

// Admission can overlap a flush even if a per-file barrier blocks
// publication until that flush is done. Track overlap before staging.
func (q *syncQueue) observe() {
	q.mu.Lock()
	if q.running {
		q.overlap = time.Now()
	}
	q.mu.Unlock()
}

func (q *syncQueue) submit(job pendingSync) {
	q.mu.Lock()
	if q.slots == nil {
		q.slots = make(chan struct{}, 32)
	}
	slots := q.slots
	q.mu.Unlock()
	slots <- struct{}{}
	q.mu.Lock()
	q.pending = append(q.pending, job)
	now := time.Now()
	burst := now.Sub(q.overlap) < 15*time.Millisecond
	if q.wake != nil && len(q.pending) >= 8 {
		close(q.wake)
		q.wake = nil
	}
	if !q.running {
		q.running = true
		q.idle = make(chan struct{})
		if burst && q.syncDir == nil {
			q.wake = make(chan struct{})
		}
		go q.run(q.wake)
	}
	q.mu.Unlock()
}
func (q *syncQueue) wait() {
	q.mu.Lock()
	idle := q.idle
	// The single input loop is waiting for prior publications to finish.
	// It cannot add another entry while blocked here. Flush immediately.
	if q.wake != nil {
		close(q.wake)
		q.wake = nil
	}
	q.mu.Unlock()
	if idle != nil {
		<-idle
	}
}
func (q *syncQueue) run(wake chan struct{}) {
	// Let an active burst fill a group before starting the costly flush.
	// The first publication after idle pays no collection delay.
	if wake != nil {
		select {
		case <-wake:
		case <-time.After(time.Millisecond):
		}
	}
	q.mu.Lock()
	q.wake = nil
	q.mu.Unlock()
	for {
		q.mu.Lock()
		jobs := q.pending
		q.pending = nil
		if len(jobs) == 0 {
			q.running = false
			close(q.idle)
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
		// Complete in publication order. Never use a directory pathname as
		// identity: a parent can be replaced while its old handle is still open.
		for len(jobs) > 0 {
			first := jobs[0]
			end := 1
			if len(jobs) > 1 {
				info, err := first.dir.Stat()
				for err == nil && end < len(jobs) && jobs[end].barrier == first.barrier {
					next, e := jobs[end].dir.Stat()
					if e != nil || !os.SameFile(info, next) {
						break
					}
					end++
				}
			}
			var err error
			switch {
			case q.syncDir != nil:
				err = q.syncDir(first.dir)
			case first.barrier:
				err = syncAfterRename(first.dir)
			default:
				err = first.dir.Sync()
			}
			q.merged.Add(uint64(end - 1))
			for _, j := range jobs[:end] {
				j.dir.Close()
				j.complete(err)
				<-q.slots
			}
			jobs = jobs[end:]
		}
	}
}

// MergedDirectorySyncs counts published files covered by an earlier entry
// in the same directory sync group.
func (c *Client) MergedDirectorySyncs() uint64 { return c.files.syncs.merged.Load() }
