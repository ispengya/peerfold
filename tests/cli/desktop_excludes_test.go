package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/node"
)

func TestGitExclusionWarningOnNestedRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	root := filepath.Join(guideHome(t), "work")
	dir := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(dir, "static/dist"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "static/dist/a b"), []byte("asset"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-f", "static/dist/a b"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	index := filepath.Join(dir, ".git/index")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	req := desktopRequest{Action: "check_excludes", Shares: map[string]string{"project": root}, ShareExcludes: map[string][]string{"project": {"**/dist"}}}
	reply, err := desktopOperation(req)
	if err != nil || len(reply.Warnings) != 1 || !strings.Contains(reply.Warnings[0], "repo/static/dist/a b") {
		t.Fatalf("%v %v", reply.Warnings, err)
	}
	req.ShareExcludes["project"] = []string{"**/node_modules", "repo/frontend/dist"}
	if reply, err := desktopOperation(req); err != nil || len(reply.Warnings) != 0 {
		t.Fatalf("%v %v", reply.Warnings, err)
	}
	after, err := os.ReadFile(index)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("index changed", err)
	}
}

func TestDesktopExcludesPersistAndControlSharedTree(t *testing.T) {
	home := guideHome(t)
	root := filepath.Join(home, "project")
	other := filepath.Join(home, "other")
	for _, dir := range []string{"node_modules", "node_modules-keep", ".git", "src"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, "file"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(other, 0700); err != nil {
		t.Fatal(err)
	}
	path, _ := config.ClientPath("local")
	cfg := config.Config{ClientName: "local", Server: "127.0.0.1:7000", Token: "existing-token", Paused: true, Shares: map[string]string{"project": root, "other": other}, Exclude: []string{filepath.Join(other, "cache")}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "share_excludes", ID: "client-local", ShareExcludes: map[string][]string{"project": {" node_modules/ ", "node_modules", "future/cache", ""}}})
	if !reply.OK {
		t.Fatalf("%+v", reply)
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Paused || saved.Token != cfg.Token || !reflect.DeepEqual(saved.Shares, cfg.Shares) {
		t.Fatal("editing exclusions changed other preferences")
	}
	want := []string{filepath.Join(other, "cache"), filepath.Join(root, "node_modules"), filepath.Join(root, "future/cache")}
	if !reflect.DeepEqual(saved.Exclude, want) {
		t.Fatalf("excludes = %v, want %v", saved.Exclude, want)
	}
	if got := reply.State.Roles[0].ShareExcludes["project"]; !reflect.DeepEqual(got, []string{"future/cache", "node_modules"}) {
		t.Fatalf("status = %v", got)
	}
	sh, err := client.NewShares(shareArgs(saved.Shares), saved.Exclude)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	if err := client.Scan(sh, 500, func(nodes []node.Node) error {
		for _, n := range nodes {
			seen[n.Path] = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if seen["project/node_modules"] || seen["project/node_modules/file"] || !seen["project/.git/file"] || !seen["project/src/file"] || !seen["project/node_modules-keep/file"] {
		t.Fatalf("unexpected shared tree: %v", seen)
	}
	if data, err := os.ReadFile(filepath.Join(root, "node_modules/file")); err != nil || string(data) != "keep" {
		t.Fatal("excluding changed local files")
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "share_excludes", ID: "client-local", ShareExcludes: map[string][]string{"project": {}}})
	saved, err = config.Load(path)
	if !reply.OK || err != nil || !reflect.DeepEqual(saved.Exclude, []string{filepath.Join(other, "cache")}) {
		t.Fatalf("clear = %+v, %v", reply, saved.Exclude)
	}
}

func TestDesktopExcludesRejectInvalidBeforeSaving(t *testing.T) {
	home := guideHome(t)
	root := filepath.Join(home, "project")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	path, _ := config.ClientPath("local")
	if err := config.Save(path, config.Config{ClientName: "local", Paused: true, Shares: map[string]string{"project": root}}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	for _, entry := range []string{".", "..", "../outside", "/", "/absolute", "src/../cache", "a**/node_modules", "[abc]", "!keep", "a\x00b", "a\nb", "a\\b"} {
		t.Run(entry, func(t *testing.T) {
			reply := callDesktopForTest(t, desktopRequest{Action: "share_excludes", ID: "client-local", ShareExcludes: map[string][]string{"project": {entry}}})
			after, _ := os.ReadFile(path)
			if reply.OK || !bytes.Equal(before, after) {
				t.Fatalf("invalid entry changed configuration: %+v", reply)
			}
		})
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "share_excludes", ID: "client-local", ShareExcludes: map[string][]string{"missing": {"cache"}}})
	if reply.OK {
		t.Fatal("accepted unknown share")
	}
}

func TestDesktopAddingShareExcludesPreservesExistingExcludes(t *testing.T) {
	home := guideHome(t)
	old, added := filepath.Join(home, "old"), filepath.Join(home, "added")
	for _, dir := range []string{old, added} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	path, _ := config.ClientPath("local")
	cfg := config.Config{ClientName: "local", Paused: true, Shares: map[string]string{"old": old}, Exclude: []string{filepath.Join(old, "custom")}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "shares", ID: "client-local", Shares: map[string]string{"old": old, "added": added}, ShareExcludes: map[string][]string{"added": {"node_modules"}}})
	saved, err := config.Load(path)
	if !reply.OK || err != nil || !reflect.DeepEqual(saved.Exclude, []string{filepath.Join(old, "custom"), filepath.Join(added, "node_modules")}) {
		t.Fatalf("%+v %v", reply, saved.Exclude)
	}
}

func TestDesktopGlobRulesRoundTripAndClear(t *testing.T) {
	home := guideHome(t)
	root, other := filepath.Join(home, "project"), filepath.Join(home, "other")
	for _, dir := range []string{root, other, filepath.Join(root, "app/node_modules")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	path, _ := config.ClientPath("local")
	cfg := config.Config{ClientName: "local", Paused: true, Shares: map[string]string{"project": root, "other": other}, Exclude: []string{filepath.Join(other, "cache")}, ExcludePatterns: map[string][]string{"other": {"**/*.tmp"}}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "share_excludes", ID: "client-local", ShareExcludes: map[string][]string{"project": {"**/node_modules/", "**/*.log", "**/node_modules", "dist"}}})
	if !reply.OK {
		t.Fatalf("%+v", reply)
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.ExcludePatterns["project"], []string{"**/node_modules", "**/*.log"}) || !reflect.DeepEqual(saved.ExcludePatterns["other"], cfg.ExcludePatterns["other"]) {
		t.Fatalf("rules: %v", saved.ExcludePatterns)
	}
	if !reflect.DeepEqual(saved.Exclude, []string{filepath.Join(other, "cache"), filepath.Join(root, "dist")}) {
		t.Fatalf("literal paths: %v", saved.Exclude)
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "status"})
	if !reflect.DeepEqual(reply.State.Roles[0].ShareExcludes["project"], []string{"**/*.log", "**/node_modules", "dist"}) {
		t.Fatalf("status: %+v", reply.State)
	}
	sh, err := client.NewSharesWithPatterns(shareArgs(saved.Shares), saved.Exclude, saved.ExcludePatterns)
	if err != nil || !sh.Excluded(filepath.Join(root, "app/node_modules/file")) {
		t.Fatalf("reloaded rules not applied: %v", err)
	}
	// Removing a share drops its named rules so the remaining client can start.
	reply = callDesktopForTest(t, desktopRequest{Action: "shares", ID: "client-local", Shares: map[string]string{"project": root}})
	saved, _ = config.Load(path)
	if !reply.OK || len(saved.ExcludePatterns["other"]) != 0 {
		t.Fatalf("stale rules after removing share: %+v", reply)
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "share_excludes", ID: "client-local", ShareExcludes: map[string][]string{"project": {}}})
	saved, _ = config.Load(path)
	if !reply.OK || len(saved.ExcludePatterns) != 0 || !reflect.DeepEqual(saved.Exclude, []string{filepath.Join(other, "cache")}) {
		t.Fatalf("clear lost other settings: %+v", saved)
	}
}

func TestDesktopLiteralWildcardExclusionKeepsItsType(t *testing.T) {
	root := filepath.Join(guideHome(t), "project")
	cfg := config.Config{Shares: map[string]string{"S": root}, Exclude: []string{filepath.Join(root, "*.log")}}
	paths, patterns, err := desktopUpdateExcludes(cfg, cfg.Shares, desktopShareExcludes(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(paths, cfg.Exclude) || len(patterns["S"]) != 0 {
		t.Fatalf("literal became pattern: %v %v", paths, patterns)
	}
}

func TestDesktopEditingOuterExclusionsPreservesInnerLiteral(t *testing.T) {
	root := filepath.Join(guideHome(t), "project")
	inner := filepath.Join(root, "sub")
	cfg := config.Config{Shares: map[string]string{"outer": root, "inner": inner}, Exclude: []string{filepath.Join(inner, "cache")}}
	paths, _, err := desktopUpdateExcludes(cfg, cfg.Shares, map[string][]string{"outer": {}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(paths, cfg.Exclude) {
		t.Fatalf("inner exclusion lost: %v", paths)
	}
}
