package vfs

import (
	"path"
	"sort"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

const smallFileLimit = 64 << 10

// A real content read predicts sibling reads in Git, search and builds. Warm
// at most sixteen small siblings using one speculation token and two workers.
// Bytes go through the normal generation-aware, bounded cache; no kernel cache
// is pinned, and browsing a directory never downloads its file contents.
func (m *FS) prefetchSmallSiblings(current string) {
	limit := min(m.opts.SmallFilePrefetch, 16)
	if limit <= 0 || m.offline() {
		return
	}
	select {
	case m.directories.smallFileBatch <- struct{}{}:
	default:
		return
	}
	select {
	case m.prefetchTokens <- struct{}{}:
	default:
		<-m.directories.smallFileBatch
		return
	}
	dir := path.Dir(current)
	m.directories.mu.Lock()
	entry, ok := m.directories.entries[dir]
	var candidates []string
	if ok && time.Since(entry.fetched) < m.directories.listingTTL() {
		if !entry.smallFilesReady {
			for _, n := range entry.children {
				if n.Kind == node.KindFile && n.Nlink <= 1 && n.Size > 0 && n.Size <= smallFileLimit {
					entry.smallFiles = append(entry.smallFiles, n.Path)
				}
			}
			sort.Strings(entry.smallFiles)
			entry.smallFilesReady = true
			m.directories.entries[dir] = entry
		}
		candidates = entry.smallFiles
	}
	m.directories.mu.Unlock()
	if ix := m.replica(); ix != nil {
		candidates = nil
		nodes, err := ix.Children("tree", strings.TrimPrefix(dir, "/"))
		if err == nil {
			for _, n := range nodes {
				if n.Kind == node.KindFile && n.Nlink <= 1 && n.Size > 0 && n.Size <= smallFileLimit {
					candidates = append(candidates, fusePath(n.Path))
				}
			}
			sort.Strings(candidates)
		}
	}
	// Scan forward from the requested name, wrapping once. This avoids warming
	// the same first few names on every read in a large directory.
	start := sort.SearchStrings(candidates, current)
	go func() {
		defer func() { <-m.prefetchTokens; <-m.directories.smallFileBatch }()
		tokens := make(chan struct{}, max(1, min(2, m.readConcurrency()/2)))
		finished := make(chan struct{}, min(limit, len(candidates)))
		count := 0
		for i := 0; i < len(candidates) && count < limit; i++ {
			p := candidates[(start+i)%len(candidates)]
			if p == current {
				continue
			}
			count++
			tokens <- struct{}{}
			go func() {
				defer func() { <-tokens; finished <- struct{}{} }()
				if m.offline() {
					return
				}
				fh, code := m.Open(p, OReadOnly)
				if code != 0 {
					return
				}
				defer m.Release(p, fh)
				t, code := m.readTarget(p, fh)
				if code != 0 || t.linked || t.size > smallFileLimit {
					return
				}
				_, _ = m.fetchChunk(fh, p, 0, cacheBlock)
			}()
		}
		for i := 0; i < count; i++ {
			<-finished
		}
	}()
}
