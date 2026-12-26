package client

import (
	"encoding/json"
	"fmt"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// uploadWindow is how many tree batches may be in flight before the uploader
// waits for an acknowledgement.
//
// The upload used to be one batch out, one acknowledgement in. On a 50 ms link
// a hundred-thousand-file tree is two hundred batches and therefore two hundred
// round trips of nothing but waiting; the server applies each batch in
// microseconds. Keeping a handful in flight hides that latency while the
// server's acknowledgement remains the backpressure signal, so a fast uploader
// cannot outrun a server that is still indexing.
const uploadWindow = 4

// UploadTree sends the whole shared tree as a sequence of batches, ending with a
// tree_done that is marked as the end of the upload.
//
// It waits for the tree_done acknowledgement, so returning nil means the server
// has the tree rather than merely that it was written to a socket. Because the
// connection is a single ordered stream, that acknowledgement also proves every
// batch before it was applied: the server reads and indexes batches in order
// before it reads the tree_done.
func (c *Client) UploadTree() error { return c.uploadTree(nil) }

func (c *Client) uploadTree(observe func([]node.Node)) error {
	batch := c.batchSize()
	pending := make([]node.Node, 0, batch)
	sent := 0

	// ackBase is the acknowledgement count when the upload started. The window
	// is measured against acks received for this upload rather than against the
	// client's lifetime total, which may already include earlier traffic.
	ackBase := c.ackCount()
	batchesSent := 0

	encode := func() ([]byte, error) {
		return json.Marshal(proto.TreeBatchBody{Nodes: toNodeJSON(pending)})
	}

	sendBatch := func(b []byte) error {
		for batchesSent-(c.ackCount()-ackBase) >= uploadWindow {
			acked := c.ackCount()
			if err := c.waitForAck(acked); err != nil {
				return err
			}
		}
		if _, err := c.send(proto.KindTreeBatch, b, false); err != nil {
			return err
		}
		batchesSent++
		return nil
	}

	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		b, err := encode()
		if err != nil {
			return fmt.Errorf("client: encode tree batch: %w", err)
		}
		if err := sendBatch(b); err != nil {
			return err
		}
		sent += len(pending)
		pending = pending[:0]
		c.onBatchCount(sent)
		return nil
	}

	// overflow reports whether pending, as it stands, is over the byte budget.
	overflow := func() (bool, error) {
		b, err := encode()
		if err != nil {
			return false, fmt.Errorf("client: encode tree batch: %w", err)
		}
		return len(b) > maxBatchBody, nil
	}

	// add buffers one node and flushes when either limit is reached.
	add := func(n node.Node) error {
		// A lone node is always sent on its own, so a single path longer than
		// the whole budget cannot wedge the upload: WriteFrame reports the real
		// limit rather than the client looping for ever trying to fit it.
		if len(pending) > 0 {
			over, err := overflow()
			if err != nil {
				return err
			}
			if over || len(pending) >= batch {
				// Whatever is buffered is what fits. A batch is bounded by
				// bytes as well as by count, because a thousand long paths
				// encode past one frame even though a thousand is the
				// configured number of entries.
				if err := flush(); err != nil {
					return err
				}
			}
		}
		pending = append(pending, n)
		return nil
	}

	if err := Scan(c.shares, batch, func(nodes []node.Node) error {
		if observe != nil {
			observe(nodes)
		}
		for _, n := range nodes {
			if err := add(n); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}

	shares, err := json.Marshal(proto.TreeDoneBody{Shares: c.shares.Names()})
	if err != nil {
		return fmt.Errorf("client: encode tree done: %w", err)
	}
	// eof marks this as the end of the upload. The server refuses a tree_done
	// without it, so a client whose last batch was lost cannot look finished.
	if _, err := c.sendAndWait(proto.KindTreeDone, shares, true, "the upload acknowledgement"); err != nil {
		return err
	}
	return nil
}

// toNodeJSON converts index nodes to their wire form.
func toNodeJSON(nodes []node.Node) []proto.NodeJSON {
	out := make([]proto.NodeJSON, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, proto.NodeJSON{
			Path:  n.Path,
			Kind:  uint8(n.Kind),
			Size:  n.Size,
			Mode:  n.Mode,
			Mtime: n.Mtime,
		})
	}
	return out
}
