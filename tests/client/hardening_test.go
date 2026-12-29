package client

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

func TestPostStreamFailurePreservesFrameBoundary(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "occupied"), 0700); err != nil {
		t.Fatal(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	files := NewFS(sh)
	defer files.Close()
	a, z := net.Pipe()
	defer a.Close()
	defer z.Close()
	svc := &fileService{conn: a, pc: proto.NewConn(a), fs: files, name: "owner", shuttingDown: func() bool { return false }}
	writer := make(chan error, 1)
	// Put a distinct frame behind the failing operation. An extra drain
	// will consume it and fail the assertion regardless of disk latency.
	go func() {
		defer z.Close()
		pc := proto.NewConn(z)
		err := pc.SendBody(1, []byte("payload"))
		if err == nil {
			err = pc.SendBody(2, []byte("next"))
		}
		writer <- err
	}()
	body, _ := json.Marshal(proto.WriteBody{Client: "owner", Path: "S/occupied", Durability: proto.WriteDurabilityRelaxed})
	started := time.Now()
	err = svc.servePut(proto.Envelope{ID: 1, Kind: proto.KindWrite, Body: body})
	next, readErr := svc.pc.RecvBody(2)
	if readErr != nil || string(next) != "next" {
		t.Fatalf("next stream %q: %v", next, readErr)
	}
	if werr := <-writer; werr != nil {
		t.Fatal(werr)
	}
	if err == nil || strings.Contains(err.Error(), "content could not be drained") {
		t.Fatal("attempted to drain completed stream", err)
	}
	t.Logf("complete body then final rename fails: elapsed=%s error=%v", time.Since(started), err)
}
func TestRecreatedDirectoryPublishesParentFirst(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "target")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "A.class"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w, err := newWatch(sh, func(ns []node.Node) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	var paths []string
	w.emit = func(ns []node.Node) error {
		for _, n := range ns {
			paths = append(paths, n.Path)
		}
		return nil
	}
	w.handle(fsnotify.Event{Name: dir, Op: fsnotify.Create})
	w.flush()
	if len(paths) != 2 || paths[0] != "S/target" {
		t.Fatal(paths)
	}
	t.Logf("recreated directory containing A.class: emitted paths=%v", paths)
}
func TestLongLegalFilenameCanBeReplaced(t *testing.T) {
	root := t.TempDir()
	name := strings.Repeat("a", 240)
	if err := os.WriteFile(filepath.Join(root, name), []byte("old"), 0600); err != nil {
		t.Skip(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := NewFS(sh)
	defer f.Close()
	_, err = f.WriteAll("S", name, strings.NewReader("new"))
	if err != nil {
		t.Fatal(err)
	}
}

func TestAtomicReplacePreservesExecutableMode(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "build.sh")
	if err := os.WriteFile(path, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := NewFS(sh)
	defer f.Close()
	if _, err := f.WriteAll("S", "build.sh", strings.NewReader("new")); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode().Perm() != after.Mode().Perm() {
		t.Fatalf("mode changed: %v -> %v", before.Mode(), after.Mode())
	}
}
func TestScanToleratesEntryDeletedAfterEnumeration(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "z"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Scan(sh, 1, func(ns []node.Node) error {
		for _, n := range ns {
			if n.Path == "S/a" {
				return os.Remove(filepath.Join(root, "z"))
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestScanAndWatchHideOnlyActiveStagingFile(t *testing.T) {
	root := t.TempDir()
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	files := NewFS(sh)
	defer files.Close()
	user := ".peerfold-1234567890abcdef.peerfold.tmp"
	if err := os.WriteFile(filepath.Join(root, user), []byte("user"), 0600); err != nil {
		t.Fatal(err)
	}
	w, got := newBatchWatcher(t)
	w.sh = sh
	w.roots = []watchRoot{{name: "S", root: root}}
	var staged string
	err = files.replaceAtomically("S", "saved", func(out io.Writer) error {
		if _, err := out.Write([]byte("partial")); err != nil {
			return err
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			return err
		}
		for _, item := range entries {
			path := filepath.Join(root, item.Name())
			if item.Name() != user {
				staged = path
			}
			w.handle(fsnotify.Event{Name: path, Op: fsnotify.Create})
		}
		w.flush()
		if len(*got) != 1 || (*got)[0].Path != "S/"+user {
			t.Errorf("unexpected watch update: %+v", *got)
		}
		return Scan(sh, 10, func(nodes []node.Node) error {
			if len(nodes) != 2 || nodes[1].Path != "S/"+user {
				t.Errorf("unexpected scan: %+v", nodes)
			}
			return nil
		})
	}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if staged == "" || sh.Excluded(staged) {
		t.Fatalf("staging registration leaked: %q", staged)
	}
}

func TestLateRemoveRestatsReplacement(t *testing.T) {
	root := t.TempDir()
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "file")
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	w, got := newBatchWatcher(t)
	w.sh = sh
	w.roots = []watchRoot{{name: "S", root: root}}
	w.handle(fsnotify.Event{Name: path, Op: fsnotify.Remove})
	w.flush()
	if len(*got) != 1 || (*got)[0].Kind != node.KindFile || (*got)[0].Size != 11 {
		t.Fatal(*got)
	}
}

func TestLongWatchBatchAndRestartKeepOneSequence(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	b.SetReadDeadline(time.Now().Add(5 * time.Second))
	c := &Client{pc: proto.NewConn(a)}
	reader := proto.NewConn(b)
	nodes := make([]node.Node, 512)
	for i := range nodes {
		nodes[i] = node.Node{Path: "S/" + strings.Repeat("&", 500), Size: int64(i)}
	}
	done := make(chan error, 1)
	go func() {
		if err := c.eventPublisher()(nodes); err != nil {
			done <- err
			return
		}
		done <- c.eventPublisher()([]node.Node{{Path: "S/last", Size: 512}})
	}()
	count := 0
	for seq := uint64(1); count <= 512; seq++ {
		env, err := reader.RecvAny()
		if err != nil {
			t.Fatal(err)
		}
		var event proto.EventBody
		if err := json.Unmarshal(env.Body, &event); err != nil || event.Seq != seq {
			t.Fatalf("seq %d want %d: %v", event.Seq, seq, err)
		}
		for _, n := range event.Nodes {
			if n.Size != int64(count) {
				t.Fatal("reordered event")
			}
			count++
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
