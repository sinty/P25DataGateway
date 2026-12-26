// SPDX-License-Identifier: GPL-2.0-or-later
package main

import "time"

// The host checks the PAN address before translating
// it to the radio's reservation. There is no UDP listener or IP forwarding.
const terminalPort = 51025

// Each synthetic packet starts with a unique counter. Reject arbitrary
// payloads, including truncated or modified padding, before any echo.
func validTerminalSample(b []byte) bool {
	if len(b) == 4 {
		return true
	}
	if len(b) == 0 || len(b) > 416 || len(b)%16 != 0 {
		return false
	}
	for i := 4; i < len(b); i++ {
		if b[i] != byte(i*73)+b[i%4] {
			return false
		}
	}
	return true
}

func (g *gateway) canEchoTerminal(p *radio, now time.Time) bool {
	return g.canQueueTerminal(p, now, false)
}

func (g *gateway) canQueueTerminal(p *radio, now time.Time, supersede bool) bool {
	// A scheduled location request can win the race with a block already
	// in flight. Accept one short receipt behind it. dispatch still waits
	// for the pending transmission and enforces the original expiry.
	free := p.pending == nil || (g.c.TerminalAck && (p.pending.kind == "location" || supersede))
	return g.c.TerminalEcho != g.c.TerminalAck && g.connected && g.terminalAllowed(p) && p.ars && p.ready &&
		!p.recovering && !p.refreshing && p.expires.Sub(now) > 90*time.Second &&
		free && p.waiting == nil && len(p.jobs) == 0
}

func (g *gateway) terminalAllowed(p *radio) bool {
	return g.calls[p.id] != "" && g.c.Terminal[p.id] == g.address(p.id) &&
		p.alias && g.pool != nil && g.validLease(p.id, p.ip, p.alias)
}

func (g *gateway) terminalCounter(p *radio, data []byte, now time.Time) {
	if !g.connected || !p.ars || p.recovering || !now.Before(p.expires) || !g.terminalAllowed(p) {
		return
	}
	grouped := len(data) == 352 && string(data[4:12]) == "P25F0002"
	if grouped && (data[17] > 1 || data[3]&15 != 0) {
		return
	}
	file := grouped || len(data) == 352 && string(data[4:12]) == "P25F0001"
	var base, width uint32
	var supersede bool
	if file {
		// Optional retry rotation changes alignment across RF blocks.
		// Normalize a private copy before checking the index and padding.
		if shift := int(data[16]); shift != 0 {
			plain := make([]byte, len(data))
			copy(plain, data[:52])
			plain[16] = 0
			copy(plain[52:], data[len(data)-shift:])
			copy(plain[52+shift:], data[52:len(data)-shift])
			data = plain
		}
		base, width = be.Uint32(data[16:20]), 1
		if grouped {
			base, width = uint32(be.Uint16(data[18:20]))&^3, 4
		}
		// Only the next group can supersede an earlier complete receipt.
		j := p.pending
		supersede = j != nil && j.kind == "terminal" && j.fileNext != 0 &&
			j.fileNext == base && p.transfer != nil &&
			len(p.transfer.data) == int(j.fileNext)*terminalChunk
		if !g.c.TerminalAck || !g.canQueueTerminal(p, now, supersede) {
			return
		}
	} else if !validTerminalSample(data) {
		return
	}
	// A radio may repeat a confirmed PDU or reuse N(S) for the next sample.
	// Keep a bounded, per-session window. Duplicates never extend it.
	if p.terminalSeen == nil {
		p.terminalSeen = make(map[uint32]time.Time)
	}
	for n, until := range p.terminalSeen {
		if !now.Before(until) {
			delete(p.terminalSeen, n)
		}
	}
	n := be.Uint32(data)
	if _, seen := p.terminalSeen[n]; seen || len(p.terminalSeen) >= 32 {
		return
	}
	var mask byte
	if file {
		mask = g.acceptTerminalChunk(p, data, now, grouped)
		if mask == 0 {
			return
		}
	}
	if supersede {
		g.finishPending(p)
		p.terminalSuperseded++
	}
	p.terminalSeen[n] = now.Add(30 * time.Second)
	p.terminalReceived++
	p.terminalRxMS = now.UnixMilli()
	p.terminalTxMS = 0
	p.terminalEcho = "received"
	if grouped && data[17] == 0 {
		return
	}
	if g.canEchoTerminal(p, now) {
		// Give the APX time to switch back to receive after the RF ACK.
		reply := job{kind: "terminal", due: now.Add(1500 * time.Millisecond)}
		if file && len(p.transfer.data) < p.transfer.size && len(p.transfer.data) == int(base+width)*terminalChunk {
			reply.fileNext = base + width
		}
		if g.c.TerminalAck {
			// Count once when enqueued, never on each dispatch tick.
			if p.pending != nil && p.pending.kind == "location" {
				p.terminalDuringLocationTX++
				p.terminalBehindLocation++
			} else if p.location != nil && (p.location.State == "sent" || p.location.State == "air_ack") {
				p.terminalBehindLocation++
			}
			data = data[:4]
		}
		reply.data = append([]byte(nil), data...)
		if grouped {
			reply.data[3] |= mask
		}
		p.jobs = append(p.jobs, reply)
		p.terminalEcho = "queued"
	}
}
