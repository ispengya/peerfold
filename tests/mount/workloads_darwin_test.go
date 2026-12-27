//go:build darwin

package mount

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestDarwinWorkloadMountHelper(t *testing.T) {
	if os.Getenv("PEERFOLD_WORKLOAD_HELPER") == "" {
		t.Skip("helper process only")
	}
	addr, point := os.Getenv("PEERFOLD_WORKLOAD_ADDR"), os.Getenv("PEERFOLD_WORKLOAD_POINT")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		for {
			if _, err := os.Stat(os.Getenv("PEERFOLD_WORKLOAD_STOP")); err == nil {
				stop()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	v, err := viewer.DialMount(addr, "workload-mount", point)
	if err != nil {
		t.Fatal(err)
	}
	caller := NewPooledViewerCaller(v, 4)
	defer caller.Close()
	opts := DefaultOptions()
	opts.RecoveryDir = os.Getenv("PEERFOLD_WORKLOAD_RECOVERY")
	opts.SpoolDir = filepath.Join(opts.RecoveryDir, "spool")
	opts.SpoolFileLimit = 1 << 30
	if trace := os.Getenv("PEERFOLD_WORKLOAD_TRACE"); trace != "" {
		file, err := os.Create(trace)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		SetHostTrace(func(op, result, path string) { fmt.Fprintf(file, "%s %s %s\n", op, result, path) })
		defer SetHostTrace(nil)
	}
	runner := &Runner{Mount: point, Caller: caller, Opts: opts, OnReady: func() { _ = os.WriteFile(os.Getenv("PEERFOLD_WORKLOAD_READY"), []byte("ready"), 0600) }}
	if err := runner.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestDarwinRealBuildWorkloads(t *testing.T) {
	if os.Getenv("PEERFOLD_E2E_WORKLOADS") != "1" {
		t.Skip("set PEERFOLD_E2E_WORKLOADS=1 for a real FSKit mount and build tools")
	}
	if err := CheckDriver(); err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp("/private/tmp", "peerfold-workloads-")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("workload artifacts: %s", base)
	root, point := filepath.Join(base, "share"), filepath.Join(base, "mount")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "hello"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	s := server.New("127.0.0.1:0")
	if s.Addr() == nil {
		t.Fatal("server bind")
	}
	go s.Serve()
	defer s.Close()
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := client.Dial(client.Options{Server: s.Addr().String(), Name: "owner", Shares: sh})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	syncer, err := owner.StartSync()
	if err != nil {
		t.Fatal(err)
	}
	defer syncer.Close()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestDarwinWorkloadMountHelper$", "-test.v", "-test.timeout=10m")
	cmd.Env = append(os.Environ(), "PEERFOLD_WORKLOAD_HELPER=1", "PEERFOLD_WORKLOAD_ADDR="+s.Addr().String(), "PEERFOLD_WORKLOAD_POINT="+point, "PEERFOLD_WORKLOAD_READY="+filepath.Join(base, "ready"), "PEERFOLD_WORKLOAD_STOP="+filepath.Join(base, "stop"), "PEERFOLD_WORKLOAD_RECOVERY="+filepath.Join(base, "recovery"), "PEERFOLD_WORKLOAD_TRACE="+filepath.Join(base, "trace.txt"))
	log, err := os.Create(filepath.Join(base, "mount.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd.Stdout = log
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	defer func() {
		_ = os.WriteFile(filepath.Join(base, "stop"), nil, 0600)
		select {
		case err := <-exited:
			t.Logf("mount exit: %v", err)
		case <-time.After(12 * time.Second):
			unmountCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = exec.CommandContext(unmountCtx, "/sbin/umount", point).Run()
			_ = cmd.Process.Kill()
			<-exited
		}
	}()
	deadline := time.Now().Add(25 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(base, "ready")); err == nil {
			break
		}
		select {
		case err := <-exited:
			exited <- err
			data, _ := os.ReadFile(filepath.Join(base, "mount.log"))
			t.Fatalf("mount startup: %v\n%s", err, data)
		default:
		}
		if time.Now().After(deadline) {
			data, _ := os.ReadFile(filepath.Join(base, "mount.log"))
			t.Fatalf("mount not ready\n%s", data)
		}
		time.Sleep(50 * time.Millisecond)
	}
	remote := filepath.Join(point, "owner", "S")
	t.Run("basic-file-semantics", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join(remote, "hello"))
		if err != nil || string(data) != "original" {
			t.Fatalf("read %q %v", data, err)
		}
		if err := os.WriteFile(filepath.Join(remote, "new"), []byte("saved"), 0600); err != nil {
			t.Fatal(err)
		}
		data, err = os.ReadFile(filepath.Join(root, "new"))
		if err != nil || string(data) != "saved" {
			t.Fatalf("owner read %q %v", data, err)
		}
		tm := time.Unix(123456789, 0)
		if err := os.Chtimes(filepath.Join(remote, "new"), tm, tm); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(root, "new"))
		if err != nil || !info.ModTime().Equal(tm) {
			t.Fatalf("mtime %v %v", info, err)
		}
		if err := os.Symlink("new", filepath.Join(remote, "sym")); err != nil {
			t.Fatal(err)
		}
		data, err = os.ReadFile(filepath.Join(remote, "sym"))
		if err != nil || string(data) != "saved" {
			t.Fatalf("symlink read %q %v", data, err)
		}
		if err := os.Link(filepath.Join(remote, "new"), filepath.Join(remote, "hard")); !errors.Is(err, syscall.ENOTSUP) && !errors.Is(err, syscall.EOPNOTSUPP) {
			t.Fatalf("expected explicit unsupported hard link: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "hard")); !os.IsNotExist(err) {
			t.Fatalf("rejected hard link mutated owner: %v", err)
		}
	})
	t.Run("npm-offline-local-package", func(t *testing.T) {
		npm, err := exec.LookPath("npm")
		if err != nil {
			t.Fatal(err)
		}
		pkg := filepath.Join(base, "package")
		os.Mkdir(pkg, 0700)
		manifest := map[string]any{"name": "peerfold-fixture", "version": "1.0.0", "bin": map[string]string{"peerfold-fixture": "cli.js"}}
		bytes, _ := json.Marshal(manifest)
		os.WriteFile(filepath.Join(pkg, "package.json"), bytes, 0600)
		os.WriteFile(filepath.Join(pkg, "cli.js"), []byte("#!/usr/bin/env node\nconsole.log('fixture-ok')\n"), 0755)
		for i := 0; i < 300; i++ {
			os.WriteFile(filepath.Join(pkg, fmt.Sprintf("f%03d.js", i)), []byte("module.exports=1\n"), 0600)
		}
		runBuildTool(t, base, pkg, npm, "pack", "--offline", "--ignore-scripts", "--pack-destination", base)
		project := filepath.Join(remote, "npm-project")
		if err := os.Mkdir(project, 0700); err != nil {
			t.Fatal(err)
		}
		manifest = map[string]any{"name": "workload-project", "version": "1.0.0", "dependencies": map[string]string{"peerfold-fixture": "file:" + filepath.Join(base, "peerfold-fixture-1.0.0.tgz")}}
		bytes, _ = json.Marshal(manifest)
		if err := os.WriteFile(filepath.Join(project, "package.json"), bytes, 0600); err != nil {
			t.Fatal(err)
		}
		runBuildTool(t, base, project, npm, "install", "--offline", "--ignore-scripts", "--no-audit", "--no-fund", "--cache", filepath.Join(base, "npm-cache"))
		runBuildTool(t, base, project, "node", "node_modules/.bin/peerfold-fixture")
		runBuildTool(t, base, project, npm, "ci", "--offline", "--ignore-scripts", "--no-audit", "--no-fund", "--cache", filepath.Join(base, "npm-cache"))
		for i := 0; i < 300; i++ {
			name := filepath.Join("npm-project", "node_modules", "peerfold-fixture", fmt.Sprintf("f%03d.js", i))
			got, err := os.ReadFile(filepath.Join(root, name))
			if err != nil || string(got) != "module.exports=1\n" {
				t.Fatalf("installed file %s: %q %v", name, got, err)
			}
		}
		runBuildTool(t, base, project, "node", "node_modules/.bin/peerfold-fixture")
	})
	t.Run("maven-clean-package-and-incremental", func(t *testing.T) {
		mvn, err := exec.LookPath("mvn")
		if err != nil {
			t.Fatal(err)
		}
		project := filepath.Join(remote, "maven-project")
		src := filepath.Join(project, "src", "main", "java")
		if err := os.MkdirAll(src, 0700); err != nil {
			t.Fatal(err)
		}
		pom := "<project><modelVersion>4.0.0</modelVersion><groupId>test.peerfold</groupId><artifactId>fixture</artifactId><version>1.0</version><properties><maven.compiler.source>17</maven.compiler.source><maven.compiler.target>17</maven.compiler.target></properties></project>"
		if err := os.WriteFile(filepath.Join(project, "pom.xml"), []byte(pom), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, "Main.java"), []byte("public class Main { public static void main(String[] args) { System.out.println(42); } }"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, goals := range [][]string{{"clean", "package"}, {"package"}} {
			args := append([]string{"-B", "-ntp", "-Dmaven.repo.local=" + filepath.Join(base, "maven-repo")}, goals...)
			runBuildTool(t, base, project, mvn, args...)
		}
		if _, err := os.Stat(filepath.Join(root, "maven-project", "target", "fixture-1.0.jar")); err != nil {
			t.Fatal(err)
		}
		runBuildTool(t, base, project, "java", "-cp", "target/fixture-1.0.jar", "Main")
		data, err := os.ReadFile(filepath.Join(root, "maven-project", "target", "classes", "Main.class"))
		if err != nil || len(data) < 4 || string(data[:4]) != "\xca\xfe\xba\xbe" {
			t.Fatalf("invalid compiled class: %v", err)
		}
	})
}

func runBuildTool(t *testing.T, base, dir, name string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 3 * time.Second
	started := time.Now()
	output, err := cmd.CombinedOutput()
	logName := strings.ReplaceAll(t.Name(), "/", "-") + "-" + filepath.Base(name) + fmt.Sprintf("-%d.log", started.UnixNano())
	_ = os.WriteFile(filepath.Join(base, logName), output, 0600)
	t.Logf("%s %v: %s (%v)", name, args, time.Since(started), err)
	if err != nil {
		t.Fatalf("build command failed: %v\n%s", err, output)
	}
}
