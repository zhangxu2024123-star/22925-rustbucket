package rustbucket

import "encoding/binary"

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
	for _, c := range b[from:to] {
		if c != 0 {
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
	if len(b) < HeaderSize {
		return Segment{}, ErrBadSegment
	}
	typ := b[0]
	flags := b[1]
	window := binary.LittleEndian.Uint16(b[2:4])
	seq := binary.LittleEndian.Uint32(b[4:8])
	ackField := binary.LittleEndian.Uint32(b[8:12])
	length := binary.LittleEndian.Uint16(b[12:14])
	reserved := binary.LittleEndian.Uint16(b[14:16])

	var out Segment
	out.Type = typ
	out.Flags = flags
	out.Window = window
	out.Seq = seq
	if typ == SegData {
		if flags&^uint8(FlagMask) != 0 || flags&FlagSACK != 0 {
			return Segment{}, ErrBadSegment
		}
		if reserved != 0 {
			return Segment{}, ErrBadSegment
		}
		if int(length) > MaxPayload || int(length) != len(b)-HeaderSize {
			return Segment{}, ErrBadSegment
		}
		if length == 0 && flags&(FlagSYN|FlagFIN) == 0 {
			return Segment{}, ErrBadSegment
		}
		out.Ack = ackField
		out.Payload = b[HeaderSize:]
		return out, nil
	}
	if typ != SegAck || length != 0 || flags&^uint8(FlagSACK) != 0 {
		return Segment{}, ErrBadSegment
	}
	if reserved != 0 {
		return Segment{}, ErrBadSegment
	}
	if flags&FlagSACK == 0 {
		if ackField != 0 || len(b) != HeaderSize {
			return Segment{}, ErrBadSegment
		}
		return out, nil
	}
	n := int(ackField)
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
	out.Ack = ackField
	out.SACKCount = uint8(n)
	prev := seq
	for i := 0; i < n; i++ {
		off := HeaderSize + i*SACKBlockSize
		start := binary.LittleEndian.Uint32(b[off : off+4])
		end := binary.LittleEndian.Uint32(b[off+4 : off+8])
		if start <= seq || start >= end || (i > 0 && start <= prev) {
			return Segment{}, ErrBadSegment
		}
		prev = end
		out.SACK[i] = SACKBlock{Start: start, End: end}
	}
	return out, nil
}

// ParseSegmentInto is ParseSegment for DATA segments only, with the payload
// copied into dst so that the result is independent of the wire buffer.
// dst must hold at least the payload length (ErrShortBuffer otherwise).
// The returned Segment.Payload aliases dst[:plen]. SACKCount is 0.
// Any problem with b is reported as ErrBadSegment; dst is not touched then.
func ParseSegmentInto(b, dst []byte) (Segment, error) {
	if len(b) < HeaderSize || b[0] != SegData {
		return Segment{}, ErrBadSegment
	}
	flags := b[1]
	if flags&^uint8(FlagMask) != 0 || flags&FlagSACK != 0 {
		return Segment{}, ErrBadSegment
	}
	if b[14] != 0 || b[15] != 0 {
		return Segment{}, ErrBadSegment
	}
	length := binary.LittleEndian.Uint16(b[12:14])
	if int(length) > MaxPayload || int(length) != len(b)-HeaderSize {
		return Segment{}, ErrBadSegment
	}
	if length == 0 && flags&(FlagSYN|FlagFIN) == 0 {
		return Segment{}, ErrBadSegment
	}
	plen := int(length)
	if len(dst) < plen {
		return Segment{}, ErrShortBuffer
	}
	payload := dst[:plen]
	copy(payload, b[HeaderSize:])
	return Segment{
		Type:    SegData,
		Flags:   flags,
		Window:  binary.LittleEndian.Uint16(b[2:4]),
		Seq:     binary.LittleEndian.Uint32(b[4:8]),
		Ack:     binary.LittleEndian.Uint32(b[8:12]),
		Payload: payload,
	}, nil
}

// extend grows dst by n bytes, reusing spare capacity when possible. The new
// bytes have unspecified contents.
func extend(dst []byte, n int) []byte {
	l := len(dst)
	if n <= cap(dst)-l {
		return dst[:l+n]
	}
	return append(dst, make([]byte, n)...)
}

// encodeACKHeaderAndBlocks fills b (which must hold exactly HeaderSize +
// n*SACKBlockSize bytes) with the canonical unpadded ACK encoding.
func encodeACKHeaderAndBlocks(b []byte, s *Segment, n int) {
	b[0] = SegAck
	b[1] = s.Flags
	binary.LittleEndian.PutUint16(b[2:4], s.Window)
	binary.LittleEndian.PutUint32(b[4:8], s.Seq)
	binary.LittleEndian.PutUint32(b[8:12], uint32(n))
	binary.LittleEndian.PutUint16(b[12:14], 0)
	binary.LittleEndian.PutUint16(b[14:16], 0)
	for i := 0; i < n; i++ {
		off := HeaderSize + i*SACKBlockSize
		binary.LittleEndian.PutUint32(b[off:off+4], s.SACK[i].Start)
		binary.LittleEndian.PutUint32(b[off+4:off+8], s.SACK[i].End)
	}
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
	if s == nil || (s.Type != SegData && s.Type != SegAck) {
		panic("rustbucket: invalid segment type")
	}
	if s.Type == SegData {
		plen := len(s.Payload)
		if s.Flags&^uint8(FlagMask) != 0 || s.Flags&FlagSACK != 0 || plen > MaxPayload ||
			(plen == 0 && s.Flags&(FlagSYN|FlagFIN) == 0) {
			panic("rustbucket: invalid DATA segment")
		}
		base := len(dst)
		dst = extend(dst, HeaderSize+plen)
		h := dst[base : base+HeaderSize]
		h[0] = SegData
		h[1] = s.Flags
		binary.LittleEndian.PutUint16(h[2:4], s.Window)
		binary.LittleEndian.PutUint32(h[4:8], s.Seq)
		binary.LittleEndian.PutUint32(h[8:12], 0)
		binary.LittleEndian.PutUint16(h[12:14], uint16(plen))
		binary.LittleEndian.PutUint16(h[14:16], 0)
		copy(dst[base+HeaderSize:], s.Payload)
		return dst
	}
	n := checkACK(s)
	total := HeaderSize + n*SACKBlockSize
	base := len(dst)
	dst = extend(dst, total)
	encodeACKHeaderAndBlocks(dst[base:base+total], s, n)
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
	return (HeaderSize + nblocks*SACKBlockSize + 15) &^ 15
}

// AppendPaddedACK encodes an ACK exactly as AppendSegment does, then pads it
// with zero bytes up to PaddedACKSize(len(s.SACK)). Blocks are validated the
// same way.
func AppendPaddedACK(dst []byte, s *Segment) []byte {
	if s == nil || s.Type != SegAck {
		panic("rustbucket: not an ACK")
	}
	nblocks := checkACK(s)
	total := PaddedACKSize(nblocks)
	raw := HeaderSize + nblocks*SACKBlockSize
	base := len(dst)
	dst = extend(dst, total)
	buf := dst[base : base+total]
	encodeACKHeaderAndBlocks(buf[:raw], s, nblocks)
	for i := raw; i < total; i++ {
		buf[i] = 0
	}
	return dst
}

// checkACK validates an ACK segment and returns the number of blocks to write.
func checkACK(s *Segment) int {
	if s.Flags&^uint8(FlagSACK) != 0 {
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
