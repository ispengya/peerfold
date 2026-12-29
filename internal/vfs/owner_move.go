package vfs

import (
	"strings"

	"github.com/ispengya/peerfold/internal/node"
)

// The owner emits an unlink and an upsert for a rename. Only match unique,
// single-link files inside one share on one volume. No matching across a
// snapshot reset, a withdrawn owner or an unrelated later reuse of an inode.
type moveKey struct {
	owner, share string
	dev, ino     uint64
}

func moveIdentity(n node.Node) (moveKey, bool) {
	if n.Kind != node.KindFile || n.Ino == 0 || n.Nlink != 1 {
		return moveKey{}, false
	}
	name := strings.TrimPrefix(n.Path, "/")
	owner, rest, ok := strings.Cut(name, "/")
	if !ok || owner == "" {
		return moveKey{}, false
	}
	share, _, ok := strings.Cut(rest, "/")
	if !ok || share == "" {
		return moveKey{}, false
	}
	return moveKey{owner, share, n.Dev, n.Ino}, true
}

// Called with FS.mu before applying the accepted batch to the replica. The
// watcher can deliver the destination first. Only the final state counts.
func (m *FS) ownerMovesLocked(batch []node.Node, removed []string) map[string]node.Node {
	if m.metadata == nil || len(removed) == 0 || (len(m.files) == 0 && m.onMove == nil) {
		return nil
	}
	var old map[moveKey]string
	for _, p := range removed {
		if strings.Count(p, "/") < 3 {
			continue
		}
		prev, ok := m.metadata.Lookup("tree", strings.TrimPrefix(p, "/"))
		if !ok {
			continue
		}
		if k, valid := moveIdentity(prev); valid {
			if old == nil {
				old = make(map[moveKey]string)
			}
			if _, dup := old[k]; dup {
				old[k] = ""
			} else {
				old[k] = p
			}
		}
	}
	if len(old) == 0 {
		return nil
	}
	moves := make(map[string]node.Node)
	for _, n := range batch {
		k, ok := moveIdentity(n)
		if !ok {
			continue
		}
		p := old[k]
		if p == "" || p == n.Path {
			continue
		}
		// OPEN can already have installed the replacement before the rename
		// event arrives. Moving the old handle over that destination would
		// invalidate a new mmap while its first READ is still in flight.
		if dst, ok := m.metadata.Lookup("tree", strings.TrimPrefix(n.Path, "/")); ok && dst.Kind == node.KindFile && dst.Dev == n.Dev && dst.Ino == n.Ino {
			continue
		}
		if _, exists := moves[p]; exists {
			delete(moves, p)
			old[k] = ""
			continue
		}
		moves[p] = n
	}
	return moves
}

func (m *FS) followOwnerMovesLocked(moves map[string]node.Node) {
	for p, n := range moves {
		current, ok := m.metadata.Lookup("tree", strings.TrimPrefix(n.Path, "/"))
		if !ok || current.Ino != n.Ino || current.Dev != n.Dev || current.Kind != node.KindFile || current.Nlink != 1 {
			delete(moves, p)
			continue
		}
		if _, exists := m.metadata.Lookup("tree", strings.TrimPrefix(p, "/")); exists {
			delete(moves, p)
		}
	}
	if len(moves) == 0 {
		return
	}
	for _, h := range m.files {
		if n, ok := moves[h.path]; ok && h.kind == node.KindFile && h.isClean() && h.readOnly && !h.linked && !h.detached {
			h.path = n.Path
			m.cache.bind(h.fh, h.path)
		}
	}
}

// An ancestor rename may be published as just one directory tombstone and
// a subtree of upserts. Match only open readers, without walking the tree or
// moving a path-based NFS handle that might already name a new occupant.
// Resolve against the old replica first, then verify the final destination.
func (m *FS) parentMovesLocked(batch []node.Node, removed []string) map[*openFile]node.Node {
	if m.metadata == nil || len(m.files) == 0 || len(removed) == 0 {
		return nil
	}
	var displaced map[*openFile]moveKey
	for _, parent := range removed {
		if strings.Count(parent, "/") < 3 {
			continue
		}
		dir, ok := m.metadata.Lookup("tree", strings.TrimPrefix(parent, "/"))
		if !ok || dir.Kind != node.KindDir {
			continue
		}
		for _, h := range m.files {
			if h.detached || !h.readOnly || h.kind != node.KindFile || !h.isClean() || !strings.HasPrefix(h.path, parent+"/") {
				continue
			}
			src, ok := m.metadata.Lookup("tree", strings.TrimPrefix(h.path, "/"))
			if !ok {
				continue
			}
			if displaced == nil {
				displaced = make(map[*openFile]moveKey)
			}
			// A zero key cannot match a target. Ambiguous readers must also be
			// fenced off from a new occupant, even if it is a single-link file.
			displaced[h], _ = moveIdentity(src)
		}
	}
	if len(displaced) == 0 {
		return nil
	}
	targets := make(map[moveKey]node.Node)
	for _, n := range batch {
		k, ok := moveIdentity(n)
		if !ok {
			continue
		}
		if prev, seen := targets[k]; seen && prev.Path != n.Path {
			targets[k] = node.Node{}
			continue
		}
		targets[k] = n
	}
	moves := make(map[*openFile]node.Node, len(displaced))
	for h, k := range displaced {
		target := targets[k]
		if target.Path == h.path {
			target = node.Node{}
		}
		moves[h] = target
	}
	return moves
}

func (m *FS) followParentMovesLocked(moves map[*openFile]node.Node) {
	for h, dst := range moves {
		if dst.Path != "" {
			current, ok := m.metadata.Lookup("tree", strings.TrimPrefix(dst.Path, "/"))
			current.Path = dst.Path
			if ok && current == dst && !m.deletedAncestorLocked(dst.Path) {
				h.path = dst.Path
				m.cache.bind(h.fh, h.path)
				continue
			}
		}
		// Unknown or ambiguous destination. Never read the replacement by name.
		h.detached = true
	}
}
