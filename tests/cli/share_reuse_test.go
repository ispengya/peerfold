package main

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/config"
)

func TestShareRemovalRestoresRulesByDirectory(t *testing.T) {
	home := guideHome(t)
	r := filepath.Join(home, "repo")
	other := filepath.Join(home, "other")
	for _, p := range []string{r, other, filepath.Join(r, "private")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	path, _ := config.ClientPath("local")
	cfg := config.Config{ClientName: "local", Paused: true, Shares: map[string]string{"project": r, "other": other}, Exclude: []string{filepath.Join(r, "private")}, ExcludePatterns: map[string][]string{"project": {"**/*.log"}}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	u := console{bufio.NewReader(strings.NewReader("3\ny\n")), io.Discard}
	err := u.manageShares([]role{{kind: "client", path: path, cfg: cfg}})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(path)
	if err != nil || len(saved.Shares) != 1 || len(saved.ExcludePatterns) != 0 {
		t.Fatalf("removal failed: %+v %v", saved.Shares, err)
	}
	apply := func(ss map[string]string, changes map[string][]string, wantOK bool) {
		t.Helper()
		reply := callDesktopForTest(t, desktopRequest{Action: "shares", ID: "client-local", Shares: ss, ShareExcludes: changes})
		if reply.OK != wantOK {
			t.Fatalf("shares: %v, %v", reply.OK, reply.Error)
		}
	}
	apply(map[string]string{"other": other, "renamed": r}, map[string][]string{"renamed": {"**/node_modules"}}, true)
	apply(map[string]string{"other": other, "renamed": r, "second": r}, map[string][]string{"renamed": {}, "second": {}}, false)
	apply(map[string]string{"other": other, "renamed": r, "inner": filepath.Join(r, "private")}, map[string][]string{"renamed": {}, "inner": {}}, false)
	saved, err = config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	sh, err := client.NewSharesWithPatterns(shareArgs(saved.Shares), saved.Exclude, saved.ExcludePatterns)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"private/test", "file.log", "src/node_modules/file"} {
		if !sh.Excluded(filepath.Join(r, name)) {
			t.Fatalf("lost exclusion for %s", name)
		}
	}
	for _, stale := range []desktopRequest{
		{Action: "share_excludes", ID: "client-local", ExpectedShares: cfg.Shares, ShareExcludes: map[string][]string{"renamed": {}}},
		{Action: "share_excludes", ID: "client-local", ExpectedShares: saved.Shares, ExpectedRules: []string{}, ShareExcludes: map[string][]string{"renamed": {}}},
	} {
		if reply := callDesktopForTest(t, stale); reply.OK {
			t.Fatal("stale edit accepted")
		}
	}
	apply(map[string]string{"other": other}, nil, true)
	apply(map[string]string{"other": other, "project": r}, nil, true)
	saved, err = config.Load(path)
	if err != nil || len(saved.ExcludePatterns["project"]) != 2 {
		t.Fatal(saved.ExcludePatterns, err)
	}
}
