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
	// Only the server offers login startup. Refuse to remove edited entries.
	for _, c := range components {
		if c.Name != "server" {
			continue
		}
		path := filepath.Join(l.Home, "Library", "LaunchAgents", "com.peerfold.server.plist")
		if err := safePath(l.Home, path); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if string(data) != launchagent.Plist(l.Bin, "server", "server --daemon") {
			return nil, errors.New("自启动项无法确认归属，已保留：" + path)
		}
		return []Startup{{Name: c.Name, Path: path, Value: string(data)}}, nil
	}
	return nil, nil
}
