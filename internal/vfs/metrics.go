package vfs

import (
	"sync/atomic"

	"github.com/ispengya/peerfold/internal/node"
)

// IOStats counts backend requests, not FUSE callbacks or cache hits. It lets
// metadata-heavy workloads distinguish directory latency from content reads.
type IOStats struct {
	MetadataSnapshots   uint64
	DirectoryRPCs       uint64
	ContentRPCs         uint64 // standalone content reads
	OpenProbes          uint64 // OPEN attribute requests, including those with bodies
	OpenBodies          uint64 // complete files received with attribute probes
	ConfirmedAfterError uint64
	PatchBytesSaved     uint64
	AppendBytesSaved    uint64 // verified prefix bytes omitted from acknowledged uploads
	ContentBytes        uint64
}
type ioMetrics struct{ snapshots, lists, reads, openProbes, openBodies, appendSaved, patchSaved, confirmed, bytes atomic.Uint64 }

func (m *FS) IOStats() IOStats {
	return IOStats{
		MetadataSnapshots:   m.metrics.snapshots.Load(),
		DirectoryRPCs:       m.metrics.lists.Load(),
		ContentRPCs:         m.metrics.reads.Load(),
		OpenProbes:          m.metrics.openProbes.Load(),
		OpenBodies:          m.metrics.openBodies.Load(),
		ConfirmedAfterError: m.metrics.confirmed.Load(),
		PatchBytesSaved:     m.metrics.patchSaved.Load(),
		AppendBytesSaved:    m.metrics.appendSaved.Load(),
		ContentBytes:        m.metrics.bytes.Load(),
	}
}
func (m *FS) readRemote(path string, off int64, n int) ([]byte, error) {
	body, _, err := m.readStamped(path, off, n)
	return body, err
}
func (m *FS) readStamped(path string, off int64, n int) (body []byte, stamp string, err error) {
	m.metrics.reads.Add(1)
	c := m.call()
	if reader, ok := c.(interface {
		ReadStamped(string, int64, int) ([]byte, string, error)
	}); ok {
		body, stamp, err = reader.ReadStamped(path, off, n)
	} else {
		body, err = c.Read(path, off, n)
	}
	m.metrics.bytes.Add(uint64(len(body)))
	return body, stamp, err
}
func (m *FS) listRemote(path string) ([]node.Node, error) {
	m.metrics.lists.Add(1)
	return m.call().List(path)
}
