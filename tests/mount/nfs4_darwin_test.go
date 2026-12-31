package mount

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
)

func requireNFS(t *testing.T) {
	t.Helper()
	if os.Getenv("PEERFOLD_E2E_NFS4") != "1" {
		t.Skip("run tests/nfs4/run.sh for real mounts")
	}
}
func mountNFS(t *testing.T, addr, point string) func() {
	t.Helper()
	v, err := viewer.DialMount(addr, "nfs4", point)
	if err != nil {
		t.Fatal(err)
	}
	return mountWithCaller(t, point, NewPooledViewerCaller(v, 4))
}

func mountWithCaller(t *testing.T, point string, caller Caller) func() {
	t.Helper()
	ready := make(chan struct{})
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	r := Runner{Mount: point, Caller: caller, Opts: DefaultOptions(), OnReady: func() { close(ready) }}
	go func() { done <- r.Run(ctx) }()
	select {
	case err := <-done:
		cancel()
		t.Fatalf("mount: %v", err)
	case <-ready:
	case <-time.After(40 * time.Second):
		cancel()
		t.Fatal("startup timeout")
	}
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(20 * time.Second):
			t.Error("unmount timeout")
		}
	}
}

type delayedReadCaller struct {
	blockMetadata bool
	*viewerCaller
	started, resume chan struct{}
	once            sync.Once
}

func (c *delayedReadCaller) ReadStamped(path string, off int64, n int) ([]byte, string, error) {
	if !c.blockMetadata && filepath.Base(path) == "slow" {
		c.once.Do(func() { close(c.started) })
		<-c.resume
	}
	return c.viewerCaller.ReadStamped(path, off, n)
}

// Keep the two failure injection points independent even when small files
// would normally arrive in the OPEN reply.
func (c *delayedReadCaller) OpenMetadata(path string, _ node.Node, _ bool) (node.OpenResult, error) {
	n, err := c.Metadata(path)
	return node.OpenResult{Node: n}, err
}

func (c *delayedReadCaller) Metadata(path string) (node.Node, error) {
	if c.blockMetadata && filepath.Base(path) == "slow" {
		c.once.Do(func() { close(c.started) })
		<-c.resume
	}
	return c.viewerCaller.Metadata(path)
}

func TestDarwinNFS4IndependentReads(t *testing.T) {
	t.Run("read", func(t *testing.T) { checkIndependentRead(t, false) })
	t.Run("open", func(t *testing.T) { checkIndependentRead(t, true) })
}

func checkIndependentRead(t *testing.T, blockMetadata bool) {
	requireNFS(t)
	root, point := t.TempDir(), filepath.Join(t.TempDir(), "mount")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"a/slow", "b/fast"} {
		must(os.Mkdir(filepath.Join(root, filepath.Dir(p)), 0700))
		must(os.WriteFile(filepath.Join(root, p), []byte(p), 0600))
	}
	s := server.New("127.0.0.1:0")
	must(s.Err())
	go s.Serve()
	defer s.Close()
	addr := s.Addr().String()
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	must(err)
	owner, err := client.Dial(client.Options{Server: addr, Name: "owner", Shares: sh})
	must(err)
	defer owner.Close()
	must(owner.UploadTree())
	v, err := viewer.DialMount(addr, "reads", point)
	must(err)
	c := &delayedReadCaller{blockMetadata: blockMetadata, viewerCaller: NewPooledViewerCaller(v, 4).(*viewerCaller), started: make(chan struct{}), resume: make(chan struct{})}
	stop := mountWithCaller(t, point, c)
	defer stop()
	resume := sync.OnceFunc(func() { close(c.resume) })
	defer resume()
	read := func(p string) <-chan bool {
		done := make(chan bool, 1)
		go func() {
			b, err := os.ReadFile(filepath.Join(point, "owner/S", p))
			done <- err == nil && string(b) == p
		}()
		return done
	}
	slow := read("a/slow")
	select {
	case <-c.started:
	case <-time.After(3 * time.Second):
		t.Fatal("slow request never arrived")
	}
	select {
	case ok := <-read("b/fast"):
		if !ok {
			t.Fatal("independent read failed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("independent read blocked behind slow read")
	}
	if blockMetadata {
		if <-slow {
			t.Fatal("timed out OPEN reported success")
		}
		resume()
		return
	}
	resume()
	if !<-slow {
		t.Fatal("slow request failed")
	}
}

func TestDarwinNFS4WriteAndReconnect(t *testing.T) {
	requireNFS(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base, err := os.MkdirTemp("/private/tmp", "peerfold-nfs-test-")
	must(err)
	root, point := filepath.Join(base, "src"), filepath.Join(base, "drive with spaces")
	must(os.Mkdir(root, 0700))
	s := server.New("127.0.0.1:0")
	if s.Addr() == nil {
		t.Fatal("bind")
	}
	go s.Serve()
	defer s.Close()
	addr := s.Addr().String()
	shares, err := client.NewShares([]string{"S=" + root}, nil)
	must(err)
	owner, err := client.Dial(client.Options{Server: addr, Name: "owner", Shares: shares})
	must(err)
	defer owner.Close()
	watch, err := owner.StartSync()
	must(err)
	defer watch.Close()
	v, err := viewer.DialMount(addr, "laptop", point)
	must(err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	online := make(chan struct{}, 1)
	retry := make(chan struct{}, 1)
	resume := make(chan struct{})
	opts := DefaultOptions()
	opts.GiveUpAfter = 10 * time.Second
	opts.OnConnectionState = func(phase string, err error) {
		switch phase {
		case "reconnecting":
			retry <- struct{}{}
		case "connected":
			online <- struct{}{}
		}
	}
	r := Runner{Mount: point, Caller: NewPooledViewerCaller(v, 4), Opts: opts, OnReady: func() { close(ready) }, ReconnectContext: func(ctx context.Context) (Caller, error) {
		select {
		case <-resume:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		fresh, err := viewer.DialMountContext(ctx, addr, "laptop", point, viewer.DialConfig{})
		if err != nil {
			return nil, err
		}
		return NewPooledViewerCaller(fresh, 4), nil
	}}
	go func() { done <- r.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			must(err)
		case <-time.After(20 * time.Second):
			t.Fatal("unmount timeout")
		}
		if _, ok, err := nfsMountID(point, ""); err != nil || ok {
			t.Fatal("volume left mounted", err)
		}
		os.RemoveAll(base)
	}()
	await := func(ch chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case err := <-done:
			done <- err
			t.Fatal("early exit", err)
		case <-time.After(15 * time.Second):
			t.Fatal("phase timeout")
		}
	}
	await(ready)
	remote := filepath.Join(point, "owner", "S")
	name := filepath.Join(remote, "多段 写入")
	local := filepath.Join(root, filepath.Base(name))
	verify := func(p string, want []byte) {
		t.Helper()
		got, err := os.ReadFile(p)
		must(err)
		if !bytes.Equal(got, want) {
			t.Fatalf("%s got %d bytes, want %d", p, len(got), len(want))
		}
	}
	data := bytes.Repeat([]byte("abcdef123456"), 96000)
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0644)
	must(err)
	_, err = f.Write(data)
	must(err)
	must(f.Sync())
	verify(local, data)
	if _, err := os.Stat(filepath.Join(root, "._"+filepath.Base(name))); !os.IsNotExist(err) {
		t.Fatalf("AppleDouble sidecar: %v", err)
	}
	_, err = f.WriteAt([]byte("PATCH"), 12345)
	must(err)
	copy(data[12345:], "PATCH")
	must(f.Sync())
	verify(local, data)
	must(f.Truncate(54321))
	data = data[:54321]
	_, err = f.WriteAt([]byte("end"), 54318)
	must(err)
	copy(data[54318:], "end")
	must(f.Close())
	verify(local, data)
	verify(name, data)
	must(os.Chmod(name, 0755))
	st, err := os.Stat(local)
	must(err)
	if st.Mode()&0100 == 0 {
		t.Fatal("lost execute bit")
	}
	must(os.WriteFile(name+".tmp", []byte("edited"), 0644))
	must(os.Rename(name+".tmp", name))
	verify(name, []byte("edited"))
	verify(local, []byte("edited"))
	if err := os.Symlink("../../outside", name+".escape"); err == nil {
		t.Fatal("symlink escaped share")
	}
	must(v.Close())
	await(retry)
	must(os.WriteFile(local, []byte("remote"), 0644))
	close(resume)
	await(online)
	verify(name, []byte("remote"))
	must(os.WriteFile(name, []byte("back"), 0644))
	verify(local, []byte("back"))
	must(os.Remove(name))
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Fatal("owner file not removed", err)
	}
	must(exec.Command("/sbin/umount", point).Run())
	select {
	case err := <-done:
		done <- err
		must(err)
	case <-time.After(5 * time.Second):
		t.Fatal("external unmount not detected")
	}
}

// Alternate the active mount between batches without waiting for watch
// delivery. Each close must be visible on disk and after the next handoff.
func TestDarwinNFS4AlternatingEditors(t *testing.T) {
	requireNFS(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	const count = 50
	names := make([]string, count)
	for i := range names {
		names[i] = fmt.Sprintf("file%03d.txt", i)
		must(os.WriteFile(filepath.Join(root, names[i]), []byte("start\n"), 0600))
	}
	s := server.New("127.0.0.1:0")
	if s.Addr() == nil {
		t.Fatal("bind")
	}
	go s.Serve()
	defer s.Close()
	addr := s.Addr().String()
	shares, err := client.NewShares([]string{"S=" + root}, nil)
	must(err)
	owner, err := client.Dial(client.Options{Server: addr, Name: "owner", Shares: shares})
	must(err)
	defer owner.Close()
	watch, err := owner.StartSync()
	must(err)
	defer watch.Close()
	base := t.TempDir()
	check := func(p, want string) {
		t.Helper()
		data, err := os.ReadFile(p)
		must(err)
		if string(data) != want {
			t.Fatalf("%s: got %q want %q", p, data, want)
		}
	}
	want := "start\n"
	for turn, label := range []string{"first", "second", "first", "second", "first"} {
		func() {
			point := filepath.Join(base, label)
			v, err := viewer.DialMount(addr, label, point)
			must(err)
			stop := mountWithCaller(t, point, NewPooledViewerCaller(v, 4))
			defer stop()
			remote := filepath.Join(point, "owner", "S")
			writer := remote
			if turn == 2 {
				writer = root
			}
			line := fmt.Sprintf("turn %d\n", turn)
			for _, name := range names {
				p := filepath.Join(writer, name)
				check(p, want)
				if turn%2 == 0 {
					f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0600)
					must(err)
					_, err = f.WriteString(line)
					closeErr := f.Close()
					must(err)
					must(closeErr)
				} else {
					must(os.WriteFile(p+".tmp", []byte(want+line), 0600))
					must(os.Rename(p+".tmp", p))
				}
				for _, dir := range []string{root, remote} {
					check(filepath.Join(dir, name), want+line)
				}
			}
			want += line
		}()
	}
}
