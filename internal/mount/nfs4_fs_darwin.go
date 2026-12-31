package mount

import (
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/ispengya/peerfold/internal/proto"
	nfsfile "github.com/willscott/go-nfs/file"
)

type nfsFS struct {
	m                    *Mount
	mu                   sync.Mutex
	versions             map[string]nfsVersion
	epoch, seq, snapshot uint64
}

type nfsVersion struct {
	id   uint64
	stat Stat
}

// Events include the parent. Its membership may change without a new stat
// for the directory. Return a distinct change ID even for preserved mtimes.
func (fs *nfsFS) changed(p string) bool {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.seq++
	if len(fs.versions) >= 65536 {
		clear(fs.versions)
		fs.epoch = fs.seq
	}
	fs.versions[p] = nfsVersion{id: fs.seq}
	fs.versions[path.Dir(p)] = nfsVersion{id: fs.seq}
	return true
}

type nfsInfo struct {
	name    string
	st      Stat
	version uint64
}

func (i nfsInfo) Name() string { return i.name }
func (i nfsInfo) Size() int64  { return i.st.Size }
func (i nfsInfo) Mode() os.FileMode {
	mode := os.FileMode(i.st.Mode & 0777)
	switch i.st.Mode & modeTypeMask {
	case modeDir:
		mode |= os.ModeDir
	case 0120000:
		mode |= os.ModeSymlink
	}
	return mode
}
func (i nfsInfo) IsDir() bool           { return i.Mode().IsDir() }
func (i nfsInfo) ModTime() time.Time    { return time.Unix(0, i.st.Mtime) }
func (i nfsInfo) ChangeTime() time.Time { return time.Unix(0, i.st.Ctime) }
func (i nfsInfo) ChangeID() uint64      { return i.version }
func (i nfsInfo) Sys() any {
	// go-nfs accepts its own attributes directly. Its syscall.Stat_t
	// fallback calls Sys twice and converts the result back to FileInfo.
	return &nfsfile.FileInfo{Fileid: i.st.DriverIno, UID: i.st.Uid, GID: i.st.Gid, Nlink: uint32(uint16(i.st.Nlink))}
}
func (fs *nfsFS) info(p string, st Stat) nfsInfo {
	// Windows has no POSIX uid/gid. Use the mounting user's identity only
	// for explicitly marked nodes; Unix root-owned files keep uid/gid zero.
	if st.NoUnixOwner {
		st.Uid, st.Gid = uint32(os.Geteuid()), uint32(os.Getegid())
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if snapshot := fs.m.IOStats().MetadataSnapshots; snapshot != fs.snapshot {
		fs.snapshot = snapshot
		fs.seq++
		fs.epoch = fs.seq
	}
	// Detect local commits immediately and keep each distinct stat paired
	// with its own change token even when watch delivery races GETATTR.
	v := fs.versions[p]
	if v.stat != st {
		fs.seq++
		if len(fs.versions) >= 65536 {
			clear(fs.versions)
			fs.epoch = fs.seq
		}
		v = nfsVersion{fs.seq, st}
		fs.versions[p] = v
	}
	return nfsInfo{path.Base(p), st, max(fs.epoch, v.id)}
}
func (fs *nfsFS) Join(elem ...string) string {
	if len(elem) == 0 {
		return "/"
	}
	// Handles contain individual names. Keep the original normalization
	// for callers supplying paths, empty names or relative components.
	size := len(elem)
	for _, name := range elem {
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
			return path.Join("/", path.Join(elem...))
		}
		size += len(name)
	}
	var p strings.Builder
	p.Grow(size)
	for _, name := range elem {
		p.WriteByte('/')
		p.WriteString(name)
	}
	return p.String()
}
func (fs *nfsFS) Root() string                   { return "/" }
func (fs *nfsFS) Capabilities() billy.Capability { return billy.ReadCapability | billy.WriteCapability }
func (fs *nfsFS) Lstat(p string) (os.FileInfo, error) {
	var st Stat
	if c := fs.m.Getattr(p, &st, 0); c != 0 {
		return nil, syscall.Errno(-c)
	}
	return fs.info(p, st), nil
}
func (fs *nfsFS) Stat(p string) (os.FileInfo, error) { return fs.Lstat(p) }
func (fs *nfsFS) ReadDir(p string) ([]os.FileInfo, error) {
	var out []os.FileInfo
	c := fs.m.Readdir(p, func(name string, st *Stat, _ int64) bool {
		if st != nil {
			out = append(out, fs.info(path.Join(p, name), *st))
		}
		return true
	}, 0, 0)
	if c != 0 {
		return nil, syscall.Errno(-c)
	}
	return out, nil
}
func (fs *nfsFS) RevalidateOpen(p string) error     { return nfsError(fs.m.RevalidateNFSOpen(p)) }
func (fs *nfsFS) Link(a, b string) error            { return nfsError(fs.m.Link(a, b)) }
func (fs *nfsFS) Open(p string) (billy.File, error) { return fs.OpenFile(p, os.O_RDONLY, 0) }
func (fs *nfsFS) OpenFile(p string, flags int, mode os.FileMode) (billy.File, error) {
	var fh uint64
	var code int
	switch {
	case flags&os.O_CREATE != 0:
		// macOS falls back to AppleDouble when named attributes are absent.
		// Refuse new sidecars so writes do not litter shared repositories.
		if strings.HasPrefix(path.Base(p), "._") {
			if _, err := fs.Lstat(p); err == syscall.ENOENT {
				return nil, syscall.EACCES
			}
		}
		fh, code = fs.m.CreateWithFlags(p, uint32(mode.Perm()), OReadWrite, flags&os.O_EXCL != 0)
	case flags == os.O_WRONLY:
		fh, code = fs.m.OpenForTruncate(p)
	case flags&(os.O_WRONLY|os.O_RDWR) != 0:
		fh, code = fs.m.Open(p, OReadWrite)
	default:
		fh, code = fs.m.Open(p, OReadOnly)
	}
	if code != 0 {
		return nil, nfsError(code)
	}
	f := &nfsFile{m: fs.m, p: p, fh: fh}
	if flags&os.O_TRUNC != 0 {
		if err := f.Truncate(0); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}
func nfsError(code int) error {
	if code < 0 {
		return syscall.Errno(-code)
	}
	return nil
}
func (*nfsFS) Chroot(string) (billy.Filesystem, error)     { return nil, syscall.ENOTSUP }
func (*nfsFS) TempFile(string, string) (billy.File, error) { return nil, syscall.ENOTSUP }
func (fs *nfsFS) Create(p string) (billy.File, error) {
	return fs.OpenFile(p, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0666)
}
func (fs *nfsFS) Rename(a, b string) error       { return nfsError(fs.m.Rename(a, b)) }
func (*nfsFS) SupportsSymlinks() bool            { return true }
func (fs *nfsFS) Symlink(target, p string) error { return nfsError(fs.m.Symlink(target, p)) }
func (fs *nfsFS) Readlink(p string) (string, error) {
	c, target := fs.m.Readlink(p)
	return target, nfsError(c)
}
func (fs *nfsFS) Remove(p string) error {
	st, err := fs.Lstat(p)
	if err != nil {
		return err
	}
	if st.IsDir() {
		return nfsError(fs.m.Rmdir(p))
	}
	return nfsError(fs.m.Unlink(p))
}

// CREATE4 supplies one component under an existing parent.
func (fs *nfsFS) MkdirAll(p string, mode os.FileMode) error {
	return nfsError(fs.m.Mkdir(p, uint32(mode.Perm())))
}
func (fs *nfsFS) Chmod(p string, mode os.FileMode) error {
	return nfsError(fs.m.Chmod(p, uint32(mode.Perm()), 0))
}
func (*nfsFS) Chown(string, int, int) error  { return syscall.EPERM }
func (*nfsFS) Lchown(string, int, int) error { return syscall.EPERM }
func (fs *nfsFS) Chtimes(p string, a, b time.Time) error {
	stamp := func(t time.Time) proto.FileTime { return proto.FileTime{Sec: t.Unix(), Nsec: int64(t.Nanosecond())} }
	return nfsError(fs.m.Chtimes(p, stamp(a), stamp(b), 0))
}

var _ billy.Change = (*nfsFS)(nil)

type nfsFile struct {
	m      *Mount
	p      string
	fh     uint64
	offset int64
}

func (f *nfsFile) Name() string { return f.p }
func (f *nfsFile) ReadAt(buf []byte, off int64) (int, error) {
	total := 0
	for total < len(buf) {
		n := f.m.ReadNFS(f.p, buf[total:], off+int64(total), f.fh)
		if n < 0 {
			return total, syscall.Errno(-n)
		}
		if n == 0 {
			return total, io.EOF
		}
		total += n
	}
	return total, nil
}
func (f *nfsFile) Close() error {
	if c := f.m.Release(f.p, f.fh); c != 0 {
		return syscall.Errno(-c)
	}
	return nil
}
func (f *nfsFile) CommittedFileID() uint64 {
	return f.m.CommittedInode(f.fh)
}
func (f *nfsFile) Read(b []byte) (int, error) {
	n, err := f.ReadAt(b, f.offset)
	f.offset += int64(n)
	return n, err
}
func (f *nfsFile) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		off += f.offset
	case io.SeekEnd:
		var st Stat
		if c := f.m.Getattr(f.p, &st, f.fh); c != 0 {
			return 0, nfsError(c)
		}
		off += st.Size
	default:
		return 0, syscall.EINVAL
	}
	if off < 0 {
		return 0, syscall.EINVAL
	}
	f.offset = off
	return off, nil
}
func (f *nfsFile) Write(b []byte) (int, error) {
	n, err := f.WriteAt(b, f.offset)
	f.offset += int64(n)
	return n, err
}

// go-nfs acknowledges FILE_SYNC. Never acknowledge a buffered save.
func (f *nfsFile) WriteAt(b []byte, off int64) (int, error) {
	n := f.m.Write(f.p, b, off, f.fh)
	if n < 0 {
		return 0, nfsError(n)
	}
	return n, nfsError(f.m.Fsync(f.p, false, f.fh))
}
func (f *nfsFile) Truncate(size int64) error {
	if c := f.m.Truncate(f.p, size, f.fh); c != 0 {
		return nfsError(c)
	}
	return nfsError(f.m.Fsync(f.p, false, f.fh))
}
func (*nfsFile) Lock() error   { return syscall.ENOTSUP }
func (*nfsFile) Unlock() error { return syscall.ENOTSUP }
