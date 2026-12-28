package client

import (
	"encoding/binary"
	"errors"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/windows"
)

// A directory handle per descendant pins ancestors against rename on
// Windows. Watch each share recursively instead. No registration can
// block the consumer waiting for an event from that same consumer.
type watchSource struct {
	Events chan fsnotify.Event
	Errors chan error
	done   chan struct{}
	once   sync.Once
	wg     sync.WaitGroup
	stop   windows.Handle
	roots  []string
}

func newWatchSource() (*watchSource, error) {
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	return &watchSource{Events: make(chan fsnotify.Event, 512), Errors: make(chan error, 1), done: make(chan struct{}), stop: stop}, nil
}

func (s *watchSource) WatchList() []string { return append([]string(nil), s.roots...) }
func (s *watchSource) Close() error {
	var err error
	s.once.Do(func() {
		close(s.done)
		if err = windows.SetEvent(s.stop); err != nil {
			return
		}
		s.wg.Wait()
		err = windows.CloseHandle(s.stop)
	})
	return err
}

// Add is only called before the event consumer starts. Arm the first
// read synchronously so the initial snapshot cannot leave a blind spot.
func (s *watchSource) Add(root string) error {
	name, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return err
	}
	dir, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(dir)
		return err
	}
	ov := &windows.Overlapped{HEvent: event}
	buf := make([]byte, 64<<10)
	arm := func() error {
		const filter = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME | windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE | windows.FILE_NOTIFY_CHANGE_ATTRIBUTES
		err := windows.ReadDirectoryChanges(dir, &buf[0], uint32(len(buf)), true, filter, nil, ov, 0)
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			return nil
		}
		return err
	}
	if err = arm(); err != nil {
		windows.CloseHandle(event)
		windows.CloseHandle(dir)
		return err
	}
	s.roots = append(s.roots, root)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer windows.CloseHandle(dir)
		defer windows.CloseHandle(event)
		for {
			var n uint32
			which, err := windows.WaitForMultipleObjects([]windows.Handle{s.stop, event}, false, windows.INFINITE)
			if err != nil || which == windows.WAIT_OBJECT_0 {
				// Drain cancellation before releasing the kernel's buffer and OVERLAPPED.
				windows.CancelIoEx(dir, ov)
				windows.GetOverlappedResult(dir, ov, &n, true)
				if err != nil {
					s.report(err)
				}
				return
			}
			err = windows.GetOverlappedResult(dir, ov, &n, true)
			if err == nil {
				err = s.dispatch(root, buf[:n])
			}
			if err != nil {
				s.report(err)
			}
			for {
				select {
				case <-s.done:
					return
				default:
				}
				err = arm()
				if err == nil {
					break
				}
				s.report(err)
				select {
				case <-s.done:
					return
				case <-time.After(time.Second):
				}
			}
		}
	}()
	return nil
}

func (s *watchSource) report(err error) {
	// A queued error already schedules a full snapshot reconciliation.
	select {
	case s.Errors <- err:
	default:
	}
}

func (s *watchSource) dispatch(root string, b []byte) error {
	for {
		if len(b) < 12 {
			return fsnotify.ErrEventOverflow
		}
		next := int(binary.LittleEndian.Uint32(b))
		action := binary.LittleEndian.Uint32(b[4:])
		size := int(binary.LittleEndian.Uint32(b[8:]))
		if size <= 0 || size%2 != 0 || size > len(b)-12 {
			return fsnotify.ErrEventOverflow
		}
		chars := make([]uint16, size/2)
		for i := range chars {
			chars[i] = binary.LittleEndian.Uint16(b[12+2*i:])
		}
		ev := fsnotify.Event{Name: filepath.Join(root, string(utf16.Decode(chars)))}
		switch action {
		case windows.FILE_ACTION_ADDED, windows.FILE_ACTION_RENAMED_NEW_NAME:
			ev.Op = fsnotify.Create
		case windows.FILE_ACTION_REMOVED:
			ev.Op = fsnotify.Remove
		case windows.FILE_ACTION_RENAMED_OLD_NAME:
			ev.Op = fsnotify.Rename
		case windows.FILE_ACTION_MODIFIED:
			ev.Op = fsnotify.Write
		default:
			return fsnotify.ErrEventOverflow
		}
		select {
		case s.Events <- ev:
		case <-s.done:
			return nil
		}
		if next == 0 {
			return nil
		}
		if next < 12+size || next > len(b) {
			return fsnotify.ErrEventOverflow
		}
		b = b[next:]
	}
}
