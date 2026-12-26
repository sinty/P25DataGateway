// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTerminalGroupAcrossCAIRenewal(t *testing.T) {
	const id, ip = 1000001, 0x0a19000a
	g := fixture(t)
	g.c.Terminal = map[uint32]string{id: "N0AAA-7"}
	g.c.TerminalAck = true
	g.c.TerminalFile = filepath.Join(t.TempDir(), "received.bin")
	data := bytes.Repeat([]byte{1, 2, 3, 4}, 150)
	data[terminalChunk] = 9
	digest := sha256.Sum256(data)
	g.c.TerminalSHA256 = hex.EncodeToString(digest[:])
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	g.handle(frame{op: up, id: id, ip: ip, sid: 1, req: 50000, flags: rfAlias | 1})
	p := g.peers[id]
	p.jobs, p.ready = nil, true
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	g.host = server
	send := func(seq byte, now time.Time) {
		b := make([]byte, 352)
		b[3] = (seq + 1) << 4
		copy(b[4:], "P25F0002")
		be.PutUint32(b[12:], uint32(len(data)))
		b[17], b[19] = seq, seq
		copy(b[20:], digest[:])
		copy(b[52:], data[int(seq)*terminalChunk:])
		g.terminalCounter(p, b, now)
	}
	dispatch := func(now time.Time) frame {
		t.Helper()
		out := make(chan frame, 1)
		go func() {
			client.SetReadDeadline(time.Now().Add(time.Second))
			f, _ := readFrame(client)
			out <- f
		}()
		g.dispatch(p, now)
		f := <-out
		if f.op != tx || f.id != id || f.sid != p.sid || f.req == 0 {
			t.Fatal("expected a correlated transmission")
		}
		return f
	}
	expiry := p.expires
	send(0, expiry.Add(-100*time.Second))
	send(1, expiry.Add(-90*time.Second))
	if p.terminalReceived != 1 || p.transfer == nil || len(p.jobs) != 0 {
		t.Fatal("receiver must stop at exactly 90 seconds and keep the first part")
	}
	g.dispatch(p, time.Now())
	if !p.refreshing || len(p.jobs) != 1 || p.jobs[0].kind != "probe" {
		t.Fatal("missing lease probe")
	}
	probe := dispatch(p.jobs[0].due)
	g.handle(frame{op: status, id: id, ip: ip, sid: p.sid, req: probe.req, flags: 2})
	send(1, time.Now())
	if p.terminalReceived != 1 || !p.expires.Equal(expiry) {
		t.Fatal("link ACK alone resumed reception or extended lease")
	}
	g.handle(frame{op: rx, id: id, ip: ip, sid: p.sid, req: 3600000,
		data: packet(ip, serverIP, tmsPort, 1, []byte{0, 2, 191, 0})})
	send(1, time.Now())
	if !p.expires.After(expiry) || p.terminalReceived != 2 || len(p.jobs) != 1 {
		t.Fatal("renewal did not resume the partial group")
	}
	receipt := dispatch(p.jobs[0].due)
	_, port, body := decodeIP(receipt.data, serverIP)
	if port != terminalPort || !bytes.Equal(body, []byte{0, 0, 0, 0x23}) {
		t.Fatal("missing complete group receipt")
	}
	g.handle(frame{op: status, id: id, ip: ip, sid: p.sid, req: receipt.req, flags: 6})
	got, err := os.ReadFile(g.c.TerminalFile)
	if p.terminalEcho != "timeout" || err != nil || !bytes.Equal(got, data) {
		t.Fatal("radio timeout must not roll back a verified file")
	}
}

func TestTerminalGroups(t *testing.T) {
	const id = 1000001
	g := fixture(t)
	g.c.Terminal = map[uint32]string{id: "N0AAA-7"}
	g.c.TerminalAck = true
	g.c.TerminalFile = filepath.Join(t.TempDir(), "received.bin")
	data := make([]byte, 1507)
	for i := range data {
		data[i] = byte(i * 73)
	}
	digest := sha256.Sum256(data)
	g.c.TerminalSHA256 = hex.EncodeToString(digest[:])
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	g.handle(frame{op: up, id: id, ip: 0x0a19000a, sid: 1, req: 3600000, flags: rfAlias | 1})
	p := g.peers[id]
	p.jobs, p.ready = nil, true
	now := time.Now()
	token := uint32(0x12345000)
	frameFor := func(seq int, request byte) []byte {
		b := make([]byte, 352)
		token += 16
		be.PutUint32(b, token)
		copy(b[4:], "P25F0002")
		be.PutUint32(b[12:], uint32(len(data)))
		b[17] = request
		be.PutUint16(b[18:], uint16(seq))
		copy(b[20:], digest[:])
		copy(b[52:], data[seq*terminalChunk:])
		return b
	}
	send := func(b []byte, mask uint32) {
		t.Helper()
		g.terminalCounter(p, b, now)
		if mask == 0 {
			if len(p.jobs) > 0 {
				t.Fatal("unexpected response")
			}
			return
		}
		if len(p.jobs) != 1 || len(p.jobs[0].data) != 4 || be.Uint32(p.jobs[0].data) != be.Uint32(b)|mask {
			t.Fatalf("wrong bitmap, expected %04b", mask)
		}
		p.jobs = nil
	}
	send(frameFor(4, 1), 0) // future group
	send(frameFor(1, 2), 0)
	bad := frameFor(0, 1)
	bad[3] |= 1
	send(bad, 0)
	if p.transfer != nil {
		t.Fatal("bad group initialized a transfer")
	}
	send(frameFor(2, 0), 0)
	send(frameFor(0, 0), 0)
	request := frameFor(3, 1)
	send(request, 13)
	send(request, 0)         // same token
	send(frameFor(3, 1), 13) // lost receipt
	bad = frameFor(2, 1)
	bad[52] ^= 1
	send(bad, 0)
	send(frameFor(4, 1), 0)
	send(frameFor(1, 1), 15)
	send(frameFor(1, 1), 15)
	if len(p.transfer.data) != 1200 {
		t.Fatal("group committed twice")
	}
	send(frameFor(5, 1), 2)
	if _, err := os.Stat(g.c.TerminalFile); !os.IsNotExist(err) {
		t.Fatal("premature publication")
	}
	last := frameFor(4, 1)
	rotated := bytes.Clone(last)
	rotated[16] = 47
	copy(rotated[52:], last[99:])
	copy(rotated[305:], last[52:99])
	send(rotated, 3)
	send(frameFor(5, 1), 3)
	got, err := os.ReadFile(g.c.TerminalFile)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("corrupt grouped file")
	}
}
