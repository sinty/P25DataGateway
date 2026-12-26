// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"net"
	"testing"
	"time"
)

// A radio can request ARS again while CAI, TMS and scheduled LRRP are live.
// The old TMS result must not make an unacknowledged registration usable.
func TestARSRefreshTimeoutAndReentry(t *testing.T) {
	const id, ip = 1000001, 0x0a19000a
	g := fixture(t)
	g.c.LRRP = map[uint32]string{id: "N0AAA-7"}
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	g.host = server
	if err := g.savePoll(id, locationPoll{owner: "N0AAA-7", minutes: 1, next: time.Now()}); err != nil {
		t.Fatal(err)
	}
	join := func(sid uint32) {
		g.handle(frame{op: up, id: id, ip: ip, sid: sid, req: 3600000, flags: rfAlias})
	}
	rxUDP := func(port uint16, body []byte) {
		g.handle(frame{op: rx, id: id, ip: ip, sid: g.peers[id].sid,
			data: packet(ip, serverIP, port, 1, body)})
	}
	register := func() {
		rxUDP(arsPort, append([]byte{0, 12, 240, 32, 7}, []byte("1000001\x00\x00")...))
	}
	step := func(port uint16, result byte) {
		t.Helper()
		p := g.peers[id]
		if len(p.jobs) == 0 {
			t.Fatal("expected queued service response")
		}
		ch := make(chan frame, 1)
		go func() {
			client.SetReadDeadline(time.Now().Add(time.Second))
			f, _ := readFrame(client)
			ch <- f
		}()
		g.dispatch(p, p.jobs[0].due)
		f := <-ch
		dst, got, _ := decodeIP(f.data, serverIP)
		if f.op != tx || f.id != id || f.sid != p.sid || dst != ip || got != port {
			t.Fatalf("expected service port %d, got %d", port, got)
		}
		g.handle(frame{op: status, id: id, ip: ip, sid: p.sid, req: f.req, flags: result})
	}
	online := func() {
		t.Helper()
		register()
		step(arsPort, 2)
		step(tmsPort, 2)
		if !g.pollView(id, time.Now()).Paused {
			t.Fatal("link ACK alone resumed polling")
		}
		rxUDP(tmsPort, []byte{0, 2, 191, 0})
		if v := g.pollView(id, time.Now()); v.Paused || v.Minutes != 1 {
			t.Fatal("expected verified TMS and active minute schedule")
		}
	}
	join(1)
	online()
	p := g.peers[id]
	expires := p.expires
	register()
	step(arsPort, 6)
	step(arsPort, 6)
	if p.ars || p.ready || p.pending != nil || !p.expires.Equal(expires) {
		t.Fatal("timeout retained application readiness or changed CAI lease")
	}
	// No ACK for the registration. A separate service response may
	// establish application readiness but must not extend an early lease.
	rxUDP(tmsPort, []byte{0, 2, 191, 0})
	if !p.arsProbe || p.ready || p.ars {
		t.Fatal("unsolicited TMS or missing bounded check")
	}
	step(tmsPort, 2)
	rxUDP(tmsPort, []byte{0, 2, 191, 1})
	if p.ready || p.ars || !g.pollView(id, time.Now()).Paused {
		t.Fatal("link ACK or malformed response reopened services")
	}
	rxUDP(tmsPort, []byte{0, 2, 191, 0})
	if !p.ready || !p.ars || p.arsProbe || !p.expires.Equal(expires) || g.pollView(id, time.Now()).Paused {
		t.Fatal("fresh application proof did not restore the existing lease")
	}
	register()
	step(arsPort, 6)
	step(arsPort, 6)
	step(tmsPort, 6)
	g.dispatch(p, p.probeUntil.Add(time.Millisecond))
	rxUDP(tmsPort, []byte{0, 2, 191, 0})
	if p.arsProbe || p.ars || p.ready || len(p.jobs) != 0 || !p.expires.Equal(expires) {
		t.Fatal("timed out probe repeated or accepted a late response")
	}
	// Advance dispatch without sleeping, with no new packets from the radio.
	later := time.Now().Add(10 * time.Minute)
	g.dispatch(p, later)
	if g.peers[id] != p || !g.pollView(id, later).Paused || p.location != nil {
		t.Fatal("lost CAI or polled without a new registration")
	}
	t.Logf("after 10 min: CAI present, ARS=%t TMS=%t poll paused, queued=%d pending=%t",
		p.ars, p.ready, len(p.jobs), p.pending != nil)
	g.handle(frame{op: down, id: id, ip: ip, sid: 1})
	join(2)
	register()
	step(arsPort, 6)
	step(arsPort, 6)
	if p := g.peers[id]; p.arsProbe || len(p.jobs) != 0 || p.ars || p.ready {
		t.Fatal("initial registration cannot use refresh verification")
	}
	online()
	for _, status := range []byte{3, 4, 5} {
		register()
		step(arsPort, 6)
		step(arsPort, 6)
		step(tmsPort, status)
		rxUDP(tmsPort, []byte{0, 2, 191, 0})
		if p := g.peers[id]; p.arsProbe || p.ready || p.ars || len(p.jobs) != 0 {
			t.Fatal("rejected probe must not allow traffic")
		}
		online()
	}
	register()
	step(arsPort, 6)
	step(arsPort, 6)
	p = g.peers[id]
	g.dispatch(p, p.jobs[0].refreshDeadline)
	if p.pending != nil || len(p.jobs) != 0 || p.arsProbe {
		t.Fatal("probe dispatched after deadline")
	}
	online()
	register()
	step(arsPort, 6)
	step(arsPort, 6)
	step(tmsPort, 2)
	renew := frame{op: rx, id: id, ip: ip, sid: p.sid, req: 3600000,
		data: packet(ip, serverIP, tmsPort, 1, []byte{0, 2, 191, 0})}
	g.handle(renew)
	if p.ready || p.ars || !p.arsProbe {
		t.Fatal("early renewal allowed")
	}
	p.expires = time.Now().Add(50 * time.Second)
	g.handle(renew)
	if !p.ready || !p.ars || p.arsProbe || time.Until(p.expires) < 59*time.Minute {
		t.Fatal("valid final-minute response did not renew")
	}
	register()
	step(arsPort, 6)
	step(arsPort, 6)
	step(tmsPort, 2)
	g.handle(frame{op: down, id: id, ip: ip, sid: p.sid})
	g.handle(renew)
	if g.peers[id] != nil {
		t.Fatal("late probe response revived disconnected radio")
	}
}
