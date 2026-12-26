// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Legacy Motorola LRRP. Each immediate query gets a new correlation token.
// Keep replies separate from voice positions. No persistence or forwarding.
const locationPort = 4001

type coordinates struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type locationQuery struct {
	State     string       `json:"state"`
	Result    uint32       `json:"result,omitempty"`
	Point     *coordinates `json:"point,omitempty"`
	Received  int64        `json:"received,omitempty"`
	token     [4]byte
	started   time.Time
	scheduled bool
}

func newLocationQuery(now time.Time, scheduled bool) (*locationQuery, error) {
	q := &locationQuery{State: "queued", started: now, scheduled: scheduled}
	_, err := rand.Read(q.token[:])
	return q, err
}

func (q *locationQuery) active() bool {
	return q.State == "queued" || q.State == "sent" || q.State == "air_ack"
}

func (p *radio) expireLocation(now time.Time) {
	if q := p.location; q != nil {
		if now.Sub(q.started) >= 5*time.Minute {
			p.location = nil
		} else if q.active() && now.Sub(q.started) >= 30*time.Second {
			q.State = "timeout"
		}
	}
}

func (g *gateway) locationAPI(w http.ResponseWriter, r *http.Request, path string) {
	parts := strings.Split(path, "/")
	if len(parts) != 3 || parts[0] != "radios" || parts[2] != "location" {
		w.WriteHeader(404)
		return
	}
	n, err := strconv.ParseUint(parts[1], 10, 24)
	id := uint32(n)
	g.Lock()
	defer g.Unlock()
	if err != nil || !g.locationAllowed(id) || g.panel.settings.BlockLocation {
		w.WriteHeader(404)
		return
	}
	now := time.Now()
	p := g.peers[id]
	if !g.connected || p == nil || p.recovering || !p.ars || !p.ready || !now.Before(p.expires) {
		w.WriteHeader(409)
		return
	}
	p.expireLocation(now)
	switch r.Method {
	case "POST":
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			w.WriteHeader(400)
			return
		}
		if p.refreshing || p.expires.Sub(now) < 90*time.Second {
			w.WriteHeader(409)
			return
		}
		if now.Before(p.nextLocation()) {
			w.WriteHeader(429)
			return
		}
		q, err := newLocationQuery(now, false)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		p.location = q
		w.WriteHeader(http.StatusAccepted)
	case "GET":
		if p.location == nil {
			w.WriteHeader(404)
			return
		}
	default:
		w.WriteHeader(405)
		return
	}
	json.NewEncoder(w).Encode(p.location)
}

func (q *locationQuery) request() []byte {
	return append([]byte{5, 6, 0x22, 4}, q.token[:]...)
}

// Motorola variable-length integers are big-endian groups of seven bits.
func locationUint(buf []byte) (uint32, []byte, bool) {
	var n uint32
	for i, b := range buf {
		if i >= 5 || n > 0x1ffffff {
			break
		}
		n = n<<7 | uint32(b&0x7f)
		if b < 128 {
			return n, buf[i+1:], true
		}
	}
	return 0, nil, false
}

func parseReport(buf []byte, token [4]byte) (string, uint32, *coordinates) {
	if len(buf) < 9 || buf[0] != 7 || int(buf[1])+2 != len(buf) || buf[2] != 0x22 || buf[3] != 4 || [4]byte(buf[4:8]) != token {
		return "", 0, nil
	}
	var point *coordinates
	var code uint32
	var hasCode bool
	for b := buf[8:]; len(b) > 0; {
		tag := b[0]
		b = b[1:]
		fields := 0
		switch tag {
		case 0x34: // Radio time is not a trusted source for the local receipt timestamp.
			if len(b) < 5 {
				return "", 0, nil
			}
			b = b[5:]
		case 0x37:
			if hasCode {
				return "", 0, nil
			}
			code, b, hasCode = locationUint(b)
			if !hasCode {
				return "", 0, nil
			}
		case 0x38:
			if hasCode {
				return "", 0, nil
			}
			hasCode = true
		case 0x56:
			if len(b) == 0 {
				return "", 0, nil
			}
			b = b[1:]
		case 0x66, 0x51, 0x69:
			if point != nil || len(b) < 8 {
				return "", 0, nil
			}
			lat, lon := be.Uint32(b), int32(be.Uint32(b[4:]))
			point = &coordinates{float64(lat&0x7fffffff) * (90.0 / (1 << 31)), float64(lon) * (360.0 / (1 << 32))}
			if lat>>31 != 0 {
				point.Latitude = -point.Latitude
			}
			b = b[8:]
			if tag != 0x66 {
				fields = 2
			} // radius or altitude, integral and fractional parts
		case 0x6c, 0x70:
			fields = 2
		default:
			return "unsupported_report", 0, nil
		}
		for i := 0; i < fields; i++ {
			var ok bool
			_, b, ok = locationUint(b)
			if !ok {
				return "", 0, nil
			}
		}
	}
	switch code {
	case 0:
		if point != nil {
			return "position", 0, point
		}
		return "no_position", 0, nil
	case 0x10:
		return "gps_unavailable", code, nil
	case 0x200:
		return "insufficient_accuracy", code, nil
	case 0xa:
		return "unsupported_request", code, nil
	default:
		return "radio_error", code, nil
	}
}

func (g *gateway) locationReport(p *radio, b []byte, now time.Time) {
	p.expireLocation(now)
	q := p.location
	if q == nil || (q.State != "sent" && q.State != "air_ack") || !p.ars || !p.ready || p.recovering {
		return
	}
	state, code, point := parseReport(b, q.token)
	if state == "" {
		return
	}
	if p.pending != nil && p.pending.kind == "location" {
		g.finishPending(p)
	}
	q.State, q.Result, q.Point, q.Received = state, code, point, now.Unix()
	g.recordTrack(p.id, q, now)
	g.event("lrrp", p.id, 0, state)
}
