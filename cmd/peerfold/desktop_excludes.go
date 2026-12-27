package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/node"
)

// The desktop merges per-share glob rules with the legacy literal path list.
// Rules and paths belonging to shares not being edited are preserved.
func desktopShareExcludes(cfg config.Config) map[string][]string {
	result := make(map[string][]string, len(cfg.Shares))
	for name, root := range cfg.Shares {
		result[name] = append([]string{}, cfg.ExcludePatterns[name]...)
		for _, excluded := range cfg.Exclude {
			if node.IsUnder(root, excluded) {
				rel, err := filepath.Rel(root, excluded)
				if err == nil {
					result[name] = append(result[name], filepath.ToSlash(rel))
				}
			}
		}
		sort.Strings(result[name])
	}
	return result
}

func desktopUpdateExcludes(cfg config.Config, shares map[string]string, changes map[string][]string) ([]string, map[string][]string, error) {
	result := append([]string(nil), cfg.Exclude...)
	patterns := make(map[string][]string)
	for name, rules := range cfg.ExcludePatterns {
		if _, exists := shares[name]; exists {
			patterns[name] = append([]string(nil), rules...)
		}
	}
	names := make([]string, 0, len(changes))
	for name := range changes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		root, ok := shares[name]
		if !ok {
			return nil, nil, fmt.Errorf("共享文件夹 %q 不存在", name)
		}
		paths := make([]string, 0, len(changes[name]))
		delete(patterns, name)
		for _, entry := range changes[name] {
			trimmed := strings.TrimSpace(entry)
			if trimmed == "" {
				continue
			}
			rel := strings.TrimSuffix(trimmed, "/")
			if err := client.ValidateExcludePattern(rel); err != nil {
				return nil, nil, fmt.Errorf("排除规则 %q 无效：请填写相对路径；支持 *、? 和独立一层的 **，例如 **/node_modules 或 **/*.log", entry)
			}
			// Existing absolute exclusions are literal even when their basename has glob characters.
			literal := filepath.Join(root, filepath.FromSlash(rel))
			if containsPath(cfg.Exclude, literal) {
				paths = append(paths, literal)
				continue
			}
			if strings.ContainsAny(rel, "*?") {
				if !containsPath(patterns[name], rel) {
					patterns[name] = append(patterns[name], rel)
				}
				continue
			}
			paths = append(paths, filepath.Join(root, filepath.FromSlash(rel)))
		}
		kept := result[:0]
		for _, old := range result {
			ownedByInner := false
			for other, otherRoot := range cfg.Shares {
				if other != name && otherRoot != root && node.IsUnder(root, otherRoot) && node.IsUnder(otherRoot, old) {
					ownedByInner = true
					break
				}
			}
			if !node.IsUnder(root, old) || ownedByInner {
				kept = append(kept, old)
			}
		}
		result = kept
		for _, path := range paths {
			if !containsPath(result, path) {
				result = append(result, path)
			}
		}
	}
	return result, patterns, nil
}
