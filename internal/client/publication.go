package client

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/ispengya/peerfold/internal/logging"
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
	return c.uploadTreeShares(c.shares, observe)
}

func (c *Client) uploadTreeShares(sh Shares, observe func([]node.Node)) error {
	started := time.Now()
	batch := c.batchSize()
	pending := make([]json.RawMessage, 0, min(batch, DefaultBatch))
	pendingBytes := len("{\"nodes\":[]}")
	sent := 0

	// ackBase is the acknowledgement count when the upload started. The window
	// is measured against acks received for this upload rather than against the
	// client's lifetime total, which may already include earlier traffic.
	ackBase := c.ackCount()
	batchesSent := 0

	encode := func() ([]byte, error) {
		return json.Marshal(struct {
			Nodes []json.RawMessage `json:"nodes"`
		}{pending})
	}

	sendBatch := func(b []byte) error {
		// Use one observation for both the window and the wait. A second
		// read could see all outstanding acks and wait for an unsent batch.
		for acked := c.ackCount(); batchesSent-(acked-ackBase) >= uploadWindow; acked = c.ackCount() {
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
		pendingBytes = len("{\"nodes\":[]}")
		c.onBatchCount(sent)
		return nil
	}

	// Encode each node once. Bound by bytes before appending it to the batch.
	add := func(n node.Node) error {
		encoded, err := json.Marshal(toNodeJSON([]node.Node{n})[0])
		if err != nil {
			return err
		}
		extra := len(encoded)
		if len(pending) > 0 {
			extra++
		}
		if len(pending) > 0 && (len(pending) >= batch || pendingBytes+extra > maxBatchBody) {
			if err := flush(); err != nil {
				return err
			}
			extra = len(encoded)
		}
		pending = append(pending, encoded)
		pendingBytes += extra
		return nil
	}

	logging.Infof("initial tree: scan begin shares=%d batch_size=%d", len(c.shares.names), batch)
	if err := Scan(sh, batch, func(nodes []node.Node) error {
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
		logging.Errorf("initial tree: scan or publication failed after %s entries=%d: %v", time.Since(started), sent, err)
		return err
	}
	if err := flush(); err != nil {
		logging.Errorf("initial tree: final batch failed: %v", err)
		return err
	}

	shares, err := json.Marshal(proto.TreeDoneBody{Shares: c.shares.Names()})
	if err != nil {
		return fmt.Errorf("client: encode tree done: %w", err)
	}
	// eof marks this as the end of the upload. The server refuses a tree_done
	// without it, so a client whose last batch was lost cannot look finished.
	logging.Infof("initial tree: waiting for server acknowledgement entries=%d elapsed=%s", sent, time.Since(started))
	if _, err := c.sendAndWait(proto.KindTreeDone, shares, true, "the upload acknowledgement"); err != nil {
		logging.Errorf("initial tree: server acknowledgement failed: %v", err)
		return err
	}
	logging.Infof("initial tree: server acknowledgement received entries=%d elapsed=%s", sent, time.Since(started))
	return nil
}

// toNodeJSON converts index nodes to their wire form.
func toNodeJSON(nodes []node.Node) []proto.NodeJSON {
	out := make([]proto.NodeJSON, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, proto.NodeJSON{
			Ino: n.Ino, Dev: n.Dev, Ctime: n.Ctime, Uid: n.Uid, Gid: n.Gid,
			Nlink: n.Nlink,
			Path:  n.Path,
			Kind:  uint8(n.Kind),
			Size:  n.Size,
			Mode:  n.Mode,
			Mtime: n.Mtime,
		})
	}
	return out
}
