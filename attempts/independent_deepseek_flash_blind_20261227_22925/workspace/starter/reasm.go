package rustbucket

// StoreResult reports the outcome of Reassembler.Store.
type StoreResult struct {
	// Status is StoreAccepted, StoreDuplicate or StoreRejected.
	Status uint8
	// NewBytes is the number of payload bytes that were newly buffered by
	// the call (0 for duplicates and rejected segments).
	NewBytes int
}

const (
	// StoreAccepted: the segment contributed at least one new payload byte,
	// or recorded a FIN position for the first time.
	StoreAccepted uint8 = 0
	// StoreDuplicate: the segment was structurally valid and inside the
	// receive window but contributed no new byte and no new FIN.
	StoreDuplicate uint8 = 1
	// StoreRejected: the segment was invalid, outside the receive window,
	// extended beyond the recorded FIN, or arrived after FIN was delivered.
	// Rejected segments do not change receiver state.
	StoreRejected uint8 = 2
)

// spanNode is one disjoint, non-empty buffered interval [start, end) in
// offsets from iss. Its payload is stored contiguously in data.
type spanNode struct {
	start, end uint64
	data       []byte
	prio       uint32
	left       *spanNode
	right      *spanNode
}

// rotateRight and rotateLeft restore the treap heap property after an
// insertion.
func rotateRight(y *spanNode) *spanNode {
	x := y.left
	y.left = x.right
	x.right = y
	return x
}

func rotateLeft(x *spanNode) *spanNode {
	y := x.right
	x.right = y.left
	y.left = x
	return y
}

// treapInsert inserts node, whose key does not already exist, into root.
func treapInsert(root, node *spanNode) *spanNode {
	if root == nil {
		return node
	}
	if node.start < root.start {
		root.left = treapInsert(root.left, node)
		if root.left.prio < root.prio {
			root = rotateRight(root)
		}
	} else {
		root.right = treapInsert(root.right, node)
		if root.right.prio < root.prio {
			root = rotateLeft(root)
		}
	}
	return root
}

// deleteMin removes the leftmost (lowest-start) node.
func deleteMin(root *spanNode) *spanNode {
	if root.left == nil {
		return root.right
	}
	root.left = deleteMin(root.left)
	return root
}

func leftmost(root *spanNode) *spanNode {
	for root.left != nil {
		root = root.left
	}
	return root
}

// collectOverlaps appends, in ascending start order, all spans intersecting
// [start, end). Subtrees that cannot intersect the range are skipped.
func collectOverlaps(n *spanNode, start, end uint64, out *[]*spanNode) {
	if n == nil {
		return
	}
	if n.end <= start {
		collectOverlaps(n.right, start, end, out)
		return
	}
	if n.start >= end {
		collectOverlaps(n.left, start, end, out)
		return
	}
	collectOverlaps(n.left, start, end, out)
	*out = append(*out, n)
	collectOverlaps(n.right, start, end, out)
}

// Reassembler is a single stream's out-of-order receive buffer with bounded
// reassembly capacity and a stall timer.
//
// Sequence domain: the stream starts at iss and all sequence numbers used by
// a Reassembler instance must lie in [iss, iss+2^31); this is a caller
// contract. The stream does not wrap. Only DATA segments (possibly carrying
// SYN and/or FIN flags) are fed to Store.
//
// Receive window: let NF = ReceiveNext() be the next byte the application
// still needs. A payload is inside the window iff the whole payload lies in
// [NF, NF+capacity]. Bytes below NF are old and only count as duplicates.
// A segment with any byte beyond NF+capacity is rejected in its entirety.
// Out-of-order bytes occupy the capacity until contiguous delivery frees them.
//
// FIN: a FIN marks the end of stream at seq+len(payload). Accepted FIN must
// not contradict already buffered bytes at or above its position, and DATA
// extending beyond a recorded FIN is rejected. FIN is delivered (FlagFIN)
// once every byte below it has been delivered.
//
// Stall timer: the receiver is "blocked" when it holds received data at or
// above NF while byte NF itself is missing, or when a recorded FIN lies above
// NF while NF is missing. The timer starts at the `now` of the call that
// first created the block; duplicate or redundant calls do not extend it.
// When NF advances and is still blocked (another gap remains), the timer
// restarts from the `now` of the call that advanced NF. Expired(now) reports
// whether the timer has been armed for at least rtoTicks. Not safe for
// concurrent use.
type Reassembler struct {
	iss       uint32
	nf        uint32
	capacity  int
	rtoTicks  int64
	root      *spanNode
	pending   int // total buffered payload bytes
	minOff    uint64
	maxEnd    uint64
	rng       uint64
	finSet    bool
	finSeq    uint32
	finDone   bool
	blocked   bool
	blockedAt int64
	delivered uint64
}

// NewReassembler returns a receiver for a stream beginning at iss. capacity
// is the receive window in bytes (>= 1). rtoTicks is the stall timeout in the
// caller's clock units (> 0). It panics on invalid arguments.
func NewReassembler(iss uint32, capacity int, rtoTicks int64) *Reassembler {
	if capacity < 1 || rtoTicks <= 0 {
		panic("rustbucket: invalid reassembler parameters")
	}
	return &Reassembler{iss: iss, nf: iss, capacity: capacity, rtoTicks: rtoTicks}
}

// off is the distance of seq above iss.
func (r *Reassembler) off(seq uint32) uint64 { return uint64(seq - r.iss) }

// nextRand returns a deterministic pseudo-random treap priority.
func (r *Reassembler) nextRand() uint32 {
	r.rng += 0x9e3779b97f4a7c15
	z := r.rng
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	z ^= z >> 31
	return uint32(z)
}

// insertSpan adds a new non-overlapping span and updates the aggregate state.
func (r *Reassembler) insertSpan(start uint64, data []byte) {
	end := start + uint64(len(data))
	node := &spanNode{start: start, end: end, data: data, prio: r.nextRand()}
	r.root = treapInsert(r.root, node)
	if r.pending == 0 || start < r.minOff {
		r.minOff = start
	}
	r.pending += len(data)
	if end > r.maxEnd {
		r.maxEnd = end
	}
}

// insertRange buffers the previously-unbuffered parts of [start, end). payload
// holds the bytes for [start, end) (payload[i] is the byte at start+i).
// Existing bytes win on overlap. It returns the number of newly buffered
// bytes.
func (r *Reassembler) insertRange(start, end uint64, payload []byte) int {
	var overlaps []*spanNode
	collectOverlaps(r.root, start, end, &overlaps)
	newBytes := 0
	cursor := start
	for _, ov := range overlaps {
		if ov.end <= cursor {
			continue
		}
		if ov.start > cursor {
			gapEnd := ov.start
			if gapEnd > end {
				gapEnd = end
			}
			if gapEnd > cursor {
				data := make([]byte, int(gapEnd-cursor))
				copy(data, payload[cursor-start:gapEnd-start])
				r.insertSpan(cursor, data)
				newBytes += int(gapEnd - cursor)
				cursor = gapEnd
			}
		}
		if ov.end > cursor {
			cursor = ov.end
		}
		if cursor >= end {
			break
		}
	}
	if cursor < end {
		data := make([]byte, int(end-cursor))
		copy(data, payload[cursor-start:end-start])
		r.insertSpan(cursor, data)
		newBytes += int(end - cursor)
	}
	return newBytes
}

// updateTimer recomputes the blocked state after a call that started at
// oldNF and ended at r.nf. It must be called even for duplicates so that a
// newly created block gets armed.
func (r *Reassembler) updateTimer(now int64, oldNF uint32) {
	nfOff := r.off(r.nf)
	hasAtNF := r.pending > 0 && r.minOff == nfOff
	finAbove := r.finSet && !r.finDone && r.off(r.finSeq) > nfOff
	blocked := !hasAtNF && (r.pending > 0 || finAbove)
	if blocked {
		if !r.blocked || r.nf != oldNF {
			r.blockedAt = now
		}
		r.blocked = true
	} else {
		r.blocked = false
	}
}

// Store feeds one DATA segment received at logical time now.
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
		// A FIN may not contradict already buffered bytes at or above its
		// position.
		if r.pending > 0 && r.maxEnd > endOff {
			return res
		}
	}
	newBytes := 0
	if plen > 0 && endOff > nfOff {
		start := seqOff
		if start < nfOff {
			start = nfOff
		}
		newBytes = r.insertRange(start, endOff, seg.Payload[int(start-seqOff):])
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

// Deliver advances the contiguous frontier by at most maxBytes bytes and
// writes them into dst[0:n]. Bytes beyond len(dst) are left buffered (the
// limit is clamped to len(dst)). It returns the number of bytes written and
// the flags observed: FlagFIN is returned exactly once, on the call that
// recognizes the FIN (which may carry zero bytes). FIN is recognized as soon
// as it has been recorded, no bytes below it remain buffered, and the whole
// prefix up to it has been delivered by earlier calls. After FIN has been
// recognized no further bytes are delivered. now is the logical time of this
// call and is used to re-arm the stall timer when NF advances into another
// gap.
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
		for n < limit && r.root != nil {
			node := leftmost(r.root)
			if node.start != r.off(r.nf) {
				break
			}
			avail := len(node.data)
			take := avail
			if take > limit-n {
				take = limit - n
			}
			copy(dst[n:n+take], node.data[:take])
			n += take
			if take == avail {
				r.root = deleteMin(r.root)
			} else {
				node.data = node.data[take:]
				node.start += uint64(take)
			}
			r.nf += uint32(take)
		}
		if n > 0 {
			r.delivered += uint64(n)
			r.pending -= n
		}
		if r.root == nil {
			r.minOff = 0
			r.maxEnd = r.off(r.nf)
		} else {
			r.minOff = leftmost(r.root).start
		}
	}
	flags := uint8(0)
	if !r.finDone && r.finSet && r.nf == r.finSeq {
		r.finDone = true
		flags |= FlagFIN
	}
	r.updateTimer(now, oldNF)
	return n, flags
}

// ReceiveNext returns the next contiguous sequence number the application
// expects (NF).
func (r *Reassembler) ReceiveNext() uint32 { return r.nf }

// BufferedBytes returns how many out-of-order payload bytes are currently
// held above NF (bytes that have not yet been delivered).
func (r *Reassembler) BufferedBytes() int { return r.pending }

// ContiguousBytes returns the total number of payload bytes delivered through
// Deliver since construction.
func (r *Reassembler) ContiguousBytes() uint64 { return r.delivered }

// Expired reports whether the stall timer is armed and has been armed for at
// least rtoTicks by logical time now.
func (r *Reassembler) Expired(now int64) bool {
	return r.blocked && now-r.blockedAt >= r.rtoTicks
}
