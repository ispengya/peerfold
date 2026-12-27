package viewer

import (
	"encoding/json"
	"fmt"

	"github.com/ispengya/peerfold/internal/proto"
)

func (v *Viewer) Link(oldPath, newPath string) error {
	if err := v.require(proto.CapHardlink); err != nil {
		return err
	}
	client, old, err := splitWritePath("link", oldPath)
	if err != nil {
		return err
	}
	other, new, err := splitWritePath("link", newPath)
	if err != nil {
		return err
	}
	if client != other {
		return fmt.Errorf("%w: hard link across owners", ErrCrossClient)
	}
	body, err := json.Marshal(proto.RenameBody{Client: client, OldPath: old, NewPath: new})
	if err != nil {
		return err
	}
	return v.stream(func() error { return v.writeRequest(proto.KindLink, body, "link "+newPath) })
}
func (p *ConnPool) Link(oldPath, newPath string) error {
	v, err := p.acquire()
	if err != nil {
		return err
	}
	err = v.Link(oldPath, newPath)
	p.release(v, err)
	return err
}
