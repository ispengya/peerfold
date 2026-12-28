package vfs

import (
	"sync/atomic"

	"github.com/ispengya/peerfold/internal/node"
)

// IOStats counts backend requests, not FUSE callbacks or cache hits. It lets
// metadata-heavy workloads distinguish directory latency from content reads.
type IOStats struct {
	MetadataSnapshots uint64
	DirectoryRPCs     uint64
	ContentRPCs       uint64
	ContentBytes      uint64
}
type ioMetrics struct{ snapshots, lists, reads, bytes atomic.Uint64 }

func (m *FS) IOStats() IOStats {
	return IOStats{MetadataSnapshots: m.metrics.snapshots.Load(), DirectoryRPCs: m.metrics.lists.Load(), ContentRPCs: m.metrics.reads.Load(), ContentBytes: m.metrics.bytes.Load()}
}
func (m *FS) readRemote(path string, off int64, n int) ([]byte, error) {
	m.metrics.reads.Add(1)
	body, err := m.call().Read(path, off, n)
	m.metrics.bytes.Add(uint64(len(body)))
	return body, err
}
func (m *FS) listRemote(path string) ([]node.Node, error) {
	m.metrics.lists.Add(1)
	return m.call().List(path)
}
