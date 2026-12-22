package tunnel

import (
	"io"
	"log"
	"net"
	"sync"
	"time"

	"tunnel/internal/packet"
)

// lingerTime is how long a stream is remembered after it ended.
var lingerTime = 30 * time.Second

// stream is one TCP connection. Every ssh window and every scp is one stream.
type stream struct {
	id   uint32
	in   chan *packet.Packet // packets from the other side wait here
	done chan struct{}       // closed when the stream must end right away
	once sync.Once
}

func (st *stream) stop() { st.once.Do(func() { close(st.done) }) }

func (st *stream) stopped() bool {
	select {
	case <-st.done:
		return true
	default:
		return false
	}
}

// run handles one stream from start to end. opener is true on the side that opened it (tunnel-mac).
//
//	TCP ─ readTCP ──▶ sender ───▶ UDP
//	TCP ◀─ writeTCP ─ receiver ◀─ UDP
//
// Only this function changes sender and receiver, so several goroutines cannot touch them at once.
func (s *Session) run(st *stream, tcp *net.TCPConn, opener bool) {
	defer s.removeStream(st)
	out, in := newSender(window, slots, time.Now()), newReceiver(slots)

	fromTCP := make(chan []byte)
	toTCP := make(chan *packet.Packet)
	go s.readTCP(st, tcp, fromTCP)
	go s.writeTCP(st, tcp, toTCP)

	send := func(p packet.Packet) {
		p.Stream = st.id
		s.send(p)
	}
	if opener {
		send(out.add(packet.Packet{Type: packet.Open}, time.Now()))
	}

	timer := time.NewTimer(0)
	for !st.stopped() && !(out.finished() && in.ended) {
		// select does one thing that is ready. If a channel is nil, it is never chosen.
		var read chan []byte
		if out.ready() { // the next piece is only read after the ACK for the one before
			read = fromTCP
		}
		var write chan *packet.Packet
		var first *packet.Packet
		if len(in.queue) > 0 {
			write, first = toTCP, in.queue[0]
		}
		timer.Reset(out.sleep(time.Now()))

		select {
		case data, ok := <-read:
			p := packet.Packet{Type: packet.Data, Data: data}
			if !ok { // TCP has nothing more to send
				p.Type = packet.Fin
			}
			send(out.add(p, time.Now()))

		case write <- first:
			if in.pop() {
				send(in.ack())
			}

		case p := <-st.in:
			switch p.Type {
			case packet.Ack:
				out.ack(p, time.Now())
			case packet.AckAsk:
				send(in.ack())
			default: // OPEN, DATA, FIN
				in.add(p)
				send(in.ack())
			}

		case <-timer.C:
			for _, p := range out.due(time.Now()) {
				if DropPercent > 0 && p.Type != packet.AckAsk {
					log.Printf("stream %d: no ACK for seq %d, sending it again", st.id, p.Seq)
				}
				send(p)
			}

		case <-st.done:
		}
	}
	close(toTCP)
	tcp.Close()
	log.Printf("stream %d: end (%d pieces sent, %d times sent again)", st.id, out.next, out.resent)

	// If our last ACK got lost, the other side sends FIN again. Remember the stream for a while to answer.
	forget := time.After(lingerTime)
	for !st.stopped() {
		select {
		case p := <-st.in:
			if p.Type != packet.Ack {
				send(in.ack())
			}
		case <-forget:
			return
		case <-st.done:
		}
	}
}

// readTCP reads from TCP and passes it on in pieces. It closes fromTCP at the end.
func (s *Session) readTCP(st *stream, tcp *net.TCPConn, fromTCP chan<- []byte) {
	for {
		buf := make([]byte, packet.MaxData) // a new one for each piece, because it may be sent again
		n, err := tcp.Read(buf)
		if n > 0 {
			select {
			case fromTCP <- buf[:n]:
			case <-st.done:
				return
			}
		}
		if err == io.EOF {
			close(fromTCP)
			return
		}
		if err != nil {
			s.fail(st)
			return
		}
	}
}

// writeTCP writes the pieces to TCP. They are already in the right order.
func (s *Session) writeTCP(st *stream, tcp *net.TCPConn, toTCP <-chan *packet.Packet) {
	for p := range toTCP {
		switch p.Type {
		case packet.Data:
			if _, err := tcp.Write(p.Data); err != nil {
				s.fail(st)
				return
			}
		case packet.Fin: // the other side has nothing more to send
			tcp.CloseWrite()
			return
		}
	}
}

// fail tells the other side about a problem with TCP and ends the stream.
func (s *Session) fail(st *stream) {
	if st.stopped() {
		return // the stream has already ended, so there is nothing to tell
	}
	s.send(packet.Packet{Type: packet.Reset, Stream: st.id, Reason: packet.ReasonTCPError})
	st.stop()
}
