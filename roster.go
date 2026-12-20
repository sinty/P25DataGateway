// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Keep the slot of a revoked radio until reuse so that other leases don't move.
type slot struct {
	id   uint32
	ssid int // -1 means vacant
}
type roster []slot

func parseSlot(id, ssid string) (slot, error) {
	n, err := strconv.ParseUint(id, 10, 24)
	if err != nil || n < 3 || n == 0xffffff || strconv.FormatUint(n, 10) != id {
		return slot{}, errors.New("invalid or reserved Radio ID")
	}
	s := slot{uint32(n), -1}
	if ssid != "-" {
		v, e := strconv.ParseUint(ssid, 10, 4)
		if e != nil || strconv.FormatUint(v, 10) != ssid {
			return slot{}, errors.New("SSID must be 0..15")
		}
		s.ssid = int(v)
	}
	return s, nil
}

func readRoster(path string, node uint32) (roster, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 513))
	if err != nil {
		return nil, err
	}
	if len(b) == 0 || len(b) > 512 || b[len(b)-1] != '\n' {
		return nil, errors.New("invalid roster size or missing LF")
	}
	var rows roster
	used := map[uint32]bool{}
	for i, line := range strings.Split(string(b[:len(b)-1]), "\n") {
		a, b, _ := strings.Cut(line, " ")
		s, e := parseSlot(a, b)
		if e != nil || used[s.id] || i >= 32 || i == 0 && (s.id != node || s.ssid < 0) {
			return nil, fmt.Errorf("invalid roster line %d (first must be the active node, up to 32 unique IDs)", i+1)
		}
		used[s.id] = true
		rows = append(rows, s)
	}
	return rows, nil
}

func (r roster) active() map[uint32]int {
	m := map[uint32]int{}
	for _, s := range r {
		if s.ssid >= 0 {
			m[s.id] = s.ssid
		}
	}
	return m
}
func (r roster) matches(p *addressPool) bool {
	if len(r) == 0 {
		return true
	}
	if p == nil || len(p.address) != len(r) {
		return false
	}
	for i, s := range r {
		if p.address[s.id] != p.first+uint32(i) {
			return false
		}
	}
	return true
}

func (r roster) change(args []string) (roster, error) {
	usage := errors.New("use list, add ID SSID, ssid ID SSID or remove ID")
	if len(args) == 1 && args[0] == "list" {
		return r, nil
	}
	if len(args) == 2 && args[0] == "remove" {
		args = append(args, "-")
	} else if len(args) != 3 || (args[0] != "add" && args[0] != "ssid") || args[2] == "-" {
		return nil, usage
	}
	s, err := parseSlot(args[1], args[2])
	if err != nil {
		return nil, err
	}
	vacancy := -1
	for i, v := range r {
		if v.id == s.id {
			if args[0] == "add" && v.ssid >= 0 {
				return nil, errors.New("already active, use ssid")
			}
			if args[0] != "add" && v.ssid < 0 {
				return nil, errors.New("inactive ID")
			}
			if i == 0 && s.ssid < 0 {
				return nil, errors.New("cannot remove node")
			}
			r[i] = s
			return r, nil
		}
		if vacancy < 0 && v.ssid < 0 {
			vacancy = i
		}
	}
	if args[0] != "add" {
		return nil, errors.New("ID not found")
	}
	if vacancy >= 0 {
		r[vacancy] = s
		return r, nil
	}
	if len(r) >= 32 {
		return nil, errors.New("all 32 slots occupied")
	}
	return append(r, s), nil
}

// Admin mode prints the checked candidate. The supervisor owns atomic
// replacement and restarts. Never read credentials or open the live database.
func rosterCommand(out io.Writer, path, dir string, node uint32, args []string) error {
	r, err := readRoster(path, node)
	if err != nil {
		return err
	}
	r, err = r.change(args)
	if err != nil {
		return err
	}
	names, err := directory(dir, r.active())
	if err != nil {
		return err
	}
	g := gateway{calls: names, c: config{Radios: r.active()}}
	if err = g.checkAddresses(nil); err != nil {
		return err
	}
	var b strings.Builder
	for i, v := range r {
		if args[0] == "list" {
			if v.ssid >= 0 {
				fmt.Fprintf(&b, "slot=%d id=%d callsign=%s ssid=%d aprs=%s\n", i+1, v.id, names[v.id], v.ssid, g.address(v.id))
			}
		} else if v.ssid < 0 {
			fmt.Fprintf(&b, "%d -\n", v.id)
		} else {
			fmt.Fprintf(&b, "%d %d\n", v.id, v.ssid)
		}
	}
	_, err = io.WriteString(out, b.String())
	return err
}

// Reconcile at startup before serving traffic. Never transfer an offline queue,
// location, lease or APRS subscription across an identity change.
func (g *gateway) reconcile() error {
	tx, err := g.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	node := g.c.Node
	if _, err = tx.Exec("CREATE TABLE IF NOT EXISTS radio_identities(node INTEGER,id INTEGER,address TEXT,PRIMARY KEY(node,id))"); err != nil {
		return err
	}
	rows, err := tx.Query("SELECT id,address FROM radio_identities WHERE node=?", node)
	if err != nil {
		return err
	}
	previous := map[uint32]string{}
	for rows.Next() {
		var id uint32
		var addr string
		if err = rows.Scan(&id, &addr); err != nil {
			rows.Close()
			return err
		}
		previous[id] = addr
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = rows.Err(); err != nil {
		return err
	}
	// First upgrade keeps existing authorized subscriptions and recovery candidates.
	if _, err = tx.Exec("DELETE FROM radio_identities WHERE node=?", node); err != nil {
		return err
	}
	for id := range g.calls {
		if _, err = tx.Exec("INSERT INTO radio_identities VALUES(?,?,?)", node, id, g.address(id)); err != nil {
			return err
		}
		if len(previous) > 0 && previous[id] != g.address(id) {
			for _, table := range []string{"registrations", "subscriptions", "positions"} {
				if _, err = tx.Exec("DELETE FROM "+table+" WHERE node=? AND id=?", node, id); err != nil {
					return err
				}
			}
			if _, err = tx.Exec("UPDATE messages SET status='held' WHERE node=? AND status='queued' AND (source=? OR destination=?)", node, id, id); err != nil {
				return err
			}
		}
	}
	for _, table := range []string{"registrations", "subscriptions", "positions"} {
		if _, err = tx.Exec("DELETE FROM "+table+" WHERE node=? AND id NOT IN (SELECT id FROM radio_identities WHERE node=?)", node, node); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("UPDATE messages SET status='held' WHERE node=? AND status='queued' AND ((source>2 AND source NOT IN (SELECT id FROM radio_identities WHERE node=?)) OR destination NOT IN (SELECT id FROM radio_identities WHERE node=?))", node, node, node); err != nil {
		return err
	}
	return tx.Commit()
}
