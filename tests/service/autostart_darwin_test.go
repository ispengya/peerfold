package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestServerLaunchAgent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := SetAutoStart("server", "server --daemon"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "Library", "LaunchAgents", "com.peerfold.server.plist")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"Label": "com.peerfold.server", "ProgramArguments.0": exe, "ProgramArguments.1": "server", "ProgramArguments.2": "--daemon", "RunAtLoad": "true",
	} {
		out, err := exec.Command("plutil", "-extract", key, "raw", "-o", "-", path).CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("%s: got %q (%v), want %q", key, out, err, want)
		}
	}
}
