package vfs

import (
	"crypto/rand"
	"io"
	"log"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

type commitBackend interface {
	Commit(string, io.Reader, proto.CommitID, string, *proto.PatchRange) (proto.NodeJSON, bool, error)
	ConfirmCommit(string, proto.CommitID) error
}

func newCommitID(owner uint64, expected, result string, durable bool) proto.CommitID {
	return proto.CommitID{Operation: rand.Text(), Owner: owner, Expected: expected, Result: result, Durable: durable}
}

// Called under commitMu and the namespace read lock, outside FS.mu. Only a
// positive receipt for this exact snapshot resolves a missing acknowledgement.
func (m *FS) publishSnapshot(c commitBackend, h *openFile, path string, s *fileSnapshot, id proto.CommitID) (proto.NodeJSON, bool, error) {
	expected := id.Expected
	mode := proto.WriteModePut
	var body io.Reader = s.reader
	var patch *proto.PatchRange
	suffix, saved := s.appendSuffix(expected)
	if suffix != nil {
		mode, body = proto.WriteModeAppend, suffix
	} else if n, e := proto.RevisionSize(expected); e == nil && n == s.size && n >= 1024 && s.patch != nil && s.patch.Length <= n/2 && s.patch.Offset <= n-s.patch.Length {
		patch = s.patch
		mode = proto.WriteModePatch
		body = io.NewSectionReader(s.reader, patch.Offset, patch.Length)
	}
	ack, handled, err := c.Commit(path, body, id, mode, patch)
	if !handled && err == nil {
		_, err = s.reader.Seek(0, io.SeekStart)
		return ack, false, err
	}
	if err != nil {
		recovered, verifyErr := recoverCommit(c, path, id, s.size)
		if verifyErr != nil {
			// An Fsync failure can be followed by Flush and Release. Never resend
			// an operation that might already have been published.
			m.mu.Lock()
			h.conflict = true
			h.failedCommit = &id
			m.mu.Unlock()
			log.Printf("mount: unconfirmed save %s operation=%s: %v", path, id.Operation, verifyErr)
			return proto.NodeJSON{}, true, err
		}
		ack = recovered
		m.metrics.confirmed.Add(1)
	}
	if patch != nil {
		m.metrics.patchSaved.Add(uint64(s.size - patch.Length))
	}
	if suffix != nil {
		m.metrics.appendSaved.Add(uint64(saved))
	}
	return ack, true, nil
}

// A receipt alone has no file identity. Recover the attributes lost with the
// original reply, then verify the receipt against the owner's current bytes.
// This order also rejects a competing edit during the metadata request.
// Return the same acknowledgement as Commit so the replica, open descriptors
// and NFS file ID advance together, without reissuing a write.
func recoverCommit(c commitBackend, path string, id proto.CommitID, size int64) (proto.NodeJSON, error) {
	backend, ok := c.(metadataBackend)
	if !ok {
		return proto.NodeJSON{}, errStr("cannot recover write attributes")
	}
	n, err := backend.Metadata(path)
	if err != nil {
		return proto.NodeJSON{}, err
	}
	if n.Kind != node.KindFile || n.Size != size {
		return proto.NodeJSON{}, errStr("file changed before write confirmation")
	}
	if err := c.ConfirmCommit(path, id); err != nil {
		return proto.NodeJSON{}, err
	}
	return proto.NodeJSON{
		Path: n.Path, Kind: uint8(n.Kind), Size: n.Size, Mode: n.Mode, Mtime: n.Mtime,
		Nlink: n.Nlink, Ino: n.Ino, Dev: n.Dev, Ctime: n.Ctime,
		Uid: n.Uid, Gid: n.Gid, NoUnixOwner: n.NoUnixOwner,
	}, nil
}
