package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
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
}

func TestEmbeddedGPS(t *testing.T) {
	g := fixture(t)
	for _, tc := range []struct {
		name     string
		data     []byte
		lat, lon float64
	}{
		{"west", []byte{0x20, 0, 0, 0xcd, 0x4c, 0x3b}, 22.5, -71.3},
		{"south", []byte{0xe0, 0, 0, 0x50, 0, 0}, -22.5, 112.5},
		{"southwest", []byte{0xe0, 0, 0, 0xb0, 0, 0}, -22.5, -112.5},
		{"northeast", []byte{0x20, 0, 0, 0x50, 0, 0}, 22.5, 112.5},
		{"minimum", []byte{0x80, 0, 0, 0x80, 0, 0}, -90, -180},
		{"zero", []byte{0, 0, 0, 0, 0, 0}, 0, 0},
	} {
		g.handle(frame{op: pos, id: 1000001, data: tc.data})
		var lat, lon float64
		if err := g.db.QueryRow("SELECT lat,lon FROM positions WHERE node=? AND id=?", g.c.Node, 1000001).Scan(&lat, &lon); err != nil {
			t.Fatal(err)
		}
		if math.Abs(lat-tc.lat) > 0.00003 || math.Abs(lon-tc.lon) > 0.00003 {
			t.Errorf("%s: wrong embedded GPS coordinates", tc.name)
		}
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
func TestARSReplyTimeout(t *testing.T) {
	g := fixture(t)
	const id, ip = 1000001, 0x0a19000a
	g.handle(testPool())
	g.handle(frame{op: up, id: id, sid: 1, ip: ip, flags: rfAlias, req: 3600000})
	p := g.peers[id]
	req := frame{op: rx, id: id, ip: ip, sid: 1,
		data: packet(ip, serverIP, arsPort, 1, append([]byte{0, 12, 240, 32, 7}, []byte("1000001\x00\x00")...))}
	outcome := func(n uint32, flag byte) {
		g.handle(frame{op: status, id: id, sid: 1, ip: ip, req: n, flags: flag})
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	g.host = server
	send := func() uint32 {
		ch := make(chan frame, 1)
		go func() { client.SetReadDeadline(time.Now().Add(time.Second)); f, _ := readFrame(client); ch <- f }()
		g.dispatch(p, time.Now().Add(2*time.Second))
		f := <-ch
		dst, port, body := decodeIP(f.data, serverIP)
		if f.op != tx || f.ip != ip || dst != ip || port != arsPort || string(body) != "\x00\x02\xbf\x01" {
			t.Fatal("missing ARS reply on reserved IP")
		}
		return f.req
	}
	g.handle(req)
	first := send()
	outcome(first, 6)
	if p.ars || p.ready || len(p.jobs) != 1 || !p.jobs[0].arsRetried {
		t.Fatal("missing bounded retry")
	}
	second := send()
	outcome(first, 2)
	if first == second || p.ars || p.pending == nil {
		t.Fatal("late ACK accepted")
	}
	outcome(second, 6)
	if p.ars || len(p.jobs) != 0 {
		t.Fatal("repeated twice")
	}
	g.handle(req)
	first = send()
	g.handle(req)
	outcome(first, 6)
	if len(p.jobs) != 1 || p.jobs[0].arsRetried {
		t.Fatal("new request superseded by retry")
	}
	outcome(send(), 6)
	outcome(send(), 2)
	if !p.ars || p.ready || len(p.jobs) != 1 || p.jobs[0].kind != "probe" {
		t.Fatal("retry ACK must start TMS verification")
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
	p = &radio{id: 1000002, ip: 0xd0f42421, sid: 2, ars: true, ready: true, lastTMS: time.Now(), expires: time.Now().Add(time.Hour)}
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
	t.Setenv("P25_APRS_CALL", "")
	t.Setenv("P25_APRS_SERVER", "")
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
	fmt.Fprint(c, "# local APRS-IS test server\r\n")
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
	if g.aprsOnline || g.verified {
		t.Fatal("stale connection flags")
	}
}

func TestAPRSStatusAndSubscriptions(t *testing.T) {
	g := fixture(t)
	const id = 1000001
	set := func(method, path string, auth bool, want int) {
		r := httptest.NewRequest(method, "/api/v1/radios/"+path, nil)
		if auth {
			r.Header.Set("Authorization", "Bearer "+g.c.Token)
		}
		w := httptest.NewRecorder()
		g.api(w, r)
		if w.Code != want {
			t.Fatalf("%s %s got %d", method, path, w.Code)
		}
	}
	const personal = "1000001/subscriptions/SELF"
	set("PUT", personal, false, 401)
	set("PUT", "1000001/subscriptions/NOTALLOWED", true, 404)
	set("PUT", "1000003/subscriptions/SELF", true, 404)
	set("PUT", personal, true, 200)
	set("PUT", personal, true, 200)
	set("PUT", "1000001/subscriptions/BLN0TEST", true, 200)
	if !g.subscribed[id]["SELF"] || g.subscribed[1000002]["SELF"] {
		t.Fatal("subscription leaked")
	}
	g.aprsOnline = true
	g.command(id, "APRS STATUS")
	if count(g, "text='APRS N0AAA-7 RX ONLY PERSONAL ON'") != 1 {
		t.Fatal("receive status")
	}
	g.verified = true
	g.c.APRS.Transmit = true
	g.command(id, "APRS N0CCC test\r\nprivate quote")
	g.command(id, "APRS N0AAA-7 self")
	if len(g.aprsOut) != 0 {
		t.Fatal("published quote or self message")
	}
	g.command(id, "APRS STATUS")
	if count(g, "text='APRS N0AAA-7 RX/TX PERSONAL ON'") != 1 {
		t.Fatal("TX status")
	}
	set("DELETE", personal, true, 200)
	g.inbound(aprsLine("N0CCC", "N0AAA-7", "ignored{1"))
	if len(g.aprsOut) != 0 || count(g, "origin='aprs-in'") != 0 {
		t.Fatal("unsubscribed direct message")
	}
	for i := 0; i < 11; i++ {
		g.inbound(aprsLine("N0CCC", "BLN0TEST", fmt.Sprintf("bulletin %d", i)))
	}
	if count(g, "origin='aprs-in'") != 10 || len(g.aprsOut) != 0 {
		t.Fatal("backlog or group ACK")
	}
}

func TestAPRSIdentity(t *testing.T) {
	t.Setenv("P25_APRS_CALL", "N0AAA")
	t.Setenv("P25_APRS_SERVER", "127.0.0.1:14580")
	if !aprsCredentialMatches("N0AAA", "127.0.0.1:14580") || aprsCredentialMatches("N0BBB", "127.0.0.1:14580") || aprsCredentialMatches("N0AAA", "localhost:14581") {
		t.Fatal("credential binding")
	}
	for _, tt := range []struct {
		line         string
		verified, ok bool
	}{
		{"# logresp N0AAA-7 verified, server MOCK", true, true},
		{"# logresp N0AAA-7 unverified, server MOCK", false, true},
		{"# logresp N0AAA-8 verified, server MOCK", false, false},
		{"# logresp N0AAA-7 verifiedX, server MOCK", false, false},
	} {
		if v, ok := parseLoginResponse(tt.line, "N0AAA-7"); v != tt.verified || ok != tt.ok {
			t.Fatal(tt.line)
		}
	}
}

func TestAPRSFromTMS(t *testing.T) {
	g := fixture(t)
	const id, ip = 1000001, 0x0a19000a
	g.c.APRS.Transmit = true
	g.aprsOnline, g.verified = true, true
	g.handle(testPool())
	g.handle(frame{op: up, id: id, ip: ip, sid: 11, flags: rfAlias, req: 3600000})
	p := g.peers[id]
	p.ars, p.ready = true, true
	send := func(s string, seq byte) {
		g.handle(frame{op: rx, id: id, ip: ip, sid: 11, data: packet(ip, serverIP, tmsPort, 20, encodeText(2, seq, s))})
	}
	send("APRS ON", 1)
	send("APRS N0CCC-9 hello", 2)
	send("APRS N0CCC-9 hello", 2)
	if len(g.aprsOut) != 1 || count(g, "status='aprs_pending'") != 1 {
		t.Fatal("duplicate or missing APRS send")
	}
	out := <-g.aprsOut
	if !strings.HasPrefix(out, "N0AAA-7>APRS,TCPIP*::N0CCC-9  :hello{") {
		t.Fatal("wrong addressee or source")
	}
	_, num, _ := strings.Cut(strings.TrimSpace(out), "{")
	g.inbound(aprsLine("N0CCC-8", "N0AAA-7", "ack"+num))
	g.inbound(aprsLine("N0CCC-9", "N0AAA-7", "ack"+num+"x"))
	if count(g, "status='aprs_pending'") != 1 || count(g, "status='superseded'") != 0 {
		t.Fatal("mismatched receipt")
	}
	g.inbound(aprsLine("N0CCC-9", "N0AAA-7", "rej"+num))
	g.inbound(aprsLine("N0CCC-9", "N0AAA-7", "ack"+num))
	if count(g, "status='aprs_rej'") != 1 || count(g, "origin='aprs-status' AND destination=1000001 AND status='queued'") != 1 {
		t.Fatal("receipt mismatch")
	}
	if count(g, "origin='service' AND status='superseded'") != 1 {
		t.Fatal("obsolete progress notification")
	}
}

func TestAPRSImmediateReceipt(t *testing.T) {
	g := fixture(t)
	g.c.APRS.Transmit, g.verified = true, true
	const id = 1000001
	g.setSub(id, "SELF", true)
	send := func() string {
		g.command(id, "APRS N0CCC-9 Test")
		select {
		case line := <-g.aprsOut:
			_, num, _ := strings.Cut(strings.TrimSpace(line), "{")
			return num
		default:
			t.Fatal("missing APRS output")
			return ""
		}
	}
	a, b := send(), send()
	// Other recipients, echoed text and a notice already on air must survive.
	if _, err := g.insert(2, 1000002, "APRS QUEUED "+a, "queued", "service"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.insert(2, id, "APRS QUEUED "+a, "queued", "echo"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.db.Exec("UPDATE messages SET status='sending' WHERE text=?", "APRS QUEUED "+b); err != nil {
		t.Fatal(err)
	}
	for _, num := range []string{a, b, a} {
		g.inbound(aprsLine("N0CCC-9", "N0AAA-7", "ack"+num))
	}
	if count(g, "status='superseded'") != 1 || count(g, "status='sending'") != 1 ||
		count(g, "origin='aprs-status' AND status='queued'") != 2 ||
		count(g, "destination=1000002 AND status='queued'") != 1 || count(g, "origin='echo' AND status='queued'") != 1 {
		t.Fatal("progress suppression crossed a message or recipient boundary")
	}
}

func TestAPRSReceiveOnly(t *testing.T) {
	g := fixture(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second))
	g.c.APRS.Server = ln.Addr().String()
	g.setSub(1000001, "SELF", true)
	done := make(chan struct{})
	go func() { g.aprsSession(); close(done) }()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	r := bufio.NewReader(c)
	fmt.Fprint(c, "# test\r\n")
	login, _ := r.ReadString('\n')
	if !strings.HasPrefix(login, "user N0AAA-7 pass -1 ") {
		t.Fatal("not a read-only login")
	}
	fmt.Fprint(c, aprsLine("N0CCC", "N0AAA-7", "early{1")+"# logresp N0AAA-7 unverified, server MOCK\r\n"+aprsLine("N0CCC", "N0AAA-7", "accepted{2"))
	select {
	case <-g.telemetry:
	case <-time.After(2 * time.Second):
		t.Fatal("no incoming message")
	}
	g.Lock()
	mode := g.aprsMode()
	g.command(1000001, "APRS N0CCC blocked")
	g.Unlock()
	if mode != "RX ONLY" || count(g, "origin='aprs-in'") != 1 || count(g, "origin='aprs-in' AND text='FROM N0CCC APRS accepted'") != 1 || count(g, "origin='aprs-out'") != 0 {
		t.Fatal("read-only state")
	}
	c.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if _, err := r.ReadByte(); err == nil {
		t.Fatal("unexpected ACK or TX")
	}
	c.Close()
	<-done
}

func TestAPRSSharedLogin(t *testing.T) {
	g := fixture(t)
	g.c.APRS.Transmit = true
	g.aprsOnline, g.verified = true, true
	g.handle(testPool())
	num := map[uint32]string{}
	const a, b = 1000001, 1000002
	for _, id := range []uint32{a, b} {
		ip := g.pool.address[id]
		g.handle(frame{op: up, id: id, ip: ip, sid: 1, req: 3600000, flags: rfAlias})
		p := g.peers[id]
		p.ars, p.ready = true, true
		send := func(text string, seq byte) {
			g.handle(frame{op: rx, id: id, ip: ip, sid: 1, data: packet(ip, serverIP, tmsPort, 20, encodeText(2, seq, text))})
		}
		send("APRS ON", 1)
		send("APRS N0CCC-9 Hello", 2)
		if len(g.aprsOut) != 1 {
			t.Fatal("outgoing message missing")
		}
		line := <-g.aprsOut
		want := map[uint32]string{a: "N0AAA-7", b: "N0BBB-8"}[id]
		if !strings.HasPrefix(line, want+">APRS,TCPIP*::N0CCC-9  :Hello{") {
			t.Fatal("sender identity mismatch")
		}
		_, num[id], _ = strings.Cut(strings.TrimSpace(line), "{")
	}
	g.inbound(aprsLine("N0CCC-9", "N0BBB-8", "ack"+num[a]))
	if count(g, "status='aprs_ack'") != 0 {
		t.Fatal("ack accepted for another sender")
	}
	g.inbound(aprsLine("N0CCC-9", "N0BBB-8", "ack"+num[b]))
	if count(g, "status='aprs_ack' AND source=1000002") != 1 || count(g, "status='aprs_pending' AND source=1000001") != 1 {
		t.Fatal("wrong acknowledgment owner")
	}
	g.inbound(aprsLine("N0CCC-9", "N0BBB-8", "only B{6"))
	if count(g, "origin='aprs-in' AND destination=1000002") != 1 || count(g, "origin='aprs-in' AND destination=1000001") != 0 {
		t.Fatal("direct message crossed subscribers")
	}
	if len(g.aprsOut) != 1 || <-g.aprsOut != aprsLine("N0BBB-8", "N0CCC-9", "ack6") {
		t.Fatal("ack used login identity")
	}
	g.command(b, "APRS OFF")
	g.inbound(aprsLine("N0CCC-9", "N0AAA-7", "only A"))
	if count(g, "origin='aprs-in' AND destination=1000001") != 1 {
		t.Fatal("other subscription changed")
	}
}
