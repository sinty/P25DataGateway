// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"net"
	"testing"
	"time"
)

func TestAPRSSubscriptionsRestart(t *testing.T) {
	g := fixture(t)
	g.command(1000001, "APRS ON")
	g.command(1000001, "SUB BLN0TEST")
	g.command(1000002, "APRS ON")
	g.command(1000002, "APRS OFF")
	h, err := openGateway(g.c)
	if err != nil {
		t.Fatal(err)
	}
	defer h.db.Close()
	if !h.subscribed[1000001]["SELF"] || !h.subscribed[1000001]["BLN0TEST"] || h.subscribed[1000002]["SELF"] || h.aprsOnline || h.verified {
		t.Fatal("bad restored state")
	}
}

func TestRecoverAfterHostRestart(t *testing.T) {
	g := fixture(t)
	const id = 1000001
	const ip = 0xd0f42411
	g.c.Welcome = "Do not repeat"
	g.handle(frame{op: up, id: id, ip: ip, sid: 57, req: 100000, flags: 1})
	old := g.peers[id]
	old.probeUntil = time.Now().Add(time.Second)
	service := frame{op: rx, id: id, ip: ip, sid: 57, data: packet(ip, serverIP, tmsPort, 20, []byte{0, 2, 191, 0})}
	g.handle(service)
	if !old.ready {
		t.Fatal("no initial TMS verification")
	}
	g.release(old)
	// A disconnected host must not lose queued mail across an actual DB close.
	if _, err := g.insert(2, id, "offline", "queued", "api"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.insert(2, id, "unknown outcome", "air_ack", "api"); err != nil {
		t.Fatal(err)
	}
	if err := g.db.Close(); err != nil {
		t.Fatal(err)
	}
	other, err := openGateway(g.c)
	if err != nil {
		t.Fatal(err)
	}
	defer other.db.Close()
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	other.host = server
	receive := func(run func()) frame {
		c := make(chan frame, 1)
		go func() { client.SetReadDeadline(time.Now().Add(time.Second)); f, _ := readFrame(client); c <- f }()
		run()
		return <-c
	}
	r := receive(func() { other.handle(frame{op: snapshot, flags: 1}) })
	if r.op != restore || r.id != id || r.ip != ip || r.req == 0 || r.req > 100000 || len(other.peers) > 0 {
		t.Fatal("restore request", r)
	}
	other.handle(frame{op: up, id: id, ip: ip, sid: 1, req: r.req, flags: 3})
	p := other.peers[id]
	service.sid = 1
	other.handle(service)
	if !p.recovering || p.ready {
		t.Fatal("unsolicited response")
	}
	probe := receive(func() { other.dispatch(p, time.Now().Add(4*time.Second)) })
	if probe.op != tx || probe.id != id {
		t.Fatal("probe")
	}
	other.handle(frame{op: status, id: id, sid: 1, ip: ip, req: probe.req, flags: 2})
	if p.ready || !p.recovering {
		t.Fatal("radio ACK is not sufficient")
	}
	other.dispatch(p, time.Now())
	if count(other, "status='queued'") != 1 || count(other, "status='uncertain'") != 1 || p.pending != nil {
		t.Fatal("mail sent before application verification or replayed after an ambiguous ACK")
	}
	other.handle(service)
	if !p.ready || p.recovering || count(other, "origin='welcome'") != 0 {
		t.Fatal("recovery")
	}
	mail := receive(func() { other.dispatch(p, time.Now().Add(4*time.Second)) })
	dst, port, body := decodeIP(mail.data, serverIP)
	src, seq, text := decodeText(body)
	if mail.op != tx || mail.sid != p.sid || dst != ip || port != tmsPort || src != 2 || text != "offline" {
		t.Fatal("lost offline mail")
	}
	other.handle(frame{op: status, id: id, sid: p.sid, ip: ip, req: mail.req, flags: 2})
	receipt := frame{op: rx, id: id, sid: p.sid, ip: ip, data: packet(ip, serverIP, tmsPort, 21, []byte{0, 3, 191, 0, seq})}
	other.handle(receipt)
	other.handle(receipt)
	if count(other, "status='delivered'") != 1 || count(other, "status='uncertain'") != 1 || count(other, "status='queued'") != 0 {
		t.Fatal("incorrect receipt after restart")
	}
	// Advance to the final minute. A radio ACK without the matching
	// service response must not extend the prior deadline.
	p.expires = time.Now().Add(54 * time.Second)
	until := p.expires
	other.dispatch(p, time.Now())
	if !p.refreshing || len(p.jobs) != 1 {
		t.Fatal("missing standby check")
	}
	recheck := receive(func() { other.dispatch(p, time.Now().Add(4*time.Second)) })
	other.handle(frame{op: status, id: id, sid: 1, ip: ip, req: recheck.req, flags: 2})
	if !p.expires.Equal(until) {
		t.Fatal("renewed by ACK")
	}
	service.req = 3600000
	other.handle(service)
	if p.refreshing || time.Until(p.expires) < 59*time.Minute || count(other, "origin='welcome'") != 0 {
		t.Fatal("no renewal or repeated welcome")
	}
	other.handle(frame{op: down, id: id, sid: 1})
	var n int
	if err := other.db.QueryRow("SELECT count(*) FROM registrations").Scan(&n); err != nil || n != 0 {
		t.Fatal("disconnect retained", err)
	}
}

func TestRejectStaleLeases(t *testing.T) {
	g := fixture(t)
	for _, tc := range []struct {
		name string
		ip   uint32
		ms   int64
	}{
		{"N0AAA", 0xd0f42411, -1}, {"N0AAA", 0xd0f42411, 3700000}, {"OTHER", 0xd0f42411, 60000}, {"N0AAA", 0xd0f42412, 60000},
	} {
		if _, e := g.db.Exec("INSERT INTO registrations(node,id,callsign,ip,expires_ms) VALUES(?,?,?,?,?)", g.c.Node, 1000001, tc.name, tc.ip, time.Now().UnixMilli()+tc.ms); e != nil {
			t.Fatal(e)
		}
		g.recoverSessions()
		var n int
		if e := g.db.QueryRow("SELECT count(*) FROM registrations").Scan(&n); e != nil || n != 0 {
			t.Fatal("stale registration", tc)
		}
	}
}

func TestMissedDisconnect(t *testing.T) {
	g := fixture(t)
	g.remember(&radio{id: 1000001, ip: 0xd0f42411, ars: true, ready: true, expires: time.Now().Add(time.Minute)})
	g.handle(frame{op: snapshot})
	var n int
	if err := g.db.QueryRow("SELECT count(*) FROM registrations").Scan(&n); err != nil || n != 0 {
		t.Fatal("live host snapshot overrides stale database", err)
	}
}

func TestSilentRadioCannotRenew(t *testing.T) {
	g := fixture(t)
	const id = 1000001
	const ip = 0xd0f42411
	start := time.Now()
	p := &radio{id: id, sid: 9, ip: ip, ars: true, ready: true, expires: start.Add(54 * time.Second)}
	g.peers[id] = p
	g.remember(p)
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	g.host = server
	for attempt := 1; attempt <= 2; attempt++ {
		now := time.Now()
		if attempt == 2 {
			// push() timestamps jobs against the wall clock. Move only
			// the service deadline, without skipping the new job delay.
			p.probeUntil = now.Add(-time.Millisecond)
		}
		g.dispatch(p, now)
		if !p.refreshing || len(p.jobs) != 1 {
			t.Fatal("missing scheduled probe", attempt)
		}
		ch := make(chan frame, 1)
		go func() {
			client.SetReadDeadline(time.Now().Add(time.Second))
			f, _ := readFrame(client)
			ch <- f
		}()
		g.dispatch(p, now.Add(4*time.Second))
		f := <-ch
		if f.op != tx || f.id != id || f.sid != 9 {
			t.Fatal("wrong probe", f)
		}
		g.handle(frame{op: status, id: id, ip: ip, sid: 9, req: f.req, flags: 2})
	}
	g.dispatch(p, start.Add(42*time.Second))
	if len(p.jobs) != 0 || p.probes != 2 || !p.probeUntil.IsZero() {
		t.Fatal("unbounded retry")
	}
	g.handle(frame{op: rx, id: id, ip: ip, sid: 9, req: 3600000, data: packet(ip, serverIP, tmsPort, 20, []byte{0, 2, 191, 0})})
	g.dispatch(p, start.Add(55*time.Second))
	var n int
	if err := g.db.QueryRow("SELECT count(*) FROM registrations").Scan(&n); err != nil || n != 0 || g.peers[id] != nil {
		t.Fatal("late response revived registration", err)
	}
}
