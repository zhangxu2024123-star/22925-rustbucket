package rustbucket

import "sort"

// StoreResult reports the outcome of Reassembler.Store.
type StoreResult struct {
	Status   uint8
	NewBytes int
}

const (
	StoreAccepted  uint8 = 0
	StoreDuplicate uint8 = 1
	StoreRejected  uint8 = 2
)

// pendingInterval is one buffered, non-overlapping range of bytes. The
// alternative correct solution keeps these in a sorted slice and uses binary
// search instead of a tree.
type pendingInterval struct {
	start uint64
	end   uint64
	data  []byte
}

// Reassembler is a single stream's out-of-order receive buffer with bounded
// reassembly capacity and a stall timer.
type Reassembler struct {
	iss          uint32
	nf           uint32
	capacity     int
	rtoTicks     int64
	pending      []pendingInterval
	pendingBytes int
	finSet       bool
	finSeq       uint32
	finDone      bool
	blocked      bool
	blockedAt    int64
	delivered    uint64
}

func NewReassembler(iss uint32, capacity int, rtoTicks int64) *Reassembler {
	if capacity < 1 || rtoTicks <= 0 {
		panic("rustbucket: invalid reassembler parameters")
	}
	return &Reassembler{iss: iss, nf: iss, capacity: capacity, rtoTicks: rtoTicks}
}

func (r *Reassembler) off(seq uint32) uint64 { return uint64(seq - r.iss) }

func (r *Reassembler) indexOfStart(off uint64) int {
	return sort.Search(len(r.pending), func(i int) bool { return r.pending[i].start >= off })
}

func (r *Reassembler) maxEnd() uint64 {
	if len(r.pending) == 0 {
		return 0
	}
	return r.pending[len(r.pending)-1].end
}

// insertMissing rebuilds the sorted interval slice, copying existing ranges
// unchanged and filling only the not-yet-buffered gaps with payload bytes.
func (r *Reassembler) insertMissing(start, end uint64, payload []byte, seqOff uint64) int {
	newBytes := 0
	if start >= end {
		return 0
	}
	out := make([]pendingInterval, 0, len(r.pending)+4)
	x := start
	fill := func(a, b uint64) {
		if a >= b {
			return
		}
		data := make([]byte, int(b-a))
		copy(data, payload[a-seqOff:b-seqOff])
		out = append(out, pendingInterval{start: a, end: b, data: data})
		newBytes += int(b - a)
	}
	for i := 0; i < len(r.pending); i++ {
		p := r.pending[i]
		if p.end <= start {
			out = append(out, p)
			continue
		}
		if p.start >= end {
			fill(x, end)
			x = end
			out = append(out, r.pending[i:]...)
			break
		}
		if x < p.start {
			fill(x, p.start)
		}
		out = append(out, p)
		if p.end > x {
			x = p.end
		}
	}
	fill(x, end)
	r.pending = out
	r.pendingBytes += newBytes
	return newBytes
}

func (r *Reassembler) updateTimer(now int64, oldNF uint32) {
	nfOff := r.off(r.nf)
	i := r.indexOfStart(nfOff)
	hasAtNF := i < len(r.pending) && r.pending[i].start == nfOff
	finAbove := r.finSet && !r.finDone && r.off(r.finSeq) > nfOff
	blocked := !hasAtNF && (r.pendingBytes > 0 || finAbove)
	if blocked {
		if !r.blocked || r.nf != oldNF {
			r.blockedAt = now
		}
		r.blocked = true
	} else {
		r.blocked = false
	}
}

func (r *Reassembler) Store(seg *Segment, now int64) StoreResult {
	res := StoreResult{Status: StoreRejected}
	if seg == nil || seg.Type != SegData {
		return res
	}
	if seg.Flags&^(FlagSYN|FlagFIN) != 0 {
		return res
	}
	plen := len(seg.Payload)
	if plen > MaxPayload || (plen == 0 && seg.Flags&(FlagSYN|FlagFIN) == 0) {
		return res
	}
	if r.finDone {
		return res
	}
	oldNF := r.nf
	nfOff := r.off(r.nf)
	seqOff := r.off(seg.Seq)
	endOff := seqOff + uint64(plen)
	if endOff > uint64(1)<<31 {
		return res
	}
	winEnd := nfOff + uint64(r.capacity)
	if plen == 0 {
		if seqOff < nfOff || seqOff > winEnd {
			return res
		}
	} else if endOff > nfOff+uint64(r.capacity) {
		return res
	}
	hasFIN := seg.Flags&FlagFIN != 0
	finPos := seg.Seq + uint32(plen)
	if hasFIN && r.off(finPos) < nfOff {
		return res
	}
	if r.finSet {
		if endOff > r.off(r.finSeq) {
			return res
		}
		if hasFIN && finPos != r.finSeq {
			return res
		}
	} else if hasFIN {
		if r.maxEnd() > endOff {
			return res
		}
	}
	start := seqOff
	if start < nfOff {
		start = nfOff
	}
	newBytes := 0
	if plen > 0 && endOff > start {
		newBytes = r.insertMissing(start, endOff, seg.Payload, seqOff)
	}
	finNew := hasFIN && !r.finSet
	if newBytes == 0 && !finNew {
		r.updateTimer(now, oldNF)
		return StoreResult{Status: StoreDuplicate}
	}
	if finNew {
		r.finSet = true
		r.finSeq = finPos
	}
	r.updateTimer(now, oldNF)
	return StoreResult{Status: StoreAccepted, NewBytes: newBytes}
}

func (r *Reassembler) Deliver(dst []byte, maxBytes int, now int64) (int, uint8) {
	oldNF := r.nf
	limit := maxBytes
	if limit > len(dst) {
		limit = len(dst)
	}
	if limit < 0 {
		limit = 0
	}
	n := 0
	if !r.finDone {
		for n < limit && len(r.pending) > 0 {
			nfOff := r.off(r.nf)
			if r.pending[0].start != nfOff {
				break
			}
			p := &r.pending[0]
			avail := p.end - nfOff
			take := uint64(limit - n)
			if take > avail {
				take = avail
			}
			copy(dst[n:n+int(take)], p.data[:take])
			n += int(take)
			r.nf += uint32(take)
			r.delivered += take
			r.pendingBytes -= int(take)
			if take == avail {
				r.pending = r.pending[1:]
			} else {
				p.data = p.data[take:]
				p.start += take
			}
		}
	}
	flags := uint8(0)
	if !r.finDone && r.finSet {
		if r.pendingBytes == 0 && r.nf == r.finSeq {
			r.finDone = true
			flags |= FlagFIN
		}
	}
	r.updateTimer(now, oldNF)
	return n, flags
}

func (r *Reassembler) ReceiveNext() uint32 { return r.nf }
func (r *Reassembler) BufferedBytes() int  { return r.pendingBytes }
func (r *Reassembler) ContiguousBytes() uint64 {
	return r.delivered
}
func (r *Reassembler) Expired(now int64) bool {
	return r.blocked && now-r.blockedAt >= r.rtoTicks
}
