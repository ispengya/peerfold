package viewer

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// emit publishes a batch of updates, and never waits: a watcher that has stopped
// reading loses updates rather than breaking the connection.
//
// The sequence number is bumped for every batch that arrives, including one the
// channel refuses. That is the whole mechanism: the enqueue is what fails, so a
// counter bumped only on success would make a drop indistinguishable from a quiet
// period. Bumping first and dropping under the same lock means the next batch
// that does get through carries a number that reveals the hole.
func (v *Viewer) emit(nodes []node.Node) {
	// The whole decision is made under the lock — whether there is a channel, and
	// whether it is still open — because the send itself is non-blocking and so
	// holding the lock here cannot wait on a caller.
	v.mu.Lock()
	defer v.mu.Unlock()
	v.seq++
	if v.events == nil || v.closed {
		return
	}
	select {
	case v.events <- Event{Seq: v.seq, Nodes: nodes}:
	default:
		v.eventOverflow = true
		// Refused, and the counter has already moved on, so the next accepted
		// batch is numbered one past the gap.
	}
}

// stream runs one request and everything belonging to its answer with the reader
// standing aside, and lets it resume afterwards.
//
// The order is the whole point. The connection is taken before the request goes
// out, not after: a request sent while the reader still holds the connection
// produces a reply the reader reads, and the call then waits for an answer that
// has already been consumed — which is what "replies are out of step" reports.
//
// Before a reader exists there is nothing to stand aside: the call is the only
// reader, and this is a no-op.
func (v *Viewer) stream(fn func() error) error {
	v.mu.Lock()
	if !v.reader {
		v.mu.Unlock()
		return fn()
	}
	token := v.connToken
	v.mu.Unlock()

	select {
	case <-token:
	case <-time.After(callTimeout):
		return fmt.Errorf("viewer: no free connection within %s", callTimeout)
	}
	defer func() { token <- struct{}{} }()
	return fn()
}

// isTimeout reports whether err is a deadline expiring rather than a connection
// failing. The two look alike at a Recv and mean opposite things here.
func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// startPump switches the viewer to a single background reader.
//
// It is what makes Watch work at all. Pushed updates arrive on their own
// schedule, and without something reading the socket they would sit in its
// buffer until the next request happened to be made — a watcher that hears
// nothing until it asks a question is not watching. Exactly one goroutine reads
// the connection at a time from here on, because two concurrent readers would
// shred the frame boundaries.
func (v *Viewer) startPump() {
	v.startReader.Do(func() {
		v.mu.Lock()
		// A build can produce hundreds of batches in a burst. The channel is
		// only a hand-off to the mount's own watch loop, so a depth that covers
		// a storm costs a few thousand small structs and avoids turning a slow
		// apply into a sequence gap that invalidates every cached listing.
		v.events = make(chan Event, 1024)
		if v.closed {
			close(v.events)
			v.mu.Unlock()
			return
		}
		v.connToken = make(chan struct{}, 1)
		v.connToken <- struct{}{}
		v.reader = true
		events := v.events
		v.mu.Unlock()
		go v.pump(events)
	})
}

// pump reads pushed updates while no call is being served.
// pump reads pushed updates.
//
// It never reads a reply, and the token alone is what makes that true — there is
// no flag saying "a call is underway", because the call holding the token is
// exactly that statement. A call takes the token before it sends, so while this
// holds the token the call has not asked anything yet and no reply can exist;
// when this finds the token gone it waits, and finds it again only after the
// call has read its own answer to the end.
//
// The read is bounded by readWindow, which is what lets the connection go: a
// call cannot take it until this read returns, so a read parked for as long as
// the tree is quiet would hold every call up until the tree changed.
func (v *Viewer) pump(events chan Event) {
	defer func() {
		// The connection is gone, so every later call has to fail rather than
		// wait for a reply nobody is left to read.
		v.mu.Lock()
		v.reader = false
		v.mu.Unlock()
		_ = v.Close()
	}()
	for {
		select {
		case <-v.connToken:
		default:
			// A call is mid-round-trip. Take the token the moment it is back.
			time.Sleep(time.Millisecond)
			continue
		}
		err := v.conn.SetReadDeadline(time.Now().Add(readWindow))
		if err != nil {
			return
		}
		// Only pushed updates are published; anything else here has no call
		// waiting for it, because a call holds the token, and is dropped rather
		// than queued — nothing reads a queue on this connection.
		_, err = v.pc.RecvEvent(v.publishEvent)
		v.connToken <- struct{}{}
		if err != nil && !isTimeout(err) {
			return
		}
	}
}

// publishEvent decodes one pushed update and hands it to whoever is watching.
//
// A push that carries no sequence number is passed through as zero rather than
// being numbered here: the number has to come from the sender for a gap to mean
// anything, and inventing one for an unnumbered sender would turn its quiet
// periods into reported losses.
func (v *Viewer) publishEvent(env proto.Envelope) {
	var b proto.EventBody
	if json.Unmarshal(env.Body, &b) != nil {
		return
	}
	if b.Resync {
		v.mu.Lock()
		v.seq = max(v.seq, b.Seq)
		if v.events != nil && !v.closed {
		drain:
			for {
				select {
				case <-v.events:
				default:
					break drain
				}
			}
			v.events <- Event{Seq: b.Seq, Resync: true}
		}
		v.mu.Unlock()
		return
	}
	nodes := nodeJSONToNodes(b.Nodes)
	if b.Seq != 0 {
		// The sender numbered it, so the number it chose is carried through: it
		// is the sender's view of its own stream, and renumbering would erase the
		// gaps it is reporting.
		v.emitSeq(b.Seq, nodes)
		v.publishOverflowReset()
		return
	}
	v.emit(nodes)
	v.publishOverflowReset()
}

// emitSeq publishes a batch carrying a sequence number chosen by the sender,
// rather than one this connection assigned.
func (v *Viewer) emitSeq(seq uint64, nodes []node.Node) {
	v.mu.Lock()
	defer v.mu.Unlock()
	// The local counter still advances past the sender's number, so a batch this
	// connection assigns later cannot collide with one the sender numbered.
	if seq > v.seq {
		v.seq = seq
	}
	if v.events == nil || v.closed {
		return
	}
	select {
	case v.events <- Event{Seq: seq, Nodes: nodes}:
	default:
		v.eventOverflow = true
	}
}

// nodeJSONToNodes converts a pushed update's wire nodes to the tree's model.
func nodeJSONToNodes(in []proto.NodeJSON) []node.Node {
	return appendWireNodes(make([]node.Node, 0, len(in)), in)
}

func appendWireNodes(out []node.Node, in []proto.NodeJSON) []node.Node {
	for _, n := range in {
		out = append(out, node.Node{
			Ino: n.Ino, Dev: n.Dev, Ctime: n.Ctime, Uid: n.Uid, Gid: n.Gid, NoUnixOwner: n.NoUnixOwner,
			Nlink: n.Nlink,
			Path:  n.Path,
			Kind:  node.Kind(n.Kind),
			Size:  n.Size,
			Mode:  n.Mode,
			Mtime: n.Mtime,
		})
	}
	return out
}

// Watch returns a channel of index updates pushed by the server.
//
// Each value is the batch one filesystem change produced, with fully qualified
// paths: "win/Documents/x.txt", not "Documents/x.txt". The channel is shared —
// calling Watch twice returns the same channel rather than splitting the
// updates — and it is closed when the viewer is.
//
// The first call starts a background reader, because a push arrives on the
// server's schedule rather than in answer to anything. From then on a call's own
// timeout bounds the wait for its reply, and the reader hands the connection
// back every readWindow so a call is not held up by a quiet tree.
//
// The channel is buffered and a push never waits for a reader, so a caller that
// stops reading loses updates rather than breaking the connection. That is the
// intended trade: a viewer that needs the tree always has List, and a listing
// taken after an update has already been applied cannot be stale. What the drop
// does leave is a hole in the sequence numbers, which is how a consumer can tell
// that it happened.
func (v *Viewer) Watch() <-chan Event {
	v.startPump()
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.events
}

func (v *Viewer) publishOverflowReset() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.eventOverflow || v.events == nil || v.closed {
		return
	}
	v.eventOverflow = false
drain:
	for {
		select {
		case <-v.events:
		default:
			break drain
		}
	}
	v.events <- Event{Resync: true}
}
