package tunnel

import (
	"slices"
	"time"

	"tunnel/internal/packet"
)

// window is the number of pieces that can be sent without an ACK. In step 2 it sends one and waits.
const window = 1

const (
	firstTimeout = time.Second            // how long to wait for an ACK when the round trip time is not known yet
	minTimeout   = 200 * time.Millisecond // wait at least this long, even on a fast network
	maxTimeout   = 3 * time.Second        // do not wait longer than this, even on a slow network

	askWhenFull = 500 * time.Millisecond // time between two ACK_ASK when the other side is full
)

// askWhenQuiet is the normal time between two ACK_ASK. It checks if the other side still knows the stream.
var askWhenQuiet = time.Minute

// sender has the rules of the sending side. It keeps what it sent and sends it again if the ACK is late.
// It does not use the network or the clock itself, so it can be tested alone.
type sender struct {
	window  int
	next    uint32    // seq for the next piece
	limit   uint32    // do not send this seq or later ones yet. The other side sets it in an ACK
	waiting []*piece  // sent, but there is no ACK yet
	ended   bool      // everything up to FIN was sent
	asked   time.Time // when the last ACK_ASK was sent
	resent  int       // how many times something was sent again

	timeout    time.Duration // how long to wait for an ACK. It follows the round trip time
	rtt, swing time.Duration // average round trip time, and how far it moves away from the average
}

// piece is one piece that waits for an ACK.
type piece struct {
	packet  packet.Packet
	sentAt  time.Time
	timeout time.Duration // send it again if there is no ACK after this time
	again   bool          // it was sent more than once
}

func newSender(window int, limit uint32, now time.Time) *sender {
	return &sender{window: window, limit: limit, asked: now, timeout: firstTimeout}
}

// ready tells if a new piece can be sent.
func (s *sender) ready() bool {
	return !s.ended && len(s.waiting) < s.window && s.next < s.limit
}

// finished tells if the other side has everything up to FIN.
func (s *sender) finished() bool { return s.ended && len(s.waiting) == 0 }

// add gives a new piece a number and keeps it. Then send the packet that it returns.
func (s *sender) add(p packet.Packet, now time.Time) packet.Packet {
	p.Seq = s.next
	s.next++
	s.ended = p.Type == packet.Fin
	s.waiting = append(s.waiting, &piece{packet: p, sentAt: now, timeout: s.timeout})
	return p
}

// ack removes the pieces that the other side says it has.
func (s *sender) ack(p *packet.Packet, now time.Time) {
	s.limit = max(s.limit, p.Limit) // ACKs can arrive in the wrong order too, so only trust a larger value

	var left []*piece
	for _, w := range s.waiting {
		seq := w.packet.Seq
		if seq >= p.Next && !slices.Contains(p.Got, seq) {
			left = append(left, w)
			continue
		}
		// If a piece was sent again, nobody knows which one was answered. So do not measure its time.
		if !w.again {
			s.measure(now.Sub(w.sentAt))
		}
	}
	s.waiting = left
}

// measure sets the waiting time from a new round trip time. TCP does the same (RFC 6298).
func (s *sender) measure(rtt time.Duration) {
	if s.rtt == 0 {
		s.rtt, s.swing = rtt, rtt/2
	} else {
		s.swing = (3*s.swing + (s.rtt - rtt).Abs()) / 4
		s.rtt = (7*s.rtt + rtt) / 8
	}
	s.timeout = min(max(s.rtt+4*s.swing, minTimeout), maxTimeout)
}

// due returns the packets that must be sent now: pieces with a late ACK, and ACK_ASK.
func (s *sender) due(now time.Time) []packet.Packet {
	var out []packet.Packet
	for _, w := range s.waiting {
		if now.Sub(w.sentAt) < w.timeout {
			continue
		}
		w.sentAt, w.again = now, true
		w.timeout = min(w.timeout*2, maxTimeout) // if it gets lost again, wait longer
		s.resent++
		out = append(out, w.packet)
	}
	if s.untilAsk(now) <= 0 {
		s.asked = now
		out = append(out, packet.Packet{Type: packet.AckAsk})
	}
	return out
}

// sleep is the time left until due must be called again.
func (s *sender) sleep(now time.Time) time.Duration {
	left := s.untilAsk(now)
	for _, w := range s.waiting {
		left = min(left, w.timeout-now.Sub(w.sentAt))
	}
	return left
}

// untilAsk is the time left until the next ACK_ASK.
func (s *sender) untilAsk(now time.Time) time.Duration {
	every := askWhenQuiet
	if len(s.waiting) > 0 {
		return every // sending a piece again already checks the other side, so do not ask as well
	}
	if !s.ended && s.next >= s.limit {
		every = askWhenFull
	}
	return every - now.Sub(s.asked)
}
