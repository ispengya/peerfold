// Package logging is the always-on diagnostic log the server and client write
// to, so a run can be reconstructed afterwards without a debug flag.
//
// Infof, Debugf and Errorf write through the standard log package, whose output
// the command layer points at the component's own log file. The level is a
// prefix on the line rather than a filter: the log is always on, and the level
// says what kind of event the line records.
package logging

import (
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/ispengya/peerfold/internal/paths"
)

// Open returns an append-mode component log under the shared data directory.
// The caller closes the file on exit.
//
// relPath names a legacy component and file, such as "peerfold-server/log.txt".
// Its component is resolved through the common layout next to its config.
func Open(relPath string) (*os.File, error) {
	dir, name := filepath.Split(filepath.Clean(relPath))
	component := strings.TrimPrefix(filepath.Clean(dir), "peerfold-")
	root, err := paths.UserComponentDir(component)
	if err != nil {
		return nil, err
	}
	full := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(full, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	// An existing file may have been created 0644 by an earlier version.
	_ = f.Chmod(0o600)
	return f, nil
}

// Infof records a normal operation: a request served, a change applied, a peer
// arriving or leaving.
func Infof(format string, args ...any) {
	log.Printf("[info] "+format, args...)
}

// Debugf records detail that helps trace a request through the layers, such as a
// byte range or an internal state transition.
func Debugf(format string, args ...any) {
	log.Printf("[debug] "+format, args...)
}

// Errorf records a failure worth knowing about.
func Errorf(format string, args ...any) {
	log.Printf("[error] "+format, args...)
}
