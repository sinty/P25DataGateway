// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Operational overrides are scoped to a node. Credentials and system-managed
// configuration are never included in the web model.
type preferences struct {
	Echo, Route, BlockAPRS, BlockLocation bool
	Welcome                               string
	QueueHours                            int
}
type panelEvent struct {
	When    int64
	Kind    string
	Radio   uint32
	Message int64
	State   string
}
type panelState struct {
	settings, defaults preferences
	revision           int64
	started            time.Time
	recent             []panelEvent
}

func (p preferences) valid() bool {
	return p.QueueHours >= 1 && p.QueueHours <= 24 && (p.Welcome == "" || validText(p.Welcome))
}
func (g *gateway) applyPreferences(p preferences) {
	g.panel.settings = p
	g.c.Echo, g.c.Route, g.c.Welcome = p.Echo, p.Route, p.Welcome
	if p.BlockLocation {
		g.tracks = nil
		for _, r := range g.peers {
			// Discard the point without resetting the minimum radio interval.
			if r.location != nil {
				r.locationCooldown = r.location.started.Add(time.Minute)
			}
			r.location = nil
		}
	}
}
func (g *gateway) initPanel() error {
	g.panel.started = time.Now()
	g.panel.defaults = preferences{Echo: g.c.Echo, Route: g.c.Route, Welcome: g.c.Welcome, QueueHours: 24}
	g.panel.settings = g.panel.defaults
	if _, e := g.db.Exec("CREATE TABLE IF NOT EXISTS web_preferences(node INTEGER PRIMARY KEY,revision INTEGER NOT NULL,settings TEXT NOT NULL)"); e != nil {
		return e
	}
	var raw string
	e := g.db.QueryRow("SELECT revision,settings FROM web_preferences WHERE node=?", g.c.Node).Scan(&g.panel.revision, &raw)
	if e == sql.ErrNoRows || (e == nil && raw == "null") {
		return nil
	}
	if e != nil {
		return e
	}
	var p preferences
	if json.Unmarshal([]byte(raw), &p) != nil || !p.valid() {
		return errors.New("invalid web preferences")
	}
	g.applyPreferences(p)
	return nil
}
func (g *gateway) canTransmitAPRS() bool {
	return g.verified && g.c.APRS.Transmit && !g.panel.settings.BlockAPRS
}
func (g *gateway) expireMail(now time.Time) {
	g.db.Exec("UPDATE messages SET status='expired' WHERE node=? AND status='queued' AND created<?", g.c.Node, now.Unix()-int64(g.panel.settings.QueueHours)*3600)
}
func (g *gateway) record(kind string, id uint32, mid int64, state string) {
	e := panelEvent{time.Now().Unix(), kind, id, mid, state}
	if len(g.panel.recent) == 100 {
		copy(g.panel.recent, g.panel.recent[1:])
		g.panel.recent = g.panel.recent[:99]
	}
	g.panel.recent = append(g.panel.recent, e)
}

type panelStation struct {
	StatusQuery                                statusQueryView
	LocationSchedule                           *pollView     `json:",omitempty"`
	LastStatus                                 *statusRecord `json:",omitempty"`
	ID                                         uint32
	Callsign, APRS, IP, RFIP                   string
	SSID                                       int
	Registered, Recovering, ARS, TMS, Location bool
	Expires                                    int64
	Subscriptions                              map[string]bool
}

func (g *gateway) overview(w http.ResponseWriter) {
	g.Lock()
	defer g.Unlock()
	stations := []panelStation{}
	active, ready := 0, 0
	for id, call := range g.calls {
		s := panelStation{ID: id, Callsign: call, APRS: g.address(id), SSID: g.c.Radios[id], Subscriptions: g.subscribed[id]}
		s.StatusQuery = g.queryView(id, time.Now())
		last, err := g.statuses(id, 1)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		if len(last) > 0 {
			s.LastStatus = &last[0]
		}
		s.Location = g.c.LRRP[id] == s.APRS
		if s.Location {
			s.LocationSchedule = g.pollView(id, time.Now())
		}
		if g.pool != nil && g.pool.address[id] != 0 {
			s.IP = ipv4(g.pool.address[id]).String()
		}
		if p := g.peers[id]; g.connected && p != nil && time.Now().Before(p.expires) {
			s.Expires = p.expires.Unix()
			s.Recovering = p.recovering
			s.Registered = !p.recovering
			s.ARS, s.TMS = p.ars, p.ready
			s.IP = ipv4(p.ip).String()
			s.RFIP = s.IP
			if p.alias {
				s.RFIP = ipv4(motorolaIP(id)).String()
			}
			if s.Registered {
				active++
			}
			if s.TMS {
				ready++
			}
		}
		stations = append(stations, s)
	}
	sort.Slice(stations, func(i, j int) bool { return stations[i].ID < stations[j].ID })
	var queued, flight int
	if err := g.db.QueryRow("SELECT count(CASE WHEN status='queued' THEN 1 END),count(CASE WHEN status IN ('sending','air_ack','aprs_pending') THEN 1 END) FROM messages WHERE node=? AND status IN ('queued','sending','air_ack','aprs_pending')", g.c.Node).Scan(&queued, &flight); err != nil {
		w.WriteHeader(503)
		return
	}
	var pool any
	if p := g.pool; p != nil {
		pool = map[string]any{"first": ipv4(p.first), "last": ipv4(p.last), "slots": p.last - p.first + 1, "reserved": len(p.address), "motorola": p.motorola}
	}
	var events []panelEvent
	for i := len(g.panel.recent) - 1; i >= 0; i-- {
		events = append(events, g.panel.recent[i])
	}
	login := ""
	if g.calls[g.c.APRS.LoginID] != "" {
		login = g.address(g.c.APRS.LoginID)
	}
	json.NewEncoder(w).Encode(map[string]any{
		"node": g.c.Node, "host": g.connected, "now": time.Now().Unix(), "started": g.panel.started.Unix(),
		"active": active, "ready": ready, "queued": queued, "inflight": flight, "pool": pool, "stations": stations,
		"aprs":   map[string]any{"enabled": g.c.APRS.Enable, "online": g.aprsOnline, "mode": g.aprsMode(), "login": login, "groups": g.c.APRS.Groups, "tx": g.c.APRS.Transmit},
		"events": events, "settings": g.panel.settings, "defaults": g.panel.defaults, "revision": g.panel.revision,
	})
}
func readJSON(r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func (g *gateway) saveSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Revision *int64
		Settings *preferences
		Reset    bool
	}
	if !readJSON(r, &in) || in.Revision == nil || (!in.Reset && (in.Settings == nil || !in.Settings.valid())) {
		w.WriteHeader(400)
		return
	}
	g.Lock()
	defer g.Unlock()
	if *in.Revision != g.panel.revision {
		w.WriteHeader(409)
		return
	}
	p := g.panel.defaults
	if !in.Reset {
		p = *in.Settings
	}
	raw, _ := json.Marshal(p)
	if in.Reset {
		raw = []byte("null")
	}
	if _, err := g.db.Exec("INSERT OR REPLACE INTO web_preferences VALUES(?,?,?)", g.c.Node, g.panel.revision+1, string(raw)); err != nil {
		w.WriteHeader(503)
		return
	}
	g.panel.revision++
	g.applyPreferences(p)
	g.expireMail(time.Now())
	g.event("settings", 0, 0, "saved")
	w.WriteHeader(204)
}
func (g *gateway) cancelMail(w http.ResponseWriter, path string) {
	id, err := strconv.ParseInt(strings.TrimPrefix(path, "messages/"), 10, 64)
	if err != nil || id < 1 {
		w.WriteHeader(400)
		return
	}
	g.Lock()
	defer g.Unlock()
	var dst uint32
	err = g.db.QueryRow("UPDATE messages SET status='cancelled' WHERE node=? AND id=? AND status='queued' RETURNING destination", g.c.Node, id).Scan(&dst)
	if err == sql.ErrNoRows {
		w.WriteHeader(409)
		return
	}
	if err != nil {
		w.WriteHeader(503)
		return
	}
	g.event("message", dst, id, "cancelled")
	w.WriteHeader(204)
}

// Keyset pagination keeps older queue entries reachable even with busy radios.
func (g *gateway) panelMail(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var before int64
	if v := q.Get("before"); v != "" {
		var err error
		if before, err = strconv.ParseInt(v, 10, 64); err != nil || before <= 0 {
			w.WriteHeader(400)
			return
		}
	}
	where := "node=? AND (?=0 OR id<?)"
	switch q.Get("view") {
	case "queue":
		where += " AND status='queued'"
	case "incoming":
		where += " AND (origin='aprs-in' OR origin='radio')"
	case "outgoing":
		where += " AND (origin='api' OR origin='aprs-out')"
	case "issues":
		where += " AND status IN ('failed','uncertain','unconfirmed','invalid','aprs_rej','held','expired')"
	case "":
	default:
		w.WriteHeader(400)
		return
	}
	rows, e := g.db.Query("SELECT id,source,destination,text,status,origin,created FROM messages WHERE "+where+" ORDER BY id DESC LIMIT 31", g.c.Node, before, before)
	if e != nil {
		w.WriteHeader(503)
		return
	}
	defer rows.Close()
	list := []message{}
	for rows.Next() {
		var m message
		if rows.Scan(&m.ID, &m.Source, &m.Destination, &m.Text, &m.Status, &m.Origin, &m.Created) != nil {
			w.WriteHeader(503)
			return
		}
		list = append(list, m)
	}
	if rows.Err() != nil {
		w.WriteHeader(503)
		return
	}
	more := len(list) > 30
	if more {
		list = list[:30]
	}
	json.NewEncoder(w).Encode(map[string]any{"mail": list, "more": more})
}
