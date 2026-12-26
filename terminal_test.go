// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestTerminalCounters(t *testing.T) {
	const id, ip = 1000001, 0x0a19000a
	g := fixture(t)
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	start := frame{op: up, id: id, ip: ip, sid: 1, req: 90000, flags: rfAlias | 1}
	g.handle(start)
	p := g.peers[id]
	before := p.expires
	receive := func(n byte) frame {
		return frame{op: rx, id: id, sid: 1, ip: ip, data: packet(ip, serverIP, terminalPort, 7, []byte{0, 0, 0, n})}
	}
	g.handle(receive(1)) // disabled by default
	g.c.Terminal = map[uint32]string{id: "N0BBB-7"}
	g.handle(receive(1))
	g.c.Terminal[id] = "N0AAA-7"
	for i := 0; i < 10; i++ {
		f := receive(1)
		switch i {
		case 0:
			f.id++
		case 1:
			f.ip++
		case 2:
			f.sid++
		case 3:
			f.req = 3600000
		case 4:
			f.flags = rfAlias
		case 5:
			f.data = packet(0xac143817, serverIP, terminalPort, 7, make([]byte, 4))
		case 6:
			f.data = packet(ip, serverIP+1, terminalPort, 7, make([]byte, 4))
		case 7:
			f.data = packet(ip, serverIP, terminalPort, 7, make([]byte, 5))
		case 8:
			f.data = packet(ip, serverIP, terminalPort, 7, make([]byte, 3))
		case 9:
			f.data[31] ^= 1
		}
		g.handle(f)
	}
	p.recovering = true
	g.handle(receive(1))
	p.recovering, p.ars = false, false
	g.handle(receive(1))
	p.ars, p.alias = true, false
	g.handle(receive(1))
	p.alias = true
	p.expires = time.Now().Add(-time.Second)
	g.handle(receive(1))
	p.expires = before
	if p.terminalReceived != 0 || p.terminalSeen != nil {
		t.Fatal("invalid or unauthorized counter accepted")
	}

	// Eight RX frames captured from the C++ test's loopback connection.
	// All use RF N(S)=2. There is no N(S) in the application envelope.
	raw, err := os.ReadFile("testdata/host-pan-v1.bin")
	if err != nil {
		t.Fatal(err)
	}
	var expected bytes.Buffer
	for _, n := range []byte{1, 1, 1, 1, 2, 2, 2, 2} {
		expected.Write(receive(n).bytes())
	}
	if !bytes.Equal(raw, expected.Bytes()) {
		t.Fatal("host and gateway disagree on synthetic P25D frames")
	}
	stream := bytes.NewReader(raw)
	for stream.Len() > 0 {
		f, err := readFrame(stream)
		if err != nil {
			t.Fatal(err)
		}
		g.handle(f)
	}
	g.handle(receive(1)) // delayed repeat after the next sample
	if p.terminalReceived != 2 || len(p.terminalSeen) != 2 || !p.expires.Equal(before) ||
		p.ready || !p.ars || len(p.jobs) != 1 || p.jobs[0].kind != "probe" || count(g, "1=1") != 0 {
		t.Fatal("unexpected counter count or interference with TMS / registration")
	}
	req := httptest.NewRequest("GET", "/api/v1/radios/1000001", nil)
	req.Header.Set("Authorization", "Bearer "+g.c.Token)
	w := httptest.NewRecorder()
	g.api(w, req)
	var result struct{ TerminalReceived uint64 }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.TerminalReceived != 2 {
		t.Fatal("missing terminal count in local radio API")
	}

	// Expiration is measured from the first copy. No sleep in the test.
	g.terminalCounter(p, []byte{0, 0, 0, 1}, p.terminalSeen[1])
	if p.terminalReceived != 3 {
		t.Fatal("counter did not expire")
	}
	g.handle(frame{op: down, id: id, sid: 1})
	g.handle(receive(2))
	start.sid++
	g.handle(start)
	g.handle(receive(2)) // stale session
	f := receive(2)
	f.sid++
	g.handle(f)
	if g.peers[id].terminalReceived != 1 || p.terminalReceived != 3 {
		t.Fatal("counter leaked across sessions")
	}
}

func TestTerminalEcho(t *testing.T) {
	const id, ip = 1000001, 0x0a19000a
	g := fixture(t)
	g.c.Terminal = map[uint32]string{id: "N0AAA-7"}
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	g.handle(frame{op: up, id: id, ip: ip, sid: 1, req: 3600000, flags: rfAlias | 1})
	p := g.peers[id]
	p.jobs, p.ready = nil, true
	before := p.expires
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	g.host = server
	send := func(n byte) {
		g.handle(frame{op: rx, id: id, sid: 1, ip: ip, data: packet(ip, serverIP, terminalPort, 7, []byte{0, 0, 0, n})})
	}
	send(1)
	if len(p.jobs) != 0 {
		t.Fatal("echo must default to off")
	}
	g.c.TerminalEcho = true
	p.refreshing = true
	send(2)
	p.refreshing = false
	p.expires = time.Now().Add(60 * time.Second)
	send(3)
	p.expires = before
	if len(p.jobs) != 0 {
		t.Fatal("echo during renewal")
	}
	sample := make([]byte, 416)
	sample[3] = 4
	for i := 4; i < len(sample); i++ {
		sample[i] = byte(i*73 + int(sample[i%4]))
	}
	large := frame{op: rx, id: id, sid: 1, ip: ip, data: packet(ip, serverIP, terminalPort, 7, sample)}
	g.handle(large)
	g.handle(large)
	if len(p.jobs) != 1 || p.terminalEcho != "queued" {
		t.Fatal("expected one echo")
	}
	due := p.jobs[0].due
	g.dispatch(p, due.Add(-time.Millisecond))
	if p.pending != nil {
		t.Fatal("early TX")
	}
	got := make(chan frame, 1)
	go func() {
		client.SetReadDeadline(time.Now().Add(time.Second))
		f, _ := readFrame(client)
		got <- f
	}()
	g.dispatch(p, due)
	f := <-got
	dst, port, body := decodeIP(f.data, serverIP)
	if f.op != tx || f.id != id || f.ip != ip || f.sid != 1 || f.req == 0 || f.flags != 0 ||
		port != terminalPort || dst != ip || !bytes.Equal(body, sample) || p.terminalEcho != "sent" ||
		p.terminalRxMS == 0 || p.terminalTxMS < p.terminalRxMS {
		t.Fatal("incorrect echo envelope")
	}
	g.handle(frame{op: status, id: id, ip: ip, sid: 1, req: f.req, flags: 2})
	send(4)
	if p.terminalEcho != "air_ack" || p.pending != nil || len(p.jobs) != 0 || p.expires != before || count(g, "1=1") != 0 {
		t.Fatal("unexpected state after radio acknowledgement")
	}
	send(5)
	g.dispatch(p, p.jobs[0].due.Add(6*time.Second))
	if p.terminalEcho != "expired" || p.pending != nil {
		t.Fatal("late echo accepted")
	}
	send(6)
	g.c.Terminal[id] = "N0BBB-7"
	g.dispatch(p, p.jobs[0].due)
	if p.terminalEcho != "expired" || p.pending != nil {
		t.Fatal("stale authorization")
	}
}

func TestTerminalSizes(t *testing.T) {
	for n := 0; n <= 432; n++ {
		b := make([]byte, n)
		for i := 4; i < n; i++ {
			b[i] = byte(i * 73)
		}
		want := n == 4 || (n >= 16 && n <= 416 && n%16 == 0)
		if validTerminalSample(b) != want {
			t.Fatalf("unexpected size check for %d", n)
		}
		if want && n > 4 {
			b[n-1] ^= 1
			if validTerminalSample(b) {
				t.Fatal("damaged padding accepted")
			}
		}
	}
}

func TestTerminalWindow(t *testing.T) {
	const id = 1000001
	g := fixture(t)
	g.c.Terminal = map[uint32]string{id: "N0AAA-7"}
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	g.handle(frame{op: up, id: id, ip: 0x0a19000a, sid: 1, req: 90000, flags: rfAlias | 1})
	p := g.peers[id]
	now := time.Now()
	for n := byte(0); n < 33; n++ {
		g.terminalCounter(p, []byte{0, 0, 0, n}, now)
	}
	g.terminalCounter(p, []byte{0, 0, 0, 0}, now.Add(29*time.Second))
	if len(p.terminalSeen) != 32 || p.terminalReceived != 32 {
		t.Fatal("unbounded duplicate window")
	}
	g.terminalCounter(p, []byte{0, 0, 0, 0}, now.Add(30*time.Second))
	if len(p.terminalSeen) != 1 || p.terminalReceived != 33 {
		t.Fatal("duplicate extended the window")
	}
}
