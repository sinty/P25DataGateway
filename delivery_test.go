// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"bytes"
	"net"
	"testing"
	"time"
)

// Capture writes without opening a network connection.
type mailLink struct {
	net.Conn
	out bytes.Buffer
}

func (c *mailLink) Write(b []byte) (int, error)      { return c.out.Write(b) }
func (c *mailLink) SetWriteDeadline(time.Time) error { return nil }
func (c *mailLink) take(t *testing.T, op byte) frame {
	t.Helper()
	f, e := readFrame(&c.out)
	if e != nil || f.op != op || c.out.Len() != 0 {
		t.Fatalf("want one op %d, got %d err %v, remaining %d", op, f.op, e, c.out.Len())
	}
	return f
}
func TestBootClockBeforeSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name    string
		delay   int
		offset  time.Duration
		restore bool
	}{
		{"normal", 0, 0, true}, {"ntp", 71, 0, true}, {"expired", 70, time.Hour, false}, {"timeout", 121, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := fixture(t)
			c := new(mailLink)
			g.host = c
			start := time.Now()
			g.remember(&radio{id: 1000001, ip: 0xd0f42411, ready: true, ars: true, expires: start.Add(37 * time.Minute)})
			pauses := 0
			g.waitForClock(func() time.Time {
				if pauses < tc.delay {
					return start.Add(-41 * time.Hour)
				}
				return start.Add(tc.offset)
			}, func(d time.Duration) {
				pauses++
				if d != time.Second || pauses > 120 {
					t.Fatal("unbounded wait")
				}
			})
			if pauses != min(tc.delay, 120) {
				t.Fatal(pauses)
			}
			if tc.offset != 0 { // Set the stored expiry in the past relative to the real handler clock.
				if _, e := g.db.Exec("UPDATE registrations SET expires_ms=?", start.Add(-time.Minute).UnixMilli()); e != nil {
					t.Fatal(e)
				}
			}
			g.handle(frame{op: snapshot, flags: 1})
			if tc.restore {
				f := c.take(t, restore)
				if f.req == 0 || f.req > 37*60*1000 || len(g.peers) > 0 {
					t.Fatal("wrong original lease")
				}
			} else if c.out.Len() != 0 || len(g.peers) > 0 {
				t.Fatal("invalid restore")
			}
		})
	}
}
func mailFixture(t *testing.T) (*gateway, *radio, *mailLink) {
	g := fixture(t)
	c := new(mailLink)
	g.host = c
	p := &radio{id: 1000001, ip: 0xd0f42411, sid: 73, ars: true, ready: true, lastTMS: time.Now(), expires: time.Now().Add(time.Hour)}
	g.peers[p.id] = p
	if _, e := g.insert(2, p.id, "synthetic", "queued", "api"); e != nil {
		t.Fatal(e)
	}
	return g, p, c
}
func mailStatus(g *gateway, p *radio, req uint32, code byte) {
	g.handle(frame{op: status, id: p.id, ip: p.ip, sid: p.sid, req: req, flags: code})
}
func mailRX(g *gateway, p *radio, data []byte) {
	g.handle(frame{op: rx, id: p.id, ip: p.ip, sid: p.sid, data: packet(p.ip, serverIP, tmsPort, 12, data)})
}
func mailCheck(t *testing.T, g *gateway, p *radio, c *mailLink) {
	t.Helper()
	if len(p.jobs) != 1 || !p.mailProbe || count(g, "status='queued'") != 1 {
		t.Fatal("mail did not wait for service check")
	}
	g.dispatch(p, p.jobs[0].due)
	q := c.take(t, tx)
	_, port, data := decodeIP(q.data, serverIP)
	if port != tmsPort || !bytes.Equal(data, []byte{0, 3, 240, 0, 3}) {
		t.Fatal("sent mail before check")
	}
	mailStatus(g, p, q.req, 2)
	if !p.refreshing || count(g, "status='queued'") != 1 {
		t.Fatal("link ACK authorized mail")
	}
}
func TestStaleMailRequiresTMS(t *testing.T) {
	g, p, c := mailFixture(t)
	p.lastTMS = time.Now().Add(-3 * time.Minute)
	original := p.expires
	g.dispatch(p, time.Now())
	for i := 0; i < 2; i++ {
		mailCheck(t, g, p, c)
		p.probeUntil = time.Now().Add(-time.Second)
		g.dispatch(p, time.Now())
	}
	if len(p.jobs) != 0 || p.mailProbe || count(g, "status='queued'") != 1 || c.out.Len() != 0 {
		t.Fatal("silent radio got mail")
	}
	g.dispatch(p, time.Now().Add(20*time.Second))
	if len(p.jobs) != 0 || c.out.Len() != 0 {
		t.Fatal("unbounded checks")
	}
	g.dispatch(p, p.nextMailProbe.Add(time.Second))
	mailCheck(t, g, p, c)
	mailRX(g, p, []byte{0, 2, 191, 0})
	if !p.expires.Equal(original) || p.refreshing || p.mailProbe {
		t.Fatal("check extended lease")
	}
	g.dispatch(p, p.checkAt)
	c.take(t, tx)
	if p.pending.kind != "text" || count(g, "status='sending'") != 1 {
		t.Fatal("mail did not resume")
	}
}
func TestRetryOnceAfterNACK(t *testing.T) {
	g, p, c := mailFixture(t)
	g.dispatch(p, time.Now())
	first := c.take(t, tx)
	mailStatus(g, p, first.req, 3)
	mailStatus(g, p, first.req, 3)
	if count(g, "status='queued' AND retry_seq IS NOT NULL") != 1 {
		t.Fatal("missing retry")
	}
	g.dispatch(p, p.checkAt)
	mailCheck(t, g, p, c)
	mailRX(g, p, []byte{0, 2, 191, 0})
	g.dispatch(p, p.checkAt)
	second := c.take(t, tx)
	_, _, a := decodeIP(first.data, serverIP)
	_, _, b := decodeIP(second.data, serverIP)
	if second.req == first.req || !bytes.Equal(a, b) {
		t.Fatal("changed TMS sequence or reused request")
	}
	mailStatus(g, p, first.req, 3)
	if p.pending == nil {
		t.Fatal("stale NACK consumed retry")
	}
	mailStatus(g, p, second.req, 3)
	if count(g, "status='failed'") != 1 || count(g, "status='queued'") != 0 {
		t.Fatal("repeated rejection retried")
	}
}
func TestLateReceiptAndAmbiguousLoss(t *testing.T) {
	for _, code := range []byte{2, 3, 6} {
		g, p, c := mailFixture(t)
		g.dispatch(p, time.Now())
		f := c.take(t, tx)
		seq := p.pending.seq
		mailStatus(g, p, f.req, code)
		mailRX(g, p, []byte{0, 3, 191, 0, seq})
		mailStatus(g, p, f.req, 6)
		g.dispatch(p, time.Now().Add(2*time.Minute))
		if c.out.Len() != 0 || count(g, "status='delivered'") != 1 || len(p.jobs) > 0 {
			t.Fatal("late receipt replayed", code)
		}
	}
	g, p, c := mailFixture(t)
	g.dispatch(p, time.Now())
	mailStatus(g, p, c.take(t, tx).req, 6)
	g.dispatch(p, time.Now().Add(25*time.Second))
	if count(g, "status='unconfirmed'") != 1 || c.out.Len() != 0 {
		t.Fatal("ACK timeout replayed")
	}
}
func TestExpiredMailNotSentBetweenSweeps(t *testing.T) {
	g, p, c := mailFixture(t)
	if _, e := g.db.Exec("UPDATE messages SET created=created-90000"); e != nil {
		t.Fatal(e)
	}
	g.dispatch(p, time.Now())
	if c.out.Len() != 0 || p.pending != nil || len(p.jobs) > 0 {
		t.Fatal("expired mail sent")
	}
}

func TestRetryBudgetSurvivesRestart(t *testing.T) {
	g, p, c := mailFixture(t)
	g.dispatch(p, time.Now())
	first := c.take(t, tx)
	mailStatus(g, p, first.req, 3)
	if err := g.db.Close(); err != nil {
		t.Fatal(err)
	}
	h, err := openGateway(g.c)
	if err != nil {
		t.Fatal(err)
	}
	defer h.db.Close()
	h.host = c
	// A new radio session has independently completed its TMS check.
	q := &radio{id: p.id, ip: p.ip, sid: p.sid + 1, ready: true, ars: true, lastTMS: time.Now(), expires: time.Now().Add(time.Hour)}
	h.peers[q.id] = q
	h.dispatch(q, time.Now())
	second := c.take(t, tx)
	_, _, a := decodeIP(first.data, serverIP)
	_, _, b := decodeIP(second.data, serverIP)
	if first.sid == second.sid || !bytes.Equal(a, b) {
		t.Fatal("lost retry identity")
	}
	mailStatus(h, q, second.req, 3)
	if count(h, "status='failed'") != 1 || count(h, "status='queued'") != 0 {
		t.Fatal("restart reset retry budget")
	}
}

func TestMailClaimFailureDoesNotTransmit(t *testing.T) {
	g, p, c := mailFixture(t)
	if _, err := g.db.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	g.dispatch(p, time.Now())
	if c.out.Len() != 0 || p.pending != nil || count(g, "status='queued'") != 1 {
		t.Fatal("sent despite failed SQLite update")
	}
}
