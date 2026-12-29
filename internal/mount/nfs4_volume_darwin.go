package mount

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"golang.org/x/sys/unix"
)

// Inspect the kernel's cached mount table without issuing any NFS requests.
func lookupNFS(point string) (*unix.Statfs_t, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	entries := make([]unix.Statfs_t, n+8)
	n, err = unix.Getfsstat(entries, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	for i := range entries[:n] {
		st := &entries[i]
		if unix.ByteSliceToString(st.Mntonname[:]) == point && unix.ByteSliceToString(st.Fstypename[:]) == "nfs" {
			return st, nil
		}
	}
	return nil, nil
}

func nfsMountID(point, socket string) (unix.Fsid, bool, error) {
	st, err := lookupNFS(point)
	if st == nil || (socket != "" && unix.ByteSliceToString(st.Mntfromname[:]) != "<"+socket+">:/") {
		return unix.Fsid{}, false, err
	}
	return st.Fsid, true, nil
}

// Match exactly the private socket layout created by runPlatform. A network
// share, another user's mount, or an unrecognised local source is never ours.
var peerfoldSource = regexp.MustCompile("^<(/private/tmp/peerfold-nfs-[0-9]{1,10}/s)>:/$")

func peerfoldSocket(st *unix.Statfs_t) string {
	if st.Owner != uint32(os.Geteuid()) || unix.ByteSliceToString(st.Fstypename[:]) != "nfs" {
		return ""
	}
	match := peerfoldSource.FindStringSubmatch(unix.ByteSliceToString(st.Mntfromname[:]))
	if match == nil {
		return ""
	}
	return match[1]
}

// A normal shutdown removes the socket. SIGKILL can leave a socket inode
// behind. Only a missing endpoint or a refused connection proves it is dead.
func deadNFSSocket(socket string) bool {
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Dir(socket), &st); err != nil {
		return errors.Is(err, unix.ENOENT)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 {
		return false
	}
	if err := unix.Lstat(socket, &st); err != nil {
		return errors.Is(err, unix.ENOENT)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != uint32(os.Geteuid()) {
		return false
	}
	conn, err := net.DialTimeout("unix", socket, 500*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		return false
	}
	return errors.Is(err, unix.ECONNREFUSED) || errors.Is(err, unix.ENOENT)
}

func checkExistingMount(path string, starting bool) error {
	if !filepath.IsAbs(path) {
		return nil
	}
	point := filepath.Clean(path)
	// Resolve aliases such as /var without ever opening the mounted leaf.
	if parent, err := filepath.EvalSymlinks(filepath.Dir(point)); err == nil {
		point = filepath.Join(parent, filepath.Base(point))
	}
	st, err := lookupNFS(point)
	if st == nil {
		return err
	}
	socket := peerfoldSocket(st)
	if !starting || socket == "" || !deadNFSSocket(socket) {
		return fmt.Errorf("挂载目录已有 NFS 磁盘，请先卸载或选择其他目录：%s", point)
	}
	log.Printf("mount: detaching stale Peerfold volume %s", point)
	return detachNFS(point, socket, st.Fsid, nil)
}

// A nil flush means the server is already gone. Skip the ordinary unmount
// in that case, since it may wait for the dead server to respond.
func detachNFS(point, socket string, id unix.Fsid, flush func()) error {
	current, ok, err := nfsMountID(point, socket)
	if err != nil || !ok || current != id {
		return err
	}
	if flush != nil {
		err = unix.Unmount(point, unix.MNT_NOBLOCK)
		if err == nil {
			return nil
		}
		if !errors.Is(err, unix.EBUSY) {
			return fmt.Errorf("无法卸载 %s: %w", point, err)
		}
		flush()
		log.Printf("mount: volume busy, detaching %s after flush", point)
		current, ok, err = nfsMountID(point, socket)
		if err != nil || !ok || current != id {
			return err
		}
	}
	// Do not make macOS wait for an unresponsive NFS server.
	err = unix.Unmount(point, unix.MNT_FORCE|unix.MNT_NOBLOCK)
	current, ok, checkErr := nfsMountID(point, socket)
	if checkErr != nil {
		return checkErr
	}
	if !ok || current != id {
		return nil
	}
	if err == nil {
		err = errors.New("磁盘仍处于挂载状态")
	}
	return fmt.Errorf("无法卸载 %s，请关闭占用该磁盘的文件和终端后重试: %w", point, err)
}
