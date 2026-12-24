// Package tunnel carries TCP connections in UDP packets.
//
//	sender.go    rules of the sending side: number, keep, send again
//	receiver.go  rules of the receiving side: put in order, make ACKs
//	window.go    how much may be on its way at the same time
//	stream.go    one stream: connects TCP, sender and receiver
//	session.go   one session and the streams in it
//	path.go      sends and receives packets, directly or through the Worker
//	worker.go    the connection to the Worker
//	client.go    the part that tunnel-client uses
//	server.go    the part that tunnel-server uses
package tunnel

import (
	"log"
	"net/netip"
	"sync"
	"time"

	"tunnel/internal/packet"
	"tunnel/internal/secure"
)

// Session is one session between the client and the home server. It can have many TCP connections.
type Session struct {
	path   *path
	keys   *secure.Keys
	window *window // how much may be on its way at the same time

	check func() // asks if tunnel-server still knows the session (only in tunnel-client)

	hello, helloOK []byte      // how the session started (only in tunnel-server)
	forget         *time.Timer // ends the session when the client was quiet for too long (only in tunnel-server)

	mu         sync.Mutex         // stops several goroutines from changing the values below at the same time
	peer       netip.AddrPort     // where to send packets, or throughWorker
	newest     uint64             // the highest packet number that arrived (only in tunnel-server)
	streams    map[uint32]*stream // streams that ended stay as nil
	lastStream uint32             // the last stream number that newStream used
	ended      bool
}

func newSession(path *path, keys *secure.Keys, peer netip.AddrPort) *Session {
	return &Session{path: path, keys: keys, peer: peer, window: newWindow(time.Now()), streams: make(map[uint32]*stream)}
}

// send encrypts a packet and sends it. It returns the packet number and the time right before it was sent.
func (s *Session) send(p packet.Packet) (number uint64, at time.Time) {
	return s.sendTo(p, s.address())
}

// sendTo sends a packet to another address than the normal one, to find out if this way works.
func (s *Session) sendTo(p packet.Packet, to netip.AddrPort) (number uint64, at time.Time) {
	number, b := s.keys.Seal(p.Encode())
	return number, s.path.send(b, to)
}

// address returns where the other side is.
func (s *Session) address() netip.AddrPort {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peer
}

// move sends everything to peer from now on. Call it with s.mu locked.
func (s *Session) move(peer netip.AddrPort) {
	if s.peer != peer {
		s.peer = peer
		s.window.forget() // what is known about the old way says nothing about this one
	}
}

// open decrypts a packet. It returns nil if the packet is not from the other side, arrived before or does
// not follow the rules.
func (s *Session) open(h packet.Header, b []byte) *packet.Packet {
	content, err := s.keys.Open(h, b)
	if err != nil {
		return nil
	}
	p, err := packet.Decode(content)
	if err != nil {
		return nil
	}
	p.Number = h.Number
	return p
}

// heard notes where a packet came from. The client can move to another Wi-Fi or find a direct way in the
// middle of a session, so the answers always go to where its newest packet came from.
func (s *Session) heard(p *packet.Packet, from netip.AddrPort) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Number <= s.newest {
		return // an older packet that arrives late must not change it back
	}
	if s.newest == 0 {
		log.Printf("new session (%s)", describe(from))
	} else if s.peer != from {
		log.Printf("the client now takes another way (%s)", describe(from))
	}
	s.newest = p.Number
	s.move(from)
}

// started tells if a packet has arrived that only the client can make. A HELLO is not enough. Somebody could
// have recorded it and sent it again, or only know the public key of the client.
func (s *Session) started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.newest > 0
}

// newStream adds a stream with the next free number. Only tunnel-client opens streams.
func (s *Session) newStream() *stream {
	s.mu.Lock()
	s.lastStream++
	id := s.lastStream
	s.mu.Unlock()
	return s.addStream(id)
}

// addStream adds a new stream. It returns nil if the number was used before or the session has ended.
func (s *Session) addStream(id uint32) *stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, used := s.streams[id]; used || s.ended {
		return nil
	}
	st := &stream{id: id, in: make(chan *packet.Packet, slots), done: make(chan struct{})}
	s.streams[id] = st
	return st
}

// removeStream forgets a stream. Its number stays as nil, so that a late OPEN cannot open it again.
func (s *Session) removeStream(st *stream) {
	st.stop()
	s.mu.Lock()
	s.streams[st.id] = nil
	s.mu.Unlock()
}

// end closes all streams. No new ones can be added after it.
func (s *Session) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	for _, st := range s.streams {
		if st != nil {
			st.stop()
		}
	}
}

// handle passes a packet to the stream that it belongs to.
func (s *Session) handle(p *packet.Packet) {
	s.mu.Lock()
	st, known := s.streams[p.Stream]
	s.mu.Unlock()

	switch {
	case !known:
		// The OPEN got lost or is still on its way. Ignore this until the other side sends OPEN again.
	case st == nil && p.Type == packet.Reset:
		// Do not answer a RESET with a RESET. The two sides would never stop.
	case st == nil: // the stream has already ended
		s.send(packet.Packet{Type: packet.Reset, Stream: p.Stream, Reason: packet.ReasonUnknownStream})
	case p.Type == packet.Reset:
		log.Printf("stream %d: the other side closed it (reason %d)", p.Stream, p.Reason)
		st.stop()
	default:
		select {
		case st.in <- p:
		default: // too much is waiting, so drop it. Without an ACK the other side sends it again
		}
	}
}
