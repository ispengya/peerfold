package mount

import "github.com/ispengya/peerfold/internal/pathguard"

// ValidateMountPoint is shared by configuration screens and every mount entry.
func ValidateMountPoint(path string) (string, error) {
	canonical, err := pathguard.Mount(path)
	if err != nil {
		return "", err
	}
	if err := pathguard.ConfiguredShares(canonical); err != nil {
		return "", err
	}
	return canonical, nil
}
