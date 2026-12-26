package installer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ispengya/peerfold/internal/launchagent"
)

func TestLaunchAgentOwnershipAndRemoval(t *testing.T) {
	home := t.TempDir()
	l, err := UserLayout(home, "", "", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "Library", "LaunchAgents", "com.peerfold.server.plist")
	if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	components := []Component{{Name: "server"}}
	original := launchagent.Plist(l.Bin, "server", "server --daemon")
	write(original)
	entries, err := platformStartups(l, components)
	if err != nil || len(entries) != 1 || entries[0].Path != path {
		t.Fatalf("%v: %v", entries, err)
	}
	write(original + "<!-- user edit -->")
	if err := platformRemoveStartup(entries[0]); err == nil {
		t.Fatal("removed edited plist")
	}
	if _, err := platformStartups(l, components); err == nil {
		t.Fatal("claimed edited plist")
	}
	write(original)
	if err := platformRemoveStartup(entries[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("plist remains: %v", err)
	}
}
