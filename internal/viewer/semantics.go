package viewer

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

func (v *Viewer) require(capability string) error {
	if !v.pc.Supports(capability) {
		return businessError("eopnotsupp: server does not support " + capability)
	}
	return nil
}

func (v *Viewer) Revision(path string) (string, error) {
	if err := v.require(proto.CapConditionalWrite); err != nil {
		return "", err
	}
	var revision string
	err := v.stream(func() error {
		_, err := v.readRequest(path, 0, 0, true, &revision)
		return err
	})
	if err == nil {
		_, err = proto.RevisionSize(revision)
	}
	return revision, err
}

func (v *Viewer) RenameConditional(oldPath, newPath string, source, target *string) error {
	if err := v.require(proto.CapConditionalWrite); err != nil {
		return err
	}
	return v.renameExpected(oldPath, newPath, source, target)
}
func (p *ConnPool) RenameConditional(oldPath, newPath string, source, target *string) error {
	v, err := p.acquire()
	if err != nil {
		return err
	}
	err = v.RenameConditional(oldPath, newPath, source, target)
	p.release(v, err)
	return err
}

func (v *Viewer) PutConditional(path string, r io.Reader, durable bool, expected string) error {
	if err := v.require(proto.CapConditionalWrite); err != nil {
		return err
	}
	durability := proto.WriteDurabilityRelaxed
	if durable {
		durability = proto.WriteDurabilityDurable
	}
	return v.stream(func() error { return v.putBodyExpected(path, r, proto.WriteModePut, durability, &expected) })
}
func (v *Viewer) PutConditionalResult(path string, r io.Reader, durable bool, expected string, owner uint64) (proto.NodeJSON, error) {
	if err := v.require(proto.CapConditionalWrite); err != nil {
		return proto.NodeJSON{}, err
	}
	var result proto.NodeJSON
	durability := proto.WriteDurabilityRelaxed
	if durable {
		durability = proto.WriteDurabilityDurable
	}
	err := v.stream(func() error {
		return v.putBodyResult(path, r, proto.WriteModePut, durability, &expected, &result, owner)
	})
	return result, err
}
func (p *ConnPool) PutConditionalResult(path string, r io.Reader, durable bool, expected string, owner uint64) (proto.NodeJSON, error) {
	v, err := p.acquire()
	if err != nil {
		return proto.NodeJSON{}, err
	}
	result, err := v.PutConditionalResult(path, r, durable, expected, owner)
	p.release(v, err)
	return result, err
}

func (v *Viewer) Chtimes(path string, atime, mtime proto.FileTime) error {
	return v.setTimes(path, atime, mtime, "")
}
func (v *Viewer) ExtraTime(path, which string, value proto.FileTime) error {
	if err := v.require(proto.CapExtraTime); err != nil {
		return err
	}
	return v.setTimes(path, proto.FileTime{Mode: "omit"}, value, which)
}
func (v *Viewer) setTimes(path string, atime, mtime proto.FileTime, extra string) error {
	if err := v.require(proto.CapChtimes); err != nil {
		return err
	}
	client, rest, err := splitWritePath("chtimes", path)
	if err != nil {
		return err
	}
	body, err := json.Marshal(proto.ChtimesBody{Client: client, Path: rest, Atime: atime, Mtime: mtime, Extra: extra})
	if err != nil {
		return err
	}
	return v.stream(func() error { return v.writeRequest(proto.KindChtimes, body, "chtimes "+path) })
}

func (p *ConnPool) Revision(path string) (string, error) {
	v, err := p.acquire()
	if err != nil {
		return "", err
	}
	revision, err := v.Revision(path)
	p.release(v, err)
	return revision, err
}
func (p *ConnPool) PutConditional(path string, r io.Reader, durable bool, expected string) error {
	v, err := p.acquire()
	if err != nil {
		return err
	}
	err = v.PutConditional(path, r, durable, expected)
	p.release(v, err)
	return err
}
func (p *ConnPool) Chtimes(path string, atime, mtime proto.FileTime) error {
	v, err := p.acquire()
	if err != nil {
		return err
	}
	err = v.Chtimes(path, atime, mtime)
	p.release(v, err)
	return err
}

func (p *ConnPool) ExtraTime(path, which string, value proto.FileTime) error {
	v, err := p.acquire()
	if err != nil {
		return err
	}
	err = v.ExtraTime(path, which, value)
	p.release(v, err)
	return err
}

// Metadata returns the owner's current attributes, using the same bounded read
// protocol as content without requesting file bytes.
func (v *Viewer) Metadata(path string) (node.Node, error) {
	var result node.Node
	if err := v.require(proto.CapMetadataSnapshot); err != nil {
		return result, err
	}
	client, rest, err := splitWritePath("metadata", path)
	if err != nil {
		return result, err
	}
	err = v.stream(func() error {
		body, _ := json.Marshal(proto.ReadBody{Client: client, Path: rest, MetadataOnly: true, N: 0})
		id, err := v.send(proto.KindRead, body)
		if err != nil {
			return err
		}
		head, err := v.recv(callTimeout)
		if err != nil {
			return err
		}
		if head.ID != id || head.Kind != proto.KindReadOK {
			return fmt.Errorf("invalid metadata response")
		}
		if _, err := v.readContent(id); err != nil {
			return err
		}
		tail, err := v.recv(callTimeout)
		if err != nil {
			return err
		}
		if tail.ID != id || tail.Kind != proto.KindReadOK {
			return fmt.Errorf("invalid metadata closing response")
		}
		if head.Err != "" {
			return businessError(head.Err)
		}
		if tail.Err != "" {
			return businessError(tail.Err)
		}
		var n proto.NodeJSON
		if err := json.Unmarshal(head.Body, &n); err != nil {
			return err
		}
		result = nodeJSONToNodes([]proto.NodeJSON{n})[0]
		return nil
	})
	return result, err
}

func (v *Viewer) CreateFile(path string, exclusive bool) (node.Node, error) {
	var result proto.NodeJSON
	err := v.stream(func() error {
		return v.putBodyResult(path, strings.NewReader(""), proto.WriteModeCreate, proto.WriteDurabilityRelaxed, nil, &result, 0)
	})
	if err != nil {
		if exclusive || !strings.Contains(err.Error(), "eexist:") {
			return node.Node{}, err
		}
		return v.Metadata(path)
	}
	return nodeJSONToNodes([]proto.NodeJSON{result})[0], nil
}

func (v *Viewer) Chmod(path string, mode uint32) error {
	if err := v.require(proto.CapMetadataSnapshot); err != nil {
		return err
	}
	client, rest, err := splitWritePath("chmod", path)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(proto.ChmodBody{Client: client, Path: rest, Mode: mode})
	return v.stream(func() error { return v.writeRequest(proto.KindChmod, body, "chmod "+path) })
}

func (p *ConnPool) Metadata(path string) (node.Node, error) {
	select {
	case p.metadataSlots <- struct{}{}:
		defer func() { <-p.metadataSlots }()
	case <-p.done:
		return node.Node{}, ErrPoolClosed
	case <-time.After(500 * time.Millisecond):
		return node.Node{}, fmt.Errorf("viewer: metadata requests busy")
	}
	v, err := p.acquire()
	if err != nil {
		return node.Node{}, err
	}
	n, err := v.Metadata(path)
	p.release(v, err)
	return n, err
}
func (p *ConnPool) CreateFile(path string, exclusive bool) (node.Node, error) {
	v, err := p.acquire()
	if err != nil {
		return node.Node{}, err
	}
	n, err := v.CreateFile(path, exclusive)
	p.release(v, err)
	return n, err
}
func (p *ConnPool) Chmod(path string, mode uint32) error {
	v, err := p.acquire()
	if err != nil {
		return err
	}
	err = v.Chmod(path, mode)
	p.release(v, err)
	return err
}
