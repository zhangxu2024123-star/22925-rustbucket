package rustbucket

import "math/big"

// LeadScoreboard tracks which payload bytes a sender may consider delivered,
// based on the cumulative ACK and SACK blocks of incoming ACKs. Sequence
// numbers are absolute uint32 values in the half-open range [iss, iss+2^31);
// they do not wrap. Callers must not use sequence numbers outside that range.
//
// Allowed ranges are half-open [Start, End). The scoreboard is driven by
// OnSend/OnSACK/OnLost/OnRetransmit and queried through Outstanding,
// DeliveryRate, Retransmitted and Lost. It is not safe for concurrent use.
//
// The starter representation is one bit per byte for the sent and delivered
// maps and scans bytes one at a time on every update and query.
type LeadScoreboard struct {
	iss       uint32
	cumAck    uint32
	highWater uint32
	sent      []uint64 // bit i set: byte at offset i from iss was sent
	delivered []uint64 // bit i set: byte at offset i was acknowledged/SACKed
	acked     uint64   // total newly-acknowledged bytes over the lifetime
	retrans   uint64
	lost      uint64
}

// bitGet reports whether bit i is set in words.
func bitGet(words []uint64, i uint64) bool {
	w := i >> 6
	if w >= uint64(len(words)) {
		return false
	}
	return words[w]&(uint64(1)<<(i&63)) != 0
}

// bitSet sets bit i in words, growing it with zero bits as needed. It reports
// whether the bit was previously clear.
func bitSet(words *[]uint64, i uint64) bool {
	w := i >> 6
	if w >= uint64(len(*words)) {
		// Grow geometrically: growing by one word per new word made the
		// starter quadratic in the number of bits and even its own public
		// tests unusable. The per-bit scan is the intended slow path.
		need := int(w) + 1
		capacity := 2 * len(*words)
		if capacity < need {
			capacity = need
		}
		// Grow the slice length too (not only its capacity): copy is O(len),
		// so bumping len by one word per new word would still be quadratic.
		n := make([]uint64, capacity)
		copy(n, *words)
		*words = n
	}
	mask := uint64(1) << (i & 63)
	if (*words)[w]&mask != 0 {
		return false
	}
	(*words)[w] |= mask
	return true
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
	// Serial-number comparison relative to iss: both seq and highWater live
	// in [iss, iss+2^31), so their offsets are ordered like ordinary ints.
	if s.offset(seq) < s.offset(s.highWater) {
		s.retrans++
	}
	end := seq + length
	if s.offset(end) > s.offset(s.highWater) {
		s.highWater = end
	}
	for x := s.offset(seq); x < s.offset(end); x++ {
		bitSet(&s.sent, x)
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
		for x := s.offset(s.cumAck); x < s.offset(ack); x++ {
			if bitSet(&s.delivered, x) {
				newly++
			}
		}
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
		for x := s.offset(lo); x < s.offset(blk.End); x++ {
			if bitSet(&s.delivered, x) {
				newly++
			}
		}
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
	num := new(big.Int).Mul(new(big.Int).SetUint64(s.acked), big.NewInt(1_000_000_000))
	num.Quo(num, new(big.Int).SetUint64(elapsedNs))
	if !num.IsUint64() {
		return ^uint64(0)
	}
	return num.Uint64()
}

// Outstanding returns the number of bytes currently in flight: bytes that
// were sent at least once, are at or above cumAck, and have not been
// delivered (cumulatively or by SACK). Bytes above cumAck that were SACKed
// before they were sent never become outstanding.
func (s *LeadScoreboard) Outstanding() uint64 {
	total := uint64(0)
	for x := s.offset(s.cumAck); x < s.offset(s.highWater); x++ {
		if bitGet(s.sent, x) && !bitGet(s.delivered, x) {
			total++
		}
	}
	return total
}

// Retransmitted returns the number of retransmission events recorded.
func (s *LeadScoreboard) Retransmitted() uint64 { return s.retrans }

// Lost returns the number of payload bytes declared lost.
func (s *LeadScoreboard) Lost() uint64 { return s.lost }
