package mount

import (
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
