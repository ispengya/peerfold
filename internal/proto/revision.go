package proto

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// Revisions bind complete content and its logical size. Empty means absent.
func ContentRevision(body []byte) string {
	sum := sha256.Sum256(body)
	return fmt.Sprintf("%x:%d", sum, len(body))
}

func RevisionSize(revision string) (int64, error) {
	if revision == "" {
		return 0, nil
	}
	digest, size, ok := strings.Cut(revision, ":")
	if !ok || len(digest) != 64 {
		return 0, fmt.Errorf("invalid file revision")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(size, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid revision size")
	}
	return n, nil
}
