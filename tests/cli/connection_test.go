package main

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/identity"
)

func TestConnectionInformationRoundTrip(t *testing.T) {
	code := identity.LoginCode{Fingerprint: strings.Repeat("a", 64), Secret: "guide-enrollment"}
	for _, address := range []string{"192.168.1.20:7000", "server.local:443", "[2001:db8::1]:7000"} {
		raw := connectionInfo(address, code)
		got, login, err := parseConnectionInfo(raw)
		if err != nil || got != address || login != code {
			t.Fatalf("connection round trip failed: %v", err)
		}
	}
}

func TestConnectionInformationRejectsMalformedInput(t *testing.T) {
	code := identity.LoginCode{Fingerprint: strings.Repeat("a", 64), Secret: "guide-enrollment"}
	valid := connectionInfo("192.168.1.20:7000", code)
	for _, raw := range []string{
		"https://join?address=192.168.1.20:7000&code=x",
		valid + "&address=other:7000", valid + "&extra=value", valid + "#fragment",
		"peerfold://join?address=host:7000&code=broken", "peerfold://join?address=%zz&code=x",
		connectionInfo("host:0", code), connectionInfo("host:65536", code), connectionInfo("host:no", code),
	} {
		if _, _, err := parseConnectionInfo(raw); err == nil {
			t.Fatal("accepted malformed connection information")
		}
	}
}

func TestConnectionPromptRetriesWithoutLosingProgress(t *testing.T) {
	code := identity.LoginCode{Fingerprint: strings.Repeat("a", 64), Secret: "guide-enrollment"}
	var out bytes.Buffer
	input := "peerfold://join?broken\n" + connectionInfo("host:7000", code) + "\n"
	u := console{bufio.NewReader(strings.NewReader(input)), &out}
	address, got, err := u.connection("")
	if err != nil || address != "host:7000" || got != code {
		t.Fatalf("%v", err)
	}
	input = "host:7000\nbroken\n" + code.String() + "\n"
	u = console{bufio.NewReader(strings.NewReader(input)), &out}
	if address, got, err = u.connection(""); err != nil || address != "host:7000" || got != code {
		t.Fatalf("%v", err)
	}
}

func TestShowInviteIncludesUsableConnectionInfo(t *testing.T) {
	guideHome(t)
	path, _ := config.ServerPath()
	var out bytes.Buffer
	if err := showInvite(role{kind: "server", path: path, cfg: config.Config{Listen: "127.0.0.1:7000"}}, &out); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, line := range strings.Split(out.String(), "\n") {
		if !strings.HasPrefix(line, "peerfold://") {
			continue
		}
		address, _, err := parseConnectionInfo(line)
		if err != nil || address != "127.0.0.1:7000" {
			t.Fatal("unusable invite")
		}
		found = true
	}
	if !found {
		t.Fatal("missing connection information")
	}
}

func TestUpdatingConnectionKeepsPausedRolesPaused(t *testing.T) {
	guideHome(t)
	code := identity.LoginCode{Fingerprint: strings.Repeat("c", 64), Secret: "guide-enrollment"}
	path, _ := config.ClientPath("laptop")
	cfg := config.Config{ClientName: "laptop", AuthName: "laptop", Server: "old.local:7000", Paused: true}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	u := console{bufio.NewReader(strings.NewReader(connectionInfo("new.local:7001", code) + "\ny\n")), &out}
	if err := u.editConnection([]role{{kind: "client", path: path, cfg: cfg}}); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(path)
	if err != nil || saved.Server != "new.local:7001" || !saved.Paused || saved.Token != code.Secret {
		t.Fatal("connection update lost pause or credentials")
	}
	if strings.Contains(out.String(), "已启动") {
		t.Fatal("paused role started")
	}
}
