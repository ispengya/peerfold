//go:build linux

package service

import "testing"

// TestQuoteDesktopArg pins the XDG Exec= quoting used by SetAutoStart.
func TestQuoteDesktopArg(t *testing.T) {
	cases := []struct{ in, want string }{
		{"server", "server"},
		{"--daemon", "--daemon"},
		{"", `""`},
		{"a b", `"a b"`},
		{`C:\path\to`, `"C:\\path\\to"`},
		{`say "hi"`, `"say \"hi\""`},
	}
	for _, c := range cases {
		if got := quoteDesktopArg(c.in); got != c.want {
			t.Errorf("quoteDesktopArg(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestSetRemoveAutoStartRoundTrip pins the XDG autostart helpers against the
// real ~/.config/autostart directory. It is allowed to write there because the
// path is derived from UserHomeDir, which tests already use for pid files.
func TestSetRemoveAutoStartRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const component = "client-autostarttest"
	defer RemoveAutoStart(component)

	if err := SetAutoStart(component, "client --daemon"); err != nil {
		t.Fatalf("SetAutoStart: %v", err)
	}
	if !HasAutoStart(component) {
		t.Fatal("HasAutoStart = false after SetAutoStart")
	}
	if err := RemoveAutoStart(component); err != nil {
		t.Fatalf("RemoveAutoStart: %v", err)
	}
	if HasAutoStart(component) {
		t.Fatal("HasAutoStart = true after RemoveAutoStart")
	}
}
