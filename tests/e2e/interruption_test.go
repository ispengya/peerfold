package e2e

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/viewer"
)

const interruptedPath = "/owner/S/file"

func interruptedDraft() []byte { return bytes.Repeat([]byte("draft\x00"), 512<<10) }

// Stop between two real data frames, or after durable publication but
// before the VFS receives its acknowledgement. Neither point uses a timer.
type interruptCaller struct {
	commitCaller
	phase string
	stop  func()
}

type interruptReader struct {
	io.Reader
	stop func()
	sent bool
}

func (r *interruptReader) Read(p []byte) (int, error) {
	if r.sent && r.stop != nil {
		r.stop()
		r.stop = nil
	}
	n, err := r.Reader.Read(p)
	r.sent = n > 0
	return n, err
}

func (c *interruptCaller) Commit(p string, r io.Reader, id proto.CommitID, mode string, patch *proto.PatchRange) (proto.NodeJSON, bool, error) {
	if c.phase == "upload" {
		r = &interruptReader{Reader: r, stop: c.stop}
	}
	ack, handled, err := c.commitCaller.Commit(p, r, id, mode, patch)
	if c.phase == "ack" && handled && err == nil {
		c.stop()
		return proto.NodeJSON{}, true, io.ErrUnexpectedEOF
	}
	return ack, handled, err
}

func interruptedMount(t *testing.T, addr, dir, phase string, stop func()) *mount.Mount {
	t.Helper()
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	c := &interruptCaller{mount.NewPooledViewerCaller(v, 2).(commitCaller), phase, stop}
	opts := mount.DefaultOptions()
	opts.RecoveryDir = dir
	m := mount.New(c, opts)
	if err := m.SyncMetadata(); err != nil {
		m.Close()
		t.Fatal(err)
	}
	return m
}

func interruptedSave(t *testing.T, m *mount.Mount) {
	t.Helper()
	fh, code := m.Open(interruptedPath, mount.OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	draft := interruptedDraft()
	if n := m.Write(interruptedPath, draft, 0, fh); n != len(draft) {
		t.Fatal(n)
	}
	syncCode := m.Fsync(interruptedPath, false, fh)
	closeCode := m.Release(interruptedPath, fh)
	if syncCode == 0 || closeCode == 0 {
		t.Fatalf("unconfirmed save: sync=%d close=%d", syncCode, closeCode)
	}
}

// Each case starts only the component being killed in a child process.
// A file rendezvous lets the parent kill that process at a known boundary.
func TestInterruptedPublication(t *testing.T) {
	const env = "PEERFOLD_TEST_INTERRUPT"
	if role := os.Getenv(env); role != "" {
		addr, root, dir := os.Getenv(env+"_ADDR"), os.Getenv(env+"_ROOT"), os.Getenv(env+"_DIR")
		ready := func() {
			if err := os.WriteFile(filepath.Join(dir, "ready"), []byte(addr), 0600); err != nil {
				t.Fatal(err)
			}
			select {}
		}
		switch role {
		case "server":
			_, addr = startServer(t)
		case "owner":
			join(t, addr, "owner", "S="+root)
		case "mount":
			interruptedSave(t, interruptedMount(t, addr, dir, os.Getenv(env+"_PHASE"), ready))
			t.Fatal("did not interrupt")
		default:
			t.Fatal(role)
		}
		ready()
	}
	for _, phase := range []string{"upload", "ack"} {
		for _, role := range []string{"mount", "owner", "server"} {
			t.Run(phase+"/"+role, func(t *testing.T) {
				dir := t.TempDir()
				root := share(t, "S", map[string]string{"file": "original"})
				var addr string
				if role != "server" {
					_, addr = startServer(t)
				}
				if role == "mount" {
					join(t, addr, "owner", "S="+root)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInterruptedPublication$")
				cmd.Env = append(os.Environ(), env+"="+role, env+"_ADDR="+addr, env+"_ROOT="+root, env+"_DIR="+dir, env+"_PHASE="+phase)
				cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if cmd.ProcessState == nil {
						cancel()
						_ = cmd.Wait()
					}
				}()
				var ready []byte
				waitFor(t, "child ready", func() bool { ready, _ = os.ReadFile(filepath.Join(dir, "ready")); return len(ready) > 0 })
				killed := false
				stop := func() {
					if err := cmd.Process.Kill(); err != nil {
						t.Fatal(err)
					}
					if err := cmd.Wait(); err == nil || ctx.Err() != nil {
						t.Fatalf("child exit %v context %v", err, ctx.Err())
					}
					killed = true
				}
				if role == "mount" {
					stop()
				} else {
					if role == "server" {
						addr = string(ready)
						join(t, addr, "owner", "S="+root)
					}
					m := interruptedMount(t, addr, dir, phase, stop)
					defer m.Close()
					interruptedSave(t, m)
				}
				if !killed {
					t.Fatal("missed interruption point")
				}
				want := []byte("original")
				if phase == "ack" {
					want = interruptedDraft()
				}
				verifyBytes(t, filepath.Join(root, "file"), want)
				// Start with a new server and owner session, then make a newer edit
				// before a second restart. Neither restart may publish a pending draft.
				_, fresh := startServer(t)
				join(t, fresh, "owner", "S="+root)
				for i := 0; i < 2; i++ {
					if i == 1 {
						want = []byte("newer external edit")
						if err := os.WriteFile(filepath.Join(root, "file"), want, 0600); err != nil {
							t.Fatal(err)
						}
					}
					m := interruptedMount(t, fresh, dir, "", nil)
					m.Close()
					verifyBytes(t, filepath.Join(root, "file"), want)
					copies, err := filepath.Glob(filepath.Join(dir, "unsaved-*", "content"))
					if err != nil || len(copies) != 1 {
						t.Fatalf("copies %v: %v", copies, err)
					}
					verifyBytes(t, copies[0], interruptedDraft())
				}
			})
		}
	}
}

func verifyBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%s: got %d bytes, want %d, err=%v", path, len(got), len(want), err)
	}
}
