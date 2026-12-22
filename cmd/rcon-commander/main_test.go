// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"testing"
)

func TestParseSeed(t *testing.T) {
	in, err := parseSeed("name=Home,host=127.0.0.1,rconPort=7777,passwordFile=/p/x,runtime=systemd,unit=firestorm-server,userUnit=true,tags=a;b")
	if err != nil || in.Name != "Home" || in.RconPort != 7777 || !in.UserUnit || in.Unit != "firestorm-server" || len(in.Tags) != 2 || in.PasswordFile != "/p/x" {
		t.Fatalf("%+v %v", in, err)
	}
	if _, err := parseSeed("bogus=1"); err == nil {
		t.Fatal("unknown key accepted")
	}
}

func TestParsePrefixes(t *testing.T) {
	p, err := parsePrefixes("10.0.0.0/8, 192.168.1.5 ,::1")
	if err != nil || len(p) != 3 || p[1].Bits() != 32 || p[2].Bits() != 128 {
		t.Fatalf("%v %v", p, err)
	}
	if _, err := parsePrefixes("not-an-ip"); err == nil {
		t.Fatal("garbage accepted")
	}
	if p, _ := parsePrefixes(""); len(p) != 0 {
		t.Fatal("empty list must stay empty")
	}
}

func TestWithPublicHost(t *testing.T) {
	base := []string{"localhost", "127.0.0.1"}
	if got := withPublicHost(base, ""); len(got) != 2 {
		t.Fatal(got)
	}
	got := withPublicHost(base, "https://panel.example.org:8443")
	if len(got) != 3 || got[2] != "panel.example.org" {
		t.Fatal(got)
	}
	if got := withPublicHost([]string{"*"}, "https://panel.example.org"); len(got) != 1 {
		t.Fatal(got)
	}
	if got := withPublicHost([]string{"Panel.Example.org"}, "https://panel.example.org"); len(got) != 1 {
		t.Fatal(got)
	}
}
