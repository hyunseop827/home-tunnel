// Package tunnel carries TCP connections in UDP packets.
//
//	sender.go    rules of the sending side: number, keep, send again
//	receiver.go  rules of the receiving side: put in order, make ACKs
//	window.go    how much may be on its way at the same time
//	stream.go    one stream: connects TCP, sender and receiver
//	session.go   one session and the streams in it
//	client.go    the part that tunnel-mac uses
//	server.go    the part that tunnel-server uses
package tunnel

import (
	"errors"
	"log"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"tunnel/internal/packet"
)

// DropPercent is for tests. It is how many of 100 packets to drop on purpose.
// It is only set once, when the program starts.
var DropPercent = 0

// Session is one session between the Mac and the home server. It can have many TCP connections.
type Session struct {
	id      uint64
	conn    *net.UDPConn
	failing atomic.Bool // the last packet could not be sent
	forget  *time.Timer // ends the session when the Mac was quiet for too long (only in tunnel-server)
	window  *window     // how much may be on its way at the same time

	mu         sync.Mutex         // stops several goroutines from changing the values below at the same time
	peer       netip.AddrPort     // where to send packets
	number     uint64             // the last packet number that was used
	newest     uint64             // the highest packet number that arrived
	streams    map[uint32]*stream // streams that ended stay as nil
	lastStream uint32             // the last stream number that newStream used
	ended      bool
}

func newSession(conn *net.UDPConn, id uint64, peer netip.AddrPort) *Session {
	return &Session{id: id, conn: conn, peer: peer, window: newWindow(time.Now()), streams: make(map[uint32]*stream)}
}

// send fills in the session number and the packet number and sends the packet over UDP.
// It returns the packet number and the time right before it was sent. The time after it would be too
// late: the system can stop the program for a moment, and then the answer is there first.
func (s *Session) send(p packet.Packet) (number uint64, at time.Time) {
	s.mu.Lock()
	s.number++
	p.Session, p.Number = s.id, s.number
	peer := s.peer
	s.mu.Unlock()

	b := p.Encode()
	at = time.Now()
	if rand.IntN(100) < DropPercent {
		return p.Number, at // test: act as if it was sent. The same as getting lost on the internet
	}
	_, err := s.conn.WriteToUDPAddrPort(b, peer)
	switch {
	case err == nil:
		s.failing.Store(false)
	case errors.Is(err, syscall.ENOBUFS):
		// The queue of the Mac itself is full. This is the same as getting lost on the way.
	case !s.failing.Swap(true): // without Wi-Fi every packet fails, so only log the first one
		log.Printf("cannot send UDP: %v", err)
	}
	return p.Number, at
}

// heard notes where a packet came from. The Mac can move to another Wi-Fi in the middle of a session,
// so the answers always go to where its newest packet came from.
func (s *Session) heard(p *packet.Packet, from netip.AddrPort) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Number <= s.newest {
		return // an older packet that arrives late must not change it back
	}
	s.newest = p.Number
	if s.peer != from {
		log.Printf("the Mac is now at %s", from)
		s.peer = from
	}
}

// newStream adds a stream with the next free number. Only tunnel-mac opens streams.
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

// bufferSize is how many bytes may wait in the system until the program reads them. Wi-Fi hands over up to
// a few hundred packets at the same moment, and what does not fit is lost.
const bufferSize = 4 << 20

// growBuffer asks the system for bufferSize and returns what it really gives.
func growBuffer(conn *net.UDPConn) (size int) {
	conn.SetReadBuffer(bufferSize)
	if raw, err := conn.SyscallConn(); err == nil {
		raw.Control(func(fd uintptr) {
			size, _ = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF)
		})
	}
	return size
}

// receive keeps reading UDP packets and passes the ones that follow the rules to handler.
func receive(conn *net.UDPConn, handler func(*packet.Packet, netip.AddrPort)) error {
	if size := growBuffer(conn); size < bufferSize {
		log.Printf("the system only gives a receive buffer of %d KB, so large files are slow. See README.md", size>>10)
	}
	otherVersion := false
	buf := make([]byte, packet.MaxSize+1)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return err
		}
		p, err := packet.Decode(buf[:n])
		if err == nil {
			handler(p, from)
		} else if err == packet.ErrVersion && !otherVersion {
			otherVersion = true // only log it once
			log.Printf("%s uses packet version %d, but this is version %d. Update both programs", from, buf[0], packet.Version)
		}
	}
}
