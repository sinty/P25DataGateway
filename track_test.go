// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPanelTrackLifecycle(t *testing.T) {
	ui := panelFixture(t)
	g := ui.g
	const id = 1000001
	g.c.LRRP = map[uint32]string{id: "N0AAA-7"}
	now := time.Now()
	q := &locationQuery{State: "position", Point: &coordinates{Latitude: 1, Longitude: 2}}
	g.recordTrack(id, q, now.Add(-time.Hour))
	g.recordTrack(id, q, now.Add(-4*time.Minute))
	g.recordTrack(id+1, q, now)
	token := [4]byte{1}
	g.startTrackRequest(id, token)
	g.startTrackRequest(id, token)
	g.recordTrack(id, q, now.Add(-3*time.Minute))
	g.recordTrack(id, &locationQuery{State: "insufficient_accuracy"}, now.Add(-2*time.Minute))
	g.recordTrack(id, q, now.Add(-time.Minute))
	g.startTrackRequest(id, token)
	g.startTrackRequest(id, [4]byte{2})
	g.recordTrack(id, q, now)
	requestUI(t, ui, "", "GET", "/panel/tracks", "", 401)
	auth := loginUI(t, ui)
	requestUI(t, ui, auth, "POST", "/panel/tracks", "", 404)
	read := func() map[uint32][]trackSample {
		raw := requestUI(t, ui, auth, "GET", "/panel/tracks", "", 200)
		var v map[uint32][]trackSample
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	result := read()
	a := result[id]
	if len(result) != 1 || len(a) != 4 || a[1].Break || !a[2].Break || !a[3].Break || a[0].Latitude != 1 || a[0].Longitude != 2 {
		t.Fatal("track segmentation, access or retention")
	}
	if strings.Contains(requestUI(t, ui, auth, "GET", "/panel/overview", "", 200), "latitude") {
		t.Fatal("leaked into overview")
	}
	g.pruneTracks(now.Add(time.Hour))
	if len(g.tracks) != 0 {
		t.Fatal("expired samples")
	}
	for i := 0; i < 70; i++ {
		g.recordTrack(id, q, now)
	}
	if len(g.tracks[id].samples) != 64 {
		t.Fatal("limit")
	}
	g.c.LRRP[id] = "N0BBB-7"
	if len(read()) != 0 || len(g.tracks) != 0 {
		t.Fatal("identity change")
	}
	g.c.LRRP[id] = "N0AAA-7"
	g.recordTrack(id, q, now)
	g.applyPreferences(preferences{BlockLocation: true})
	if len(read()) != 0 || len(g.tracks) != 0 {
		t.Fatal("block")
	}
	g.applyPreferences(preferences{})
	if len(read()) != 0 {
		t.Fatal("resurrection")
	}
}
