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
	r, err := v.openMetadata(path, node.Node{}, false)
	return r.Node, err
}

func (v *Viewer) openMetadata(path string, known node.Node, prefetch bool) (node.OpenResult, error) {
	var result node.OpenResult
	if err := v.require(proto.CapMetadataSnapshot); err != nil {
		return result, err
	}
	client, rest, err := splitWritePath("metadata", path)
	if err != nil {
		return result, err
	}
	err = v.stream(func() error {
		var key string
		if !prefetch && known.Path == "/"+path {
			key = known.AttributeKey()
		}
		body, _ := json.Marshal(proto.ReadBody{Client: client, Path: rest, MetadataOnly: true, WithSmallFile: prefetch, IfAttributes: key})
		kind, want := proto.KindRead, proto.KindReadOK
		if key != "" && v.pc.Supports(proto.CapProbe) {
			kind, want = proto.KindProbe, proto.KindProbeOK
		}
		id, err := v.send(kind, body)
		if err != nil {
			return err
		}
		head, err := v.recv(callTimeout)
		if err != nil {
			return err
		}
		if head.ID != id || head.Kind != want {
			return fmt.Errorf("invalid metadata response")
		}
		var data []byte
		if kind == proto.KindRead {
			data, err = v.readContentLimited(id, proto.MaxOpenBytes)
			if err != nil {
				return err
			}
			tail, err := v.recv(callTimeout)
			if err != nil {
				return err
			}
			if tail.ID != id || tail.Kind != want {
				return fmt.Errorf("invalid metadata closing response")
			}
			if head.Err == "" {
				head.Err = tail.Err
			}
		}
		if head.Err != "" {
			return businessError(head.Err)
		}
		if head.Revision == proto.AttributesUnchanged {
			if key == "" || len(data) != 0 || len(head.Body) != 0 {
				return fmt.Errorf("unexpected unchanged metadata for %q", path)
			}
			result.Node = known
			result.Node.Path = rest
			return nil
		}
		var n proto.NodeJSON
		if err := json.Unmarshal(head.Body, &n); err != nil {
			return err
		}
		if n.Path != rest || n.Kind > uint8(node.KindSymlink) || n.Size < 0 || (kind == proto.KindProbe && head.Revision != "") {
			return fmt.Errorf("invalid metadata for %q", path)
		}
		result.Node = nodeJSONToNodes([]proto.NodeJSON{n})[0]
		if len(data) != 0 {
			if !prefetch || result.Node.Kind != node.KindFile || n.Nlink != 1 || int64(len(data)) != n.Size || head.Revision != result.Node.ReadStamp() {
				return fmt.Errorf("invalid metadata content for %q", path)
			}
			result.Body = data
		}
		return nil
	})
	return result, err
}

func (v *Viewer) CreateFile(path string, exclusive bool) (node.Node, error) {
	if err := v.require(proto.CapConditionalWrite); err != nil {
		return node.Node{}, err
	}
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
	r, err := p.OpenMetadata(path, node.Node{}, false)
	return r.Node, err
}

// OpenMetadata uses the same admission limits for probes with and without data.
func (p *ConnPool) OpenMetadata(path string, known node.Node, prefetch bool) (node.OpenResult, error) {
	if !prefetch && known.Path == "/"+path && p.primary != nil && p.primary.pc != nil && p.primary.pc.Supports(proto.CapBatchProbe) {
		return p.queueProbe(path, known)
	}
	return p.singleMetadata(path, known, prefetch)
}
func (p *ConnPool) singleMetadata(path string, known node.Node, prefetch bool) (node.OpenResult, error) {
	select {
	case p.metadataSlots <- struct{}{}:
		defer func() { <-p.metadataSlots }()
	case <-p.done:
		return node.OpenResult{}, ErrPoolClosed
	case <-time.After(500 * time.Millisecond):
		return node.OpenResult{}, fmt.Errorf("viewer: metadata requests busy")
	}
	v, err := p.acquire()
	if err != nil {
		return node.OpenResult{}, err
	}
	n, err := v.openMetadata(path, known, prefetch)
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

// AppendConditional returns handled=false only when a peer explicitly lacks
// the mode. Timeouts, conflicts and uncertain acknowledgements must never
// cause a second publication.
func (p *ConnPool) AppendConditional(path string, r io.Reader, durable bool, expected, result string, owner uint64) (proto.NodeJSON, bool, error) {
	var ack proto.NodeJSON
	v, err := p.acquire()
	if err != nil {
		return ack, true, err
	}
	defer func() { p.release(v, err) }()
	if !v.pc.Supports(proto.CapAppend) || !v.pc.Supports(proto.CapConditionalWrite) {
		return ack, false, nil
	}
	durability := proto.WriteDurabilityRelaxed
	if durable {
		durability = proto.WriteDurabilityDurable
	}
	err = v.stream(func() error {
		return v.sendPut(path, r, proto.WriteModeAppend, durability, &expected, &ack, owner, result)
	})
	if remote, ok := err.(*remoteError); ok && remote.message == "write to "+path+": "+proto.AppendUnavailable {
		return ack, false, nil
	}
	return ack, true, err
}
