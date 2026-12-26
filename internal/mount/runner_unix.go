//go:build linux || darwin

package mount

import (
	"errors"
	"github.com/ispengya/peerfold/internal/pathguard"
	"os"
)

// Unix mounts require an empty directory. Keep the directory after unmount
// because it may have been created by the user.
func prepareMountPoint(path string) (cleanup func(), err error) {
	canonical, err := ValidateMountPoint(path)
	if err != nil {
		return nil, err
	}
	path = canonical
	if err := os.MkdirAll(path, 0o755); err != nil {
		return nil, errors.New("mount: could not create the mount point " + path +
			": " + err.Error())
	}
	if _, err := pathguard.Mount(path); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, errors.New("mount: could not read the mount point " + path +
			": " + err.Error())
	}
	if len(entries) != 0 {
		return nil, errors.New("mount: " + path + " exists and is not empty; " +
			"mounting here would hide its contents without warning")
	}
	return nil, nil
}
