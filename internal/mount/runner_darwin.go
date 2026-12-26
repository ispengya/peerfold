package mount

import (
	"context"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type fskitDriver struct {
	mountDriver
	path string
}

func platformDriver(driver mountDriver, path string) mountDriver {
	if path == "" {
		return driver
	}
	return &fskitDriver{mountDriver: driver, path: path}
}

func (d *fskitDriver) Unmount() bool {
	// FSKit volumes must be detached through the system unmount utility.
	// The BSD unmount syscall used by cgofuse returns an error for FSKit.
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/sbin/umount", d.path).CombinedOutput()
	if err != nil {
		log.Printf("mount: unmount %s: %v %s", d.path, err, strings.TrimSpace(string(output)))
	}
	return err == nil
}

func waitPlatformMount(ctx context.Context, path string) error {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		var stat syscall.Statfs_t
		if syscall.Statfs(canonical, &stat) == nil {
			var mountedPath []byte
			for _, value := range stat.Mntonname {
				if value == 0 {
					break
				}
				mountedPath = append(mountedPath, byte(value))
			}
			if string(mountedPath) == canonical {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func platformMountArgs() []string {
	return []string{"-o", "backend=fskit", "-o", "noalerts", "-o", "volname=" + defaultVolumeName}
}
