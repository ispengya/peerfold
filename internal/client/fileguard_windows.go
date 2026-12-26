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
