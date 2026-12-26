package service

import "testing"

func TestMenuRoleLockRejectsDuplicateAndReleases(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	release, err := LockRole("server")
	if err != nil {
		t.Fatal(err)
	}

	if extra, err := LockRole("server"); err == nil {
		extra()
		t.Fatal("accepted concurrent role")
	}
	release()
	next, err := LockRole("server")
	if err != nil {
		t.Fatal(err)
	}
	next()
}
