package tunnel

import "tunnel/internal/packet"

// slots is the number of pieces that one stream can keep.
const slots = 2048

// receiver has the rules of the receiving side. It puts pieces that arrive mixed up in seq order.
// Like sender, it does not use the network itself.
type receiver struct {
	next   uint32           // the seq needed next
	early  []*packet.Packet // pieces that arrived early and wait for the ones before them. seq is at seq%slots
	end    uint32           // no piece with this seq or a later one has arrived
	newest uint64           // the highest packet number that arrived
	queue  []*packet.Packet // pieces in the right order, ready to be written to TCP
	told   uint32           // the last limit that the other side was told
	ended  bool             // everything up to FIN was given to TCP
}

func newReceiver(slots uint32) *receiver {
	return &receiver{early: make([]*packet.Packet, slots), told: slots}
}

func (r *receiver) slot(seq uint32) **packet.Packet { return &r.early[seq%uint32(len(r.early))] }

// limit is how far the other side may send. It grows as pieces go to TCP and slots become free.
func (r *receiver) limit() uint32 { return r.next - uint32(len(r.queue)) + uint32(len(r.early)) }

// add puts a piece that arrived in its place.
func (r *receiver) add(p *packet.Packet) {
	r.newest = max(r.newest, p.Number)
	if p.Seq < r.next || p.Seq >= r.limit() {
		return // it arrived before, or there is no slot for it
	}
	*r.slot(p.Seq) = p
	r.end = max(r.end, p.Seq+1)
	for slot := r.slot(r.next); *slot != nil; slot = r.slot(r.next) { // line up everything that now follows without a gap
		r.queue = append(r.queue, *slot)
		*slot = nil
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
	return r.limit()-r.told >= uint32(len(r.early))/2
}

// ack is the packet that tells what has arrived so far.
func (r *receiver) ack() packet.Packet {
	r.told = r.limit()
	return packet.Packet{Type: packet.Ack, Next: r.next, Limit: r.told, Newest: r.newest, Got: r.rows()}
}

// rows lists the seqs that arrived early.
func (r *receiver) rows() []packet.Row {
	var rows []packet.Row
	for seq := r.next + 1; seq < r.end; seq++ {
		if *r.slot(seq) == nil {
			continue
		}
		if n := len(rows); n > 0 && rows[n-1].End == seq {
			rows[n-1].End++
		} else if n < packet.MaxGot {
			rows = append(rows, packet.Row{First: seq, End: seq + 1})
		} else {
			break
		}
	}
	return rows
}
