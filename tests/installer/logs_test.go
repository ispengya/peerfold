package installer

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeLogFixture(t *testing.T, e *Engine, component, name, contents string) string {
	t.Helper()
	path := filepath.Join(e.Layout.Home, "Peerfold", component, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestClearLogsPreservesRunningWriterAndUserData(t *testing.T) {
	e := testEngine(t)
	e.system.(*fakeSystem).processes = []string{"running server", "running client"}
	path := writeLogFixture(t, e, "server", "log.txt", "old server log")
	second := writeLogFixture(t, e, "mount", "mount.log", "old mount log")
	config := writeLogFixture(t, e, "server", "config.json", `{"shares":{},"token":"keep-credential"}`)
	key := writeLogFixture(t, e, "server", "tls.key", "keep-private-key")
	unknown := writeLogFixture(t, e, "server", "user.log", "keep-user-file")
	writer, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	before, _ := writer.Stat()
	result, err := e.ClearLogs()
	if err != nil || result.Files != 2 || result.Bytes != int64(len("old server logold mount log")) || len(result.Skipped) != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	for _, p := range []string{path, second} {
		info, err := os.Stat(p)
		if err != nil || info.Size() != 0 {
			t.Fatalf("log not cleared: %s %v", p, err)
		}
	}
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) {
		t.Fatal("cleanup replaced the open log")
	}
	if _, err := writer.WriteString("new log"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "new log" {
		t.Fatal("running writer no longer writes to log path")
	}
	for p, want := range map[string]string{config: `{"shares":{},"token":"keep-credential"}`, key: "keep-private-key", unknown: "keep-user-file"} {
		data, err := os.ReadFile(p)
		if err != nil || string(data) != want {
			t.Fatalf("user data changed: %s", p)
		}
	}
}

func TestClearLogsReportsProtectedAndLinkedFilesWhileClearingOthers(t *testing.T) {
	e := testEngine(t)
	protected := writeLogFixture(t, e, "clients/alice", "log.txt", "shared log content")
	cfg, _ := json.Marshal(map[string]any{"shares": map[string]string{"private": filepath.Dir(protected)}})
	writeLogFixture(t, e, "clients/alice", "config.json", string(cfg))
	normal := writeLogFixture(t, e, "server", "log.txt", "normal log")
	external := filepath.Join(e.Layout.Home, "private.txt")
	if err := os.WriteFile(external, []byte("keep external"), 0600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(e.Layout.Home, "Peerfold/server/server.log")
	if err := os.Symlink(external, linked); err != nil {
		t.Skip(err)
	}
	hardlink := filepath.Join(e.Layout.Home, "Peerfold/mount/log.txt")
	if err := os.MkdirAll(filepath.Dir(hardlink), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(external, hardlink); err != nil {
		t.Skip(err)
	}
	result, err := e.ClearLogs()
	if err != nil || result.Files != 1 || len(result.Skipped) != 3 {
		t.Fatalf("%+v %v", result, err)
	}
	data, _ := os.ReadFile(normal)
	if len(data) != 0 {
		t.Fatal("eligible log not cleared")
	}
	for p, want := range map[string]string{protected: "shared log content", external: "keep external"} {
		data, _ := os.ReadFile(p)
		if string(data) != want {
			t.Fatalf("protected file changed: %s", p)
		}
	}
	for _, skip := range result.Skipped {
		if skip.Path == "" || skip.Reason == "" {
			t.Fatal("missing skipped-file explanation")
		}
	}
}

func TestClearLogsNoHistoryAndCorruptConfig(t *testing.T) {
	e := testEngine(t)
	result, err := e.ClearLogs()
	if err != nil || result.Files != 0 || result.Bytes != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	path := writeLogFixture(t, e, "server", "log.txt", "")
	result, err = e.ClearLogs()
	if err != nil || result.Files != 0 || result.Bytes != 0 {
		t.Fatalf("empty file reported as cleaned: %+v %v", result, err)
	}
	if err := os.WriteFile(path, []byte("old log"), 0600); err != nil {
		t.Fatal(err)
	}
	writeLogFixture(t, e, "clients/alice", "config.json", "invalid-json")
	_, err = e.ClearLogs()
	if err == nil {
		t.Fatal("corrupt share configuration accepted")
	}
	data, _ := os.ReadFile(path)
	if !bytes.Equal(data, []byte("old log")) {
		t.Fatal("log changed despite failed preflight")
	}
}
