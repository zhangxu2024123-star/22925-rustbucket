// Package rustbucket implements a small userspace transport toolkit.
//
// It provides the wire codec, a sender SACK scoreboard, and a receiver
// reassembly bucket for a reliable byte stream carried over a datagram
// network. The package is pure Go and uses only the standard library.
package rustbucket

// Wire constants. The format version is 1; all multi-byte integers on the
// wire are little-endian.
//
//	byte  0      type (SegData=0, SegAck=1)
//	byte  1      flags (FlagSYN=0x01, FlagFIN=0x02, FlagSACK=0x04)
//	u16   2..3   window: receiver advertised free buffer space, in bytes
//	u32   4..7   seq: DATA stream sequence number of the first payload byte,
//	             or the cumulative ACK (the next sequence number expected)
//	u32   8..11  ack: for DATA, timestamp echoed from the last ACK; for ACK,
//	             the SACK block count (at most MaxSACKBlocks)
//	u16   12..13 payload length (DATA only, <= MaxPayload)
//	u16   14..15 reserved, must be zero when encoded
//
//	A DATA segment carries payload bytes at 16..16+len-1. A segment may be
//	empty only when it carries SYN or FIN. A pure ACK has no payload.
//
//	An ACK with FlagSACK set carries `blocks` SACK blocks directly after the
//	header and padding. Each block is 8 bytes: u32 start, u32 end; it
//	describes the received stream range [start, end). Blocks are sorted by
//	start, non-overlapping, non-adjacent, and strictly above ack.
const (
	HeaderSize    = 16
	SACKBlockSize = 8
	MaxSACKBlocks = 8
	MaxPayload    = 1200
	MaxSegSize    = HeaderSize + MaxPayload
	MaxSACKSize   = HeaderSize + MaxSACKBlocks*SACKBlockSize
)

const (
	SegData uint8 = 0
	SegAck  uint8 = 1
)

const (
	FlagSYN  uint8 = 0x01
	FlagFIN  uint8 = 0x02
	FlagSACK uint8 = 0x04
	// FlagMask is the set of defined flag bits. Any other bit is invalid.
	FlagMask = FlagSYN | FlagFIN | FlagSACK
)

// Error values returned by this package.
const (
	// ErrShortBuffer means a caller-provided scratch or output buffer is
	// smaller than the data that has to be written into it.
	ErrShortBuffer = Error("rustbucket: short buffer")
	// ErrBadSegment means the bytes handed to ParseSegment do not encode a
	// structurally valid segment.
	ErrBadSegment = Error("rustbucket: malformed segment")
)

// Error is a tiny comparable error string type (comparable with ==).
type Error string

func (e Error) Error() string { return string(e) }
