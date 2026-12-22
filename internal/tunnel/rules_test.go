package tunnel

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"tunnel/internal/packet"
)

// side is one side of a fake network. It uses toSend and got instead of TCP.
type side struct {
	out    *sender
	in     *receiver
	toSend []byte
	got    []byte
}

type fakeNetwork struct {
	loss   float64 // chance to lose a packet
	window int
	slots  uint32
	read   int // pieces that the receiving program reads every 5ms. The smaller, the slower the program
}

// run lets both sides talk with a fake clock until they are done. It only tests the rules of
// sender and receiver.
func (n fakeNetwork) run(seed uint64) error {
	rnd := rand.New(rand.NewPCG(seed, 1))
	random := func(size int) []byte {
		b := make([]byte, size)
		for i := range b {
			b[i] = byte(rnd.Uint32())
		}
		return b
	}
	start := time.Unix(0, 0)
	now := start

	var sides [2]*side
	for i, size := range []int{60_000, 20_000} {
		sides[i] = &side{out: newSender(n.window, n.slots, now), in: newReceiver(n.slots), toSend: random(size)}
	}
	want := [2][]byte{sides[1].toSend, sides[0].toSend}

	// Packets on their way. They arrive at different times, so the order gets mixed up.
	type flying struct {
		at time.Time
		to int
		p  *packet.Packet
	}
	var air []flying
	send := func(from int, p packet.Packet) {
		times := 1
		if rnd.Float64() < 0.05 { // sometimes one arrives twice
			times = 2
		}
		for range times {
			if rnd.Float64() < n.loss {
				continue
			}
			decoded, err := packet.Decode(p.Encode())
			if err != nil {
				panic(err)
			}
			delay := 15*time.Millisecond + time.Duration(rnd.IntN(30))*time.Millisecond
			air = append(air, flying{now.Add(delay), 1 - from, decoded})
		}
	}

	send(0, sides[0].out.add(packet.Packet{Type: packet.Open}, now))
	for now.Sub(start) < time.Hour {
		var still []flying
		for _, f := range air {
			if f.at.After(now) {
				still = append(still, f)
			}
		}
		arrived := air
		air = still
		for _, f := range arrived {
			if f.at.After(now) {
				continue
			}
			s := sides[f.to]
			switch f.p.Type {
			case packet.Ack:
				s.out.ack(f.p, now)
			case packet.AckAsk:
				send(f.to, s.in.ack())
			default:
				s.in.add(f.p)
				send(f.to, s.in.ack())
			}
		}

		finished := true
		for i, s := range sides {
			for s.out.ready() {
				size := min(len(s.toSend), packet.MaxData)
				p := packet.Packet{Type: packet.Data, Data: s.toSend[:size]}
				if size == 0 {
					p.Type = packet.Fin
				}
				s.toSend = s.toSend[size:]
				send(i, s.out.add(p, now))
			}
			for range n.read {
				if len(s.in.queue) == 0 {
					break
				}
				s.got = append(s.got, s.in.queue[0].Data...)
				if s.in.pop() {
					send(i, s.in.ack())
				}
			}
			if s.out.sleep(now) <= 0 {
				for _, p := range s.out.due(now) {
					send(i, p)
				}
			}
			if held := len(s.in.early) + len(s.in.queue); held > int(n.slots) {
				return fmt.Errorf("there are %d slots but it kept %d pieces", n.slots, held)
			}
			finished = finished && s.out.finished() && s.in.ended
		}
		if finished {
			for i, s := range sides {
				if !bytes.Equal(s.got, want[i]) {
					return fmt.Errorf("side %d received something different (%d bytes, want %d bytes)", i, len(s.got), len(want[i]))
				}
			}
			return nil
		}
		now = now.Add(5 * time.Millisecond)
	}
	return fmt.Errorf("not done after an hour")
}

// Even if packets are lost, mixed up or sent twice, the same data must arrive.
func TestRules(t *testing.T) {
	for _, loss := range []float64{0, 0.1, 0.4} {
		for _, window := range []int{1, 32, 200} { // step 4 will use values above 1
			for _, slots := range []uint32{8, 2048} { // with 8, the slots are often full
				for _, read := range []int{1, 50} {
					n := fakeNetwork{loss, window, slots, read}
					t.Run(fmt.Sprintf("%+v", n), func(t *testing.T) {
						t.Parallel()
						for seed := range uint64(5) {
							if err := n.run(seed); err != nil {
								t.Errorf("seed %d: %v", seed, err)
							}
						}
					})
				}
			}
		}
	}
}

// Without an answer the waiting time must double each time, but not go over 3 seconds.
func TestResendTimes(t *testing.T) {
	start := time.Unix(0, 0)
	s := newSender(1, slots, start)
	s.add(packet.Packet{Type: packet.Data, Data: []byte("ls")}, start)

	var times []time.Duration
	for now := start; len(times) < 5; now = now.Add(s.sleep(now)) {
		for _, p := range s.due(now) {
			if p.Type == packet.Data {
				times = append(times, now.Sub(start))
			}
		}
	}
	want := []time.Duration{1 * time.Second, 3 * time.Second, 6 * time.Second, 9 * time.Second, 12 * time.Second}
	if fmt.Sprint(times) != fmt.Sprint(want) {
		t.Errorf("sent again at %v, want %v", times, want)
	}
}
