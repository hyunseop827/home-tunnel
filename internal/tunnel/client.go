package tunnel

import (
	"crypto/rand"
	"encoding/binary"
	"log"
	"net"
	"net/netip"
	"sync"
	"time"

	"tunnel/internal/packet"
)

// pingEvery is how often tunnel-mac checks the home server. Some routers forget a UDP connection that
// is quiet for 30 seconds, so this also keeps the way open.
var pingEvery = 25 * time.Second

// answerTimeout is how long a new ssh waits for the home server.
var answerTimeout = 5 * time.Second

// askEvery is the time between two tries when the home server does not answer.
const askEvery = 500 * time.Millisecond

// Client is the tunnel-mac side. It makes a session and sends TCP connections through it.
type Client struct {
	conn   *net.UDPConn
	server netip.AddrPort
	closed chan struct{} // closed when conn is closed

	mu       sync.Mutex
	session  *Session
	answer   packet.Packet // what the home server must send to answer the last question
	answered chan struct{} // closed when that answer has arrived
}

// NewClient starts to make a session with server (for example 192.168.0.10:9000).
func NewClient(server string) (*Client, error) {
	addr, err := net.ResolveUDPAddr("udp4", server)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", nil) // opens any free port
	if err != nil {
		return nil, err
	}
	a := addr.AddrPort()
	c := &Client{conn: conn, server: netip.AddrPortFrom(a.Addr().Unmap(), a.Port()), closed: make(chan struct{})}

	c.mu.Lock()
	c.connect()
	c.mu.Unlock()
	go func() {
		receive(conn, c.handle)
		close(c.closed)
	}()
	go func() {
		ticker := time.NewTicker(pingEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				c.check()
			case <-c.closed:
				return
			}
		}
	}()
	return c, nil
}

// connect starts a new session. Call it with c.mu locked.
func (c *Client) connect() {
	c.session = newSession(c.conn, randomNumber(), c.server)
	c.ask(packet.Packet{Type: packet.Hello}, packet.Packet{Type: packet.HelloOK})
}

// check asks the home server if it is still there and still knows the session.
func (c *Client) check() {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.answered:
		value := randomNumber()
		c.ask(packet.Packet{Type: packet.Ping, Value: value}, packet.Packet{Type: packet.Pong, Value: value})
	default: // the last question has no answer yet, so it is still being asked
	}
}

// randomNumber returns a number that others cannot guess.
func randomNumber() uint64 {
	var b [8]byte
	rand.Read(b[:])
	return binary.BigEndian.Uint64(b[:])
}

// ask sends question again and again until answer arrives. Call it with c.mu locked.
func (c *Client) ask(question, answer packet.Packet) {
	session, answered := c.session, make(chan struct{})
	c.answer, c.answered = answer, answered
	go func() {
		ticker := time.NewTicker(askEvery)
		defer ticker.Stop()
		for tries := 1; ; tries++ {
			session.send(question)
			select {
			case <-answered:
				if tries > 10 {
					log.Print("the home server answers again")
				}
				return
			case <-c.closed:
				return
			case <-ticker.C:
			}
			if tries == 10 {
				log.Printf("no answer from the home server (%s), still trying", c.server)
			}
		}
	}()
}

// gotAnswer stops ask. It returns false if it was already stopped. Call it with c.mu locked.
func (c *Client) gotAnswer() bool {
	select {
	case <-c.answered:
		return false
	default:
		close(c.answered)
		return true
	}
}

// handle handles packets from the home server.
func (c *Client) handle(p *packet.Packet, _ netip.AddrPort) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p.Session != c.session.id {
		return // a packet of an old session
	}

	switch p.Type {
	case packet.HelloOK, packet.Pong:
		if p.Type == c.answer.Type && p.Value == c.answer.Value && c.gotAnswer() && p.Type == packet.HelloOK {
			log.Printf("connected to the home server (%s)", c.server)
		}
	case packet.NoSession: // tunnel-server was restarted
		log.Print("the home server does not know this session, connecting again")
		c.gotAnswer()
		c.session.end()
		c.connect()
	case packet.Data, packet.Fin, packet.Ack, packet.AckAsk, packet.Reset:
		c.session.handle(p)
	}
}

// Serve waits for TCP connections and carries each one to the home server.
func (c *Client) Serve(ln *net.TCPListener) error {
	for {
		tcp, err := ln.AcceptTCP()
		if err != nil {
			return err
		}
		go c.open(tcp)
	}
}

func (c *Client) open(tcp *net.TCPConn) {
	session := c.reach()
	if session == nil {
		log.Print("no answer from the home server, closing the connection. Is tunnel-server running, and is it as new as tunnel-mac?")
		tcp.Close()
		return
	}
	st := session.newStream()
	if st == nil { // the session ended just now
		tcp.Close()
		return
	}
	log.Printf("stream %d: start", st.id)
	session.run(st, tcp, true)
}

// reach checks that the home server answers and returns the session to use. If tunnel-server was
// restarted, this is a new session. It returns nil if there is no answer in time.
func (c *Client) reach() *Session {
	c.check()
	timeout := time.After(answerTimeout)
	for {
		c.mu.Lock()
		session, answered := c.session, c.answered
		c.mu.Unlock()

		select {
		case <-answered:
		case <-timeout:
			return nil
		}

		c.mu.Lock()
		current := c.session
		c.mu.Unlock()
		if session == current {
			return session
		}
	}
}

// Close tells the home server that tunnel-mac stops, so that it ends the connections to sshd.
func (c *Client) Close() {
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	for range 3 { // there is no answer to BYE, so send it more than once in case one gets lost
		session.send(packet.Packet{Type: packet.Bye})
	}
	c.conn.Close()
}
