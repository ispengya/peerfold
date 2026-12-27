package client

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
)

func fileTime(t proto.FileTime, now time.Time) (time.Time, error) {
	switch t.Mode {
	case "omit":
		return time.Time{}, nil
	case "now":
		return now, nil
	case "":
		if t.Nsec < 0 || t.Nsec >= 1e9 {
			return time.Time{}, fmt.Errorf("invalid timestamp nanoseconds")
		}
		value := time.Unix(t.Sec, t.Nsec)
		if value.IsZero() {
			return time.Time{}, fmt.Errorf("explicit zero Go time is not representable")
		}
		return value, nil
	default:
		return time.Time{}, fmt.Errorf("invalid timestamp mode %q", t.Mode)
	}
}

func (f *FS) Chtimes(share, rel string, atime, mtime proto.FileTime) error {
	return f.setTimes(share, rel, atime, mtime, "")
}
func (f *FS) setTimes(share, rel string, atime, mtime proto.FileTime, extra string) error {
	now := time.Now()
	a, err := fileTime(atime, now)
	if err != nil {
		return err
	}
	m, err := fileTime(mtime, now)
	if err != nil {
		return err
	}
	root, name, err := f.rootedPath(share, rel, extra == "")
	if err != nil {
		return err
	}
	if extra != "" {
		root, name, err = f.parentRoot(share, rel)
		if err != nil {
			return err
		}
		defer root.Close()
	}
	f.publishMu.Lock()
	defer f.publishMu.Unlock()
	var file *os.File
	if extra != "" {
		file, err = openExtraFile(root, name)
	} else {
		file, err = root.OpenFile(name, readOpenFlags(), 0)
	}
	if err != nil {
		return tokenForOSError(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.IsDir() && !(extra != "" && info.Mode()&os.ModeSymlink != 0) {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing timestamps on non-regular file")
		}
		if err := checkSingleLink(file, info); err != nil {
			return err
		}
	}
	if extra != "" {
		if mtime.Mode == "omit" {
			return nil
		}
		return setExtraTime(file, extra, m)
	}
	return tokenForOSError(root.Chtimes(name, a, m))
}

func (c *fileService) serveChtimes(env proto.Envelope) error {
	// Metadata requests have an empty request stream; always consume it.
	if err := c.drainContent(env.ID); err != nil {
		return err
	}
	var req proto.ChtimesBody
	if err := json.Unmarshal(env.Body, &req); err != nil {
		return err
	}
	if req.Client != c.name {
		return fmt.Errorf("timestamp request addressed to another owner")
	}
	return c.fs.setTimes(shareOf(req.Path), restOf(req.Path), req.Atime, req.Mtime, req.Extra)
}
