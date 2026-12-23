package tunnel

import (
	"bytes"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tunnel/internal/packet"
	"tunnel/internal/secure"
)

// expectNoAnswer checks that nothing arrives at conn for a while.
func expectNoAnswer(t *testing.T, conn net.Conn) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	buf := make([]byte, packet.MaxSize)
	if n, err := conn.Read(buf); err == nil {
		t.Errorf("got an answer: %x", buf[:n])
	}
}

func randomBytes(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(rand.Uint32())
	}
	return b
}

// With another key, tunnel-mac cannot connect. It does not even get an answer.
func TestOtherKey(t *testing.T) {
	var opened, answers atomic.Int32
	server := startServer(t, "127.0.0.1:0", startTCP(t, func(c *net.TCPConn) { opened.Add(1); c.Close() }))
	bridge := startBridge(t, server.address(), func(_ []byte, fromMac bool) []time.Duration {
		if !fromMac {
			answers.Add(1)
		}
		return now
	})
	addr, _ := startClientWith(t, bridge, secure.SecretKey{1, 2, 4})
	expectClosed(t, addr, "x")
	if opened.Load() != 0 || answers.Load() != 0 || len(server.current()) != 0 {
		t.Errorf("%d connections to sshd, %d answers, %d sessions", opened.Load(), answers.Load(), len(server.current()))
	}
}

// A stranger gets no answer, whatever they send, and cannot disturb a session.
func TestStranger(t *testing.T) {
	c, server, _, _ := startOpen(t, func(server string) (string, *Client) { return startClient(t, server) })
	session := server.current()[0]
	stranger, err := net.Dial("udp4", server.address())
	if err != nil {
		t.Fatal(err)
	}
	defer stranger.Close()

	for range 200 {
		stranger.Write(randomBytes(rand.IntN(packet.MaxSize)))
		for _, h := range []packet.Header{
			{Kind: packet.Hello, Session: rand.Uint64()},
			{Kind: packet.Hello, Session: session.keys.Session()},
			{Kind: packet.HelloOK, Session: session.keys.Session()},
			{Kind: packet.Encrypted, Session: rand.Uint64(), Number: 1},
			{Kind: packet.Encrypted, Session: session.keys.Session(), Number: 1 << 40},
		} {
			stranger.Write(append(h.Encode(), randomBytes(rand.IntN(100))...))
		}
	}
	hello := secure.NewHello(secure.SecretKey{}, 1, 0)
	stranger.Write(hello.Packet)
	expectNoAnswer(t, stranger)

	expectEcho(t, c, "still here")
	if session.address().String() == stranger.LocalAddr().String() {
		t.Error("the session was moved to the address of the stranger")
	}
	if n := len(server.current()); n != 1 {
		t.Errorf("tunnel-server has %d sessions", n)
	}
}

// Somebody records everything that the Mac sends, and sends it again from another address. During the
// session this must not change anything, and after it no connection to sshd may start.
func TestReplay(t *testing.T) {
	var mu sync.Mutex
	var recorded [][]byte
	var opened atomic.Int32
	target := startTCP(t, func(c *net.TCPConn) { opened.Add(1); io.Copy(c, c); c.Close() })
	server := startServer(t, "127.0.0.1:0", target)
	bridge := startBridge(t, server.address(), func(b []byte, fromMac bool) []time.Duration {
		if fromMac {
			mu.Lock()
			recorded = append(recorded, b)
			mu.Unlock()
		}
		return now
	})
	stranger, err := net.Dial("udp4", server.address())
	if err != nil {
		t.Fatal(err)
	}
	defer stranger.Close()
	sendAgain := func() {
		mu.Lock()
		defer mu.Unlock()
		for _, b := range recorded {
			stranger.Write(b)
		}
		// The only answer is the HELLO_OK. Without the secret key of the Mac it is worth nothing.
		buf := make([]byte, packet.MaxSize)
		stranger.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		for {
			n, err := stranger.Read(buf)
			if err != nil {
				return
			}
			if h, err := packet.DecodeHeader(buf[:n]); err != nil || h.Kind != packet.HelloOK {
				t.Errorf("got an answer: %x", buf[:n])
			}
		}
	}

	addr, client := startClient(t, bridge)
	c, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	expectEcho(t, c, "first")
	mac := server.current()[0].address()
	sendAgain()
	expectEcho(t, c, "still here")
	if sessions := server.current(); len(sessions) != 1 || sessions[0].address() != mac {
		t.Error("the session was changed")
	}

	client.Close()
	waitFor(t, "tunnel-server ends the session", func() bool { return len(server.current()) == 0 })
	sendAgain()
	if n := len(server.current()); n != 1 || server.current()[0].started() {
		t.Errorf("tunnel-server has %d sessions, want one that has not started", n)
	}
	waitFor(t, "tunnel-server forgets the HELLO", func() bool { return len(server.current()) == 0 })
	if n := opened.Load(); n != 1 {
		t.Errorf("connected to sshd %d times", n)
	}
}

// Nothing of what is sent through the tunnel may be readable on the way.
func TestNothingReadable(t *testing.T) {
	text := []byte("the quick brown fox")
	var packets, readable atomic.Int32
	server := startServer(t, "127.0.0.1:0", startEcho(t))
	bridge := startBridge(t, server.address(), func(b []byte, _ bool) []time.Duration {
		packets.Add(1)
		if bytes.Contains(b, text[:4]) {
			readable.Add(1)
		}
		return now
	})
	addr, _ := startClient(t, bridge)
	if err := echo(addr, bytes.Repeat(text, 1000)); err != nil {
		t.Fatal(err)
	}
	if packets.Load() < 30 || readable.Load() > 0 {
		t.Errorf("the text is readable in %d of %d packets", readable.Load(), packets.Load())
	}
}

// The start of a session must work when its packets get lost.
func TestLostHello(t *testing.T) {
	server := startServer(t, "127.0.0.1:0", startEcho(t))
	var mu sync.Mutex
	lost := map[packet.Kind]int{}
	bridge := startBridge(t, server.address(), func(b []byte, _ bool) []time.Duration {
		mu.Lock()
		defer mu.Unlock()
		if kind := packet.Kind(b[1]); lost[kind] < 1 {
			lost[kind]++
			return nil // lose the first one of each kind
		}
		return now
	})
	addr, _ := startClient(t, bridge)
	if err := echo(addr, []byte("first")); err != nil {
		t.Error(err)
	}
	started := 0
	for _, session := range server.current() {
		if session.started() {
			started++
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if started != 1 || len(lost) != 3 {
		t.Errorf("tunnel-server has %d sessions, lost %v", started, lost)
	}
}

// Somebody on the way answers the first HELLO before tunnel-server does. They do not have the key, so
// tunnel-mac must not believe them, and it must still connect to the right one.
func TestFakeAnswer(t *testing.T) {
	for what, content := range map[string][]byte{
		"zeros":     make([]byte, 49),
		"random":    randomBytes(49),
		"too short": {1},
	} {
		t.Run(what, func(t *testing.T) {
			server := startServer(t, "127.0.0.1:0", startEcho(t))
			front := listenUDP(t)
			home := netip.MustParseAddrPort(server.address())
			var mac netip.AddrPort
			var faked bool
			go (&path{conn: front}).receive(func(h packet.Header, b []byte, from netip.AddrPort) {
				switch {
				case from == home:
					front.WriteToUDPAddrPort(b, mac)
				case !faked:
					mac, faked = from, true
					fake := packet.Header{Kind: packet.HelloOK, Session: h.Session}
					front.WriteToUDPAddrPort(append(fake.Encode(), content...), mac)
					front.WriteToUDPAddrPort(b, home)
				default:
					front.WriteToUDPAddrPort(b, home)
				}
			})
			addr, _ := startClient(t, front.LocalAddr().String())
			if err := echo(addr, []byte("first")); err != nil {
				t.Error(err)
			}
		})
	}
}

// If tunnel-server still knows the session and only the PONG does not arrive, the connections must go on.
func TestLostPong(t *testing.T) {
	var losing atomic.Bool
	var hellos atomic.Int32
	c, server, _, _ := startOpen(t, func(server string) (string, *Client) {
		return startClient(t, startBridge(t, server, func(b []byte, fromMac bool) []time.Duration {
			if packet.Kind(b[1]) == packet.HelloOK {
				hellos.Add(1)
			} else if losing.Load() && !fromMac {
				return nil
			}
			return now
		}))
	})
	hellos.Store(0)
	losing.Store(true)
	waitFor(t, "tunnel-mac asks for a new session", func() bool { return hellos.Load() >= 2 })
	losing.Store(false)
	expectEcho(t, c, "still here")
	started := 0
	for _, session := range server.current() {
		if session.started() {
			started++
		}
	}
	if started != 1 {
		t.Errorf("tunnel-server has %d sessions", started)
	}
}

// Only the PONG for the last PING counts. An older one says nothing about now.
func TestOldPong(t *testing.T) {
	c := &Client{ping: 5, answered: make(chan struct{})}
	answered := func() bool {
		select {
		case <-c.answered:
			return true
		default:
			return false
		}
	}
	c.gotPong(4)
	if answered() {
		t.Error("an old PONG was accepted")
	}
	c.gotPong(5)
	c.gotPong(5) // it can arrive twice
	if !answered() {
		t.Error("the right PONG was not accepted")
	}
}

// A packet that was sent before the Mac moved can arrive after the first one from the new place. It must
// not change the address back.
func TestLatePacket(t *testing.T) {
	home, cafe := netip.MustParseAddrPort("10.0.0.1:1"), netip.MustParseAddrPort("10.0.0.2:2")
	s := newSession(nil, nil, home)
	for _, p := range []struct {
		number     uint64
		from, want netip.AddrPort
	}{{5, home, home}, {7, cafe, cafe}, {6, home, cafe}, {8, home, home}} {
		s.heard(&packet.Packet{Number: p.number}, p.from)
		if got := s.address(); got != p.want {
			t.Errorf("after number %d the address is %v, want %v", p.number, got, p.want)
		}
	}
}

// When nothing gets lost, starting must not wait for a second try.
func TestQuickStart(t *testing.T) {
	server := startServer(t, "127.0.0.1:0", startEcho(t))
	start := time.Now()
	addr, _ := startClient(t, server.address())
	if err := echo(addr, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > askEvery*8/10 {
		t.Errorf("the first connection took %v", took)
	}
}

// When tunnel-server restarts while ssh is open, the connection is lost. tunnel-mac must notice it
// soon after the next letter is typed, and not leave ssh waiting.
func TestRestartWhileOpen(t *testing.T) {
	pingEvery = time.Hour // only typing may show it
	defer func() { pingEvery = 300 * time.Millisecond }()
	c, first, _, _ := startOpen(t, func(server string) (string, *Client) { return startClient(t, server) })
	first.path.conn.Close()
	startServer(t, first.address(), startEcho(t))

	start := time.Now()
	c.SetDeadline(start.Add(4 * time.Second))
	io.WriteString(c, "x")
	if n, err := c.Read(make([]byte, 1)); n > 0 || err == nil {
		t.Errorf("got %d bytes from a connection that is gone", n)
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Error("the connection did not end")
	}
	t.Logf("it ended after %v", time.Since(start).Round(time.Millisecond))
}
