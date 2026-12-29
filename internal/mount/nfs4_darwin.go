package mount

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	nfs "github.com/willscott/go-nfs"

	"golang.org/x/sys/unix"
)

func CheckDriver() error {
	for _, cmd := range []string{"/sbin/mount_nfs", "/sbin/umount"} {
		if _, err := exec.LookPath(cmd); err != nil {
			return fmt.Errorf("macOS NFSv4: %w", err)
		}
	}
	return nil
}

// AUTH_SYS is trusted only on the private Unix socket. macOS may send kernel
// requests as root. Reject access by other users of the mounted directory.
type localNFSHandler struct {
	nfs.Handler
	uid uint32
}

func (h localNFSHandler) AllowNFS4(flavor uint32, b []byte) bool {
	if flavor != 1 || len(b) < 20 {
		return false
	}
	length := binary.BigEndian.Uint32(b[4:8])
	if length > 255 {
		return false
	}
	i := 8 + int((length+3)&^3)
	if i+12 > len(b) {
		return false
	}
	uid := binary.BigEndian.Uint32(b[i:])
	groups := binary.BigEndian.Uint32(b[i+8:])
	return groups <= 16 && len(b) == i+12+int(groups)*4 && (uid == 0 || uid == h.uid)
}

// Avoid blocking on a dead NFS connection during teardown. Match the FSID
// before detaching so an external unmount and remount cannot target a new disk.
func nfsMountID(point string, socket string) (unix.Fsid, bool, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return unix.Fsid{}, false, err
	}
	entries := make([]unix.Statfs_t, n+8)
	n, err = unix.Getfsstat(entries, unix.MNT_NOWAIT)
	if err != nil {
		return unix.Fsid{}, false, err
	}
	for _, st := range entries[:n] {
		if unix.ByteSliceToString(st.Mntonname[:]) == point && unix.ByteSliceToString(st.Fstypename[:]) == "nfs" {
			if socket != "" && unix.ByteSliceToString(st.Mntfromname[:]) != "<"+socket+">:/" {
				return unix.Fsid{}, false, nil
			}
			return st.Fsid, true, nil
		}
	}
	return unix.Fsid{}, false, nil
}
func (r *Runner) runPlatform(ctx context.Context) (result error) {
	m := New(r.Caller, r.Opts)
	defer func() { m.StopWatch(); m.FlushAll(); _ = m.Close(); log.Printf("mount: NFSv4 IO %+v", m.IOStats()) }()
	fs := &nfsFS{m: m, versions: make(map[string]nfsVersion)}
	handles := newNFSHandles(fs, 65536)
	m.SetHooks(Hooks{OwnerMove: handles.move, InvalidatePath: fs.changed, GiveUp: func() { log.Print("mount: NFSv4 session ended, detaching volume") }})
	if err := syncInitialMetadata(ctx, m); err != nil {
		return err
	}
	m.StartWatch()
	dir, err := os.MkdirTemp("/private/tmp", "peerfold-nfs-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	handler := localNFSHandler{handles, uint32(os.Geteuid())}
	// macOS multiplexes the entire mount on one socket. A slow READ must
	// leave room for independent requests, including path lookups.
	srv := &nfs.Server{Handler: handler, ConcurrentHandlers: 4, EnabledNFSVersions: []uint32{4}}
	served := make(chan struct{})
	var serveErr error
	go func() { defer close(served); serveErr = srv.Serve(listener) }()
	defer func() { _ = srv.Close(); <-served }()
	// Keep regular file attributes uncached across atomic replacements. A
	// short directory TTL avoids revalidating every ancestor on each lstat.
	// noatime suppresses implicit SETATTR on read, preserving explicit utimes.
	opts := "nodev,nosuid,nobrowse,noatime,owners,sync,rsize=1048576,wsize=1048576,vers=4.0,proto=ticotsord,port=" + socket + ",sec=sys,nocallback,acregmin=0,acregmax=0,acdirmin=1,acdirmax=1,nonegnamecache,soft,locks,retrycnt=0,timeo=50,retrans=2"
	start, cancel := context.WithTimeout(ctx, 25*time.Second)
	out, err := exec.CommandContext(start, "/sbin/mount_nfs", "-o", opts, ":/", r.Mount).CombinedOutput()
	cancel()
	id, mounted, statErr := nfsMountID(r.Mount, socket)
	if !mounted {
		if cause := errors.Join(err, statErr); cause != nil {
			return fmt.Errorf("mount_nfs %s: %w %s", r.Mount, cause, out)
		}
		return fmt.Errorf("mount_nfs: 未检测到预期挂载 %s", r.Mount)
	}
	defer func() {
		if current, ok, e := nfsMountID(r.Mount, socket); e != nil {
			result = errors.Join(result, e)
			return
		} else if !ok || current != id {
			return
		}
		stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(stop, "/sbin/umount", r.Mount).CombinedOutput(); err != nil {
			result = errors.Join(result, fmt.Errorf("无法卸载 %s: %w %s", r.Mount, err, out))
		}
	}()
	if err != nil {
		return fmt.Errorf("mount_nfs: %w %s", err, out)
	}
	run, cancelRun := context.WithCancel(ctx)
	session := make(chan struct{})
	var sessionErr error
	reconnect := r.ReconnectContext
	if reconnect == nil && r.Reconnect != nil {
		reconnect = func(context.Context) (Caller, error) { return r.Reconnect() }
	}
	go func() { defer close(session); sessionErr = m.RunSession(run, reconnect) }()
	defer func() { cancelRun(); <-session }()
	if r.OnReady != nil {
		r.OnReady()
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-session:
			if errors.Is(sessionErr, context.Canceled) {
				return nil
			}
			return sessionErr
		case <-served:
			return serveErr
		case <-ticker.C:
			if current, ok, e := nfsMountID(r.Mount, socket); e == nil && (!ok || current != id) {
				return nil
			}
		}
	}
}
