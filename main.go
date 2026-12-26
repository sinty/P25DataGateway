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
	RadiosFile                                string
	WebListen                                 string
	LRRP                                      map[uint32]string
	Terminal                                  map[uint32]string
	TerminalEcho                              bool
	TerminalAck                               bool
	TerminalFile, TerminalSHA256              string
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
	c                config
	db               *sql.DB
	calls            map[uint32]string
	slots            roster
	peers            map[uint32]*radio
	pool             *addressPool
	connected        bool
	skipFirstRestore bool
	queryTarget      uint32
	query            statusQueryState
	polls            map[uint32]locationPoll
	tracks           map[uint32]*radioTrack
	request          uint32
	seq              byte
	host             net.Conn
	telemetry        chan []byte
	aprsOut          chan string
	aprsOnline       bool
	verified         bool
	subscribed       map[uint32]map[string]bool
	panel            panelState
}

func openGateway(c config) (*gateway, error) {
	var slots roster
	if c.RadiosFile != "" {
		if c.Radios != nil {
			return nil, errors.New("choose Radios or RadiosFile")
		}
		var err error
		slots, err = readRoster(c.RadiosFile, c.Node)
		if err != nil {
			return nil, err
		}
		c.Radios = slots.active()
	}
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
	g.slots = slots
	_, e = db.Exec(`
 PRAGMA busy_timeout=2000;
 PRAGMA journal_mode=WAL;
 CREATE TABLE IF NOT EXISTS messages(id INTEGER PRIMARY KEY, node INTEGER, source INTEGER,destination INTEGER, text TEXT, status TEXT, origin TEXT, created INTEGER);
 CREATE INDEX IF NOT EXISTS pending ON messages(node,destination,status,id);
 CREATE TABLE IF NOT EXISTS positions(node INTEGER,id INTEGER,lat REAL,lon REAL,expired INTEGER,seen INTEGER,PRIMARY KEY(node,id));
 CREATE TABLE IF NOT EXISTS subscriptions(node INTEGER,id INTEGER,target TEXT, PRIMARY KEY(node,id,target));
 CREATE TABLE IF NOT EXISTS location_polls(node INTEGER,radio INTEGER,owner TEXT NOT NULL,minutes INTEGER NOT NULL,next_ms INTEGER NOT NULL,PRIMARY KEY(node,radio));
 CREATE TABLE IF NOT EXISTS seen(node INTEGER,stamp TEXT,created INTEGER, PRIMARY KEY(node,stamp));
 CREATE TABLE IF NOT EXISTS status_labels(node INTEGER, code INTEGER, label TEXT NOT NULL, PRIMARY KEY(node,code));
 CREATE TABLE IF NOT EXISTS radio_statuses(seq INTEGER PRIMARY KEY, node INTEGER NOT NULL, radio INTEGER NOT NULL,
   owner TEXT NOT NULL, received INTEGER NOT NULL, code INTEGER NOT NULL, unit INTEGER NOT NULL,
   target INTEGER NOT NULL, ack INTEGER NOT NULL, queried INTEGER NOT NULL DEFAULT 0);
 CREATE INDEX IF NOT EXISTS station_history ON radio_statuses(node,radio,owner,seq);
 CREATE TABLE IF NOT EXISTS registrations(node INTEGER,id INTEGER,callsign TEXT,ip INTEGER,expires_ms INTEGER,alias INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(node,id));
 UPDATE messages SET status='uncertain' WHERE status IN ('sending','air_ack','aprs_pending');
 `)
	if e == nil {
		var columns int
		e = db.QueryRow("SELECT count(*) FROM pragma_table_info('registrations') WHERE name='alias'").Scan(&columns)
		if e == nil && columns == 0 {
			_, e = db.Exec("ALTER TABLE registrations ADD COLUMN alias INTEGER NOT NULL DEFAULT 0")
		}
	}
	if e == nil {
		var columns int
		e = db.QueryRow("SELECT count(*) FROM pragma_table_info('radio_statuses') WHERE name='queried'").Scan(&columns)
		if e == nil && columns == 0 {
			_, e = db.Exec("ALTER TABLE radio_statuses ADD COLUMN queried INTEGER NOT NULL DEFAULT 0")
		}
	}
	if e == nil {
		var columns int
		e = db.QueryRow("SELECT count(*) FROM pragma_table_info('messages') WHERE name='retry_seq'").Scan(&columns)
		if e == nil && columns == 0 {
			_, e = db.Exec("ALTER TABLE messages ADD COLUMN retry_seq INTEGER")
		}
	}
	if e == nil {
		e = g.loadAPRS()
	}
	if e == nil {
		e = g.initPanel()
	}
	if e == nil {
		e = g.loadLocationPolls()
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	return g, nil
}
func (g *gateway) event(kind string, id uint32, mid int64, state string) {
	g.record(kind, id, mid, state)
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
							delete(g.tracks, id)
							if err := g.savePoll(id, locationPoll{}); err != nil {
								log.Printf("cannot clear location schedule for %d", id)
							}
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
	g.authorizedAPI(w, r)
}
func (g *gateway) authorizedAPI(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	if isStatusPath(path) {
		g.statusAPI(w, r, path)
		return
	}
	if strings.HasSuffix(path, "/location-schedule") {
		g.locationScheduleAPI(w, r, path)
		return
	}
	if strings.HasSuffix(path, "/location") {
		g.locationAPI(w, r, path)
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
	} else if r.Method != "GET" && r.Method != "PUT" && r.Method != "DELETE" {
		w.WriteHeader(405)
		return
	}
	g.Lock()
	defer g.Unlock()
	var result any
	if r.Method == "PUT" || r.Method == "DELETE" {
		parts := strings.Split(path, "/")
		if len(parts) != 4 || parts[0] != "radios" || parts[2] != "subscriptions" {
			w.WriteHeader(404)
			return
		}
		n, err := strconv.ParseUint(parts[1], 10, 24)
		id, target := uint32(n), parts[3]
		if err != nil || g.calls[id] == "" || target != "SELF" && !g.allowedGroup(target) {
			w.WriteHeader(404)
			return
		}
		if !g.c.APRS.Enable {
			w.WriteHeader(409)
			return
		}
		if g.setSub(id, target, r.Method == "PUT") == "DB ERROR" {
			w.WriteHeader(503)
			return
		}
		result = map[string]any{"id": id, "aprs": g.address(id), "subscriptions": g.subscribed[id]}
	} else if r.Method == "POST" {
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
			health := map[string]any{"node": g.c.Node, "host": g.connected, "authorized": len(g.calls), "aprsVerified": g.verified,
				"aprsOnline": g.aprsOnline, "aprsMode": g.aprsMode()}
			if g.pool != nil {
				health["ipPool"] = map[string]any{"first": ipv4(g.pool.first), "last": ipv4(g.pool.last), "motorola": g.pool.motorola, "reserved": len(g.pool.address)}
			}
			result = health
		case path == "radios" || strings.HasPrefix(path, "radios/"):
			out := []any{}
			for id, name := range g.calls {
				if path != "radios" && path != fmt.Sprintf("radios/%d", id) {
					continue
				}
				info := map[string]any{"id": id, "callsign": name, "aprs": g.address(id), "registered": false, "subscriptions": g.subscribed[id]}
				info["ssid"] = g.c.Radios[id]
				if g.pool != nil && g.pool.address[id] != 0 {
					info["reservedIP"] = ipv4(g.pool.address[id])
				}
				if p := g.peers[id]; p != nil {
					info["registered"] = !p.recovering
					info["recovering"] = p.recovering
					info["expires"] = p.expires.Unix()
					info["ars"] = p.ars
					info["tms"] = p.ready
					if g.terminalAllowed(p) {
						info["terminalReceived"] = p.terminalReceived
						if g.c.TerminalEcho || g.c.TerminalAck {
							info["terminalEcho"] = p.terminalEcho
							info["terminalRxMS"] = p.terminalRxMS
							info["terminalTxMS"] = p.terminalTxMS
							info["terminalClockMS"] = time.Now().UnixMilli()
							if g.c.TerminalAck {
								info["terminalBehindLocation"] = p.terminalBehindLocation
								info["terminalDuringLocationTX"] = p.terminalDuringLocationTX
								info["terminalExpired"] = p.terminalExpired
								info["terminalSuperseded"] = p.terminalSuperseded
							}
						}
					}
					info["ip"] = ipv4(p.ip)
					info["rfIP"] = ipv4(p.ip)
					if p.alias {
						info["rfIP"] = ipv4(motorolaIP(id))
					}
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
	webInit := flag.String("init-web", "", "create web credentials and a local HTTPS certificate for this IP, then exit")
	file := flag.String("radios-file", "", "validate a roster and print list or updated candidate")
	dir := flag.String("directory", "", "RadioID directory for roster mode")
	node := flag.Uint("node", 0, "primary ID for roster mode")
	flag.Parse()
	if *webInit != "" {
		if err := initWeb(*webInit); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *file != "" {
		if *node >= 0xffffff {
			log.Fatal("invalid node ID")
		}
		if err := rosterCommand(os.Stdout, *file, *dir, uint32(*node), flag.Args()); err != nil {
			log.Fatal(err)
		}
		return
	}
	if flag.NArg() != 0 || *dir != "" || *node != 0 {
		log.Fatal("unexpected arguments, check -radios-file")
	}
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
	// Do not consume the host's only RESTORE window while the RTC is
	// behind the recorded registration. The host reconnects on its own.
	g.waitForClock(time.Now, time.Sleep)
	ln, e := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", c.Port))
	if e != nil {
		log.Fatal(e)
	}
	if c.HTTP != 0 {
		srv := http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", c.HTTP), Handler: http.HandlerFunc(g.api), ReadTimeout: 4 * time.Second, WriteTimeout: 4 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
		go func() { log.Fatal(srv.ListenAndServe()) }()
	}
	if c.WebListen != "" {
		if err := g.startWeb(); err != nil {
			log.Printf("web panel disabled: %v", err)
		}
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
