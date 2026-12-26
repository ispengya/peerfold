package installer

import (
	"errors"
	"path/filepath"
)

type fakeSystem struct {
	processes    []string
	pathError    bool
	pathApplied  bool
	startups     []Startup
	registerPath bool
	removedPath  bool
}

func (f *fakeSystem) Processes([]string) ([]string, error)            { return f.processes, nil }
func (f *fakeSystem) Startups(Layout, []Component) ([]Startup, error) { return f.startups, nil }
func (f *fakeSystem) RemoveStartup(Startup) error                     { return nil }
func (f *fakeSystem) PathRegistration(l Layout, id string) (PathEdit, error) {
	if !f.registerPath {
		return PathEdit{}, nil
	}
	p := PathEdit{Kind: "profile", Target: filepath.Join(l.Home, ".profile"), Entry: filepath.Dir(l.Bin), Added: true}
	p.Block = pathBlock(p.Entry, id, false)
	return p, nil
}
func (f *fakeSystem) ApplyPath(p PathEdit, add bool) error {
	if f.pathError {
		return errors.New("PATH unavailable")
	}
	f.pathApplied = true
	if !add && p.Added {
		f.removedPath = true
	}
	return nil
}
