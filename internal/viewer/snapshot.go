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
				return nil
			}
			var batch proto.TreeBatchBody
			if err := json.Unmarshal(chunk, &batch); err != nil {
				return err
			}
			nodes = append(nodes, nodeJSONToNodes(batch.Nodes)...)
		}
	})
	return nodes, seq, err
}
