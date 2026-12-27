package proto

import (
	"fmt"
	"path"
	"strings"
)

// RelativeLinkTarget checks portable symlink text without following the link.
// rel names the link within its share. Returning only contained relative paths
// prevents the mounting machine's kernel from resolving owner-local absolutes.
func RelativeLinkTarget(rel, target string) (string, error) {
	if target == "" || len(target) > 16384 || strings.HasPrefix(target, "/") || strings.ContainsAny(target, "\\:\x00") {
		return "", fmt.Errorf("symlink target must be a portable relative path")
	}
	resolved := path.Join(path.Dir(rel), target)
	depth := 0
	if dir := path.Dir(rel); dir != "." {
		depth = len(strings.Split(dir, "/"))
	}
	for _, component := range strings.Split(target, "/") {
		switch component {
		case "", ".":
		case "..":
			depth--
			if depth < 0 {
				return "", fmt.Errorf("symlink target traverses outside its share")
			}
		default:
			depth++
		}
	}
	// A parent traversal after a normal component can climb out through an
	// intermediate directory link (a/../x is not lexically normalizable when
	// a is itself a link). Leading ../ segments remain useful for .bin links.
	seenName := false
	for _, component := range strings.Split(target, "/") {
		if component == ".." && seenName {
			return "", fmt.Errorf("parent traversal after link component is unsupported")
		}
		if component != "" && component != "." && component != ".." {
			seenName = true
		}
	}
	if resolved == ".." || strings.HasPrefix(resolved, "../") || path.IsAbs(resolved) {
		return "", fmt.Errorf("symlink target escapes its share")
	}
	return resolved, nil
}
