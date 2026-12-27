package viewer

import (
	"encoding/json"
	"io"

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
func (v *Viewer) PutConditionalResult(path string, r io.Reader, durable bool, expected string) (proto.NodeJSON, error) {
	if err := v.require(proto.CapConditionalWrite); err != nil {
		return proto.NodeJSON{}, err
	}
	var result proto.NodeJSON
	durability := proto.WriteDurabilityRelaxed
	if durable {
		durability = proto.WriteDurabilityDurable
	}
	err := v.stream(func() error { return v.putBodyResult(path, r, proto.WriteModePut, durability, &expected, &result) })
	return result, err
}
func (p *ConnPool) PutConditionalResult(path string, r io.Reader, durable bool, expected string) (proto.NodeJSON, error) {
	v, err := p.acquire()
	if err != nil {
		return proto.NodeJSON{}, err
	}
	result, err := v.PutConditionalResult(path, r, durable, expected)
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
