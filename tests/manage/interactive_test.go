package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateHome(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("USERPROFILE", h)
	t.Setenv("HOME", h)
	t.Setenv("LOCALAPPDATA", filepath.Join(h, "AppData", "Local"))
	t.Setenv("XDG_STATE_HOME", "")
	return h
}

func TestMenuExitAndEOFHaveNoSideEffects(t *testing.T) {
	for _, input := range []string{"0\n", ""} {
		t.Run(strings.ReplaceAll(input, "\n", "newline"), func(t *testing.T) {
			h := isolateHome(t)
			var out bytes.Buffer
			if code := run(context.Background(), []string{"maintain"}, strings.NewReader(input), &out, &out); code != 5 {
				t.Fatalf("exit: %d %s", code, out.String())
			}
			entries, _ := os.ReadDir(h)
			if len(entries) != 0 {
				t.Fatal("menu exit created files")
			}
		})
	}
}
func TestResetNeedsExplicitScopeInAutomation(t *testing.T) {
	isolateHome(t)
	var out bytes.Buffer
	if code := run(context.Background(), []string{"reset", "--yes"}, strings.NewReader(""), &out, &out); code != 2 {
		t.Fatalf("code=%d %s", code, out.String())
	}
}
func TestDryRunInstallDoesNotCreateUserFiles(t *testing.T) {
	h := isolateHome(t)
	var out bytes.Buffer
	if code := run(context.Background(), []string{"install", "--source", t.TempDir(), "--dry-run"}, strings.NewReader(""), &out, &out); code != 0 {
		t.Fatalf("code=%d %s", code, out.String())
	}
	entries, _ := os.ReadDir(h)
	if len(entries) != 0 {
		t.Fatal("dry-run wrote files")
	}
}
func TestCleanupActionArgumentAndNoPauseAreAccepted(t *testing.T) {
	a, err := parse([]string{"maintain", "uninstall", "--no-pause", "--yes"}, &bytes.Buffer{})
	if err != nil || a.action != "uninstall" || !a.noPause || !a.yes {
		t.Fatalf("parse: %+v %v", a, err)
	}
}

func TestInvalidOptionsReturnArgumentErrorBeforeWriting(t *testing.T) {
	h := isolateHome(t)
	for _, args := range [][]string{
		{"reset", "--yes"}, {"uninstall", "--purge", "--yes"},
		{"doctor", "--purge"}, {"doctor", "--component", "all"},
		{"clean", "--unknown"}, {"uninstall", "--component", "server"},
	} {
		var out bytes.Buffer
		if code := run(t.Context(), args, strings.NewReader(""), &out, &out); code != 2 {
			t.Errorf("%v: code %d: %s", args, code, out.String())
		}
	}
	entries, err := os.ReadDir(h)
	if err != nil || len(entries) != 0 {
		t.Fatal("invalid options wrote files")
	}
}
