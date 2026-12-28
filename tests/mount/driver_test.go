//go:build !darwin

package mount

import (
	"strings"
	"testing"
)

func TestDriverProbe(t *testing.T) {
	// Release builds exercise both paths: a machine with headers only, and
	// one with a loadable runtime but no permission to mount.
	if err := probeDriver(); err != nil {
		if !strings.HasPrefix(err.Error(), "cgofuse: cannot find") {
			t.Fatalf("unexpected error probing the FUSE runtime: %v", err)
		}
		if err := CheckDriver(); err == nil || !strings.Contains(err.Error(), driverHint()) {
			t.Fatalf("missing installation instructions: %v", err)
		}
	}
}
