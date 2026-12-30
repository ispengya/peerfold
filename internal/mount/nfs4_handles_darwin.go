package mount

import (
	"crypto/rand"
	"path"
	"strings"
	"sync"

	"github.com/go-git/go-billy/v5"
	"github.com/hashicorp/golang-lru/v2/simplelru"
	nfs "github.com/willscott/go-nfs"
	"github.com/willscott/go-nfs/helpers"
)

// Each mount exports a single filesystem. go-nfs resolves READ by handle
// on every request, so a confirmed owner rename must move the mapping too.
// Both directions share the same lock and eviction policy.
type nfsHandles struct {
	nfs.Handler
	fs    *nfsFS
	mu    sync.Mutex
	limit int
	root  [16]byte
	paths *simplelru.LRU[[16]byte, string]
	ids   map[string][16]byte
}

func newNFSHandles(fs *nfsFS, limit int) *nfsHandles {
	h := &nfsHandles{Handler: helpers.NewNullAuthHandler(fs), fs: fs, limit: limit, ids: make(map[string][16]byte)}
	rand.Read(h.root[:])
	var err error
	h.paths, err = simplelru.NewLRU(limit, func(id [16]byte, p string) { delete(h.ids, p) })
	if err != nil {
		panic(err)
	}
	return h
}

func (h *nfsHandles) ToHandle(_ billy.Filesystem, parts []string) []byte {
	p := h.fs.Join(parts...)
	if p == "/" {
		root := h.root
		return root[:]
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	id, ok := h.ids[p]
	if !ok {
		rand.Read(id[:])
		h.ids[p] = id
	}
	h.paths.Add(id, p)
	return id[:]
}

func (h *nfsHandles) FromHandle(raw []byte) (billy.Filesystem, []string, error) {
	if len(raw) == len(h.root) {
		id := [16]byte(raw)
		if id == h.root {
			return h.fs, []string{}, nil
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if p, ok := h.paths.Get(id); ok {
			for parent := path.Dir(p); parent != "/"; parent = path.Dir(parent) {
				if ancestor, ok := h.ids[parent]; ok {
					h.paths.Get(ancestor)
				}
			}
			return h.fs, strings.Split(p[1:], "/"), nil
		}
	}
	return nil, nil, &nfs.NFSStatusError{NFSStatus: nfs.NFSStatusStale}
}

func (h *nfsHandles) InvalidateHandle(_ billy.Filesystem, raw []byte) error {
	if len(raw) == len(h.root) {
		h.mu.Lock()
		h.paths.Remove([16]byte(raw))
		h.mu.Unlock()
	}
	return nil
}

func (h *nfsHandles) withdraw(root string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for p, id := range h.ids {
		if p == root || strings.HasPrefix(p, root+"/") {
			h.paths.Remove(id) // eviction also removes the reverse mapping
		}
	}
}

func (h *nfsHandles) move(from, to string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id, ok := h.ids[from]
	if !ok || from == to {
		return
	}
	if replaced, exists := h.ids[to]; exists {
		h.paths.Remove(replaced)
	}
	delete(h.ids, from)
	h.ids[to] = id
	h.paths.Add(id, to)
}

func (h *nfsHandles) HandleLimit() int { return h.limit }
