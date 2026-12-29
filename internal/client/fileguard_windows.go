package client

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openModeFile(root *os.Root, name string) (*os.File, error) { return openExtraFile(root, name) }

func readOpenFlags() int { return os.O_RDONLY }

func checkSingleLink(file *os.File, _ os.FileInfo) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		return err
	}
	if info.NumberOfLinks != 1 {
		return fmt.Errorf("client: hard-linked file is not available through a share: %w", os.ErrPermission)
	}
	return nil
}

func linkCount(file *os.File, _ os.FileInfo) (uint64, error) {
	var info windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info)
	return uint64(info.NumberOfLinks), err
}

type linkedFileInfo struct {
	os.FileInfo
	links    uint32
	ino, dev uint64
	ctime    int64
}

func metadataLinks(info os.FileInfo) uint32 {
	if linked, ok := info.(linkedFileInfo); ok {
		return linked.links
	}
	return 0
}

// Use the same root-relative no-follow open as os.Root.Lstat on Windows.
// Stat, file ID, change time and link count all come from this one object.
// A separate Lstat followed by an open doubles filter work and races rename.
func metadataInfo(root *os.Root, name string) (os.FileInfo, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || (!info.Mode().IsRegular() && !info.IsDir()) {
		return info, err
	}
	return readFileInfo(f, info)
}

func readFileInfo(f *os.File, pinned os.FileInfo) (os.FileInfo, error) {
	var identity windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &identity); err != nil {
		return nil, err
	}
	var basic struct {
		CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
		FileAttributes                                          uint32
		Padding                                                 uint32
	}
	if err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return nil, err
	}
	return linkedFileInfo{FileInfo: pinned, links: identity.NumberOfLinks, ino: uint64(identity.FileIndexHigh)<<32 | uint64(identity.FileIndexLow), dev: uint64(identity.VolumeSerialNumber), ctime: (basic.ChangeTime - 116444736000000000) * 100}, nil
}
