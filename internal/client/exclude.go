package client

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// ValidateExcludePattern checks a slash-separated rule relative to a share.
// A matched path and all its descendants are excluded. ** must be a complete
// component; * and ? never cross a slash. Dot names are matched normally.
func ValidateExcludePattern(pattern string) error {
	_, err := compileExcludePattern(pattern)
	return err
}

func compileExcludePattern(pattern string) (*regexp.Regexp, error) {
	invalid := func() (*regexp.Regexp, error) {
		return nil, fmt.Errorf("invalid exclusion pattern %q: use relative paths with *, ? or a complete ** component", pattern)
	}
	if pattern == "" || strings.HasPrefix(pattern, "/") || strings.ContainsAny(pattern, "\\:[]!") || strings.ContainsFunc(pattern, unicode.IsControl) {
		return invalid()
	}
	parts := []string{}
	for _, part := range strings.Split(pattern, "/") {
		if part == "**" && len(parts) > 0 && parts[len(parts)-1] == "**" {
			continue
		}
		parts = append(parts, part)
	}
	var expression strings.Builder
	expression.WriteString("(?s)^")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." || part != "**" && strings.Contains(part, "**") {
			return invalid()
		}
		if part == "**" {
			if i == len(parts)-1 {
				if i == 0 {
					expression.WriteString(".*")
				} else {
					expression.WriteString("(?:/.*)?")
				}
			} else {
				expression.WriteString("(?:[^/]+/)*")
			}
			continue
		}
		for _, r := range part {
			switch r {
			case '*':
				expression.WriteString("[^/]*")
			case '?':
				expression.WriteString("[^/]")
			default:
				expression.WriteString(regexp.QuoteMeta(string(r)))
			}
		}
		if i < len(parts)-1 && !(i == len(parts)-2 && parts[i+1] == "**") {
			expression.WriteString("/")
		}
	}
	expression.WriteString("(?:/.*)?$")
	return regexp.Compile(expression.String())
}
