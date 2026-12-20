// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRoster(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRosterAdmin(t *testing.T) {
	dir := t.TempDir()
	ids, file := filepath.Join(dir, "ids"), filepath.Join(dir, "radios")
	writeRoster(t, ids, "1000001 N0AAA\n1000002 N0BBB\n1000003 N0AAA\n1000004 N0CCC\n")
	const first = "1000001 7\n"
	writeRoster(t, file, first)
	cmd := func(args string, want string) {
		t.Helper()
		var b strings.Builder
		err := rosterCommand(&b, file, ids, 1000001, strings.Fields(args))
		if want == "" {
			if err == nil || b.Len() != 0 {
				t.Fatal("expected rejection", args)
			}
			return
		}
		if err != nil || b.String() != want {
			t.Fatal(args, b.String(), err)
		}
		if args != "list" {
			writeRoster(t, file, b.String())
		}
	}
	for _, args := range []string{"remove 1000001", "remove 1000002", "add 1000003 7", "add 1000001 9", "add 1 1", "add 2 0", "add 777 5", "add 1000002 16", "add 1000002 -", "ssid 1000002 5", "add 1000002 08", "list -", "remove 1000001 -", "add 1000002 7 extra"} {
		cmd(args, "")
	}
	cmd("add 1000002 7", first+"1000002 7\n")
	cmd("add 1000003 0", first+"1000002 7\n1000003 0\n")
	cmd("remove 1000002", first+"1000002 -\n1000003 0\n")
	cmd("list", "slot=1 id=1000001 callsign=N0AAA ssid=7 aprs=N0AAA-7\nslot=3 id=1000003 callsign=N0AAA ssid=0 aprs=N0AAA\n")
	cmd("add 1000004 8", first+"1000004 8\n1000003 0\n")
	cmd("ssid 1000003 7", "")
	cmd("ssid 1000003 9", first+"1000004 8\n1000003 9\n")
	for _, bad := range []string{"", "1000001 -\n", "1000002 7\n", first + first, first + "1000002 7\r\n", first + "1000002 7", first + "1000002  7\n", first + "16777215 0\n"} {
		writeRoster(t, file, bad)
		cmd("list", "")
	}
	full := first
	for i := 2; i <= 32; i++ {
		full += fmt.Sprintf("%d 7\n", 1000000+i)
	}
	writeRoster(t, file, full)
	rows, err := readRoster(file, 1000001)
	if err != nil || len(rows.active()) != 32 {
		t.Fatal("capacity", err)
	}
	if _, err = rows.change([]string{"add", "1000033", "0"}); err == nil {
		t.Fatal("accepted a 33rd station")
	}
	writeRoster(t, file, full+"1000033 0\n")
	if _, err = readRoster(file, 1000001); err == nil {
		t.Fatal("accepted excess rows")
	}
}

func TestManagedRoster(t *testing.T) {
	g := fixture(t)
	c := g.c
	c.RadiosFile = filepath.Join(filepath.Dir(c.Directory), "radios")
	const a, b = 1000001, 1000002
	const active = "1000001 7\n1000002 8\n"
	writeRoster(t, c.RadiosFile, active)
	if _, err := openGateway(c); err == nil {
		t.Fatal("ambiguous sources")
	}
	c.Radios = nil
	g.setSub(a, "SELF", true)
	g.setSub(b, "SELF", true)
	reopen := func(s string) {
		t.Helper()
		if err := g.db.Close(); err != nil {
			t.Fatal(err)
		}
		writeRoster(t, c.RadiosFile, s)
		var e error
		g, e = openGateway(c)
		if e != nil {
			t.Fatal(e)
		}
	}
	reopen(active)
	defer func() { g.db.Close() }()
	if !g.subscribed[a]["SELF"] || !g.subscribed[b]["SELF"] {
		t.Fatal("initial migration")
	}
	wrong := testPool()
	wrong.data[3], wrong.data[7] = wrong.data[7], wrong.data[3]
	g.handle(wrong)
	g.handle(frame{op: snapshot})
	if g.connected || g.pool != nil {
		t.Fatal("accepted a mismatched or absent pool")
	}
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	if !g.connected || g.pool.address[b] != 0x0a19000b {
		t.Fatal("host mapping")
	}
	for _, id := range []uint32{a, b} {
		g.handle(frame{op: pos, id: id, data: make([]byte, 6)})
		if _, err := g.db.Exec("INSERT INTO registrations VALUES(?,?,?,?,?,0)", c.Node, id, g.calls[id], g.pool.address[id], 123456789); err != nil {
			t.Fatal(err)
		}
		if _, err := g.insert(2, id, "pending", "queued", "api"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.insert(b, a, "pending", "queued", "route"); err != nil {
		t.Fatal(err)
	}
	reopen("1000001 7\n1000002 -\n")
	g.handle(testPool())
	g.handle(frame{op: up, id: b, sid: 1, ip: 0x0a19000b, req: 3600000})
	if len(g.calls) != 1 || g.peers[b] != nil || !g.subscribed[a]["SELF"] || count(g, "status='held'") != 2 || count(g, "status='queued'") != 1 {
		t.Fatal("revocation isolation")
	}
	for _, table := range []string{"positions", "subscriptions", "registrations"} {
		var id uint32
		var n int
		if e := g.db.QueryRow("SELECT count(*),min(id) FROM "+table).Scan(&n, &id); e != nil || n != 1 || id != a {
			t.Fatal("unexpected saved state", table, n, id, e)
		}
	}
	reopen(active)
	if g.subscribed[b]["SELF"] || count(g, "destination=1000002 AND status='queued'") != 0 {
		t.Fatal("re-inherited revoked state")
	}
	g.setSub(b, "SELF", true)
	reopen("1000001 7\n1000002 9\n")
	if g.subscribed[b]["SELF"] || g.address(b) != "N0BBB-9" || !g.subscribed[a]["SELF"] {
		t.Fatal("SSID change")
	}
	g.setSub(b, "SELF", true)
	writeRoster(t, c.Directory, "1000001 N0AAA\n1000002 N0CCC\n")
	reopen("1000001 7\n1000002 9\n")
	if g.subscribed[b]["SELF"] || g.address(b) != "N0CCC-9" {
		t.Fatal("callsign change")
	}
}
