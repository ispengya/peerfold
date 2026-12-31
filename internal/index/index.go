// Package index is the server's aggregated view of every client's tree.
//
// It is keyed by client name and then by the client's own share-relative path,
// so the same path on two clients is two entries. Paths are case-sensitive and
// are never folded: "Documents" and "documents" are different nodes.
package index

import (
	"errors"
	"sort"
	"strings"
	"sync"

	"github.com/ispengya/peerfold/internal/node"
)

// ErrNotDir reports that a path exists but is not a directory, so it cannot
// have children.
var ErrNotDir = errors.New("index: not a directory")

// ErrNotFound reports that no node is indexed at the path.
var ErrNotFound = errors.New("index: not found")

// The map key already owns the path. Keeping the remaining attributes
// pointer-free avoids scanning a second string per entry during GC.
type attributes struct {
	Ino, Dev              uint64
	Ctime, Size, Mtime    int64
	Uid, Gid, Nlink, Mode uint32
	Kind                  node.Kind
	NoUnixOwner           bool
}

func attributesOf(n node.Node) attributes {
	return attributes{NoUnixOwner: n.NoUnixOwner, Ino: n.Ino, Dev: n.Dev, Ctime: n.Ctime, Size: n.Size, Mtime: n.Mtime, Uid: n.Uid, Gid: n.Gid, Nlink: n.Nlink, Mode: n.Mode, Kind: n.Kind}
}

func (a attributes) node(path string) node.Node {
	return node.Node{NoUnixOwner: a.NoUnixOwner, Path: path, Ino: a.Ino, Dev: a.Dev, Ctime: a.Ctime, Size: a.Size, Mtime: a.Mtime, Uid: a.Uid, Gid: a.Gid, Nlink: a.Nlink, Mode: a.Mode, Kind: a.Kind}
}

// Index holds every client's nodes. The zero value is ready to use.
//
// The mutex is an RWMutex because reads dominate: a listing walks the index far
// more often than a client pushes an update.
type Index struct {
	mu      sync.RWMutex
	clients map[string]map[string]attributes
	// kids is the listing half of the index: client -> directory -> the full
	// paths of its direct children. It is maintained alongside clients rather
	// than derived on demand because Children used to scan every node of a
	// client to answer one listing. On a 100000-node tree that made each
	// directory open O(total nodes), and a walk of a node_modules tree did it
	// once per directory.
	//
	// The empty directory path addresses the top level, whose children are the
	// clients' share roots.
	kids     map[string]map[string]map[string]struct{}
	hints    [8]*siblingHints
	nextHint uint64
	changes  uint64
}

// NewSized reserves space for a single client's snapshot. Treat the remote
// count as a bounded hint. Only call this when the first batch has arrived.
func NewSized(client string, count int) *Index {
	return &Index{clients: map[string]map[string]attributes{client: make(map[string]attributes, min(count, 1<<20))}}
}

// Apply stores nodes under client, replacing any node already indexed at the
// same path. A node whose Kind is node.KindDeleted is not stored: it is an
// instruction to remove that path, which is exactly what Remove does.
//
// A path that is empty, absolute, or contains a ".." component is dropped
// rather than stored. The index is keyed by share-relative paths, and such a
// path would let a later subtree removal reach outside the subtree it names.
func (ix *Index) Apply(client string, nodes []node.Node) {
	ix.mu.Lock()
	ix.changes++
	clear(ix.hints[:])
	defer ix.mu.Unlock()
	hint := min(len(nodes), 1<<20)
	for _, n := range nodes {
		if !validPath(n.Path) {
			continue
		}
		if n.Kind == node.KindDeleted {
			ix.removeLocked(client, n.Path)
			continue
		}
		// A replacement may arrive as a single upsert. A file or link
		// must never keep the old directory's children.
		if n.Kind != node.KindDir && len(ix.kids[client][n.Path]) != 0 {
			ix.removeLocked(client, n.Path)
		}
		if ix.clients == nil {
			ix.clients = make(map[string]map[string]attributes)
		}
		m := ix.clients[client]
		if m == nil {
			m = make(map[string]attributes, hint)
			// A batch may repeatedly remove and recreate the last entry.
			hint = 0
			ix.clients[client] = m
		}
		if _, exists := m[n.Path]; !exists {
			// Index implicit ancestors too: removal must include a subtree even
			// when a peer published a child before its parent.
			for child := n.Path; child != ""; {
				parent := parentOf(child)
				if _, linked := ix.kids[client][parent][child]; linked {
					break
				}
				ix.addKidLocked(client, parent, child)
				child = parent
			}
		}
		m[n.Path] = attributesOf(n)
	}
}

// parentOf returns the directory containing p, or "" for a top-level path.
//
// The index's paths are share-relative and slash-separated; Index.validPath
// guarantees no leading or trailing separator, so the last separator is the
// only one that matters.
func parentOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// addKidLocked records p as a child of dir. The caller holds the write lock.
func (ix *Index) addKidLocked(client, dir, p string) {
	if ix.kids == nil {
		ix.kids = make(map[string]map[string]map[string]struct{})
	}
	dirs := ix.kids[client]
	if dirs == nil {
		dirs = make(map[string]map[string]struct{})
		ix.kids[client] = dirs
	}
	children := dirs[dir]
	if children == nil {
		children = make(map[string]struct{})
		dirs[dir] = children
	}
	children[p] = struct{}{}
}

// dropKidLocked removes p from dir's child set, deleting empty containers.
// The caller holds the write lock.
func (ix *Index) dropKidLocked(client, dir, p string) {
	dirs := ix.kids[client]
	if dirs == nil {
		return
	}
	children := dirs[dir]
	if children == nil {
		return
	}
	delete(children, p)
	if len(children) == 0 {
		delete(dirs, dir)
	}
}

// Remove deletes path and everything beneath it on client.
//
// The comparison is by path component, not by raw string prefix: removing
// "Documents/sub" must not also delete "Documents/subway". A missing parent
// still removes indexed descendants. An empty or invalid path removes nothing;
// RemoveClient is what drops a whole client.
func (ix *Index) Remove(client, path string) {
	ix.mu.Lock()
	ix.changes++
	clear(ix.hints[:])
	defer ix.mu.Unlock()
	ix.removeLocked(client, path)
}

func (ix *Index) removeLocked(client, path string) {
	if !validPath(path) {
		return
	}
	m := ix.clients[client]
	if m == nil {
		return
	}

	// Walk the children index, including orphan subtrees whose parent is absent.
	pending := []string{path}
	for len(pending) > 0 {
		p := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for child := range ix.kids[client][p] {
			pending = append(pending, child)
		}
		ix.removeOneLocked(client, m, p)
		delete(ix.kids[client], p)
	}

	// The removed directory's own child set goes with it. A later path of the
	// same name starts with no children, which is what a recreated empty
	// directory looks like.
	delete(ix.kids[client], path)
	// Prune implicit ancestors once their last descendant is gone. They are
	// traversal links, not real nodes, and must not retain deleted filenames.
	for p := parentOf(path); p != ""; p = parentOf(p) {
		if _, exists := m[p]; exists || len(ix.kids[client][p]) != 0 {
			break
		}
		ix.dropKidLocked(client, parentOf(p), p)
	}
	// A client with no nodes left is gone as a key too. This keeps the
	// comment on Clients honest, and stops a client that removed everything
	// from looking present-but-empty.
	if len(m) == 0 {
		delete(ix.clients, client)
		delete(ix.kids, client)
	}
}

// removeOneLocked deletes one node and its entry in its parent's child set.
// The caller holds the write lock and is responsible for the subtree.
func (ix *Index) removeOneLocked(client string, m map[string]attributes, path string) {
	delete(m, path)
	ix.dropKidLocked(client, parentOf(path), path)
}

// RemoveClient drops every node belonging to client.
func (ix *Index) RemoveClient(client string) {
	ix.mu.Lock()
	ix.changes++
	clear(ix.hints[:])
	defer ix.mu.Unlock()
	delete(ix.clients, client)
	delete(ix.kids, client)
}

// Lookup returns the node indexed at client's path.
func (ix *Index) Lookup(client, path string) (node.Node, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	n, ok := ix.clients[client][path]
	if !ok {
		return node.Node{}, false
	}
	return n.node(path), true
}

// Children returns the direct children of dir on client, ascending by Path.
//
// The empty dir addresses the top level, which is where each share's root node
// lives; it is not a path that is indexed, so it is handled before the
// existence check rather than reported as missing. An unknown client therefore
// yields an empty slice and no error at "" — it has no roots — while any other
// path on an unknown client is ErrNotFound, because nothing is indexed there.
func (ix *Index) Children(client, dir string) ([]node.Node, error) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()

	m := ix.clients[client]
	if dir == "" {
		// The roots are whatever is indexed at one path component, and the
		// child set for the empty parent is exactly those.
		paths := ix.kids[client][""]
		out := make([]node.Node, 0, len(paths))
		for p := range paths {
			if n, ok := m[p]; ok {
				out = append(out, n.node(p))
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
		return out, nil
	}

	parent, ok := m[dir]
	if !ok {
		return nil, ErrNotFound
	}
	if parent.Kind != node.KindDir {
		return nil, ErrNotDir
	}

	paths := ix.kids[client][dir]
	out := make([]node.Node, 0, len(paths))
	for p := range paths {
		if n, ok := m[p]; ok {
			out = append(out, n.node(p))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// Clients returns the client names that have nodes, ascending.
func (ix *Index) Clients() []string {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	out := make([]string, 0, len(ix.clients))
	for c := range ix.clients {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// Len returns the total number of nodes across all clients.
func (ix *Index) Len() int {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	n := 0
	for _, m := range ix.clients {
		n += len(m)
	}
	return n
}

// validPath reports whether p may be indexed.
//
// Paths are share-relative and slash-separated, so this rejects:
//   - the empty path;
//   - anything absolute (leading "/");
//   - any "." or ".." component, which would let a later subtree removal reach
//     outside the subtree it names;
//   - empty components, from a leading, trailing, or doubled "/", which make a
//     path that is its own parent's "child" and that Remove cannot match;
//   - any backslash. A Windows-style separator would otherwise arrive as one
//     opaque component: "Documents\..\..\etc" contains no "/" to split on, so
//     it would be stored and later joined onto a share root as a real escape.
//
// A rejected path is dropped rather than reported, so a non-conforming peer
// cannot poison the index. That also means the index cannot be relied on to
// tell a caller its path was bad.
func validPath(p string) bool {
	// The shape is defined by node.ValidRelPath so the index, the server's
	// event/accepted-path checks, and the client's scanner cannot drift apart.
	return node.ValidRelPath(p)
}

// Snapshot copies all indexed nodes under one read lock. Callers may stream
// the copy without holding the index lock across network IO.
func (ix *Index) Snapshot() map[string][]node.Node {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.snapshotLocked(nil)
}

// SnapshotOwners skips partial uploads without copying their nodes.
func (ix *Index) SnapshotOwners(owners []string) map[string][]node.Node {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	selected := make(map[string]bool, len(owners))
	for _, owner := range owners {
		selected[owner] = true
	}
	return ix.snapshotLocked(selected)
}
func (ix *Index) snapshotLocked(selected map[string]bool) map[string][]node.Node {
	out := make(map[string][]node.Node, len(ix.clients))
	for owner, entries := range ix.clients {
		if selected != nil && !selected[owner] {
			continue
		}
		nodes := make([]node.Node, 0, len(entries))
		for path, n := range entries {
			nodes = append(nodes, n.node(path))
		}
		out[owner] = nodes
	}
	return out
}

// Descendants returns a parent-first copy of the entries below path, including
// branches whose intermediate directories have yet to arrive. Callers serialize
// the subsequent rename with other mutations using their metadata lock.
func (ix *Index) Descendants(client, path string) []node.Node {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	dirs, entries := ix.kids[client], ix.clients[client]
	var out []node.Node
	pending := []string{path}
	for len(pending) > 0 {
		p := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for child := range dirs[p] {
			if n, ok := entries[child]; ok {
				out = append(out, n.node(child))
			}
			if len(dirs[child]) != 0 {
				pending = append(pending, child)
			}
		}
	}
	return out
}

// LinkedPeers returns other known names for the same hard-linked file. The
// scan is confined to hard-link mutations. Ordinary unlinks only do a lookup.
// Paths in a mount replica also include the owner, so limit the search to the
// given namespace. This is metadata only, never an authorization check.
func (ix *Index) LinkedPeers(client, path, prefix string) []node.Node {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	entries := ix.clients[client]
	file, ok := entries[path]
	if !ok || file.Kind != node.KindFile || file.Nlink < 2 || file.Ino == 0 {
		return nil
	}
	var peers []node.Node
	for name, n := range entries {
		if name != path && n.Kind == node.KindFile && n.Dev == file.Dev && n.Ino == file.Ino && strings.HasPrefix(name, prefix) {
			peers = append(peers, n.node(name))
		}
	}
	return peers
}

type siblingHints struct {
	client, dir string
	maxSize     int64
	paths       []string
}

// SmallFilePaths returns sorted, read-only prefetch hints. Never use these
// paths to resolve a lookup. Skip speculation in very large directories.
func (ix *Index) SmallFilePaths(client, dir string, maxSize int64) []string {
	ix.mu.RLock()
	for _, h := range ix.hints {
		if h != nil && h.client == client && h.dir == dir && h.maxSize == maxSize {
			ix.mu.RUnlock()
			return h.paths
		}
	}
	kids := ix.kids[client][dir]
	if len(kids) == 0 || len(kids) > 32768 {
		ix.mu.RUnlock()
		return nil
	}
	generation := ix.changes
	files := ix.clients[client]
	paths := make([]string, 0, len(kids))
	for p := range kids {
		if n := files[p]; n.Kind == node.KindFile && n.Nlink <= 1 && n.Size > 0 && n.Size <= maxSize {
			paths = append(paths, p)
		}
	}
	ix.mu.RUnlock()
	sort.Strings(paths)
	ix.mu.Lock()
	if generation == ix.changes {
		ix.hints[ix.nextHint%uint64(len(ix.hints))] = &siblingHints{client, dir, maxSize, paths}
		ix.nextHint++
	}
	ix.mu.Unlock()
	return paths
}
