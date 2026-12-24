package tunnel

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tunnel/internal/packet"
	"tunnel/internal/secure"
)

// testKey is the secret key of the client in all tests.
var testKey = secure.SecretKey{1, 2, 3}

// Make the waiting times shorter so that the tests end quickly.
func init() {
	lingerTime = time.Second
	startTimeout = 1250 * time.Millisecond // tunnel-client tries every 500 ms, so this must not end at the same moment
	askWhenQuiet = 500 * time.Millisecond
	pingEvery = 300 * time.Millisecond
	answerTimeout = 2 * time.Second
	forgetAfter = 2 * time.Second
	stunServer = "" // no test may ask the real one
}

// startTCP is a server to use instead of sshd. It calls handle for every connection.
func startTCP(t *testing.T, handle func(*net.TCPConn)) string {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handle(c.(*net.TCPConn))
		}
	}()
	return ln.Addr().String()
}

// startEcho is a server that sends back what it receives.
func startEcho(t *testing.T) string {
	return startTCP(t, func(c *net.TCPConn) { io.Copy(c, c); c.Close() })
}

func startServer(t *testing.T, listen, target string) *Server {
	return startServerWith(t, listen, target, "")
}

func startServerWith(t *testing.T, listen, target, worker string) *Server {
	s, err := NewServer(listen, target, worker, testKey.Public())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.path.conn.Close() })
	go s.Serve()
	return s
}

func (s *Server) address() string { return s.path.conn.LocalAddr().String() }

// startClient waits for TCP like tunnel-client does and returns its address.
func startClient(t *testing.T, server string) (string, *Client) {
	return startClientWith(t, server, "", testKey)
}

func startClientWith(t *testing.T, server, worker string, key secure.SecretKey) (string, *Client) {
	c, err := NewClient(server, worker, key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close(); c.Close() })
	go c.Serve(ln)
	return ln.Addr().String(), c
}

// listenUDP opens a free UDP port.
func listenUDP(t *testing.T) *net.UDPConn {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// dial opens a connection and closes it at the end of the test.
func dial(t *testing.T, network, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// now is a plan for startBridge that delivers every packet right away.
var now = []time.Duration{0}

// startBridge is a bridge between the two programs. For each packet it asks plan when to deliver it.
// An empty list means that the packet is lost, and two times mean that it is delivered twice.
func startBridge(t *testing.T, server string, plan func(b []byte, fromClient bool) []time.Duration) string {
	conn := listenUDP(t)
	home := netip.MustParseAddrPort(server)
	go func() {
		var client netip.AddrPort
		buf := make([]byte, 2000)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			to := client
			if from != home {
				client, to = from, home
			}
			b := bytes.Clone(buf[:n])
			for _, delay := range plan(b, from != home) {
				time.AfterFunc(delay, func() { conn.WriteToUDPAddrPort(b, to) })
			}
		}
	}()
	return conn.LocalAddr().String()
}

// echo checks that what was sent comes back unchanged.
func echo(addr string, msg []byte) error {
	c, err := net.Dial("tcp4", addr)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	go func() {
		c.Write(msg)
		c.(*net.TCPConn).CloseWrite()
	}()
	got, err := io.ReadAll(c)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, msg) {
		return fmt.Errorf("sent %d bytes, but the %d bytes that came back are different", len(msg), len(got))
	}
	return nil
}

func echoMany(t *testing.T, addr string, count, size int) {
	var wg sync.WaitGroup
	for i := range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			msg := bytes.Repeat([]byte(fmt.Sprintf("stream %d ", i)), size/10)
			if err := echo(addr, msg); err != nil {
				t.Errorf("stream %d: %v", i, err)
			}
		}()
	}
	wg.Wait()
}

// waitFor waits up to 5 seconds until done returns true.
func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 250 {
		if done() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("still waiting for this after 5 seconds: %s", what)
}

// current returns the sessions that tunnel-server has now.
func (s *Server) current() []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Collect(maps.Values(s.sessions))
}

// current returns the session that tunnel-client has now.
func (c *Client) current() *Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

// streamCount returns how many streams are open or not forgotten yet.
func (s *Session) streamCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, st := range s.streams {
		if st != nil {
			count++
		}
	}
	return count
}

// empty tells if nothing is on its way and no stream waits for room.
func (w *window) empty() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flying == 0 && len(w.line) == 0
}

// expectNoStreams checks that streams that ended are removed on both sides after a while, and that they
// have given back their room in the window.
func expectNoStreams(t *testing.T, server *Server, client *Client) {
	t.Helper()
	waitFor(t, "tunnel-client removes its streams", func() bool { return client.current().streamCount() == 0 })
	waitFor(t, "tunnel-server removes its streams", func() bool {
		return !slices.ContainsFunc(server.current(), func(s *Session) bool { return s.streamCount() > 0 })
	})
	for _, session := range append(server.current(), client.current()) {
		if !session.window.empty() {
			t.Error("all streams have ended, but the window is not empty")
		}
	}
}

// Many connections at the same time must not get mixed up, and must be removed at the end.
func TestManyConnections(t *testing.T) {
	server := startServer(t, "127.0.0.1:0", startEcho(t))
	addr, client := startClient(t, server.address())
	echoMany(t, addr, 20, 100_000)
	expectNoStreams(t, server, client)
}

// Even if packets are lost, mixed up or delivered twice, the same data must arrive.
func TestBadNetwork(t *testing.T) {
	server := startServer(t, "127.0.0.1:0", startEcho(t))
	var dropped, doubled atomic.Int32
	bridge := startBridge(t, server.address(), func([]byte, bool) []time.Duration {
		late := func() time.Duration { return time.Duration(rand.IntN(10)) * time.Millisecond }
		switch n := rand.IntN(100); {
		case n < 10:
			dropped.Add(1)
			return nil
		case n < 20:
			doubled.Add(1)
			return []time.Duration{late(), late()}
		default:
			return []time.Duration{late()}
		}
	})
	addr, client := startClient(t, bridge)
	echoMany(t, addr, 10, 4_000)
	t.Logf("%d packets lost, %d delivered twice", dropped.Load(), doubled.Load())
	if dropped.Load() == 0 || doubled.Load() == 0 {
		t.Error("the network was not bad, so this did not test anything")
	}
	expectNoStreams(t, server, client)
}

// The time of a packet must be from right before it was sent. If it is from after that, a round trip can
// look much shorter than it was.
func TestSendTime(t *testing.T) {
	p := &path{conn: listenUDP(t)}
	early := 0
	for range 1000 {
		start := time.Now()
		at := p.send(make([]byte, packet.MaxSize), p.conn.LocalAddr().(*net.UDPAddr).AddrPort())
		if at.Sub(start) < time.Since(at) { // the system needs most of the time
			early++
		}
	}
	if early < 500 {
		t.Errorf("only %d of 1000 times were from before sending", early)
	}
}

// If a connection is cut in the middle of a large file, the others must go on.
func TestCutFile(t *testing.T) {
	var count atomic.Int32
	target := startTCP(t, func(c *net.TCPConn) {
		if count.Add(1) == 1 {
			io.CopyN(io.Discard, c, 3_000_000)
			c.SetLinger(0) // end with an error, not in the normal way
		} else {
			io.Copy(c, c)
		}
		c.Close()
	})
	server := startServer(t, "127.0.0.1:0", target)
	addr, client := startClient(t, server.address())

	c := dial(t, "tcp4", addr)
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if n, err := io.Copy(c, bytes.NewReader(make([]byte, 100_000_000))); err == nil || n < 1_000_000 {
		t.Errorf("sent %d bytes until: %v", n, err)
	}
	echoMany(t, addr, 3, 1_000_000)
	expectNoStreams(t, server, client)
}

// Even if the message that the connection ended (RESET) gets lost, the client side must not stay open.
func TestLostReset(t *testing.T) {
	target := startTCP(t, func(c *net.TCPConn) {
		c.Read(make([]byte, 1))
		c.SetLinger(0) // end with an error, not in the normal way
		c.Close()
	})
	server := startServer(t, "127.0.0.1:0", target)
	reset := packet.Packet{Type: packet.Reset}
	size := packet.HeaderSize + len(reset.Encode()) + tagSize // no other packet has this size
	var lost atomic.Bool
	bridge := startBridge(t, server.address(), func(b []byte, _ bool) []time.Duration {
		if len(b) == size && lost.CompareAndSwap(false, true) {
			return nil // only lose the first RESET
		}
		return now
	})
	addr, _ := startClient(t, bridge)

	expectClosed(t, dial(t, "tcp4", addr), "x")
	if !lost.Load() {
		t.Error("no RESET was lost, so this did not test anything")
	}
}

// expectClosed sends msg and checks that the connection ends within 3 seconds, without an answer.
func expectClosed(t *testing.T, c net.Conn, msg string) {
	t.Helper()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	io.WriteString(c, msg)
	_, err := c.Read(make([]byte, 1))
	if ne, ok := err.(net.Error); err == nil || (ok && ne.Timeout()) {
		t.Errorf("the connection did not end: %v", err)
	}
}

// If it cannot connect to sshd, it must end right away and not wait.
func TestTargetDown(t *testing.T) {
	ln, _ := net.Listen("tcp4", "127.0.0.1:0")
	closed := ln.Addr().String()
	ln.Close()

	server := startServer(t, "127.0.0.1:0", closed)
	addr, _ := startClient(t, server.address())
	expectClosed(t, dial(t, "tcp4", addr), "")
}

// fakeClient sends packets that are made by hand, also ones that tunnel-client would never send.
type fakeClient struct {
	conn net.Conn
	keys *secure.Keys
}

func startFakeClient(t *testing.T, server *Server) *fakeClient {
	m := &fakeClient{conn: dial(t, "udp4", server.address())}
	hello := secure.NewHello(testKey, randomNumber(), 0)
	m.conn.Write(hello.Packet)
	var err error
	if m.keys, _, err = hello.Finish(m.read(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *fakeClient) send(p packet.Packet) {
	_, b := m.keys.Seal(p.Encode())
	m.conn.Write(b)
}

// read returns the next packet from tunnel-server. If nothing arrives in time, it is only an empty header.
func (m *fakeClient) read(wait time.Duration) []byte {
	m.conn.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, packet.MaxSize)
	n, _ := m.conn.Read(buf)
	return buf[:max(n, packet.HeaderSize)]
}

// Even if the same OPEN arrives several times, it must connect to sshd only once. This also goes for
// an OPEN that arrives after the stream has ended.
func TestOpenOnce(t *testing.T) {
	var opened atomic.Int32
	target := startTCP(t, func(c *net.TCPConn) { opened.Add(1); io.Copy(io.Discard, c); c.Close() })
	server := startServer(t, "127.0.0.1:0", target)
	client := startFakeClient(t, server)
	ask := func(p packet.Packet, want packet.Type) {
		t.Helper()
		client.send(p)
		b := client.read(2 * time.Second)
		h, _ := packet.DecodeHeader(b)
		content, err := client.keys.Open(h, b)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := packet.Decode(content); got == nil || got.Type != want {
			t.Fatalf("sent type %d and got %+v, want type %d", p.Type, got, want)
		}
	}

	ask(packet.Packet{Type: packet.Open, Stream: 1}, packet.Ack)
	ask(packet.Packet{Type: packet.Open, Stream: 1}, packet.Ack)
	client.send(packet.Packet{Type: packet.Reset, Stream: 1})
	waitFor(t, "tunnel-server ends the stream", func() bool { return server.current()[0].streamCount() == 0 })
	ask(packet.Packet{Type: packet.Open, Stream: 1}, packet.Reset)
	time.Sleep(100 * time.Millisecond)
	if n := opened.Load(); n != 1 {
		t.Errorf("connected to sshd %d times", n)
	}
}

// When tunnel-server restarts, tunnel-client must connect again by itself. Even the first ssh must work.
func TestServerRestart(t *testing.T) {
	target := startEcho(t)
	first := startServer(t, "127.0.0.1:0", target)
	listen := first.address()
	addr, _ := startClient(t, listen)
	if err := echo(addr, []byte("first")); err != nil {
		t.Fatal(err)
	}

	first.path.conn.Close()
	startServer(t, listen, target)
	if err := echo(addr, []byte("again")); err != nil {
		t.Errorf("cannot connect after the restart: %v", err)
	}
}

// If the home server does not answer at all, ssh must end and not wait forever.
func TestServerOff(t *testing.T) {
	server := startServer(t, "127.0.0.1:0", startEcho(t))
	addr, _ := startClient(t, server.address())
	if err := echo(addr, []byte("first")); err != nil {
		t.Fatal(err)
	}
	server.path.conn.Close()
	expectClosed(t, dial(t, "tcp4", addr), "x")
}

// startOpen connects through the tunnel and returns the connection, after it has worked once.
// ended is closed when the connection to "sshd" on the other side has ended. If way is not nil, tunnel-client
// does not send to the server itself, but to the address that way returns.
func startOpen(t *testing.T, way func(server string) string) (c net.Conn, s *Server, m *Client, ended chan struct{}) {
	ended = make(chan struct{})
	target := startTCP(t, func(c *net.TCPConn) { io.Copy(c, c); c.Close(); close(ended) })
	s = startServer(t, "127.0.0.1:0", target)
	to := s.address()
	if way != nil {
		to = way(to)
	}
	addr, m := startClient(t, to)
	c = dial(t, "tcp4", addr)
	expectEcho(t, c, "first")
	return c, s, m, ended
}

// expectEcho checks that an open connection still works.
func expectEcho(t *testing.T, c net.Conn, msg string) {
	t.Helper()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, msg)
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil || string(got) != msg {
		t.Fatalf("sent %q, got %q (%v)", msg, got, err)
	}
}

func expectEnded(t *testing.T, ended chan struct{}, within time.Duration) {
	t.Helper()
	select {
	case <-ended:
	case <-time.After(within):
		t.Errorf("the connection to sshd did not end within %v", within)
	}
}

// When tunnel-client is stopped, tunnel-server must end its connections to sshd right away.
func TestStopClient(t *testing.T) {
	_, server, client, ended := startOpen(t, nil)
	client.Close()
	expectEnded(t, ended, time.Second)
	waitFor(t, "tunnel-server forgets the session", func() bool { return len(server.current()) == 0 })
}

// If the client is gone without a word, tunnel-server must end the session after a while. If it is only
// quiet for a shorter time, like with the lid closed, the same connection must go on.
func TestSleep(t *testing.T) {
	var asleep atomic.Bool
	c, server, _, ended := startOpen(t, func(server string) string {
		return startBridge(t, server, func([]byte, bool) []time.Duration {
			if asleep.Load() {
				return nil
			}
			return now
		})
	})

	asleep.Store(true)
	time.Sleep(forgetAfter / 2)
	asleep.Store(false)
	expectEcho(t, c, "good morning")
	time.Sleep(forgetAfter * 2 / 3) // by now the session is older than forgetAfter, but the client is awake
	expectEcho(t, c, "still here")

	asleep.Store(true)
	expectEnded(t, ended, forgetAfter+time.Second)
	waitFor(t, "tunnel-server forgets the session", func() bool { return len(server.current()) == 0 })
}

// When the client moves to another Wi-Fi, its address changes. The same connection must go on.
func TestNewAddress(t *testing.T) {
	// tunnel-client sends to front. From there it goes to tunnel-server, first from before and later from after.
	front, before, after := listenUDP(t), listenUDP(t), listenUDP(t)
	var moved atomic.Bool
	var client atomic.Pointer[netip.AddrPort]

	c, _, _, _ := startOpen(t, func(server string) string {
		home := netip.MustParseAddrPort(server)
		go (&path{conn: front}).receive(func(_ packet.Header, b []byte, from netip.AddrPort) {
			client.Store(&from)
			if moved.Load() {
				after.WriteToUDPAddrPort(b, home)
			} else {
				before.WriteToUDPAddrPort(b, home)
			}
		})
		go (&path{conn: before}).receive(func(_ packet.Header, b []byte, _ netip.AddrPort) {
			if !moved.Load() { // later nobody is at the old address any more
				front.WriteToUDPAddrPort(b, *client.Load())
			}
		})
		go (&path{conn: after}).receive(func(_ packet.Header, b []byte, _ netip.AddrPort) {
			front.WriteToUDPAddrPort(b, *client.Load())
		})
		return front.LocalAddr().String()
	})
	moved.Store(true)
	expectEcho(t, c, "moved")
}
