package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileEditPreservesOtherSettingsAndRefusesModifiedBlock(t *testing.T) {
	home := t.TempDir()
	p := PathEdit{Kind: "profile", Target: filepath.Join(home, ".profile"), Entry: filepath.Join(home, "bin"), Added: true}
	p.Block = pathBlock(p.Entry, strings.Repeat("a", 24), false)
	original := "# existing settings\nexport EDITOR=vim\n"
	if err := os.WriteFile(p.Target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyProfile(p, true); err != nil {
		t.Fatal(err)
	}
	if err := applyProfile(p, true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p.Target)
	if strings.Count(string(b), p.Block) != 1 {
		t.Fatal("duplicated PATH block")
	}
	changed := strings.ReplaceAll(string(b), "export PATH=", "export PATH=/custom:")
	if err := os.WriteFile(p.Target, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyProfile(p, false); err == nil {
		t.Fatal("accepted modified PATH block")
	}
	if b, _ = os.ReadFile(p.Target); string(b) != changed {
		t.Fatal("modified user changes")
	}
	if err := os.WriteFile(p.Target, []byte(original+p.Block), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyProfile(p, false); err != nil {
		t.Fatal(err)
	}
	if b, _ = os.ReadFile(p.Target); string(b) != original {
		t.Fatal("lost existing shell settings")
	}
}

func TestHardlinkedInstalledFileIsPreserved(t *testing.T) {
	e := preparedEngine(t)
	installFixture(t, e)
	link := filepath.Join(e.Layout.Home, "user-file")
	if err := os.Link(e.Layout.Bin, link); err != nil {
		t.Skip(err)
	}
	if _, err := e.Plan("uninstall", Options{}); err == nil {
		t.Fatal("accepted hardlinked program")
	}
	if b, _ := os.ReadFile(link); string(b) != "old-program" {
		t.Fatal("modified user hardlink")
	}
}

func TestStartupMatchingRequiresExecutableAndClientIdentity(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "peerfold")
	for _, tc := range []struct {
		command, role string
		want          bool
	}{
		{`"` + exe + `" server --daemon`, "server", true},
		{`"` + exe + `.other" server`, "server", false},
		{`"` + exe + `" client --name alice`, "client:alice", true},
		{`"` + exe + `" client --name bob`, "client:alice", false},
		{`"` + exe + `" client --name alice`, "server", false},
	} {
		if got := startupMatches(tc.command, exe, tc.role); got != tc.want {
			t.Errorf("%s: got %v", tc.command, got)
		}
	}
}
