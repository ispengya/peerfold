package vfs

import (
	"crypto/rand"
	"io"
	"log"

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
		if verifyErr := c.ConfirmCommit(path, id); verifyErr != nil {
			// An Fsync failure can be followed by Flush and Release. Never resend
			// an operation that might already have been published.
			m.mu.Lock()
			h.conflict = true
			h.failedCommit = &id
			m.mu.Unlock()
			log.Printf("mount: unconfirmed save %s operation=%s: %v", path, id.Operation, verifyErr)
			return proto.NodeJSON{}, true, err
		}
		ack = proto.NodeJSON{}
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
