package rustbucket

import (
	"bytes"
	"encoding/binary"
)

// wireHeader mirrors the fixed 16-byte on-wire header.
type wireHeader struct {
	Type     uint8
	Flags    uint8
	Window   uint16
	Seq      uint32
	Ack      uint32
	Length   uint16
	Reserved uint16
}

// Segment is a decoded wire segment. Payload aliases the storage passed to
// ParseSegment (or the payload buffer handed to ParseSegmentInto); it is valid
// until that storage is reused. SACK holds the decoded SACK blocks in
// SACK[0:SACKCount].
type Segment struct {
	Type      uint8
	Flags     uint8
	Window    uint16
	Seq       uint32
	Ack       uint32
	SACKCount uint8
	SACK      [MaxSACKBlocks]SACKBlock
	Payload   []byte
}

// SACKBlock is a half-open received range [Start, End) of stream sequence
// numbers.
type SACKBlock struct {
	Start uint32
	End   uint32
}

func validPadding(b []byte, from, to int) bool {
	for i := from; i < to; i++ {
		if b[i] != 0 {
			return false
		}
	}
	return true
}

// ParseSegment decodes one datagram in b without modifying b. It returns
// ErrBadSegment unless b is exactly one valid segment:
//
//	Data (type 0):
//	  - flags may contain FlagSYN and/or FlagFIN, nothing else;
//	  - payload length = len(b)-HeaderSize must be <= MaxPayload and equal
//	    the header length field;
//	  - payload may be empty only when FlagSYN or FlagFIN is set;
//	  - the ack/timestamp field is opaque and is echoed back in Segment.Ack;
//	  - the reserved header field must be zero.
//	Ack (type 1):
//	  - header length field must be 0;
//	  - flag bits other than FlagSACK must be clear;
//	  - the reserved header field must be zero;
//	  - if FlagSACK is clear, the ack field (sequence + block count) must be 0;
//	  - if FlagSACK is set, the ack field is the block count n,
//	    1 <= n <= MaxSACKBlocks. b must be either the bare ACK (HeaderSize +
//	    n*SACKBlockSize bytes) or padded to PaddedACKSize(n) bytes, in which
//	    case every padding byte must be zero;
//	  - blocks must be strictly above the cumulative ack (Seq), sorted by
//	    Start, with Start < End and each next Start strictly greater than the
//	    previous End (ranges are non-overlapping and non-adjacent).
//
// The returned Payload slice aliases b. The returned Segment value is safe to
// keep: all decoded scalar fields and SACK blocks live inline in the value.
func ParseSegment(b []byte) (Segment, error) {
	// Starter: decode the header and blocks through encoding/binary
	// reflection, allocating a reader per call.
	r := bytes.NewReader(b)
	var h wireHeader
	if err := binary.Read(r, binary.LittleEndian, &h); err != nil {
		return Segment{}, ErrBadSegment
	}
	out := Segment{Type: h.Type, Flags: h.Flags, Window: h.Window, Seq: h.Seq}
	if h.Type == SegData {
		if h.Flags&^FlagMask != 0 || h.Flags&FlagSACK != 0 {
			return Segment{}, ErrBadSegment
		}
		if h.Reserved != 0 {
			return Segment{}, ErrBadSegment
		}
		if int(h.Length) > MaxPayload || int(h.Length) != len(b)-HeaderSize {
			return Segment{}, ErrBadSegment
		}
		if h.Length == 0 && h.Flags&(FlagSYN|FlagFIN) == 0 {
			return Segment{}, ErrBadSegment
		}
		out.Ack = h.Ack
		out.Payload = b[HeaderSize:]
		return out, nil
	}
	if h.Type != SegAck || h.Length != 0 || h.Flags&^FlagSACK != 0 {
		return Segment{}, ErrBadSegment
	}
	if h.Reserved != 0 {
		return Segment{}, ErrBadSegment
	}
	if h.Flags&FlagSACK == 0 {
		if h.Ack != 0 || len(b) != HeaderSize {
			return Segment{}, ErrBadSegment
		}
		return out, nil
	}
	n := int(h.Ack)
	if n == 0 || n > MaxSACKBlocks {
		return Segment{}, ErrBadSegment
	}
	raw := HeaderSize + n*SACKBlockSize
	padded := PaddedACKSize(n)
	if len(b) != raw {
		if len(b) != padded || padded == raw || !validPadding(b, raw, padded) {
			return Segment{}, ErrBadSegment
		}
	}
	blocks := make([]SACKBlock, n)
	if err := binary.Read(r, binary.LittleEndian, blocks); err != nil {
		return Segment{}, ErrBadSegment
	}
	prev := h.Seq
	for i := 0; i < n; i++ {
		blk := blocks[i]
		if blk.Start <= h.Seq || blk.Start >= blk.End || (i > 0 && blk.Start <= prev) {
			return Segment{}, ErrBadSegment
		}
		prev = blk.End
	}
	out.Ack = h.Ack
	out.SACKCount = uint8(n)
	copy(out.SACK[:], blocks)
	return out, nil
}

// ParseSegmentInto is ParseSegment for DATA segments only, with the payload
// copied into dst so that the result is independent of the wire buffer.
// dst must hold at least the payload length (ErrShortBuffer otherwise).
// The returned Segment.Payload aliases dst[:plen]. SACKCount is 0.
// Any problem with b is reported as ErrBadSegment; dst is not touched then.
func ParseSegmentInto(b, dst []byte) (Segment, error) {
	// Starter: parse generically and then copy.
	s, err := ParseSegment(b)
	if err != nil {
		return Segment{}, ErrBadSegment
	}
	if s.Type != SegData {
		return Segment{}, ErrBadSegment
	}
	if len(dst) < len(s.Payload) {
		return Segment{}, ErrShortBuffer
	}
	copy(dst, s.Payload)
	return Segment{Type: s.Type, Flags: s.Flags, Window: s.Window, Seq: s.Seq, Ack: s.Ack, Payload: dst[:len(s.Payload)]}, nil
}

// AppendSegment encodes one segment onto dst and returns the extended slice.
// The encoding is the canonical (unpadded) form accepted by ParseSegment.
//
// For DATA: seq, flags, window and payload are encoded; the ack field on the
// wire is 0. The segment must satisfy the DATA rules of ParseSegment, else
// AppendSegment panics.
// For ACK: seq is the cumulative ack; flags may contain FlagSACK; SACK and
// SACKCount are ignored unless FlagSACK is set. Payload and Ack on the ACK
// argument are ignored. For an ACK with FlagSACK, SACKCount must be
// 1..MaxSACKBlocks and the blocks must satisfy the ACK rules of ParseSegment,
// else AppendSegment panics.
func AppendSegment(dst []byte, s *Segment) []byte {
	// Starter: binary.Write the header through reflection into a scratch
	// buffer, then append copies.
	if s == nil || (s.Type != SegData && s.Type != SegAck) {
		panic("rustbucket: invalid segment type")
	}
	h := wireHeader{Type: s.Type, Flags: s.Flags, Window: s.Window, Seq: s.Seq}
	if s.Type == SegData {
		if s.Flags&^FlagMask != 0 || s.Flags&FlagSACK != 0 || len(s.Payload) > MaxPayload || (len(s.Payload) == 0 && s.Flags&(FlagSYN|FlagFIN) == 0) {
			panic("rustbucket: invalid DATA segment")
		}
		h.Length = uint16(len(s.Payload))
		var buf bytes.Buffer
		if err := binary.Write(&buf, binary.LittleEndian, h); err != nil {
			panic(err)
		}
		dst = append(dst, buf.Bytes()...)
		return append(dst, s.Payload...)
	}
	n := checkACK(s)
	h.Ack = uint32(n)
	var buf bytes.Buffer
	if err := binary.Write(&buf, binary.LittleEndian, h); err != nil {
		panic(err)
	}
	dst = append(dst, buf.Bytes()...)
	for i := 0; i < n; i++ {
		if err := binary.Write(&buf, binary.LittleEndian, s.SACK[i]); err != nil {
			panic(err)
		}
		dst = append(dst, buf.Bytes()[buf.Len()-SACKBlockSize:]...)
	}
	return dst
}

// PaddedACKSize returns the number of wire bytes occupied by a padded ACK
// carrying nblocks SACK blocks: HeaderSize+nblocks*SACKBlockSize rounded up
// to a 16-byte boundary. nblocks must be in 0..MaxSACKBlocks (it panics
// otherwise).
func PaddedACKSize(nblocks int) int {
	if nblocks < 0 || nblocks > MaxSACKBlocks {
		panic("rustbucket: invalid SACK block count")
	}
	raw := HeaderSize + nblocks*SACKBlockSize
	return (raw + 15) &^ 15
}

// AppendPaddedACK encodes an ACK exactly as AppendSegment does, then pads it
// with zero bytes up to PaddedACKSize(len(s.SACK)). Blocks are validated the
// same way.
func AppendPaddedACK(dst []byte, s *Segment) []byte {
	if s == nil || s.Type != SegAck {
		panic("rustbucket: not an ACK")
	}
	nblocks := checkACK(s)
	ack := *s
	ack.SACKCount = uint8(nblocks)
	total := PaddedACKSize(nblocks)
	base := len(dst)
	dst = AppendSegment(dst, &ack)
	for len(dst) < base+total {
		dst = append(dst, 0)
	}
	return dst
}

// checkACK validates an ACK segment and returns the number of blocks to write.
func checkACK(s *Segment) int {
	if s.Flags&^FlagSACK != 0 {
		panic("rustbucket: invalid ACK flags")
	}
	if s.Flags&FlagSACK == 0 {
		return 0
	}
	n := int(s.SACKCount)
	if n == 0 || n > MaxSACKBlocks {
		panic("rustbucket: invalid SACK block count")
	}
	prev := s.Seq
	for i := 0; i < n; i++ {
		blk := s.SACK[i]
		if blk.Start <= s.Seq || blk.Start >= blk.End || (i > 0 && blk.Start <= prev) {
			panic("rustbucket: invalid SACK block")
		}
		prev = blk.End
	}
	return n
}
