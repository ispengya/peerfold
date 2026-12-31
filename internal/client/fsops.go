package client

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/ispengya/peerfold/internal/errtoken"
	"github.com/ispengya/peerfold/internal/logging"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// FS performs the local filesystem operations the server routes to this
// client. It holds the share map, so every path it is asked about is resolved
// through a declared share rather than taken at face value.
type FS struct {
	// File bodies are prepared independently; only publication is serialized.
	// Windows cannot reliably replace one name with simultaneous renames.
	publishMu sync.Mutex
	shares    Shares
	// realRoots is each share root with symbolic links resolved, computed once
	// when the FS is built. Roots are guaranteed to exist and not to be links
	// themselves, but their parents may be, and every containment check has to
	// compare canonical paths or a link in the configured path would make all
	// of them disagree.
	realRoots map[string]string
	roots     map[string]*os.Root
	initErr   error
	closeOnce sync.Once
}

// NewFS returns an FS over the given shares.
func NewFS(sh Shares) *FS {
	f := &FS{shares: sh, realRoots: make(map[string]string, len(sh.names)), roots: make(map[string]*os.Root, len(sh.names))}
	for _, name := range sh.names {
		root, ok := sh.Root(name)
		if !ok {
			continue
		}
		f.realRoots[name] = resolveExisting(root)
		opened, err := sh.openRoot(name)
		if err != nil {
			f.initErr = errors.Join(f.initErr, err)
			continue
		}
		f.roots[name] = opened
	}
	return f
}

// Close releases the directory handles owned by this filesystem.
func (f *FS) Close() error {
	var result error
	f.closeOnce.Do(func() {
		for _, root := range f.roots {
			result = errors.Join(result, root.Close())
		}
	})
	return result
}

// rootedPath returns a handle and a name relative to it. Absolute paths from
// LocalPath are never used for filesystem access: a path replacement between
// validation and use is still constrained by os.Root.
func (f *FS) rootedPath(share, rel string, follow bool) (*os.Root, string, error) {
	if f.initErr != nil {
		return nil, "", f.initErr
	}
	configured, exists := f.shares.Root(share)
	if exists {
		current, err := os.Lstat(configured)
		if err != nil || !current.IsDir() || !os.SameFile(f.shares.identities[share], current) {
			return nil, "", fmt.Errorf("client: share %q directory changed; select it again before sharing", share)
		}
	}
	root, ok := f.roots[share]
	if !ok {
		return nil, "", fmt.Errorf("client: no such share %q", share)
	}
	// For ordinary shallow paths the pinned root already anchors the entire
	// absolute prefix. Recheck each relative component on every operation.
	// Links and Windows aliases still need the full canonical policy checks.
	if runtime.GOOS != "windows" && node.ValidRelPath(rel) && strings.Count(rel, "/") <= 3 && plainComponents(root, rel, follow) {
		if f.shares.Excluded(filepath.Join(configured, rel)) || f.shares.Excluded(filepath.Join(f.realRoot(share), rel)) {
			return nil, "", tokenForOSError(os.ErrNotExist)
		}
		return root, rel, nil
	}
	var full string
	var err error
	if follow {
		full, err = f.localPathFollow(share, rel)
	} else {
		full, err = f.LocalPath(share, rel)
	}
	if err != nil {
		return nil, "", err
	}
	if f.shares.Excluded(full) {
		return nil, "", tokenForOSError(os.ErrNotExist)
	}
	name, err := filepath.Rel(f.realRoot(share), full)
	if err != nil || !filepath.IsLocal(name) || name == "." {
		return nil, "", fmt.Errorf("client: invalid share-relative path %q", rel)
	}
	// Windows link resolution can expand an 8.3 share path (RUNNER~1) to its
	// long form. Apply policy in the configured root's spelling as well, so
	// an alias into an excluded directory cannot bypass relative rules.
	if f.shares.Excluded(filepath.Join(configured, name)) {
		return nil, "", tokenForOSError(os.ErrNotExist)
	}
	return root, name, nil
}

func plainComponents(root *os.Root, rel string, follow bool) bool {
	for i := 0; i < len(rel); i++ {
		if rel[i] == '/' {
			info, err := root.Lstat(rel[:i])
			if err != nil || !info.IsDir() {
				return false
			}
		}
	}
	if !follow {
		return true
	}
	info, err := root.Lstat(rel)
	return err == nil && info.Mode()&os.ModeSymlink == 0
}

// parentRoot pins the destination directory for a whole streamed write. A
// concurrent rename cannot redirect temporary files, publication or cleanup.
func (f *FS) parentRoot(share, rel string) (*os.Root, string, error) {
	root, name, err := f.rootedPath(share, rel, false)
	if err != nil {
		return nil, "", err
	}
	parent, err := root.OpenRoot(filepath.Dir(name))
	if err != nil {
		return nil, "", err
	}
	return parent, filepath.Base(name), nil
}

// realRoot is a share's canonical root.
func (f *FS) realRoot(share string) string {
	if real, ok := f.realRoots[share]; ok {
		return real
	}
	root, _ := f.shares.Root(share)
	return resolveExisting(root)
}

// resolveExisting resolves symlinks in p, or returns p unchanged if it cannot.
// A root that cannot be resolved is one whose link chain changed under us;
// leaving it as written makes the containment check below compare against a
// path that the operating system will itself resolve, which can only reject,
// not accept, an escape.
func resolveExisting(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

// LocalPath resolves a share-relative path to an absolute path on this machine.
//
// It is the only place a share name and a relative path become a real path, and
// it refuses to produce one that escapes the share root. On refusal it returns
// an empty path as well as an error: a caller that received a path alongside
// the error would be free to use it, which is the whole thing being prevented.
//
// Containment is checked in two steps. The lexical check catches ".." before
// anything touches the filesystem. The second resolves the path's parent
// through symbolic links and requires the result to stay under the share's
// canonical root: without it, a link inside the share (a perfectly ordinary way
// to bring a directory in) would let a wire path such as "link/passwd" read or
// write outside the share even though the lexical path is inside it.
//
// The final component is deliberately not resolved. Callers use the returned
// path for create, rename, and remove, where following the last link would turn
// "replace this name" into "replace that link's target". Reads, which do mean
// to follow it, use localPathFollow.
//
// The empty relative path is refused here rather than by each operation, because
// it names the share root itself and the escape check does not catch it:
// filepath.Join(root, "") is root, and root is trivially under itself. Left
// accepted it made Remove("") unlink the whole share root and made
// replaceAtomically("") build its temporary file beside that root, in the
// share's parent directory, and write the payload there. Both were reachable
// from the wire, since "win/Documents" names a client and a share and no path
// inside it.
func (f *FS) LocalPath(share, rel string) (string, error) {
	full, err := f.lexicalPath(share, rel)
	if err != nil {
		return "", err
	}

	realParent, err := resolveParent(filepath.Dir(full))
	if err != nil {
		return "", fmt.Errorf("client: resolve %q: %w", rel, err)
	}
	if !node.IsUnder(f.realRoot(share), realParent) {
		return "", fmt.Errorf("client: path %q escapes share %q through a symbolic link", rel, share)
	}
	return filepath.Join(realParent, filepath.Base(full)), nil
}

// lexicalPath is the part of LocalPath that needs no filesystem access: it
// resolves the share, refuses the empty path, and refuses a ".." escape.
func (f *FS) lexicalPath(share, rel string) (string, error) {
	root, ok := f.shares.Root(share)
	if !ok {
		return "", fmt.Errorf("client: no such share %q", share)
	}
	if rel == "" {
		// Naming the share itself is not a path inside it. Every caller here
		// means a file or a directory in the share, and the root is neither:
		// it is the thing they are relative to.
		return "", fmt.Errorf("client: path is empty: a share-relative path must name something inside share %q", share)
	}
	if !node.ValidRelPath(filepath.ToSlash(rel)) {
		return "", fmt.Errorf("client: invalid share-relative path %q", rel)
	}
	full := filepath.Join(root, rel)
	if !node.IsUnder(root, full) {
		// The relative path climbed out of the share. It is refused before
		// anything is opened, so no part of the escape is ever attempted.
		return "", fmt.Errorf("client: path %q escapes share %q", rel, share)
	}
	if f.shares.Excluded(full) {
		return "", tokenForOSError(os.ErrNotExist)
	}
	return full, nil
}

// localPathFollow is LocalPath for an operation that means to follow the last
// symbolic link (a read or a stat), with the target of that link checked
// against the share as well.
//
// A path that does not exist is returned in its parent-resolved form rather
// than reported as an escape: the caller's own open or stat is what should
// produce that error, and it does so with the operating system's
// classification (ENOENT and so on) instead of a containment failure.
func (f *FS) localPathFollow(share, rel string) (string, error) {
	full, err := f.lexicalPath(share, rel)
	if err != nil {
		return "", err
	}

	real, err := filepath.EvalSymlinks(full)
	if err == nil {
		// The whole path, including its last link, resolved. One check covers
		// every component.
		if !node.IsUnder(f.realRoot(share), real) {
			return "", fmt.Errorf("client: path %q escapes share %q through a symbolic link", rel, share)
		}
		return real, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	// Nothing at the path yet. The parent still has to be contained, and it is
	// the parent-resolved name the caller should try, so the error it gets is
	// the operating system's.
	realParent, err := resolveParent(filepath.Dir(full))
	if err != nil {
		return "", fmt.Errorf("client: resolve %q: %w", rel, err)
	}
	if !node.IsUnder(f.realRoot(share), realParent) {
		return "", fmt.Errorf("client: path %q escapes share %q through a symbolic link", rel, share)
	}
	return filepath.Join(realParent, filepath.Base(full)), nil
}

// resolveParent resolves a directory path to its canonical form, including when
// the directory does not exist yet.
//
// EvalSymlinks needs every component to exist, but create and mkdir routinely
// name a path whose parent exists and whose leaf does not. The walk finds the
// nearest existing ancestor, resolves that, and reattaches the missing names.
// Those names contain no "..": they come from a cleaned absolute path, so the
// reattached result cannot climb out of the ancestor it was resolved from.
func resolveParent(dir string) (string, error) {
	existing := dir
	var missing []string
	for {
		real, err := filepath.EvalSymlinks(existing)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				real = filepath.Join(real, missing[i])
			}
			return real, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		next := filepath.Dir(existing)
		if next == existing {
			// The root itself does not exist, which is unusual enough that the
			// real failure is better reported by the operation.
			return dir, nil
		}
		missing = append(missing, filepath.Base(existing))
		existing = next
	}
}

// ReadAt returns at most n bytes of a file starting at off, along with the
// file's metadata.
//
// A read that runs past the end returns the bytes that exist and no error, so
// "read the rest of the file" is expressible. A read that starts at or past the
// end returns no bytes and no error either: a zero-byte file is a file, and
// answering it with io.EOF would make it indistinguishable from a missing one
// at every layer above this. A read that starts past the end of the file is the
// same nothing, and the caller asks for a range, not for a diagnosis. n < 0
// means "to the end of the file".
func (f *FS) ReadAt(share, rel string, off int64, n int) ([]byte, os.FileInfo, error) {
	for range 3 {
		data, info, err := f.readRange(share, rel, off, n, false)
		if !errors.Is(err, errReadChanged) {
			return data, info, err
		}
	}
	return nil, nil, errReadChanged
}

var errReadChanged = errors.New("client: file changed during read")

func (f *FS) readRange(share, rel string, off int64, n int, singleLinkOnly bool) ([]byte, os.FileInfo, error) {
	started := time.Now()
	var resolved, opened, authorized, read time.Time
	var links uint32
	defer func() {
		if elapsed := time.Since(started); elapsed > 100*time.Millisecond {
			duration := func(start, end time.Time) time.Duration {
				if start.IsZero() {
					return 0
				}
				if end.IsZero() {
					end = time.Now()
				}
				return end.Sub(start)
			}
			logging.Infof("client: slow range %s/%s nlink=%d resolve=%s open_stat=%s authorize=%s disk=%s recheck=%s total=%s", share, rel, links, duration(started, resolved), duration(resolved, opened), duration(opened, authorized), duration(authorized, read), duration(read, time.Now()), elapsed)
		}
	}()
	root, name, err := f.rootedPath(share, rel, true)
	resolved = time.Now()
	if err != nil {
		return nil, nil, err
	}
	if off < 0 {
		return nil, nil, fmt.Errorf("client: negative offset %d", off)
	}

	fh, err := root.OpenFile(name, readOpenFlags(), 0)
	if err != nil {
		// os.Open's error already satisfies os.ErrNotExist for a missing
		// path, so it is passed through to the token classifier rather than
		// flattened into a string: the classifier keeps that property and adds
		// the category the mount layer reads.
		return nil, nil, tokenForOSError(err)
	}
	defer fh.Close()

	info, err := fh.Stat()
	if err != nil {
		return nil, nil, tokenForOSError(err)
	}
	if info.IsDir() {
		// Reading a directory is not "a file with no bytes"; it is a
		// different operation, and calling it empty would hide the mistake.
		return nil, nil, fmt.Errorf("client: %q is a directory, not a file", rel)
	}

	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("client: refusing non-regular file %q", rel)
	}
	opened = time.Now()
	links = metadataLinks(info)
	// A speculative OPEN must never fall into an alias scan if the file
	// gained a hard link after Lstat. The ordinary READ can authorize it.
	checkLinks := func(st os.FileInfo) error {
		if singleLinkOnly {
			return checkSingleLink(fh, st)
		}
		return f.checkSharedLinks(share, fh, st)
	}
	if err := checkLinks(info); err != nil {
		return nil, nil, tokenForOSError(err)
	}

	// Read identity from the same descriptor as the bytes, including on
	// Windows where FileInfo alone has no volume, file ID or change time.
	before, err := readFileInfo(fh, info)
	if err != nil {
		return nil, nil, err
	}
	size := info.Size()
	if off >= size {
		// Nothing left to read. This is not a failure: a zero-byte file has
		// nothing to read at offset zero, and reporting io.EOF here would make
		// an empty file a read error at every layer above. The metadata still
		// comes back, so a caller can learn the size from a read that returned
		// no bytes. It is returned as an empty, non-nil slice so the caller can
		// tell "read succeeded, nothing there" from "no data at all".
		return []byte{}, before, nil
	}

	// Clamp the request to what exists: a short read at the end is a normal
	// result, not an error.
	want := size - off
	if n >= 0 && int64(n) < want {
		want = int64(n)
	}
	buf := make([]byte, want)
	authorized = time.Now()
	got, err := fh.ReadAt(buf, off)
	read = time.Now()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, err
	}
	// ReadAt returns io.EOF when it filled the buffer exactly to the end;
	// the bytes are still valid, and the short-read semantics above mean EOF
	// is not reported here.
	after, err := fh.Stat()
	if err != nil {
		return nil, nil, err
	}
	if err := checkLinks(after); err != nil {
		return nil, nil, err
	}
	end, err := readFileInfo(fh, after)
	if err != nil {
		return nil, nil, err
	}
	if nodeFromInfo("", before) != nodeFromInfo("", end) || int64(got) != want {
		return nil, nil, errReadChanged
	}
	return buf[:got], before, nil
}

// Stat returns a path's metadata without reading it, so a caller can tell a
// directory from a file before deciding what to do.
func (f *FS) Stat(share, rel string) (os.FileInfo, error) {
	root, name, err := f.rootedPath(share, rel, true)
	if err != nil {
		return nil, err
	}
	return root.Stat(name)
}

// tempSuffix marks the file a write goes through before it reaches its name.
const tempSuffix = ".peerfold.tmp"

// openTempFile creates the temporary file an atomic write goes through, in the
// target's own directory so the final rename stays within one filesystem.
//
// The name carries a random component and is opened with O_EXCL, both of which
// are load-bearing. A predictable name is a target: the directory may be
// writable by another local process, which can pre-create a symlink there and
// have the write follow it to a file outside the share. O_EXCL refuses an
// existing name outright, symlink or not. The randomness also keeps two
// concurrent writes to the same target from sharing one temporary file and
// publishing each other's half-written bytes.
func (f *FS) openTempFile(parent *os.Root) (*os.File, string, error) {
	for attempt := 0; attempt < 10; attempt++ {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, "", fmt.Errorf("client: temporary file: %w", err)
		}
		name := ".peerfold-" + hex.EncodeToString(b[:]) + tempSuffix
		// Register before creation so a fast watcher cannot publish partial bytes.
		path := filepath.Join(parent.Name(), name)
		if _, busy := f.shares.staging.LoadOrStore(path, struct{}{}); busy {
			continue
		}
		fh, err := parent.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			return fh, name, nil
		}
		f.shares.staging.Delete(path)
		if !errors.Is(err, os.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("client: temporary file: no unique name after 10 attempts")
}

// WriteAll replaces the file at rel with everything r produces, and returns how
// many bytes were written.
//
// The write goes to a temporary file in the target's own directory and is moved
// onto the name only once it is complete and flushed. The order matters and is
// not interchangeable:
//
//  1. write the whole reader to the temporary file,
//  2. Sync when the caller asked for durability — after this the bytes are on
//     the medium, not merely in a buffer,
//  3. close it,
//  4. rename it onto the target.
//
// A rename within one directory is atomic, so a reader of the target sees either
// the old file or the whole new one. That is what makes "a successful return
// means the file is saved" true, and what keeps a failure from truncating the
// file that was already there: up to step 4 the target has not been touched.
//
// Without durability the bytes may still be in the page cache when the rename
// lands; a crash can then leave the new name pointing at a file whose content is
// incomplete. That is the trade an ordinary close makes, and an explicit fsync
// is what buys it back.
//
// A partial file at the real path would be worse than no write at all, because
// every later reader would take it for the whole file.
func (f *FS) WriteAll(share, rel string, r io.Reader) (int64, error) {
	var n int64
	sink := func(w io.Writer) error {
		written, err := io.Copy(w, r)
		n = written
		return err
	}
	return n, f.replaceAtomically(share, rel, sink, nil, true)
}

// replaceAtomically writes the file at rel by whatever sink does, through a
// temporary file that is moved onto the name only when the whole write is known
// to have succeeded.
//
// This is the shape every content write uses, including the one whose bytes
// arrive a frame at a time from the network. A sink that took an io.Reader would
// force the network case to collect a whole file in memory first, which is the
// one thing the streamed protocol exists to avoid.
//
// verify, when it is not nil, runs after the bytes have been written and flushed
// but before the rename, and a failure from it abandons the write. It exists
// because "the bytes arrived" and "the bytes are all of them" are different
// questions, and only the caller can answer the second. A stream that stopped
// part-way produces a file that looks complete, so a design that renamed first
// and asked afterwards would have already published a truncated file — and would
// then have to delete it, which is not the same operation at all: deleting can
// fail, and what it deletes may be something else by then.
func (f *FS) replaceAtomically(share, rel string, sink func(io.Writer) error, verify func() error, durable bool) error {
	return f.replaceConditional(share, rel, sink, verify, durable, nil)
}

func (f *FS) replaceConditional(share, rel string, sink func(io.Writer) error, verify func() error, durable bool, expected *string) error {
	return f.replaceStream(share, rel, sink, verify, durable, expected, "", nil, nil)
}

func (f *FS) replaceStream(share, rel string, sink func(io.Writer) error, verify func() error, durable bool, expected *string, resultRevision string, patch *proto.PatchRange, pending *pendingSync) error {
	parent, base, err := f.parentRoot(share, rel)
	if err != nil {
		return err
	}
	defer parent.Close()
	mode := os.FileMode(0)
	var originalInfo os.FileInfo
	preserveMode := false
	if old, statErr := parent.Lstat(base); statErr == nil && old.Mode().IsRegular() {
		originalInfo = old
		mode = old.Mode().Perm()
		preserveMode = true
	}
	fh, tmp, err := f.openTempFile(parent)
	if err != nil {
		return err
	}
	defer f.shares.staging.Delete(filepath.Join(parent.Name(), tmp))
	if preserveMode {
		if err := fh.Chmod(mode); err != nil {
			_ = fh.Close()
			_ = parent.Remove(tmp)
			return err
		}
	}
	if originalInfo != nil {
		if err := preserveCreationTime(fh, originalInfo); err != nil {
			_ = fh.Close()
			_ = parent.Remove(tmp)
			return err
		}
	}
	// Every failure from here on has to remove the temporary file: a stray
	// ".name.peerfold.tmp" would be indexed as a file of its own on the next
	// scan, and the owner never asked for it.
	if resultRevision != "" {
		sink = deltaSink(parent, base, *expected, resultRevision, patch, sink)
	}
	if err := sink(fh); err != nil {
		_ = fh.Close()
		_ = parent.Remove(tmp)
		return fmt.Errorf("client: writing %q: %w", rel, err)
	}
	if verify != nil {
		if err := verify(); err != nil {
			_ = fh.Close()
			_ = parent.Remove(tmp)
			return fmt.Errorf("client: writing %q: %w", rel, err)
		}
	}
	// A returned directory descriptor requires a full device flush after
	// publication. All other paths sync the staged file here as before.
	var barrierDir *os.File
	if durable {
		barrierDir, err = syncBeforeRename(fh, parent)
		if err != nil {
			fh.Close()
			parent.Remove(tmp)
			return fmt.Errorf("client: syncing %q: %w", rel, err)
		}
		if barrierDir != nil {
			defer func() {
				if barrierDir != nil {
					barrierDir.Close()
				}
			}()
		}
	}
	if err := fh.Close(); err != nil {
		_ = parent.Remove(tmp)
		return fmt.Errorf("client: closing %q: %w", rel, err)
	}
	f.publishMu.Lock()
	// Replacing one hard-link name would silently split its inode relationship.
	if existing, openErr := parent.OpenFile(base, readOpenFlags(), 0); openErr == nil {
		info, statErr := existing.Stat()
		if statErr != nil {
			err = statErr
		} else if info.Mode().IsRegular() {
			if singleErr := checkSingleLink(existing, info); singleErr != nil {
				err = errtoken.With(errtoken.Unsupported, fmt.Errorf("cannot atomically replace a hard-linked file"))
			}
		}
		_ = existing.Close()
	}
	if expected != nil && err == nil {
		var current string
		current, err = revisionAt(parent, base)
		if err == nil && current != *expected {
			err = revisionConflict()
		}
	}
	if err == nil {
		if expected != nil && *expected == "" {
			// Hard-link publication is atomic create-if-absent on the owner.
			err = parent.Link(tmp, base)
			if os.IsExist(err) {
				err = revisionConflict()
			}
			if err == nil {
				err = parent.Remove(tmp)
			}
		} else {
			err = parent.Rename(tmp, base)
		}
	}
	f.publishMu.Unlock()
	if err != nil {
		_ = parent.Remove(tmp)
		return fmt.Errorf("client: replacing %q: %w", rel, err)
	}
	if pending != nil && durable {
		if barrierDir != nil {
			pending.dir, pending.barrier = barrierDir, true
			barrierDir = nil
			return nil
		}
		// Windows does not support fsync on directory handles. Retain
		// syncRoot's platform behavior after the per-file flush there.
		if runtime.GOOS != "windows" {
			pending.dir, err = parent.Open(".")
			return err
		}
	}
	if barrierDir != nil {
		if err := syncAfterRename(barrierDir); err != nil {
			return fmt.Errorf("client: syncing published %q: %w", rel, err)
		}
	} else if durable {
		syncRoot(parent)
	}
	return nil
}

// syncDir flushes a directory entry to the medium, best effort.
//
// Syncing the file's contents is not enough to make the rename durable: the
// bytes can be on the medium while the directory entry still names the old file,
// so a crash immediately after a successful put would lose it. The rename itself
// has to be flushed, and that is done by syncing the directory that holds it.
//
// Failure is deliberately not reported. The content is already durable and the
// rename has already succeeded, so there is nothing to roll back and nothing the
// caller could do differently; a directory that cannot be opened or synced (some
// filesystems do not permit it) is not a reason to report a write as failed. The
// cost of being wrong is a lost name after a power cut, against a successful
// write reported as an error, which is the worse of the two.
func syncRoot(root *os.Root) {
	d, err := root.Open(".")
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

// Create makes a new empty file, and refuses if the path is already taken.
func (f *FS) Create(share, rel string) error {
	parent, base, err := f.parentRoot(share, rel)
	if err != nil {
		return err
	}
	defer parent.Close()
	// Serialize name reservation with conditional rename, never the upload.
	f.publishMu.Lock()
	fh, err := parent.OpenFile(base, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	f.publishMu.Unlock()
	if err != nil {
		return tokenForOSError(err)
	}
	return fh.Close()
}

// CreateFrom makes a new file and fills it with whatever sink produces, refusing
// if the name is already taken.
//
// The name is taken exclusively first, so an existing file is refused before a
// single byte is written. If the write then fails the half-made file is removed:
// leaving it would present a truncated file as a complete one. durable asks for
// the same stable-storage flush WriteAll's replaceAtomically does.
func (f *FS) CreateFrom(share, rel string, sink func(io.Writer) error, durable bool) error {
	return f.createFrom(share, rel, sink, nil, durable)
}

func (f *FS) createFrom(share, rel string, sink func(io.Writer) error, verify func() error, durable bool) error {
	parent, base, err := f.parentRoot(share, rel)
	if err != nil {
		return err
	}
	defer parent.Close()
	// Serialize name reservation with conditional rename, never the upload.
	f.publishMu.Lock()
	fh, err := parent.OpenFile(base, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	f.publishMu.Unlock()
	if err != nil {
		return err
	}
	created, err := fh.Stat()
	if err != nil {
		_ = fh.Close()
		return err
	}
	abort := func(cause error) error {
		_ = fh.Close()
		if current, err := parent.Lstat(base); err == nil && os.SameFile(created, current) {
			_ = parent.Remove(base)
		}
		return fmt.Errorf("client: creating %q: %w", rel, cause)
	}
	if err := sink(fh); err != nil {
		return abort(err)
	}
	if verify != nil {
		if err := verify(); err != nil {
			return abort(err)
		}
	}
	if durable {
		if err := fh.Sync(); err != nil {
			return abort(err)
		}
	}
	if err := fh.Close(); err != nil {
		return abort(err)
	}
	if durable {
		syncRoot(parent)
	}
	return nil
}

// tokenForOSError classifies an operating-system error into one of the
// categories the mount layer distinguishes, and prefixes it with the stable
// token for that category. An error it cannot classify is returned unchanged,
// because errnoFor already turns an unrecognised error into EIO — and EIO is
// the honest answer for a failure whose category is not known.
//
// This is the producing side of the token convention; internal/mount/errno.go
// is the reading side. It lives here, in the filesystem layer, because this is
// the nearest point at which the category is still knowable. Above it the error
// becomes a string on the wire, and the text of that string is localized: the
// same missing file reads "no such file or directory" on Linux and "The system
// cannot find the file specified" on Windows.
//
// The classification uses Go's portable error sentinels rather than errno
// numbers, and the reason is measured rather than assumed. On Windows the raw
// errno for a non-empty directory is 145 and for an existing name is 183, and
// Go maps both of them onto os.ErrExist; on Linux they are ENOTEMPTY (39) and
// EEXIST (17), which Go also maps onto os.ErrExist. So os.ErrExist means "a
// name already owns this path", which covers both "already exists" and "is not
// empty", and it is the same test on both platforms. syscall.ENOTEMPTY and
// syscall.EEXIST are deliberately not used to tell those apart: on Windows they
// hold unix-style values that no real Windows errno equals, so neither ever
// matches.
//
// errnoFor's token table has one category for "not empty" and none for "already
// exists" on its own, so an ErrExist is reported as ENOTEMPTY. That is the
// safer of the two: telling a caller "this directory still has contents" when
// the truth was "this name is taken" makes it stop and look, while the reverse
// would invite it to replace something.
func tokenForOSError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, os.ErrPermission):
		return errtoken.With(errtoken.Permission, err)
	case errors.Is(err, os.ErrNotExist):
		return errtoken.With(errtoken.NotFound, err)
	case errors.Is(err, os.ErrExist):
		return errtoken.With(errtoken.NotEmpty, err)
	default:
		return err
	}
}

// Mkdir makes a new directory, and refuses if the name is already taken.
//
// Mkdir rather than MkdirAll: creating the parents as a side effect would let a
// mistyped path quietly build a tree at a place the caller never named.
func (f *FS) Mkdir(share, rel string) error {
	root, name, err := f.rootedPath(share, rel, false)
	if err != nil {
		return err
	}
	f.publishMu.Lock()
	defer f.publishMu.Unlock()
	return tokenForOSError(root.Mkdir(name, 0o755))
}

// Rename moves a name inside the same pinned share.
func (f *FS) Rename(share, oldRel, newRel string) error {
	return f.renameConditional(share, oldRel, newRel, nil, nil)
}

func (f *FS) renameConditional(share, oldRel, newRel string, source, target *string) error {
	root, oldName, err := f.rootedPath(share, oldRel, false)
	if err != nil {
		return err
	}
	_, newName, err := f.rootedPath(share, newRel, false)
	if err != nil {
		return err
	}
	f.publishMu.Lock()
	defer f.publishMu.Unlock()
	for _, check := range []struct {
		name     string
		expected *string
	}{{oldName, source}, {newName, target}} {
		if check.expected == nil {
			continue
		}
		actual, err := revisionAt(root, check.name)
		if err != nil {
			return err
		}
		if actual != *check.expected {
			return revisionConflict()
		}
	}
	return tokenForOSError(root.Rename(oldName, newName))
}

// Remove is non-recursive. Root.Remove itself refuses non-empty directories
// and removes a leaf symlink rather than following it.
func (f *FS) Remove(share, rel string) error {
	root, name, err := f.rootedPath(share, rel, false)
	if err != nil {
		return err
	}
	// Do not unlink a name between a cooperating writer's revision check
	// and publication. A local process outside peerfold cannot take this lock.
	f.publishMu.Lock()
	defer f.publishMu.Unlock()
	return tokenForOSError(root.Remove(name))
}
