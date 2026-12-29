package viewer

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// ErrInitializing is returned after draining an empty snapshot whose only
// suppliers are still uploading. Callers can retry on the same connection.
var ErrInitializing = errors.New("viewer: waiting for the initial shared tree")

// Snapshot copies the complete metadata tree. Watch must be started first so
// updates received during streaming remain queued for the snapshot consumer.
func (v *Viewer) Snapshot() ([]node.Node, uint64, error) {
	var nodes []node.Node
	seq, err := v.SnapshotBatches(func(count int, batch []node.Node) {
		if nodes == nil && count > 0 {
			nodes = make([]node.Node, 0, min(count, 1<<20))
		}
		nodes = append(nodes, batch...)
	})
	return nodes, seq, err
}

// SnapshotBatches delivers borrowed slices while draining the snapshot stream.
// Count is a hint until the end marker validates it. Consumers must not publish
// a partial tree or retain the slice after the callback returns.
func (v *Viewer) SnapshotBatches(consume func(count int, batch []node.Node)) (uint64, error) {
	if err := v.require(proto.CapMetadataSnapshot); err != nil {
		return 0, err
	}
	var seq uint64
	err := v.stream(func() error {
		id, err := v.send(proto.KindSnapshot, nil)
		if err != nil {
			return err
		}
		head, err := v.recv(callTimeout)
		if err != nil {
			return err
		}
		if head.Err != "" {
			return businessError(head.Err)
		}
		if head.ID != id || head.Kind != proto.KindSnapshotOK {
			return fmt.Errorf("viewer: invalid metadata snapshot reply")
		}
		var boundary proto.SnapshotBody
		if err := json.Unmarshal(head.Body, &boundary); err != nil {
			return err
		}
		seq = boundary.Seq
		if boundary.Count < 0 {
			return fmt.Errorf("viewer: negative snapshot count")
		}
		received := 0
		var nodes []node.Node
		var batch proto.TreeBatchBody
		defer v.conn.SetReadDeadline(time.Time{})
		for {
			if err := v.conn.SetReadDeadline(time.Now().Add(callTimeout)); err != nil {
				return err
			}
			chunk, done, err := v.pc.RecvDataEvent(id, v.publishEvent)
			if err != nil {
				return err
			}
			if done {
				if boundary.Initializing && received == 0 {
					return ErrInitializing
				}
				if boundary.Count != 0 && received != boundary.Count {
					return fmt.Errorf("viewer: snapshot has %d entries, expected %d", received, boundary.Count)
				}
				return nil
			}
			// JSON fields such as inode and mode may be omitted in a later batch.
			clear(batch.Nodes)
			batch.Nodes = batch.Nodes[:0]
			if err := json.Unmarshal(chunk, &batch); err != nil {
				return err
			}
			received += len(batch.Nodes)
			nodes = appendWireNodes(nodes[:0], batch.Nodes)
			consume(boundary.Count, nodes)
		}
	})
	return seq, err
}
