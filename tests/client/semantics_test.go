package client

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
)

func TestConditionalPublicationRechecksAfterReceivingBody(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	shares, err := NewShares([]string{"S=" + dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fs := NewFS(shares)
	defer fs.Close()
	expected, err := fs.Revision("S", "f")
	if err != nil {
		t.Fatal(err)
	}
	err = fs.replaceConditional("S", "f", func(w io.Writer) error {
		if _, err := io.WriteString(w, "mount edit"); err != nil {
			return err
		}
		return os.WriteFile(path, []byte("external"), 0600)
	}, nil, false, &expected)
	if err == nil || !strings.Contains(err.Error(), "econflict:") {
		t.Fatalf("publication ignored late edit: %v", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "external" {
		t.Fatal(string(data))
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temporary leak: %v", entries)
	}
}

func TestTimestampEpochOmitNowAndInvalidInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	os.WriteFile(path, []byte("x"), 0600)
	shares, err := NewShares([]string{"S=" + dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fs := NewFS(shares)
	defer fs.Close()
	if err := fs.Chtimes("S", "f", proto.FileTime{Mode: "omit"}, proto.FileTime{}); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if !info.ModTime().Equal(time.Unix(0, 0)) {
		t.Fatal(info.ModTime())
	}
	if err := fs.Chtimes("S", "f", proto.FileTime{Mode: "omit"}, proto.FileTime{Mode: "omit"}); err != nil {
		t.Fatal(err)
	}
	info, _ = os.Stat(path)
	if !info.ModTime().Equal(time.Unix(0, 0)) {
		t.Fatal("omit changed mtime")
	}
	if err := fs.Chtimes("S", "f", proto.FileTime{}, proto.FileTime{Nsec: -1}); err == nil {
		t.Fatal("invalid nanos accepted")
	}
	before := time.Now().Add(-time.Second)
	if err := fs.Chtimes("S", "f", proto.FileTime{Mode: "now"}, proto.FileTime{Mode: "now"}); err != nil {
		t.Fatal(err)
	}
	info, _ = os.Stat(path)
	if info.ModTime().Before(before) {
		t.Fatal("now not applied")
	}
}
