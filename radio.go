// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"fmt"
	"log"
	"net"
	"strings"
	"time"
)

type job struct {
	kind       string
	data       []byte
	due        time.Time
	req        uint32
	mid        int64
	seq        byte
	arsRetried bool
}
type radio struct {
	id, sid, ip                  uint32
	ars, ready                   bool
	recovering, resumed          bool
	alias                        bool
	refreshing                   bool
	probes                       int
	probeUntil, checkAt, expires time.Time
	jobs                         []job
	pending, waiting             *job
	location                     *locationQuery
}

func (g *gateway) serve(c net.Conn) {
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	f, e := readFrame(c)
	if e != nil || f.op != hello || f.id != g.c.Node {
		return
	}
	g.Lock()
	if g.host != nil {
		g.Unlock()
		return
	}
	g.host = c
	g.Unlock()
	defer func() {
		g.Lock()
		defer g.Unlock()
		for _, p := range g.peers {
			g.release(p)
		}
		g.connected = false
		g.pool = nil
		g.host = nil
		g.event("link", 0, 0, "down")
	}()
	for {
		c.SetReadDeadline(time.Now().Add(35 * time.Second))
		f, e := readFrame(c)
		if e != nil {
			return
		}
		g.Lock()
		g.handle(f)
		g.Unlock()
	}
}
func (g *gateway) send(f frame) bool {
	if g.host == nil {
		return false
	}
	g.host.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
	_, e := g.host.Write(f.bytes())
	if e != nil {
		g.host.Close()
		return false
	}
	return true
}
func (g *gateway) release(p *radio) {
	if p.pending != nil {
		g.mark(p.pending.mid, p.id, "uncertain")
	}
	if p.waiting != nil {
		g.mark(p.waiting.mid, p.id, "uncertain")
	}
	delete(g.peers, p.id)
	g.event("radio", p.id, 0, "offline")
}
func (p *radio) push(kind string, data []byte, delay time.Duration) {
	if len(p.jobs) < 12 {
		p.jobs = append(p.jobs, job{kind: kind, data: data, due: time.Now().Add(delay)})
	}
}
func (p *radio) probe() {
	p.push("probe", []byte{0, 3, 0xf0, 0, 3}, 2800*time.Millisecond)
}

func (g *gateway) forget(id uint32) {
	if _, err := g.db.Exec("DELETE FROM registrations WHERE node=? AND id=?", g.c.Node, id); err != nil {
		log.Printf("cannot clear registration radio=%d: %v", id, err)
	}
}

// Only verified TMS sessions matching the current host policy are restorable.
func (g *gateway) remember(p *radio) {
	if !p.ready || !p.ars || p.recovering || !g.validLease(p.id, p.ip, p.alias) || g.calls[p.id] == "" {
		return
	}
	_, err := g.db.Exec("INSERT OR REPLACE INTO registrations(node,id,callsign,ip,expires_ms,alias) VALUES(?,?,?,?,?,?)", g.c.Node, p.id, g.calls[p.id], p.ip, p.expires.UnixMilli(), p.alias)
	if err != nil {
		log.Printf("cannot persist registration radio=%d: %v", p.id, err)
	}
}

func (g *gateway) recoverSessions() {
	for id, call := range g.calls {
		if g.peers[id] != nil {
			continue
		}
		var ip uint32
		var until int64
		var name string
		var alias bool
		if err := g.db.QueryRow("SELECT callsign,ip,expires_ms,alias FROM registrations WHERE node=? AND id=?", g.c.Node, id).Scan(&name, &ip, &until, &alias); err != nil {
			continue
		}
		ms := time.Until(time.UnixMilli(until)).Milliseconds()
		if name != call || !g.validLease(id, ip, alias) || ms <= 0 || ms > 3600000 {
			g.forget(id)
			continue
		}
		var flags byte
		if alias {
			flags = rfAlias
		}
		if g.send(frame{op: restore, id: id, ip: ip, req: uint32(ms), flags: flags}) {
			g.event("radio", id, 0, "restore_requested")
		}
	}
}

// A matched application receipt ends the RF retry window even if the
// separate link ACK was lost. Late STATUS frames cannot change delivery.
func (g *gateway) finishPending(p *radio) {
	g.send(frame{op: finish, id: p.id, sid: p.sid, req: p.pending.req, ip: p.ip})
	p.pending = nil
}

func (g *gateway) handle(f frame) {
	if f.op == ipPool {
		p := parsePool(f)
		if p == nil || !g.slots.matches(p) || g.pool != nil || len(g.peers) != 0 || g.connected {
			if g.host != nil {
				g.host.Close()
			}
			return
		}
		g.pool = p
		return
	}
	if len(g.slots) > 0 && g.pool == nil {
		if g.host != nil {
			g.host.Close()
		}
		return
	}
	if f.op == snapshot {
		if g.connected {
			return
		}
		g.connected = true
		g.event("link", 0, 0, "up")
		if f.flags == 1 {
			g.recoverSessions()
		} else {
			// A running host's snapshot is authoritative even when a
			// DISCONNECT arrived while the gateway was down.
			for id := range g.calls {
				if g.peers[id] == nil {
					g.forget(id)
				}
			}
		}
		return
	}
	if g.calls[f.id] == "" {
		return
	}
	now := time.Now()
	if f.op == pos && len(f.data) == 6 {
		coord := func(b []byte, k float64) float64 {
			v := float64(uint32(b[0]&127)<<16|uint32(b[1])<<8|uint32(b[2])) * k / 8388607
			if b[0]&128 != 0 {
				return -v
			}
			return v
		}
		_, e := g.db.Exec("INSERT OR REPLACE INTO positions VALUES(?,?,?,?,?,?)", g.c.Node, f.id, coord(f.data, 90), coord(f.data[3:], 180), f.flags != 0, now.Unix())
		if e == nil {
			g.event("position", f.id, 0, "updated")
		}
		return
	}
	p := g.peers[f.id]
	state := f.flags &^ rfAlias
	alias := f.flags&rfAlias != 0
	if f.op == up && f.sid != 0 && f.ip != 0 && f.ip != serverIP && f.req > 0 && f.req <= 3600000 && (state <= 1 || state == 3) {
		if (g.pool != nil || alias || state == 3) && !g.validLease(f.id, f.ip, alias) {
			return
		}
		if p != nil {
			g.release(p)
		}
		p = &radio{id: f.id, sid: f.sid, ip: f.ip, alias: alias, ars: state == 1, recovering: state == 3, resumed: state != 0, expires: now.Add(time.Duration(f.req) * time.Millisecond)}
		g.peers[f.id] = p
		if p.recovering {
			g.event("radio", p.id, 0, "checking")
		} else {
			if !p.ars {
				g.forget(p.id)
			}
			g.event("radio", p.id, 0, "registered")
		}
		if p.ars || p.recovering {
			p.probe()
		}
		return
	}
	if p == nil || p.sid != f.sid {
		return
	}
	if f.op == down {
		g.forget(f.id)
		g.release(p)
		return
	}
	if f.op == ipChanged {
		if state != 0 || !g.validLease(f.id, f.ip, alias) {
			return
		}
		p.location = nil
		p.ip = f.ip
		p.alias = alias
		return
	}
	if f.ip != p.ip {
		return
	}
	if f.op == status {
		j := p.pending
		if j == nil || j.req != f.req {
			return
		}
		if f.flags == 1 {
			return
		}
		p.pending = nil
		if j.kind == "location" {
			if q := p.location; q != nil && q.State == "sent" {
				switch f.flags {
				case 2:
					q.State = "air_ack"
				case 4:
					q.State = "queued"
					p.checkAt = now.Add(time.Second)
				case 6: // A late correlated report may still arrive.
				default:
					q.State = "rejected"
				}
			}
			return
		}
		switch f.flags {
		case 2:
			switch j.kind {
			case "ars":
				p.ars = true
				p.probe()
				g.event("radio", p.id, 0, "ars")
			case "text":
				g.mark(j.mid, p.id, "air_ack")
				j.due = now.Add(20 * time.Second)
				p.waiting = j
			}
		case 4:
			if j.kind == "probe" {
				p.probeUntil = time.Time{}
				p.probes--
			}
			if j.mid != 0 {
				g.mark(j.mid, p.id, "queued")
				p.checkAt = now.Add(time.Second)
			} else {
				j.due = now.Add(time.Second)
				p.jobs = append([]job{*j}, p.jobs...)
			}
		case 6: // The host timed out waiting for the radio ACK.
			if j.kind != "ars" {
				g.mark(j.mid, p.id, "failed")
				return
			}
			// A new ARS request already queued its own response. Do not
			// repeat the old one or treat a timeout as a registration.
			if len(p.jobs) != 0 {
				return
			}
			if j.arsRetried {
				g.event("radio", p.id, 0, "ars_timeout")
				return
			}
			j.arsRetried = true
			j.due = now.Add(1100 * time.Millisecond)
			p.jobs = append(p.jobs, *j)
			g.event("radio", p.id, 0, "ars_retry")
		default:
			g.mark(j.mid, p.id, "failed")
		}
		return
	}
	if f.op != rx {
		return
	}
	dst, port, b := decodeIP(f.data, p.ip)
	if port == locationPort && dst == serverIP {
		g.locationReport(p, b, now)
		return
	}
	if !p.recovering && port == arsPort && dst == serverIP && validARS(b, p.id) {
		p.location = nil
		g.forget(p.id)
		p.probes = 0
		if p.waiting != nil {
			g.mark(p.waiting.mid, p.id, "uncertain")
			p.waiting = nil
		}
		p.ready = false
		p.refreshing = false
		p.ars = false
		p.jobs = nil
		p.probeUntil = time.Time{}
		p.push("ars", []byte{0, 2, 0xbf, 1}, 1100*time.Millisecond)
		return
	}
	if port != tmsPort || (!p.ars && !p.recovering) {
		return
	}
	if dst == serverIP && len(b) == 4 && be.Uint16(b) == 2 && b[2]&31 == 31 && b[3] == 0 && now.Before(p.probeUntil) && (!p.ready || p.refreshing) {
		if p.pending != nil && p.pending.kind == "probe" {
			g.finishPending(p)
		}
		p.probeUntil = time.Time{}
		if f.req == 3600000 {
			p.expires = now.Add(time.Hour)
			g.event("radio", p.id, 0, "renewed")
		}
		if p.refreshing {
			p.refreshing = false
			g.remember(p)
			return
		}
		if p.recovering {
			p.ars = true
			p.recovering = false
			g.event("radio", p.id, 0, "restored")
		}
		p.ready = true
		g.remember(p)
		g.event("radio", p.id, 0, "tms")
		if !p.resumed && g.c.Welcome != "" {
			g.insert(2, p.id, g.c.Welcome, "queued", "welcome")
		}
		p.checkAt = now.Add(2800 * time.Millisecond)
		return
	}
	if !p.ready {
		return
	}
	if dst == serverIP && len(b) == 5 && be.Uint16(b) == 3 && (b[2] == 0xbf || b[2] == 0x9f) && b[3] == 0 {
		j := p.waiting
		if j != nil && b[4] == j.seq {
			g.mark(j.mid, p.id, "delivered")
			p.waiting = nil
			p.checkAt = now.Add(2800 * time.Millisecond)
		} else if p.pending != nil && p.pending.mid != 0 && b[4] == p.pending.seq {
			g.mark(p.pending.mid, p.id, "delivered")
			g.finishPending(p)
			p.checkAt = now.Add(2800 * time.Millisecond)
		}
		return
	}
	target, seq, s := decodeText(b)
	if target == 0 || target == p.id {
		return
	}
	if target == 2 {
		if dst != serverIP && dst != 0xd0000021 {
			return
		}
	} else {
		if !g.c.Route || g.calls[target] == "" {
			return
		}
		to := g.peers[target]
		if dst != serverIP && (to == nil || to.ip != dst) {
			return
		}
	}
	// Scope duplicates to a session and compare the actual decoded message.
	stamp := fmt.Sprintf("rf/%d/%d/%d/%d/%s", p.sid, p.id, target, seq, s)
	var one int
	repeat := g.db.QueryRow("SELECT 1 FROM seen WHERE node=? AND stamp=? AND created>?", g.c.Node, stamp, now.Unix()-30).Scan(&one) == nil
	if !repeat {
		if target != 2 {
			if _, e := g.insert(p.id, target, s, "queued", "radio"); e != nil {
				return
			}
		} else {
			if _, e := g.insert(p.id, 2, s, "received", "radio"); e != nil {
				return
			}
			if !g.command(p.id, s) && g.c.Echo {
				g.insert(2, p.id, s, "queued", "echo")
			}
		}
		g.db.Exec("INSERT OR REPLACE INTO seen VALUES(?,?,?)", g.c.Node, stamp, now.Unix())
	}
	if b[2]&64 != 0 {
		p.push("receipt", []byte{0, 3, 0x9f | (b[2] & 32), 0, seq}, 1100*time.Millisecond)
	}
	p.checkAt = now.Add(2800 * time.Millisecond)
}
func (g *gateway) command(id uint32, s string) bool {
	first := strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])
	parts := strings.Fields(first)
	if len(parts) == 0 {
		return false
	}
	var answer string
	switch strings.ToUpper(parts[0]) {
	case "HELP":
		answer = "ID STATUS ECHO <text> APRS STATUS|ON|OFF APRS <call> <text> SUB <group> UNSUB <group> LIST"
	case "STATUS", "ID":
		answer = fmt.Sprintf("%d %s TMS OK APRS %s", id, g.calls[id], g.aprsState(id))
	case "ECHO":
		if len(parts) < 2 {
			return false
		}
		answer = strings.TrimSpace(first[len(parts[0]):])
	case "APRS", "SUB", "UNSUB", "LIST":
		// APX Rply can include the original message. Never publish a quote.
		if strings.ContainsAny(strings.TrimSpace(s), "\r\n") {
			answer = "APRS USE COMPOSE - ONE LINE ONLY"
		} else {
			answer = g.aprsCommand(id, first, parts)
		}
	default:
		return false
	}
	if _, err := g.insert(2, id, answer, "queued", "service"); err != nil {
		log.Print("cannot queue service reply")
	}
	return true
}
func (g *gateway) dispatch(p *radio, now time.Time) {
	p.expireLocation(now)
	if !now.Before(p.expires) {
		g.forget(p.id)
		g.release(p)
		return
	}
	if p.pending != nil {
		if now.After(p.pending.due) {
			g.mark(p.pending.mid, p.id, "uncertain")
			p.pending = nil
		}
		return
	}
	if p.waiting != nil && now.After(p.waiting.due) {
		g.mark(p.waiting.mid, p.id, "unconfirmed")
		p.waiting = nil
	}
	if p.ready && !p.refreshing && p.expires.Sub(now) <= 55*time.Second && p.waiting == nil && len(p.jobs) == 0 {
		p.refreshing = true
		p.probes = 0
		p.probe()
	}
	if (!p.ready || p.refreshing) && !p.probeUntil.IsZero() && now.After(p.probeUntil) {
		p.probeUntil = time.Time{}
		if p.probes < 2 {
			p.probe()
		} else {
			g.event("radio", p.id, 0, "no_tms_response")
		}
	}
	var j job
	if len(p.jobs) > 0 {
		if now.Before(p.jobs[0].due) {
			return
		}
		j = p.jobs[0]
		p.jobs = p.jobs[1:]
	} else if q := p.location; q != nil && q.State == "queued" && p.ready && p.ars && !p.recovering && !p.refreshing &&
		p.waiting == nil && !now.Before(p.checkAt) {
		j.kind = "location"
		j.data = q.request()
		q.State = "sent"
	} else {
		if !p.ready || p.refreshing || p.waiting != nil || now.Before(p.checkAt) {
			return
		}
		p.checkAt = now.Add(time.Second)
		var src uint32
		var s string
		err := g.db.QueryRow("SELECT id,source,text FROM messages WHERE node=? AND destination=? AND status='queued' ORDER BY id LIMIT 1", g.c.Node, p.id).Scan(&j.mid, &src, &s)
		if err != nil {
			return
		}
		g.seq = (g.seq + 1) & 31
		j.kind = "text"
		j.seq = g.seq
		j.data = encodeText(src, j.seq, s)
		if j.data == nil {
			g.mark(j.mid, p.id, "invalid")
			return
		}
		g.mark(j.mid, p.id, "sending")
	}
	g.request++
	j.req = g.request
	j.due = now.Add(15 * time.Second)
	port := uint16(tmsPort)
	if j.kind == "ars" {
		port = arsPort
	} else if j.kind == "location" {
		port = locationPort
	}
	if j.kind == "probe" {
		p.probes++
		p.probeUntil = now.Add(16 * time.Second)
	}
	if !g.send(frame{op: tx, id: p.id, sid: p.sid, req: j.req, ip: p.ip, data: packet(serverIP, p.ip, port, uint16(g.request), j.data)}) {
		g.mark(j.mid, p.id, "uncertain")
		return
	}
	p.pending = &j
}
func (g *gateway) run() {
	ticks := time.NewTicker(100 * time.Millisecond)
	var last, clean time.Time
	for now := range ticks.C {
		g.Lock()
		if now.Sub(clean) > time.Minute {
			g.db.Exec("DELETE FROM registrations WHERE expires_ms<=?", now.UnixMilli())
			g.db.Exec("DELETE FROM seen WHERE created<?", now.Unix()-86400)
			g.expireMail(now)
			g.db.Exec("UPDATE messages SET status='unconfirmed' WHERE status='aprs_pending' AND created<?", now.Unix()-300)
			clean = now
		}
		if g.connected {
			if now.Sub(last) > 10*time.Second {
				g.send(frame{op: ping})
				last = now
			}
			for _, p := range g.peers {
				g.dispatch(p, now)
			}
		}
		g.Unlock()
	}
}
