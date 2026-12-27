package viewer

import (
	"encoding/json"
	"github.com/ispengya/peerfold/internal/proto"
)

func (v *Viewer) Symlink(target, path string) error {
	if err := v.require(proto.CapSymlink); err != nil {
		return err
	}
	client, rest, err := splitWritePath("symlink", path)
	if err != nil {
		return err
	}
	body, err := json.Marshal(proto.SymlinkBody{Client: client, Path: rest, Target: target})
	if err != nil {
		return err
	}
	return v.stream(func() error { return v.writeRequest(proto.KindSymlink, body, "symlink "+path) })
}

func (v *Viewer) Readlink(path string) (string, error) {
	if err := v.require(proto.CapSymlink); err != nil {
		return "", err
	}
	var body []byte
	err := v.stream(func() error {
		var err error
		body, err = v.readRequestKind(path, 0, 16384, false, true, nil)
		return err
	})
	return string(body), err
}

func (p *ConnPool) Symlink(target, path string) error {
	v, err := p.acquire()
	if err != nil {
		return err
	}
	err = v.Symlink(target, path)
	p.release(v, err)
	return err
}
func (p *ConnPool) Readlink(path string) (string, error) {
	v, err := p.acquire()
	if err != nil {
		return "", err
	}
	target, err := v.Readlink(path)
	p.release(v, err)
	return target, err
}
