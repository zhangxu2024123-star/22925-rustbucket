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
	pending   map[uint32]byte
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
	return &Reassembler{iss: iss, nf: iss, capacity: capacity, rtoTicks: rtoTicks, pending: make(map[uint32]byte)}
}

// off is the distance of seq above iss.
func (r *Reassembler) off(seq uint32) uint64 { return uint64(seq - r.iss) }

// updateTimer recomputes the blocked state after a call that started at
// oldNF and ended at r.nf. It must be called even for duplicates so that a
// newly created block gets armed.
func (r *Reassembler) updateTimer(now int64, oldNF uint32) {
	nfOff := r.off(r.nf)
	// Starter: walk the whole pending map on every call to find out whether
	// the next byte is present and whether anything is queued behind it.
	hasAtNF := false
	anyAbove := false
	for seq := range r.pending {
		off := r.off(seq)
		if off == nfOff {
			hasAtNF = true
		} else if off > nfOff {
			anyAbove = true
		}
	}
	finAbove := r.finSet && !r.finDone && r.off(r.finSeq) > nfOff
	blocked := !hasAtNF && (anyAbove || finAbove)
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
		// FIN may not contradict already buffered bytes at or above its
		// position.
		for k := range r.pending {
			if r.off(k) >= endOff {
				return res
			}
		}
	}
	// Compute and stage new bytes without touching state yet.
	newBytes := 0
	if plen > 0 && endOff > nfOff {
		start := seqOff
		if start < nfOff {
			start = nfOff
		}
		for x := start; x < endOff; x++ {
			key := r.iss + uint32(x)
			if _, ok := r.pending[key]; !ok {
				newBytes++
			}
		}
	}
	finNew := hasFIN && !r.finSet
	if newBytes == 0 && !finNew {
		r.updateTimer(now, oldNF)
		return StoreResult{Status: StoreDuplicate}
	}
	if plen > 0 && endOff > nfOff {
		start := seqOff
		if start < nfOff {
			start = nfOff
		}
		for x := start; x < endOff; x++ {
			key := r.iss + uint32(x)
			if _, ok := r.pending[key]; !ok {
				// Starter: copy one byte at a time through a map.
				r.pending[key] = seg.Payload[int(x-seqOff)]
			}
		}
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
		// Starter: drain one byte at a time through the map. Each iteration
		// also checks the remaining pending bytes to see whether a FIN is
		// reachable; this is intentionally the straightforward version.
		for n < limit {
			v, ok := r.pending[r.nf]
			if !ok {
				break
			}
			delete(r.pending, r.nf)
			dst[n] = v
			n++
			r.nf++
			r.delivered++
			r.updateTimer(now, oldNF)
			oldNF = r.nf
		}
	}
	flags := uint8(0)
	if !r.finDone && r.finSet {
		remaining := 0
		for k := range r.pending {
			if r.off(k) < r.off(r.finSeq) {
				remaining++
			}
		}
		if remaining == 0 && r.nf == r.finSeq {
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
func (r *Reassembler) BufferedBytes() int { return len(r.pending) }

// ContiguousBytes returns the total number of payload bytes delivered through
// Deliver since construction.
func (r *Reassembler) ContiguousBytes() uint64 { return r.delivered }

// Expired reports whether the stall timer is armed and has been armed for at
// least rtoTicks by logical time now.
func (r *Reassembler) Expired(now int64) bool {
	return r.blocked && now-r.blockedAt >= r.rtoTicks
}
