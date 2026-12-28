//go:build !darwin

package mount

import (
	"github.com/winfsp/cgofuse/fuse"
	"testing"
)

func TestLockRequestsNeverClaimUnimplementedProtection(t *testing.T) {
	h := &cgofuseHost{m: newTestMount(t)}
	if c := h.Lock("/a", 0, &Lock_t{}, 1); c != -EOPNOTSUPP {
		t.Fatal(c)
	}
	if c := h.Flock("/a", 0, 1); c != -EOPNOTSUPP {
		t.Fatal(c)
	}
	if c := h.Utimens3("/a", []fuse.Timespec{{Nsec: -1}, {}}, 1); c != -EINVAL {
		t.Fatal(c)
	}
}
