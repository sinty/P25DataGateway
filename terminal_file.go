// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"
)

const terminalChunk = 300

// data holds complete groups in order. Only the current group can have
// holes. A retried receipt can report an already committed group.
type terminalTransfer struct {
	size    int
	data    []byte
	last    time.Time
	grouped bool
	parts   [4][]byte
}

// A zero bitmap rejects the frame. Never report a complete final group
// until digest verification and atomic publication have succeeded.
func (g *gateway) acceptTerminalChunk(p *radio, b []byte, now time.Time, grouped bool) byte {
	if !filepath.IsAbs(g.c.TerminalFile) ||
		hex.EncodeToString(b[20:52]) != g.c.TerminalSHA256 {
		return 0
	}
	size, seq := be.Uint32(b[12:16]), be.Uint32(b[16:20])
	width := uint32(1)
	if grouped {
		width = 4
		seq = uint32(be.Uint16(b[18:20]))
	}
	if size == 0 || size > 1<<20 || seq > (size-1)/terminalChunk {
		return 0
	}
	base := seq / width * width
	count := min(width, (size+terminalChunk-1)/terminalChunk-base)
	full := byte(1<<count) - 1
	start := int(seq) * terminalChunk
	end := min(start+terminalChunk, int(size))
	chunk := b[52 : 52+end-start]
	for _, v := range b[52+len(chunk):] {
		if v != 0 {
			return 0
		}
	}
	t := p.transfer
	if t == nil || now.Sub(t.last) > 2*time.Minute {
		if base != 0 {
			return 0
		}
		t = &terminalTransfer{size: int(size), grouped: grouped}
		p.transfer = t
	}
	if t.size != int(size) || t.grouped != grouped || int(base)*terminalChunk > len(t.data) {
		return 0
	}
	if start < len(t.data) {
		if end > len(t.data) || !bytes.Equal(t.data[start:end], chunk) {
			return 0
		}
		t.last = now
		return full
	}
	slot := &t.parts[seq-base]
	if *slot != nil && !bytes.Equal(*slot, chunk) {
		return 0
	}
	if *slot == nil {
		*slot = bytes.Clone(chunk)
	}
	var mask byte
	for i, part := range t.parts {
		if part != nil {
			mask |= 1 << i
		}
	}
	t.last = now
	if mask != full {
		return mask
	}
	next := t.data
	for _, part := range t.parts[:count] {
		next = append(next, part...)
	}
	if len(next) == t.size {
		hash := sha256.Sum256(next)
		if !bytes.Equal(hash[:], b[20:52]) {
			p.transfer = nil
			return 0
		}
		if !publishTerminal(g.c.TerminalFile, next) {
			return 0
		}
	}
	t.data, t.parts = next, [4][]byte{}
	return full
}

// Only the operator chooses the path. Publish a closed, verified file
// atomically, without replacing an existing entry or following a symlink.
func publishTerminal(path string, data []byte) bool {
	f, err := os.CreateTemp(filepath.Dir(path), ".pan-*")
	if err != nil {
		return false
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return false
	}
	return os.Link(f.Name(), path) == nil
}
