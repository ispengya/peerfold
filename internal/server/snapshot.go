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
	s.publishEventLocked(event)
}

func (s *Server) publishEventLocked(event proto.EventBody) {
	env := proto.Envelope{Kind: proto.KindEvent}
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
	owners, pending := s.reg.visible()
	trees := s.ix.SnapshotOwners(owners)
	instances := make(map[string]uint64, len(owners))
	for _, owner := range owners {
		instances[owner] = s.router.instance(owner)
	}
	s.metadataMu.Unlock()
	count := len(owners)
	for _, owner := range owners {
		count += len(trees[owner])
	}
	header, _ := json.Marshal(proto.SnapshotBody{Seq: seq, Count: count, Initializing: pending && count == 0})
	if err := c.Send(proto.Envelope{ID: req.ID, Kind: proto.KindSnapshotOK, Body: header}); err != nil {
		return err
	}
	batch := make([]proto.NodeJSON, 0, 256)
	pathBytes := 0
	flush := func() error {
		if err := sendSnapshotBatch(c, req.ID, batch); err != nil {
			return err
		}
		batch = batch[:0]
		pathBytes = 0
		return nil
	}
	// Limit both count and bytes: a path itself may be long.
	add := func(n proto.NodeJSON) error {
		if len(n.Path) > proto.MaxChunk {
			return errSnapshotNodeTooLarge
		}
		if len(batch) == cap(batch) || pathBytes+len(n.Path) > proto.MaxChunk {
			if err := flush(); err != nil {
				return err
			}
		}
		batch = append(batch, n)
		pathBytes += len(n.Path)
		return nil
	}
	for _, owner := range owners {
		if err := add(proto.NodeJSON{Path: owner, Ino: instances[owner], Kind: uint8(node.KindDir), Mode: 0755}); err != nil {
			return err
		}
		for _, n := range trees[owner] {
			wire := wireNode(n)
			wire.Path = ownerPath(owner, n.Path)
			if err := add(wire); err != nil {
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

// Encode the common batch once. Long or escaped names may require splitting.
func sendSnapshotBatch(c *proto.Conn, id uint64, batch []proto.NodeJSON) error {
	if len(batch) == 0 {
		return nil
	}
	body, err := json.Marshal(proto.TreeBatchBody{Nodes: batch})
	if err != nil {
		return err
	}
	if len(body) <= proto.MaxChunk {
		return c.SendData(id, body)
	}
	if len(batch) == 1 {
		return errSnapshotNodeTooLarge
	}
	mid := len(batch) / 2
	if err := sendSnapshotBatch(c, id, batch[:mid]); err != nil {
		return err
	}
	return sendSnapshotBatch(c, id, batch[mid:])
}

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
		if !node.ValidRelPath(address.Path) {
			return
		}
		s.metadataMu.Lock()
		defer s.metadataMu.Unlock()
		nodes = append(nodes, node.Node{Path: address.Path, Kind: node.KindDeleted})
		// If the watch already removed the alias, there is no count to
		// decrement again. Other aliases can also have been restatted.
		if removed, ok := s.ix.Lookup(owner, address.Path); ok && removed.Nlink > 1 {
			for _, peer := range s.ix.LinkedPeers(owner, address.Path, "") {
				if peer.Nlink == removed.Nlink {
					peer.Nlink--
					nodes = append(nodes, peer)
				}
			}
		}
		s.applyNodesLocked(owner, nodes)
		return
	} else {
		var n proto.NodeJSON
		if json.Unmarshal(reply.Body, &n) != nil || !node.ValidRelPath(n.Path) || node.Kind(n.Kind) > node.KindSymlink || n.Size < 0 {
			return
		}
		nodes = append(nodes, fromNodeJSON([]proto.NodeJSON{n})...)
		switch req.Kind {
		case proto.KindRename:
			if !node.ValidRelPath(address.OldPath) || address.NewPath != n.Path {
				return
			}
			s.metadataMu.Lock()
			defer s.metadataMu.Unlock()
			if address.OldPath != address.NewPath {
				changes := []node.Node{{Path: address.OldPath, Kind: node.KindDeleted}}
				// A watcher may have already moved the directory before the
				// acknowledgement reached us. Do not erase that new subtree.
				dest, destExists := s.ix.Lookup(owner, address.NewPath)
				children := s.ix.Descendants(owner, address.OldPath)
				if !destExists || dest.Kind != node.KindDir || node.Kind(n.Kind) != node.KindDir || (dest.Ino != 0 && n.Ino != 0 && (dest.Ino != n.Ino || dest.Dev != n.Dev)) {
					changes = append(changes, node.Node{Path: address.NewPath, Kind: node.KindDeleted})
				}
				changes = append(changes, nodes[0])
				if node.Kind(n.Kind) == node.KindDir {
					for _, child := range children {
						child.Path = address.NewPath + strings.TrimPrefix(child.Path, address.OldPath)
						changes = append(changes, child)
					}
				}
				nodes = changes
			}
			s.applyNodesLocked(owner, nodes)
			return
		case proto.KindLink:
			if !node.ValidRelPath(address.OldPath) || address.NewPath != n.Path || node.Kind(n.Kind) != node.KindFile {
				return
			}
			s.metadataMu.Lock()
			defer s.metadataMu.Unlock()
			// Both names now refer to the same inode with a new link count.
			source := nodes[0]
			source.Path = address.OldPath
			nodes = append(nodes, source)
			for _, peer := range s.ix.LinkedPeers(owner, address.OldPath, "") {
				if peer.Path != address.NewPath && peer.Ino == source.Ino && peer.Dev == source.Dev {
					alias := source
					alias.Path = peer.Path
					nodes = append(nodes, alias)
				}
			}
			s.applyNodesLocked(owner, nodes)
			return
		}
	}
	s.applyNodes(owner, nodes)
}
