package server

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/ispengya/peerfold/internal/logging"
	"github.com/ispengya/peerfold/internal/proto"
)

// eventHub owns watcher registration, queues and slow-consumer accounting.
// It has no access to the server listener, registry, credentials or index.
type eventHub struct {
	mu               sync.Mutex
	watchers         map[*proto.Conn]struct{}
	watchFails       map[*proto.Conn]int
	watchQueues      map[*proto.Conn]*watchQueue
	broadcastTimeout time.Duration
	fanout           sync.WaitGroup
}

func newEventHub() *eventHub {
	return &eventHub{watchers: map[*proto.Conn]struct{}{}, watchFails: map[*proto.Conn]int{}, watchQueues: map[*proto.Conn]*watchQueue{}, broadcastTimeout: DefaultEventBroadcastTimeout}
}
func (s *Server) broadcast(env proto.Envelope) { s.events.broadcast(env) }
func (s *Server) watch(c *proto.Conn) func()   { return s.events.watch(c) }

// broadcast sends one envelope to every watcher.
//
// A watcher that has gone is dropped rather than reported: nothing was asked of
// it, so its absence is not an error, and it must not stop the update reaching
// the watchers that are still there.
//
// Each target is written to in its own goroutine, and that is not an
// optimisation — it is what keeps one watcher from stalling the others and from
// stalling the client that reported the change. SendWithin's bound only starts
// once it holds the connection's write lock, so a watcher whose socket is
// already blocked mid-reply (a reply it is not reading: a suspended process, a
// peer that stopped reading an 8 MB read) parks the sender on that lock. Written
// serially, as this was, that parking happened in the reporting client's own
// serving loop: every later change that client reported went unread and never
// reached the index, and no other watcher was told anything. The identical
// goroutine also means a genuinely wedged watcher cannot push the rest of the
// fan-out past its own deadline, because it never shares their turn.
func (s *eventHub) broadcast(env proto.Envelope) {
	type target struct {
		conn *proto.Conn
		q    *watchQueue
	}
	s.mu.Lock()
	targets := make([]target, 0, len(s.watchers))
	for c := range s.watchers {
		targets = append(targets, target{conn: c, q: s.watchQueues[c]})
	}
	s.mu.Unlock()

	logging.Infof("server: broadcast to %d watcher(s)", len(targets))

	for _, t := range targets {
		if t.q != nil {
			// The queue preserves the order updates were produced in. A full
			// queue is replaced by an explicit reset so a final lost batch is
			// observable even if no more filesystem changes occur.
			if !t.q.enqueue(env) {
				// Sample the report: a queue that stays full would otherwise
				// write one line per update while the watcher is stuck.
				if n := t.q.dropped.Add(1); n == 1 || n%256 == 0 {
					logging.Errorf("server: a watcher's outbound queue is full; "+
						"dropped %d update batch(es) so far; requesting cache resynchronization", n)
				}
			}
			continue
		}
		// A watcher registered without a queue exists only in tests that place
		// one directly in the map. Keep the original per-attempt goroutine for
		// that case so the retirement policy remains directly observable.
		c := t.conn
		s.fanout.Add(1)
		go func(c *proto.Conn) {
			// The deferred Done runs last, after the state change below has been
			// applied -- so a caller that joins on the wait group has fenced the
			// whole attempt and can read the result of it. Returning early on a
			// successful send is expressed as a flag rather than as a return,
			// because a return would run the other defers first and let the join
			// complete before the counter was cleared.
			defer s.fanout.Done()
			sent := c.SendWithin(env, s.broadcastTimeout) == nil

			s.mu.Lock()
			defer s.mu.Unlock()
			if sent {
				// A watcher that answered is a watcher that is keeping up, so the
				// count of consecutive failures goes back to zero. Without this
				// reset the count would be a total rather than a streak, and a
				// connection that hiccuped once an hour would be dropped after
				// three hours of otherwise perfect service.
				delete(s.watchFails, c)
				return
			}
			// One failure is a scheduling hiccup: the watcher's socket may simply
			// have been busy for a moment, and a client that is briefly slow is
			// not a client that has gone away. Removing it on the first failure
			// -- which this did -- silently and permanently stopped its updates
			// while leaving the connection serving List and Read, so the watcher
			// kept being answered from a tree that had stopped changing and had
			// no way to tell.
			s.watchFails[c]++
			if s.watchFails[c] < watchFailThreshold {
				return
			}
			// Three in a row is a pattern rather than a hiccup. The removal is
			// still not free: the watcher keeps its connection and its List and
			// Read, so it goes on being served from a tree that will now drift
			// without bound. Logging it is the minimum -- and peerfold's own
			// mount layer notices the silence for itself, because the sequence
			// numbers stop advancing (mount.watchLoop).
			logging.Errorf("server: dropping watcher after %d consecutive send "+
				"timeouts; it keeps its connection but will receive no further "+
				"updates", s.watchFails[c])
			delete(s.watchFails, c)
			delete(s.watchers, c)
		}(c)
	}
}

// watchQueue is one watcher's ordered outbound path.
//
// The queue is bounded so a watcher that stops reading cannot make the server
// hold updates for it for ever. A full queue drops the update rather than
// blocking the client that reported the change; the dropped batch leaves a hole
// in the mount's sequence numbers, and the mount already treats a hole as
// "cached state is suspect" and refreshes.
type watchQueue struct {
	conn *proto.Conn
	ch   chan proto.Envelope
	done chan struct{}
	once sync.Once
	// dropped counts updates a full queue refused. It is sampled when logging:
	// a watcher that has stopped reading would otherwise produce one error line
	// per broadcast, which turns one peer's problem into a log flood.
	dropped       atomic.Int64
	resync        atomic.Bool
	requireResync bool
}

func newWatchQueue(c *proto.Conn) *watchQueue {
	return &watchQueue{
		conn: c,
		ch:   make(chan proto.Envelope, 1024),
		done: make(chan struct{}),
	}
}

// enqueue offers one update without waiting. It reports whether the queue took
// it.
func (q *watchQueue) enqueue(env proto.Envelope) bool {
	select {
	case <-q.done:
		return false
	default:
	}
	select {
	case q.ch <- env:
		return true
	default:
		q.resync.Store(true)
		// The sender may have removed the last queued item before observing the
		// overflow flag. Always leave a wakeup, even when no later update arrives.
		select {
		case q.ch <- proto.Envelope{Kind: proto.KindEvent, Body: []byte("{\"resync\":true}")}:
		default:
		}
		return false
	}
}

// stop releases the queue's goroutine. It is idempotent.
func (q *watchQueue) stop() {
	q.once.Do(func() { close(q.done) })
}

// run delivers queued updates in order, keeping the same consecutive-failure
// retirement policy the fan-out goroutines used.
func (q *watchQueue) run(s *eventHub) {
	for {
		select {
		case <-q.done:
			return
		case env := <-q.ch:
			if q.resync.Swap(false) {
				if q.requireResync && !q.conn.Supports(proto.CapResync) {
					// Legacy viewers cannot interpret a reset. Disconnect explicitly
					// instead of leaving them subscribed to an incomplete stream.
					_ = q.conn.Close()
					return
				}
				for remaining := len(q.ch); remaining > 0; remaining-- {
					<-q.ch
				}
				env = proto.Envelope{Kind: proto.KindEvent, Body: []byte("{\"resync\":true}")}
			}
			err := q.conn.SendWithin(env, s.broadcastTimeout)
			// A failed frame write poisons proto.Conn. If this was the last
			// change, waiting for another send would leave an indefinitely stale
			// mount. Disconnect so its supervisor can recover from a snapshot.
			if err != nil && q.requireResync {
				logging.Errorf("server: watch delivery failed, reconnect required: %v", err)
				q.stop()
				_ = q.conn.Close()
				return
			}
			sent := err == nil

			s.mu.Lock()
			if sent {
				if q.resync.Load() {
					select {
					case q.ch <- proto.Envelope{Kind: proto.KindEvent, Body: []byte("{\"resync\":true}")}:
					default:
					}
				}
				delete(s.watchFails, q.conn)
				s.mu.Unlock()
				continue
			}
			s.watchFails[q.conn]++
			retire := s.watchFails[q.conn] >= watchFailThreshold
			if retire {
				logging.Errorf("server: dropping watcher after %d consecutive send "+
					"timeouts; it keeps its connection but will receive no further "+
					"updates", s.watchFails[q.conn])
				delete(s.watchFails, q.conn)
				delete(s.watchers, q.conn)
				delete(s.watchQueues, q.conn)
			}
			s.mu.Unlock()
			if retire {
				q.stop()
				return
			}
		}
	}
}

// watch starts recording a viewer connection as a watcher, and returns the
// function that stops.
//
// The queue is installed in the same lock hold as the watcher entry, so a
// broadcast never sees a watcher it cannot enqueue to.
func (s *eventHub) watch(c *proto.Conn) (unwatch func()) {
	q := newWatchQueue(c)
	q.requireResync = true
	s.mu.Lock()
	s.watchers[c] = struct{}{}
	s.watchQueues[c] = q
	s.mu.Unlock()
	go q.run(s)

	return func() {
		s.mu.Lock()
		delete(s.watchers, c)
		delete(s.watchFails, c)
		delete(s.watchQueues, c)
		s.mu.Unlock()
		q.stop()
	}
}
