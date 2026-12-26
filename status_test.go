// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http/httptest"
	"testing"
	"time"
)

func TestStatusQuery(t *testing.T) {
	p := panelFixture(t)
	g := p.g
	token := loginUI(t, p)
	const id = 1000001
	const path = "/panel/radios/1000001/status-query"
	requestUI(t, p, "", "POST", path, "", 401)
	requestUI(t, p, token, "POST", path, "", 409)
	requestUI(t, p, token, "POST", "/panel/radios/1000003/status-query", "", 404)
	requestUI(t, p, token, "POST", path, "{}", 400)
	requestUI(t, p, token, "PUT", path, "", 405)
	view := func(want string) statusQueryView {
		t.Helper()
		var v statusQueryView
		if json.Unmarshal([]byte(requestUI(t, p, token, "GET", path, "", 200)), &v) != nil || v.State != want {
			t.Fatalf("expected %q, got %+v", want, v)
		}
		return v
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	g.host = server
	capability := frame{op: 16, data: []byte{0, 0, 42}}
	g.handle(capability) // ignored before SNAPSHOT
	g.handle(testPool())
	g.handle(frame{op: snapshot})
	if view("").Supported {
		t.Fatal("unexpected support")
	}
	requestUI(t, p, token, "POST", path, "", 409)
	g.handle(capability)
	if !view("").Supported {
		t.Fatal("capability missing")
	}
	submit := func() frame {
		t.Helper()
		g.query.start = time.Time{}
		read := make(chan frame, 1)
		go func() {
			f, _ := readFrame(client)
			read <- f
		}()
		requestUI(t, p, token, "POST", path, "", 202)
		f := <-read
		if f.op != 16 || f.id != id || f.flags != 0 || f.req == 0 || f.ip != 0 || f.sid != 0 || len(f.data) != 0 {
			t.Fatal("invalid outgoing query")
		}
		return f
	}
	f := submit()
	view("submitted")
	requestUI(t, p, token, "POST", path, "", 429)
	requestUI(t, p, token, "POST", "/panel/radios/1000002/status-query", "", 429)
	rsp := frame{op: 16, id: id, flags: 2, req: f.req, data: []byte{0, 7, 0, 0, 42}}
	g.handle(rsp) // host did not accept the request yet
	view("submitted")
	f.flags = 1
	g.handle(f)
	for _, change := range []func(*frame){
		func(v *frame) { v.id++ }, func(v *frame) { v.req++ }, func(v *frame) { v.sid++ },
		func(v *frame) { v.ip++ }, func(v *frame) { v.flags = 4 }, func(v *frame) { v.data = v.data[:4] },
		func(v *frame) { v.data = []byte{1, 0, 0, 0, 43} },
	} {
		bad := rsp
		change(&bad)
		g.handle(bad)
	}
	g.handle(frame{op: 15, id: id, flags: 1, data: []byte{2, 0, 0, 0, 42}})
	view("queued") // a normal update cannot satisfy a query
	g.handle(rsp)
	g.handle(rsp)
	if v := view("answered"); v.Code == nil || *v.Code != 0 {
		t.Fatal("missing zero status")
	}
	if rows, err := g.statuses(id, 100); err != nil || len(rows) != 2 || !rows[0].Queried || rows[0].ACKQueued ||
		rows[0].Unit != 7 || rows[1].Queried || !rows[1].ACKQueued {
		t.Fatal("query replies and updates mixed up")
	}
	for flag, state := range map[byte]string{4: "busy", 5: "rejected"} {
		f = submit()
		f.flags = flag
		g.handle(f)
		view(state)
	}
	f = submit()
	f.flags = 1
	g.handle(f)
	g.query.start = time.Now().Add(-11 * time.Second)
	rsp.req = f.req
	g.handle(rsp)
	view("timeout")
	if rows, err := g.statuses(id, 100); err != nil || len(rows) != 2 {
		t.Fatal("late response recorded")
	}
	g.pool.address[id] = 0
	requestUI(t, p, token, "POST", path, "", 409)
}

func TestStatusQueryDisconnect(t *testing.T) {
	p := panelFixture(t)
	g := p.g
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		g.serve(server)
	}()
	defer func() {
		client.Close()
		<-done
	}()
	client.SetDeadline(time.Now().Add(5 * time.Second))
	for _, f := range []frame{{op: hello, id: g.c.Node}, testPool(), {op: snapshot},
		{op: 16, data: []byte{0, 0, 42}}, {op: pong}} {
		if _, err := client.Write(f.bytes()); err != nil {
			t.Fatal(err)
		}
	}
	read := make(chan frame, 1)
	go func() {
		f, _ := readFrame(client)
		read <- f
	}()
	const path = "/api/v1/radios/1000001/status-query"
	req := httptest.NewRequest("POST", path, nil)
	req.Header.Set("Authorization", "Bearer "+g.c.Token)
	w := httptest.NewRecorder()
	g.api(w, req)
	if w.Code != 202 {
		t.Fatal(w.Code)
	}
	f := <-read
	if f.op != 16 || f.req == 0 || f.id != 1000001 {
		t.Fatal("unexpected command")
	}
	f.flags = 1
	if _, err := client.Write(f.bytes()); err != nil {
		t.Fatal(err)
	}
	client.Close()
	<-done
	v := g.queryView(1000001, time.Now())
	if v.Supported || v.State != "disconnected" || g.queryTarget != 0 {
		t.Fatal("stale capability or pending command after disconnect")
	}
}

func TestStatusQueryMigration(t *testing.T) {
	g := fixture(t)
	g.handle(frame{op: snapshot})
	g.handle(frame{op: 15, id: 1000001, flags: 1, data: []byte{2, 0, 0, 0, 42}})
	if _, err := g.db.Exec("ALTER TABLE radio_statuses DROP COLUMN queried"); err != nil {
		t.Fatal(err)
	}
	g.db.Close()
	reopened, err := openGateway(g.c)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.db.Close()
	if rows, err := reopened.statuses(1000001, 1); err != nil || len(rows) != 1 || rows[0].Queried || !rows[0].ACKQueued || rows[0].Code != 2 {
		t.Fatal("pre-query history lost")
	}
}

func TestConventionalStatusStream(t *testing.T) {
	p := panelFixture(t)
	g := p.g
	const id = 1000001
	// Match a host with one enabled radio and an IP pool. No UP or ARS
	// packets are required for an RF status. Send over two connections.
	pool := testPool()
	pool.data = pool.data[:4]
	for _, codes := range [][]byte{{1, 2}, {1}} {
		client, server := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			g.serve(server)
		}()
		client.SetWriteDeadline(time.Now().Add(5 * time.Second))
		events := []frame{{op: hello, id: g.c.Node}, pool, {op: snapshot},
			{op: radioStatus, id: id + 1, data: []byte{7, 0, 0, 0, 42}}}
		for _, code := range codes {
			events = append(events, frame{op: radioStatus, id: id, flags: 1, data: []byte{code, 0, 0, 0, 42}})
		}
		for _, f := range events {
			if _, err := client.Write(f.bytes()); err != nil {
				client.Close()
				<-done
				t.Fatal(err)
			}
		}
		client.Close()
		<-done
	}
	token := loginUI(t, p)
	read := func(path string) []statusRecord {
		var rows []statusRecord
		if err := json.Unmarshal([]byte(requestUI(t, p, token, "GET", path, "", 200)), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	rows := read("/panel/radios/1000001/statuses")
	if len(rows) != 3 || rows[0].Code != 1 || rows[1].Code != 2 || rows[2].Code != 1 ||
		!rows[0].ACKQueued || len(read("/panel/radios/1000002/statuses")) != 0 {
		t.Fatal("status history across host reconnect or pool isolation")
	}
}

func TestConventionalStatus(t *testing.T) {
	p := panelFixture(t)
	g := p.g
	const id = 1000001
	const history = "/panel/radios/1000001/statuses"
	const labels = "/panel/status-labels"
	token := loginUI(t, p)
	requestUI(t, p, "", "GET", history, "", 401)
	requestUI(t, p, token, "GET", "/panel/radios/1000003/statuses", "", 404)
	requestUI(t, p, token, "POST", history, "", 405)
	requestUI(t, p, token, "PUT", labels, `{"Code":256,"Label":"A","Previous":""}`, 400)
	requestUI(t, p, token, "PUT", labels, `{"Code":1,"Label":"123456789012345","Previous":""}`, 400)
	requestUI(t, p, token, "PUT", labels, `{"Code":1,"Label":"go\n","Previous":""}`, 400)
	// Independent wire vector, including a non-zero three-byte dispatch address.
	b := []byte{0, 0, 0, 29, 'P', '2', '5', 'D', 1, 15, 1, 0, 0, 15, 66, 65, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 3, 0xab, 0xcd, 42}
	f, err := readFrame(bytes.NewReader(b))
	if err != nil || f.op != radioStatus || f.id != id || status != 7 {
		t.Fatal("wire format")
	}
	g.handle(f) // before SNAPSHOT
	g.handle(frame{op: snapshot})
	for _, change := range []func(*frame){
		func(v *frame) { v.id = 1000003 }, func(v *frame) { v.flags = 2 },
		func(v *frame) { v.sid = 1 }, func(v *frame) { v.req = 1 }, func(v *frame) { v.ip = 1 },
		func(v *frame) { v.data = v.data[:4] }, func(v *frame) { v.data = []byte{1, 0, 0, 0, 0} },
		func(v *frame) { v.data = []byte{1, 0, 255, 255, 255} }, func(v *frame) { v.data = []byte{1, 0, 15, 66, 65} },
	} {
		invalid := f
		change(&invalid)
		g.handle(invalid)
	}
	g.pool = &addressPool{address: map[uint32]uint32{1000002: 1}}
	g.handle(f) // permitted by the gateway but absent from the host pool
	g.pool = nil
	if s := requestUI(t, p, token, "GET", history, "", 200); s != "[]\n" {
		t.Fatal("invalid event accepted")
	}
	for _, code := range []byte{1, 1, 2, 1} {
		f.data[0] = code
		f.flags = code % 2
		g.handle(f)
	}
	requestUI(t, p, token, "PUT", labels, `{"Code":1,"Label":" Свободен ","Previous":""}`, 204)
	requestUI(t, p, token, "PUT", labels, `{"Code":1,"Label":"Old","Previous":""}`, 409)
	var list []statusRecord
	if json.Unmarshal([]byte(requestUI(t, p, token, "GET", history, "", 200)), &list) != nil || len(list) != 4 ||
		list[0].Label != "Свободен" || list[0].Unit != 3 || list[0].Target != 0xabcd2a || !list[0].ACKQueued ||
		list[1].Code != 2 || list[1].ACKQueued || list[2].Code != 1 || list[3].Code != 1 {
		t.Fatal("ordered history")
	}
	var view struct{ Stations []panelStation }
	if json.Unmarshal([]byte(requestUI(t, p, token, "GET", "/panel/overview", "", 200)), &view) != nil ||
		len(view.Stations) != 2 || view.Stations[0].LastStatus == nil || *view.Stations[0].LastStatus != list[0] ||
		view.Stations[1].LastStatus != nil || view.Stations[0].Registered {
		t.Fatal("session-independent last status")
	}
	req := httptest.NewRequest("GET", "/api/v1/radios/1000001/statuses", nil)
	req.Header.Set("Authorization", "Bearer "+g.c.Token)
	w := httptest.NewRecorder()
	g.api(w, req)
	if w.Code != 200 || w.Body.String() != requestUI(t, p, token, "GET", history, "", 200) {
		t.Fatal("local API")
	}
	if err := g.db.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := openGateway(g.c)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.db.Close()
	p.g = restored
	got, err := restored.statuses(id, 100)
	if err != nil || len(got) != 4 || got[0] != list[0] {
		t.Fatal("persistent history")
	}
	restored.calls[id] = "N0NEW"
	if got, err := restored.statuses(id, 100); err != nil || len(got) != 0 {
		t.Fatal("old owner visible")
	}
	restored.calls[id] = g.calls[id]
	restored.c.Node++
	if got, err := restored.statuses(id, 100); err != nil || len(got) != 0 {
		t.Fatal("other node visible")
	}
	restored.c.Node--
	requestUI(t, p, token, "PUT", labels, `{"Code":1,"Label":"","Previous":"Свободен"}`, 204)
	restored.handle(frame{op: snapshot})
	for i := 0; i < 101; i++ {
		restored.handle(f)
	}
	if got, err := restored.statuses(id, 200); err != nil || len(got) != 100 || got[0].Label != "" {
		t.Fatal("retention or label reset")
	}
	restored.calls[id] = "N0NEW"
	f.data[0] = 0
	restored.handle(f)
	if got, err := restored.statuses(id, 100); err != nil || len(got) != 1 || got[0].Code != 0 {
		t.Fatal("new owner history")
	}
	restored.calls[id] = g.calls[id]
	if got, err := restored.statuses(id, 100); err != nil || len(got) != 0 {
		t.Fatal("stale history after reassignment")
	}
}
