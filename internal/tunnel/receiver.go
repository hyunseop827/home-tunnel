package tunnel

import (
	"maps"
	"slices"

	"tunnel/internal/packet"
)

// slots is the number of pieces that one stream can keep.
const slots = 2048

// receiver has the rules of the receiving side. It puts pieces that arrive mixed up in seq order.
// Like sender, it does not use the network itself.
type receiver struct {
	slots uint32
	next  uint32                    // the seq needed next
	early map[uint32]*packet.Packet // pieces that arrived early and wait for the ones before them
	queue []*packet.Packet          // pieces in the right order, ready to be written to TCP
	told  uint32                    // the last limit that the other side was told
	ended bool                      // everything up to FIN was given to TCP
}

func newReceiver(slots uint32) *receiver {
	return &receiver{slots: slots, told: slots, early: make(map[uint32]*packet.Packet)}
}

// limit is how far the other side may send. It grows as pieces go to TCP and slots become free.
func (r *receiver) limit() uint32 { return r.next - uint32(len(r.queue)) + r.slots }

// add puts a piece that arrived in its place.
func (r *receiver) add(p *packet.Packet) {
	if p.Seq < r.next || p.Seq >= r.limit() {
		return // it arrived before, or there is no slot for it
	}
	r.early[p.Seq] = p
	for r.early[r.next] != nil { // line up everything that now follows without a gap
		r.queue = append(r.queue, r.early[r.next])
		delete(r.early, r.next)
		r.next++
	}
}

// pop is called after the first piece was given to TCP. It returns true when so many slots became
// free that the other side should be told.
func (r *receiver) pop() bool {
	if r.queue[0].Type == packet.Fin {
		r.ended = true
	}
	r.queue[0] = nil
	r.queue = r.queue[1:]
	return r.limit()-r.told >= r.slots/2
}

// ack is the packet that tells what has arrived so far.
func (r *receiver) ack() packet.Packet {
	r.told = r.limit()
	got := slices.Sorted(maps.Keys(r.early))
	return packet.Packet{Type: packet.Ack, Next: r.next, Limit: r.told, Got: got[:min(len(got), packet.MaxGot)]}
}
