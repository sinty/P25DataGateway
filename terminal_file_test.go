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

func TestShortReceiptWhileLocationPending(t *testing.T) {
	const id = 1000001
	g := fixture(t)
	g.c.Terminal = map[uint32]string{id: "N0AAA-7"}
	g.c.TerminalAck = true
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	g.handle(frame{op: up, id: id, ip: 0x0a19000a, sid: 1, req: 3600000, flags: rfAlias | 1})
	p := g.peers[id]
	now := time.Now()
	p.jobs, p.ready = nil, true
	p.pending = &job{kind: "location", due: now.Add(15 * time.Second)}
	p.location = &locationQuery{State: "sent", started: now}
	data := make([]byte, 256)
	for i := 4; i < len(data); i++ {
		data[i] = byte(i * 73)
	}
	g.terminalCounter(p, data, now)
	if len(p.jobs) != 1 || len(p.jobs[0].data) != 4 {
		t.Fatal("receipt lost behind location request")
	}
	due := p.jobs[0].due
	g.dispatch(p, due)
	if len(p.jobs) != 1 || p.pending.kind != "location" {
		t.Fatal("location interrupted")
	}
	p.pending = nil
	p.location.State = "air_ack"
	g.dispatch(p, due.Add(time.Second))
	if len(p.jobs) != 1 || p.pending != nil {
		t.Fatal("premature receipt")
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	g.host = server
	p.location.State = "insufficient_accuracy"
	got := make(chan frame, 1)
	go func() {
		client.SetReadDeadline(time.Now().Add(time.Second))
		f, _ := readFrame(client)
		got <- f
	}()
	g.dispatch(p, due.Add(3*time.Second))
	f := <-got
	dst, port, body := decodeIP(f.data, serverIP)
	if f.op != tx || dst != p.ip || port != terminalPort || !bytes.Equal(body, data[:4]) {
		t.Fatal("short receipt missing")
	}
	p.pending = nil
	p.location.State = "air_ack"
	data[0] = 1
	for i := 4; i < len(data); i++ {
		data[i] = byte(i*73) + data[i%4]
	}
	g.terminalCounter(p, data, now.Add(5*time.Second))
	g.dispatch(p, now.Add(12*time.Second))
	if len(p.jobs) != 0 || p.terminalEcho != "expired" {
		t.Fatal("late receipt escaped the host window")
	}
	if p.terminalBehindLocation != 2 || p.terminalDuringLocationTX != 1 || p.terminalExpired != 1 {
		t.Fatal("location overlap counters should track receipts, not dispatch attempts")
	}
}

func TestTerminalFile(t *testing.T) {
	const id = 1000001
	g := fixture(t)
	g.c.Terminal = map[uint32]string{id: "N0AAA-7"}
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	g.handle(frame{op: up, id: id, ip: 0x0a19000a, sid: 1, req: 3600000, flags: rfAlias | 1})
	p := g.peers[id]
	p.jobs, p.ready = nil, true
	data := bytes.Repeat([]byte{9, 27, 83}, 211)
	digest := sha256.Sum256(data)
	g.c.TerminalFile = filepath.Join(t.TempDir(), "received.bin")
	g.c.TerminalSHA256 = hex.EncodeToString(digest[:])
	now := time.Now()
	packetFor := func(i int, token uint32) []byte {
		b := make([]byte, 352)
		be.PutUint32(b, token)
		copy(b[4:], "P25F0001")
		be.PutUint32(b[12:], uint32(len(data)))
		be.PutUint32(b[16:], uint32(i))
		copy(b[20:], digest[:])
		copy(b[52:], data[i*terminalChunk:])
		return b
	}
	send := func(b []byte, want bool) {
		t.Helper()
		g.terminalCounter(p, b, now)
		if (len(p.jobs) > 0) != want || want && (len(p.jobs) != 1 || !bytes.Equal(p.jobs[0].data, b[:4])) {
			t.Fatalf("receipt mismatch, expected %v", want)
		}
		p.jobs = nil
	}
	send(packetFor(0, 1), false)
	g.c.TerminalAck = true
	g.c.TerminalEcho = true
	send(packetFor(0, 1), false)
	g.c.TerminalEcho = false
	wrong := packetFor(0, 1)
	wrong[20] ^= 1
	send(wrong, false)
	send(packetFor(1, 1), false)
	send(packetFor(0, 1), true)
	send(packetFor(0, 1), false)
	send(packetFor(0, 2), true)
	bad := packetFor(0, 3)
	bad[52] ^= 1
	send(bad, false)
	send(packetFor(2, 4), false)
	send(packetFor(1, 5), true)
	if _, err := os.Stat(g.c.TerminalFile); !os.IsNotExist(err) {
		t.Fatal("partial file visible")
	}
	wrong = packetFor(2, 6)
	wrong[351] = 1
	send(wrong, false)
	wrong = packetFor(2, 7)
	wrong[52] ^= 1
	send(wrong, false)
	send(packetFor(0, 8), true)
	now = now.Add(121 * time.Second)
	send(packetFor(1, 9), false)
	for i := 0; i < 3; i++ {
		original := packetFor(i, uint32(10+i))
		rotated := bytes.Clone(original)
		shift := []int{0, 47, 235}[i]
		rotated[16] = byte(shift)
		copy(rotated[52:], original[52+shift:])
		copy(rotated[352-shift:], original[52:52+shift])
		send(rotated, true)
		if int(rotated[16]) != shift {
			t.Fatal("input frame modified")
		}
	}
	send(packetFor(2, 13), true)
	if publishTerminal(g.c.TerminalFile, []byte("overwrite")) {
		t.Fatal("replaced existing destination")
	}
	got, err := os.ReadFile(g.c.TerminalFile)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("file mismatch")
	}
}

func TestNextBlockRetiresOnlyPreviousFileReceipt(t *testing.T) {
	const id, ip = 1000001, 0x0a19000a
	g := fixture(t)
	g.c.Terminal = map[uint32]string{id: "N0AAA-7"}
	g.c.TerminalAck = true
	g.c.TerminalFile = filepath.Join(t.TempDir(), "in.bin")
	hash := sha256.Sum256(make([]byte, 900))
	g.c.TerminalSHA256 = hex.EncodeToString(hash[:])
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	g.handle(frame{op: up, id: id, ip: ip, sid: 1, req: 3600000, flags: rfAlias | 1})
	p := g.peers[id]
	p.jobs, p.ready = nil, true
	now := time.Now()
	packetFor := func(seq, token uint32) []byte {
		b := make([]byte, 352)
		be.PutUint32(b, token)
		copy(b[4:], "P25F0001")
		be.PutUint32(b[12:], 900)
		be.PutUint32(b[16:], seq)
		copy(b[20:], hash[:])
		return b
	}
	g.terminalCounter(p, packetFor(0, 100), now)
	if len(p.jobs) != 1 || p.jobs[0].fileNext != 1 {
		t.Fatal("missing initial receipt")
	}
	old := p.jobs[0]
	old.req = 17
	p.jobs, p.pending = nil, &old
	bad := packetFor(1, 101)
	bad[20] ^= 1
	for _, b := range [][]byte{bad, packetFor(1, 100), packetFor(0, 101), packetFor(2, 101)} {
		g.terminalCounter(p, b, now)
		if p.pending != &old || len(p.jobs) != 0 || len(p.transfer.data) != 300 {
			t.Fatal("unrelated block cancelled pending receipt")
		}
	}
	old.kind = "probe"
	g.terminalCounter(p, packetFor(1, 101), now)
	if p.pending != &old || len(p.jobs) != 0 {
		t.Fatal("probe interrupted")
	}
	old.kind = "terminal"
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	g.host = server
	got := make(chan frame, 1)
	go func() {
		client.SetReadDeadline(time.Now().Add(time.Second))
		f, _ := readFrame(client)
		got <- f
	}()
	g.terminalCounter(p, packetFor(1, 101), now)
	f := <-got
	if f.op != finish || f.id != id || f.req != 17 || f.sid != 1 || f.ip != ip ||
		p.pending != nil || p.terminalSuperseded != 1 || len(p.jobs) != 1 || p.jobs[0].fileNext != 2 {
		t.Fatal("expected correlated FINISH and next receipt")
	}
	g.handle(frame{op: status, id: id, sid: 1, ip: ip, req: 17, flags: 2})
	if p.terminalEcho != "queued" || len(p.jobs) != 1 {
		t.Fatal("late ACK affected new receipt")
	}
}
