package client

import (
	"sort"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/logging"
	"github.com/ispengya/peerfold/internal/node"
)

// snapshot and known are owned by the watch goroutine after start. During
// initial upload StartSync seeds known before starting that goroutine.
func (w *watch) snapshot() (map[string]node.Node, error) {
	out := make(map[string]node.Node)
	sh := w.sh
	sh.onDirectory = w.add
	err := Scan(sh, maxEventBatch, func(nodes []node.Node) error {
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
	for _, n := range nodes {
		if n.Kind == node.KindDeleted {
			// Ordinary files have no descendants. Avoid walking the entire
			// share once per unlink during a clean or checkout.
			if old, ok := w.known[n.Path]; !ok || old.Kind != node.KindDir {
				delete(w.known, n.Path)
				continue
			}
			for p := range w.known {
				if p == n.Path || strings.HasPrefix(p, n.Path+"/") {
					delete(w.known, p)
				}
			}
		} else {
			w.known[n.Path] = n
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
	w.order = w.order[:0]
	if w.timer != nil {
		w.timer.Stop()
	}
	w.timerC = nil
	next, err := w.snapshot()
	if err != nil {
		return err
	}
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
	nodes := make([]node.Node, 0, len(deleted)+len(updated))
	for _, p := range deleted {
		nodes = append(nodes, node.Node{Path: p, Kind: node.KindDeleted})
	}
	for _, p := range updated {
		nodes = append(nodes, next[p])
	}
	for len(nodes) > 0 {
		if w.sh.context != nil && w.sh.context.Err() != nil {
			return w.sh.context.Err()
		}
		n := min(len(nodes), maxEventBatch)
		if err := w.emit(nodes[:n]); err != nil {
			return err
		}
		w.remember(nodes[:n])
		nodes = nodes[n:]
	}
	return nil
}
