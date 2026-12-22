// Package packet makes and reads the packets that are sent over UDP.
// The rules are in docs/02-protocol.md. Both programs use this code.
package packet

import (
	"encoding/binary"
	"errors"
)

const (
	Version    = 2    // raise this when the rules change
	HeaderSize = 18   // version 1 + type 1 + session number 8 + packet number 8
	MaxData    = 1150 // largest piece of data
	MaxSize    = 1200 // largest UDP packet
	MaxGot     = 100  // most rows of early seqs in one ACK
)

// Type is the type of a packet.
type Type byte

const (
	Hello     Type = 1
	HelloOK   Type = 2
	NoSession Type = 3
	Ping      Type = 4
	Pong      Type = 5
	Bye       Type = 6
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

// Packet is one packet with its fields taken apart.
// Fields that the type does not use are 0.
type Packet struct {
	Type    Type
	Session uint64 // session number
	Number  uint64 // packet number
	Value   uint64 // any number. PONG repeats the one in the PING that it answers (PING, PONG)
	Stream  uint32 // stream number (OPEN to ACK_ASK)
	Seq     uint32 // order of the piece (OPEN, DATA, FIN)
	Data    []byte // the data (DATA)
	Reason  byte   // why the RESET was sent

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

// Encode turns the packet into bytes to send over UDP.
func (p *Packet) Encode() []byte {
	b := make([]byte, 0, HeaderSize+8+len(p.Data))
	b = append(b, Version, byte(p.Type))
	b = binary.BigEndian.AppendUint64(b, p.Session)
	b = binary.BigEndian.AppendUint64(b, p.Number)

	switch p.Type {
	case Ping, Pong:
		b = binary.BigEndian.AppendUint64(b, p.Value)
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

// Decode turns bytes received over UDP into a packet.
// Data from outside cannot be trusted, so check every length before reading.
func Decode(b []byte) (*Packet, error) {
	if len(b) < HeaderSize || len(b) > MaxSize {
		return nil, ErrInvalid
	}
	if b[0] != Version {
		return nil, ErrVersion
	}
	p := &Packet{
		Type:    Type(b[1]),
		Session: binary.BigEndian.Uint64(b[2:10]),
		Number:  binary.BigEndian.Uint64(b[10:18]),
	}
	body := b[HeaderSize:]

	switch p.Type {
	case Hello, HelloOK, NoSession, Bye:
		if len(body) != 0 {
			return nil, ErrInvalid
		}
	case Ping, Pong:
		if len(body) != 8 {
			return nil, ErrInvalid
		}
		p.Value = binary.BigEndian.Uint64(body)
	case Open, Data, Fin:
		if len(body) < 8 {
			return nil, ErrInvalid
		}
		p.Stream = binary.BigEndian.Uint32(body[0:4])
		p.Seq = binary.BigEndian.Uint32(body[4:8])
		data := body[8:]
		if p.Type == Data && (len(data) == 0 || len(data) > MaxData) {
			return nil, ErrInvalid
		}
		if p.Type != Data && len(data) != 0 {
			return nil, ErrInvalid
		}
		if p.Type == Open && p.Seq != 0 { // OPEN is always the first piece
			return nil, ErrInvalid
		}
		// The buffer is used again for the next packet, so make a copy.
		p.Data = append([]byte(nil), data...)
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
