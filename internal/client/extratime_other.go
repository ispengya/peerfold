//go:build !windows && (!darwin || !cgo)

package client

import (
	"fmt"
	"os"
	"time"

	"github.com/ispengya/peerfold/internal/errtoken"
)

func setExtraTime(file *os.File, which string, value time.Time) error {
	return errtoken.With(errtoken.Unsupported, fmt.Errorf("extra timestamp %s is unsupported on this owner", which))
}
func preserveCreationTime(file *os.File, original os.FileInfo) error { return nil }
func openExtraFile(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, readOpenFlags(), 0)
}
