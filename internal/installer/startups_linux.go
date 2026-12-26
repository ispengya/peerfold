package installer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func platformStartups(l Layout, components []Component) ([]Startup, error) {
	var out []Startup
	for _, c := range components {
		name := strings.Replace(c.Name, "client:", "client-", 1)
		p := filepath.Join(l.Home, ".config", "autostart", "peerfold-"+name+".desktop")
		if err := safePath(l.Home, p); err != nil {
			return nil, err
		}
		b, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		matched := false
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "Exec=") {
				matched = startupMatches(strings.TrimPrefix(line, "Exec="), l.Bin, c.Name)
			}
		}
		if !matched {
			return nil, errors.New("自启动项无法确认归属，已保留：" + p)
		}
		out = append(out, Startup{Name: c.Name, Path: p, Value: string(b)})
	}
	return out, nil
}
