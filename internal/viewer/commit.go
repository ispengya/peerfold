package viewer

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/ispengya/peerfold/internal/proto"
)

// Commit sends one conditional publication. Only explicit capability refusal
// before publication permits fallback. A lost response needs a receipt query.
func (p *ConnPool) Commit(path string, r io.Reader, id proto.CommitID, mode string, patch *proto.PatchRange) (proto.NodeJSON, bool, error) {
	var ack proto.NodeJSON
	client, rest, err := splitWritePath("commit", path)
	if err != nil {
		return ack, true, err
	}
	v, err := p.acquire()
	if err != nil {
		return ack, true, err
	}
	defer func() { p.release(v, err) }()
	if !v.pc.Supports(proto.CapCommit) || !v.pc.Supports(proto.CapConditionalWrite) {
		return ack, false, nil
	}
	durability := proto.WriteDurabilityRelaxed
	if id.Durable {
		durability = proto.WriteDurabilityDurable
	}
	req := proto.WriteBody{Operation: id.Operation, ExpectedRevision: &id.Expected, ResultRevision: id.Result, ExpectedOwner: id.Owner, Client: client, Path: rest, Mode: mode, Patch: patch, Durability: durability}
	err = v.stream(func() error { return v.sendWriteBody(path, r, req, &ack) })
	if remote, ok := err.(*remoteError); ok && remote.message == "write to "+path+": "+proto.CommitUnavailable {
		return ack, false, nil
	}
	return ack, true, err
}

func (p *ConnPool) ConfirmCommit(path string, expected proto.CommitID) error {
	client, rest, err := splitWritePath("receipt", path)
	if err != nil {
		return err
	}
	v, err := p.acquire()
	if err != nil {
		return err
	}
	defer func() { p.release(v, err) }()
	err = v.stream(func() error {
		if err := v.require(proto.CapCommit); err != nil {
			return err
		}
		body, _ := json.Marshal(proto.ReadBody{Client: client, Path: rest, MetadataOnly: true, Receipt: &expected})
		id, err := v.send(proto.KindRead, body)
		if err != nil {
			return err
		}
		head, err := v.recv(callTimeout)
		if err != nil {
			return err
		}
		if head.ID != id || head.Kind != proto.KindReadOK {
			return fmt.Errorf("unexpected receipt reply")
		}
		if _, err := v.readContentLimited(id, 0); err != nil {
			return err
		}
		tail, err := v.recv(callTimeout)
		if err != nil {
			return err
		}
		if tail.ID != id || tail.Kind != head.Kind || tail.Err != "" {
			return fmt.Errorf("incomplete receipt reply")
		}
		if head.Err != "" {
			return businessError(head.Err)
		}
		var got proto.CommitID
		if json.Unmarshal(head.Body, &got) != nil || got != expected {
			return fmt.Errorf("mismatched commit receipt")
		}
		return nil
	})
	return err
}
