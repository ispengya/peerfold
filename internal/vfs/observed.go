package vfs

import (
	"crypto/sha256"
	"fmt"
	"hash"
	"strings"

	"github.com/ispengya/peerfold/internal/node"
)

// The NFS adapter opens a temporary handle per READ. Track only ranges
// returned to the kernel, never speculative blocks. Hash contiguous bytes
// immediately. Out-of-order ranges refer to immutable cache blocks, without
// retaining file bodies beyond the normal cache budget.
type observedRead struct {
	generation uint64
	size, end  int64
	digest     hash.Hash
	pending    map[int64]int64
}

func (m *FS) observeRangeLocked(path string, gen uint64, off int64, data []byte, size int64) string {
	r, ok := m.observedReads.Get(path)
	if !ok || r.generation != gen || r.size != size {
		r = &observedRead{generation: gen, size: size, digest: sha256.New()}
		m.observedReads.Add(path, r)
	}
	end := off + int64(len(data))
	if end > size || end <= r.end {
		return ""
	}
	if off > r.end {
		if r.pending == nil {
			r.pending = make(map[int64]int64)
		}
		if len(r.pending) >= 32 {
			m.observedReads.Remove(path)
			return ""
		}
		r.pending[off] = max(r.pending[off], end)
		return ""
	}
	r.digest.Write(data[r.end-off:])
	r.end = end
	for len(r.pending) > 0 {
		next := r.end
		for start, stop := range r.pending {
			if start <= r.end {
				next = max(next, stop)
				delete(r.pending, start)
			}
		}
		if next == r.end {
			break
		}
		for r.end < next {
			pos := r.end / cacheBlock
			m.cache.mu.Lock()
			block := m.cache.items[blockKey{path: path, gen: gen, block: pos}]
			m.cache.mu.Unlock()
			start := r.end % cacheBlock
			if start >= int64(len(block)) {
				m.observedReads.Remove(path)
				return ""
			}
			n := min(int64(len(block))-start, next-r.end)
			r.digest.Write(block[start : start+n])
			r.end += n
		}
	}
	if r.end != size {
		return ""
	}
	m.observedReads.Remove(path)
	return fmt.Sprintf("%x:%d", r.digest.Sum(nil), size)
}

// A move can leave an editor still targeting the old spelling. Preserve its
// precondition for a replacement there, but allow creating a vacant name.
func (m *FS) observedLocked(path string) (string, bool) {
	if rev, ok := m.editBases.Peek(path); ok {
		return rev, true
	}
	return m.movedBases.Peek(path)
}

// A complete reread or a new publication retires the old-name guard.
func (m *FS) rememberBaseLocked(path, rev string) {
	m.movedBases.Remove(path)
	m.editBases.Add(path, rev)
}

// Use the pre-event replica to match only observed single-link files
// displaced in this batch. Never infer a move from a later inode reuse.
func (m *FS) displacedBasesLocked(removed []string) map[moveKey]string {
	if m.metadata == nil || len(removed) == 0 || m.editBases.Len() == 0 {
		return nil
	}
	var found map[moveKey]string
	collect := func(path string) {
		if _, ok := m.editBases.Peek(path); !ok {
			return
		}
		n, ok := m.metadata.Lookup("tree", strings.TrimPrefix(path, "/"))
		if !ok {
			return
		}
		k, ok := moveIdentity(n)
		if !ok {
			return
		}
		if found == nil {
			found = make(map[moveKey]string)
		}
		if prev, exists := found[k]; exists && prev != path {
			found[k] = ""
		} else {
			found[k] = path
		}
	}
	var dirs map[string]bool
	for _, p := range removed {
		if strings.Count(p, "/") < 3 {
			continue
		}
		collect(p)
		if n, ok := m.metadata.Lookup("tree", strings.TrimPrefix(p, "/")); ok && n.Kind == node.KindDir {
			if dirs == nil {
				dirs = map[string]bool{}
			}
			dirs[p] = true
		}
	}
	if len(dirs) > 0 {
		for _, p := range m.editBases.Keys() {
			for parent := p; ; {
				i := strings.LastIndexByte(parent, '/')
				if i <= 0 {
					break
				}
				parent = parent[:i]
				if dirs[parent] {
					collect(p)
					break
				}
			}
		}
	}
	return found
}

func (m *FS) followObservedLocked(old map[moveKey]string, batch []node.Node) {
	if len(old) == 0 {
		return
	}
	targets := map[moveKey]string{}
	for _, n := range batch {
		k, ok := moveIdentity(n)
		if !ok || old[k] == "" {
			continue
		}
		if prev, seen := targets[k]; seen && prev != n.Path {
			targets[k] = ""
		} else {
			targets[k] = n.Path
		}
	}
	for k, dst := range targets {
		p := old[k]
		if dst == "" || dst == p {
			continue
		}
		now, _ := m.metadata.Lookup("tree", strings.TrimPrefix(dst, "/"))
		if key, ok := moveIdentity(now); !ok || key != k {
			continue
		}
		if _, exists := m.editBases.Peek(dst); exists {
			continue
		}
		if rev, ok := m.editBases.Peek(p); ok {
			// Keep the source entry until an acknowledged local rename
			// moves it, or a reread replaces it. The data connection can
			// still be waiting for a reply to this very rename.
			m.rememberBaseLocked(dst, rev)
		}
	}
}
