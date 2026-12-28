//go:build !darwin

package mount

import (
	"strings"
	"testing"
	"time"
)

// The timeouts are the bound on how wrong the tree can be if the whole
// notification path fails silently, so they have to be passed rather than
// defaulted to the library's.
func TestMountArgsCarryTheTimeouts(t *testing.T) {
	opts := DefaultOptions()
	opts.AttrTimeout = 1500 * time.Millisecond
	opts.EntryTimeout = 2500 * time.Millisecond

	args := mountArgs(opts)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "attr_timeout=1.5") {
		t.Errorf("args %v do not set attr_timeout", args)
	}
	if !strings.Contains(joined, "entry_timeout=2.5") {
		t.Errorf("args %v do not set entry_timeout", args)
	}
	// zero, not a positive number: a cached negative lookup would hide a file
	// that another client has just created.
	if !strings.Contains(joined, "negative_timeout=0") {
		t.Errorf("args %v do not set negative_timeout=0", args)
	}
}

// TestMountArgsAlwaysCarryNegativeTimeout guards the one value that is a
// constant rather than an option. It is the difference between a peer's new file
// appearing immediately and it being invisible for as long as the entry timeout.
func TestMountArgsAlwaysCarryNegativeTimeout(t *testing.T) {
	for _, opts := range []Options{DefaultOptions(), {}, {AttrTimeout: 1}} {
		joined := strings.Join(mountArgs(opts), " ")
		if !strings.Contains(joined, "negative_timeout=0") {
			t.Errorf("args %v do not set negative_timeout=0", mountArgs(opts))
		}
	}
}
