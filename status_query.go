// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// STS_Q_RSP carries addresses, but no transaction ID. Serialize requests
// across the node. Never retry a query or carry it over a host reconnect.
type statusQueryState struct {
	id, request  uint32
	owner, state string
	start        time.Time
	code         byte
}

type statusQueryView struct {
	Supported  bool
	State      string
	Started    int64
	RetryAfter int
	Code       *byte `json:",omitempty"`
}

func (q statusQueryState) pending() bool {
	return q.state == "submitted" || q.state == "queued"
}

func (g *gateway) supportsQuery(id uint32) bool {
	return g.connected && g.host != nil && g.queryTarget != 0 && id != g.queryTarget &&
		g.calls[id] != "" && (g.pool == nil || g.pool.address[id] != 0)
}

// All state transitions run under the gateway lock. The RF window is
// eight seconds. Leave two seconds for loopback and scheduling delays.
func (g *gateway) queryView(id uint32, now time.Time) statusQueryView {
	v := statusQueryView{Supported: g.supportsQuery(id)}
	q := &g.query
	if q.start.IsZero() {
		return v
	}
	age := now.Sub(q.start)
	if q.pending() && age >= 10*time.Second {
		q.state = "timeout"
	}
	if age < 16*time.Second {
		v.RetryAfter = 16 - int(age/time.Second)
	}
	if q.id == id && q.owner == g.calls[id] {
		v.Started = q.start.UnixMilli()
		v.State = q.state
		if q.state == "answered" {
			v.Code = &q.code
		}
	}
	return v
}

func (g *gateway) handleStatusQuery(f frame, now time.Time) {
	if !g.connected || f.sid != 0 || f.ip != 0 {
		return
	}
	if f.id == 0 && f.req == 0 && f.flags == 0 && len(f.data) == 3 && g.queryTarget == 0 {
		target := uint32(f.data[0])<<16 | uint32(be.Uint16(f.data[1:]))
		if target > 0 && target < 0xffffff {
			g.queryTarget = target
		}
		return
	}
	q := &g.query
	if !g.supportsQuery(f.id) || !q.pending() || q.id != f.id || q.owner != g.calls[f.id] ||
		q.request != f.req || f.req == 0 || now.Sub(q.start) >= 10*time.Second {
		return
	}
	if q.state == "submitted" && len(f.data) == 0 {
		switch f.flags {
		case 1:
			q.state = "queued"
		case 4:
			q.state = "busy"
		case 5:
			q.state = "rejected"
		}
		return
	}
	if q.state != "queued" || f.flags != 2 || len(f.data) != 5 {
		return
	}
	target := uint32(f.data[2])<<16 | uint32(be.Uint16(f.data[3:]))
	if target != g.queryTarget {
		return
	}
	if err := g.storeStatus(f, target, now); err != nil {
		q.state = "storage_error"
		return
	}
	q.state, q.code = "answered", f.data[0]
}

func (g *gateway) queryAPI(w http.ResponseWriter, r *http.Request, raw string) {
	n, err := strconv.ParseUint(raw, 10, 24)
	id := uint32(n)
	g.Lock()
	defer g.Unlock()
	if err != nil || g.calls[id] == "" {
		w.WriteHeader(404)
		return
	}
	now := time.Now()
	view := g.queryView(id, now)
	switch r.Method {
	case "GET":
	case "POST":
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.URL.RawQuery != "" {
			w.WriteHeader(400)
			return
		}
		if !view.Supported {
			w.WriteHeader(409)
			return
		}
		if view.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(view.RetryAfter))
			w.WriteHeader(429)
			return
		}
		for _, p := range g.peers {
			if p.pending != nil || p.recovering || p.refreshing {
				w.WriteHeader(409)
				return
			}
		}
		g.request++
		if g.request == 0 {
			g.request++
		}
		g.query = statusQueryState{id: id, request: g.request, owner: g.calls[id], state: "submitted", start: now}
		if !g.send(frame{op: statusQuery, id: id, req: g.request}) {
			g.query.state = "disconnected"
			w.WriteHeader(503)
			return
		}
		view = g.queryView(id, now)
		w.WriteHeader(202)
	default:
		w.WriteHeader(405)
		return
	}
	json.NewEncoder(w).Encode(view)
}
