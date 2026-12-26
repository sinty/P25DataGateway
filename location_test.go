// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLocationDecode(t *testing.T) {
	token := [4]byte{1, 2, 3, 4}
	header := []byte{7, 0, 0x22, 4, 1, 2, 3, 4}
	check := func(expected string, body ...byte) {
		t.Helper()
		buf := append(header, body...)
		buf[1] = byte(len(buf) - 2)
		state, _, p := parseReport(buf, token)
		if state != expected || (p != nil) != (state == "position") {
			t.Fatal(state, p)
		}
		if p != nil && (p.Latitude != -45 || p.Longitude != -90) {
			t.Fatal("sign or scale", p)
		}
	}
	check("position", 0x34, 1, 2, 3, 4, 5, 0x66, 192, 0, 0, 0, 192, 0, 0, 0)
	check("position", 0x51, 192, 0, 0, 0, 192, 0, 0, 0, 0x81, 1, 0, 0x38)
	check("position", 0x69, 192, 0, 0, 0, 192, 0, 0, 0, 20, 0)
	check("insufficient_accuracy", 0x37, 0x84, 0)
	check("gps_unavailable", 0x37, 0x10)
	check("unsupported_request", 0x37, 10)
	check("radio_error", 0x37, 12, 0x66, 0, 0, 0, 0, 0, 0, 0, 0)
	check("unsupported_report", 0xfe, 0x66, 0, 0, 0, 0, 0, 0, 0, 0)
	check("", 0x37, 0x80)
	check("", 0x37, 0xff, 0xff, 0xff, 0xff, 0x7f)
	check("", 0x37, 0, 0x37, 0)
	check("", 0x34, 0, 0, 0)
	check("", 0x51, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	check("", 0x66, 0, 0, 0, 0, 0, 0, 0)
}

func TestLocationRoundTrip(t *testing.T) {
	g := fixture(t)
	g.c.WebListen = "127.0.0.1:18443"
	const id = 1000001
	const ip = 0x0a19000a
	api := func(method string, auth bool, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/radios/1000001/location", nil)
		if auth {
			r.Header.Set("Authorization", "Bearer "+g.c.Token)
		}
		w := httptest.NewRecorder()
		g.api(w, r)
		if w.Code != want {
			t.Fatalf("HTTP %s expected %d got %d", method, want, w.Code)
		}
		return w.Body.String()
	}
	api("POST", false, 401)
	api("POST", true, 404)
	g.c.LRRP = map[uint32]string{id: "N0BBB-7"}
	api("POST", true, 404)
	g.c.LRRP[id] = "N0AAA-7"
	api("POST", true, 409)
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	g.handle(frame{op: up, id: id, ip: ip, sid: 57, req: 3600000, flags: 1})
	api("POST", true, 409)
	p := g.peers[id]
	p.jobs = nil
	p.ready = true
	api("POST", true, 202)
	api("POST", true, 429)
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	g.host = server
	receive := func(run func()) frame {
		c := make(chan frame, 1)
		go func() { client.SetReadDeadline(time.Now().Add(time.Second)); f, _ := readFrame(client); c <- f }()
		run()
		return <-c
	}
	txFrame := receive(func() { g.dispatch(p, time.Now()) })
	dst, port, body := decodeIP(txFrame.data, serverIP)
	if dst != ip || port != locationPort || txFrame.op != tx || len(body) != 8 || [4]byte(body[:4]) != [4]byte{5, 6, 0x22, 4} {
		t.Fatal("invalid request")
	}
	ack := frame{op: status, id: id, sid: 57, req: txFrame.req, ip: ip, flags: 4}
	g.handle(ack)
	if p.location.State != "queued" || p.pending != nil {
		t.Fatal("busy")
	}
	second := receive(func() { g.dispatch(p, time.Now().Add(2*time.Second)) })
	if second.req == txFrame.req || p.location.State != "sent" {
		t.Fatal("retry")
	}
	ack.flags = 2
	g.handle(ack)
	if p.location.State != "sent" {
		t.Fatal("late ack")
	}
	data := append(body, 0x66, 64, 0, 0, 0, 64, 0, 0, 0)
	data[0], data[1] = 7, 15
	reply := func(sid, dst uint32) {
		g.handle(frame{op: rx, id: id, sid: sid, ip: ip, data: packet(ip, dst, locationPort, 3, data)})
	}
	reply(58, serverIP)
	reply(57, ip+1)
	data[7] ^= 1
	reply(57, serverIP)
	data[7] ^= 1
	if p.location.State != "sent" || p.location.Point != nil || len(g.tracks) != 0 {
		t.Fatal("unmatched reply")
	}
	fin := receive(func() { reply(57, serverIP) })
	if fin.op != finish || fin.req != second.req || p.pending != nil {
		t.Fatal("early receipt")
	}
	if !strings.Contains(api("GET", true, 200), "{\"latitude\":45,\"longitude\":90}") {
		t.Fatal("position")
	}
	if g.tracks[id] == nil || len(g.tracks[id].samples) != 1 {
		t.Fatal("missing matched LRRP point")
	}
	if len(g.aprsOut) > 0 || count(g, "1=1") != 0 {
		t.Fatal("unexpected external message")
	}
	var n int
	if err := g.db.QueryRow("SELECT count(*) FROM positions").Scan(&n); err != nil || n != 0 {
		t.Fatal("persisted LRRP")
	}
	p.location.started = time.Now().Add(-time.Minute)
	api("POST", true, 202)
	third := receive(func() { g.dispatch(p, time.Now().Add(3*time.Second)) })
	if third.op != tx || third.req == 0 {
		t.Fatal("missing third request")
	}
	ack.req = third.req
	g.handle(ack)
	if p.location.State != "air_ack" || p.location.Point != nil {
		t.Fatal("ACK is not a fix")
	}
	p.location.started = time.Now().Add(-31 * time.Second)
	if !strings.Contains(api("GET", true, 200), "timeout") {
		t.Fatal("timeout")
	}
	p.location.started = time.Now().Add(-5 * time.Minute)
	api("GET", true, 404)
}
