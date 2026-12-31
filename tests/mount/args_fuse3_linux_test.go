//go:build linux && fuse3

package mount

import (
	"slices"
	"testing"
)

func TestFUSE3MountArgs(t *testing.T) {
	if args := mountArgs(DefaultOptions()); slices.Contains(args, "use_ino") {
		t.Fatalf("libfuse3 rejects use_ino: %v", args)
	}
}
