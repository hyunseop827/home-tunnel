package tunnel

import (
	"math/rand/v2"
	"slices"
	"time"

	"tunnel/internal/packet"
)

// tagSize is the size of the check value at the end of every packet.
const tagSize = 16

// fakeNetwork joins two sides with a fake clock, so a test of a minute takes only a moment. It tests
// the rules of sender, receiver and window without TCP and UDP.
type fakeNetwork struct {
	rate  float64       // bytes per second
	delay time.Duration // for one way
	queue time.Duration // a packet that would have to wait longer than this gets lost
	loss  float64       // chance that a packet gets lost on the way
	mix   time.Duration // a packet can need up to this much longer, so the order gets mixed up
	twice float64       // chance that a packet arrives twice

	rnd     *rand.Rand
	now     time.Time
	events  []event // what happens next, sorted by time
	sides   []*side
	windows [2]*window
	numbers [2]uint64     // the last packet number of both programs
	free    [2]time.Time  // when the queue of each direction is empty
	longest time.Duration // the longest time that a packet had to wait in a queue
}

type event struct {
	at time.Time
	do func()
}

func (n *fakeNetwork) start(seed uint64) {
	n.rnd = rand.New(rand.NewPCG(seed, 1))
	n.now = time.Unix(0, 0)
	n.windows = [2]*window{newWindow(n.now), newWindow(n.now)}
}

func (n *fakeNetwork) after(d time.Duration, do func()) {
	at := n.now.Add(d)
	i := len(n.events)
	for i > 0 && n.events[i-1].at.After(at) {
		i--
	}
	n.events = slices.Insert(n.events, i, event{at, do})
}

// side is one side of a stream. It uses toSend and got instead of TCP.
type side struct {
	net    *fakeNetwork
	index  int // 0 is the client and 1 is the home server
	other  *side
	out    *sender
	in     *receiver
	toSend []byte
	got    []byte
	typing bool // toSend can grow later, so do not send FIN when it is empty
	slow   int  // if it is not 0, the program only reads this many pieces every 5ms
	ready  bool // something happened, so work must run
}

// newStream adds a stream to the network and returns both sides.
func (n *fakeNetwork) newStream(slots uint32) [2]*side {
	var sides [2]*side
	for i := range sides {
		sides[i] = &side{net: n, index: i, out: newSender(n.windows[i].newShare(), slots, n.now), in: newReceiver(slots)}
	}
	sides[0].other, sides[1].other = sides[1], sides[0]
	sides[0].ready, sides[1].ready = true, true
	n.sides = append(n.sides, sides[:]...)
	return sides
}

// run goes on until done returns true or the time is over. It returns the time that passed.
func (n *fakeNetwork) run(limit time.Duration, done func() bool) time.Duration {
	start := n.now
	for !done() && n.now.Sub(start) < limit {
		next := start.Add(limit)
		if len(n.events) > 0 && n.events[0].at.Before(next) {
			next = n.events[0].at
		}
		for _, s := range n.sides {
			if at := n.now.Add(s.out.sleep(n.now)); at.Before(next) {
				next = at
			}
		}
		if next.After(n.now) {
			n.now = next
		}
		if len(n.events) > 0 && !n.events[0].at.After(n.now) {
			do := n.events[0].do
			n.events = n.events[1:]
			do()
		}
		for again := true; again; { // one side can wake another one
			again = false
			for _, s := range n.sides {
				select {
				case <-s.out.share.wake:
					s.ready = true
				default:
				}
				if s.ready || s.out.sleep(n.now) <= 0 {
					s.ready = false
					s.work()
					again = true
				}
			}
		}
	}
	return n.now.Sub(start)
}

// send gives a packet to the network. It arrives later, or never.
func (s *side) send(p packet.Packet) uint64 {
	n, i := s.net, s.index
	n.numbers[i]++
	p.Number = n.numbers[i]
	b := p.Encode()

	if n.free[i].Before(n.now) {
		n.free[i] = n.now
	}
	wait := n.free[i].Sub(n.now)
	if wait > n.queue {
		return p.Number // the queue is full
	}
	n.longest = max(n.longest, wait)
	size := packet.HeaderSize + len(b) + tagSize + 28 // IP and UDP add 28 bytes
	n.free[i] = n.free[i].Add(time.Duration(float64(size) / n.rate * 1e9))
	times := 1
	if n.rnd.Float64() < n.twice {
		times = 2
	}
	for range times {
		if n.rnd.Float64() < n.loss {
			continue
		}
		arrived, err := packet.Decode(b)
		if err != nil {
			panic(err)
		}
		arrived.Number = p.Number // on a real network it is in the header
		late := time.Duration(n.rnd.Float64() * float64(n.mix))
		n.after(n.free[i].Sub(n.now)+n.delay+late, func() { s.other.arrive(arrived) })
	}
	return p.Number
}

func (s *side) arrive(p *packet.Packet) {
	s.ready = true
	switch p.Type {
	case packet.Ack:
		s.out.ack(p, s.net.now)
	case packet.AckAsk:
		s.send(s.in.ack())
	default:
		s.in.add(p)
		s.send(s.in.ack())
	}
}

// work does the same as run in stream.go.
func (s *side) work() {
	now := s.net.now
	if w := s.out.late(now); w != nil {
		s.out.sent(w, s.send(w.packet), now)
	}
	if s.out.mustAsk(now) {
		s.send(packet.Packet{Type: packet.AckAsk})
	}
	for {
		for w := s.out.take(); w != nil; w = s.out.take() {
			s.out.sent(w, s.send(w.packet), now)
		}
		if len(s.out.line) > 0 || s.out.ended || s.typing && len(s.toSend) == 0 {
			break
		}
		size := min(len(s.toSend), packet.MaxData)
		p := packet.Packet{Type: packet.Data, Data: s.toSend[:size]}
		if size == 0 {
			p.Type = packet.Fin
		}
		s.toSend = s.toSend[size:]
		s.out.add(p)
	}
	if s.slow == 0 {
		s.read(len(s.in.queue))
	}
}

// read takes pieces out of the receiver, like the program that reads from TCP.
func (s *side) read(pieces int) {
	for range min(pieces, len(s.in.queue)) {
		s.got = append(s.got, s.in.queue[0].Data...)
		if s.in.pop() {
			s.send(s.in.ack())
		}
	}
}
