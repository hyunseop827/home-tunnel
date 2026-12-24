package tunnel

import (
	"fmt"
	"slices"
	"sync"
	"time"
)

const (
	firstSize = 10    // how many pieces may be on their way at the start
	minSize   = 4     // the size never gets smaller than this
	maxSize   = slots // or larger than this

	minWait = 2 * time.Millisecond  // pieces may always wait this long in a queue, or the size cannot grow
	maxWait = 15 * time.Millisecond // but not longer than this, because typing in ssh waits as well

	restAfter = time.Second // after a silence this long, start again from firstSize
)

// window decides how many pieces may be on their way at the same time. All streams of a session share
// it, because they all use the same network.
//
// If too much is on its way, the pieces wait in a queue in front of the slowest place, for example in a
// router, and the round trip time goes up. So the window looks at the round trip time and only allows a
// queue of a few milliseconds. TCP mostly goes on until the queue is full and something gets lost. Then
// a letter typed in ssh has to wait in that long queue too.
type window struct {
	mu     sync.Mutex
	size   float64  // how many pieces may be on their way
	flying int      // how many are on their way now
	line   []*share // streams that wait for room, the first one is next

	heardAt    time.Time     // when the last ACK arrived
	rtt, swing time.Duration // average round trip time, and how far it moves away from the average
	lowest     time.Duration // the lowest round trip time: there was no queue
	allowed    time.Duration // how long pieces may wait in a queue
	starting   bool          // double the size every time, until there is a queue
	overtaken  uint64        // a piece is lost when a packet that was sent this many packets later has arrived

	// What was seen since the last change of the size. It only counts pieces sent after the change.
	changedAt time.Time
	until     time.Time     // when a piece sent after this arrives, the size is changed again
	fastest   time.Duration // the lowest round trip time of the pieces that filled the window
	arrived   int
	lost      int

	// The size and the wait before half of the size was tried.
	oldSize float64
	oldWait time.Duration
}

func newWindow(now time.Time) *window {
	w := &window{heardAt: now}
	w.restart(now)
	return w
}

// forget starts again, because the packets take another way now.
func (w *window) forget() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rtt = 0
	w.restart(time.Now())
}

// restart forgets what is known about the network.
func (w *window) restart(now time.Time) {
	w.size, w.starting, w.allowed, w.overtaken = firstSize, true, maxWait, 3
	w.lowest, w.oldSize, w.arrived, w.lost = 0, 0, 0, 0
	w.look(now)
}

// look starts to watch what happens with the size that was set now.
func (w *window) look(now time.Time) {
	w.changedAt, w.fastest = now, 0
	w.arrived, w.lost = w.arrived/2, w.lost/2 // what was seen before still counts a little
}

// heard is called for every ACK. After a silence the client may be in another Wi-Fi, so start again.
// It returns what is needed to find lost pieces: overtaken and lowest.
func (w *window) heard(now time.Time) (overtaken uint64, lowest time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if now.Sub(w.heardAt) > restAfter {
		w.restart(now)
	}
	w.heardAt = now
	return w.overtaken, w.lowest
}

// measure notes the round trip time of a piece. filled tells if the window was full when it was sent.
func (w *window) measure(sentAt time.Time, filled bool, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !sentAt.After(w.changedAt) {
		return // it was sent before the size was changed, so it says nothing about the new size
	}
	rtt := now.Sub(sentAt)
	if w.rtt == 0 {
		w.rtt, w.swing = rtt, rtt/2
	} else { // TCP does the same (RFC 6298)
		w.swing = (3*w.swing + (w.rtt - rtt).Abs()) / 4
		w.rtt = (7*w.rtt + rtt) / 8
	}
	if w.lowest == 0 || rtt < w.lowest {
		w.lowest = rtt
	}
	if !filled {
		return // less was on its way than allowed, so it does not show if the size is right
	}
	if w.fastest == 0 {
		w.fastest, w.until = rtt, now
	}
	w.fastest = min(w.fastest, rtt)
	if sentAt.After(w.until) { // one round trip was watched
		w.change()
		w.look(now)
		w.wakeNext()
	}
}

// change makes the size larger or smaller.
func (w *window) change() {
	wait := w.fastest - w.lowest // even the fastest piece waited this long in a queue
	tried := w.oldSize
	w.oldSize = 0

	switch {
	case w.lost >= 5 && w.lost*50 > w.arrived+w.lost:
		// More than 2% got lost, so the queue was full. From now on only allow half of that queue.
		w.starting = false
		w.allowed = min(max(wait/2, minWait), maxWait)
		w.size *= min(w.fit(), float64(w.arrived)/float64(w.arrived+w.lost))
		w.arrived, w.lost = 0, 0
	case tried > 0 && wait > w.oldWait*3/4:
		// Only half as much was on its way, but the queue was as long as before. So others fill the
		// queue, or the way got longer. Go back, and from now on this time is the lowest one.
		w.size, w.lowest = tried, w.fastest
	case wait > w.allowed*3/2: // the queue is too long, so try half
		w.starting = false
		w.oldSize, w.oldWait = w.size, wait
		w.size /= 2
	case w.starting && wait < w.allowed/2:
		w.size *= 2
	default:
		w.starting = false
		w.size *= max(min(w.fit(), 1.25), 1)
		w.allowed = min(w.allowed*51/50, maxWait)
	}
	w.size = min(max(w.size, minSize), maxSize)
}

// fit is how many times larger the size must be to make the queue as long as allowed.
func (w *window) fit() float64 { return float64(w.lowest+w.allowed) / float64(w.fastest) }

// timeout is how long to wait for an ACK.
func (w *window) timeout() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.rtt == 0 {
		return firstTimeout
	}
	return min(max(w.rtt+4*w.swing, minTimeout), maxTimeout)
}

// String is for the log.
func (w *window) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	text := fmt.Sprintf("up to %.0f at once, round trip %v", w.size, w.rtt.Round(time.Millisecond/10))
	if w.lowest > 0 {
		text += fmt.Sprintf(", lowest %v", w.lowest.Round(time.Millisecond/10))
	}
	return text
}

// notLost is called when count pieces arrived that were taken for lost. This network mixes up the order
// more than expected, so wait for more packets from now on.
func (w *window) notLost(count int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.overtaken = min(w.overtaken*2, slots/8)
	w.lost = max(w.lost-count, 0)
	w.arrived += count
}

// wakeNext tells the first stream in line if there is room.
func (w *window) wakeNext() {
	if len(w.line) > 0 && w.flying < int(w.size) {
		select {
		case w.line[0].wake <- struct{}{}:
		default:
		}
	}
}

// share is the part of the window that one stream uses.
type share struct {
	window *window
	flying int
	filled bool // the last take filled the window
	inLine bool
	wake   chan struct{} // gets a value when there may be room again
}

func (w *window) newShare() *share { return &share{window: w, wake: make(chan struct{}, 1)} }

// take asks for room for one piece. If there is none, the stream waits in line until wake.
// A stream with nothing on its way always gets room. So typing in ssh never waits for a large file.
func (s *share) take() bool {
	w := s.window
	w.mu.Lock()
	defer w.mu.Unlock()
	room := w.flying < int(w.size)
	first := len(w.line) == 0 || w.line[0] == s
	if s.flying > 0 && !(room && first) {
		if !s.inLine {
			s.inLine = true
			w.line = append(w.line, s)
		}
		return false
	}
	s.leaveLine()
	s.flying++
	w.flying++
	s.filled = w.flying >= int(w.size)
	w.wakeNext()
	return true
}

// landed notes that a piece is not on its way any more, because it arrived or got lost.
func (s *share) landed(sentAt time.Time, arrived bool) {
	w := s.window
	w.mu.Lock()
	defer w.mu.Unlock()
	s.flying--
	w.flying--
	if sentAt.After(w.changedAt) {
		if arrived {
			w.arrived++
		} else {
			w.lost++
		}
	}
	w.wakeNext()
}

// skip leaves the line, because there is nothing to send now.
func (s *share) skip() {
	if s.inLine {
		s.window.mu.Lock()
		s.leaveLine()
		s.window.wakeNext()
		s.window.mu.Unlock()
	}
}

// close gives back everything when the stream ends.
func (s *share) close() {
	w := s.window
	w.mu.Lock()
	defer w.mu.Unlock()
	s.leaveLine()
	w.flying -= s.flying
	s.flying = 0
	w.wakeNext()
}

func (s *share) leaveLine() {
	if s.inLine {
		s.inLine = false
		w := s.window
		w.line = slices.DeleteFunc(w.line, func(other *share) bool { return other == s })
	}
}
