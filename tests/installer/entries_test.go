package installer

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func desktopEngine(t *testing.T, platform string) *Engine {
	t.Helper()
	e := preparedEngine(t)
	l, err := UserLayout(e.Layout.Home, filepath.Join(e.Layout.Home, "LocalAppData"), "", platform)
	if err != nil {
		t.Fatal(err)
	}
	e.Layout, e.GOOS = l, platform
	return e
}

func TestDesktopInstallUpdateAndUninstallWithoutScripts(t *testing.T) {
	for _, platform := range []string{"darwin", "windows"} {
		t.Run(platform, func(t *testing.T) {
			e := desktopEngine(t, platform)
			installFixture(t, e)
			installFixture(t, e)
			if _, err := os.Stat(e.Layout.Entry); !os.IsNotExist(err) {
				t.Fatalf("desktop install generated a script: %v", err)
			}
			m, err := e.loadManifest()
			if err != nil || len(m.Files) != 2 {
				t.Fatalf("manifest: %+v, %v", m, err)
			}
			// Exercise recovery with the smaller desktop transaction as well.
			interruptedUpdate(t, e, false)
			if err = e.Recover(); err != nil {
				t.Fatal(err)
			}
			p, err := e.Plan("uninstall", Options{})
			if err != nil {
				t.Fatal(err)
			}
			if err = e.Maintain(p, io.Discard); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{e.Layout.Bin, e.Layout.Manager, e.Layout.Manifest} {
				if _, err = os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("uninstall left %s: %v", path, err)
				}
			}
		})
	}
}

func TestLegacyDesktopScriptRemainsOwnedUntilUninstall(t *testing.T) {
	for _, platform := range []string{"darwin", "windows"} {
		t.Run(platform, func(t *testing.T) {
			e := desktopEngine(t, platform)
			installFixture(t, e)
			legacy := []byte("legacy entry, do not regenerate")
			if err := os.WriteFile(e.Layout.Entry, legacy, 0o755); err != nil {
				t.Fatal(err)
			}
			m, err := e.loadManifest()
			if err != nil {
				t.Fatal(err)
			}
			d, err := digest(e.Layout.Entry)
			if err != nil {
				t.Fatal(err)
			}
			m.Files = append(m.Files, File{Path: e.Layout.Entry, Digest: d})
			if err = writeJSON(e.Layout.Manifest, m); err != nil {
				t.Fatal(err)
			}
			// Older interrupted transactions also include the script replacement.
			interruptedUpdate(t, e, false)
			if err = e.Recover(); err != nil {
				t.Fatal(err)
			}
			installFixture(t, e)
			if b, err := os.ReadFile(e.Layout.Entry); err != nil || string(b) != string(legacy) {
				t.Fatalf("legacy entry changed: %q, %v", b, err)
			}
			p, err := e.Plan("uninstall", Options{})
			if err != nil {
				t.Fatal(err)
			}
			if err = e.Maintain(p, io.Discard); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(e.Layout.Entry); !os.IsNotExist(err) {
				t.Fatalf("uninstall left the legacy entry: %v", err)
			}
		})
	}
}

func TestDesktopManifestAndRecoveryRequireBothExecutables(t *testing.T) {
	e := desktopEngine(t, "darwin")
	installFixture(t, e)
	m, err := e.loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	m.Files[0].Path = e.Layout.Entry
	if err = writeJSON(e.Layout.Manifest, m); err != nil {
		t.Fatal(err)
	}
	if _, err = e.loadManifest(); err == nil {
		t.Fatal("accepted an incomplete executable manifest")
	}
	tx, _ := interruptedUpdate(t, e, false)
	tx.Files[0].Target = e.Layout.Entry
	tx.Files[0].Stage = e.Layout.Entry + ".peerfold-" + tx.ID + ".new"
	tx.Files[0].Backup = e.Layout.Entry + ".peerfold-" + tx.ID + ".old"
	if err = e.checkTransaction(&tx); err == nil {
		t.Fatal("accepted an incomplete executable transaction")
	}
}
