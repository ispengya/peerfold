package installer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func preparedEngine(t *testing.T) *Engine {
	e := testEngine(t)
	e.build = func(ctx context.Context, source, bin, manager string, out io.Writer) error {
		if err := os.WriteFile(bin, []byte("old-program"), 0o755); err != nil {
			return err
		}
		return os.WriteFile(manager, []byte("old-manager"), 0o755)
	}
	e.verify = func(context.Context, string) (string, error) { return "peerfold test", nil }
	return e
}
func installFixture(t *testing.T, e *Engine) {
	t.Helper()
	p, err := e.Plan("install", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Install(t.Context(), p, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestInstallUpdateAndUninstallKeepSettingsAndUnknownFiles(t *testing.T) {
	e := preparedEngine(t)
	role := filepath.Join(e.Layout.Home, "Peerfold", "clients", "alice")
	os.MkdirAll(role, 0o700)
	config := filepath.Join(role, "config.json")
	os.WriteFile(config, []byte(`{"token":"keep","shares":{}}`), 0o600)
	installFixture(t, e)
	if _, err := e.loadManifest(); err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(filepath.Dir(e.Layout.Manager), "my-notes.txt")
	os.WriteFile(unknown, []byte("keep"), 0o600)
	installFixture(t, e)
	p, err := e.Plan("uninstall", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Maintain(p, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{e.Layout.Bin, e.Layout.Manager, e.Layout.Entry, e.Layout.Manifest} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("not removed: %s", p)
		}
	}
	for _, p := range []string{config, unknown} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("must preserve %s: %v", p, err)
		}
	}
}

func TestFailedInstalledVerificationRestoresAllOldFilesAndManifest(t *testing.T) {
	e := preparedEngine(t)
	installFixture(t, e)
	before := map[string][]byte{}
	for _, p := range []string{e.Layout.Bin, e.Layout.Manager, e.Layout.Entry, e.Layout.Manifest} {
		before[p], _ = os.ReadFile(p)
	}
	e.build = func(ctx context.Context, source, bin, manager string, out io.Writer) error {
		os.WriteFile(bin, []byte("new-program"), 0o755)
		return os.WriteFile(manager, []byte("new-manager"), 0o755)
	}
	e.verify = func(ctx context.Context, p string) (string, error) {
		if p == e.Layout.Bin {
			return "", errors.New("new executable failed")
		}
		return "peerfold new", nil
	}
	p, err := e.Plan("install", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Install(t.Context(), p, io.Discard); err == nil {
		t.Fatal("accepted a broken executable")
	}
	for p, want := range before {
		got, _ := os.ReadFile(p)
		if !bytes.Equal(got, want) {
			t.Fatalf("rollback changed %s", p)
		}
	}
	if _, err := os.Stat(filepath.Join(e.Layout.State, "transaction.json")); !os.IsNotExist(err) {
		t.Fatal("rollback left transaction")
	}
}

func TestBuildFailureDoesNotModifyInstallation(t *testing.T) {
	e := preparedEngine(t)
	installFixture(t, e)
	e.build = func(context.Context, string, string, string, io.Writer) error { return errors.New("compiler failed") }
	p, _ := e.Plan("install", Options{})
	if err := e.Install(t.Context(), p, io.Discard); err == nil {
		t.Fatal("ignored build failure")
	}
	b, _ := os.ReadFile(e.Layout.Bin)
	if string(b) != "old-program" {
		t.Fatal("build failure changed old binary")
	}
}

func TestRunningProgramBlocksUpdateAndResetWithoutKilling(t *testing.T) {
	e := preparedEngine(t)
	installFixture(t, e)
	e.system.(*fakeSystem).processes = []string{"PID 123"}
	p, _ := e.Plan("install", Options{})
	if err := e.Install(t.Context(), p, io.Discard); ExitCode(err) != 6 {
		t.Fatalf("update: %v", err)
	}
	b, _ := os.ReadFile(e.Layout.Bin)
	if string(b) != "old-program" {
		t.Fatal("changed running binary")
	}
}

func TestResetAndCleanAreScopedAndPreserveShares(t *testing.T) {
	e := preparedEngine(t)
	for _, name := range []string{"alice", "bob"} {
		dir := filepath.Join(e.Layout.Home, "Peerfold", "clients", name)
		os.MkdirAll(dir, 0o700)
		os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"shares":{}}`), 0o600)
		os.WriteFile(filepath.Join(dir, "log.txt"), []byte("log"), 0o600)
		os.WriteFile(filepath.Join(dir, "private.txt"), []byte("keep"), 0o600)
	}
	p, err := e.Plan("clean", Options{Component: "client:alice"})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Maintain(p, io.Discard); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.Layout.Home, "Peerfold", "clients", "alice")
	if _, err = os.Stat(filepath.Join(dir, "config.json")); err != nil {
		t.Fatal("clean removed configuration")
	}
	p, err = e.Plan("reset", Options{Component: "client:alice"})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Maintain(p, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, "config.json")); !os.IsNotExist(err) {
		t.Fatal("reset did not remove selected settings")
	}
	for _, p := range []string{filepath.Join(dir, "private.txt"), filepath.Join(e.Layout.Home, "Peerfold", "clients", "bob", "config.json")} {
		if _, err = os.Stat(p); err != nil {
			t.Fatal("reset removed unselected/user files")
		}
	}
}

func TestResetRefusesFilesInsideAnyConfiguredShare(t *testing.T) {
	e := preparedEngine(t)
	dir := filepath.Join(e.Layout.Home, "Peerfold", "clients", "alice")
	os.MkdirAll(dir, 0o700)
	config := filepath.Join(dir, "config.json")
	b := `{"shares":{"data":` + strconv.Quote(dir) + `}}`
	os.WriteFile(config, []byte(b), 0o600)
	p, err := e.Plan("reset", Options{Component: "client:alice"})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Maintain(p, io.Discard); err == nil || !strings.Contains(err.Error(), "分享目录") {
		t.Fatalf("accepted share deletion: %v", err)
	}
	if _, err = os.Stat(config); err != nil {
		t.Fatal("deleted share contents")
	}
}

func TestModifiedBinaryAndForeignTargetArePreserved(t *testing.T) {
	e := preparedEngine(t)
	os.MkdirAll(filepath.Dir(e.Layout.Bin), 0o755)
	os.WriteFile(e.Layout.Bin, []byte("unrelated"), 0o755)
	if _, err := e.Plan("install", Options{}); err == nil {
		t.Fatal("accepted foreign target")
	}
	os.Remove(e.Layout.Bin)
	installFixture(t, e)
	os.WriteFile(e.Layout.Bin, []byte("manually changed"), 0o755)
	if _, err := e.Plan("uninstall", Options{}); err == nil {
		t.Fatal("accepted changed program")
	}
}

func TestOperationLockExcludesConcurrentMaintenance(t *testing.T) {
	e := preparedEngine(t)
	release, err := e.acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if unlock, err := e.acquire(); err == nil {
		unlock()
		t.Fatal("acquired concurrent lock")
	} else if ExitCode(err) != 6 {
		t.Fatal(err)
	}
}
