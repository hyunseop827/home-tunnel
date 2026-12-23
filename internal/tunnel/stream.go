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
	out, in := newSender(s.window.newShare(), slots, time.Now()), newReceiver(slots)

	fromTCP := make(chan []byte)
	toTCP := make(chan *packet.Packet)
	go s.readTCP(st, tcp, fromTCP)
	go s.writeTCP(st, tcp, toTCP)

	send := func(p packet.Packet) (number uint64, at time.Time) {
		p.Stream = st.id
		return s.send(p)
	}
	if opener {
		out.add(packet.Packet{Type: packet.Open})
	}

	timer := time.NewTimer(0)
	for !st.stopped() && !(out.finished() && in.ended) {
		for w := out.take(); w != nil; w = out.take() {
			number, at := send(w.packet)
			out.sent(w, number, at)
		}

		// select does one thing that is ready. If a channel is nil, it is never chosen.
		var read chan []byte
		if len(out.line) == 0 && !out.ended { // the next piece is only read after the one before was sent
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
			if ok {
				out.add(packet.Packet{Type: packet.Data, Data: data})
			} else { // TCP has nothing more to send
				out.add(packet.Packet{Type: packet.Fin})
			}

		case write <- first:
			if in.pop() {
				send(in.ack())
			}

		case p := <-st.in:
			// Many pieces can arrive at once. One ACK is enough for all of them.
			answer := false
			for more := len(st.in); p != nil; more-- {
				switch p.Type {
				case packet.Ack:
					out.ack(p, time.Now())
				case packet.AckAsk:
					answer = true
				default: // OPEN, DATA, FIN
					in.add(p)
					answer = true
				}
				p = nil
				if more > 0 {
					p = <-st.in
				}
			}
			if answer {
				send(in.ack())
			}

		case <-out.share.wake: // there may be room in the window now

		case <-timer.C:
			now := time.Now()
			if w := out.late(now); w != nil {
				if s.check != nil {
					s.check() // maybe tunnel-server was restarted
				}
				if DropPercent > 0 {
					log.Printf("stream %d: no ACK for seq %d, sending it again", st.id, w.packet.Seq)
				}
				number, at := send(w.packet)
				out.sent(w, number, at)
			}
			if out.mustAsk(now) {
				send(packet.Packet{Type: packet.AckAsk})
			}

		case <-st.done:
		}
	}
	out.share.close()
	close(toTCP)
	tcp.Close()
	log.Printf("stream %d: end (%d pieces sent, %d times sent again, %v)", st.id, out.next, out.resent, s.window)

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
