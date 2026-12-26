package installer

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Model a process stopping after two of the same-volume replacements.
func interruptedUpdate(t *testing.T, e *Engine, committed bool) (transaction, map[string][]byte) {
	t.Helper()
	tx := transaction{Schema: Schema, ID: strings.Repeat("a", 24), Committed: committed}
	original := map[string][]byte{}
	targets := e.Layout.installFiles()
	if e.Layout.Platform != "linux" {
		if _, err := os.Stat(e.Layout.Entry); err == nil {
			targets = append(targets, e.Layout.Entry)
		}
	}
	for _, target := range append(targets, e.Layout.Manifest) {
		b, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		original[target] = b
		before, _ := digest(target)
		f := replacement{Target: target, Stage: target + ".peerfold-" + tx.ID + ".new", Backup: target + ".peerfold-" + tx.ID + ".old", Before: before}
		data := append([]byte("new-"), b...)
		if target == e.Layout.Manifest {
			data = b
		}
		if err = os.WriteFile(f.Stage, data, 0o600); err != nil {
			t.Fatal(err)
		}
		f.After, _ = digest(f.Stage)
		tx.Files = append(tx.Files, f)
	}
	if err := writeJSON(filepath.Join(e.Layout.State, "transaction.json"), tx); err != nil {
		t.Fatal(err)
	}
	for i, f := range tx.Files {
		if !committed && i >= 2 {
			break
		}
		if err := os.Rename(f.Target, f.Backup); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(f.Stage, f.Target); err != nil {
			t.Fatal(err)
		}
	}
	return tx, original
}

func TestInterruptedUpdatePreviewAndRecovery(t *testing.T) {
	e := preparedEngine(t)
	installFixture(t, e)
	tx, original := interruptedUpdate(t, e, false)
	p, err := e.RecoveryPlan()
	if err != nil || p == nil || len(p.Changes) != 4 {
		t.Fatalf("preview: %v %v", p, err)
	}
	if b, _ := os.ReadFile(tx.Files[0].Target); !bytes.HasPrefix(b, []byte("new-")) {
		t.Fatal("preview changed files")
	}
	if err = e.Recover(); err != nil {
		t.Fatal(err)
	}
	for target, want := range original {
		if b, _ := os.ReadFile(target); !bytes.Equal(b, want) {
			t.Fatalf("did not restore %s", target)
		}
	}
	if p, err = e.RecoveryPlan(); err != nil || p != nil {
		t.Fatalf("recovery not complete: %v", err)
	}
	if err = e.Recover(); err != nil {
		t.Fatal("recovery is not idempotent:", err)
	}
}

func TestCommittedRecoveryKeepsNewFiles(t *testing.T) {
	e := preparedEngine(t)
	installFixture(t, e)
	tx, _ := interruptedUpdate(t, e, true)
	if err := e.Recover(); err != nil {
		t.Fatal(err)
	}
	for _, f := range tx.Files {
		if d, err := digest(f.Target); err != nil || d != f.After {
			t.Fatal("committed file changed:", f.Target)
		}
		if _, err := os.Stat(f.Backup); !os.IsNotExist(err) {
			t.Fatal("backup remains:", f.Backup)
		}
	}
}

func TestRecoveryPreservesFilesChangedSinceInterruption(t *testing.T) {
	e := preparedEngine(t)
	installFixture(t, e)
	tx, _ := interruptedUpdate(t, e, false)
	f := tx.Files[0]
	if err := os.WriteFile(f.Target, []byte("user modification"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Recover(); err == nil {
		t.Fatal("overwrote a modified target")
	}
	if b, _ := os.ReadFile(f.Target); string(b) != "user modification" {
		t.Fatal("lost modified file")
	}
	if _, err := os.Stat(f.Backup); err != nil {
		t.Fatal("lost original backup")
	}
}

func TestPathFailureDoesNotClaimAnUnappliedEdit(t *testing.T) {
	e := preparedEngine(t)
	f := e.system.(*fakeSystem)
	f.registerPath, f.pathError = true, true
	p, err := e.Plan("install", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Install(t.Context(), p, io.Discard); ExitCode(err) != 4 {
		t.Fatalf("install: %v", err)
	}
	m, err := e.loadManifest()
	if err != nil || m.Path.Added {
		t.Fatalf("claimed a failed PATH edit: %v %v", m, err)
	}
	f.pathError = false
	p, err = e.Plan("uninstall", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Maintain(p, io.Discard); err != nil {
		t.Fatal(err)
	}
	if f.removedPath {
		t.Fatal("removed an unowned PATH entry")
	}
}

func TestPathRemovalFailurePreservesInstallationForRetry(t *testing.T) {
	e := preparedEngine(t)
	f := e.system.(*fakeSystem)
	f.registerPath = true
	installFixture(t, e)
	f.pathError = true
	p, err := e.Plan("uninstall", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Maintain(p, io.Discard); ExitCode(err) != 4 {
		t.Fatalf("uninstall: %v", err)
	}
	for _, target := range []string{e.Layout.Bin, e.Layout.Manager, e.Layout.Entry, e.Layout.Manifest} {
		if _, err = os.Stat(target); err != nil {
			t.Fatal("lost retryable installation:", err)
		}
	}
}
