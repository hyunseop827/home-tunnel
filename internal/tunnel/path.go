package tunnel

import (
	"errors"
	"log"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync/atomic"
	"syscall"
	"time"

	"tunnel/internal/packet"
)

// DropPercent is for tests. It is how many of 100 packets to drop on purpose.
// It is only set once, when the program starts.
var DropPercent = 0

// path sends and receives UDP packets. It does not know what is in them, except for the header.
type path struct {
	conn    *net.UDPConn
	failing atomic.Bool // the last packet could not be sent
}

// send sends a packet and returns the time right before it was sent. The time after it would be too
// late: the system can stop the program for a moment, and then the answer is there first.
func (p *path) send(b []byte, to netip.AddrPort) (at time.Time) {
	at = time.Now()
	if rand.IntN(100) < DropPercent {
		return at // test: act as if it was sent. The same as getting lost on the internet
	}
	_, err := p.conn.WriteToUDPAddrPort(b, to)
	switch {
	case err == nil:
		p.failing.Store(false)
	case errors.Is(err, syscall.ENOBUFS):
		// The queue of the Mac itself is full. This is the same as getting lost on the way.
	case !p.failing.Swap(true): // without Wi-Fi every packet fails, so only log the first one
		log.Printf("cannot send UDP: %v", err)
	}
	return at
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

// receive keeps reading UDP packets and passes them to handler. The bytes are only valid until handler
// returns. Anybody can send a packet here, so handler must check it.
func (p *path) receive(handler func(h packet.Header, b []byte, from netip.AddrPort)) error {
	if size := growBuffer(p.conn); size < bufferSize {
		log.Printf("the system only gives a receive buffer of %d KB, so large files are slow. See README.md", size>>10)
	}
	otherVersion := false
	buf := make([]byte, packet.MaxSize+1)
	for {
		n, from, err := p.conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return err
		}
		h, err := packet.DecodeHeader(buf[:n])
		if err == nil {
			handler(h, buf[:n], from)
		} else if err == packet.ErrVersion && !otherVersion {
			otherVersion = true // only log it once
			log.Printf("%s uses packet version %d, but this is version %d. Update both programs", from, buf[0], packet.Version)
		}
	}
}
