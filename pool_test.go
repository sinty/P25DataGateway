// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func testPool() frame {
	return frame{op: ipPool, flags: 1, ip: 0x0a19000a, req: 0x0a190029,
		data: []byte{0, 15, 66, 65, 0, 15, 66, 66}}
}

// Two sequences of synthetic P25D v1 frames emitted by the C++ modem test.
// The first registers an APX-style alias, the second checks a restored lease.
func TestHostPoolFrames(t *testing.T) {
	stream, err := os.Open("testdata/host-pool-v1.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	read := func(op byte) frame {
		f, err := readFrame(stream)
		if err != nil || f.op != op {
			t.Fatalf("want op %d, received %d (%v)", op, f.op, err)
		}
		return f
	}
	g := fixture(t)
	id := read(hello).id
	if id != g.c.Node {
		t.Fatal("wrong node")
	}
	for _, op := range []byte{ipPool, snapshot, up, ipChanged, rx} {
		g.handle(read(op))
	}
	p := g.peers[id]
	if p == nil || !p.alias || p.ip != 0x0a19000a || len(p.jobs) != 1 || p.jobs[0].kind != "ars" {
		t.Fatal("ARS not accepted")
	}
	h := fixture(t)
	for _, op := range []byte{ipPool, snapshot, up} {
		h.handle(read(op))
	}
	p = h.peers[id]
	if p == nil || !p.recovering || !p.alias {
		t.Fatal("missing recovery probe")
	}
	// Match the test host's synthetic request counter. Use the actual TX
	// to arm the service-response timer and consume the queued STATUS.
	queued := read(status)
	h.request = queued.req - 1
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	h.host = server
	probe := make(chan frame, 1)
	go func() {
		client.SetReadDeadline(time.Now().Add(time.Second))
		r, _ := readFrame(client)
		probe <- r
	}()
	h.dispatch(p, time.Now().Add(4*time.Second))
	q := <-probe
	if q.op != tx || q.ip != p.ip || q.req != queued.req || q.sid != queued.sid || q.ip != queued.ip {
		t.Fatal("unexpected TX or STATUS")
	}
	h.handle(queued)
	queued.flags = 2 // emulate the separate radio ACK
	h.handle(queued)
	h.handle(read(rx))
	if !p.ready || p.recovering || !p.ars {
		t.Fatal("restored TMS response was rejected")
	}
}

func TestPoolLimits(t *testing.T) {
	full := testPool()
	full.data = make([]byte, 32*4)
	for i := uint32(0); i < 32; i++ {
		be.PutUint32(full.data[i*4:], 1000032-i)
	}
	all := parsePool(full)
	if all == nil || len(all.address) != 32 || all.address[1000032] != full.ip || all.address[1000001] != full.req {
		t.Fatal("address order or capacity")
	}
	full.req++
	full.data = be.AppendUint32(full.data, 1000033)
	if parsePool(full) != nil {
		t.Fatal("accepted more than 32 reservations")
	}
	for _, mutate := range []func(*frame){
		func(f *frame) { f.req = f.ip },
		func(f *frame) { f.req++; f.ip = f.req + 1 },
		func(f *frame) { f.req += 256 },
		func(f *frame) { f.ip = serverIP - 1; f.req = serverIP + 1 },
		func(f *frame) { f.ip = 0xd0000001; f.req = f.ip + 32 },
		func(f *frame) { f.data[3]++ },
		func(f *frame) { be.PutUint32(f.data, 2) },
		func(f *frame) { f.data = f.data[:7] },
		func(f *frame) { f.flags = 3 },
	} {
		f := testPool()
		mutate(&f)
		if parsePool(f) != nil {
			t.Fatal("bad policy accepted", f)
		}
	}
}

func TestPoolReorderedIDs(t *testing.T) {
	g := fixture(t)
	f := testPool()
	g.handle(f)
	const id = 1000001
	g.remember(&radio{id: id, ip: f.ip, ready: true, ars: true, expires: time.Now().Add(time.Hour)})
	var n int
	if err := g.db.QueryRow("SELECT count(*) FROM registrations").Scan(&n); err != nil || n != 1 {
		t.Fatal("strict lease missing", err)
	}
	f.data[3], f.data[7] = f.data[7], f.data[3]
	g.pool = parsePool(f)
	g.recoverSessions()
	if err := g.db.QueryRow("SELECT count(*) FROM registrations").Scan(&n); err != nil || n != 0 {
		t.Fatal("lease survived reassignment", err)
	}
}

func TestPoolAPIAndRecovery(t *testing.T) {
	g := fixture(t)
	f := testPool()
	const id = 1000001
	g.handle(f)
	get := func(path string) map[string]any {
		r := httptest.NewRequest("GET", "/api/v1/"+path, nil)
		r.Header.Set("Authorization", "Bearer "+g.c.Token)
		w := httptest.NewRecorder()
		g.api(w, r)
		var out map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(path, w.Code)
		}
		return out
	}
	if info := get("radios/1000001"); info["reservedIP"] != "10.25.0.10" || info["registered"] != false || info["ip"] != nil {
		t.Fatal(info)
	}
	if info := get("radios/1000002"); info["reservedIP"] != "10.25.0.11" {
		t.Fatal(info)
	}
	if info := get("health")["ipPool"].(map[string]any); info["last"] != "10.25.0.41" {
		t.Fatal(info)
	}
	g.handle(frame{op: up, id: id, ip: f.ip + 1, sid: 8, req: 100000})
	if len(g.peers) > 0 {
		t.Fatal("borrowed a reservation")
	}
	g.handle(frame{op: up, id: id, ip: f.ip, sid: 8, req: 100000})
	g.handle(frame{op: ipChanged, id: id, ip: motorolaIP(id), sid: 8})
	if g.peers[id].ip != f.ip || g.peers[id].alias {
		t.Fatal("escaped the pool")
	}
	g.handle(frame{op: ipChanged, id: id, ip: f.ip, sid: 8, flags: rfAlias})
	if info := get("radios/1000001"); info["rfIP"] != "208.244.36.17" || info["ip"] != "10.25.0.10" {
		t.Fatal(info)
	}
	p := g.peers[id]
	p.ars, p.ready = true, true
	g.remember(p)
	g.release(p)
	other, e := openGateway(g.c)
	if e != nil {
		t.Fatal(e)
	}
	defer other.db.Close()
	other.handle(f)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	other.host = b
	done := make(chan struct{})
	go func() { defer close(done); other.handle(frame{op: snapshot, flags: 1}) }()
	a.SetReadDeadline(time.Now().Add(2 * time.Second))
	r, err := readFrame(a)
	<-done
	if err != nil || r.op != restore || r.ip != f.ip || r.flags != rfAlias || r.id != id {
		t.Fatal("invalid RESTORE", r, err)
	}
	other.handle(frame{op: up, id: id, ip: f.ip, sid: 9, flags: rfAlias | 3, req: r.req})
	if !other.peers[id].recovering || !other.peers[id].alias || other.peers[id].ready {
		t.Fatal("missing probe")
	}
	// A later change of policy must invalidate a previous RF alias.
	strict := testPool()
	strict.flags = 0
	g.pool = parsePool(strict)
	g.recoverSessions()
	var rows int
	if e := g.db.QueryRow("SELECT count(*) FROM registrations").Scan(&rows); e != nil || rows != 0 {
		t.Fatal(e, rows)
	}
	g.handle(frame{op: up, id: id, ip: f.ip, sid: 10, req: 100000, flags: rfAlias})
	if len(g.peers) > 0 {
		t.Fatal("strict policy accepted alias")
	}
	g.handle(frame{op: up, id: id, ip: f.ip, sid: 10, req: 100000})
	if info := get("radios/1000001"); info["rfIP"] != "10.25.0.10" {
		t.Fatal(info)
	}
}

func TestUpgradeLegacyRegistration(t *testing.T) {
	g := fixture(t)
	_, err := g.db.Exec("DROP TABLE registrations; CREATE TABLE registrations(node INTEGER,id INTEGER,callsign TEXT,ip INTEGER,expires_ms INTEGER,PRIMARY KEY(node,id)); INSERT INTO registrations VALUES(1,2,'OLD',3,4)")
	if err != nil {
		t.Fatal(err)
	}
	h, err := openGateway(g.c)
	if err != nil {
		t.Fatal(err)
	}
	defer h.db.Close()
	var alias bool
	if err = h.db.QueryRow("SELECT alias FROM registrations WHERE callsign='OLD'").Scan(&alias); err != nil || alias {
		t.Fatal(err, alias)
	}
}
