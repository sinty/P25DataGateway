// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLocationScheduleAccess(t *testing.T) {
	ui := panelFixture(t)
	g := ui.g
	const path = "/panel/radios/1000001/location-schedule"
	const enable = `{"Minutes":1,"Previous":0}`
	requestUI(t, ui, "", "PUT", path, enable, 401)
	token := loginUI(t, ui)
	requestUI(t, ui, token, "PUT", path, enable, 404)
	g.c.LRRP = map[uint32]string{1000001: "N0AAA-7"}
	for _, data := range []string{`{}`, `{"Minutes":1}`, `{"Minutes":-1,"Previous":0}`, `{"Minutes":1441,"Previous":0}`, `{"Minutes":1.5,"Previous":0}`, enable + enable} {
		requestUI(t, ui, token, "PUT", path, data, 400)
	}
	if len(g.polls) != 0 {
		t.Fatal("not opt-in")
	}
	requestUI(t, ui, token, "PUT", path, enable, 200)
	requestUI(t, ui, token, "PUT", path, enable, 409)
	old := g.polls[1000001].next
	requestUI(t, ui, token, "PUT", path, `{"Minutes":1,"Previous":1}`, 200)
	if !old.Equal(g.polls[1000001].next) {
		t.Fatal("duplicate PUT rescheduled")
	}
	r := httptest.NewRequest("GET", "/api/v1/radios/1000001/location-schedule", nil)
	r.Header.Set("Authorization", "Bearer "+g.c.Token)
	w := httptest.NewRecorder()
	g.api(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"Paused":true`) {
		t.Fatal("offline")
	}
	g.peers[1000001] = &radio{location: &locationQuery{started: time.Now(), State: "position", Point: &coordinates{}}}
	for _, route := range []string{path, "/panel/overview"} {
		s := requestUI(t, ui, token, "GET", route, "", 200)
		if strings.Contains(s, "latitude") || strings.Contains(s, "point") || !strings.Contains(s, `"State":"position"`) {
			t.Fatal("unsafe or missing summary")
		}
	}
	g.applyPreferences(preferences{BlockLocation: true})
	if !g.peers[1000001].nextLocation().After(time.Now()) {
		t.Fatal("blocking reset the rate limit")
	}
	requestUI(t, ui, token, "PUT", path, `{"Minutes":2,"Previous":1}`, 409)
	requestUI(t, ui, token, "PUT", path, `{"Minutes":0,"Previous":1}`, 200)
	if len(g.polls) != 0 || g.peers[1000001].location != nil {
		t.Fatal("disable")
	}
	if err := g.loadLocationPolls(); err != nil || len(g.polls) != 0 {
		t.Fatal("durable disable")
	}
}

func TestLocationPollDispatch(t *testing.T) {
	g := fixture(t)
	const id = 1000001
	g.c.LRRP = map[uint32]string{id: "N0AAA-7"}
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	g.handle(frame{op: up, id: id, ip: 0x0a19000a, sid: 57, req: 3600000, flags: 1})
	p := g.peers[id]
	p.jobs = nil
	p.ready = true
	p.lastTMS = time.Now()
	now := time.Now()
	if err := g.savePoll(id, locationPoll{owner: "N0AAA-7", minutes: 1, next: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	skip := func() {
		t.Helper()
		if g.dueLocation(p, now) != nil {
			t.Fatal("sent despite guard")
		}
	}
	p.refreshing = true
	skip()
	p.refreshing = false
	p.recovering = true
	skip()
	p.recovering = false
	p.ready = false
	skip()
	p.ready = true
	p.ars = false
	skip()
	p.ars = true
	g.connected = false
	skip()
	g.connected = true
	p.expires = now.Add(89 * time.Second)
	skip()
	p.expires = now.Add(time.Hour)
	g.c.LRRP[id] = "N0BBB-7"
	skip()
	g.c.LRRP[id] = "N0AAA-7"
	g.panel.settings.BlockLocation = true
	skip()
	g.panel.settings.BlockLocation = false
	g.query = statusQueryState{state: "submitted", start: now}
	skip()
	g.query = statusQueryState{}
	p.location = &locationQuery{started: now.Add(-59 * time.Second), State: "timeout"}
	skip()
	p.location = nil
	g.peers[id+1] = &radio{pending: &job{kind: "text"}}
	skip()
	delete(g.peers, id+1)
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	g.host = server
	dispatch := func(at time.Time) frame {
		c := make(chan frame, 1)
		go func() { client.SetReadDeadline(time.Now().Add(time.Second)); f, _ := readFrame(client); c <- f }()
		g.dispatch(p, at)
		return <-c
	}
	if _, err := g.db.Exec("INSERT INTO messages(node,source,destination,text,status,created) VALUES(?,?,?,?,?,?)", g.c.Node, 2, id, "example", "queued", now.Unix()); err != nil {
		t.Fatal(err)
	}
	if dispatch(now).op != tx || p.pending == nil || p.pending.kind != "text" || p.location != nil {
		t.Fatal("mail priority")
	}
	p.pending = nil
	now = now.Add(2 * time.Second)
	f := dispatch(now)
	_, port, b := decodeIP(f.data, serverIP)
	if port != locationPort || len(b) != 8 || p.location == nil || !p.location.scheduled || p.location.State != "sent" {
		t.Fatal("no LRRP")
	}
	g.handle(frame{op: status, id: id, sid: p.sid, ip: p.ip, req: f.req, flags: 4})
	if p.location.State != "busy" || p.pending != nil {
		t.Fatal("busy")
	}
	now = now.Add(59 * time.Second)
	skip()
	now = now.Add(time.Second)
	second := dispatch(now)
	if second.op != tx || second.req == f.req || p.location.State != "sent" {
		t.Fatal("next interval")
	}
	if err := g.db.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := openGateway(g.c)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.db.Close()
	if restored.polls[id].next.UnixMilli() != now.Add(time.Minute).UnixMilli() {
		t.Fatal("deadline lost on restart")
	}
	restored.c.LRRP[id] = "N0BBB-7"
	if err := restored.loadLocationPolls(); err != nil || len(restored.polls) != 0 {
		t.Fatal("stale schedule")
	}
	restored.c.LRRP[id] = "N0AAA-7"
	if err := restored.loadLocationPolls(); err != nil || len(restored.polls) != 0 {
		t.Fatal("stale schedule resurrected")
	}
}
