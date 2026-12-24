package tunnel

import (
	"context"
	"log"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"tunnel/internal/packet"
	"tunnel/internal/stun"
)

// stunServer tells us from which address our packets arrive there.
var stunServer = "stun.cloudflare.com:3478"

// throughWorker takes the place of an address if a packet goes through the Worker and not directly.
var throughWorker netip.AddrPort

// describe says how packets get to an address.
func describe(to netip.AddrPort) string {
	if to == throughWorker {
		return "through the Worker"
	}
	return "directly, " + to.String()
}

// path sends and receives packets, directly over UDP or through the Worker. It does not know what is in
// them, except for the header.
type path struct {
	conn       *net.UDPConn
	worker     *worker // nil if the Worker is not used
	stunServer string
	question   stun.ID // the number in all questions to stunServer

	mu      sync.Mutex
	inside  netip.AddrPort // our address in the network of this computer
	outside netip.AddrPort // our address on the internet. The router uses it for our packets
}

func newPath(conn *net.UDPConn) *path {
	return &path{conn: conn, stunServer: stunServer, question: stun.NewID()}
}

// send sends a packet and returns the time right before it was sent. The time after it would be too
// late: the system can stop the program for a moment, and then the answer is there first. An error means
// that the packet did not leave this computer. This is the same as getting lost on the way.
func (p *path) send(b []byte, to netip.AddrPort) (at time.Time) {
	at = time.Now()
	if to == throughWorker {
		p.worker.send(b)
	} else {
		p.conn.WriteToUDPAddrPort(b, to)
	}
	return at
}

// findAddresses finds the two addresses where the other side may reach us directly. The answer of the STUN
// server with the outside one arrives in receive.
func (p *path) findAddresses() {
	c, err := net.Dial("udp4", p.stunServer) // this sends nothing, but the system picks our address for it
	if err != nil {
		return
	}
	c.Close()
	address := c.LocalAddr().(*net.UDPAddr).AddrPort().Addr()
	port := p.conn.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	p.mu.Lock()
	p.inside = netip.AddrPortFrom(address, port)
	p.mu.Unlock()
	// It must be sent from the same port as the packets, because the router can use another one for each.
	p.conn.WriteTo(stun.Request(p.question), c.RemoteAddr())
}

// addresses returns what findAddresses has found so far.
func (p *path) addresses() (found []netip.AddrPort) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, address := range []netip.AddrPort{p.inside, p.outside} {
		if address.IsValid() {
			found = append(found, address)
		}
	}
	return found
}

// open makes our router let in packets from an address. A router only does this after we have sent something
// there. The fourth router on the way throws this packet away, so it passes ours, but it does not arrive at the
// other side. If it did, some routers there would use another port for the packets to us, and the way would
// stay closed.
func (p *path) open(from netip.AddrPort) {
	raw, err := p.conn.SyscallConn()
	if err != nil {
		return
	}
	raw.Control(func(fd uintptr) {
		syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TTL, 4)
		syscall.Sendto(int(fd), []byte{0}, 0, &syscall.SockaddrInet4{Addr: from.Addr().As4(), Port: int(from.Port())})
		syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TTL, 64) // the normal value
	})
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

// receive keeps reading packets and passes them to handler, until conn is closed. The bytes are only valid
// until handler returns. Anybody can send a packet here, so handler must check it. A packet from the Worker
// can arrive at the same time as one over UDP.
func (p *path) receive(handler func(h packet.Header, b []byte, from netip.AddrPort)) error {
	if size := growBuffer(p.conn); size < bufferSize {
		log.Printf("the system only gives a receive buffer of %d KB, so large files are slow. See README.md", size>>10)
	}
	var otherVersion atomic.Bool
	check := func(b []byte, from netip.AddrPort) {
		h, err := packet.DecodeHeader(b)
		if err == nil {
			handler(h, b, from)
		} else if err == packet.ErrVersion && !otherVersion.Swap(true) { // only log it once
			log.Printf("the other side (%s) uses packet version %d, but this is version %d. Update both programs", describe(from), b[0], packet.Version)
		}
	}
	if p.worker != nil {
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		go p.worker.run(ctx, func(b []byte) { check(b, throughWorker) })
	}
	buf := make([]byte, packet.MaxSize+1)
	for {
		n, from, err := p.conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return err
		}
		if outside, err := stun.Parse(buf[:n], p.question); err == nil {
			p.mu.Lock()
			p.outside = outside
			p.mu.Unlock()
		} else {
			check(buf[:n], from)
		}
	}
}
