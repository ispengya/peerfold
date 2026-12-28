package mount

import (
	"fmt"
	"sync"

	"github.com/winfsp/cgofuse/fuse"
)

// WinFsp delivers FUSE Flush/Release from Close, asynchronously with
// respect to the application's CloseHandle. A subsequent name lookup
// can otherwise observe the pre-publication size and cache a false EOF.
type windowsHost struct {
	*cgofuseHost
	closing sync.Map // path => *closeResult
}

type closeResult struct {
	done chan struct{}
	code int
}

func platformHost(h *cgofuseHost) *windowsHost { return &windowsHost{cgofuseHost: h} }

func (h *windowsHost) Flush(path string, fh uint64) int {
	current := &closeResult{done: make(chan struct{})}
	for {
		prev, loaded := h.closing.LoadOrStore(path, current)
		if !loaded {
			break
		}
		<-prev.(*closeResult).done
	}
	defer close(current.done)
	defer h.closing.CompareAndDelete(path, current)
	current.code = h.cgofuseHost.Flush(path, fh)
	return current.code
}

func (h *windowsHost) Getattr(path string, st *fuse.Stat_t, fh uint64) int {
	if fh == noHandle {
		if entry, ok := h.closing.Load(path); ok {
			pending := entry.(*closeResult)
			<-pending.done
			if pending.code != 0 {
				return pending.code
			}
		}
	}
	return h.cgofuseHost.Getattr(path, st, fh)
}

// WinFsp translates FILE_ATTRIBUTE_READONLY into its extended stat flag,
// independently of the access mask synthesized from Mode.
const (
	winReadOnly = 0x1000
	winArchive  = 0x0800 // WinFsp includes this on all new files.
)

func platformStatFlags(in *Stat, out *fuse.Stat_t) {
	if in.Mode&modeTypeMask == modeRegular && in.OwnerMode != 0 && in.OwnerMode&0200 == 0 {
		out.Flags |= winReadOnly
	}
}

func (h *windowsHost) Chflags(path string, flags uint32) (result int) {
	defer func() { h.trace("Chflags", path, fmt.Sprintf("flags=%#x status=%d", flags, result)) }()
	if flags & ^uint32(winReadOnly|winArchive) != 0 {
		// WinFsp ignores ENOSYS for optional creation attributes, but
		// propagates it for explicit SetBasicInfo requests.
		return -fuse.ENOSYS
	}
	var st Stat
	if code := h.m.Getattr(path, &st, noHandle); code != 0 {
		return code
	}
	if st.Mode&modeTypeMask != modeRegular {
		if flags&winReadOnly != 0 {
			return -EOPNOTSUPP
		}
		return 0
	}
	mode := st.OwnerMode
	if mode == 0 {
		return -EOPNOTSUPP
	}
	if flags&winReadOnly != 0 {
		mode &^= 0200
	} else {
		mode |= 0200
	}
	if mode == st.OwnerMode {
		if flags&winArchive != 0 {
			return -fuse.ENOSYS
		}
		return 0
	}
	return h.m.Chmod(path, mode, noHandle)
}
