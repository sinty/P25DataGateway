// SPDX-License-Identifier: GPL-2.0-or-later
package main

import "net/netip"

// The host is the sole allocator. A reservation is not a registration.
type addressPool struct {
	first, last uint32
	motorola    bool
	address     map[uint32]uint32
}

func ipv4(ip uint32) netip.Addr {
	var b [4]byte
	be.PutUint32(b[:], ip)
	return netip.AddrFrom4(b)
}

func motorolaIP(id uint32) uint32 { return 0xd0000001 | id<<4 }

func parsePool(f frame) *addressPool {
	first, last := f.ip, f.req
	if f.id != 0 || f.sid != 0 || f.flags > 1 || len(f.data) == 0 || len(f.data)%4 != 0 || len(f.data) > 32*4 ||
		!ipv4(first).IsPrivate() || first>>8 != last>>8 || byte(first) == 0 || byte(last) == 255 ||
		first > last || first <= serverIP && serverIP <= last || uint32(len(f.data)/4) > last-first+1 {
		return nil
	}
	p := &addressPool{first, last, f.flags == 1, make(map[uint32]uint32)}
	for i := 0; i < len(f.data); i += 4 {
		id := be.Uint32(f.data[i:])
		if id == 0 || id == 2 || id >= 0xffffff || p.address[id] != 0 {
			return nil
		}
		p.address[id] = first + uint32(i/4)
	}
	return p
}

func (g *gateway) validLease(id, ip uint32, alias bool) bool {
	if g.pool == nil {
		return !alias && ip == motorolaIP(id)
	}
	return ip != 0 && g.pool.address[id] == ip && (!alias || g.pool.motorola)
}
