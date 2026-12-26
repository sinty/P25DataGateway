// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func panelFixture(t *testing.T) *webPanel {
	g := fixture(t)
	g.c.WebListen = "127.0.0.1:18443"
	return &webPanel{g: g, key: strings.Repeat("Z", 32), sessions: map[string]webSession{}, failures: map[string]attempts{}}
}
func requestUI(t *testing.T, p *webPanel, token, method, path, body string, want int) string {
	t.Helper()
	r := httptest.NewRequest(method, "http://"+p.g.c.WebListen+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:32011"
	r.Header.Set("X-P25-Panel", "1")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s got %d expected %d", method, path, w.Code, want)
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("missing response policy")
	}
	return w.Body.String()
}
func loginUI(t *testing.T, p *webPanel) string {
	t.Helper()
	raw := requestUI(t, p, "", "POST", "/panel/login", `{"Key":"`+p.key+`"}`, 200)
	var v map[string]string
	if json.Unmarshal([]byte(raw), &v) != nil || len(v["session"]) < 32 || v["session"] == p.key {
		t.Fatal("invalid session")
	}
	return v["session"]
}
func TestWebAuthentication(t *testing.T) {
	p := panelFixture(t)
	for _, path := range []string{"/", "/app.css", "/locales.js", "/map.js", "/app.js"} {
		if b := requestUI(t, p, "", "GET", path, "", 200); b == "" || strings.Contains(b, p.key) || strings.Contains(b, p.g.c.Token) {
			t.Fatal("invalid assets")
		}
	}
	requestUI(t, p, "", "GET", "/panel/overview", "", 401)
	requestUI(t, p, p.g.c.Token, "GET", "/panel/overview", "", 401)
	requestUI(t, p, "", "GET", "/api/v1/messages", "", 404)
	for _, origin := range []string{"http://example.test", "null"} {
		r := httptest.NewRequest("POST", "http://"+p.g.c.WebListen+"/panel/login", nil)
		r.RemoteAddr = "127.0.0.1:1"
		r.Header.Set("Origin", origin)
		r.Header.Set("X-P25-Panel", "1")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("cross origin request")
		}
	}
	token := loginUI(t, p)
	requestUI(t, p, token, "POST", "/panel/logout", "", 204)
	requestUI(t, p, token, "GET", "/panel/overview", "", 401)
	token = loginUI(t, p)
	p.sessions[token] = webSession{created: time.Now(), seen: time.Now().Add(-time.Hour)}
	requestUI(t, p, token, "GET", "/panel/messages", "", 401)
	for i := 0; i < 6; i++ {
		requestUI(t, p, "", "POST", "/panel/login", `{"key":"bad"}`, 401)
	}
	requestUI(t, p, "", "POST", "/panel/login", `{"key":"bad"}`, 429)
	for _, v := range []string{"0.0.0.0", "8.8.8.8", "::", "hostname"} {
		if webIP(v) != nil {
			t.Fatal("invalid listen address")
		}
	}
}
func TestWebControl(t *testing.T) {
	p := panelFixture(t)
	g := p.g
	token := loginUI(t, p)
	req := func(method, path, body string, want int) string {
		return requestUI(t, p, token, method, "/panel/"+path, body, want)
	}
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	g.handle(frame{op: up, id: 1000001, sid: 57, flags: 3, req: 100000, ip: 0x0a19000a})
	req("POST", "messages", `{"destination":1000001,"text":"private text"}`, 202)
	req("POST", "messages", `{"destination":9999,"text":"unknown"}`, 400)
	req("POST", "radios/1000001/location", "", 404)
	req("PUT", "radios/1000001/subscriptions/SELF", "", 200)
	if !g.subscribed[1000001]["SELF"] {
		t.Fatal("subscription")
	}
	req("DELETE", "radios/1000001/subscriptions/SELF", "", 200)
	for i := 0; i < 103; i++ {
		if _, e := g.insert(2, 1000002, "offline", "queued", "api"); e != nil {
			t.Fatal(e)
		}
	}
	summary := req("GET", "overview", "", 200)
	if !strings.Contains(summary, `"queued":104`) || !strings.Contains(summary, `"active":0`) || strings.Contains(summary, "private text") || strings.Contains(summary, g.c.Token) {
		t.Fatal("bad summary")
	}
	if !strings.Contains(req("GET", "messages?view=queue&before=3", "", 200), "private text") {
		t.Fatal("mail pagination")
	}
	req("DELETE", "messages/1", "", 204)
	req("DELETE", "messages/1", "", 409)
	g.mark(2, 1000002, "sending")
	req("DELETE", "messages/2", "", 409)
	if count(g, "status='cancelled'") != 1 {
		t.Fatal("wrong cancellation")
	}
	req("PUT", "settings", `{"Revision":0,"Settings":{"QueueHours":0}}`, 400)
	req("PUT", "settings", `{"Revision":0,"Settings":{"QueueHours":2,"Token":"oops"}}`, 400)
	if _, err := g.db.Exec("UPDATE messages SET created=? WHERE id=3", time.Now().Unix()-7201); err != nil {
		t.Fatal(err)
	}
	g.verified = true
	g.c.APRS.Transmit = true
	g.c.LRRP = map[uint32]string{1000001: "N0AAA-7"}
	body := `{"Revision":0,"Settings":{"Echo":false,"Route":true,"BlockAPRS":true,"BlockLocation":true,"QueueHours":2,"Welcome":"Привет"}}`
	original := g.c
	req("PUT", "settings", body, 204)
	req("PUT", "settings", body, 409)
	if g.c.Echo || !g.c.Route || g.canTransmitAPRS() || g.c.Welcome != "Привет" || count(g, "status='expired'") != 1 {
		t.Fatal("changes not applied")
	}
	req("POST", "radios/1000001/location", "", 404)
	h, err := openGateway(original)
	if err != nil {
		t.Fatal(err)
	}
	defer h.db.Close()
	if h.panel.settings != g.panel.settings || h.panel.revision != 1 {
		t.Fatal("changes not restored")
	}
	p.g = h
	req("PUT", "settings", fmt.Sprintf(`{"Revision":%d,"Reset":true}`, h.panel.revision), 204)
	if h.panel.settings != h.panel.defaults || !h.c.Echo {
		t.Fatal("reset failed")
	}
}
