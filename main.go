// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"bufio"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	_ "modernc.org/sqlite"
)

type config struct {
	Node                                      uint32
	Port, HTTP                                int
	Directory, Database, Token, Welcome, MQTT string
	Radios                                    map[uint32]int
	Echo, Route                               bool
	APRS                                      aprsConfig
}

var callPattern = regexp.MustCompile("^[A-Z0-9]{1,6}$")

func directory(path string, radios map[uint32]int) (map[uint32]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names := map[uint32]string{}
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		parts := strings.FieldsFunc(scan.Text(), func(r rune) bool { return r == ' ' || r == '\t' || r == ',' || r == ';' })
		if len(parts) < 2 {
			continue
		}
		d, e := strconv.ParseUint(parts[0], 10, 24)
		id := uint32(d)
		if _, ok := radios[id]; !ok || e != nil {
			continue
		}
		call := strings.ToUpper(parts[1])
		if !callPattern.MatchString(call) || strings.Trim(call, "0123456789") == "" {
			return nil, fmt.Errorf("invalid callsign for %d", id)
		}
		if prev, ok := names[id]; ok && prev != call {
			return nil, fmt.Errorf("conflicting RadioID records %d", id)
		}
		names[id] = call
	}
	if e := scan.Err(); e != nil {
		return nil, e
	}
	for id, s := range radios {
		if names[id] == "" || id < 3 || id >= 0xffffff || s < 0 || s > 15 {
			return nil, fmt.Errorf("unknown or reserved Radio ID or invalid SSID %d", id)
		}
	}
	return names, nil
}

type message struct {
	ID                   int64
	Source, Destination  uint32
	Text, Status, Origin string
	Created              int64
}
type gateway struct {
	sync.Mutex
	c          config
	db         *sql.DB
	calls      map[uint32]string
	peers      map[uint32]*radio
	connected  bool
	request    uint32
	seq        byte
	host       net.Conn
	telemetry  chan []byte
	aprsOut    chan string
	verified   bool
	subscribed map[uint32]map[string]bool
}

func openGateway(c config) (*gateway, error) {
	if c.Node == 0 || len(c.Radios) == 0 || len(c.Radios) > 32 || c.Database == "" || c.Port <= 0 || c.Port > 65535 || c.HTTP < 0 || c.HTTP > 65535 || c.HTTP != 0 && len(c.Token) < 24 || c.Welcome != "" && !validText(c.Welcome) {
		return nil, errors.New("invalid configuration, check Node, Port, Radios, Database, Welcome and API token")
	}
	names, e := directory(c.Directory, c.Radios)
	if e != nil {
		return nil, e
	}
	db, e := sql.Open("sqlite", c.Database)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	g := &gateway{c: c, db: db, calls: names, peers: map[uint32]*radio{}, telemetry: make(chan []byte, 128), aprsOut: make(chan string, 32), subscribed: map[uint32]map[string]bool{}}
	_, e = db.Exec(`
 PRAGMA busy_timeout=2000;
 PRAGMA journal_mode=WAL;
 CREATE TABLE IF NOT EXISTS messages(id INTEGER PRIMARY KEY, node INTEGER, source INTEGER,destination INTEGER, text TEXT, status TEXT, origin TEXT, created INTEGER);
 CREATE INDEX IF NOT EXISTS pending ON messages(node,destination,status,id);
 CREATE TABLE IF NOT EXISTS positions(node INTEGER,id INTEGER,lat REAL,lon REAL,expired INTEGER,seen INTEGER,PRIMARY KEY(node,id));
 CREATE TABLE IF NOT EXISTS subscriptions(node INTEGER,id INTEGER,target TEXT, PRIMARY KEY(node,id,target));
 CREATE TABLE IF NOT EXISTS seen(node INTEGER,stamp TEXT,created INTEGER, PRIMARY KEY(node,stamp));
 CREATE TABLE IF NOT EXISTS registrations(node INTEGER,id INTEGER,callsign TEXT,ip INTEGER,expires_ms INTEGER,PRIMARY KEY(node,id));
 UPDATE messages SET status='uncertain' WHERE status IN ('sending','air_ack','aprs_pending');
 `)
	if e == nil {
		e = g.loadAPRS()
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	return g, nil
}
func (g *gateway) event(kind string, id uint32, mid int64, state string) {
	log.Printf("%s radio=%d message=%d state=%s", kind, id, mid, state)
	b, _ := json.Marshal(map[string]any{"node": g.c.Node, "event": kind, "radioId": id, "messageId": mid, "status": state, "time": time.Now().Unix()})
	select {
	case g.telemetry <- b:
	default:
	}
}
func (g *gateway) insert(src, dst uint32, s, state, origin string) (int64, error) {
	if !validText(s) || dst != 2 && g.calls[dst] == "" {
		return 0, errors.New("invalid text or destination")
	}
	res, err := g.db.Exec("INSERT INTO messages(node,source,destination,text,status,origin,created) VALUES(?,?,?,?,?,?,?)", g.c.Node, src, dst, s, state, origin, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	id, e := res.LastInsertId()
	if e == nil {
		g.event("message", dst, id, state)
	}
	return id, e
}
func (g *gateway) mark(id int64, radio uint32, state string) {
	if id == 0 {
		return
	}
	if _, err := g.db.Exec("UPDATE messages SET status=? WHERE node=? AND id=?", state, g.c.Node, id); err != nil {
		log.Print("cannot save status")
		return
	}
	g.event("message", radio, id, state)
}
func (g *gateway) reload() {
	var previous os.FileInfo
	for {
		info, e := os.Stat(g.c.Directory)
		if e == nil && (previous == nil || !os.SameFile(info, previous) || info.ModTime() != previous.ModTime() || info.Size() != previous.Size()) {
			calls, err := directory(g.c.Directory, g.c.Radios)
			if err != nil {
				log.Print("directory update rejected, check RadioID file")
			} else {
				g.Lock()
				if !reflect.DeepEqual(g.calls, calls) {
					// Never silently move an APRS identity or an offline queue to another operator.
					for id, c := range calls {
						if g.calls[id] != c {
							g.forget(id)
							if p := g.peers[id]; p != nil {
								g.release(p)
							}
							delete(g.calls, id)
							g.db.Exec("UPDATE messages SET status='held' WHERE node=? AND destination=? AND status='queued'", g.c.Node, id)
							log.Printf("identity change for %d, restart after checking mapping", id)
						}
					}
				}
				previous = info
				g.Unlock()
			}
		}
		time.Sleep(time.Minute)
	}
}
func (g *gateway) api(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if g.c.Token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+g.c.Token)) != 1 {
		w.WriteHeader(401)
		return
	}
	var input struct {
		Destination uint32
		Text        string
	}
	if r.Method == "POST" {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(&input) != nil || !validText(input.Text) {
			w.WriteHeader(400)
			return
		}
	} else if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	g.Lock()
	defer g.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	var result any
	if r.Method == "POST" {
		if path != "messages" {
			w.WriteHeader(404)
			return
		}
		if g.calls[input.Destination] == "" {
			w.WriteHeader(400)
			return
		}
		id, e := g.insert(2, input.Destination, input.Text, "queued", "api")
		if e != nil {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(202)
		result = map[string]any{"id": id, "status": "queued"}
	} else {
		switch {
		case path == "health":
			result = map[string]any{"node": g.c.Node, "host": g.connected, "aprsVerified": g.verified}
		case path == "radios" || strings.HasPrefix(path, "radios/"):
			out := []any{}
			for id, name := range g.calls {
				if path != "radios" && path != fmt.Sprintf("radios/%d", id) {
					continue
				}
				info := map[string]any{"id": id, "callsign": name, "aprs": g.address(id), "registered": false, "subscriptions": g.subscribed[id]}
				if p := g.peers[id]; p != nil {
					info["registered"] = !p.recovering
					info["recovering"] = p.recovering
					info["expires"] = p.expires.Unix()
					info["ars"] = p.ars
					info["tms"] = p.ready
					info["ip"] = fmt.Sprintf("%d.%d.%d.%d", p.ip>>24, byte(p.ip>>16), byte(p.ip>>8), byte(p.ip))
				}
				out = append(out, info)
			}
			if path == "radios" {
				result = out
			} else if len(out) == 1 {
				result = out[0]
			} else {
				w.WriteHeader(404)
				return
			}
		case path == "positions":
			rows, e := g.db.Query("SELECT id,lat,lon,expired,seen FROM positions WHERE node=?", g.c.Node)
			if e != nil {
				w.WriteHeader(500)
				return
			}
			defer rows.Close()
			list := []any{}
			for rows.Next() {
				var id uint32
				var lat, lon float64
				var stale bool
				var t int64
				if rows.Scan(&id, &lat, &lon, &stale, &t) == nil {
					list = append(list, map[string]any{"id": id, "latitude": lat, "longitude": lon, "expired": stale, "time": t})
				}
			}
			result = list
		case path == "messages" || strings.HasPrefix(path, "messages/"):
			id := int64(0)
			if path != "messages" {
				var err error
				id, err = strconv.ParseInt(strings.TrimPrefix(path, "messages/"), 10, 64)
				if err != nil || id < 1 {
					w.WriteHeader(400)
					return
				}
			}
			rows, e := g.db.Query("SELECT id,source,destination,text,status,origin,created FROM messages WHERE node=? AND (?=0 OR id=?) ORDER BY id DESC LIMIT 100", g.c.Node, id, id)
			if e != nil {
				w.WriteHeader(500)
				return
			}
			defer rows.Close()
			list := []message{}
			for rows.Next() {
				var m message
				if rows.Scan(&m.ID, &m.Source, &m.Destination, &m.Text, &m.Status, &m.Origin, &m.Created) != nil {
					w.WriteHeader(500)
					return
				}
				list = append(list, m)
			}
			if !validAPITarget(id, list) {
				w.WriteHeader(404)
				return
			}
			if id != 0 {
				result = list[0]
			} else {
				result = list
			}
		default:
			w.WriteHeader(404)
			return
		}
	}
	json.NewEncoder(w).Encode(result)
}
func validAPITarget(id int64, list []message) bool { return id == 0 || len(list) == 1 }
func (g *gateway) publish() {
	if g.c.MQTT == "" {
		return
	}
	client := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(g.c.MQTT).SetClientID(fmt.Sprintf("p25data-%d", g.c.Node)).SetConnectRetry(true).SetAutoReconnect(true))
	client.Connect()
	for b := range g.telemetry {
		if client.IsConnectionOpen() {
			client.Publish("p25data/events", 0, false, b).WaitTimeout(time.Second)
		}
	}
}
func main() {
	path := flag.String("config", "gateway.json", "configuration file")
	flag.Parse()
	raw, e := os.ReadFile(*path)
	if e != nil {
		log.Fatal(e)
	}
	var c config
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if e = d.Decode(&c); e != nil {
		log.Fatal(e)
	}
	if c.Token == "" {
		c.Token = os.Getenv("P25_API_TOKEN")
	}
	g, e := openGateway(c)
	if e != nil {
		log.Fatal(e)
	}
	defer g.db.Close()
	ln, e := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", c.Port))
	if e != nil {
		log.Fatal(e)
	}
	if c.HTTP != 0 {
		srv := http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", c.HTTP), Handler: http.HandlerFunc(g.api), ReadTimeout: 4 * time.Second, WriteTimeout: 4 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
		go func() { log.Fatal(srv.ListenAndServe()) }()
	}
	go g.publish()
	go g.reload()
	if c.APRS.Enable {
		go g.aprsLoop()
	}
	go g.run()
	log.Printf("ready node=%d authorized=%d", c.Node, len(g.calls))
	for {
		conn, e := ln.Accept()
		if e != nil {
			log.Fatal(e)
		}
		go g.serve(conn)
	}
}
