package client

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/errtoken"
	"github.com/ispengya/peerfold/internal/logging"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// fileService executes requests against declared local shares. The owning
// Client admits/drains requests and keeps the connection session alive.
type fileService struct {
	receipts     receiptLog
	syncs        syncQueue
	conn         net.Conn
	pc           *proto.Conn
	fs           *FS
	name         string
	shuttingDown func() bool
}

func (c *fileService) sendReadReply(kind string, head proto.Envelope, data []byte) error {
	if kind == proto.KindProbe {
		head.Kind = proto.KindProbeOK
		return c.pc.Send(head)
	}
	head.Kind = proto.KindReadOK
	return c.pc.SendReply(head, data)
}

// satisfyRead answers a regular read with three parts, in order: a control
// frame saying whether the file could be read, the content as a data stream, and
// a control frame closing the answer.
//
// Two control frames rather than one because they answer different questions.
// The head frame is what the server reads before the content, and it is where
// "no such file" lives: the content stream alone cannot tell a deleted file from
// a zero-byte one. The tail frame is what unblocks the server's forwarding loop,
// which has to have finished reading the stream before it can resume reading
// control frames off this connection.
func (c *fileService) satisfyRead(env proto.Envelope, req proto.ReadBody, decodeErr error, queued time.Duration) error {
	started := time.Now()
	var attributes json.RawMessage
	var reason error
	var data []byte
	var revision string
	if c.shuttingDown() {
		reason = errShuttingDown
	} else if decodeErr != nil {
		reason = fmt.Errorf("bad read request: %v", decodeErr)
	} else if env.Kind == proto.KindProbe && !req.ValidProbe() {
		reason = fmt.Errorf("bad attribute probe")
	} else if req.Client != c.name {
		// The request names a client this one is not. That is a server-side
		// routing mistake, and answering it would read the wrong machine's disk.
		reason = fmt.Errorf("read request is addressed to %q, not %q", req.Client, c.name)
	} else {
		// req.Client is this client's own name, which is how the server routes
		// the request; the share is the first component of the path, because
		// everything after the client name belongs to this client's namespace.
		var err error
		if len(req.Probes) > 0 {
			if env.Kind != proto.KindProbe {
				err = fmt.Errorf("invalid batch request")
			} else {
				attributes, err = c.probeBatch(req.Probes)
			}
		} else if req.Receipt != nil {
			attributes, err = c.receiptReply(req)
		} else if req.MetadataOnly {
			var n node.Node
			n, err = c.fs.metadata(req.Path)
			err = tokenForOSError(err)
			if err == nil {
				if !req.WithSmallFile && req.IfAttributes != "" && n.AttributeKey() == req.IfAttributes {
					revision = proto.AttributesUnchanged
				} else {
					attributes, _ = json.Marshal(toNodeJSON([]node.Node{n})[0])
				}
				if req.WithSmallFile && n.Kind == node.KindFile && n.Nlink == 1 && n.Size > 0 && n.Size <= proto.MaxOpenBytes {
					// Keep normal path/alias authorization and descriptor rechecks.
					// A failed or raced speculative read must not fail OPEN or
					// attach a different file's bytes to this metadata sample.
					body, info, readErr := c.fs.readRange(shareOf(req.Path), restOf(req.Path), 0, int(n.Size), true)
					if readErr == nil && int64(len(body)) == n.Size && nodeFromInfo(req.Path, info) == n {
						data, revision = body, n.ReadStamp()
					}
				}
			}
		} else if req.LinkTarget {
			var target string
			target, err = c.fs.Readlink(shareOf(req.Path), restOf(req.Path))
			data = []byte(target)
		} else if req.VersionOnly {
			revision, err = c.fs.Revision(shareOf(req.Path), restOf(req.Path))
		} else {
			var info os.FileInfo
			data, info, err = c.fs.ReadAt(shareOf(req.Path), restOf(req.Path), req.Off, req.N)
			if err == nil {
				// A range stamp identifies the descriptor sampled by this read. It
				// cannot stand in for the content revision used by conditional writes.
				n := nodeFromInfo("", info)
				revision = n.ReadStamp()
			}
		}
		if err != nil {
			logging.Errorf("client: read %s failed: %v", req.Path, err)
			reason = err
			data = nil
		}
	}

	// One line for a slow or failed read, none for the ordinary ones. A build
	// walks thousands of units; logging each of them is a synchronous write
	// that costs more than the read it describes.
	if took := time.Since(started); took+queued > 100*time.Millisecond || reason != nil {
		logging.Infof("client: read %s off=%d n=%d bytes=%d took=%s err=%v id=%d queued=%s metadata=%t revision=%t",
			req.Path, req.Off, req.N, len(data), took, reason, env.ID, queued, req.MetadataOnly, req.VersionOnly)
	}

	head := proto.Envelope{ID: env.ID, Revision: revision, Body: attributes}
	if reason != nil {
		// The reason is reported, not swallowed: this is the only place a user
		// can learn why the read failed.
		head.Err = reason.Error()
	}
	return c.sendReadReply(env.Kind, head, data)
}

// satisfyWrite answers a write request with the same three parts a read uses: a
// control frame saying whether it worked, the content stream (empty, but always
// present and always ended), and a control frame closing the answer.
//
// The stream is owed even by the operations that carry no content. The server
// reads it before it resumes reading control frames, so a mkdir that skipped its
// stream would leave the server's frame count wrong on this connection for ever
// after — the next control frame would be read as that stream's data.
//
// Content arrives after the announcement, on the same connection, one frame at a
// time. That is why the file is written from inside this loop: the frames are
// consumed as they arrive, so a file far larger than one frame never has to be
// held whole, and the connection stays at a frame boundary throughout.
func (c *fileService) satisfyWrite(env proto.Envelope, owner *Client) error {
	var req proto.WriteBody
	var pending pendingSync
	// Only independent, verified durable puts may overlap the previous
	// directory flush. Finish earlier work before other namespace changes.
	grouped := env.Kind == proto.KindWrite && json.Unmarshal(env.Body, &req) == nil && req.Operation != "" && req.Durability == proto.WriteDurabilityDurable && req.ExpectedRevision != nil
	if !grouped || c.receipts.busy(req.Operation, req.Path) {
		c.syncs.wait()
	} else {
		c.syncs.observe()
	}
	started := time.Now()
	var reason error
	if c.shuttingDown() {
		// Every write request is followed by a content stream, empty or not, and
		// the server waits for it to be consumed before it reads any other frame
		// on this connection. Refusing without draining would leave the stream
		// to be parsed as the next control frame.
		_ = c.drainContent(env.ID)
		reason = errShuttingDown
	} else {
		switch env.Kind {
		case proto.KindMkdir:
			reason = c.serveMkdir(env)
		case proto.KindRemove:
			reason = c.serveRemove(env)
		case proto.KindRename:
			reason = c.serveRename(env)
		case proto.KindWrite:
			if grouped {
				reason = c.servePutPending(env, &pending)
			} else {
				reason = c.servePut(env)
			}
		case proto.KindChmod:
			reason = c.serveChmod(env)
		case proto.KindChtimes:
			reason = c.serveChtimes(env)
		case proto.KindSymlink:
			reason = c.serveSymlink(env)
		case proto.KindLink:
			reason = c.serveLink(env)
		default:
			reason = fmt.Errorf("write request has unknown kind %q", env.Kind)
		}
	}
	logging.Infof("client: %s took=%s err=%v", env.Kind, time.Since(started), reason)

	head := proto.Envelope{ID: env.ID, Kind: proto.KindWriteOK}
	if reason == nil {
		var req struct {
			Path    string `json:"path"`
			OldPath string `json:"old_path"`
			NewPath string `json:"new_path"`
		}
		if json.Unmarshal(env.Body, &req) == nil {
			path := req.Path
			if req.NewPath != "" {
				path = req.NewPath
			}
			if n, err := c.fs.metadata(path); err == nil {
				head.Body, _ = json.Marshal(toNodeJSON([]node.Node{n})[0])
			}
		}
	}

	if reason != nil {
		head.Err = reason.Error()
	} else if req.Operation != "" && req.ExpectedRevision != nil {
		r := commitRecord(req)
		if pending.dir != nil {
			c.receipts.start(r)
			owner.beginServe()
			pending.complete = func(err error) {
				defer owner.endServe()
				c.receipts.finish(r, err)
				if err != nil {
					head.Err = fmt.Sprintf("syncing published file: %v", err)
					head.Body = nil
				}
				if err := c.pc.SendReply(head, nil); err != nil {
					owner.endLoop(err)
					_ = owner.Close()
				}
			}
			c.syncs.submit(pending)
			return nil
		}
		c.receipts.finish(r, nil)
	}
	return c.pc.SendReply(head, nil)
}

// drainContent reads the request's content stream to its end and discards it.
//
// It is used when the operation has already failed before the content was
// wanted. The frames are still on the wire, so they have to be consumed; leaving
// them would make every later frame on this connection be read as one position
// earlier than it really is.
func (c *fileService) drainContent(id uint64) error {
	for {
		_, done, err := c.pc.RecvData(id)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
}

// servePut handles a whole-file write-back, either replacing the target or
// refusing to touch a name that is already taken.
func (c *fileService) servePut(env proto.Envelope) error { return c.servePutPending(env, nil) }
func (c *fileService) servePutPending(env proto.Envelope, pending *pendingSync) error {
	var req proto.WriteBody
	if err := json.Unmarshal(env.Body, &req); err != nil {
		// The content still has to leave the connection, whatever the
		// announcement said. Decoding failed, but the stream did not.
		_ = c.drainContent(env.ID)
		return fmt.Errorf("bad write request: %v", err)
	}
	if req.Client != c.name {
		_ = c.drainContent(env.ID)
		return fmt.Errorf("write request is addressed to %q, not %q", req.Client, c.name)
	}
	if req.ExpectedRevision != nil && req.Mode == proto.WriteModeCreate {
		_ = c.drainContent(env.ID)
		return fmt.Errorf("conditional revision requires put mode")
	}
	share, rel := shareOf(req.Path), restOf(req.Path)
	logging.Infof("client: write %s", req.Path)

	// The sink pulls one frame at a time off the connection and hands the bytes
	// straight to the file, so no copy of the file is ever held.
	//
	// A failure to read the stream is recorded rather than returned from the
	// sink, so that the write itself is still attempted and can be undone. The
	// difference matters: a sink that returned the error would abandon a
	// partially written temporary file, and the caller that asked for the write
	// would never learn why.
	var streamErr error
	streamEnded := false
	sink := func(w io.Writer) error {
		for {
			// A control frame that is not a pushed update is the sender telling
			// this end that the content was cut short. It has to be recorded,
			// because the end marker that follows is identical to a complete
			// stream's: without this, a prefix of a file would be published as
			// the whole file.
			chunk, done, err := c.pc.RecvDataEvent(env.ID, func(e proto.Envelope) {
				if e.Err != "" && streamErr == nil {
					streamErr = fmt.Errorf("%w: %s", errContentTruncated, e.Err)
				}
			})
			if err != nil {
				streamErr = err
				return nil
			}
			if done {
				streamEnded = true
				return nil
			}
			// Re-armed per accepted chunk, not once for the whole transfer. The
			// loop's deadline was set before this request arrived, with
			// idleTimeout as its bound, so without this a transfer that takes
			// longer than that — a large file over a slow link, which is healthy
			// the whole time — would fail part-way through. What the deadline is
			// for is a peer that has stopped talking, so what it should measure is
			// the gap between two chunks, not the length of the transfer. The
			// server bounds a forwarded chunk the same way, for the same reason.
			if err := c.conn.SetReadDeadline(time.Now().Add(ackTimeout)); err != nil {
				streamErr = err
				return nil
			}
			if _, err := w.Write(chunk); err != nil {
				return err
			}
		}
	}
	// "The stream ended" and "the stream is all there" are different questions,
	// and this is the only place that can answer the second. It is asked before
	// the file is published, so a stream that stopped part-way leaves nothing at
	// the target name: a prefix of a file looks exactly like a whole one to
	// every later reader.
	ended := func() error {
		if streamErr != nil {
			return fmt.Errorf("the content ended early: %w", streamErr)
		}
		return nil
	}
	// The content is owed on every path out of this function, not only the paths
	// that want it. `replaceAtomically` and `CreateFrom` resolve the target path —
	// and, for a create, take the name — *before* the sink runs, so both can refuse
	// without having read a byte of the stream. Returning there would leave the data
	// frames queued in front of this handler's answer, and the next thing the read
	// loop sees is a data frame where it expects a control frame: the loop exits, and
	// the server withdraws every node this client published. A mistyped share name
	// would therefore cost a whole client its presence in the tree.
	//
	// One drain, here, for every failure that did not consume the stream, rather
	// than one on each early return where it is easy to forget. Consumption is
	// recorded by whether the operation is known to have read the stream at all.
	// An absent field is an older viewer, whose close meant "saved durably".
	// Only the explicit "relaxed" value is allowed to skip the barriers, so an
	// unknown future value is treated as durable rather than weaker.
	durable := req.Durability != proto.WriteDurabilityRelaxed
	if req.Operation != "" {
		if len(req.Operation) > 64 || req.ExpectedRevision == nil || req.ResultRevision == "" || (req.Mode != proto.WriteModeAppend && req.Mode != proto.WriteModePut && req.Mode != proto.WriteModePatch) {
			_ = c.drainContent(env.ID)
			return fmt.Errorf("invalid conditional operation")
		}
		if _, found := c.receipts.lookup(req.Operation); found {
			_ = c.drainContent(env.ID)
			return fmt.Errorf("duplicate commit, query receipt")
		}
		if req.Mode == proto.WriteModePut {
			sink = verifyBody(req.ResultRevision, sink)
		}
	}
	var outErr error
	switch req.Mode {
	case proto.WriteModeCreate:
		// A create takes the name before the content arrives, so a stream that
		// stops part-way leaves a file behind that this end has to remove. The
		// name was free when it was taken, which is the part that cannot be
		// undone.
		if err := c.fs.createFrom(share, rel, sink, ended, durable); err != nil {
			outErr = err

		} else {
			return nil
		}
	case proto.WriteModeAppend, proto.WriteModePatch:
		if (req.Mode == proto.WriteModePatch) != (req.Patch != nil) || (req.Patch != nil && req.Operation == "") {
			outErr = fmt.Errorf("invalid delta mode")
			break
		}
		if req.ExpectedRevision == nil || *req.ExpectedRevision == "" || req.ResultRevision == "" {
			outErr = fmt.Errorf("missing append revisions")
			break
		}
		outErr = c.fs.replaceStream(share, rel, sink, ended, durable, req.ExpectedRevision, req.ResultRevision, req.Patch, pending)
		if outErr == nil {
			return nil
		}
	case proto.WriteModePut, "":
		if err := c.fs.replaceStream(share, rel, sink, ended, durable, req.ExpectedRevision, "", nil, pending); err != nil {
			outErr = err
		} else {
			return nil
		}
	default:
		// An unknown mode is refused before the content is written: guessing
		// which of the two writes was meant could destroy a file.
		_ = c.drainContent(env.ID)
		return fmt.Errorf("write request has unknown mode %q", req.Mode)
	}

	// Only reached on a failure that may not have read the stream. Draining is
	// required only if the end marker has not already been consumed.
	//
	// A failure to drain is returned in place of the original error, because it
	// means the connection is out of step and that is the more serious of the
	// two — the caller is about to lose this client entirely.
	if !streamEnded {
		if err := c.drainContent(env.ID); err != nil {
			return fmt.Errorf("%w (and the content could not be drained: %v)", outErr, err)
		}
	}
	if req.Mode == proto.WriteModeCreate && os.IsExist(outErr) {
		return errtoken.With(errtoken.Exists, outErr)
	}
	return tokenForOSError(outErr)
}

// serveMkdir handles a directory creation.
func (c *fileService) serveMkdir(env proto.Envelope) error {
	var req proto.MkdirBody
	if err := json.Unmarshal(env.Body, &req); err != nil {
		_ = c.drainContent(env.ID)
		return fmt.Errorf("bad mkdir request: %v", err)
	}
	if req.Client != c.name {
		_ = c.drainContent(env.ID)
		return fmt.Errorf("mkdir request is addressed to %q, not %q", req.Client, c.name)
	}
	logging.Infof("client: mkdir %s", req.Path)
	reason := c.fs.Mkdir(shareOf(req.Path), restOf(req.Path))
	if err := c.drainContent(env.ID); err != nil {
		// Losing the connection while answering is the more serious failure:
		// the operation's own result cannot be reported on a dead connection.
		return err
	}
	return reason
}

// serveRemove handles a delete of one file or one empty directory.
func (c *fileService) serveRemove(env proto.Envelope) error {
	var req proto.RemoveBody
	if err := json.Unmarshal(env.Body, &req); err != nil {
		_ = c.drainContent(env.ID)
		return fmt.Errorf("bad remove request: %v", err)
	}
	if req.Client != c.name {
		_ = c.drainContent(env.ID)
		return fmt.Errorf("remove request is addressed to %q, not %q", req.Client, c.name)
	}
	logging.Infof("client: remove %s", req.Path)
	reason := c.fs.Remove(shareOf(req.Path), restOf(req.Path))
	if err := c.drainContent(env.ID); err != nil {
		return err
	}
	return reason
}

// serveRename handles a rename within this client's own tree.
//
// A rename that named two different clients never reaches here: the viewer
// refuses it, because by the time a path arrives here the client name has been
// stripped and the owner can no longer tell two clients' identical paths apart.
// Copying the file between machines was the alternative, and that would make a
// rename into a transfer with a window in the middle where both names exist.
func (c *fileService) serveRename(env proto.Envelope) error {
	var req proto.RenameBody
	if err := json.Unmarshal(env.Body, &req); err != nil {
		_ = c.drainContent(env.ID)
		return fmt.Errorf("bad rename request: %v", err)
	}
	if req.Client != c.name {
		_ = c.drainContent(env.ID)
		return fmt.Errorf("rename request is addressed to %q, not %q", req.Client, c.name)
	}
	// Both ends are in the same client, so they must be in the same share:
	// a share name is a directory, and no client has one directory that is
	// also another. Sending the rename to one share with a path from the other
	// would move the file to a name nobody asked for.
	oldShare, newShare := shareOf(req.OldPath), shareOf(req.NewPath)
	if oldShare != newShare {
		_ = c.drainContent(env.ID)
		return fmt.Errorf("rename spans shares %q and %q: a rename stays inside one share", oldShare, newShare)
	}
	logging.Infof("client: rename %s -> %s", req.OldPath, req.NewPath)
	reason := c.fs.renameConditional(oldShare, restOf(req.OldPath), restOf(req.NewPath), req.ExpectedSource, req.ExpectedTarget)
	if err := c.drainContent(env.ID); err != nil {
		return err
	}
	return reason
}

// isWriteRequest reports whether kind is one of the write requests the server
// forwards to the client that owns the path.
//
// It is a list of the request kinds, and it must stay separate from the kinds
// that answer them: a request and an answer are the same shape in both
// directions, so a classification that matched both would have the client answer
// its own answer.
// shareOf returns the share name in a client-relative path, which is its first
// component.
//
// The server routes a read by client name and hands the owner the path as the
// owner's own clients see it, so "Documents/sub/a.txt" is share "Documents" and
// the rest is the path inside that share. A path with no separator is all share.
func shareOf(path string) string {
	if i := strings.IndexAny(path, `/\`); i >= 0 {
		return path[:i]
	}
	return path
}

// restOf returns the path inside a share: everything after the share's name.
func restOf(path string) string {
	if i := strings.IndexAny(path, `/\`); i >= 0 {
		return path[i+1:]
	}
	return ""
}

func (c *fileService) probeBatch(probes []proto.AttributeProbe) (json.RawMessage, error) {
	replies := make([]proto.ProbeResult, len(probes))
	for i, p := range probes {
		n, err := c.fs.metadata(p.Path)
		switch {
		case err != nil:
			replies[i].Err = tokenForOSError(err).Error()
		case n.AttributeKey() == p.Key:
			replies[i].Unchanged = true
		default:
			replies[i].Node = &toNodeJSON([]node.Node{n})[0]
		}
	}
	return json.Marshal(replies)
}
