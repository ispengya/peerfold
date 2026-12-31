//go:build linux && fuse3

package mount

import (
	"context"
	"log"
	"os"
	"os/exec"
	"time"
)

// libfuse3 rejects -o use_ino. newHost sets it via SetUseIno instead.
func platformMountArgs() []string {
	return nil
}

// cgofuse tries only the legacy fusermount helper. A FUSE3-only install
// may provide just fusermount3, which CheckDriver already requires.
type fuse3Driver struct {
	mountDriver
	point string
}

func platformDriver(driver mountDriver, point string) mountDriver {
	if os.Geteuid() == 0 {
		return driver
	}
	return fuse3Driver{driver, point}
}

func (d fuse3Driver) Unmount() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "fusermount3", "-uz", "--", d.point).CombinedOutput(); err != nil {
		log.Printf("mount: fusermount3: %v: %s", err, out)
		return false
	}
	return true
}
