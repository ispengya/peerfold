//go:build !darwin

package mount

func platformStatInode(ino uint64) uint64 { return ino }
