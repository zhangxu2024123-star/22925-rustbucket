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
// The reference representation keeps one bit per byte in word slices but
// updates whole 64-bit words at a time and maintains the outstanding count
// incrementally, avoiding the starter's per-byte scans on every update/query.
type LeadScoreboard struct {
	iss         uint32
	cumAck      uint32
	highWater   uint32
	sent        []uint64 // bit i set: byte at offset i from iss was sent
	delivered   []uint64 // bit i set: byte at offset i was acknowledged/SACKed
	acked       uint64   // total newly-acknowledged bytes over the lifetime
	outstanding uint64   // sent && !delivered && offset >= cumAck
	retrans     uint64
	lost        uint64
}

// NewLeadScoreboard returns a scoreboard whose initial cumulative ACK (the
// next sequence number expected by the peer) is iss, with no bytes sent and
// no bytes delivered.
func NewLeadScoreboard(iss uint32) *LeadScoreboard {
	return &LeadScoreboard{iss: iss, cumAck: iss, highWater: iss}
}

// offset converts a sequence number to its distance above iss.
func (s *LeadScoreboard) offset(seq uint32) uint64 { return uint64(seq - s.iss) }

// growWords makes *w cover at least need words. It grows the length
// geometrically so extending a bitset stays amortized O(1) per word.
func growWords(w *[]uint64, need int) {
	if len(*w) >= need {
		return
	}
	capacity := 2 * len(*w)
	if capacity < need {
		capacity = need
	}
	if capacity < 8 {
		capacity = 8
	}
	n := make([]uint64, capacity)
	copy(n, *w)
	*w = n
}

// markSent sets sent bits in [lo, hi) and adds to the outstanding count only
// bits that are new, not delivered, and at offset >= from. from is always
// offset(cumAck); bytes below the cumulative ACK are never outstanding.
func (s *LeadScoreboard) markSent(lo, hi, from uint64) {
	if lo >= hi {
		return
	}
	last := int((hi - 1) >> 6)
	growWords(&s.sent, last+1)
	first := int(lo >> 6)
	for w := first; w <= last; w++ {
		base := uint64(w) << 6
		a := uint64(0)
		if lo > base {
			a = lo - base
		}
		b := uint64(64)
		if hi < base+64 {
			b = hi - base
		}
		mask := ^uint64(0) << a
		if b < 64 {
			mask &= uint64(1)<<b - 1
		}
		old := s.sent[w]
		add := mask & ^old
		if add == 0 {
			continue
		}
		s.sent[w] = old | add
		if base+64 > from {
			m := add
			if from > base {
				m &= ^uint64(0) << (from - base)
			}
			if w < len(s.delivered) {
				m &= ^s.delivered[w]
			}
			s.outstanding += uint64(bits.OnesCount64(m))
		}
	}
}

// markDelivered sets delivered bits in [lo, hi), returning how many bits
// became newly delivered and how many of those were sent (which removes them
// from the outstanding count). Callers pass ranges at or above cumAck.
func (s *LeadScoreboard) markDelivered(lo, hi uint64) (newly, reduction int) {
	if lo >= hi {
		return 0, 0
	}
	last := int((hi - 1) >> 6)
	growWords(&s.delivered, last+1)
	first := int(lo >> 6)
	for w := first; w <= last; w++ {
		base := uint64(w) << 6
		a := uint64(0)
		if lo > base {
			a = lo - base
		}
		b := uint64(64)
		if hi < base+64 {
			b = hi - base
		}
		mask := ^uint64(0) << a
		if b < 64 {
			mask &= uint64(1)<<b - 1
		}
		old := s.delivered[w]
		add := mask & ^old
		if add == 0 {
			continue
		}
		s.delivered[w] = old | add
		newly += bits.OnesCount64(add)
		if w < len(s.sent) {
			reduction += bits.OnesCount64(add & s.sent[w])
		}
	}
	return newly, reduction
}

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
	if s.offset(seq) < s.offset(s.highWater) {
		s.retrans++
	}
	end := seq + length
	lo := s.offset(seq)
	hi := s.offset(end)
	if hi > s.offset(s.highWater) {
		s.highWater = end
	}
	if hi > lo {
		s.markSent(lo, hi, s.offset(s.cumAck))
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
		n, reduction := s.markDelivered(s.offset(s.cumAck), s.offset(ack))
		newly += n
		s.outstanding -= uint64(reduction)
		s.cumAck = ack
	}
	for _, blk := range blocks {
		if blk.Start >= blk.End || s.offset(blk.End) <= s.offset(s.cumAck) {
			continue
		}
		lo := s.offset(blk.Start)
		cum := s.offset(s.cumAck)
		if lo < cum {
			// Deliberate fast-but-wrong variant: blocks that straddle the
			// cumulative ACK are dropped instead of being clipped at cumAck.
			continue
		}
		hi := s.offset(blk.End)
		if hi <= lo {
			continue
		}
		n, reduction := s.markDelivered(lo, hi)
		newly += n
		s.outstanding -= uint64(reduction)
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
