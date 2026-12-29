package mount

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDarwinNFS4BusyUnmount(t *testing.T) {
	requireNFS(t)
	point := filepath.Join(t.TempDir(), "busy drive")
	caller := newFakeCaller()
	caller.addDir("/work")
	stop := mountWithCaller(t, point, caller)
	// A shell with its working directory on the drive pins the volume.
	shell := exec.Command("/bin/sleep", "60")
	shell.Dir = filepath.Join(point, "work")
	if err := shell.Start(); err != nil {
		stop()
		t.Fatal(err)
	}
	defer func() { _ = shell.Process.Kill(); _ = shell.Wait() }()
	stop()
	if _, ok, err := nfsMountID(point, ""); err != nil || ok {
		t.Errorf("busy volume still mounted: %v, %v", ok, err)
		if ok {
			_ = unix.Unmount(point, unix.MNT_FORCE|unix.MNT_NOBLOCK)
		}
	}
	if _, err := os.ReadDir(point); err != nil {
		t.Fatal(err)
	}
}

func TestDarwinPeerfoldSource(t *testing.T) {
	const valid = "</private/tmp/peerfold-nfs-12345/s>:/"
	uid := uint32(os.Geteuid())
	for _, tc := range []struct {
		source, fs string
		owner      uint32
		want       string
	}{
		{valid, "nfs", uid, "/private/tmp/peerfold-nfs-12345/s"},
		{valid, "nfs", uid + 1, ""},
		{valid, "apfs", uid, ""},
		{"server:/private/tmp/peerfold-nfs-12345/s", "nfs", uid, ""},
		{"</private/tmp/peerfold-nfs-other/s>:/", "nfs", uid, ""},
		{"</private/tmp/peerfold-nfs-12345/../s>:/", "nfs", uid, ""},
		{valid + "export", "nfs", uid, ""},
	} {
		st := unix.Statfs_t{Owner: tc.owner}
		copy(st.Mntfromname[:], tc.source)
		copy(st.Fstypename[:], tc.fs)
		if got := peerfoldSocket(&st); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}

func TestDarwinDeadNFSSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/private/tmp", "peerfold-probe-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	if !deadNFSSocket(socket) {
		t.Fatal("missing socket")
	}
	if err := os.WriteFile(socket, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if deadNFSSocket(socket) {
		t.Fatal("ordinary file treated as dead socket")
	}
	if err := os.Remove(socket); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	defer l.Close()
	if deadNFSSocket(socket) {
		t.Fatal("live socket treated as stale")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if !deadNFSSocket(socket) {
		t.Fatal("unserved socket not detected")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if deadNFSSocket(socket) {
		t.Fatal("untrusted socket directory")
	}
}

func TestDarwinNFS4RecoverAfterExit(t *testing.T) {
	requireNFS(t)
	const childPoint = "PEERFOLD_TEST_CRASH_MOUNT"
	if point := os.Getenv(childPoint); point != "" {
		caller := newFakeCaller()
		caller.addDir("/before")
		// Bypass deferred cleanup, as if the mount process had been killed.
		r := Runner{Mount: point, Caller: caller, Opts: DefaultOptions(), OnReady: func() { os.Exit(23) }}
		t.Fatal(r.Run(t.Context()))
	}
	for _, mode := range []string{"missing", "refused"} {
		t.Run(mode, func(t *testing.T) {
			point := filepath.Join(t.TempDir(), "stale drive")
			child := exec.Command(os.Args[0], "-test.run=^TestDarwinNFS4RecoverAfterExit$")
			child.Env = append(os.Environ(), childPoint+"="+point)
			out, err := child.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 23 {
				t.Fatalf("child: %v %s", err, out)
			}
			st, err := lookupNFS(point)
			if err != nil || st == nil {
				t.Fatalf("missing test mount: %v", err)
			}
			socket := peerfoldSocket(st)
			if socket == "" {
				t.Fatalf("unrecognised test mount: %s uid %d", unix.ByteSliceToString(st.Mntfromname[:]), st.Owner)
			}
			cleanup := func() { _ = os.Remove(socket); _ = os.Remove(filepath.Dir(socket)) }
			defer cleanup()
			defer func() {
				if _, ok, _ := nfsMountID(point, socket); ok {
					_ = unix.Unmount(point, unix.MNT_FORCE|unix.MNT_NOBLOCK)
				}
			}()
			if mode == "missing" {
				cleanup()
			}
			if _, err := ValidateMountPoint(point); err == nil {
				t.Fatal("validation accepted a mounted directory")
			}
			if _, ok, _ := nfsMountID(point, socket); !ok {
				t.Fatal("validation detached volume")
			}
			caller := newFakeCaller()
			caller.addDir("/after")
			stop := mountWithCaller(t, point, caller)
			defer stop()
			// Late teardown of the original mount must leave the new drive alone.
			if err := detachNFS(point, socket, st.Fsid, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := MountPointForStart(point); err == nil {
				t.Fatal("second start accepted a live volume")
			}
			if _, err := os.Stat(filepath.Join(point, "after")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
