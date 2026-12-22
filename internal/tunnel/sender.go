package tunnel

import (
	"slices"
	"time"

	"tunnel/internal/packet"
)

const (
	firstTimeout = time.Second           // how long to wait for an ACK when the round trip time is not known yet
	minTimeout   = 50 * time.Millisecond // wait at least this long, even on a fast network
	maxTimeout   = 3 * time.Second       // do not wait longer than this, even on a slow network

	askWhenFull = 500 * time.Millisecond // time between two ACK_ASK when the other side is full
)

// askWhenQuiet is the normal time between two ACK_ASK. It checks if the other side still knows the stream.
var askWhenQuiet = time.Minute

// sender has the rules of the sending side. It keeps what it sent and sends it again if it got lost.
// It does not use the network or the clock itself, so it can be tested alone.
type sender struct {
	share   *share    // room in the window
	next    uint32    // seq for the next piece
	limit   uint32    // do not send this seq or later ones yet. The other side sets it in an ACK
	line    []*piece  // wait for room in the window: lost pieces first, then new ones
	waiting []*piece  // sent, but there is no ACK yet. Smallest seq first
	ended   bool      // there is nothing after FIN
	asked   time.Time // when the last ACK_ASK was sent
	resent  int       // how many times something was sent again

	since time.Time // waiting for an ACK since then
	tries int       // how many times it waited too long
}

// piece is one piece that has no ACK yet.
type piece struct {
	packet packet.Packet
	number uint64 // packet number of the last time it was sent
	sentAt time.Time
	filled bool // the window was full after it was sent
	lost   bool // it got lost and is in line again
	again  bool // it got lost and was sent again
}

func newSender(share *share, limit uint32, now time.Time) *sender {
	return &sender{share: share, limit: limit, asked: now}
}

// finished tells if the other side has everything up to FIN.
func (s *sender) finished() bool { return s.ended && len(s.line) == 0 && len(s.waiting) == 0 }

// add gives a new piece a seq and puts it in line.
func (s *sender) add(p packet.Packet) {
	p.Seq = s.next
	s.next++
	s.ended = p.Type == packet.Fin
	s.line = append(s.line, &piece{packet: p})
}

// take returns the piece to send now, or nil if there is nothing to send or no room for it.
// After sending it, call sent.
func (s *sender) take() *piece {
	if len(s.line) == 0 || s.line[0].packet.Seq >= s.limit {
		s.share.skip()
		return nil
	}
	if !s.share.take() {
		return nil
	}
	w := s.line[0]
	w.filled = s.share.filled
	s.line = s.line[1:]
	if w.lost {
		w.lost, w.again = false, true
		s.resent++
	} else {
		s.waiting = append(s.waiting, w)
	}
	return w
}

// sent notes the packet number and the time after a piece was sent.
func (s *sender) sent(w *piece, number uint64, now time.Time) {
	w.number, w.sentAt = number, now
	if s.share.flying == 1 {
		s.since = now
	}
}

// ack removes the pieces that the other side says it has, and finds the ones that got lost.
func (s *sender) ack(p *packet.Packet, now time.Time) {
	s.limit = max(s.limit, p.Limit) // ACKs can arrive in the wrong order too, so only trust a larger value

	var lost []*piece
	var newest *piece // the ACK is the answer to this one
	notLost := 0
	s.share.window.heard(now)
	overtaken, lowest := s.share.window.limits()
	rows, all := p.Got, len(p.Got) < packet.MaxGot // if the list is full, there may be more rows
	left := s.waiting[:0]
	for _, w := range s.waiting {
		seq := w.packet.Seq
		for len(rows) > 0 && rows[0].End <= seq {
			rows = rows[1:]
		}
		switch {
		case seq < p.Next || len(rows) > 0 && rows[0].First <= seq: // it arrived
			s.since, s.tries = now, 0
			if w.number == p.Newest {
				newest = w
			}
			if w.lost || w.again && now.Sub(w.sentAt) < lowest { // too early for an answer to the second one
				notLost++
			}
			if w.lost {
				s.line = slices.DeleteFunc(s.line, func(l *piece) bool { return l == w })
			} else {
				s.share.landed(w.sentAt, true)
			}
			continue
		case !w.lost && w.number+overtaken <= p.Newest && (all || len(rows) > 0):
			w.lost = true
			lost = append(lost, w)
			s.share.landed(w.sentAt, false)
		}
		left = append(left, w)
	}
	clear(s.waiting[len(left):])
	s.waiting = left
	s.line = append(lost, s.line...)
	if notLost > 0 {
		s.share.window.notLost(notLost)
	}
	if newest != nil {
		s.share.window.measure(newest.sentAt, newest.filled, now)
	}
}

// late returns a piece to send again because there was no ACK for too long. It does not need room.
// The answer to it also tells which other pieces got lost. After sending it, call sent.
func (s *sender) late(now time.Time) *piece {
	if s.share.flying == 0 || s.untilLate(now) > 0 {
		return nil
	}
	s.since = now
	s.tries++
	s.resent++
	w := s.waiting[slices.IndexFunc(s.waiting, func(w *piece) bool { return !w.lost })]
	w.filled = false // hardly anything is on its way any more
	return w
}

// untilLate is the time left until late returns a piece.
func (s *sender) untilLate(now time.Time) time.Duration {
	timeout := s.share.window.timeout()
	for range min(s.tries, 10) { // if there is still no ACK, wait longer
		timeout *= 2
	}
	return min(timeout, maxTimeout) - now.Sub(s.since)
}

// mustAsk tells if ACK_ASK must be sent now.
func (s *sender) mustAsk(now time.Time) bool {
	if s.untilAsk(now) > 0 {
		return false
	}
	s.asked = now
	return true
}

// untilAsk is the time left until the next ACK_ASK.
func (s *sender) untilAsk(now time.Time) time.Duration {
	every := askWhenQuiet
	if len(s.waiting) > 0 {
		return every // sending a piece again already checks the other side, so do not ask as well
	}
	if len(s.line) > 0 { // the limit stops it
		every = askWhenFull
	}
	return every - now.Sub(s.asked)
}

// sleep is the time left until late or mustAsk must be called again.
func (s *sender) sleep(now time.Time) time.Duration {
	left := s.untilAsk(now)
	if s.share.flying > 0 {
		left = min(left, s.untilLate(now))
	}
	return left
}
