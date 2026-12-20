// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"bufio"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

type aprsConfig struct {
	Enable, Transmit bool
	Server           string
	LoginID          uint32
	Groups           []string
}

var destination = regexp.MustCompile("^[A-Z0-9]{1,6}(-([1-9]|1[0-5]))?$")
var groupName = regexp.MustCompile("^[A-Z0-9-]{1,9}$")
var ackRE = regexp.MustCompile("^(ack|rej)([A-Za-z0-9]{1,5})$")
var numberRE = regexp.MustCompile("^[A-Za-z0-9]{1,5}$")

func (g *gateway) address(id uint32) string {
	c := g.calls[id]
	if s := g.c.Radios[id]; s != 0 {
		return fmt.Sprintf("%s-%d", c, s)
	}
	return c
}
func (g *gateway) allowedGroup(s string) bool {
	for _, v := range g.c.APRS.Groups {
		if v == s {
			return true
		}
	}
	return false
}
func (g *gateway) checkAddresses(groups []string) error {
	seen := map[string]bool{}
	for id := range g.calls {
		a := g.address(id)
		if seen[a] {
			return errors.New("assign distinct APRS SSIDs for identical callsigns")
		}
		seen[a] = true
	}
	for _, s := range groups {
		if !groupName.MatchString(s) || seen[s] || s == "SELF" {
			return errors.New("invalid or duplicate APRS group")
		}
		seen[s] = true
	}
	return nil
}
func (g *gateway) loadAPRS() error {
	c := g.c.APRS
	if c.Enable {
		if len(g.calls[c.LoginID]) < 3 || c.Server == "" || len(c.Groups) > 16 {
			return errors.New("invalid APRS configuration")
		}
		if _, _, err := net.SplitHostPort(c.Server); err != nil {
			return errors.New("invalid APRS server address")
		}
	}
	if c.Enable || len(g.slots) > 0 {
		if err := g.checkAddresses(c.Groups); err != nil {
			return err
		}
	}
	if len(g.slots) > 0 {
		if err := g.reconcile(); err != nil {
			return err
		}
	}
	for id := range g.calls {
		g.subscribed[id] = map[string]bool{}
	}
	_, e := g.db.Exec("CREATE TABLE IF NOT EXISTS aprs_ids(node INTEGER,mid INTEGER,src TEXT,dst TEXT,num TEXT,PRIMARY KEY(node,mid))")
	if e != nil {
		return e
	}
	rows, e := g.db.Query("SELECT id,target FROM subscriptions WHERE node=?", g.c.Node)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var id uint32
		var s string
		if e = rows.Scan(&id, &s); e != nil {
			return e
		}
		if _, ok := g.calls[id]; ok && (s == "SELF" || g.allowedGroup(s)) {
			g.subscribed[id][s] = true
		}
	}
	return rows.Err()
}
func (g *gateway) aprsState(id uint32) string {
	if !g.c.APRS.Enable {
		return "DISABLED"
	}
	if !g.subscribed[id]["SELF"] {
		return "OFF"
	}
	return g.address(id)
}
func (g *gateway) aprsMode() string {
	switch {
	case !g.c.APRS.Enable:
		return "DISABLED"
	case !g.aprsOnline:
		return "OFFLINE"
	case g.canTransmitAPRS():
		return "RX/TX"
	default:
		return "RX ONLY"
	}
}

func (g *gateway) aprsStatus(id uint32) string {
	personal := "OFF"
	if g.subscribed[id]["SELF"] {
		personal = "ON"
	}
	return fmt.Sprintf("APRS %s %s PERSONAL %s", g.address(id), g.aprsMode(), personal)
}
func aprsText(s string) bool {
	if len(s) < 1 || len(s) > 67 || strings.ContainsAny(s, "|~{") {
		return false
	}
	for _, r := range s {
		if r < 32 || r > 126 {
			return false
		}
	}
	return true
}
func aprsLine(src, dst, s string) string {
	return fmt.Sprintf("%s>APRS,TCPIP*::%-9s:%s\r\n", src, dst, s)
}
func (g *gateway) setSub(id uint32, target string, on bool) string {
	var e error
	if on {
		_, e = g.db.Exec("INSERT OR IGNORE INTO subscriptions VALUES(?,?,?)", g.c.Node, id, target)
	} else {
		_, e = g.db.Exec("DELETE FROM subscriptions WHERE node=? AND id=? AND target=?", g.c.Node, id, target)
	}
	if e != nil {
		return "DB ERROR"
	}
	if on {
		g.subscribed[id][target] = true
		return target + " ON"
	}
	delete(g.subscribed[id], target)
	return target + " OFF"
}
func (g *gateway) aprsCommand(id uint32, s string, fields []string) string {
	if !g.c.APRS.Enable {
		return "APRS DISABLED"
	}
	op := strings.ToUpper(fields[0])
	if op == "APRS" && (len(fields) == 1 || len(fields) == 2 && strings.EqualFold(fields[1], "STATUS")) {
		return g.aprsStatus(id)
	}
	if op == "LIST" {
		var groups []string
		for k := range g.subscribed[id] {
			groups = append(groups, k)
		}
		sort.Strings(groups)
		if len(groups) == 0 {
			return g.address(id) + " NO SUBSCRIPTIONS"
		}
		return g.address(id) + " SUB " + strings.Join(groups, " ")
	}
	if len(fields) < 2 {
		return "APRS ON|OFF or APRS CALL TEXT"
	}
	dst := strings.ToUpper(fields[1])
	if op == "SUB" || op == "UNSUB" {
		if len(fields) != 2 || !g.allowedGroup(dst) {
			return "GROUP NOT ALLOWED"
		}
		return g.setSub(id, dst, op == "SUB")
	}
	if len(fields) == 2 && (dst == "ON" || dst == "OFF") {
		if g.setSub(id, "SELF", dst == "ON") == "DB ERROR" {
			return "DB ERROR"
		}
		return g.aprsStatus(id)
	}
	if len(fields) < 3 || !destination.MatchString(dst) || dst == g.address(id) {
		return "INVALID DESTINATION"
	}
	if !g.canTransmitAPRS() {
		return "APRS TX DISABLED OR OFFLINE"
	}
	if !g.subscribed[id]["SELF"] {
		return "SEND APRS ON FIRST"
	}
	body := strings.TrimSpace(strings.TrimSpace(s[len(fields[0]):])[len(fields[1]):])
	if !aprsText(body) || ackRE.MatchString(body) {
		return "APRS REQUIRES 1-67 PRINTABLE ASCII CHARACTERS EXCEPT | ~ AND {"
	}
	var count int
	if g.db.QueryRow("SELECT count(*) FROM messages WHERE node=? AND source=? AND origin='aprs-out' AND created>?", g.c.Node, id, time.Now().Unix()-60).Scan(&count) != nil || count >= 4 {
		return "APRS RATE LIMIT"
	}
	mid, e := g.insert(id, 2, body, "aprs_pending", "aprs-out")
	if e != nil {
		return "DB ERROR"
	}
	num := fmt.Sprintf("%05d", mid%100000)
	src := g.address(id)
	if _, e = g.db.Exec("INSERT INTO aprs_ids VALUES(?,?,?,?,?)", g.c.Node, mid, src, dst, num); e != nil {
		g.mark(mid, id, "failed")
		return "DB ERROR"
	}
	select {
	case g.aprsOut <- aprsLine(src, dst, body+"{"+num):
		return "APRS QUEUED " + num
	default:
		g.mark(mid, id, "failed")
		return "APRS BUSY"
	}
}
func (g *gateway) inbound(line string) {
	header, b, ok := strings.Cut(strings.TrimRight(line, "\r\n"), ":")
	if !ok || len(b) < 12 || b[0] != ':' || b[10] != ':' {
		return
	}
	src, _, ok := strings.Cut(header, ">")
	if !ok || !destination.MatchString(src) {
		return
	}
	dst := strings.TrimSpace(b[1:10])
	text, num, numbered := strings.Cut(b[11:], "{")
	if !aprsText(text) || numbered && !numberRE.MatchString(num) {
		return
	}
	for id := range g.calls {
		own := g.address(id)
		if src == own {
			continue
		}
		direct := dst == own
		if direct {
			if a := ackRE.FindStringSubmatch(text); a != nil {
				var mid int64
				e := g.db.QueryRow("SELECT a.mid FROM aprs_ids a JOIN messages m ON m.id=a.mid AND m.node=a.node WHERE a.node=? AND a.src=? AND a.dst=? AND a.num=? AND m.status='aprs_pending' ORDER BY a.mid DESC LIMIT 1", g.c.Node, dst, src, a[2]).Scan(&mid)
				if e == nil {
					g.mark(mid, id, "aprs_"+a[1])
					// A fast final reply can arrive before the first RF slot.
					// Only retire the unsent progress notice after saving the
					// final receipt. Leave pending transmissions untouched.
					if _, err := g.insert(2, id, "APRS "+src+" "+text, "queued", "aprs-status"); err == nil {
						_, err = g.db.Exec(`UPDATE messages SET status='superseded'
 WHERE node=? AND source=2 AND destination=? AND origin='service'
 AND id>? AND status='queued' AND text=?`, g.c.Node, id, mid, "APRS QUEUED "+a[2])
						if err != nil {
							log.Print("cannot retire APRS progress notice")
						}
					}
				}
				continue
			}
			if !g.subscribed[id]["SELF"] {
				continue
			}
		} else if !g.allowedGroup(dst) || !g.subscribed[id][dst] {
			continue
		}
		key := fmt.Sprintf("is/%d/%s/%s/%s/%s", id, src, dst, num, text)
		var one int
		err := g.db.QueryRow("SELECT 1 FROM seen WHERE node=? AND stamp=? AND created>?", g.c.Node, key, time.Now().Unix()-1800).Scan(&one)
		if err != nil && err != sql.ErrNoRows {
			continue
		}
		if err == sql.ErrNoRows {
			// Bound the radio backlog per subscriber on the public feed.
			var pending int
			if g.db.QueryRow("SELECT count(*) FROM messages WHERE node=? AND destination=? AND origin='aprs-in' AND status IN ('queued','sending','air_ack')", g.c.Node, id).Scan(&pending) != nil || pending >= 10 {
				continue
			}
			label := "FROM " + src + " APRS"
			if !direct {
				label += " " + dst
			}
			if _, e := g.insert(2, id, label+" "+text, "queued", "aprs-in"); e != nil {
				continue
			}
			g.db.Exec("INSERT OR REPLACE INTO seen VALUES(?,?,?)", g.c.Node, key, time.Now().Unix())
		}
		if direct && numbered && g.canTransmitAPRS() {
			select {
			case g.aprsOut <- aprsLine(own, src, "ack"+num):
			default:
			}
		}
	}
}
func (g *gateway) aprsLoop() {
	for {
		g.aprsSession()
		time.Sleep(30 * time.Second)
	}
}
func (g *gateway) aprsSession() {
	a := g.c.APRS
	pass := "-1"
	if a.Transmit {
		pass = os.Getenv("APRS_IS_PASSCODE")
		if pass == "" || pass == "-1" || strings.ContainsAny(pass, " \t\r\n") {
			log.Print("APRS-IS missing or invalid TX credential")
			return
		}
	}
	g.Lock()
	login := g.address(a.LoginID)
	call := g.calls[a.LoginID]
	if call == "" {
		g.Unlock()
		return
	}
	groups := append([]string{}, a.Groups...)
	for id := range g.calls {
		groups = append(groups, g.address(id))
	}
	g.Unlock()
	// The Pi-Star launcher binds the supplied credential to its original
	// callsign and endpoint. Never send it to a different configured host.
	if a.Transmit && !aprsCredentialMatches(call, a.Server) {
		log.Print("APRS-IS credential does not match callsign or server")
		return
	}
	sort.Strings(groups)
	c, e := net.DialTimeout("tcp", a.Server, 8*time.Second)
	if e != nil {
		log.Print("APRS-IS connection failed")
		return
	}
	defer c.Close()
	s := bufio.NewScanner(c)
	s.Buffer(make([]byte, 1024), 1024)
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if !s.Scan() || !strings.HasPrefix(s.Text(), "#") {
		return
	}
	c.SetWriteDeadline(time.Now().Add(4 * time.Second))
	if _, e = fmt.Fprintf(c, "user %s pass %s vers P25DataGateway 0.1 filter g/%s\r\n", login, pass, strings.Join(groups, "/")); e != nil {
		return
	}
	// Only a response for this exact login enables the receive path.
	// A read-only session is online even though it is unverified.
	c.SetReadDeadline(time.Now().Add(12 * time.Second))
	verified, accepted := false, false
	for s.Scan() {
		line := s.Text()
		if !strings.HasPrefix(line, "# logresp ") {
			continue
		}
		verified, accepted = parseLoginResponse(line, login)
		break
	}
	if !accepted {
		log.Print("APRS-IS login not acknowledged")
		return
	}
	g.Lock()
	if g.calls[a.LoginID] != call {
		g.Unlock()
		return
	}
	g.aprsOnline = true
	g.verified = a.Transmit && verified
	log.Printf("APRS-IS connected mode=%s", g.aprsMode())
	g.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c.SetReadDeadline(time.Now().Add(120 * time.Second))
			if !s.Scan() {
				return
			}
			l := s.Text()
			if strings.HasPrefix(l, "# logresp ") {
				return
			}
			if strings.HasPrefix(l, "#") {
				continue
			}
			g.Lock()
			if g.calls[a.LoginID] != call {
				g.Unlock()
				return
			}
			g.inbound(l)
			g.Unlock()
		}
	}()
	defer func() {
		c.Close()
		<-done
		g.Lock()
		g.aprsOnline = false
		g.verified = false
		for len(g.aprsOut) > 0 {
			<-g.aprsOut
		}
		g.Unlock()
	}()
	for {
		select {
		case <-done:
			return
		case line := <-g.aprsOut:
			g.Lock()
			allowed := g.canTransmitAPRS() && g.calls[a.LoginID] == call
			g.Unlock()
			if !allowed {
				return
			}
			c.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, e = c.Write([]byte(line)); e != nil {
				return
			}
		}
	}
}

func aprsCredentialMatches(call, server string) bool {
	boundCall := os.Getenv("P25_APRS_CALL")
	boundServer := os.Getenv("P25_APRS_SERVER")
	return boundCall == "" && boundServer == "" || boundCall == call && boundServer == server
}

func parseLoginResponse(line, login string) (verified, accepted bool) {
	f := strings.Fields(line)
	if len(f) < 4 || f[0] != "#" || f[1] != "logresp" || !strings.EqualFold(f[2], login) {
		return false, false
	}
	switch strings.TrimSuffix(f[3], ",") {
	case "verified":
		return true, true
	case "unverified":
		return false, true
	default:
		return false, false
	}
}
