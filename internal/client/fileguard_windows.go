package client

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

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
	links uint32
}

func metadataLinks(info os.FileInfo) uint32 {
	if linked, ok := info.(linkedFileInfo); ok {
		return linked.links
	}
	return 0
}
func enrichLinkInfo(root *os.Root, name string, info os.FileInfo) (os.FileInfo, error) {
	if !info.Mode().IsRegular() {
		return info, nil
	}
	f, err := root.OpenFile(name, readOpenFlags(), 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	pinned, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, pinned) {
		return nil, fmt.Errorf("file identity changed during metadata read")
	}
	n, err := linkCount(f, pinned)
	if err != nil {
		return nil, err
	}
	return linkedFileInfo{FileInfo: pinned, links: uint32(n)}, nil
}
