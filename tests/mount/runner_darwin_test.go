package mount

import (
	"slices"
	"testing"
)

func TestMacVolumeName(t *testing.T) {
	if args := mountArgs(Options{}); !slices.Contains(args, "volname=Peerfold Drive") {
		t.Fatalf("missing macFUSE volume name in %v", args)
	}
}
