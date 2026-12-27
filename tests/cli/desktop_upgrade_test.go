package main

import (
	"github.com/ispengya/peerfold/internal/config"
	"os"
	"testing"
)

func TestPrepareUpdateRequiresConfirmationAndPreservesSettings(t *testing.T) {
	guideHome(t)
	path, _ := config.ClientPath("upgrade-test")
	cfg := config.Config{ClientName: "upgrade-test", Token: "preserved-token", Paused: false}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	reply := callDesktopForTest(t, desktopRequest{Action: "prepare_update"})
	after, _ := os.ReadFile(path)
	if reply.OK || string(before) != string(after) {
		t.Fatal("unconfirmed update changed settings")
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "prepare_update", Confirm: true})
	if !reply.OK {
		t.Fatal(reply.Error)
	}
	got, err := config.Load(path)
	if err != nil || !got.Paused || got.Token != cfg.Token || got.ClientName != cfg.ClientName {
		t.Fatalf("settings lost: %+v %v", got, err)
	}
}
