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

// reassemblyNode is one buffered, non-overlapping sequence range. Keys and
// ends are offsets above iss, so ordering never depends on uint32 wraparound.
type reassemblyNode struct {
	start uint64
	end   uint64
	data  []byte
	prio  uint64
	left  *reassemblyNode
	right *reassemblyNode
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
//
// The reference keeps buffered data as disjoint intervals in a treap keyed
// by start offset. Store inserts only the still-missing gaps of a segment,
// Deliver drains whole interval prefixes, and the stall timer's "is a byte
// at NF present" question is a single tree lookup. Counts are maintained
// incrementally so no operation scans the pending map.
type Reassembler struct {
	iss          uint32
	nf           uint32
	capacity     int
	rtoTicks     int64
	root         *reassemblyNode
	pendingBytes int
	rng          uint64
	finSet       bool
	finOff       uint64
	finDone      bool
	blocked      bool
	blockedAt    int64
	delivered    uint64
}

// NewReassembler returns a receiver for a stream beginning at iss. capacity
// is the receive window in bytes (>= 1). rtoTicks is the stall timeout in the
// caller's clock units (> 0). It panics on invalid arguments.
func NewReassembler(iss uint32, capacity int, rtoTicks int64) *Reassembler {
	if capacity < 1 || rtoTicks <= 0 {
		panic("rustbucket: invalid reassembler parameters")
	}
	seed := uint64(iss)*0x9e3779b97f4a7c15 ^ uint64(capacity)*0xbf58476d1ce4e5b9 ^ uint64(rtoTicks)
	return &Reassembler{iss: iss, nf: iss, capacity: capacity, rtoTicks: rtoTicks, rng: seed}
}

// off is the distance of seq above iss.
func (r *Reassembler) off(seq uint32) uint64 { return uint64(seq - r.iss) }

// nextPriority returns the next splitmix64 value for a treap node.
func (r *Reassembler) nextPriority() uint64 {
	r.rng += 0x9e3779b97f4a7c15
	z := r.rng
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func rotateRight(y *reassemblyNode) *reassemblyNode {
	x := y.left
	y.left = x.right
	x.right = y
	return x
}

func rotateLeft(x *reassemblyNode) *reassemblyNode {
	y := x.right
	x.right = y.left
	y.left = x
	return y
}

func insertNode(root, n *reassemblyNode) *reassemblyNode {
	if root == nil {
		return n
	}
	if n.start < root.start {
		root.left = insertNode(root.left, n)
		if root.left.prio > root.prio {
			root = rotateRight(root)
		}
	} else {
		root.right = insertNode(root.right, n)
		if root.right.prio > root.prio {
			root = rotateLeft(root)
		}
	}
	return root
}

func mergeNodes(a, b *reassemblyNode) *reassemblyNode {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if a.prio > b.prio {
		a.right = mergeNodes(a.right, b)
		return a
	}
	b.left = mergeNodes(a, b.left)
	return b
}

func deleteNode(root *reassemblyNode, start uint64) *reassemblyNode {
	if root == nil {
		return nil
	}
	if start < root.start {
		root.left = deleteNode(root.left, start)
		return root
	}
	if start > root.start {
		root.right = deleteNode(root.right, start)
		return root
	}
	return mergeNodes(root.left, root.right)
}

// findLE returns the node with the greatest start <= key, or nil.
func findLE(root *reassemblyNode, key uint64) *reassemblyNode {
	var res *reassemblyNode
	for root != nil {
		if root.start <= key {
			res = root
			root = root.right
		} else {
			root = root.left
		}
	}
	return res
}

// lowerBound returns the node with the smallest start >= key, or nil.
func lowerBound(root *reassemblyNode, key uint64) *reassemblyNode {
	var res *reassemblyNode
	for root != nil {
		if root.start >= key {
			res = root
			root = root.left
		} else {
			root = root.right
		}
	}
	return res
}

// maxEnd returns the largest buffered offset end, or 0 for an empty tree.
func (r *Reassembler) maxEnd() uint64 {
	n := r.root
	if n == nil {
		return 0
	}
	for n.right != nil {
		n = n.right
	}
	return n.end
}

// insertMissing inserts only the bytes of [start, end) that are not already
// buffered, copying them from payload[x-seqOff]. It returns the count that
// was inserted and updates the pending byte count.
func (r *Reassembler) insertMissing(start, end uint64, payload []byte, seqOff uint64) int {
	newBytes := 0
	for x := start; x < end; {
		if p := findLE(r.root, x); p != nil && p.end > x {
			x = p.end
			continue
		}
		gapEnd := end
		if n := lowerBound(r.root, x); n != nil && n.start < gapEnd {
			gapEnd = n.start
		}
		data := make([]byte, gapEnd-x)
		copy(data, payload[x-seqOff:gapEnd-seqOff])
		node := &reassemblyNode{start: x, end: gapEnd, data: data, prio: r.nextPriority()}
		r.root = insertNode(r.root, node)
		r.pendingBytes += int(gapEnd - x)
		newBytes += int(gapEnd - x)
		x = gapEnd
	}
	return newBytes
}

// updateTimer recomputes the blocked state after a call that started at
// oldNF and ended at r.nf. It must be called even for duplicates so that a
// newly created block gets armed.
func (r *Reassembler) updateTimer(now int64, oldNF uint32) {
	nfOff := r.off(r.nf)
	hasAtNF := false
	if n := lowerBound(r.root, nfOff); n != nil && n.start == nfOff {
		hasAtNF = true
	}
	finAbove := r.finSet && !r.finDone && r.finOff > nfOff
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
	if hasFIN && endOff < nfOff {
		return res
	}
	if r.finSet {
		if endOff > r.finOff {
			return res
		}
		if hasFIN && endOff != r.finOff {
			return res
		}
	} else if hasFIN {
		// FIN may not contradict already buffered bytes at or above its
		// position.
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
		r.finOff = endOff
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
		for n < limit {
			nfOff := r.off(r.nf)
			node := lowerBound(r.root, nfOff)
			if node == nil || node.start != nfOff {
				break
			}
			avail := node.end - nfOff
			take := uint64(limit - n)
			if take > avail {
				take = avail
			}
			copy(dst[n:n+int(take)], node.data[:take])
			n += int(take)
			r.nf += uint32(take)
			r.delivered += take
			r.pendingBytes -= int(take)
			if take == avail {
				r.root = deleteNode(r.root, node.start)
			} else {
				node.data = node.data[take:]
				node.start += take
			}
		}
	}
	flags := uint8(0)
	if !r.finDone && r.finSet {
		if r.pendingBytes == 0 && r.off(r.nf) == r.finOff {
			r.finDone = true
			flags |= FlagFIN
		}
	}
	r.updateTimer(now, oldNF)
	return n, flags
}

// ReceiveNext returns the next contiguous sequence number the application
// expects (NF).
func (r *Reassembler) ReceiveNext() uint32 { return r.nf }

// BufferedBytes returns how many out-of-order payload bytes are currently
// held above NF (bytes that have not yet been delivered).
func (r *Reassembler) BufferedBytes() int { return r.pendingBytes }

// ContiguousBytes returns the total number of payload bytes delivered through
// Deliver since construction.
func (r *Reassembler) ContiguousBytes() uint64 { return r.delivered }

// Expired reports whether the stall timer is armed and has been armed for at
// least rtoTicks by logical time now.
func (r *Reassembler) Expired(now int64) bool {
	return r.blocked && now-r.blockedAt >= r.rtoTicks
}
