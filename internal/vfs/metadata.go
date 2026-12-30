package vfs

import (
	"encoding/binary"
	"hash/fnv"
	"log"
	stdpath "path"
	"sort"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

// The type bits, matching cgofuse's S_IFDIR, S_IFREG and S_IFLNK, which are the
// standard POSIX values. They are declared here rather than imported because the
// operation core does not import a FUSE library, and a test asserts they equal
// the octal constants so a typo cannot make directories appear as files.
const (
	modeDir     = 0o040000
	modeRegular = 0o100000
	modeSymlink = 0o120000

	// modeTypeMask covers the type field, which is one field rather than three
	// independent bits and so cannot be tested bit by bit.
	//
	// This trips people up because the numbers are not disjoint bit sets:
	// 0o120000 contains 0o100000, so `mode&modeRegular != 0` is true for a
	// symlink as well as for a regular file. The only sound question is whether
	// `mode&modeTypeMask` equals one particular type exactly, and that is what
	// every test about kinds asks.
	modeTypeMask = modeDir | modeRegular | modeSymlink
)

// Stat carries owner attributes independently of the host driver.
type Stat struct {
	NoUnixOwner bool
	// DriverIno disambiguates owners/volumes. Ino remains the true owner inode.
	DriverIno uint64
	Ino       uint64
	Ctime     int64
	Uid, Gid  uint32
	Mode      uint32
	// OwnerMode retains the original permission bits before the driver widens access.
	OwnerMode uint32
	Size      int64
	Mtime     int64 // Unix nanoseconds, matching node.Node.Mtime.
	Nlink     uint32
}

// Statfs is synthetic. There is no single true capacity for a federation of
// other machines' disks -- the total changes as peers come and go, and no one
// owns the number -- so the figures only have to be self-consistent and non-zero.
//
// A zero Bsize makes some tools divide by zero, and a zero Files makes some
// refuse to write, so the values are deliberately optimistic: reporting a full
// disk when the federation has room would break writes for no reason. The
// figures are also ordered the way a real filesystem orders them -- free does not
// exceed total, and Bavail does not exceed Bfree -- because a tool that reads
// them can reasonably assume that.
type Statfs struct {
	Bsize   uint64
	Blocks  uint64
	Bfree   uint64
	Bavail  uint64
	Files   uint64
	Ffree   uint64
	Namemax uint64
}

// typeBits maps an index kind onto the mode bits that say what the entry is.
//
// The default is the regular-file bit rather than the directory bit: claiming
// something is a directory makes the kernel try to list it, so an unknown kind is
// safer described as a file that will fail to read than as a directory whose
// listing will fail.

func typeBits(kind node.Kind) uint32 {
	switch kind {
	case node.KindDir:
		return modeDir
	case node.KindSymlink:
		return modeSymlink
	default:
		return modeRegular
	}
}

// statFor turns an index entry into a Stat.
//
// Preserve owner execution bits and replace Go FileMode type bits with POSIX
// type bits. Read/write access is widened because the owner authorizes IO.
func statFor(n node.Node) Stat {
	mode := uint32(n.Mode) & 0o7777
	mode |= typeBits(n.Kind)

	// A directory's link count is 2 by convention (its own "." and its parent's
	// entry for it). Files are 1. A zero here makes some tools conclude the
	// filesystem is broken and skip the entry entirely.
	nlink := uint32(1)
	if n.Kind == node.KindFile && n.Nlink > 0 {
		nlink = n.Nlink
	}
	if n.Kind == node.KindDir {
		nlink = 2
	}
	// Git tracks the owner execute bit. Only directories gain traversal bits.
	mode |= 0o666
	if n.Kind == node.KindDir {
		mode |= 0o111
	}
	ino := n.Ino
	if ino == 0 {
		h := fnv.New64a()
		h.Write([]byte(n.Path))
		ino = h.Sum64() | (uint64(1) << 63)
	}
	driverIno := ino
	if n.Ino != 0 {
		h := fnv.New64a()
		owner, _, _ := strings.Cut(strings.TrimPrefix(n.Path, "/"), "/")
		h.Write([]byte(owner))
		var identity [16]byte
		binary.LittleEndian.PutUint64(identity[:8], n.Dev)
		binary.LittleEndian.PutUint64(identity[8:], n.Ino>>32)
		h.Write(identity[:])
		driverIno = (h.Sum64() & 0xffffffff00000000) | (n.Ino & 0xffffffff)
	}
	return Stat{NoUnixOwner: n.NoUnixOwner, OwnerMode: uint32(n.Mode) & 0777, DriverIno: driverIno, Ino: ino, Ctime: n.Ctime, Uid: n.Uid, Gid: n.Gid, Mode: mode, Size: n.Size, Mtime: n.Mtime, Nlink: nlink}
}

// Getattr reports the attributes of one path.
//
// When the path is open, a handle that has been written reports the size it is
// about to have rather than the index's last known size: otherwise a program that
// wrote past the old end sees its own write vanish on the next stat, which is how
// a save that grows a file corrupts it. A clean handle has nothing to say, so the
// index's value is used.
func (m *FS) Getattr(path string, st *Stat, fh uint64) int {
	started := time.Now()
	defer func() {
		// Most getattr calls are answered from the index and are not worth a
		// line each. A slow one is: it is what Explorer's metadata storm looks
		// like on a high-RTT link.
		if d := time.Since(started); d > 100*time.Millisecond {
			log.Printf("mount: getattr %s took=%s", path, d)
		}
	}()
	// A driver may keep passing the name captured at open after a rename.
	if fh != 0 && fh != noHandle {
		m.mu.Lock()
		if h := m.files[fh]; h != nil {
			if h.detached {
				m.mu.Unlock()
				return -EIO
			}
			path = h.path
		}
		m.mu.Unlock()
	}
	// Report the link itself, consistently with Readdir. Rejecting its metadata
	// makes FSKit fail the entire parent enumeration when it revalidates entries.
	n, code := m.lookupEntry(path, true)
	if code != 0 {
		if code == -ENOENT && m.pendingStat(path, fh, st) == 0 {
			return 0
		}
		if body, ok := m.pendingContentSnapshot(path); code == -ENOENT && ok {
			// A pending file may have no index entry yet. Its uploaded body is
			// the truth until the watcher catches up, so a Getattr immediately
			// after Flush reports the length Windows expects rather than ENOENT.
			*st = Stat{Mode: modeRegular | 0o666, Size: int64(len(body)), Mtime: time.Now().UnixNano(), Nlink: 1}
			return 0
		}
		return code
	}

	m.mu.Lock()
	if h, ok := m.handle(fh); ok {
		if h.detached || h.path != path {
			m.mu.Unlock()
			return -EIO
		}
		if h.dirty && h.path == n.Path {
			n.Size = h.size
		}
	}
	m.noteInodeLocked(fh, n.Path)
	m.mu.Unlock()
	*st = statFor(n)
	return 0
}

// Readdir lists one directory.
//
// The two dot entries are synthesised here because the caller's List returns real
// entries only. They are named "." and "..", which is what WinFsp expects from a
// directory enumeration; the host adapter passes the name through unchanged. Their
// stat is nil, which saves a Getattr per entry and is what cgofuse's own examples
// pass.
//
// Nonzero cookies resume a per-open snapshot. Large directories span several
// kernel buffers; repeating the prefix or re-sorting for every buffer makes
// enumeration quadratic. A new enumeration at offset zero refreshes the view.
func (m *FS) Readdir(path string, fill func(name string, st *Stat, off int64) bool, off int64, fh uint64) int {
	if off < 0 {
		return -EINVAL
	}
	n, code := m.lookup(path)
	if code != 0 {
		return code
	}
	if n.Kind != node.KindDir {
		return -ENOTDIR
	}
	var children []node.Node
	loaded := false
	if off > 0 {
		m.mu.Lock()
		if h := m.files[fh]; h != nil && h.detached {
			m.mu.Unlock()
			return -EIO
		} else if h != nil && h.path == path && h.kind == node.KindDir {
			children, loaded = h.directoryEntries, h.directoryLoaded
		}
		m.mu.Unlock()
	}
	if !loaded {
		var err error
		children, _, err = m.listDir(path)
		if err != nil {
			return errnoFor(err)
		}
		// Start the next level of a walk while the caller is still spinning through
		// this one. The wire children are passed rather than the overlaid slice: a
		// pending directory has not reached the owner and cannot be listed yet.
		if len(children) > 0 {
			m.prefetchListingChildren(children)
		}
		children = m.overlayLocalListing(path, children)
		// Sorted so a listing is stable between reads. The index's own order is the
		// server's business and may change without the tree changing, which would
		// make a directory appear to shuffle for no reason the user can see.
		sort.Slice(children, func(i, j int) bool { return children[i].Path < children[j].Path })
		m.mu.Lock()
		if h := m.files[fh]; h != nil && h.detached {
			m.mu.Unlock()
			return -EIO
		} else if h != nil && h.path == path && h.kind == node.KindDir {
			h.directoryEntries, h.directoryLoaded = children, true
		}
		m.mu.Unlock()
	}

	if off == 0 && !fill(".", nil, 1) {
		return 0
	}
	if off <= 1 && !fill("..", nil, 2) {
		return 0
	}
	for i := max(int64(0), off-2); i < int64(len(children)); i++ {
		c := children[i]
		if node.IsGitPath(stdpath.Base(c.Path)) {
			continue
		}
		st := statFor(c)

		if c.Kind == node.KindSymlink {
			// Report the link itself. Opening or traversing it remains refused.
			st.Mode |= modeSymlink
		}
		// The kernel is being handed this child's name and attributes, so the
		// child is recorded as handed out. A listing is where the kernel learns
		// about paths it will go on to stat, and invalidating only what was
		// explicitly statted would leave every name discovered through a listing
		// cached across the whole outage.
		m.noteInode(fh, c.Path)
		if !fill(stdpath.Base(c.Path), &st, i+3) {
			// The callback returns false when the kernel's buffer is full. That
			// is not an error and the rest of the listing is not lost: the kernel
			// asks again.
			return 0
		}
	}
	m.noteInode(fh, n.Path)
	return 0
}

// overlayLocalListing applies this mount's own pending creations and tombstones
// to a directory listing.
//
// The server's index is updated by the owner's watcher, so a name this mount
// just created or deleted can still be absent from (or present in) the listing
// for one round trip. lookup already covers the exact path through
// pendingPaths and the event table; this is the directory-wide counterpart, so
// a listing never contradicts what the caller just did.
func (m *FS) overlayLocalListing(dir string, children []node.Node) []node.Node {
	m.mu.Lock()
	defer m.mu.Unlock()

	// listDir returns a private slice. Compact it in place. Only pending
	// creations need a membership check, even in a very large directory.
	if len(m.events) == 0 && len(m.pendingPaths) == 0 {
		return children
	}
	var present map[string]bool
	if len(m.pendingPaths) > 0 {
		present = make(map[string]bool, len(m.pendingPaths))
	}
	out := children[:0]
	for _, c := range children {
		if ev, ok := m.events[c.Path]; ok {
			if ev.Kind == node.KindDeleted {
				continue
			}
			c = ev
		}
		out = append(out, c)
		if present != nil {
			if _, pending := m.pendingPaths[c.Path]; pending {
				present[c.Path] = true
			}
		}
	}
	for p, kind := range m.pendingPaths {
		if present[p] {
			continue
		}
		parent, _, err := SplitParent(p)
		if err != nil || parent != dir {
			continue
		}
		n := node.Node{Path: p, Kind: kind, Mode: 0o666, Mtime: time.Now().UnixNano()}
		if event, ok := m.events[p]; ok && event.Kind != node.KindDeleted {
			n = event
		}
		n.Size = m.pendingUploaded[p]
		if body, ok := m.pendingContent[p]; ok {
			n.Size = int64(len(body))
		}
		out = append(out, n)
	}
	return out
}

// Statfs reports invented figures for the whole federation.
//
// The path is still resolved, so a tool asking about a directory that does not
// exist is told ENOENT rather than handed numbers. The numbers themselves do not
// depend on the path: they describe one federation, and every point in the mount
// sees the same one.
//
// A disconnected mount still answers, and that is deliberate rather than an
// oversight. The figures are constants; there is no wire call to fail, and no
// answer here can be stale in a way that matters. The alternative was worse:
// cgofuse's fsstat callback has no way to report an error, so a tool that statfs'es
// a mount point before it does anything else would be told the numbers are fine
// and then get EIO from the first real operation -- which is the honest order.
// This is the one operation that does not go through lookup(), because it is the
// only one with nothing to look up.
func (m *FS) Statfs(path string, st *Statfs) int {
	if !m.offline() {
		if _, code := m.lookup(path); code != 0 {
			return code
		}
	}
	const block = 4096
	*st = Statfs{
		Bsize:   block,
		Blocks:  1 << 30 / block, // 1 GiB of claimed capacity
		Bfree:   1 << 29 / block,
		Bavail:  1 << 29 / block,
		Files:   1 << 20,
		Ffree:   1 << 19,
		Namemax: 255, // the longest component the federation is willing to carry
	}
	return 0
}
