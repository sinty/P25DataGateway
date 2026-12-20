package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) *gateway {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "DMRIds.dat")
	if e := os.WriteFile(file, []byte("1000001\tN0AAA\tTest\n1000002 N0BBB Other\n"), 0600); e != nil {
		t.Fatal(e)
	}
	g, e := openGateway(config{Node: 1000001, Port: 42030, Token: strings.Repeat("x", 32), Database: filepath.Join(dir, "data.db"), Directory: file, Radios: map[uint32]int{1000001: 7, 1000002: 8}, Echo: true, Route: true, APRS: aprsConfig{Enable: true, Server: "127.0.0.1:0", LoginID: 1000001, Groups: []string{"BLN0TEST"}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { g.db.Close() })
	return g
}
func count(g *gateway, cond string) int {
	var n int
	if e := g.db.QueryRow("SELECT count(*) FROM messages WHERE " + cond).Scan(&n); e != nil {
		panic(e)
	}
	return n
}
func TestRadioID(t *testing.T) {
	g := fixture(t)
	if g.calls[1000001] != "N0AAA" || g.address(1000001) != "N0AAA-7" {
		t.Fatal("lookup")
	}
	if _, e := directory(g.c.Directory, map[uint32]int{777: 0}); e == nil {
		t.Fatal("unknown id")
	}
	g.handle(frame{op: up, id: 777, sid: 5, ip: 77})
	if len(g.peers) > 0 {
		t.Fatal("unauthorized")
	}
	g.handle(frame{op: pos, id: 1000001, data: []byte{0, 0, 1, 128, 0, 1}})
	var lon float64
	if g.db.QueryRow("SELECT lon FROM positions").Scan(&lon) != nil || lon >= 0 {
		t.Fatal("GPS")
	}
}
func TestWire(t *testing.T) {
	for _, s := range []string{"Привет 📻", strings.Repeat("Щ", 200)} {
		b := packet(serverIP, 1234, 4007, 50, encodeText(1000001, 28, s))
		f := frame{op: tx, id: 1000001, sid: 1, req: 15, ip: 1234, data: b}
		x, e := readFrame(strings.NewReader(string(f.bytes())))
		if e != nil {
			t.Fatal(e)
		}
		dst, port, p := decodeIP(x.data, serverIP)
		id, seq, out := decodeText(p)
		if dst != 1234 || port != 4007 || out != s || seq != 28 || id != 1000001 {
			t.Fatal("TMS mismatch")
		}
		b[len(b)-1] ^= 1
		if _, _, p = decodeIP(b, serverIP); p != nil {
			t.Fatal("checksum")
		}
	}
	if validText(strings.Repeat("X", 201)) || validText(strings.Repeat("📻", 101)) {
		t.Fatal("bound")
	}
}
func TestSession(t *testing.T) {
	g := fixture(t)
	client, server := net.Pipe()
	g.host = server
	defer client.Close()
	defer server.Close()
	const id = 1000001
	const ip = 0xd0f42411
	emit := func(op byte, data []byte, req uint32, flags byte) {
		g.handle(frame{op: op, id: id, ip: ip, sid: 1, req: req, data: data, flags: flags})
	}
	g.handle(frame{op: up, id: id, sid: 1, ip: 0x0a0f4241, req: 3600000})
	emit(ipChanged, nil, 3600000, 0)
	p := g.peers[id]
	if p.ip != ip {
		t.Fatal("address")
	}
	send := func(port uint16, data []byte) { emit(rx, packet(ip, serverIP, port, 1, data), 0, 0) }
	next := func(port uint16) []byte {
		ch := make(chan frame, 1)
		go func() { client.SetReadDeadline(time.Now().Add(time.Second)); f, _ := readFrame(client); ch <- f }()
		g.dispatch(p, time.Now().Add(4*time.Second))
		f := <-ch
		if f.id != id || f.sid != 1 || f.op != tx {
			t.Fatalf("missing TX %v", f)
		}
		dst, v, b := decodeIP(f.data, serverIP)
		if v != port || dst != ip {
			t.Fatal("packet")
		}
		emit(status, nil, f.req, 2)
		return b
	}
	send(4005, append([]byte{0, 12, 240, 32, 7}, []byte("1000002\x00\x00")...))
	if len(p.jobs) != 0 {
		t.Fatal("ARS mismatch")
	}
	send(4005, append([]byte{0, 12, 240, 32, 7}, []byte("1000001\x00\x00")...))
	if string(next(4005)) != "\x00\x02\xbf\x01" || !p.ars {
		t.Fatal("ARS")
	}
	if string(next(4007)) != "\x00\x03\xf0\x00\x03" {
		t.Fatal("probe")
	}
	send(4007, []byte{0, 2, 191, 0})
	if !p.ready {
		t.Fatal("TMS not ready")
	}
	msg := strings.Repeat("L", 200)
	send(4007, encodeText(2, 7, msg))
	if string(next(4007)) != "\x00\x03\xbf\x00\x07" {
		t.Fatal("receipt")
	}
	_, seq, s := decodeText(next(4007))
	if s != msg || count(g, "status='air_ack'") != 1 {
		t.Fatal("echo")
	}
	send(4007, []byte{0, 3, 191, 0, seq + 1})
	if count(g, "status='delivered'") != 0 {
		t.Fatal("stale ack")
	}
	send(4007, []byte{0, 3, 191, 0, seq})
	if count(g, "status='delivered'") != 1 {
		t.Fatal("no ack")
	}
	send(4007, encodeText(1000002, 8, "offline"))
	send(4007, encodeText(1000002, 8, "offline"))
	if count(g, "destination=1000002 AND status='queued'") != 1 {
		t.Fatal("offline queue")
	}
	g.handle(frame{op: down, id: id, sid: 3})
	if len(g.peers) != 1 {
		t.Fatal("stale disconnect")
	}
	emit(down, nil, 0, 0)
	if len(g.peers) > 0 {
		t.Fatal("disconnect")
	}
	p = &radio{id: 1000002, ip: 0xd0f42421, sid: 2, ars: true, ready: true, expires: time.Now().Add(time.Hour)}
	g.peers[p.id] = p
	ch := make(chan frame, 1)
	go func() { f, _ := readFrame(client); ch <- f }()
	g.dispatch(p, time.Now())
	f := <-ch
	_, _, b := decodeIP(f.data, serverIP)
	from, txSeq, s := decodeText(b)
	if from != id || s != "offline" || f.id != 1000002 {
		t.Fatal("delivery")
	}
	receipt := frame{op: rx, id: p.id, sid: p.sid, ip: p.ip}
	receipt.data = packet(p.ip, serverIP, tmsPort, 20, []byte{0, 3, 191, 0, txSeq + 1})
	g.handle(receipt)
	if p.pending == nil {
		t.Fatal("wrong receipt retired an active packet")
	}
	go func() { client.SetReadDeadline(time.Now().Add(time.Second)); f, _ := readFrame(client); ch <- f }()
	receipt.data = packet(p.ip, serverIP, tmsPort, 21, []byte{0, 3, 191, 0, txSeq})
	g.handle(receipt)
	done := <-ch
	if done.op != finish || done.id != p.id || done.ip != p.ip || done.sid != p.sid || done.req != f.req || p.pending != nil {
		t.Fatal("early receipt", done)
	}
	g.handle(frame{op: status, id: p.id, sid: p.sid, ip: p.ip, req: f.req, flags: 6})
	if count(g, "destination=1000002 AND status='delivered'") != 1 {
		t.Fatal("late timeout changed delivery")
	}
}
func TestAPI(t *testing.T) {
	g := fixture(t)
	for _, x := range []struct {
		path, body string
		code       int
		token      bool
	}{
		{"radios", "", 401, false}, {"radios/1000001", "", 200, true}, {"messages", `{"destination":1000001,"text":"test"}`, 202, true},
		{"messages/1", "", 200, true}, {"messages", `{"destination":1000003,"text":"no"}`, 400, true}, {"positions", "", 200, true}} {
		m := "GET"
		if x.body != "" {
			m = "POST"
		}
		r := httptest.NewRequest(m, "/api/v1/"+x.path, strings.NewReader(x.body))
		if x.token {
			r.Header.Set("Authorization", "Bearer "+g.c.Token)
		}
		w := httptest.NewRecorder()
		g.api(w, r)
		if w.Code != x.code || x.code < 400 && !json.Valid(w.Body.Bytes()) {
			t.Fatal(x, w.Code)
		}
	}
}
func TestAPRS(t *testing.T) {
	g := fixture(t)
	cmd := func(s string) { g.command(1000001, s) }
	cmd("APRS ON")
	cmd("SUB BLN0TEST")
	line := "N0CCC>APRS,TCPIP*::N0AAA-7  :Hello{31"
	g.inbound(line)
	g.inbound(line)
	g.inbound("N0CCC>APRS,TCPIP*::BLN0TEST :Bulletin")
	cmd("UNSUB BLN0TEST")
	g.inbound("N0CCC>APRS,TCPIP*::BLN0TEST :Second")
	if count(g, "origin='aprs-in'") != 2 || len(g.aprsOut) != 0 {
		t.Fatal("APRS subscribe/filter")
	}
	cmd("APRS N0CCC test")
	if len(g.aprsOut) != 0 {
		t.Fatal("unverified TX")
	}
	g.c.APRS.Transmit = true
	g.verified = true
	g.inbound(line)
	if !strings.Contains(<-g.aprsOut, ":ack31") {
		t.Fatal("ack")
	}
	cmd("APRS N0CCC test")
	s := <-g.aprsOut
	if !strings.HasPrefix(s, "N0AAA-7>APRS,TCPIP*::N0CCC    :test{") {
		t.Fatal("format")
	}
	g.inbound("N0CCC>APRS,TCPIP*::N0AAA-7  :ack" + strings.TrimSpace(strings.Split(s, "{")[1]))
	if count(g, "status='aprs_ack'") != 1 {
		t.Fatal("remote ack")
	}
	if aprsText("Привет") || aprsText(strings.Repeat("a", 68)) {
		t.Fatal("APRS limits")
	}
}
func TestAPRSLocalServer(t *testing.T) {
	g := fixture(t)
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	g.c.APRS.Server = ln.Addr().String()
	g.c.APRS.Transmit = true
	g.setSub(1000001, "SELF", true)
	t.Setenv("APRS_IS_PASSCODE", "test")
	done := make(chan struct{})
	go func() { g.aprsSession(); close(done) }()
	c, e := ln.Accept()
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	r := bufio.NewReader(c)
	line, _ := r.ReadString('\n')
	if !strings.HasPrefix(line, "user N0AAA-7 pass test") || !strings.Contains(line, "filter g/") {
		t.Fatal("login")
	}
	fmt.Fprint(c, "# logresp N0AAA-7 verified, server MOCK\r\nN0CCC>APRS,TCPIP*::N0AAA-7  :sample{123\r\n")
	line, _ = r.ReadString('\n')
	if !strings.Contains(line, ":ack123") {
		t.Fatal("missing ACK")
	}
	g.Lock()
	g.command(1000001, "APRS N0CCC Thanks")
	g.Unlock()
	line, _ = r.ReadString('\n')
	if !strings.Contains(line, ":Thanks{") {
		t.Fatal("no outbound")
	}
	c.Close()
	<-done
}
