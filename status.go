// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type statusRecord struct {
	Time       int64 // Unix milliseconds at gateway reception
	Code, Unit byte
	Target     uint32
	ACKQueued  bool
	Queried    bool
	Label      string
}

// Keep every reception. Conventional Status Update has no transaction ID,
// so two presses of the same key cannot reliably be distinguished from retries.
func (g *gateway) receiveStatus(f frame, now time.Time) error {
	if len(f.data) != 5 || f.flags > 1 || f.sid != 0 || f.req != 0 || f.ip != 0 {
		return nil
	}
	target := uint32(f.data[2])<<16 | uint32(be.Uint16(f.data[3:]))
	if target == 0 || target == 0xffffff || target == f.id {
		return nil
	}
	return g.storeStatus(f, target, now)
}

func (g *gateway) storeStatus(f frame, target uint32, now time.Time) error {
	tx, err := g.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec("INSERT INTO radio_statuses(node,radio,owner,received,code,unit,target,ack,queried) VALUES(?,?,?,?,?,?,?,?,?)",
		g.c.Node, f.id, g.calls[f.id], now.UnixMilli(), f.data[0], f.data[1], target, f.flags == 1, f.op == statusQuery)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM radio_statuses WHERE node=? AND radio=? AND
        (owner<>? OR seq < (SELECT seq FROM radio_statuses WHERE node=? AND radio=? AND owner=? ORDER BY seq DESC LIMIT 1 OFFSET 99))`,
		g.c.Node, f.id, g.calls[f.id], g.c.Node, f.id, g.calls[f.id])
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Callers hold the gateway lock. Resolve names at display time, keeping
// the original numeric status intact when the local dictionary changes.
func (g *gateway) statuses(id uint32, limit int) ([]statusRecord, error) {
	rows, err := g.db.Query(`SELECT s.received,s.code,s.unit,s.target,s.ack,s.queried,COALESCE(l.label,'')
        FROM radio_statuses s LEFT JOIN status_labels l ON s.node=l.node AND s.code=l.code
        WHERE s.node=? AND s.radio=? AND s.owner=? ORDER BY s.seq DESC LIMIT ?`, g.c.Node, id, g.calls[id], limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []statusRecord{}
	for rows.Next() {
		var s statusRecord
		if err := rows.Scan(&s.Time, &s.Code, &s.Unit, &s.Target, &s.ACKQueued, &s.Queried, &s.Label); err != nil {
			return nil, err
		}
		result = append(result, s)
	}
	return result, rows.Err()
}

func isStatusPath(path string) bool {
	return path == "status-labels" || strings.HasPrefix(path, "radios/") &&
		(strings.HasSuffix(path, "/statuses") || strings.HasSuffix(path, "/status-query"))
}

func (g *gateway) statusAPI(w http.ResponseWriter, r *http.Request, path string) {
	if strings.HasSuffix(path, "/status-query") {
		g.queryAPI(w, r, strings.TrimSuffix(strings.TrimPrefix(path, "radios/"), "/status-query"))
		return
	}
	if path == "status-labels" && r.Method == "PUT" {
		g.saveStatusLabel(w, r)
		return
	}
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	g.Lock()
	defer g.Unlock()
	if path == "status-labels" {
		rows, err := g.db.Query("SELECT code,label FROM status_labels WHERE node=?", g.c.Node)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		defer rows.Close()
		labels := map[byte]string{}
		for rows.Next() {
			var code byte
			var label string
			if rows.Scan(&code, &label) != nil {
				w.WriteHeader(503)
				return
			}
			labels[code] = label
		}
		if rows.Err() != nil {
			w.WriteHeader(503)
			return
		}
		json.NewEncoder(w).Encode(labels)
		return
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(path, "radios/"), "/statuses")
	n, err := strconv.ParseUint(raw, 10, 24)
	if err != nil || g.calls[uint32(n)] == "" {
		w.WriteHeader(404)
		return
	}
	list, err := g.statuses(uint32(n), 100)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	json.NewEncoder(w).Encode(list)
}

func (g *gateway) saveStatusLabel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code            *byte
		Label, Previous *string
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if !readJSON(r, &in) || in.Code == nil || in.Label == nil || in.Previous == nil ||
		utf8.RuneCountInString(*in.Label) > 14 || strings.IndexFunc(*in.Label, unicode.IsControl) >= 0 {
		w.WriteHeader(400)
		return
	}
	label := strings.TrimSpace(*in.Label)
	g.Lock()
	defer g.Unlock()
	var previous string
	if err := g.db.QueryRow("SELECT COALESCE((SELECT label FROM status_labels WHERE node=? AND code=?),'')", g.c.Node, *in.Code).Scan(&previous); err != nil {
		w.WriteHeader(503)
		return
	}
	if previous != *in.Previous {
		w.WriteHeader(409)
		return
	}
	var err error
	if label == "" {
		_, err = g.db.Exec("DELETE FROM status_labels WHERE node=? AND code=?", g.c.Node, *in.Code)
	} else {
		_, err = g.db.Exec("INSERT OR REPLACE INTO status_labels(node,code,label) VALUES(?,?,?)", g.c.Node, *in.Code, label)
	}
	if err != nil {
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(204)
}
