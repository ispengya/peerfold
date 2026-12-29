package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/ispengya/peerfold/internal/logging"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// Watch starts reporting filesystem changes under this client's shares to the
// server, which folds them into the aggregated index and pushes them on to every
// watcher.
//
// It is the difference between a tree that is a snapshot and one that is live:
// the upload answers "what is there now" once, and this answers "what just
// changed" from then on.
//
// The caller owns the returned Closer and must stop it before closing Client.
// A failed publication leaves known unchanged so reconciliation can retry it.
func (c *Client) Watch() (io.Closer, error) { return Watch(c.shares, c.eventPublisher()) }

func (c *Client) eventPublisher() func([]node.Node) error {
	return func(nodes []node.Node) error {
		c.eventMu.Lock()
		defer c.eventMu.Unlock()
		return c.sendChanges(toNodeJSON(nodes))
	}
}

// The count limit alone cannot bound an event with long or escaped paths.
// Split before sending anything that would poison this connection.
func (c *Client) sendChanges(nodes []proto.NodeJSON) error {
	body, err := json.Marshal(proto.EventBody{Seq: c.eventSeq + 1, Nodes: nodes})
	if err != nil {
		return err
	}
	if len(body)+128 > proto.MaxPayload {
		if len(nodes) == 1 {
			return fmt.Errorf("client: event node exceeds frame limit")
		}
		mid := len(nodes) / 2
		if err := c.sendChanges(nodes[:mid]); err != nil {
			return err
		}
		return c.sendChanges(nodes[mid:])
	}
	if _, err := c.send(proto.KindEvent, body, false); err != nil {
		return err
	}
	c.eventSeq++
	return nil
}

// StartSync registers watches before enumerating each directory.
// A reconciliation repairs changes made during the upload before event delivery
// starts. The returned watcher owns subsequent recovery and periodic checks.
func (c *Client) StartSync() (io.Closer, error) {
	return c.StartSyncContext(context.Background(), nil)
}

// SyncProgress describes one initialization phase, without exposing local paths.
// Entries counts traversal work in this phase, not a percentage of an unknown total.
type SyncProgress struct {
	Phase   string
	Entries int
	Total   int
}

// StartSyncContext can run after a desktop role has acknowledged its connection.
// Cancellation stops traversal; callers close Client to interrupt network I/O.
func (c *Client) StartSyncContext(ctx context.Context, report func(SyncProgress)) (io.Closer, error) {
	sh := c.shares
	sh.context = ctx
	progress := SyncProgress{}
	total := 0
	phase := func(name string) {
		progress = SyncProgress{Phase: name, Total: total}
		if report != nil {
			report(progress)
		}
	}
	if report != nil {
		phase("counting")
		var err error
		total, err = CountEntries(ctx, sh, func(n int) { progress.Entries = n; report(progress) })
		if err != nil {
			return nil, err
		}
	}
	sh.progress = func() {
		if c.shares.progress != nil {
			c.shares.progress()
		}
		progress.Entries++
		if progress.Phase != "reconciling" && progress.Entries > progress.Total {
			progress.Total = progress.Entries
			total = progress.Total
		}
		if report != nil {
			report(progress)
		}
	}
	phase("watching")
	logging.Infof("client startup: registering directory watches")
	w, err := newWatch(sh, c.eventPublisher())
	if err != nil {
		return nil, err
	}
	// On non-recursive platforms Scan adds each directory before WalkDir
	// enumerates it. The final reconciliation still covers the upload window.
	sh.onDirectory = w.add
	logging.Infof("client startup: scanning, registering directory watches and publishing initial tree")
	phase("scanning")
	if err = c.uploadTreeShares(sh, func(nodes []node.Node) { w.remember(nodes) }); err != nil {
		w.Close()
		return nil, err
	}
	logging.Infof("client startup: initial tree published; reconciling changes")
	phase("reconciling")
	if err = w.reconcile(); err != nil {
		w.Close()
		return nil, err
	}
	w.sh.progress = nil
	// Initialization's context belongs to the launcher and ends when it
	// returns. Live reconciliation needs its own cancellation until Close.
	w.sh.context = w.context
	w.start()
	phase("ready")
	logging.Infof("client startup: live synchronization started")
	return w, nil
}

// Watch reports changes under every share as they happen, in batches.
//
// It is what makes the aggregated tree live rather than a snapshot taken at
// connection time: the scanner answers "what is there now" once, and this
// answers "what just changed" for as long as it runs.
//
// emit is called with a batch of nodes covering one or more filesystem events.
// A changed path is reported with its current kind, size and mtime; a path that
// has gone is reported with node.KindDeleted, which is an instruction rather
// than a kind any filesystem can report.
//
// The returned Closer stops the watcher and releases its handles. Closing it
// twice is safe, and emit is not called after Close returns.
func Watch(sh Shares, emit func(events []node.Node) error) (io.Closer, error) {
	w, err := newWatch(sh, emit)
	if err != nil {
		return nil, err
	}
	snapshot, err := w.snapshot()
	if err != nil {
		w.Close()
		return nil, err
	}
	w.known = snapshot
	w.start()
	return w, nil
}

func newWatch(sh Shares, emit func(events []node.Node) error) (*watch, error) {
	if emit == nil {
		return nil, errors.New("client: watch needs something to emit to")
	}
	inner, err := newWatchSource()
	if err != nil {
		return nil, fmt.Errorf("client: watch: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	if sh.context == nil {
		sh.context = ctx
	}
	w := &watch{
		context: ctx,
		cancel:  cancel,
		sh:      sh,
		emit:    emit,
		fsw:     inner,
		done:    make(chan struct{}),
		exited:  make(chan struct{}),
		known:   make(map[string]node.Node),
		pending: map[string]node.Node{},
		roots:   make([]watchRoot, 0, len(sh.names)),
	}
	// The roots are collected longest-first once, at start: a path is mapped
	// back to the share that contains it by the first root that matches, and
	// with shares nested inside each other the shortest root would otherwise
	// claim a path that belongs to a longer one.
	for _, name := range sh.Names() {
		root, ok := sh.Root(name)
		if !ok {
			continue
		}
		// A share that is itself excluded is not watched at all. Watching it
		// and filtering its events afterwards would be the same result at
		// higher cost, and would leave the exclusion's meaning spread across
		// two places.
		if sh.Excluded(root) {
			continue
		}
		w.roots = append(w.roots, watchRoot{name: name, root: root})
		if err := w.subscribeRoot(root); err != nil {
			w.Close()
			return nil, err
		}
	}
	sort.Slice(w.roots, func(i, j int) bool {
		return len(w.roots[i].root) > len(w.roots[j].root)
	})

	return w, nil
}

// watchRoot pairs a share name with the absolute directory behind it.
type watchRoot struct {
	name string
	root string
}

// eventBatchWindow and maxEventBatch bound how long events are coalesced and
// how many distinct paths one push may carry.
//
// A build that creates twenty thousand files is twenty thousand fsnotify
// events. Sent one per frame, they cost twenty thousand index updates, twenty
// thousand broadcasts, and a watcher channel overflow that makes the mount
// discard every cached listing. Coalescing a short window turns the same work
// into tens of batches, and deduplicating by path means a file that is created,
// written and closed is reported once with its final size.
//
// The window is short enough that an interactive change is still pushed in a
// blink. The publisher also splits batches by their encoded byte length.
const (
	eventBatchWindow = 50 * time.Millisecond
	maxEventBatch    = 512
)

// watch turns filesystem events into node updates.
type watch struct {
	context context.Context
	cancel  context.CancelFunc
	known   map[string]node.Node
	// replay contains successfully published events newer than the live scan.
	replay    []node.Node
	retryScan atomic.Bool
	exited    chan struct{}
	started   bool
	sh        Shares
	emit      func([]node.Node) error
	fsw       *watchSource

	mu     sync.Mutex
	closed bool
	// handles is how many directories are being watched, so a test or a
	// diagnostic can see the recursion actually happened.
	handles int

	// pending is the latest node per path in the current batch, and order
	// records every path as it changed. On flush, walking order backwards and
	// keeping the first occurrence of each path gives one node per path in
	// last-change order, which is what keeps a delete that follows a create
	// from being applied before it.
	//
	// Both are touched only by the watcher's own goroutine.
	// On macOS the write may precede registration of a new file with kqueue.
	// Remember creations until flush so we can report the completed write.
	created map[string]string
	// Directory tombstones must survive a same-window recreation to
	// remove descendants that no longer appear in the replacement.
	replaced map[string]bool
	pending  map[string]node.Node
	order    []string
	timer    *time.Timer
	timerC   <-chan time.Time

	roots []watchRoot
	done  chan struct{}
	once  sync.Once
}

func (w *watch) start() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started || w.closed {
		return
	}
	w.started = true
	go w.run()
}

// Close stops the watcher and releases its handles. It is idempotent.
func (w *watch) Close() error {
	w.once.Do(func() {
		w.mu.Lock()
		w.closed = true
		w.mu.Unlock()
		if w.cancel != nil {
			w.cancel()
		}
		close(w.done)
	})
	err := w.fsw.Close()
	w.mu.Lock()
	started := w.started
	w.mu.Unlock()
	if started {
		<-w.exited
	}
	return err
}

// Windows needs a recursive root subscription before the first scan.
// Elsewhere Scan registers each directory before enumerating its children.
func (w *watch) subscribeRoot(dir string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	if err := w.fsw.Add(dir); err != nil {
		return err
	}
	w.handles++
	return nil
}

// add registers one directory, ignoring a repeat.
func (w *watch) add(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if err := w.fsw.Add(dir); err != nil {
		if !os.IsNotExist(err) {
			w.retryScan.Store(true)
			logging.Errorf("watch registration: cannot watch directory=%q: %v", dir, err)
		}
		// A directory can vanish between the walk and the Add. That is a race
		// with the filesystem, not a failure of the watcher: the event that
		// removed it either already arrived or is about to.
		return
	}
	w.mu.Lock()
	w.handles++
	w.mu.Unlock()
}

// addAndEmitTree watches and reports every entry under a directory that has
// just appeared.
//
// One walk does both jobs. The watcher used to add watches with one recursive
// walk and then report the contents with a second one, so creating a directory
// containing a thousand files walked those thousand entries twice — on the
// event path, while the build that made them was still writing.
//
// The directory itself is not reported here: the caller does that with the
// event's own information.
func (w *watch) addAndEmitTree(dir string) {
	_ = w.sh.walkPath(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if w.sh.Excluded(path) {
			// An excluded subtree is not descended into, exactly as Scan skips
			// it, so the watcher and the scan agree on what the tree contains.
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			// The new directory and every directory under it need their own
			// watch, or events inside them are never delivered.
			w.add(path)
		}
		if path == dir {
			return nil
		}
		rel, ok := w.relPath(path)
		if !ok {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		// These nodes stand in for events that were missed, so they have to
		// match what Scan would have produced for the same entries. They used
		// to leave Mode unset on directories and drop anything that was not a
		// regular file, which meant a subtree read after a new directory
		// appeared disagreed with the same subtree read by the initial scan:
		// a directory arrived with mode 0, and a symlink or a Windows junction
		// vanished from a tree the scan had put it in.
		n := nodeFromInfo(rel, info)
		w.enqueue([]node.Node{n})
		return nil
	})
}

// run is the watcher's only reader of the fsnotify channels.
func (w *watch) run() {
	defer close(w.exited)
	// Periodic repair covers silent losses. Only a failed watch or publication
	// warrants a short retry. Keep ingesting kernel events during disk walks.
	ticker := time.NewTicker(15 * time.Minute)
	retry := time.NewTicker(time.Minute)
	defer retry.Stop()
	type scanResult struct {
		nodes map[string]node.Node
		err   error
	}
	var scanning chan scanResult
	var started time.Time
	var again bool
	startScan := func() {
		if scanning != nil {
			again = true
			return
		}
		w.flush()
		w.retryScan.Store(false)
		w.replay = make([]node.Node, 0)
		started = time.Now()
		result := make(chan scanResult, 1)
		scanning = result
		hint := len(w.known)
		go func() {
			nodes, err := w.scan(hint)
			result <- scanResult{nodes, err}
		}()
	}
	defer func() {
		if scanning != nil {
			<-scanning
		}
	}()
	defer ticker.Stop()
	for {
		select {
		case <-w.done:
			return
		case ev, ok := <-w.fsw.Events:
			if !ok {
				return
			}
			w.handle(ev)
		case <-w.timerC:
			// The coalescing window closed. timerC is nil unless a batch is
			// open, so a quiet watcher parks on the fsnotify channels alone.
			w.flush()
		case <-ticker.C:
			startScan()
		case <-retry.C:
			if w.retryScan.Load() {
				startScan()
			}
		case result := <-scanning:
			scanning = nil
			if errors.Is(result.err, context.Canceled) {
				return
			}
			w.flush()
			// A deletion or rename during the scan must also remove stale children
			// from the private snapshot. Replay in the original publication order.
			replay := w.replay
			w.replay = nil
			if result.err == nil && replay != nil {
				shadow := watch{known: result.nodes}
				shadow.remember(replay)
				result.err = w.publishSnapshot(shadow.known)
			}
			if result.err != nil {
				w.retryScan.Store(true)
			}
			logging.Infof("tree reconciliation: end elapsed=%s replayed=%d error=%v", time.Since(started), len(replay), result.err)
			if again {
				again = false
				startScan()
			}
		case watchErr, ok := <-w.fsw.Errors:
			if !ok {
				return
			}
			logging.Errorf("client: watcher: %v", watchErr)
			startScan()
		}
	}
}

// handle turns one filesystem event into an update and emits it.
func (w *watch) handle(ev fsnotify.Event) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.mu.Unlock()

	if w.sh.Excluded(ev.Name) {
		return
	}
	rel, ok := w.relPath(ev.Name)
	if !ok {
		return
	}

	// By the time a queued delete is handled a new entry may occupy the
	// name (atomic save, or a rebuild). Publish the current occupant.
	removed := ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename)
	info, err := w.sh.lookup(ev.Name, removed)
	if err != nil {
		// The event names something that is already gone, so it is a removal
		// that arrived through a create. Treat it as one.
		if os.IsNotExist(err) {
			w.enqueue([]node.Node{{Path: rel, Kind: node.KindDeleted}})
		}
		return
	}
	// A symlink or a reparse point (a Windows junction) gets a node of its own
	// rather than being dropped. It used to return here, which meant a link
	// the scan had indexed could never be updated again for the life of the
	// connection: the index kept saying KindFile with the length of the target
	// string while the thing on disk changed.
	//
	// classify is the same function Scan uses, so the two paths cannot
	// disagree about what a given entry is.
	kind := classify(info.Mode(), info.IsDir())
	if kind != node.KindFile && kind != node.KindDir {
		w.enqueue([]node.Node{nodeFromInfo(rel, info)})
		return
	}
	if info.IsDir() {
		dir := nodeFromInfo(rel, info)
		old, known := w.known[rel]
		replaced := known && (old.Kind != node.KindDir || (old.Ino != 0 && dir.Ino != 0 && (old.Ino != dir.Ino || old.Dev != dir.Dev)))
		if removed || replaced {
			w.enqueue([]node.Node{{Path: rel, Kind: node.KindDeleted}})
		}
		w.enqueue([]node.Node{dir})
		if removed || replaced || ev.Has(fsnotify.Create) {
			// Watch the new directory and report what is already inside it.
			//
			// Adding a watch takes effect from the moment it lands, so anything
			// created between the directory appearing and the watch being
			// registered produces events nobody was listening for. That window
			// is not theoretical: creating a directory and filling it is one
			// operation to the code that does it — `MkdirAll`, an unpacking
			// tool, a copy — and on Windows the whole thing can land inside the
			// window. Reading the subtree closes it rather than narrowing it,
			// and the entries it produces are the same nodes the missed events
			// would have carried.
			w.addAndEmitTree(ev.Name)
		}
		return
	}
	if !info.Mode().IsRegular() {
		// classify already sends anything with a type bit as a link, so this
		// is a guard rather than a decision. Say so instead of returning
		// silently: a change that reaches here is one the index will not learn
		// about, and silence is how the old symlink bug stayed hidden.
		return
	}

	if runtime.GOOS == "darwin" && ev.Has(fsnotify.Create) {
		if w.created == nil {
			w.created = make(map[string]string)
		}
		w.created[rel] = ev.Name
	}
	w.enqueue([]node.Node{nodeFromInfo(rel, info)})
}

// enqueue adds nodes to the open batch, starting its window if this is the
// first one and flushing immediately if the count bound is reached.
//
// Only the watcher's goroutine calls this, so the pending map needs no lock.
// Coalescing by path is not just an optimisation: a create followed by a write
// and a stat produces several events for one file, and applying them
// separately made the index and every watcher do that work several times.
func (w *watch) enqueue(nodes []node.Node) {
	if len(nodes) == 0 {
		return
	}
	for _, n := range nodes {
		old, known := w.known[n.Path]
		if known && old.Kind == node.KindDir && (n.Kind != node.KindDir || (old.Ino != 0 && n.Ino != 0 && (old.Ino != n.Ino || old.Dev != n.Dev))) {
			if w.replaced == nil {
				w.replaced = map[string]bool{}
			}
			w.replaced[n.Path] = true
		}
		if n.Kind == node.KindDeleted && (w.replaced[n.Path] || w.pending[n.Path].Kind == node.KindDir) {
			for p := range w.pending {
				if strings.HasPrefix(p, n.Path+"/") {
					delete(w.pending, p)
					delete(w.created, p)
					delete(w.replaced, p)
				}
			}
		}
		w.pending[n.Path] = n
		w.order = append(w.order, n.Path)
	}
	if w.timerC == nil {
		if w.timer == nil {
			w.timer = time.NewTimer(eventBatchWindow)
		} else {
			w.timer.Reset(eventBatchWindow)
		}
		w.timerC = w.timer.C
	}
	if len(w.pending) >= maxEventBatch {
		w.flush()
	}
}

// flush sends the latest state of each path, preserving directory replacements.
//
// Walking order backwards and keeping the first occurrence of each path is what
// gives "latest state, latest position": a path that was created and then
// deleted appears once, at the position of the delete, so a watcher applies the
// operations in an order that ends in the truth.
func (w *watch) flush() {
	if w.timer != nil && w.timerC != nil {
		if !w.timer.Stop() {
			select {
			case <-w.timer.C:
			default:
			}
		}
	}
	w.timerC = nil
	if len(w.pending) == 0 {
		clear(w.order)
		w.order = w.order[:0]
		return
	}

	for rel, path := range w.created {
		n := w.pending[rel]
		if n.Kind != node.KindFile {
			continue
		}
		if info, err := w.sh.lookup(path, false); err == nil {
			w.pending[rel] = nodeFromInfo(rel, info)
		} else if os.IsNotExist(err) {
			w.pending[rel] = node.Node{Path: rel, Kind: node.KindDeleted}
		}
	}
	clear(w.created)

	seen := make(map[string]struct{}, len(w.pending))
	reverse := make([]node.Node, 0, len(w.pending))
	for i := len(w.order) - 1; i >= 0; i-- {
		p := w.order[i]
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		if n, ok := w.pending[p]; ok {
			reverse = append(reverse, n)
		}
	}
	nodes := make([]node.Node, len(reverse))
	for i := range reverse {
		nodes[len(reverse)-1-i] = reverse[i]
	}
	clear(w.pending)
	clear(w.order)
	w.order = w.order[:0]
	nodes = dropUnderDeleted(nodes)
	// Repeated directory updates can follow their children. Always revive
	// parents first, keeping last-change order among siblings.
	sort.SliceStable(nodes, func(i, j int) bool { return strings.Count(nodes[i].Path, "/") < strings.Count(nodes[j].Path, "/") })
	if len(w.replaced) > 0 {
		ordered := make([]node.Node, 0, len(nodes)+len(w.replaced))
		for _, n := range nodes {
			if w.replaced[n.Path] && n.Kind != node.KindDeleted {
				ordered = append(ordered, node.Node{Path: n.Path, Kind: node.KindDeleted})
			}
			ordered = append(ordered, n)
		}
		nodes = ordered
		clear(w.replaced)
	}

	if len(nodes) > 0 {
		if err := w.emit(nodes); err != nil {
			logging.Errorf("client: publish changes: %v", err)
			w.retryScan.Store(true)
			w.replay = nil
		} else {
			if w.replay != nil {
				if len(w.replay)+len(nodes) > 65536 {
					w.replay = nil
					w.retryScan.Store(true)
				} else {
					w.replay = append(w.replay, nodes...)
				}
			}
			w.remember(nodes)
		}
	}

}

// dropUnderDeleted removes nodes whose ancestor is deleted in the same batch.
//
// A directory deletion takes its whole subtree with it. If a stale create for a
// child arrives after the directory's tombstone in the same window, applying
// both would leave the child in the index under a directory that is gone. The
// tombstone already says everything about the subtree, so the child's node is
// noise.
func dropUnderDeleted(nodes []node.Node) []node.Node {
	byPath := make(map[string]node.Node, len(nodes))
	for _, n := range nodes {
		byPath[n.Path] = n
	}
	out := nodes[:0]
	for _, n := range nodes {
		p := n.Path
		shadowed := false
		for {
			i := strings.LastIndexByte(p, '/')
			if i < 0 {
				break
			}
			p = p[:i]
			if anc, ok := byPath[p]; ok && anc.Kind != node.KindDir {
				shadowed = true
				break
			}
		}
		if !shadowed {
			out = append(out, n)
		}
	}
	return out
}

// relPath maps an absolute path back to its "<share>/<rel>" form, and reports
// whether it belonged to any share.
//
// The mapping is by prefix, and the roots are sorted longest-first when the
// watcher starts, so a share nested inside another resolves to the inner one.
func (w *watch) relPath(abs string) (string, bool) {
	abs = filepath.Clean(abs)
	for _, r := range w.roots {
		if !node.IsUnder(r.root, abs) {
			continue
		}
		rel, err := filepath.Rel(r.root, abs)
		if err != nil {
			continue
		}
		if rel == "." {
			return r.name, true
		}
		// The index speaks slash-separated paths on every platform, so the
		// separator a Windows Rel returns is translated here rather than being
		// left for whoever compares paths next.
		return r.name + "/" + strings.ReplaceAll(rel, string(filepath.Separator), "/"), true
	}
	return "", false
}
