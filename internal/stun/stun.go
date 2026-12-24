// Package stun asks a server on the internet from which address our packets arrive there (RFC 8489).
// Behind a router this is not the own address, because the router changes it.
package stun

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net/netip"
)

const (
	headerSize = 20
	request    = 0x0001
	answer     = 0x0101
	cookie     = 0x2112A442 // the same in every STUN packet
	mapped     = 0x0020     // the field with the address
	ipv4       = 1
)

// ErrInvalid means that a packet is not the answer to our question.
var ErrInvalid = errors.New("stun: not an answer to this question")

// ID is a random number. The answer to a question has the same one.
type ID [12]byte

// NewID makes the number for a new question.
func NewID() (id ID) {
	rand.Read(id[:])
	return id
}

// Request makes the packet with the question.
func Request(id ID) []byte {
	b := binary.BigEndian.AppendUint16(nil, request)
	b = binary.BigEndian.AppendUint16(b, 0) // nothing comes after the header
	b = binary.BigEndian.AppendUint32(b, cookie)
	return append(b, id[:]...)
}

// Parse reads the outside address from the answer. Anybody can send us a packet, so it checks everything.
func Parse(b []byte, id ID) (outside netip.AddrPort, err error) {
	if len(b) < headerSize || binary.BigEndian.Uint16(b) != answer || binary.BigEndian.Uint32(b[4:]) != cookie ||
		ID(b[8:headerSize]) != id || int(binary.BigEndian.Uint16(b[2:])) != len(b)-headerSize {
		return outside, ErrInvalid
	}
	// After the header there are fields: kind 2, size 2, content, and empty bytes up to a multiple of 4.
	for b = b[headerSize:]; len(b) >= 4; {
		kind, size, content := binary.BigEndian.Uint16(b), int(binary.BigEndian.Uint16(b[2:])), b[4:]
		if size > len(content) {
			break
		}
		if kind == mapped && size == 8 && content[1] == ipv4 {
			// The address is mixed with the cookie, because some routers change addresses inside of packets.
			port := binary.BigEndian.Uint16(content[2:]) ^ (cookie >> 16)
			ip := binary.BigEndian.AppendUint32(nil, binary.BigEndian.Uint32(content[4:])^cookie)
			return netip.AddrPortFrom(netip.AddrFrom4([4]byte(ip)), port), nil
		}
		b = content[min((size+3)&^3, len(content)):]
	}
	return outside, ErrInvalid
}
