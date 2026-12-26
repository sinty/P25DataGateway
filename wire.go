// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var be = binary.BigEndian

const (
	hello = 1 + iota
	up
	ipChanged
	down
	rx
	tx
	status
	ping
	pong
	pos
	snapshot
	restore
	finish
	ipPool
	radioStatus // 15, conventional Status Update, independent of delivery status (7)
	statusQuery // 16, one-shot conventional Status Query
)
const rfAlias byte = 4
const serverIP = 0x0a000002
const arsPort = 4005
const tmsPort = 4007

type frame struct {
	op, flags        byte
	id, sid, req, ip uint32
	data             []byte
}

func (f frame) bytes() []byte {
	b := make([]byte, 28+len(f.data))
	be.PutUint32(b, uint32(len(b)-4))
	copy(b[4:], "P25D")
	b[8], b[9], b[10] = 1, f.op, f.flags
	for i, v := range []uint32{f.id, f.sid, f.req, f.ip} {
		be.PutUint32(b[12+i*4:], v)
	}
	copy(b[28:], f.data)
	return b
}
func readFrame(r io.Reader) (frame, error) {
	var f frame
	var n uint32
	if err := binary.Read(r, be, &n); err != nil {
		return f, err
	}
	if n < 24 || n > 1048 {
		return f, errors.New("length")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return f, err
	}
	if string(b[:4]) != "P25D" || b[4] != 1 || b[7] != 0 {
		return f, errors.New("version")
	}
	return frame{b[5], b[6], be.Uint32(b[8:]), be.Uint32(b[12:]), be.Uint32(b[16:]), be.Uint32(b[20:]), b[24:]}, nil
}

func check(b []byte, sum uint32) uint16 {
	for len(b) > 1 {
		sum += uint32(be.Uint16(b))
		b = b[2:]
	}
	if len(b) > 0 {
		sum += uint32(b[0]) << 8
	}
	for sum > 65535 {
		sum = sum>>16 + sum&65535
	}
	return ^uint16(sum)
}
func packet(src, dst uint32, port, ident uint16, data []byte) []byte {
	b := make([]byte, 28+len(data))
	b[0], b[8], b[9] = 0x45, 64, 17
	be.PutUint16(b[2:], uint16(len(b)))
	be.PutUint16(b[4:], ident)
	be.PutUint32(b[12:], src)
	be.PutUint32(b[16:], dst)
	be.PutUint16(b[10:], check(b[:20], 0))
	be.PutUint16(b[20:], port)
	be.PutUint16(b[22:], port)
	be.PutUint16(b[24:], uint16(len(data)+8))
	copy(b[28:], data)
	c := check(b[12:], uint32(25+len(data)))
	if c == 0 {
		c = 65535
	}
	be.PutUint16(b[26:], c)
	return b
}
func decodeIP(b []byte, src uint32) (uint32, uint16, []byte) {
	if len(b) < 28 || len(b) > 456 || b[0] != 0x45 || b[8] == 0 || b[9] != 17 || be.Uint16(b[6:])&0xbfff != 0 ||
		int(be.Uint16(b[2:])) != len(b) || int(be.Uint16(b[24:])) != len(b)-20 || be.Uint32(b[12:]) != src ||
		check(b[:20], 0) != 0 || be.Uint16(b[20:]) != be.Uint16(b[22:]) ||
		(be.Uint16(b[26:]) != 0 && check(b[12:], uint32(len(b)-3)) != 0) {
		return 0, 0, nil
	}
	return be.Uint32(b[16:]), be.Uint16(b[22:]), b[28:]
}
func validARS(p []byte, id uint32) bool {
	if len(p) < 7 || int(be.Uint16(p)) != len(p)-2 || p[2] != 0xf0 || (p[3] != 0x20 && p[3] != 0x40) {
		return false
	}
	n := int(p[4])
	if n > len(p)-7 || string(p[5:5+n]) != fmt.Sprint(id) {
		return false
	}
	p = p[5+n:]
	for i := 0; i < 2; i++ {
		if len(p) == 0 || int(p[0]) >= len(p) {
			return false
		}
		p = p[1+int(p[0]):]
	}
	return len(p) == 0
}
func validText(s string) bool {
	return s != "" && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && len(utf16.Encode([]rune(s))) <= 200
}
func append16(b []byte, s string) []byte {
	for _, v := range utf16.Encode([]rune(s)) {
		b = binary.LittleEndian.AppendUint16(b, v)
	}
	return b
}
func encodeText(sender uint32, seq byte, s string) []byte {
	if !validText(s) || sender == 0 || sender >= 0xffffff || seq > 31 {
		return nil
	}
	addr := fmt.Sprint(sender)
	b := append16([]byte{0, 0, 0xe0, byte(2 * len(addr))}, addr)
	b = append16(append(b, 0x80|seq, 4), s)
	be.PutUint16(b, uint16(len(b)-2))
	return b
}
func decodeText(p []byte) (uint32, byte, string) {
	if len(p) < 8 || int(be.Uint16(p)) != len(p)-2 || p[2]&0x9f != 0x80 || p[3] > 16 || len(p) < 8+int(p[3]) {
		return 0, 0, ""
	}
	n := int(p[3])
	a := p[4 : 4+n]
	id := uint32(2)
	if n != 0 {
		step := 1
		if n > 1 && a[1] == 0 {
			step = 2
		}
		if n%step != 0 || n/step > 8 || a[0] == '0' {
			return 0, 0, ""
		}
		var s strings.Builder
		for i := 0; i < n; i += step {
			if a[i] < '0' || a[i] > '9' || (step == 2 && a[i+1] != 0) {
				return 0, 0, ""
			}
			s.WriteByte(a[i])
		}
		v, e := strconv.ParseUint(s.String(), 10, 24)
		if e != nil || v == 0xffffff {
			return 0, 0, ""
		}
		id = uint32(v)
	}
	p = p[4+n:]
	if p[0]&0xe0 != 0x80 || p[1] != 4 || len(p)%2 != 0 {
		return 0, 0, ""
	}
	seq := p[0] & 31
	var u []uint16
	for i := 2; i < len(p); i += 2 {
		u = append(u, binary.LittleEndian.Uint16(p[i:]))
	}
	if len(u) > 0 && u[len(u)-1] == 0 {
		u = u[:len(u)-1]
	}
	if len(u) > 1 && u[0] == 13 && u[1] == 10 {
		u = u[2:]
	}
	s := string(utf16.Decode(u))
	if !validText(s) {
		return 0, 0, ""
	}
	for i, v := range utf16.Encode([]rune(s)) {
		if u[i] != v {
			return 0, 0, ""
		}
	}
	return id, seq, s
}
