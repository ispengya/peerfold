package installer

import (
	"context"
	"errors"
	"fmt"
	"io"
)

const Schema = 1

type Error struct {
	Code int
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }
func failure(code int, format string, args ...any) error {
	return &Error{code, fmt.Errorf(format, args...)}
}
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return 1
}

type Options struct {
	Component string
	Purge     bool
}

type Change struct{ Action, Path, Detail string }
type Plan struct {
	Action     string
	Changes    []Change
	Notes      []string
	Components []Component
	manifest   *Manifest
	options    Options
}
type File struct {
	Path   string `json:"path"`
	Digest string `json:"sha256"`
}
type PathEdit struct {
	Kind   string `json:"kind,omitempty"`
	Target string `json:"target,omitempty"`
	Entry  string `json:"entry,omitempty"`
	Block  string `json:"block,omitempty"`
	Added  bool   `json:"added,omitempty"`
}
type Manifest struct {
	Schema  int      `json:"schema"`
	ID      string   `json:"id"`
	GOOS    string   `json:"os"`
	GOARCH  string   `json:"arch"`
	Version string   `json:"version"`
	Build   string   `json:"build"`
	Files   []File   `json:"files"`
	Path    PathEdit `json:"path_registration"`
}
type Component struct {
	Name, Dir   string
	Files, Logs []string
}
type Startup struct{ Name, Path, Value string }

type system interface {
	Processes([]string) ([]string, error)
	Startups(Layout, []Component) ([]Startup, error)
	RemoveStartup(Startup) error
	PathRegistration(Layout, string) (PathEdit, error)
	ApplyPath(PathEdit, bool) error
}
type builder func(context.Context, string, string, string, io.Writer) error
type Engine struct {
	Precompiled          bool
	Layout               Layout
	Source, GOOS, GOARCH string
	system               system
	build                builder
	verify               func(context.Context, string) (string, error)
}

func (e *Engine) defaults() {
	if e.system == nil {
		e.system = nativeSystem{}
	}
	if e.build == nil {
		e.build = e.buildPrograms
	}
	if e.verify == nil {
		e.verify = verifyProgram
	}
}
