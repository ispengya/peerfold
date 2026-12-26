package installer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ispengya/peerfold/internal/launchagent"
)

// comm is the executable path, without the command-line arguments (which
// might include credentials). Preserve spaces in the executable path.
func platformProcesses(paths []string) ([]string, error) {
	data, err := exec.Command("/bin/ps", "-axww", "-o", "pid=,comm=").Output()
	if err != nil {
		return nil, err
	}
	var found []string
	for _, line := range strings.Split(string(data), "\n") {
		id, rest, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(id)
		if err != nil {
			continue
		}
		exe := strings.TrimSpace(rest)
		if filepath.Base(exe) == "peerfold" && peerfoldBinary(exe) {
			found = append(found, processLabel(pid, exe))
			continue
		}
		for _, path := range paths {
			if samePath(path, exe) {
				found = append(found, processLabel(pid, exe))
				break
			}
		}
	}
	return found, nil
}

func platformStartups(l Layout, components []Component) ([]Startup, error) {
	var entries []Startup
	for _, c := range components {
		if c.Name != "server" && c.Name != "resume" {
			continue
		}
		path := filepath.Join(l.Home, "Library", "LaunchAgents", "com.peerfold."+c.Name+".plist")
		if err := safePath(l.Home, path); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		args := "server --daemon"
		if c.Name == "resume" {
			args = "resume"
		}
		if string(data) != launchagent.Plist(l.Bin, c.Name, args) {
			return nil, errors.New("自启动项无法确认归属，已保留：" + path)
		}
		entries = append(entries, Startup{Name: c.Name, Path: path, Value: string(data)})
	}
	return entries, nil
}
