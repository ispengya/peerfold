//go:build windows

package service

import (
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestRegistryHelpersRoundTrip(t *testing.T) {
	// An isolated key exercises the real API without changing login startup.
	path := fmt.Sprintf(`Software\Peerfold-test-autostart-%d-%d`, os.Getpid(), time.Now().UnixNano())
	t.Cleanup(func() { _ = registry.DeleteKey(registry.CURRENT_USER, path) })
	if err := deleteRegistry(path, "missing"); err != nil {
		t.Fatal(err)
	}
	const name = "peerfold-test"
	const value = `"C:\Users\测试 用户\Peerfold\peerfold.exe" resume`
	if err := writeRegistry(path, name, value); err != nil {
		t.Fatal(err)
	}
	got, err := readRegistry(path, name)
	if err != nil || got != value {
		t.Fatalf("readRegistry = %q, %v; want %q", got, err, value)
	}
	if err := deleteRegistry(path, name); err != nil {
		t.Fatal(err)
	}
	if _, err := readRegistry(path, name); err == nil {
		t.Fatal("deleted registry value still readable")
	}
	if err := deleteRegistry(path, name); err != nil {
		t.Fatal(err)
	}
}
