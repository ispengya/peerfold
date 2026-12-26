// Package mount adapts the portable VFS to the operating system driver.
package mount

import "github.com/ispengya/peerfold/internal/vfs"

type Mount = vfs.FS
type Caller = vfs.Backend
type Batch = vfs.Batch
type Options = vfs.Options
type Stat = vfs.Stat
type Statfs = vfs.Statfs
type Reconnector = vfs.Reconnector
type ReconnectOptions = vfs.ReconnectOptions
type Hooks = vfs.Hooks

const (
	EPERM        = vfs.EPERM
	ENOENT       = vfs.ENOENT
	EIO          = vfs.EIO
	EBADF        = vfs.EBADF
	EACCES       = vfs.EACCES
	EEXIST       = vfs.EEXIST
	EXDEV        = vfs.EXDEV
	ENOTDIR      = vfs.ENOTDIR
	EISDIR       = vfs.EISDIR
	EINVAL       = vfs.EINVAL
	ENOSPC       = vfs.ENOSPC
	ENOSYS       = vfs.ENOSYS
	ENOTEMPTY    = vfs.ENOTEMPTY
	EOPNOTSUPP   = vfs.EOPNOTSUPP
	ELOOP        = vfs.ELOOP
	ENOATTR      = vfs.ENOATTR
	OReadOnly    = vfs.OReadOnly
	OReadWrite   = vfs.OReadWrite
	MaxChunkSize = vfs.MaxChunkSize
)

func New(c Caller, opts Options) *Mount            { return vfs.New(c, opts) }
func DefaultOptions() Options                      { return vfs.DefaultOptions() }
func Clean(p string) (string, error)               { return vfs.Clean(p) }
func SplitParent(p string) (string, string, error) { return vfs.SplitParent(p) }

const (
	modeRegular  = 0o100000
	modeDir      = 0o040000
	modeTypeMask = 0o170000
)
