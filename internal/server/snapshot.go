package server

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/logging"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// publishMetadataLocked is called with metadataMu held, after applying the
// same change to the index. Queueing events here preserves the snapshot order.
func (s *Server) publishMetadataLocked(env proto.Envelope) {
	var event proto.EventBody
	if json.Unmarshal(env.Body, &event) != nil {
		return
	}

	s.metadataSeq++
	event.Seq = s.metadataSeq
	env.Body, _ = json.Marshal(event)
	if len(env.Body)+128 > proto.MaxPayload {
		// One owner mutation must remain one visible index transaction. When
		// its complete event cannot fit (e.g. a large subtree rename), ask for
		// an atomic snapshot replacement rather than exposing partial batches.
		env.Body, _ = json.Marshal(proto.EventBody{Seq: s.metadataSeq, Resync: true})
	}
	s.broadcast(env)
}

func (s *Server) replySnapshot(c *proto.Conn, req proto.Envelope) error {
	started := time.Now()
	s.metadataMu.Lock()
	seq := s.metadataSeq
	trees := s.ix.Snapshot()
	owners := s.reg.Live()
	s.metadataMu.Unlock()
	header, _ := json.Marshal(proto.SnapshotBody{Seq: seq})
	if err := c.Send(proto.Envelope{ID: req.ID, Kind: proto.KindSnapshotOK, Body: header}); err != nil {
		return err
	}
	batch := make([]proto.NodeJSON, 0, 256)
	count := 0
	batchBytes := 16
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		body, err := json.Marshal(proto.TreeBatchBody{Nodes: batch})
		if err != nil {
			return err
		}
		if err := c.SendData(req.ID, body); err != nil {
			return err
		}
		count += len(batch)
		batch = batch[:0]
		batchBytes = 16
		return nil
	}
	// Limit both count and bytes: a path itself may be long.
	add := func(n proto.NodeJSON) error {
		encoded, err := json.Marshal(n)
		if err != nil {
			return err
		}
		if len(encoded)+32 > proto.MaxChunk {
			return errSnapshotNodeTooLarge
		}
		if len(batch) > 0 {
			if len(batch) >= 256 || batchBytes+len(encoded)+1 > proto.MaxChunk {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		batch = append(batch, n)
		batchBytes += len(encoded) + 1
		return nil
	}
	for _, owner := range owners {
		if err := add(proto.NodeJSON{Path: owner, Kind: uint8(node.KindDir), Mode: 0755}); err != nil {
			return err
		}
		for _, n := range withClient(owner, toNodeJSON(trees[owner])) {
			if err := add(n); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	logging.Infof("server: metadata snapshot entries=%d revision=%d took=%s", count, seq, time.Since(started))
	return c.SendData(req.ID, nil)
}

var errSnapshotNodeTooLarge = errors.New("metadata node exceeds snapshot frame limit")

func (s *Server) publishMutation(owner string, req proto.Envelope, reply proto.Envelope) {
	var address struct {
		Path    string `json:"path"`
		OldPath string `json:"old_path"`
		NewPath string `json:"new_path"`
	}
	if json.Unmarshal(req.Body, &address) != nil {
		return
	}
	var nodes []node.Node
	if req.Kind == proto.KindRemove {
		nodes = append(nodes, node.Node{Path: address.Path, Kind: node.KindDeleted})
	} else {
		var n proto.NodeJSON
		if json.Unmarshal(reply.Body, &n) != nil || !node.ValidRelPath(n.Path) {
			return
		}
		nodes = append(nodes, fromNodeJSON([]proto.NodeJSON{n})...)
		if req.Kind == proto.KindRename {
			// Directory descendants must move as one index transaction too.
			trees := s.ix.Snapshot()
			for _, child := range trees[owner] {
				if strings.HasPrefix(child.Path, address.OldPath+"/") {
					child.Path = address.NewPath + strings.TrimPrefix(child.Path, address.OldPath)
					nodes = append(nodes, child)
				}
			}
			nodes = append([]node.Node{{Path: address.OldPath, Kind: node.KindDeleted}, {Path: address.NewPath, Kind: node.KindDeleted}}, nodes...)
		}
	}
	if len(nodes) == 0 {
		return
	}
	body, _ := json.Marshal(proto.EventBody{Nodes: toNodeJSON(nodes)})
	s.applyEvent(owner, proto.Envelope{Kind: proto.KindEvent, Body: body})
}
