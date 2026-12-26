package installer

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func platformProcesses(paths []string) ([]string, error) {
	var found []string
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		pid, e := strconv.Atoi(entry.Name())
		if e != nil {
			continue
		}
		exe, e := os.Readlink(filepath.Join("/proc", entry.Name(), "exe"))
		if e != nil {
			continue
		}
		exe = strings.TrimSuffix(exe, " (deleted)")
		matched := false
		for _, p := range paths {
			if samePath(exe, p) {
				matched = true
				break
			}
		}
		if matched || (filepath.Base(exe) == "peerfold" && peerfoldBinary(exe)) {
			found = append(found, processLabel(pid, exe))
		}
	}
	return found, nil
}
