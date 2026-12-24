package tunnel

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"tunnel/internal/packet"
	"tunnel/internal/secure"
)

// pingEvery is how often tunnel-client checks the home server. Some routers forget a UDP connection that
// is quiet for 30 seconds, so this also keeps the way open.
var pingEvery = 25 * time.Second

// answerTimeout is how long a new ssh waits for the home server.
var answerTimeout = 5 * time.Second

const (
	askEvery   = 500 * time.Millisecond // time between two tries when the home server does not answer
	helloAfter = 2                      // after this many tries, also ask for a new session, and also through the Worker

	lookOften  = 6  // look for a direct way every 0.5 seconds this many times
	lookSeldom = 60 // and after that every 30 seconds
)

// Client is the tunnel-client side. It makes a session and sends TCP connections through it.
type Client struct {
	path   *path
	secret secure.SecretKey
	start  netip.AddrPort // the first way to the home server. This one is used again when no other one works
	closed chan struct{}  // closed when path is closed

	mu       sync.Mutex
	session  *Session      // nil until the home server has answered for the first time
	hello    *secure.Hello // a HELLO that has no answer yet, or nil
	ping     uint64        // the value in the last PING
	answered chan struct{} // closed when the PONG with this value has arrived
	looked   int           // how many times it could look for a direct way since the last one
}

// NewClient starts to make a session with the home server. They meet at the Worker with the address worker.
// If server is not empty (for example 192.168.0.10:9000), it connects there and does not use the Worker.
// secret is the key of this computer.
func NewClient(server, worker string, secret secure.SecretKey) (*Client, error) {
	conn, err := net.ListenUDP("udp4", nil) // opens any free port
	if err != nil {
		return nil, err
	}
	c := &Client{path: newPath(conn), secret: secret, closed: make(chan struct{})}
	if server == "" {
		c.path.worker = newWorker(worker, secret.Public().Room(), "client")
		go c.path.findAddresses()
	} else {
		address, err := net.ResolveUDPAddr("udp4", server)
		if err != nil {
			return nil, err
		}
		c.start = netip.AddrPortFrom(address.AddrPort().Addr().Unmap(), uint16(address.Port))
	}

	c.mu.Lock()
	c.ask()
	c.mu.Unlock()
	go func() {
		c.path.receive(c.handle)
		close(c.closed)
	}()
	ping, look := time.NewTicker(pingEvery), time.NewTicker(askEvery)
	go func() {
		defer ping.Stop()
		defer look.Stop()
		for {
			select {
			case <-ping.C:
				c.check()
			case <-look.C:
				c.mu.Lock()
				c.look()
				c.mu.Unlock()
			case <-c.closed:
				return
			}
		}
	}()
	return c, nil
}

// check asks the home server if it is still there and still knows the session.
func (c *Client) check() {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.answered:
		c.ask()
	default: // the last PING has no answer yet, so it is still being asked
	}
}

// randomNumber returns a number that others cannot guess.
func randomNumber() uint64 {
	var b [8]byte
	rand.Read(b[:])
	return binary.BigEndian.Uint64(b[:])
}

// ask sends a PING again and again until the PONG arrives. Call it with c.mu locked.
func (c *Client) ask() {
	answered := make(chan struct{})
	c.ping, c.answered = randomNumber(), answered
	go func() {
		ticker := time.NewTicker(askEvery)
		defer ticker.Stop()
		for tries := 1; ; tries++ {
			c.try(tries > helloAfter)
			select {
			case <-answered:
				return
			case <-c.closed:
				return
			case <-ticker.C:
			}
		}
	}()
}

// try sends the PING once. If there is no session yet, or if tunnel-server may have lost it, it also
// sends a HELLO. A tunnel-server that has lost the session cannot say so, because it has lost the keys too.
// It may also be the way that does not work any more, so then it tries the first way as well.
func (c *Client) try(lost bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ways := []netip.AddrPort{c.start}
	var old uint64
	if c.session != nil {
		old = c.session.keys.Session
		if now := c.session.address(); now != c.start && lost {
			ways = append(ways, now)
		} else {
			ways[0] = now
		}
	}
	if c.hello == nil && (c.session == nil || lost) {
		c.hello = secure.NewHello(c.secret, randomNumber(), old)
	}
	for _, way := range ways {
		if c.session != nil {
			c.session.sendTo(packet.Packet{Type: packet.Ping, Value: c.ping}, way)
		}
		if c.hello != nil {
			c.path.send(c.hello.Packet, way)
		}
	}
	if lost {
		c.looked = 0 // the computer may be in another Wi-Fi now
	}
	if c.path.worker != nil {
		go c.path.worker.check()
	}
}

// look looks for a direct way while the packets go through the Worker. It tells the home server where this
// computer may be reached, and tunnel-server answers with its own addresses. Call it with c.mu locked.
func (c *Client) look() {
	if c.session == nil || c.session.address() != throughWorker {
		c.looked = 0
		return
	}
	c.looked++
	if c.looked > lookOften && c.looked%lookSeldom != 0 {
		return
	}
	c.session.send(packet.Packet{Type: packet.Addresses, Addresses: c.path.addresses()})
	go c.path.findAddresses() // for the next time. They change when the computer is in another Wi-Fi
}

// handle handles packets from the home server.
func (c *Client) handle(h packet.Header, b []byte, from netip.AddrPort) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case h.Kind == packet.HelloOK && c.hello != nil && h.Session == c.hello.Session:
		c.connect(b, from)

	case h.Kind == packet.Encrypted && c.session != nil && h.Session == c.session.keys.Session:
		p := c.session.open(h, b)
		if p == nil {
			return
		}
		switch p.Type {
		case packet.Pong:
			c.gotPong(p.Value, from)
		case packet.Addresses:
			if c.session.address() == throughWorker {
				for _, address := range p.Addresses { // if one of them answers, gotPong uses it
					c.session.sendTo(packet.Packet{Type: packet.Ping, Value: c.ping}, address)
				}
			}
		case packet.Data, packet.Fin, packet.Ack, packet.AckAsk, packet.Reset:
			c.session.handle(p)
		}
	}
}

// connect reads the HELLO_OK. If tunnel-server does not know the old session any more, it starts to use the
// new one. Call it with c.mu locked.
func (c *Client) connect(helloOK []byte, from netip.AddrPort) {
	keys, known, err := c.hello.Finish(helloOK)
	c.hello = nil // it is used up. If there still is no PONG, try makes a new one
	if err != nil || known {
		return
	}
	if c.session != nil {
		c.session.end()
	}
	c.session = newSession(c.path, keys, from)
	c.session.check = c.check
	c.session.send(packet.Packet{Type: packet.Ping, Value: c.ping}) // the session only counts after this
	c.looked = 0
	c.look()
}

// gotPong handles a PONG. The first one for the last PING shows which way works now, and stops ask. After
// that, only a direct way can take the place of the Worker. Call it with c.mu locked.
func (c *Client) gotPong(value uint64, from netip.AddrPort) {
	if value != c.ping {
		return
	}
	now := c.session.address()
	select {
	case <-c.answered:
		if now != throughWorker {
			return
		}
	default:
		c.hello = nil
		close(c.answered)
	}
	if from != now {
		c.session.mu.Lock()
		c.session.move(from)
		c.session.mu.Unlock()
		c.session.send(packet.Packet{Type: packet.Ping, Value: c.ping}) // now tunnel-server uses this way too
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
	if c.Reach() != nil {
		tcp.Close()
		return
	}
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	st := session.newStream()
	if st == nil { // the session ended just now
		tcp.Close()
		return
	}
	session.run(st, tcp, true)
}

// Reach waits until the home server answers. If tunnel-server was restarted, there is a new session after
// this. It returns an error if there is no answer in time.
func (c *Client) Reach() error {
	c.check()
	c.mu.Lock()
	answered := c.answered
	c.mu.Unlock()
	select {
	case <-answered:
		return nil
	case <-time.After(answerTimeout):
		return errors.New("no answer from the home server")
	}
}

// Way waits a moment for a direct way and tells how the packets get to the home server now. If there only is
// the Worker, tunnel-client goes on looking for a direct way.
func (c *Client) Way() string {
	for range 100 {
		c.mu.Lock()
		now := c.session.address()
		c.mu.Unlock()
		if now != throughWorker {
			return describe(now)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return describe(throughWorker)
}

// Close tells the home server that tunnel-client stops, so that it ends the connections to sshd.
func (c *Client) Close() {
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	if session != nil {
		for range 3 { // there is no answer to BYE, so send it more than once in case one gets lost
			session.send(packet.Packet{Type: packet.Bye})
		}
		if session.address() == throughWorker {
			c.path.worker.check() // its answer comes after the packets have arrived
		}
	}
	c.path.conn.Close()
}
