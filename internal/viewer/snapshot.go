package viewer

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// Snapshot copies the complete metadata tree. Watch must be started first so
// updates received during streaming remain queued for the snapshot consumer.
func (v *Viewer) Snapshot() ([]node.Node, uint64, error) {
	if err := v.require(proto.CapMetadataSnapshot); err != nil {
		return nil, 0, err
	}
	var nodes []node.Node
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
		if boundary.Count > 0 {
			nodes = make([]node.Node, 0, min(boundary.Count, 1<<20))
		}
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
				if boundary.Count != 0 && len(nodes) != boundary.Count {
					return fmt.Errorf("viewer: snapshot has %d entries, expected %d", len(nodes), boundary.Count)
				}
				return nil
			}
			// JSON fields such as inode and mode may be omitted in a later batch.
			clear(batch.Nodes)
			batch.Nodes = batch.Nodes[:0]
			if err := json.Unmarshal(chunk, &batch); err != nil {
				return err
			}
			nodes = appendWireNodes(nodes, batch.Nodes)
		}
	})
	return nodes, seq, err
}
