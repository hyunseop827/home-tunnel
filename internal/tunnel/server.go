package tunnel

import (
	"bytes"
	"log"
	"net"
	"net/netip"
	"sync"
	"time"

	"tunnel/internal/packet"
	"tunnel/internal/secure"
)

// forgetAfter is how long a session is kept when nothing arrives from the client. It is this long so that
// ssh still works in the morning when the lid of the client was closed for the night.
var forgetAfter = 24 * time.Hour

// startTimeout is how long a new session is kept when nothing arrives after the HELLO. Somebody could have
// recorded the HELLO and sent it again, or only know the public key of the client.
var startTimeout = 10 * time.Second

// Server is the tunnel-server side. It passes connections that arrive over UDP to target (sshd).
type Server struct {
	path   *path
	client secure.PublicKey // only the client with this key can connect
	target string           // where to connect. This is never read from a packet

	mu       sync.Mutex
	sessions map[uint64]*Session
	warnedAt time.Time // when the last HELLO with another key was logged
}

// NewServer waits for the client on listen (UDP) and at the Worker with the address worker, if it is not empty.
// When a connection from the client arrives, it connects to target.
func NewServer(listen, target, worker string, client secure.PublicKey) (*Server, error) {
	addr, err := net.ResolveUDPAddr("udp4", listen)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return nil, err
	}
	path := newPath(conn)
	if worker != "" {
		path.worker = newWorker(worker, client.Room(), "server")
	}
	return &Server{path: path, client: client, target: target, sessions: make(map[uint64]*Session)}, nil
}

func (s *Server) Serve() error { return s.path.receive(s.handle) }

// handle handles packets from the client. If a packet is not from the client, there is no answer. So a
// stranger does not even find out that there is a tunnel.
func (s *Server) handle(h packet.Header, b []byte, from netip.AddrPort) {
	if h.Kind == packet.Hello {
		s.hello(h, b, from)
		return
	}
	s.mu.Lock()
	session := s.sessions[h.Session]
	s.mu.Unlock()
	if session == nil {
		return
	}
	p := session.open(h, b)
	if p == nil {
		return
	}
	session.forget.Reset(forgetAfter) // the client is still there, so start counting again
	session.heard(p, from)

	switch p.Type {
	case packet.Ping: // it shows if a way works, so the answer takes the same one
		session.sendTo(packet.Packet{Type: packet.Pong, Value: p.Value}, from)
	case packet.Addresses: // now the client can try our addresses, and our router lets it in
		for _, address := range p.Addresses {
			s.path.open(address)
		}
		session.sendTo(packet.Packet{Type: packet.Addresses, Addresses: s.path.addresses()}, from)
		go s.path.findAddresses() // for the next time
	case packet.Bye:
		s.end(session, "tunnel-client was stopped")
	case packet.Open:
		if st := session.addStream(p.Stream); st != nil {
			go s.open(session, st)
		}
		session.handle(p) // OPEN is a piece too (seq 0), so it needs an ACK
	case packet.Data, packet.Fin, packet.Ack, packet.AckAsk, packet.Reset:
		session.handle(p)
	}
}

// hello answers a HELLO, if the other side knows the public key of the client. The first encrypted packet
// then shows if it really is the client.
func (s *Server) hello(h packet.Header, b []byte, from netip.AddrPort) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[h.Session]
	if session == nil {
		known := func(old uint64) bool { return s.sessions[old] != nil }
		helloOK, keys, err := secure.Answer(s.client, h, b, known)
		if err != nil {
			if time.Since(s.warnedAt) > time.Minute { // or strangers could fill the log
				s.warnedAt = time.Now()
				log.Printf("refused a client (%s), its key is not registered", describe(from))
			}
			return
		}
		session = newSession(s.path, keys, from)
		session.hello, session.helloOK = bytes.Clone(b), helloOK
		session.forget = time.AfterFunc(startTimeout, func() { s.end(session, "the client was quiet for too long") })
		s.sessions[h.Session] = session
		if from == throughWorker {
			go s.path.findAddresses() // the client asks for them next
		}
	}
	if bytes.Equal(b, session.hello) { // the same HELLO always gets the same answer
		s.path.send(session.helloOK, from)
	}
}

// end forgets a session and closes its connections to sshd.
func (s *Server) end(session *Session, why string) {
	s.mu.Lock()
	delete(s.sessions, session.keys.Session)
	s.mu.Unlock()
	session.forget.Stop()
	session.end()
	if session.started() {
		log.Printf("session ended: %s", why)
	}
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
