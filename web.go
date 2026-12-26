// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/index.html web/app.css web/app.js web/locales.js web/map.js
var assets embed.FS

func randomKey() (string, error) {
	var b [24]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}
func webIP(s string) net.IP {
	ip := net.ParseIP(s).To4()
	if ip == nil || (!ip.IsPrivate() && !ip.IsLoopback()) {
		return nil
	}
	return ip
}
func writePrivate(path string, b []byte) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(b)
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	return e
}
func initWeb(host string) error {
	ip := webIP(host)
	if ip == nil {
		return errors.New("use a private or loopback IPv4 address")
	}
	access, e := randomKey()
	if e != nil {
		return e
	}
	if !ip.IsLoopback() {
		key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if e != nil {
			return e
		}
		serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
		if e != nil {
			return e
		}
		now := time.Now()
		c := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "P25DataGateway"}, IPAddresses: []net.IP{ip}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, e := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
		if e != nil {
			return e
		}
		encoded, e := x509.MarshalPKCS8PrivateKey(key)
		if e != nil {
			return e
		}
		if e = writePrivate("web-tls.key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded})); e != nil {
			return e
		}
		if e = writePrivate("web-tls.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})); e != nil {
			return e
		}
		fmt.Printf("Certificate SHA-256 %X\n", sha256.Sum256(der))
	}
	if e = writePrivate("web-access", []byte(access+"\n")); e != nil {
		return e
	}
	fmt.Println("Admin key created in web-access")
	return nil
}

type webSession struct{ created, seen time.Time }
type attempts struct {
	from time.Time
	n    int
}
type webPanel struct {
	g        *gateway
	key      string
	mu       sync.Mutex
	sessions map[string]webSession
	failures map[string]attempts
}

func (g *gateway) startWeb() error {
	addr := g.c.WebListen
	host, port, e := net.SplitHostPort(addr)
	n, err := strconv.Atoi(port)
	ip := webIP(host)
	if e != nil || ip == nil || err != nil || n < 1024 || n > 65535 || n == g.c.Port || n == g.c.HTTP {
		return errors.New("invalid or conflicting WebListen")
	}
	if addr != net.JoinHostPort(ip.String(), strconv.Itoa(n)) {
		return errors.New("use a literal IPv4 address and decimal port")
	}
	b, e := os.ReadFile("web-access")
	if e != nil {
		return e
	}
	key := strings.TrimSpace(string(b))
	if len(key) < 32 || key == g.c.Token {
		return errors.New("use a dedicated admin key")
	}
	panel := &webPanel{g: g, key: key, sessions: map[string]webSession{}, failures: map[string]attempts{}}
	srv := &http.Server{Addr: addr, Handler: panel, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 12 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 8192}
	if !ip.IsLoopback() {
		pair, e := tls.LoadX509KeyPair("web-tls.crt", "web-tls.key")
		if e != nil {
			return e
		}
		cert, e := x509.ParseCertificate(pair.Certificate[0])
		if e != nil || cert.VerifyHostname(host) != nil || time.Now().After(cert.NotAfter) {
			return errors.New("invalid web certificate for WebListen")
		}
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
	}
	// Network interfaces can appear later than OpenRC on a cold boot.
	go func() {
		for {
			ln, err := net.Listen("tcp4", addr)
			if err != nil {
				log.Printf("web unavailable, retrying in 30s: %v", err)
				time.Sleep(30 * time.Second)
				continue
			}
			log.Printf("web panel ready %s", addr)
			if srv.TLSConfig != nil {
				err = srv.ServeTLS(ln, "", "")
			} else {
				err = srv.Serve(ln)
			}
			log.Printf("web stopped: %v", err)
			return
		}
	}()
	return nil
}

func (p *webPanel) login(w http.ResponseWriter, r *http.Request, remote string) {
	var data struct{ Key string }
	if !readJSON(r, &data) {
		w.WriteHeader(400)
		return
	}
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, a := range p.failures {
		if now.Sub(a.from) >= time.Minute {
			delete(p.failures, k)
		}
	}
	a := p.failures[remote]
	if a.n >= 6 || len(p.failures) >= 1024 {
		w.WriteHeader(429)
		return
	}
	if subtle.ConstantTimeCompare([]byte(data.Key), []byte(p.key)) != 1 {
		if a.n == 0 {
			a.from = now
		}
		a.n++
		p.failures[remote] = a
		w.WriteHeader(401)
		return
	}
	delete(p.failures, remote)
	for k, s := range p.sessions {
		if !s.valid(now) {
			delete(p.sessions, k)
		}
	}
	if len(p.sessions) >= 32 {
		w.WriteHeader(429)
		return
	}
	token, e := randomKey()
	if e != nil {
		w.WriteHeader(503)
		return
	}
	p.sessions[token] = webSession{now, now}
	json.NewEncoder(w).Encode(map[string]string{"session": token})
}
func (s webSession) valid(now time.Time) bool {
	return now.Sub(s.created) < 12*time.Hour && now.Sub(s.seen) < 30*time.Minute
}
func (p *webPanel) authorized(r *http.Request, logout bool) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sessions[token]
	now := time.Now()
	if !ok || !s.valid(now) {
		delete(p.sessions, token)
		return false
	}
	if logout {
		delete(p.sessions, token)
	} else {
		s.seen = now
		p.sessions[token] = s
	}
	return true
}

// Buffer responses before writing to a potentially slow browser. Never hold
// the radio lock while waiting for a client to read the response.
type panelResponse struct {
	bytes.Buffer
	status  int
	headers http.Header
}

func (b *panelResponse) Header() http.Header { return b.headers }
func (b *panelResponse) WriteHeader(n int)   { b.status = n }
func (p *webPanel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self' data: https://tile.openstreetmap.org; object-src 'none'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	remote, _, _ := net.SplitHostPort(r.RemoteAddr)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if webIP(remote) == nil || r.Host != p.g.c.WebListen || (r.TLS == nil && !net.ParseIP(remote).IsLoopback()) {
		w.WriteHeader(403)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && o != scheme+"://"+r.Host {
		w.WriteHeader(403)
		return
	}
	path := r.URL.Path
	if r.Method == "GET" {
		switch path {
		case "/", "/app.css", "/app.js", "/locales.js", "/map.js":
			mime := map[string]string{"/": "text/html", "/app.css": "text/css", "/app.js": "text/javascript", "/locales.js": "text/javascript", "/map.js": "text/javascript"}[path]
			if path == "/" {
				path = "/index.html"
			}
			b, _ := assets.ReadFile("web" + path)
			h.Set("Content-Type", mime+"; charset=utf-8")
			w.Write(b)
			return
		}
	}
	if !strings.HasPrefix(path, "/panel/") {
		w.WriteHeader(404)
		return
	}
	h.Set("Content-Type", "application/json")
	if r.Header.Get("X-P25-Panel") != "1" {
		w.WriteHeader(403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if path == "/panel/login" && r.Method == "POST" {
		p.login(w, r, remote)
		return
	}
	logout := path == "/panel/logout" && r.Method == "POST"
	if !p.authorized(r, logout) {
		w.WriteHeader(401)
		return
	}
	if logout {
		w.WriteHeader(204)
		return
	}
	b := &panelResponse{status: 200, headers: make(http.Header)}
	p.route(b, r, strings.TrimPrefix(path, "/panel/"))
	w.WriteHeader(b.status)
	if b.Len() > 0 {
		w.Write(b.Bytes())
	}
}

func (p *webPanel) route(w http.ResponseWriter, r *http.Request, path string) {
	g := p.g
	switch {
	case path == "overview" && r.Method == "GET":
		g.overview(w)
	case path == "tracks" && r.Method == "GET":
		g.panelTracks(w)
	case isStatusPath(path):
		g.statusAPI(w, r, path)
	case path == "settings" && r.Method == "PUT":
		g.saveSettings(w, r)
	case path == "messages" && r.Method == "GET":
		g.panelMail(w, r)
	case strings.HasPrefix(path, "messages/") && r.Method == "DELETE":
		g.cancelMail(w, path)
	case path == "messages" && r.Method == "POST",
		strings.HasPrefix(path, "radios/") && strings.HasSuffix(path, "/location-schedule") && (r.Method == "GET" || r.Method == "PUT"),
		strings.HasPrefix(path, "radios/") && strings.HasSuffix(path, "/location") && (r.Method == "GET" || r.Method == "POST"),
		strings.HasPrefix(path, "radios/") && strings.Contains(path, "/subscriptions/") && (r.Method == "PUT" || r.Method == "DELETE"):
		r.URL.Path = "/api/v1/" + path
		g.authorizedAPI(w, r)
	default:
		w.WriteHeader(404)
	}
}
