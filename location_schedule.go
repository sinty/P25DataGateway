// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type locationPoll struct {
	owner   string
	minutes int
	next    time.Time
}

// Never expose the LRRP payload in the overview or schedule endpoints.
type pollView struct {
	Minutes  int
	Next     int64
	Paused   bool
	State    string
	Received int64
}

func (g *gateway) locationAllowed(id uint32) bool {
	return g.calls[id] != "" && g.c.LRRP[id] == g.address(id)
}

func (p *radio) nextLocation() time.Time {
	if p.location != nil {
		return p.location.started.Add(time.Minute)
	}
	return p.locationCooldown
}

func (g *gateway) loadLocationPolls() error {
	g.polls = make(map[uint32]locationPoll)
	rows, err := g.db.Query("SELECT radio, owner, minutes, next_ms FROM location_polls WHERE node=?", g.c.Node)
	if err != nil {
		return err
	}
	defer rows.Close()
	var stale []uint32
	for rows.Next() {
		var id uint32
		var v locationPoll
		var ms int64
		if err := rows.Scan(&id, &v.owner, &v.minutes, &ms); err != nil {
			return err
		}
		if !g.locationAllowed(id) || g.address(id) != v.owner || v.minutes < 1 || v.minutes > 1440 {
			stale = append(stale, id)
			continue
		}
		v.next = time.UnixMilli(ms)
		g.polls[id] = v
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range stale {
		if err := g.savePoll(id, locationPoll{}); err != nil {
			return err
		}
	}
	return nil
}

func (g *gateway) savePoll(id uint32, v locationPoll) error {
	if v.minutes == 0 {
		if _, err := g.db.Exec("DELETE FROM location_polls WHERE node=? AND radio=?", g.c.Node, id); err != nil {
			return err
		}
		delete(g.polls, id)
		return nil
	}
	if _, err := g.db.Exec("INSERT OR REPLACE INTO location_polls(node,radio,owner,minutes,next_ms) VALUES(?,?,?,?,?)", g.c.Node, id, v.owner, v.minutes, v.next.UnixMilli()); err != nil {
		return err
	}
	g.polls[id] = v
	return nil
}

func (g *gateway) pollReady(p *radio, now time.Time) bool {
	return g.connected && !g.panel.settings.BlockLocation && p != nil && p.ars && p.ready && !p.refreshing && !p.recovering && p.expires.Sub(now) >= 90*time.Second
}

func (g *gateway) pollView(id uint32, now time.Time) *pollView {
	v := g.polls[id]
	p := g.peers[id]
	out := &pollView{Minutes: v.minutes}
	if v.minutes > 0 {
		out.Next = v.next.Unix()
		out.Paused = !g.pollReady(p, now)
	}
	if p != nil && !g.panel.settings.BlockLocation {
		p.expireLocation(now)
		if q := p.location; q != nil {
			out.State, out.Received = q.State, q.Received
		}
		if v.minutes > 0 && p.nextLocation().After(v.next) {
			out.Next = p.nextLocation().Unix()
		}
	}
	return out
}

func (g *gateway) locationScheduleAPI(w http.ResponseWriter, r *http.Request, path string) {
	parts := strings.Split(path, "/")
	if len(parts) != 3 || parts[0] != "radios" || parts[2] != "location-schedule" {
		w.WriteHeader(404)
		return
	}
	n, err := strconv.ParseUint(parts[1], 10, 24)
	if err != nil {
		w.WriteHeader(404)
		return
	}
	id := uint32(n)
	var in struct{ Minutes, Previous *int }
	switch r.Method {
	case "GET":
	case "PUT":
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if !readJSON(r, &in) || in.Minutes == nil || in.Previous == nil || *in.Minutes < 0 || *in.Minutes > 1440 {
			w.WriteHeader(400)
			return
		}
	default:
		w.WriteHeader(405)
		return
	}
	g.Lock()
	defer g.Unlock()
	if !g.locationAllowed(id) {
		w.WriteHeader(404)
		return
	}
	now := time.Now()
	if r.Method == "PUT" {
		current := g.polls[id].minutes
		if current != *in.Previous || (*in.Minutes > 0 && g.panel.settings.BlockLocation) {
			w.WriteHeader(409)
			return
		}
		if current != *in.Minutes {
			v := locationPoll{owner: g.address(id), minutes: *in.Minutes, next: now.Add(5 * time.Second)}
			if err := g.savePoll(id, v); err != nil {
				w.WriteHeader(503)
				return
			}
		}
	}
	json.NewEncoder(w).Encode(g.pollView(id, now))
}

// Called only after checking the station's TMS queue. Commit the next
// deadline before TX. A reconnect or a slow radio never creates a backlog.
func (g *gateway) dueLocation(p *radio, now time.Time) *locationQuery {
	v, ok := g.polls[p.id]
	if !ok || now.Before(v.next) || !g.pollReady(p, now) || !g.locationAllowed(p.id) || g.address(p.id) != v.owner {
		return nil
	}
	if now.Before(p.nextLocation()) {
		return nil
	}
	g.queryView(p.id, now)
	if g.query.pending() {
		return nil
	}
	for _, other := range g.peers {
		other.expireLocation(now)
		if other.pending != nil || other.waiting != nil || len(other.jobs) > 0 || other.refreshing || other.location != nil && other.location.active() {
			return nil
		}
	}
	q, err := newLocationQuery(now, true)
	if err != nil {
		return nil
	}
	v.next = now.Add(time.Duration(v.minutes) * time.Minute)
	if g.savePoll(p.id, v) != nil {
		return nil
	}
	p.location = q
	return q
}
