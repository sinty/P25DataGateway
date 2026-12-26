// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"encoding/json"
	"net/http"
	"time"
)

// Separate from the voice-position database, event feed and overview.
// The gateway mutex protects the complete lifetime of these samples.
type trackSample struct {
	coordinates
	Received int64
	Break    bool
	at       time.Time
}
type radioTrack struct {
	owner        string
	samples      []trackSample
	gap, pending bool
	token        [4]byte
}

func (g *gateway) interruptTrack(id uint32) {
	if tr := g.tracks[id]; tr != nil {
		tr.gap = true
		tr.pending = false
	}
}

func (g *gateway) startTrackRequest(id uint32, token [4]byte) {
	if tr := g.tracks[id]; tr != nil {
		// A new transaction following a timeout, busy or rejected request
		// breaks the line. A link-level retry uses the original token.
		if tr.pending && tr.token != token {
			tr.gap = true
		}
		tr.pending, tr.token = true, token
	}
}

func (g *gateway) recordTrack(id uint32, q *locationQuery, now time.Time) {
	if g.c.WebListen == "" || g.panel.settings.BlockLocation || !g.locationAllowed(id) {
		delete(g.tracks, id)
		return
	}
	if q.State != "position" || q.Point == nil {
		g.interruptTrack(id)
		return
	}
	if g.tracks == nil {
		g.tracks = make(map[uint32]*radioTrack)
	}
	tr := g.tracks[id]
	if tr == nil || tr.owner != g.address(id) {
		tr = &radioTrack{owner: g.address(id)}
		g.tracks[id] = tr
	}
	n := len(tr.samples)
	if n > 0 {
		elapsed := now.Sub(tr.samples[n-1].at)
		interval := time.Duration(g.polls[id].minutes) * time.Minute
		if interval < time.Minute {
			interval = time.Minute
		}
		if elapsed > interval+45*time.Second || elapsed < 0 {
			tr.gap = true
		}
	}
	// Bound memory even across repeated registration changes.
	if n >= 64 {
		copy(tr.samples, tr.samples[1:])
		tr.samples = tr.samples[:n-1]
	}
	tr.samples = append(tr.samples, trackSample{coordinates: *q.Point, Received: now.Unix(), Break: tr.gap, at: now})
	tr.gap, tr.pending = false, false
}

func (g *gateway) pruneTracks(now time.Time) {
	for id, tr := range g.tracks {
		if g.panel.settings.BlockLocation || !g.locationAllowed(id) || tr.owner != g.address(id) {
			delete(g.tracks, id)
			continue
		}
		for len(tr.samples) > 0 && now.Sub(tr.samples[0].at) >= time.Hour {
			tr.samples[0] = trackSample{}
			tr.samples = tr.samples[1:]
		}
		if len(tr.samples) == 0 {
			delete(g.tracks, id)
		}
	}
}

// Only the authenticated map fetches this response. No public API,
// station identifiers or coordinates in URLs, or on-disk track history.
func (g *gateway) panelTracks(w http.ResponseWriter) {
	g.Lock()
	defer g.Unlock()
	g.pruneTracks(time.Now())
	out := make(map[uint32][]trackSample, len(g.tracks))
	for id, tr := range g.tracks {
		out[id] = tr.samples
	}
	json.NewEncoder(w).Encode(out)
}
