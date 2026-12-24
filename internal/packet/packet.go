// Package packet makes and reads the packets that are sent over UDP.
// The rules are in docs/02-protocol.md. Both programs use this code.
//
// Every UDP packet starts with a Header. In most of them a Packet follows. It is encrypted by the
// package secure.
package packet

import (
	"encoding/binary"
	"errors"
	"net/netip"
)

const (
	Version      = 4    // raise this when the rules change
	HeaderSize   = 18   // version 1 + kind 1 + session number 8 + packet number 8
	MaxData      = 1150 // largest piece of data
	MaxSize      = 1200 // largest UDP packet
	MaxGot       = 100  // most rows of early seqs in one ACK
	MaxAddresses = 8    // most addresses in ADDRESSES
)

// Kind tells what follows the header.
type Kind byte

const (
	Hello     Kind = 1 // the client asks for a session
	HelloOK   Kind = 2 // the answer to it
	Encrypted Kind = 3 // a Packet
)

// Header is the start of every UDP packet. It is not encrypted, because the other side must read it first
// to know which keys to use. But it is a part of the check value, so nobody can change it.
type Header struct {
	Kind    Kind
	Session uint64 // session number
	Number  uint64 // packet number. 0 in HELLO and HELLO_OK
}

// Encode turns the header into bytes. There is room to append the rest of the packet.
func (h Header) Encode() []byte {
	b := make([]byte, 0, MaxSize)
	b = append(b, Version, byte(h.Kind))
	b = binary.BigEndian.AppendUint64(b, h.Session)
	return binary.BigEndian.AppendUint64(b, h.Number)
}

// DecodeHeader reads the header of a UDP packet.
func DecodeHeader(b []byte) (Header, error) {
	if len(b) < HeaderSize || len(b) > MaxSize {
		return Header{}, ErrInvalid
	}
	if b[0] != Version {
		return Header{}, ErrVersion
	}
	h := Header{Kind(b[1]), binary.BigEndian.Uint64(b[2:10]), binary.BigEndian.Uint64(b[10:18])}
	switch h.Kind {
	case Hello, HelloOK:
		if h.Number != 0 {
			return Header{}, ErrInvalid
		}
	case Encrypted:
	default:
		return Header{}, ErrInvalid
	}
	return h, nil
}

// Type is the type of a packet.
type Type byte

const (
	Ping      Type = 1
	Pong      Type = 2
	Bye       Type = 3
	Addresses Type = 4
	Open      Type = 10
	Data      Type = 11
	Fin       Type = 12
	Ack       Type = 13
	Reset     Type = 14
	AckAsk    Type = 15
)

// Why a RESET was sent
const (
	ReasonDialFailed    byte = 1 // could not connect to sshd
	ReasonTCPError      byte = 2 // TCP error
	ReasonUnknownStream byte = 3 // a stream number that has ended and was forgotten
)

// Packet is the encrypted part of a UDP packet with its fields taken apart.
// Fields that the type does not use are 0.
type Packet struct {
	Type   Type
	Number uint64 // packet number. It is in the header, and only filled in when a packet arrives
	Value  uint64 // any number. PONG repeats the one in the PING that it answers (PING, PONG)
	Stream uint32 // stream number (OPEN to ACK_ASK)
	Seq    uint32 // order of the piece (OPEN, DATA, FIN)
	Data   []byte // the data (DATA)
	Reason byte   // why the RESET was sent

	Addresses []netip.AddrPort // where the sender may be reached directly, IPv4 only (ADDRESSES)

	// Only used in ACK.
	Next   uint32 // the seq needed next. Everything before it has arrived
	Limit  uint32 // do not send this seq or later ones yet
	Newest uint64 // the highest packet number of all pieces of this stream that arrived
	Got    []Row  // later seqs that arrived although Next is still missing, smallest first
}

// Row is a row of seqs without a gap. It has First, but not End.
type Row struct{ First, End uint32 }

var (
	ErrInvalid = errors.New("packet does not follow the rules")
	ErrVersion = errors.New("packet has another version")
)

// Encode turns the packet into bytes. They must be encrypted before they are sent.
func (p *Packet) Encode() []byte {
	b := make([]byte, 0, 9+len(p.Data))
	b = append(b, byte(p.Type))

	switch p.Type {
	case Ping, Pong:
		b = binary.BigEndian.AppendUint64(b, p.Value)
	case Addresses:
		for _, a := range p.Addresses {
			b = append(b, a.Addr().AsSlice()...)
			b = binary.BigEndian.AppendUint16(b, a.Port())
		}
	case Open, Data, Fin:
		b = binary.BigEndian.AppendUint32(b, p.Stream)
		b = binary.BigEndian.AppendUint32(b, p.Seq)
		b = append(b, p.Data...)
	case Ack:
		b = binary.BigEndian.AppendUint32(b, p.Stream)
		b = binary.BigEndian.AppendUint32(b, p.Next)
		b = binary.BigEndian.AppendUint32(b, p.Limit)
		b = binary.BigEndian.AppendUint64(b, p.Newest)
		b = binary.BigEndian.AppendUint16(b, uint16(len(p.Got)))
		for _, row := range p.Got {
			b = binary.BigEndian.AppendUint32(b, row.First)
			b = binary.BigEndian.AppendUint32(b, row.End)
		}
	case AckAsk:
		b = binary.BigEndian.AppendUint32(b, p.Stream)
	case Reset:
		b = binary.BigEndian.AppendUint32(b, p.Stream)
		b = append(b, p.Reason)
	}
	return b
}

// Decode turns bytes that were decrypted into a packet. Data in it points into b.
// Do not trust the other side to follow the rules, so check every length before reading.
func Decode(b []byte) (*Packet, error) {
	if len(b) == 0 {
		return nil, ErrInvalid
	}
	p := &Packet{Type: Type(b[0])}
	body := b[1:]

	switch p.Type {
	case Bye:
		if len(body) != 0 {
			return nil, ErrInvalid
		}
	case Ping, Pong:
		if len(body) != 8 {
			return nil, ErrInvalid
		}
		p.Value = binary.BigEndian.Uint64(body)
	case Addresses:
		if len(body)%6 != 0 || len(body) > MaxAddresses*6 {
			return nil, ErrInvalid
		}
		for ; len(body) > 0; body = body[6:] {
			address := netip.AddrFrom4([4]byte(body))
			p.Addresses = append(p.Addresses, netip.AddrPortFrom(address, binary.BigEndian.Uint16(body[4:])))
		}
	case Open, Data, Fin:
		if len(body) < 8 || len(body) > 8+MaxData {
			return nil, ErrInvalid
		}
		p.Stream = binary.BigEndian.Uint32(body[0:4])
		p.Seq = binary.BigEndian.Uint32(body[4:8])
		if p.Type == Data {
			p.Data = body[8:]
		}
		// DATA always has data and the others never do. OPEN is always the first piece.
		if (p.Type == Data) != (len(body) > 8) || p.Type == Open && p.Seq != 0 {
			return nil, ErrInvalid
		}
	case Ack:
		if len(body) < 22 {
			return nil, ErrInvalid
		}
		p.Stream = binary.BigEndian.Uint32(body[0:4])
		p.Next = binary.BigEndian.Uint32(body[4:8])
		p.Limit = binary.BigEndian.Uint32(body[8:12])
		p.Newest = binary.BigEndian.Uint64(body[12:20])
		count := int(binary.BigEndian.Uint16(body[20:22]))
		list := body[22:]
		if count > MaxGot || len(list) != count*8 {
			return nil, ErrInvalid
		}
		last := p.Next
		for i := range count {
			row := Row{binary.BigEndian.Uint32(list[i*8:]), binary.BigEndian.Uint32(list[i*8+4:])}
			if row.First <= last || row.End <= row.First { // the rows go up and do not touch
				return nil, ErrInvalid
			}
			p.Got = append(p.Got, row)
			last = row.End
		}
	case AckAsk:
		if len(body) != 4 {
			return nil, ErrInvalid
		}
		p.Stream = binary.BigEndian.Uint32(body)
	case Reset:
		if len(body) != 5 {
			return nil, ErrInvalid
		}
		p.Stream = binary.BigEndian.Uint32(body[0:4])
		p.Reason = body[4]
	default:
		return nil, ErrInvalid
	}
	return p, nil
}
