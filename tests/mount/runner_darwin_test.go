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

func TestMacUsesFSKitWithoutKernelFallback(t *testing.T) {
	args := mountArgs(DefaultOptions())
	if !slices.Contains(args, "backend=fskit") || !slices.Contains(args, "noalerts") {
		t.Fatalf("FSKit backend and application-owned error handling required: %v", args)
	}
	if slices.Contains(args, "backend=kernel") {
		t.Fatal("unexpected kernel fallback")
	}
}
