package proto

import "testing"

func TestRelativeLinkTargetsStayInsideShareAtEveryStep(t *testing.T) {
	for _, target := range []string{"../pkg/bin", "missing", "./tool"} {
		if _, err := RelativeLinkTarget(".bin/tool", target); err != nil {
			t.Fatalf("valid %q: %v", target, err)
		}
	}
	for _, target := range []string{"../../secret", "../../S/file", "/tmp/f", "C:/f", "a/../../f", "a/../f", ""} {
		if _, err := RelativeLinkTarget(".bin/tool", target); err == nil {
			t.Fatalf("unsafe %q accepted", target)
		}
	}
}
