// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"log"
	"time"
)

const (
	mailFreshness    = 2 * time.Minute
	mailProbeBackoff = time.Minute
)

// A lease can never have been saved earlier than its expiry minus one
// hour. A clock behind that bound was observed on Pi-Star before NTP.
// Wait before listening for P25D, not inside the ten-second SNAPSHOT window.
func (g *gateway) waitForClock(now func() time.Time, sleep func(time.Duration)) {
	var earliest int64
	err := g.db.QueryRow("SELECT coalesce(max(expires_ms),0) - 3600000 FROM registrations WHERE node=?", g.c.Node).Scan(&earliest)
	if err != nil {
		log.Print("cannot validate saved registration time")
		g.skipFirstRestore = true
		return
	}
	for i := 0; now().UnixMilli() < earliest; i++ {
		if i == 0 {
			log.Print("clock behind saved registration, waiting for synchronization")
		}
		if i >= 120 {
			g.skipFirstRestore = true
			log.Print("clock still behind, skipping saved registrations for this connection")
			return
		}
		sleep(time.Second)
	}
}

// A matching negative RF response allows one retry of the same row and
// TMS sequence. Neither an ACK timeout nor a lost receipt proves rejection.
func (g *gateway) retryRejected(p *radio, j *job, now time.Time) {
	r, err := g.db.Exec("UPDATE messages SET status='queued',retry_seq=? WHERE node=? AND destination=? AND id=? AND status='sending' AND retry_seq IS NULL", j.seq, g.c.Node, p.id, j.mid)
	if err != nil {
		g.mark(j.mid, p.id, "uncertain")
		return
	}
	n, err := r.RowsAffected()
	if err != nil || n != 1 {
		g.mark(j.mid, p.id, "failed")
		return
	}
	g.event("message", p.id, j.mid, "queued")
	p.rejected = j
	p.lastTMS = time.Time{}
	p.checkAt = now.Add(3 * time.Second)
}

// Make the transition durable before handing any text to the host. A
// failed DB write must never leave a transmitted message eligible for replay.
func (g *gateway) claimMail(id int64, radio uint32, cutoff int64) bool {
	r, err := g.db.Exec("UPDATE messages SET status='sending' WHERE node=? AND destination=? AND id=? AND status='queued' AND created>=?", g.c.Node, radio, id, cutoff)
	if err != nil {
		log.Print("cannot claim queued message")
		return false
	}
	n, err := r.RowsAffected()
	if err != nil || n != 1 {
		return false
	}
	g.event("message", radio, id, "sending")
	return true
}

func (p *radio) confirmedTMS(now time.Time) {
	p.lastTMS = now
	p.nextMailProbe = time.Time{}
}
