package mount

import (
	"io"
	"strings"
	"sync"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/viewer"
)

// viewerCaller adapts a *viewer.Viewer to the Caller interface this package is
// written against.
//
// The adaptation is almost entirely mechanical. The one part that is not is
// Watch: the viewer publishes batches of events as it receives them, and the core
// wants the event's own explanation of a sequence gap, so the channel is
// translated rather than reinterpreted.
type viewerCaller struct {
	v *viewer.Viewer
	// pool carries reads and writes over extra viewer connections. It is nil
	// for a caller built on a single connection, which is what the tests and
	// the small command-line viewers use.
	pool *viewer.ConnPool

	// watchOnce makes the translation start exactly once, so a second call to
	// Watch returns the same channel instead of a second consumer racing the
	// first for the same batches.
	done      chan struct{}
	closeOnce sync.Once
	watchOnce sync.Once
	batches   chan Batch
}

// CloseableCaller is a Caller that owns the connections behind it.
type CloseableCaller interface {
	Caller
	Close() error
}

// NewViewerCaller wraps a viewer so the mount can be built over a real
// connection.
func NewViewerCaller(v *viewer.Viewer) Caller { return &viewerCaller{v: v, done: make(chan struct{})} }

// NewPooledViewerCaller wraps a viewer and opens up to readers extra
// connections for reads and writes. The primary stays the only watcher, so one
// update is not delivered to a connection nobody is listening on.
func NewPooledViewerCaller(v *viewer.Viewer, readers int) CloseableCaller {
	return &viewerCaller{v: v, pool: viewer.NewConnPool(v, readers), done: make(chan struct{})}
}

// ProbeCapacity allows one bounded batch per data connection. The pool
// still limits simultaneous wire requests independently.
func (c *viewerCaller) ProbeCapacity() int {
	if c.pool == nil {
		return 0
	}
	return c.pool.Size() * proto.MaxProbes
}

// Close releases the pool and the primary connection. It is safe to call after
// a reconnect replaced this caller: the mount closes the caller it swapped out.
func (c *viewerCaller) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.done)
		if c.pool != nil {
			_ = c.pool.Close()
		}
		err = c.v.Close()
	})
	return err
}

func (c *viewerCaller) List(path string) ([]node.Node, error) {
	if c.pool != nil {
		return c.pool.List(toIndexPath(path))
	}
	return c.v.List(toIndexPath(path))
}

func (c *viewerCaller) Read(path string, off int64, n int) ([]byte, error) {
	if c.pool != nil {
		return c.pool.Read(toIndexPath(path), off, n)
	}
	return c.v.Read(toIndexPath(path), off, n)
}

func (c *viewerCaller) ReadStamped(path string, off int64, n int) ([]byte, string, error) {
	if c.pool != nil {
		return c.pool.ReadStamped(toIndexPath(path), off, n)
	}
	return c.v.ReadStamped(toIndexPath(path), off, n)
}

func (c *viewerCaller) Put(path string, r io.Reader, durable bool) error {
	if c.pool != nil {
		return c.pool.Put(toIndexPath(path), r, durable)
	}
	return c.v.PutWithDurability(toIndexPath(path), r, durable)
}

func (c *viewerCaller) Revision(path string) (string, error) {
	if c.pool != nil {
		return c.pool.Revision(toIndexPath(path))
	}
	return c.v.Revision(toIndexPath(path))
}
func (c *viewerCaller) PutConditional(path string, r io.Reader, durable bool, expected string) error {
	if c.pool != nil {
		return c.pool.PutConditional(toIndexPath(path), r, durable, expected)
	}
	return c.v.PutConditional(toIndexPath(path), r, durable, expected)
}
func (c *viewerCaller) PutConditionalResult(path string, r io.Reader, durable bool, expected string, owner uint64) (proto.NodeJSON, error) {
	if c.pool != nil {
		return c.pool.PutConditionalResult(toIndexPath(path), r, durable, expected, owner)
	}
	return c.v.PutConditionalResult(toIndexPath(path), r, durable, expected, owner)
}
func (c *viewerCaller) Chtimes(path string, atime, mtime proto.FileTime) error {
	if c.pool != nil {
		return c.pool.Chtimes(toIndexPath(path), atime, mtime)
	}
	return c.v.Chtimes(toIndexPath(path), atime, mtime)
}
func (c *viewerCaller) ExtraTime(path, which string, value proto.FileTime) error {
	if c.pool != nil {
		return c.pool.ExtraTime(toIndexPath(path), which, value)
	}
	return c.v.ExtraTime(toIndexPath(path), which, value)
}

func (c *viewerCaller) Mkdir(path string) error {
	if c.pool != nil {
		return c.pool.Mkdir(toIndexPath(path))
	}
	return c.v.Mkdir(toIndexPath(path))
}

func (c *viewerCaller) Remove(path string) error {
	if c.pool != nil {
		return c.pool.Remove(toIndexPath(path))
	}
	return c.v.Remove(toIndexPath(path))
}

func (c *viewerCaller) Rename(oldPath, newPath string) error {
	if c.pool != nil {
		return c.pool.Rename(toIndexPath(oldPath), toIndexPath(newPath))
	}
	return c.v.Rename(toIndexPath(oldPath), toIndexPath(newPath))
}

func (c *viewerCaller) RenameConditional(oldPath, newPath string, source, target *string) error {
	if c.pool != nil {
		return c.pool.RenameConditional(toIndexPath(oldPath), toIndexPath(newPath), source, target)
	}
	return c.v.RenameConditional(toIndexPath(oldPath), toIndexPath(newPath), source, target)
}

// Watch translates the viewer's event channel into the core's batch channel.
//
// viewer's Event and this package's Batch carry the same two things, and they are
// deliberately separate types: node.Node is the filesystem document, and a
// sequence number is transport metadata that has no business in it. The
// translation is therefore a copy of the number and a pass-through of the nodes.
//
// The goroutine ends when the viewer's channel closes, which it does when the
// viewer is closed. Nothing here closes the viewer's channel -- that lifetime
// belongs to the viewer -- and a channel closed by its owner is what lets a
// ranging consumer leave rather than sit on a channel nobody will ever send to.
func (c *viewerCaller) Watch() <-chan Batch {
	c.watchOnce.Do(func() {
		events := c.v.Watch()
		c.batches = make(chan Batch, cap(events))
		go func() {
			defer close(c.batches)
			for e := range events {
				select {
				case c.batches <- Batch{Seq: e.Seq, Nodes: e.Nodes, Resync: e.Resync}:
				case <-c.done:
					return
				}
			}
		}()
	})
	return c.batches
}

func toIndexPath(p string) string {
	if p == "/" || p == "" {
		return ""
	}
	return strings.TrimPrefix(p, "/")
}

func (c *viewerCaller) Link(oldPath, newPath string) error {
	if c.pool != nil {
		return c.pool.Link(toIndexPath(oldPath), toIndexPath(newPath))
	}
	return c.v.Link(toIndexPath(oldPath), toIndexPath(newPath))
}

func (c *viewerCaller) Symlink(target, path string) error {
	if c.pool != nil {
		return c.pool.Symlink(target, toIndexPath(path))
	}
	return c.v.Symlink(target, toIndexPath(path))
}
func (c *viewerCaller) Readlink(path string) (string, error) {
	if c.pool != nil {
		return c.pool.Readlink(toIndexPath(path))
	}
	return c.v.Readlink(toIndexPath(path))
}

func (c *viewerCaller) Snapshot() ([]node.Node, uint64, error) {
	c.Watch()
	return c.v.Snapshot()
}

func (c *viewerCaller) SnapshotBatches(consume func(int, []node.Node)) (uint64, error) {
	c.Watch()
	return c.v.SnapshotBatches(consume)
}

func (c *viewerCaller) Metadata(path string) (node.Node, error) {
	if c.pool != nil {
		return c.pool.Metadata(toIndexPath(path))
	}
	return c.v.Metadata(toIndexPath(path))
}

func (c *viewerCaller) OpenMetadata(path string, known node.Node, prefetch bool) (node.OpenResult, error) {
	if c.pool != nil {
		return c.pool.OpenMetadata(toIndexPath(path), known, prefetch)
	}
	n, err := c.Metadata(path)
	return node.OpenResult{Node: n}, err
}

func (c *viewerCaller) CreateFile(path string, exclusive bool) (node.Node, error) {
	if c.pool != nil {
		return c.pool.CreateFile(toIndexPath(path), exclusive)
	}
	return c.v.CreateFile(toIndexPath(path), exclusive)
}

func (c *viewerCaller) Chmod(path string, mode uint32) error {
	if c.pool != nil {
		return c.pool.Chmod(toIndexPath(path), mode)
	}
	return c.v.Chmod(toIndexPath(path), mode)
}

func (c *viewerCaller) AppendConditional(path string, r io.Reader, durable bool, expected, result string, owner uint64) (proto.NodeJSON, bool, error) {
	if c.pool == nil {
		return proto.NodeJSON{}, false, nil
	}
	return c.pool.AppendConditional(toIndexPath(path), r, durable, expected, result, owner)
}

func (c *viewerCaller) Commit(path string, r io.Reader, id proto.CommitID, mode string, patch *proto.PatchRange) (proto.NodeJSON, bool, error) {
	if c.pool == nil {
		return proto.NodeJSON{}, false, nil
	}
	return c.pool.Commit(toIndexPath(path), r, id, mode, patch)
}
func (c *viewerCaller) ConfirmCommit(path string, id proto.CommitID) error {
	if c.pool == nil {
		return io.ErrClosedPipe
	}
	return c.pool.ConfirmCommit(toIndexPath(path), id)
}
