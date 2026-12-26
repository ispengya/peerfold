package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunnerDiscoversTestOnlyPackagesInFreshCheckout(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                  "module github.com/ispengya/peerfold\n\ngo 1.27.0\n",
		"tests/go.mod":            "module github.com/ispengya/peerfold/tests\n\ngo 1.27.0\n",
		"tests/packages.json":     `{"e2e":"internal/e2e"}`,
		"tests/e2e/fresh_test.go": "package e2e\nimport \"testing\"\nfunc TestFresh(t *testing.T){t.Fatal(\"fresh-checkout-sentinel\")}\n",
	}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	var output bytes.Buffer
	err := runWithIO([]string{"./..."}, strings.NewReader(""), &output, &output)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(output.String(), "fresh-checkout-sentinel") {
		t.Fatalf("test-only package did not execute: %v\n%s", err, output.String())
	}
	if _, err := os.Stat(filepath.Join(root, "internal/e2e/fresh_test.go")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("runner wrote a test file into the production tree")
	}
}
