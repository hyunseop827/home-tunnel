package tunnel

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"tunnel/internal/packet"
)

func random(n *fakeNetwork, size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(n.rnd.Uint32())
	}
	return b
}

// Even if packets are lost, mixed up or arrive twice, the same data must arrive.
func TestRules(t *testing.T) {
	for _, loss := range []float64{0, 0.1, 0.4} {
		for _, slots := range []uint32{8, 2048} { // with 8, the slots are often full
			for _, slow := range []int{0, 1} {
				t.Run(fmt.Sprintf("loss %v, %d slots, slow %d", loss, slots, slow), func(t *testing.T) {
					t.Parallel()
					for seed := range uint64(10) {
						if err := carry(seed, loss, slots, slow); err != nil {
							t.Errorf("seed %d: %v", seed, err)
						}
					}
				})
			}
		}
	}
}

// carry sends data in both directions at once.
func carry(seed uint64, loss float64, slots uint32, slow int) error {
	n := &fakeNetwork{rate: 1e6, delay: 15 * time.Millisecond, queue: 50 * time.Millisecond, loss: loss, mix: 30 * time.Millisecond, twice: 0.05}
	n.start(seed)
	sides := n.newStream(slots)
	sides[0].toSend, sides[1].toSend = random(n, 200_000), random(n, 100_000)
	want := [2][]byte{sides[1].toSend, sides[0].toSend}
	for _, s := range sides {
		if s.slow = slow; slow > 0 {
			var read func()
			read = func() { s.read(slow); n.after(5*time.Millisecond, read) }
			read()
		}
	}

	tooMany := 0
	took := n.run(time.Hour, func() bool {
		finished := true
		for _, s := range sides {
			kept := len(s.in.queue)
			for _, p := range s.in.early {
				if p != nil {
					kept++
				}
			}
			tooMany = max(tooMany, kept-int(slots))
			finished = finished && s.out.finished() && s.in.ended
		}
		return finished
	})
	if took == time.Hour {
		return fmt.Errorf("not done after an hour")
	}
	if tooMany > 0 {
		return fmt.Errorf("there are %d slots, but it kept %d pieces more", slots, tooMany)
	}
	for i, s := range sides {
		if !bytes.Equal(s.got, want[i]) {
			return fmt.Errorf("side %d received something different (%d bytes, want %d bytes)", i, len(s.got), len(want[i]))
		}
		if w := n.windows[i]; w.flying != 0 || len(w.line) != 0 {
			return fmt.Errorf("side %d is done, but the window still has %d pieces on their way", i, w.flying)
		}
	}
	return nil
}

// Without an answer the waiting time must double each time, but not go over 3 seconds.
func TestResendTimes(t *testing.T) {
	start := time.Unix(0, 0)
	s := newSender(newWindow(start).newShare(), slots, start)
	s.add(packet.Packet{Type: packet.Data, Data: []byte("ls")})
	s.sent(s.take(), 1, start)

	var times []time.Duration
	for now := start; len(times) < 5; now = now.Add(s.sleep(now)) {
		if w := s.late(now); w != nil {
			times = append(times, now.Sub(start))
			s.sent(w, uint64(len(times)+1), now)
		}
	}
	want := []time.Duration{1 * time.Second, 3 * time.Second, 6 * time.Second, 9 * time.Second, 12 * time.Second}
	if fmt.Sprint(times) != fmt.Sprint(want) {
		t.Errorf("sent again at %v, want %v", times, want)
	}
}

// The other side can send strange or old packets. They must not change what is already known.
func TestReceiver(t *testing.T) {
	r := newReceiver(8)
	r.add(&packet.Packet{Type: packet.Data, Seq: 2, Number: 7})
	r.add(&packet.Packet{Type: packet.Data, Seq: 8, Number: 8}) // there is no slot for it
	r.add(&packet.Packet{Type: packet.Data, Seq: 5, Number: 6}) // sent earlier, but arrives last
	got := r.ack()
	want := packet.Packet{Type: packet.Ack, Next: 0, Limit: 8, Newest: 8, Got: []packet.Row{{First: 2, End: 3}, {First: 5, End: 6}}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

	for _, seq := range []uint32{0, 1, 3, 4, 6, 7} { // now all slots are full
		r.add(&packet.Packet{Type: packet.Data, Seq: seq, Number: 9})
	}
	r.ack()
	for free := 1; free <= 4; free++ {
		if tell := r.pop(); tell != (free == 4) {
			t.Errorf("%d of 8 slots are free, tell the other side: %v", free, tell)
		}
	}
}

// A piece is lost when one that was sent three packets later has arrived. If the lost one arrives after
// all, it must not be sent again.
func TestOvertaken(t *testing.T) {
	now := time.Unix(0, 0)
	w := newWindow(now)
	s := newSender(w.newShare(), 100, now)
	for number := range uint64(4) {
		s.add(packet.Packet{Type: packet.Data, Data: []byte("x")})
		s.sent(s.take(), number+1, now)
	}

	s.ack(&packet.Packet{Type: packet.Ack, Next: 0, Limit: 100, Newest: 3, Got: []packet.Row{{First: 1, End: 3}}}, now)
	if len(s.line) != 0 {
		t.Error("the newest one was only sent two packets later, but the first one is already lost")
	}
	s.ack(&packet.Packet{Type: packet.Ack, Next: 0, Limit: 90, Newest: 4, Got: []packet.Row{{First: 1, End: 4}}}, now)
	if len(s.line) != 1 || w.flying != 0 {
		t.Errorf("%d lost pieces and %d on their way, want 1 and 0", len(s.line), w.flying)
	}
	s.ack(&packet.Packet{Type: packet.Ack, Next: 4, Limit: 90, Newest: 4}, now)
	if len(s.line) != 0 || len(s.waiting) != 0 || w.flying != 0 {
		t.Errorf("everything has arrived, but there is something left: %+v", s)
	}
	if s.limit != 100 {
		t.Errorf("the limit went back to %d", s.limit)
	}
}

// All streams share one window. Typing always gets room, the others take turns.
func TestShares(t *testing.T) {
	w := newWindow(time.Unix(0, 0))
	file, other, ssh := w.newShare(), w.newShare(), w.newShare()
	for file.take() {
	}
	if file.flying != firstSize {
		t.Fatalf("%d pieces are on their way, want %d", file.flying, firstSize)
	}
	file.skip() // it has nothing more to send, so it does not wait in line
	if !ssh.take() || ssh.take() {
		t.Error("ssh must get room for one letter, but not for more")
	}
	if !other.take() || other.take() {
		t.Error("the other file must get room for one piece, but not for more")
	}

	woken := func(s *share) bool {
		select {
		case <-s.wake:
			return true
		default:
			return false
		}
	}
	for range 3 { // two more than allowed are on their way, so the third one makes room
		if woken(ssh) {
			t.Error("ssh was woken, but there is no room yet")
		}
		file.landed(time.Unix(1, 0), true)
	}
	if !woken(ssh) || other.take() || !ssh.take() {
		t.Error("there is room for one piece, and ssh is first in line")
	}
	file.close() // the connection was cut in the middle
	if !woken(other) || !other.take() {
		t.Error("the file is gone, so there is room for the other one")
	}
	if w.flying != 4 {
		t.Errorf("%d pieces are on their way, want 4", w.flying)
	}
}
