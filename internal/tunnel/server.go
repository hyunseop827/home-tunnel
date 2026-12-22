package tunnel

import (
	"log"
	"net"
	"net/netip"
	"sync"
	"time"

	"tunnel/internal/packet"
)

// forgetAfter is how long a session is kept when nothing arrives from the Mac. It is this long so that
// ssh still works in the morning when the lid of the Mac was closed for the night.
var forgetAfter = 24 * time.Hour

// Server is the tunnel-server side. It passes connections that arrive over UDP to target (sshd).
type Server struct {
	conn   *net.UDPConn
	target string // where to connect. This is never read from a packet

	mu       sync.Mutex
	sessions map[uint64]*Session
}

// NewServer waits for UDP on listen. When a connection arrives, it connects to target.
func NewServer(listen, target string) (*Server, error) {
	addr, err := net.ResolveUDPAddr("udp4", listen)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return nil, err
	}
	return &Server{conn: conn, target: target, sessions: make(map[uint64]*Session)}, nil
}

func (s *Server) Serve() error { return receive(s.conn, s.handle) }

func (s *Server) handle(p *packet.Packet, from netip.AddrPort) {
	s.mu.Lock()
	session := s.sessions[p.Session]
	if session == nil && p.Type == packet.Hello {
		session = newSession(s.conn, p.Session, from)
		session.forget = time.AfterFunc(forgetAfter, func() { s.end(session, "the Mac was quiet for too long") })
		s.sessions[p.Session] = session
		log.Printf("new session (%s)", from)
	}
	s.mu.Unlock()

	if session == nil {
		if p.Type != packet.Bye {
			reply := packet.Packet{Type: packet.NoSession, Session: p.Session}
			s.conn.WriteToUDPAddrPort(reply.Encode(), from)
		}
		return
	}
	session.forget.Reset(forgetAfter) // the Mac is still there, so start counting again
	session.heard(p, from)

	switch p.Type {
	case packet.Hello:
		session.send(packet.Packet{Type: packet.HelloOK})
	case packet.Ping:
		session.send(packet.Packet{Type: packet.Pong, Value: p.Value})
	case packet.Bye:
		s.end(session, "tunnel-mac was stopped")
	case packet.Open:
		if st := session.addStream(p.Stream); st != nil {
			go s.open(session, st)
		}
		session.handle(p) // OPEN is a piece too (seq 0), so it needs an ACK
	case packet.Data, packet.Fin, packet.Ack, packet.AckAsk, packet.Reset:
		session.handle(p)
	}
}

// end forgets a session and closes its connections to sshd.
func (s *Server) end(session *Session, why string) {
	s.mu.Lock()
	delete(s.sessions, session.id)
	s.mu.Unlock()
	session.forget.Stop()
	session.end()
	log.Printf("session ended: %s", why)
}

// open connects to sshd and passes the data on. Packets that arrive meanwhile wait in st.in.
func (s *Server) open(session *Session, st *stream) {
	tcp, err := net.DialTimeout("tcp", s.target, 5*time.Second)
	if err != nil {
		log.Printf("stream %d: cannot connect to %s: %v", st.id, s.target, err)
		session.send(packet.Packet{Type: packet.Reset, Stream: st.id, Reason: packet.ReasonDialFailed})
		session.removeStream(st)
		return
	}
	log.Printf("stream %d: connected to %s", st.id, s.target)
	session.run(st, tcp.(*net.TCPConn), false)
}
