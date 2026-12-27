package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/config"
)

func TestClientStartupLogsConfigurationFailure(t *testing.T) {
	guideHome(t)
	path, err := config.ClientPath("diagnostic-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	// Configuration contents must never be copied into diagnostics.
	if err := os.WriteFile(path, []byte(`{"token":"private-secret","broken":`), 0600); err != nil {
		t.Fatal(err)
	}
	var out, errout bytes.Buffer
	if code := cmdClient([]string{"--name", "diagnostic-test"}, &out, &errout); code == 0 {
		t.Fatal("invalid config accepted")
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "log.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"reading configuration", "configuration read failed"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %q: %s", want, data)
		}
	}
	if strings.Contains(string(data), "private-secret") {
		t.Fatal("credential contents leaked")
	}
}

func TestClientStartupLogsValidationFailure(t *testing.T) {
	guideHome(t)
	path, _ := config.ClientPath("diagnostic-test")
	if err := config.Save(path, config.Config{ClientName: "diagnostic-test"}); err != nil {
		t.Fatal(err)
	}
	var out, errout bytes.Buffer
	if code := cmdClient([]string{"--name", "diagnostic-test"}, &out, &errout); code == 0 {
		t.Fatal("missing server accepted")
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "log.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "configuration loaded") || !strings.Contains(string(data), "missing server address") {
		t.Fatalf("missing validation diagnostics: %s", data)
	}
}
