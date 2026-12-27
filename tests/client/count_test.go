package client_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/node"
)

func TestCountEntriesMatchesScanWithExcludedSubtrees(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"src/file.txt", "node_modules/pkg/file.txt", "cache/file.txt", "src/debug.log"} {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	sh, err := client.NewSharesWithPatterns([]string{"S=" + root}, []string{filepath.Join(root, "cache")}, map[string][]string{"S": {"**/node_modules", "**/*.log"}})
	if err != nil {
		t.Fatal(err)
	}
	reported := 0
	total, err := client.CountEntries(context.Background(), sh, func(n int) { reported = n })
	if err != nil {
		t.Fatal(err)
	}
	scanned := 0
	if err := client.Scan(sh, 100, func(nodes []node.Node) error { scanned += len(nodes); return nil }); err != nil {
		t.Fatal(err)
	}
	if total != 3 || total != scanned || reported != total {
		t.Fatalf("count=%d scan=%d reported=%d", total, scanned, reported)
	}
	ctx, cancel := context.WithCancel(context.Background())
	_, err = client.CountEntries(ctx, sh, func(int) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestCountEntriesMatchesExcludedShareHeader(t *testing.T) {
	root := t.TempDir()
	sh, err := client.NewShares([]string{"S=" + root}, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	total, err := client.CountEntries(context.Background(), sh, nil)
	if err != nil || total != 1 {
		t.Fatalf("count=%d error=%v", total, err)
	}
	scanned := 0
	if err := client.Scan(sh, 100, func(nodes []node.Node) error { scanned += len(nodes); return nil }); err != nil || scanned != total {
		t.Fatalf("scan=%d count=%d error=%v", scanned, total, err)
	}
}
