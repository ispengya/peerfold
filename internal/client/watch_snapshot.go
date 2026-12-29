package client

import (
	"sort"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/logging"
	"github.com/ispengya/peerfold/internal/node"
)

// A background scan receives a size hint, never a reference to the live map.
func (w *watch) snapshot() (map[string]node.Node, error) { return w.scan(len(w.known)) }
func (w *watch) scan(previous int) (map[string]node.Node, error) {
	var out map[string]node.Node
	sh := w.sh
	sh.onDirectory = w.add
	err := Scan(sh, maxEventBatch, func(nodes []node.Node) error {
		if out == nil {
			// A partial first batch is already the whole tree. Cap the hint
			// so a small checkout cannot retain a million-entry reservation.
			hint := len(nodes)
			if hint == maxEventBatch {
				hint = max(hint, min(previous, 64<<10))
			}
			out = make(map[string]node.Node, hint)
		}
		for _, n := range nodes {
			out[n.Path] = n
		}
		return nil
	})
	return out, err
}

func (w *watch) remember(nodes []node.Node) {
	if w.known == nil {
		w.known = make(map[string]node.Node)
	}
	for len(nodes) > 0 {
		n := nodes[0]
		if n.Kind != node.KindDeleted {
			w.known[n.Path] = n
			nodes = nodes[1:]
			continue
		}
		// Batch only consecutive deletes. The next upsert may recreate a
		// deleted subtree and its children must survive.
		i := 1
		for i < len(nodes) && nodes[i].Kind == node.KindDeleted {
			i++
		}
		w.forget(nodes[:i])
		nodes = nodes[i:]
	}
}

func (w *watch) forget(deleted []node.Node) {
	var first string
	var dirs map[string]struct{}
	for _, n := range deleted {
		if w.known[n.Path].Kind == node.KindDir {
			if first == "" {
				first = n.Path
			} else {
				if dirs == nil {
					dirs = map[string]struct{}{first: {}}
				}
				dirs[n.Path] = struct{}{}
			}
		}
		delete(w.known, n.Path)
	}
	if first == "" {
		return
	}
	if dirs == nil {
		prefix := first + "/"
		for p := range w.known {
			if strings.HasPrefix(p, prefix) {
				delete(w.known, p)
			}
		}
		return
	}
	// Walk known once, irrespective of the number of removed directories.
	for p := range w.known {
		for parent := p; ; {
			i := strings.LastIndexByte(parent, '/')
			if i < 0 {
				break
			}
			parent = parent[:i]
			if _, ok := dirs[parent]; ok {
				delete(w.known, p)
				break
			}
		}
	}
}

// reconcile repairs both lost events and watches that could not be registered.
// Deletions go first so a directory replaced by a file cannot leave orphaned
// children in the server's index. Only successful publications advance known.
func (w *watch) reconcile() (result error) {
	started := time.Now()
	defer func() { logging.Infof("tree reconciliation: end elapsed=%s error=%v", time.Since(started), result) }()
	logging.Infof("tree reconciliation: scanning current state and refreshing directory watches")
	// Pending metadata predates this scan. Replaying it afterwards could undo
	// the newer snapshot; queued kernel events will be restatted by handle.
	clear(w.pending)
	clear(w.created)
	clear(w.replaced)
	clear(w.order)
	w.order = w.order[:0]
	if w.timer != nil {
		w.timer.Stop()
	}
	w.timerC = nil
	next, err := w.snapshot()
	if err != nil {
		return err
	}
	return w.publishSnapshot(next)
}

func (w *watch) publishSnapshot(next map[string]node.Node) (result error) {
	var deleted, updated []string
	for p, old := range w.known {
		if w.sh.context != nil && w.sh.context.Err() != nil {
			return w.sh.context.Err()
		}
		n, ok := next[p]
		if !ok || (old.Kind == node.KindDir && n.Kind != node.KindDir) {
			// A removed directory already covers all its descendants.
			if i := strings.LastIndexByte(p, '/'); i >= 0 {
				parent := p[:i]
				if oldParent, exists := w.known[parent]; exists && oldParent.Kind == node.KindDir && next[parent].Kind != node.KindDir {
					continue
				}
			}
			deleted = append(deleted, p)
		}
	}
	for p, n := range next {
		if w.sh.context != nil && w.sh.context.Err() != nil {
			return w.sh.context.Err()
		}
		if old, ok := w.known[p]; !ok || old != n {
			updated = append(updated, p)
		}
	}
	logging.Infof("tree reconciliation: publishing deleted=%d updated=%d", len(deleted), len(updated))
	sort.Strings(deleted)
	sort.Strings(updated)
	// On success next is exactly the published state. Replaying each
	// directory deletion against known would scan the whole map per directory.
	// A failed publication must still remember the successful prefix so a
	// later scan can undo it even if the disk reverts before then.
	total := len(deleted) + len(updated)
	sent := 0
	at := func(i int) node.Node {
		if i < len(deleted) {
			return node.Node{Path: deleted[i], Kind: node.KindDeleted}
		}
		return next[updated[i-len(deleted)]]
	}
	defer func() {
		if result != nil {
			for i := 0; i < sent; i++ {
				w.remember([]node.Node{at(i)})
			}
		}
	}()
	for sent < total {
		if w.sh.context != nil && w.sh.context.Err() != nil {
			return w.sh.context.Err()
		}
		batch := make([]node.Node, min(maxEventBatch, total-sent))
		for i := range batch {
			batch[i] = at(sent + i)
		}
		if err := w.emit(batch); err != nil {
			return err
		}
		sent += len(batch)
	}
	w.known = next
	return nil
}
