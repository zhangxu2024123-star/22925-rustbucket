package rustbucket

import "math/bits"

// LeadScoreboard tracks which payload bytes a sender may consider delivered,
// based on the cumulative ACK and SACK blocks of incoming ACKs. Sequence
// numbers are absolute uint32 values in the half-open range [iss, iss+2^31);
// they do not wrap. Callers must not use sequence numbers outside that range.
//
// Allowed ranges are half-open [Start, End). The scoreboard is driven by
// OnSend/OnSACK/OnLost/OnRetransmit and queried through Outstanding,
// DeliveryRate, Retransmitted and Lost. It is not safe for concurrent use.
//
// The sent and SACK-delivered maps are word-indexed bitsets. Outstanding is
// maintained incrementally, and cumulative ACK advancement only needs to
// inspect words that were ever materialised. Bytes below cumAck are
// implicitly delivered, so they never need to be written into the delivered
// bitset.
type LeadScoreboard struct {
	iss         uint32
	cumAck      uint32
	highWater   uint32
	sent        []uint64 // bit i: byte at offset i from iss was sent
	delivered   []uint64 // bit i: byte at offset i was acknowledged/SACKed
	outstanding uint64
	acked       uint64 // total newly-acknowledged bytes over the lifetime
	retrans     uint64
	lost        uint64
}

// grow makes both bitsets at least need words long, growing geometrically.
func (s *LeadScoreboard) grow(need int) {
	if need <= len(s.sent) {
		return
	}
	n := len(s.sent) * 2
	if n < need {
		n = need
	}
	if n < 64 {
		n = 64
	}
	ns := make([]uint64, n)
	copy(ns, s.sent)
	s.sent = ns
	nd := make([]uint64, n)
	copy(nd, s.delivered)
	s.delivered = nd
}

// rangeMasks returns the word masks selecting [lo, hi) within its first and
// last words.
func rangeMasks(lo, hi uint64) (startMask, endMask uint64) {
	startMask = ^uint64(0) << uint(lo&63)
	endMask = ^uint64(0)
	if hi&63 != 0 {
		endMask = uint64(1)<<uint(hi&63) - 1
	}
	return
}

// sendRange marks sent bits in [lo, hi) and updates outstanding for bits that
// were neither sent nor delivered before.
func (s *LeadScoreboard) sendRange(lo, hi uint64) {
	if lo >= hi {
		return
	}
	sw := int(lo >> 6)
	ew := int((hi - 1) >> 6)
	s.grow(ew + 1)
	startMask, endMask := rangeMasks(lo, hi)
	sent := s.sent
	delivered := s.delivered
	var added uint64
	for w := sw; w <= ew; w++ {
		mask := ^uint64(0)
		if w == sw {
			mask &= startMask
		}
		if w == ew {
			mask &= endMask
		}
		old := sent[w]
		newBits := mask &^ old
		if newBits != 0 {
			sent[w] = old | mask
			added += uint64(bits.OnesCount64(newBits &^ delivered[w]))
		}
	}
	s.outstanding += added
}

// deliverRange marks SACK-delivered bits in [lo, hi) and returns how many
// bits were newly set. Sent bits that become delivered leave outstanding.
func (s *LeadScoreboard) deliverRange(lo, hi uint64) int {
	if lo >= hi {
		return 0
	}
	sw := int(lo >> 6)
	ew := int((hi - 1) >> 6)
	s.grow(ew + 1)
	startMask, endMask := rangeMasks(lo, hi)
	delivered := s.delivered
	sent := s.sent
	newly := 0
	var removed uint64
	for w := sw; w <= ew; w++ {
		mask := ^uint64(0)
		if w == sw {
			mask &= startMask
		}
		if w == ew {
			mask &= endMask
		}
		old := delivered[w]
		newBits := mask &^ old
		if newBits != 0 {
			delivered[w] = old | mask
			newly += bits.OnesCount64(newBits)
			removed += uint64(bits.OnesCount64(newBits & sent[w]))
		}
	}
	s.outstanding -= removed
	return newly
}

// advanceCumulative accounts for a cumulative ACK advancing from offset lo to
// offset hi. All bits in that range become delivered without materialising
// them in the bitset; existing SACK-delivered bits there are not counted
// again. Only the bitset words that actually exist need to be inspected.
func (s *LeadScoreboard) advanceCumulative(lo, hi uint64) int {
	if lo >= hi {
		return 0
	}
	newly := int(hi - lo)
	bitLen := uint64(len(s.delivered)) << 6
	limit := hi
	if limit > bitLen {
		limit = bitLen
	}
	if limit > lo {
		sw := int(lo >> 6)
		ew := int((limit - 1) >> 6)
		startMask, endMask := rangeMasks(lo, limit)
		delivered := s.delivered
		sent := s.sent
		already := 0
		var removed uint64
		for w := sw; w <= ew; w++ {
			mask := ^uint64(0)
			if w == sw {
				mask &= startMask
			}
			if w == ew {
				mask &= endMask
			}
			d := delivered[w] & mask
			already += bits.OnesCount64(d)
			removed += uint64(bits.OnesCount64(sent[w] &^ d & mask))
		}
		newly -= already
		s.outstanding -= removed
	}
	return newly
}

// NewLeadScoreboard returns a scoreboard whose initial cumulative ACK (the
// next sequence number expected by the peer) is iss, with no bytes sent and
// no bytes delivered.
func NewLeadScoreboard(iss uint32) *LeadScoreboard {
	return &LeadScoreboard{iss: iss, cumAck: iss, highWater: iss}
}

// offset converts a sequence number to its distance above iss.
func (s *LeadScoreboard) offset(seq uint32) uint64 { return uint64(seq - s.iss) }

// OnSend records that the sender transmitted a segment covering [seq, seq+len)
// with `length` payload bytes. Segments may be sent in any order and may
// overlap. A call with length == 0 changes nothing.
//
// Let highWater be the highest endpoint ever passed to OnSend (initially iss).
// If the call's seq is below highWater, one retransmission event is counted
// (even if the range straddles highWater, and even if all of it is already
// acknowledged). Every byte in the range becomes "sent"; highWater becomes
// max(highWater, seq+length).
func (s *LeadScoreboard) OnSend(seq, length uint32) {
	if length == 0 {
		return
	}
	seqOff := s.offset(seq)
	if seqOff < s.offset(s.highWater) {
		s.retrans++
	}
	endOff := seqOff + uint64(length)
	if endOff > s.offset(s.highWater) {
		s.highWater = seq + length
	}
	lo := seqOff
	if cumOff := s.offset(s.cumAck); lo < cumOff {
		lo = cumOff
	}
	if lo < endOff {
		s.sendRange(lo, endOff)
	}
}

// OnSACK processes one ACK carrying cumulative `ack` and SACK `blocks`.
// A cumulative ack at or below the current cumulative ack does not move it.
// A larger ack cumulatively acknowledges every byte below it. Blocks may
// arrive in any order; each block [Start, End) with Start < End acknowledges
// its bytes individually. Blocks at or below the cumulative ack (old or new)
// add nothing new. Blocks are not required to lie below highWater: bytes that
// were never sent still become delivered when SACKed. Blocks with Start >= End
// or entirely at or below the cumulative ack are ignored.
//
// Returns the number of payload bytes that became newly acknowledged during
// this call (cumulative and SACKed, counting each byte at most once over the
// lifetime of the scoreboard; in particular bytes SACKed earlier are not
// counted again when the cumulative ack later covers them).
func (s *LeadScoreboard) OnSACK(ack uint32, blocks []SACKBlock) int {
	newly := 0
	if s.offset(ack) > s.offset(s.cumAck) {
		oldOff := s.offset(s.cumAck)
		newOff := s.offset(ack)
		newly += s.advanceCumulative(oldOff, newOff)
		s.cumAck = ack
	}
	for _, blk := range blocks {
		if blk.Start >= blk.End || s.offset(blk.End) <= s.offset(s.cumAck) {
			continue
		}
		lo := blk.Start
		if s.offset(lo) < s.offset(s.cumAck) {
			lo = s.cumAck
		}
		newly += s.deliverRange(s.offset(lo), s.offset(blk.End))
	}
	s.acked += uint64(newly)
	return newly
}

// OnRetransmit records one retransmission event that is not reported through
// OnSend.
func (s *LeadScoreboard) OnRetransmit() { s.retrans++ }

// OnLost records that one segment carrying `lostBytes` payload bytes was
// declared lost. Lost bytes remain in flight until acknowledged.
func (s *LeadScoreboard) OnLost(lostBytes uint32) { s.lost += uint64(lostBytes) }

// DeliveryRate returns the delivery rate in bytes per second as the exact
// floor(ackedBytes * 1_000_000_000 / elapsedNs), where ackedBytes is the sum
// of the counts returned by OnSACK over the scoreboard's lifetime. It returns
// 0 if elapsedNs is 0. The computation must be exact for every uint64 input.
func (s *LeadScoreboard) DeliveryRate(elapsedNs uint64) uint64 {
	if elapsedNs == 0 || s.acked == 0 {
		return 0
	}
	hi, lo := bits.Mul64(s.acked, 1_000_000_000)
	if hi >= elapsedNs {
		return ^uint64(0)
	}
	q, _ := bits.Div64(hi, lo, elapsedNs)
	return q
}

// Outstanding returns the number of bytes currently in flight: bytes that
// were sent at least once, are at or above cumAck, and have not been
// delivered (cumulatively or by SACK). Bytes above cumAck that were SACKed
// before they were sent never become outstanding.
func (s *LeadScoreboard) Outstanding() uint64 { return s.outstanding }

// Retransmitted returns the number of retransmission events recorded.
func (s *LeadScoreboard) Retransmitted() uint64 { return s.retrans }

// Lost returns the number of payload bytes declared lost.
func (s *LeadScoreboard) Lost() uint64 { return s.lost }
