package rustbucket

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/big"
	"math/rand"
	"testing"
)

// ---------------------------------------------------------------------------
// Codec oracle: the wire bytes below are built independently of the package
// under test. Nothing here calls AppendSegment/AppendPaddedACK.
// ---------------------------------------------------------------------------

func hiddenPaddedSize(n int) int {
	return (16 + 8*n + 15) &^ 15
}

func hiddenDataWire(flags uint8, window uint16, seq, ack uint32, payload []byte) []byte {
	b := make([]byte, HeaderSize+len(payload))
	b[0] = SegData
	b[1] = flags
	binary.LittleEndian.PutUint16(b[2:4], window)
	binary.LittleEndian.PutUint32(b[4:8], seq)
	binary.LittleEndian.PutUint32(b[8:12], ack)
	binary.LittleEndian.PutUint16(b[12:14], uint16(len(payload)))
	copy(b[16:], payload)
	return b
}

func hiddenAckWire(window uint16, seq uint32, blocks []SACKBlock, padded bool) []byte {
	raw := HeaderSize + len(blocks)*SACKBlockSize
	n := raw
	if padded {
		n = hiddenPaddedSize(len(blocks))
	}
	b := make([]byte, n)
	b[0] = SegAck
	b[2], b[3] = byte(window), byte(window>>8)
	binary.LittleEndian.PutUint32(b[4:8], seq)
	if len(blocks) != 0 {
		b[1] = FlagSACK
		binary.LittleEndian.PutUint32(b[8:12], uint32(len(blocks)))
		for i, blk := range blocks {
			off := 16 + i*8
			binary.LittleEndian.PutUint32(b[off:off+4], blk.Start)
			binary.LittleEndian.PutUint32(b[off+4:off+8], blk.End)
		}
	}
	return b
}

func hiddenExpectPanic(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: expected panic", name)
		}
	}()
	fn()
}

func hiddenBadSegment(t *testing.T, name string, b []byte) {
	t.Helper()
	cp := append([]byte(nil), b...)
	if _, err := ParseSegment(b); !errors.Is(err, ErrBadSegment) {
		t.Errorf("%s: ParseSegment err=%v, want ErrBadSegment", name, err)
	}
	if !bytes.Equal(cp, b) {
		t.Errorf("%s: ParseSegment modified its input", name)
	}
	dst := make([]byte, 4096)
	for i := range dst {
		dst[i] = 0xA5
	}
	if _, err := ParseSegmentInto(b, dst); !errors.Is(err, ErrBadSegment) {
		t.Errorf("%s: ParseSegmentInto err=%v, want ErrBadSegment", name, err)
	}
	untouched := true
	for _, v := range dst {
		if v != 0xA5 {
			untouched = false
			break
		}
	}
	if !untouched {
		t.Errorf("%s: ParseSegmentInto modified dst on error", name)
	}
}

func TestHiddenCodecValidOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(0x22925C0D))
	lengths := []int{0, 1, 2, 17, 63, 64, 65, 255, MaxPayload - 1, MaxPayload}
	for trial := 0; trial < 180; trial++ {
		plen := lengths[rng.Intn(len(lengths))]
		if trial%3 == 0 {
			plen = rng.Intn(MaxPayload + 1)
		}
		flags := uint8(0)
		switch rng.Intn(4) {
		case 0:
			flags = FlagSYN
		case 1:
			flags = FlagFIN
		case 2:
			flags = FlagSYN | FlagFIN
		case 3:
			flags = 0
		}
		if plen == 0 && flags == 0 {
			flags = FlagSYN
		}
		payload := make([]byte, plen)
		for i := range payload {
			payload[i] = byte(rng.Intn(256))
		}
		seq := rng.Uint32()
		window := uint16(rng.Uint32())
		seg := Segment{Type: SegData, Flags: flags, Window: window, Seq: seq, Payload: payload}
		want := hiddenDataWire(flags, window, seq, 0, payload)
		prefix := make([]byte, rng.Intn(9))
		for i := range prefix {
			prefix[i] = byte(rng.Intn(256))
		}
		base := append([]byte(nil), prefix...)
		got := AppendSegment(base, &seg)
		if !bytes.Equal(got, append(append([]byte(nil), prefix...), want...)) {
			t.Fatalf("trial %d: AppendSegment data mismatch", trial)
		}
		decoded, err := ParseSegment(want)
		if err != nil {
			t.Fatalf("trial %d: ParseSegment valid data: %v", trial, err)
		}
		if decoded.Type != SegData || decoded.Flags != flags || decoded.Window != window || decoded.Seq != seq || decoded.Ack != 0 || decoded.SACKCount != 0 || len(decoded.Payload) != plen {
			t.Fatalf("trial %d: decoded data header wrong: %+v", trial, decoded)
		}
		if !bytes.Equal(decoded.Payload, payload) {
			t.Fatalf("trial %d: decoded payload wrong", trial)
		}
		// The ack/timestamp field of a DATA segment is opaque.
		ts := rng.Uint32()
		withTS := append([]byte(nil), want...)
		binary.LittleEndian.PutUint32(withTS[8:12], ts)
		decTS, err := ParseSegment(withTS)
		if err != nil || decTS.Ack != ts {
			t.Fatalf("trial %d: DATA timestamp not echoed: %v %+v", trial, err, decTS)
		}
		// ParseSegmentInto copies and leaves the prefix of dst alone.
		dst := make([]byte, plen+int(rng.Intn(4)))
		for i := range dst {
			dst[i] = 0x5A
		}
		into, err := ParseSegmentInto(withTS, dst)
		if err != nil {
			t.Fatalf("trial %d: ParseSegmentInto: %v", trial, err)
		}
		if into.Type != SegData || into.Flags != flags || into.Window != window || into.Seq != seq || into.Ack != ts || into.SACKCount != 0 || len(into.Payload) != plen {
			t.Fatalf("trial %d: ParseSegmentInto header wrong: %+v", trial, into)
		}
		if !bytes.Equal(into.Payload, payload) {
			t.Fatalf("trial %d: ParseSegmentInto payload wrong", trial)
		}
		if plen > 0 && &into.Payload[0] != &dst[0] {
			t.Fatalf("trial %d: ParseSegmentInto payload does not alias dst", trial)
		}
		for i := plen; i < len(dst); i++ {
			if dst[i] != 0x5A {
				t.Fatalf("trial %d: ParseSegmentInto wrote past payload", trial)
			}
		}
		// Independent of the wire buffer after the copy.
		if plen > 0 {
			old := payload[plen-1]
			withTS[len(withTS)-1] ^= 0xFF
			if into.Payload[plen-1] != old {
				t.Fatalf("trial %d: ParseSegmentInto payload aliases wire buffer", trial)
			}
			short := make([]byte, plen-1)
			for i := range short {
				short[i] = 0x3C
			}
			if _, err := ParseSegmentInto(withTS, short); !errors.Is(err, ErrShortBuffer) {
				t.Fatalf("trial %d: short dst err=%v, want ErrShortBuffer", trial, err)
			}
			for _, v := range short {
				if v != 0x3C {
					t.Fatalf("trial %d: ParseSegmentInto touched dst on ErrShortBuffer", trial)
				}
			}
		}
	}

	// ACK encodings, both plain and SACK-bearing, bare and padded.
	for n := 0; n <= MaxSACKBlocks; n++ {
		for trial := 0; trial < 10; trial++ {
			reserved := uint32(0)
			_ = reserved
			seq := uint32(rng.Intn(1 << 28))
			var blocks []SACKBlock
			cursor := seq + 5 + uint32(rng.Intn(50))
			for i := 0; i < n; i++ {
				start := cursor + uint32(rng.Intn(20))
				end := start + 1 + uint32(rng.Intn(50))
				blocks = append(blocks, SACKBlock{Start: start, End: end})
				cursor = end + 1
			}
			window := uint16(rng.Uint32())
			var sack [MaxSACKBlocks]SACKBlock
			copy(sack[:], blocks)
			seg := Segment{Type: SegAck, Window: window, Seq: seq, SACK: sack}
			if n == 0 {
				// SACKCount/SACK are ignored unless FlagSACK is set.
				seg.SACKCount = uint8(1 + rng.Intn(MaxSACKBlocks))
				for i := range seg.SACK {
					seg.SACK[i] = SACKBlock{Start: 1, End: 2}
				}
			} else {
				seg.Flags = FlagSACK
				seg.SACKCount = uint8(n)
			}
			rawWant := hiddenAckWire(window, seq, blocks, false)
			padWant := hiddenAckWire(window, seq, blocks, true)
			gotRaw := AppendSegment(nil, &seg)
			if !bytes.Equal(gotRaw, rawWant) {
				t.Fatalf("n=%d trial=%d: AppendSegment ACK mismatch\n got %x\nwant %x", n, trial, gotRaw, rawWant)
			}
			gotPad := AppendPaddedACK(nil, &seg)
			if !bytes.Equal(gotPad, padWant) {
				t.Fatalf("n=%d trial=%d: AppendPaddedACK mismatch\n got %x\nwant %x", n, trial, gotPad, padWant)
			}
			if got := PaddedACKSize(n); got != hiddenPaddedSize(n) {
				t.Fatalf("PaddedACKSize(%d)=%d, want %d", n, got, hiddenPaddedSize(n))
			}
			for _, form := range [][]byte{rawWant, padWant} {
				back, err := ParseSegment(form)
				if err != nil {
					t.Fatalf("n=%d trial=%d len=%d: ParseSegment: %v", n, trial, len(form), err)
				}
				if back.Type != SegAck || back.Window != window || back.Seq != seq || back.Ack != uint32(n) || int(back.SACKCount) != n || len(back.Payload) != 0 {
					t.Fatalf("n=%d trial=%d: ACK header wrong: %+v", n, trial, back)
				}
				if n == 0 && back.Flags != 0 {
					t.Fatalf("plain ACK flags=%x", back.Flags)
				}
				if n != 0 && back.Flags != FlagSACK {
					t.Fatalf("SACK ACK flags=%x", back.Flags)
				}
				for i, blk := range blocks {
					if back.SACK[i] != blk {
						t.Fatalf("n=%d trial=%d block %d wrong: %+v", n, trial, i, back.SACK[i])
					}
				}
			}
		}
	}
	for _, bad := range []struct {
		name string
		n    int
	}{{"neg", -1}, {"too-many", MaxSACKBlocks + 1}} {
		n := bad.n
		hiddenExpectPanic(t, "PaddedACKSize "+bad.name, func() { PaddedACKSize(n) })
	}
}

func TestHiddenCodecMalformedOracle(t *testing.T) {
	payload := []byte("0123456789abcdef")
	dataGood := hiddenDataWire(FlagSYN, 4096, 0x11223344, 0, payload)
	for i := 0; i < len(dataGood); i++ {
		hiddenBadSegment(t, "data truncation", dataGood[:i])
	}
	hiddenBadSegment(t, "data extra", append(append([]byte(nil), dataGood...), 0))
	badFlags := []uint8{0x08, 0x10, 0x20, 0x40, 0x80, FlagSACK, FlagSACK | FlagSYN}
	for _, f := range badFlags {
		b := append([]byte(nil), dataGood...)
		b[1] = f
		hiddenBadSegment(t, "data flags", b)
	}
	for _, typ := range []uint8{2, 3, 0x7f, 0xff} {
		b := append([]byte(nil), dataGood...)
		b[0] = typ
		hiddenBadSegment(t, "data type", b)
	}
	for _, off := range []int{14, 15} {
		b := append([]byte(nil), dataGood...)
		b[off] = 1
		hiddenBadSegment(t, "data reserved", b)
	}
	for _, l := range []uint16{0, 1, uint16(len(payload) - 1), uint16(len(payload) + 1), MaxPayload + 1, 0xffff} {
		b := append([]byte(nil), dataGood...)
		binary.LittleEndian.PutUint16(b[12:14], l)
		hiddenBadSegment(t, "data length", b)
	}
	hiddenBadSegment(t, "empty data without flags", hiddenDataWire(0, 1, 2, 0, nil))
	hiddenBadSegment(t, "empty data with ack only", hiddenDataWire(0, 1, 2, 0xdeadbeef, nil))

	plain := hiddenAckWire(77, 12345, nil, false)
	if _, err := ParseSegment(plain); err != nil {
		t.Fatalf("valid plain ACK rejected: %v", err)
	}
	for i := 0; i < HeaderSize; i++ {
		if i == 0 || i == 1 {
			continue
		}
	}
	hiddenBadSegment(t, "plain truncated", plain[:HeaderSize-1])
	hiddenBadSegment(t, "plain extra", append(append([]byte(nil), plain...), 0))
	b := append([]byte(nil), plain...)
	b[12] = 1
	hiddenBadSegment(t, "plain length", b)
	b = append([]byte(nil), plain...)
	b[1] = FlagFIN
	hiddenBadSegment(t, "plain flags", b)
	b = append([]byte(nil), plain...)
	b[14] = 1
	hiddenBadSegment(t, "plain reserved", b)
	b = append([]byte(nil), plain...)
	b[8] = 1
	hiddenBadSegment(t, "plain nonzero ack field", b)
	b = append([]byte(nil), plain...)
	b[0] = 2
	hiddenBadSegment(t, "plain bad type", b)

	blocks := []SACKBlock{{Start: 1000, End: 1020}, {Start: 1030, End: 1040}, {Start: 1050, End: 1060}}
	baseRaw := hiddenAckWire(3000, 990, blocks, false)
	basePad := hiddenAckWire(3000, 990, blocks, true)
	base, err := ParseSegment(baseRaw)
	if err != nil || base.SACKCount != 3 || base.Ack != 3 {
		t.Fatalf("valid SACK ACK rejected: %+v %v", base, err)
	}
	// Every length other than the two canonical forms is malformed.
	for l := 0; l <= 64; l++ {
		if l == len(baseRaw) || l == len(basePad) {
			continue
		}
		if l <= len(baseRaw) {
			hiddenBadSegment(t, "sack truncation", baseRaw[:l])
		}
		if l <= len(basePad) {
			hiddenBadSegment(t, "sack padding truncation", basePad[:l])
		}
	}
	hiddenBadSegment(t, "sack extra", append(append([]byte(nil), basePad...), 0))
	for pos := len(baseRaw); pos < len(basePad); pos++ {
		bb := append([]byte(nil), basePad...)
		bb[pos] = 1
		hiddenBadSegment(t, "sack nonzero padding", bb)
	}
	for _, count := range []uint32{0, 1, 2, 4, MaxSACKBlocks + 1, 0xffffffff} {
		bb := append([]byte(nil), baseRaw...)
		binary.LittleEndian.PutUint32(bb[8:12], count)
		hiddenBadSegment(t, "sack count", bb)
	}
	for _, flag := range []uint8{0, FlagFIN, FlagSYN, FlagSACK | FlagFIN, 0x80, 0x40} {
		bb := append([]byte(nil), baseRaw...)
		bb[1] = flag
		hiddenBadSegment(t, "sack flags", bb)
	}
	bb := append([]byte(nil), baseRaw...)
	bb[12] = 1
	hiddenBadSegment(t, "sack length field", bb)
	bb = append([]byte(nil), baseRaw...)
	bb[15] = 1
	hiddenBadSegment(t, "sack reserved", bb)

	mutate := func(desc string, f func(b []byte)) {
		raw := append([]byte(nil), baseRaw...)
		pad := append([]byte(nil), basePad...)
		f(raw)
		f(pad)
		hiddenBadSegment(t, desc+" raw", raw)
		hiddenBadSegment(t, desc+" padded", pad)
	}
	putBlock := func(b []byte, i int, start, end uint32) {
		off := 16 + i*8
		binary.LittleEndian.PutUint32(b[off:off+4], start)
		binary.LittleEndian.PutUint32(b[off+4:off+8], end)
	}
	mutate("first block at ack", func(b []byte) { putBlock(b, 0, 990, 1020) })
	mutate("first block below ack", func(b []byte) { putBlock(b, 0, 980, 1020) })
	mutate("empty block", func(b []byte) { putBlock(b, 1, 1030, 1030) })
	mutate("reversed block", func(b []byte) { putBlock(b, 1, 1040, 1030) })
	mutate("adjacent blocks", func(b []byte) { putBlock(b, 1, 1020, 1040) })
	mutate("overlapping blocks", func(b []byte) { putBlock(b, 1, 1010, 1040) })
	mutate("unsorted blocks", func(b []byte) { putBlock(b, 0, 1030, 1040); putBlock(b, 1, 1000, 1020) })
	mutate("duplicate blocks", func(b []byte) { putBlock(b, 1, 1000, 1020) })
	mutate("block two at ack", func(b []byte) { putBlock(b, 2, 990, 1000) })
}

func TestHiddenCodecPanicsOracle(t *testing.T) {
	hiddenExpectPanic(t, "nil segment", func() { AppendSegment(nil, nil) })
	hiddenExpectPanic(t, "bad type", func() { AppendSegment(nil, &Segment{Type: 9}) })
	hiddenExpectPanic(t, "data no flags no payload", func() { AppendSegment(nil, &Segment{Type: SegData}) })
	hiddenExpectPanic(t, "data unknown flag", func() { AppendSegment(nil, &Segment{Type: SegData, Flags: 0x40, Payload: []byte("x")}) })
	hiddenExpectPanic(t, "data sack flag", func() {
		AppendSegment(nil, &Segment{Type: SegData, Flags: FlagSYN | FlagSACK, Payload: []byte("x")})
	})
	hiddenExpectPanic(t, "data too big", func() { AppendSegment(nil, &Segment{Type: SegData, Payload: make([]byte, MaxPayload+1)}) })
	hiddenExpectPanic(t, "ack fin flag", func() { AppendSegment(nil, &Segment{Type: SegAck, Flags: FlagFIN}) })
	hiddenExpectPanic(t, "ack sack zero blocks", func() { AppendSegment(nil, &Segment{Type: SegAck, Flags: FlagSACK}) })
	hiddenExpectPanic(t, "ack sack nine blocks", func() {
		AppendSegment(nil, &Segment{Type: SegAck, Flags: FlagSACK, SACKCount: 9})
	})
	for _, bad := range [][2]SACKBlock{
		{{100, 110}, {100, 120}},
		{{100, 110}, {111, 120}},
		{{101, 101}},
		{{101, 105}, {104, 110}},
		{{105, 110}, {104, 120}},
		{{100, 105}},
	} {
		s := &Segment{Type: SegAck, Flags: FlagSACK, Seq: 100, SACKCount: uint8(len(bad))}
		copy(s.SACK[:], bad[:])
		n := len(bad)
		hiddenExpectPanic(t, "ack bad blocks", func() { AppendSegment(nil, s) })
		hiddenExpectPanic(t, "padded ack bad blocks", func() { AppendPaddedACK(nil, s) })
		_ = n
	}
	hiddenExpectPanic(t, "padded ack nil", func() { AppendPaddedACK(nil, nil) })
	hiddenExpectPanic(t, "padded ack data", func() { AppendPaddedACK(nil, &Segment{Type: SegData, Flags: FlagSYN}) })
	hiddenExpectPanic(t, "padded ack flags", func() { AppendPaddedACK(nil, &Segment{Type: SegAck, Flags: FlagFIN}) })
	hiddenExpectPanic(t, "padded ack count", func() {
		AppendPaddedACK(nil, &Segment{Type: SegAck, Flags: FlagSACK, SACKCount: 9})
	})
	plain := &Segment{Type: SegAck, Seq: 42, SACKCount: 3}
	for i := range plain.SACK {
		plain.SACK[i] = SACKBlock{Start: 1, End: 2}
	}
	if got := AppendSegment(nil, plain); len(got) != HeaderSize {
		t.Fatalf("plain ACK with ignored blocks has len %d", len(got))
	}
}

// ---------------------------------------------------------------------------
// Scoreboard oracle: a straightforward per-byte model plus big.Int division.
// ---------------------------------------------------------------------------

type oracleScoreboard struct {
	iss       uint32
	cumAck    uint32
	highWater uint32
	sent      map[uint64]bool
	delivered map[uint64]bool
	acked     uint64
	retrans   uint64
	lost      uint64
}

func newOracleScoreboard(iss uint32) *oracleScoreboard {
	return &oracleScoreboard{iss: iss, cumAck: iss, highWater: iss, sent: make(map[uint64]bool), delivered: make(map[uint64]bool)}
}

func (o *oracleScoreboard) off(seq uint32) uint64 { return uint64(seq - o.iss) }

func (o *oracleScoreboard) onSend(seq, length uint32) {
	if length == 0 {
		return
	}
	if o.off(seq) < o.off(o.highWater) {
		o.retrans++
	}
	end := seq + length
	if o.off(end) > o.off(o.highWater) {
		o.highWater = end
	}
	for x := o.off(seq); x < o.off(end); x++ {
		o.sent[x] = true
	}
}

func (o *oracleScoreboard) onSACK(ack uint32, blocks []SACKBlock) int {
	newly := 0
	if o.off(ack) > o.off(o.cumAck) {
		for x := o.off(o.cumAck); x < o.off(ack); x++ {
			if !o.delivered[x] {
				o.delivered[x] = true
				newly++
			}
		}
		o.cumAck = ack
	}
	for _, blk := range blocks {
		if blk.Start >= blk.End || o.off(blk.End) <= o.off(o.cumAck) {
			continue
		}
		lo := blk.Start
		if o.off(lo) < o.off(o.cumAck) {
			lo = o.cumAck
		}
		for x := o.off(lo); x < o.off(blk.End); x++ {
			if !o.delivered[x] {
				o.delivered[x] = true
				newly++
			}
		}
	}
	o.acked += uint64(newly)
	return newly
}

func (o *oracleScoreboard) outstanding() uint64 {
	var n uint64
	for x := o.off(o.cumAck); x < o.off(o.highWater); x++ {
		if o.sent[x] && !o.delivered[x] {
			n++
		}
	}
	return n
}

func oracleDeliveryRate(acked, elapsed uint64) uint64 {
	if elapsed == 0 || acked == 0 {
		return 0
	}
	num := new(big.Int).Mul(new(big.Int).SetUint64(acked), big.NewInt(1_000_000_000))
	num.Quo(num, new(big.Int).SetUint64(elapsed))
	if !num.IsUint64() {
		return ^uint64(0)
	}
	return num.Uint64()
}

func TestHiddenScoreboardDifferentialOracle(t *testing.T) {
	for trial := 0; trial < 6; trial++ {
		rng := rand.New(rand.NewSource(0x5B22925 + int64(trial)*7919))
		domain := uint32(256 + rng.Intn(1280))
		iss := rng.Uint32()
		if trial == 0 {
			iss = 0xfffff000
		}
		c := NewLeadScoreboard(iss)
		o := newOracleScoreboard(iss)
		for step := 0; step < 550; step++ {
			op := rng.Intn(100)
			switch {
			case op < 42:
				off := uint32(rng.Intn(int(domain)))
				maxLen := domain - off
				if maxLen > 300 {
					maxLen = 300
				}
				length := uint32(rng.Intn(int(maxLen) + 1))
				if rng.Intn(11) == 0 {
					length = 0
				}
				c.OnSend(iss+off, length)
				o.onSend(iss+off, length)
			case op < 86:
				ackOff := uint32(rng.Intn(int(domain) + 1))
				nb := rng.Intn(5)
				var blocks []SACKBlock
				for j := 0; j < nb; j++ {
					a := uint32(rng.Intn(int(domain) + 1))
					b := uint32(rng.Intn(int(domain) + 1))
					blocks = append(blocks, SACKBlock{Start: iss + a, End: iss + b})
				}
				got := c.OnSACK(iss+ackOff, blocks)
				want := o.onSACK(iss+ackOff, blocks)
				if got != want {
					t.Fatalf("trial %d step %d: OnSACK ret=%d, oracle=%d", trial, step, got, want)
				}
			case op < 90:
				c.OnRetransmit()
				o.retrans++
			case op < 94:
				n := uint32(rng.Intn(1000))
				c.OnLost(n)
				o.lost += uint64(n)
			}
			if got, want := c.Outstanding(), o.outstanding(); got != want {
				t.Fatalf("trial %d step %d: Outstanding=%d, oracle=%d", trial, step, got, want)
			}
			if got, want := c.Retransmitted(), o.retrans; got != want {
				t.Fatalf("trial %d step %d: Retransmitted=%d, oracle=%d", trial, step, got, want)
			}
			if got, want := c.Lost(), o.lost; got != want {
				t.Fatalf("trial %d step %d: Lost=%d, oracle=%d", trial, step, got, want)
			}
			if step%4 == 0 {
				elapsedValues := []uint64{0, 1, uint64(1 + rng.Intn(1_000_000)), 999_999_937, ^uint64(0)}
				for _, elapsed := range elapsedValues {
					if got, want := c.DeliveryRate(elapsed), oracleDeliveryRate(o.acked, elapsed); got != want {
						t.Fatalf("trial %d step %d: DeliveryRate(%d)=%d, oracle=%d (acked=%d)", trial, step, elapsed, got, want, o.acked)
					}
				}
			}
		}
	}
}

func TestHiddenScoreboardLargeExactOracle(t *testing.T) {
	const N = 10_000_037
	iss := uint32(0xF0000000)
	s := NewLeadScoreboard(iss)
	s.OnSend(iss, N)
	if got := s.Outstanding(); got != N {
		t.Fatalf("Outstanding after full send=%d, want %d", got, N)
	}
	if got := s.Retransmitted(); got != 0 {
		t.Fatalf("Retransmitted=%d, want 0", got)
	}
	const A = 1_000_003
	if got := s.OnSACK(iss+A, nil); got != A {
		t.Fatalf("cumulative first ack returned %d, want %d", got, A)
	}
	blocks := []SACKBlock{
		{Start: iss + A - 10, End: iss + A + 7},
		{Start: iss + 2_000_000, End: iss + 2_500_000},
		{Start: iss + 3_000_000, End: iss + 3_000_040},
		{Start: iss + 3_000_000, End: iss + 3_000_040},
	}
	if got := s.OnSACK(iss+A, blocks); got != 7+500_000+40 {
		t.Fatalf("SACK batch returned %d, want %d", got, 7+500_000+40)
	}
	if got, want := s.Outstanding(), uint64(N-A-500_047); got != want {
		t.Fatalf("Outstanding after SACK batch=%d, want %d", got, want)
	}
	if got := s.OnSACK(iss+2_500_000, nil); got != 1_499_997-7-500_000 {
		t.Fatalf("second cumulative returned %d", got)
	}
	if got, want := s.Outstanding(), uint64(N-2_500_000-40); got != want {
		t.Fatalf("Outstanding after second cumulative=%d, want %d", got, want)
	}
	if got := s.OnSACK(iss+2_500_000, []SACKBlock{{Start: iss + 2_000_000, End: iss + 2_500_000}}); got != 0 {
		t.Fatalf("old SACK returned %d, want 0", got)
	}
	if got := s.OnSACK(iss+2_500_000, []SACKBlock{{Start: iss + 2_500_063, End: iss + 2_500_200}}); got != 137 {
		t.Fatalf("word-boundary SACK returned %d, want 137", got)
	}
	if got, want := s.Outstanding(), uint64(N-2_500_000-177); got != want {
		t.Fatalf("Outstanding after word-boundary SACK=%d, want %d", got, want)
	}
	if got := s.OnSACK(iss+N, nil); got != N-2_500_000-177 {
		t.Fatalf("final cumulative returned %d, want %d", got, N-2_500_000-177)
	}
	if got := s.Outstanding(); got != 0 {
		t.Fatalf("final Outstanding=%d, want 0", got)
	}
	if got := s.OnSACK(iss+N, nil); got != 0 {
		t.Fatalf("repeated final ack returned %d", got)
	}
	if got := s.OnSACK(iss, nil); got != 0 {
		t.Fatalf("regressing ack returned %d", got)
	}
	acked := uint64(N)
	for _, elapsed := range []uint64{0, 1, 2, 3, 7, 999_999_937, ^uint64(0)} {
		if got, want := s.DeliveryRate(elapsed), oracleDeliveryRate(acked, elapsed); got != want {
			t.Fatalf("DeliveryRate(%d)=%d, want exact %d", elapsed, got, want)
		}
	}
	// SACKing bytes that were never sent still acknowledges them but must not
	// make them outstanding when they are sent later.
	u := NewLeadScoreboard(500)
	u.OnSend(500, 100)
	if got := u.OnSACK(500, []SACKBlock{{Start: 1000, End: 1100}}); got != 100 {
		t.Fatalf("unsent SACK returned %d, want 100", got)
	}
	if got := u.Outstanding(); got != 100 {
		t.Fatalf("unsent SACK changed Outstanding to %d", got)
	}
	u.OnSend(1000, 100)
	if got := u.Outstanding(); got != 100 {
		t.Fatalf("sending previously SACKed bytes made Outstanding=%d, want 100", got)
	}
	if got := u.Retransmitted(); got != 0 {
		t.Fatalf("new high-water send counted as retransmission: %d", got)
	}
}

// ---------------------------------------------------------------------------
// Reassembler oracle: the same map-of-bytes model as the starter contract.
// ---------------------------------------------------------------------------

type oracleReassembler struct {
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

func newOracleReassembler(iss uint32, capacity int, rto int64) *oracleReassembler {
	return &oracleReassembler{iss: iss, nf: iss, capacity: capacity, rtoTicks: rto, pending: make(map[uint32]byte)}
}

func (o *oracleReassembler) off(seq uint32) uint64 { return uint64(seq - o.iss) }

func (o *oracleReassembler) updateTimer(now int64, oldNF uint32) {
	nfOff := o.off(o.nf)
	hasAtNF := false
	anyAbove := false
	for seq := range o.pending {
		off := o.off(seq)
		if off == nfOff {
			hasAtNF = true
		} else if off > nfOff {
			anyAbove = true
		}
	}
	finAbove := o.finSet && !o.finDone && o.off(o.finSeq) > nfOff
	blocked := !hasAtNF && (anyAbove || finAbove)
	if blocked {
		if !o.blocked || o.nf != oldNF {
			o.blockedAt = now
		}
		o.blocked = true
	} else {
		o.blocked = false
	}
}

func (o *oracleReassembler) store(seg *Segment, now int64) StoreResult {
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
	if o.finDone {
		return res
	}
	oldNF := o.nf
	nfOff := o.off(o.nf)
	seqOff := o.off(seg.Seq)
	endOff := seqOff + uint64(plen)
	if endOff > uint64(1)<<31 {
		return res
	}
	winEnd := nfOff + uint64(o.capacity)
	if plen == 0 {
		if seqOff < nfOff || seqOff > winEnd {
			return res
		}
	} else if endOff > nfOff+uint64(o.capacity) {
		return res
	}
	hasFIN := seg.Flags&FlagFIN != 0
	finPos := seg.Seq + uint32(plen)
	if hasFIN && o.off(finPos) < nfOff {
		return res
	}
	if o.finSet {
		if endOff > o.off(o.finSeq) {
			return res
		}
		if hasFIN && finPos != o.finSeq {
			return res
		}
	} else if hasFIN {
		for k := range o.pending {
			if o.off(k) >= endOff {
				return res
			}
		}
	}
	newBytes := 0
	if plen > 0 && endOff > nfOff {
		start := seqOff
		if start < nfOff {
			start = nfOff
		}
		for x := start; x < endOff; x++ {
			key := o.iss + uint32(x)
			if _, ok := o.pending[key]; !ok {
				newBytes++
			}
		}
	}
	finNew := hasFIN && !o.finSet
	if newBytes == 0 && !finNew {
		o.updateTimer(now, oldNF)
		return StoreResult{Status: StoreDuplicate}
	}
	if plen > 0 && endOff > nfOff {
		start := seqOff
		if start < nfOff {
			start = nfOff
		}
		for x := start; x < endOff; x++ {
			key := o.iss + uint32(x)
			if _, ok := o.pending[key]; !ok {
				o.pending[key] = seg.Payload[int(x-seqOff)]
			}
		}
	}
	if finNew {
		o.finSet = true
		o.finSeq = finPos
	}
	o.updateTimer(now, oldNF)
	return StoreResult{Status: StoreAccepted, NewBytes: newBytes}
}

func (o *oracleReassembler) deliver(dst []byte, maxBytes int, now int64) (int, uint8) {
	oldNF := o.nf
	limit := maxBytes
	if limit > len(dst) {
		limit = len(dst)
	}
	if limit < 0 {
		limit = 0
	}
	n := 0
	if !o.finDone {
		for n < limit {
			v, ok := o.pending[o.nf]
			if !ok {
				break
			}
			delete(o.pending, o.nf)
			dst[n] = v
			n++
			o.nf++
			o.delivered++
			o.updateTimer(now, oldNF)
			oldNF = o.nf
		}
	}
	flags := uint8(0)
	if !o.finDone && o.finSet {
		remaining := 0
		for k := range o.pending {
			if o.off(k) < o.off(o.finSeq) {
				remaining++
			}
		}
		if remaining == 0 && o.nf == o.finSeq {
			o.finDone = true
			flags |= FlagFIN
		}
	}
	o.updateTimer(now, oldNF)
	return n, flags
}

func (o *oracleReassembler) expired(now int64) bool {
	return o.blocked && now-o.blockedAt >= o.rtoTicks
}

func TestHiddenReassemblerDifferentialOracle(t *testing.T) {
	for trial := 0; trial < 12; trial++ {
		rng := rand.New(rand.NewSource(0x52534200 + int64(trial)*15485863))
		capacity := 1 + rng.Intn(64)
		rto := int64(1 + rng.Intn(9))
		iss := rng.Uint32()
		if trial%3 == 0 {
			iss = ^uint32(0) - uint32(rng.Intn(300))
		}
		c := NewReassembler(iss, capacity, rto)
		o := newOracleReassembler(iss, capacity, rto)
		now := int64(rng.Intn(5))
		for step := 0; step < 500; step++ {
			now += int64(rng.Intn(4))
			op := rng.Intn(100)
			switch {
			case op < 56:
				nfOff := int64(o.off(o.nf))
				span := uint64(2*capacity + 16)
				offI := nfOff - int64(capacity) - 7 + int64(rng.Intn(int(span)))
				if offI < 0 {
					offI = 0
				}
				off := uint64(offI)
				plen := rng.Intn(11)
				if rng.Intn(8) == 0 {
					plen = capacity + rng.Intn(capacity+1)
				}
				if plen == 0 && rng.Intn(5) != 0 {
					plen = 1 + rng.Intn(8)
				}
				if off+uint64(plen) >= uint64(1)<<31 {
					plen = 0
					off = 0
				}
				flags := uint8(0)
				switch rng.Intn(5) {
				case 0:
					flags = FlagSYN
				case 1:
					flags = FlagFIN
				case 2:
					flags = FlagSYN | FlagFIN
				}
				if plen == 0 && flags == 0 && rng.Intn(5) != 0 {
					flags = FlagSYN
				}
				payload := make([]byte, plen)
				for i := range payload {
					payload[i] = byte(rng.Intn(256))
				}
				seg := &Segment{Type: SegData, Flags: flags, Window: uint16(rng.Uint32()), Seq: iss + uint32(off), Payload: payload}
				if rng.Intn(31) == 0 {
					seg.Flags |= FlagSACK
				}
				if rng.Intn(31) == 0 {
					seg.Type = SegAck
				}
				if rng.Intn(53) == 0 {
					seg = nil
				}
				got := c.Store(seg, now)
				want := o.store(seg, now)
				if got != want {
					t.Fatalf("trial %d step %d: Store=%+v, oracle=%+v (plen=%d flags=%x off=%d nfOff=%d)", trial, step, got, want, plen, flags, off, nfOff)
				}
			case op < 91:
				dlen := rng.Intn(capacity + 10)
				d1 := make([]byte, dlen)
				d2 := make([]byte, dlen)
				maxBytes := rng.Intn(dlen + 3)
				if rng.Intn(10) == 0 {
					maxBytes = -1
				}
				n1, f1 := c.Deliver(d1, maxBytes, now)
				n2, f2 := o.deliver(d2, maxBytes, now)
				if n1 != n2 || f1 != f2 || !bytes.Equal(d1[:n1], d2[:n2]) {
					t.Fatalf("trial %d step %d: Deliver n=%d/%d flags=%x/%x out=%x/%x", trial, step, n1, n2, f1, f2, d1[:n1], d2[:n2])
				}
			}
			if got, want := c.ReceiveNext(), o.nf; got != want {
				t.Fatalf("trial %d step %d: ReceiveNext=%d, oracle=%d", trial, step, got, want)
			}
			if got, want := c.BufferedBytes(), len(o.pending); got != want {
				t.Fatalf("trial %d step %d: BufferedBytes=%d, oracle=%d", trial, step, got, want)
			}
			if got, want := c.ContiguousBytes(), o.delivered; got != want {
				t.Fatalf("trial %d step %d: ContiguousBytes=%d, oracle=%d", trial, step, got, want)
			}
			for _, tt := range []int64{now - 1, now, now + rto - 1, now + rto, now + rto + 7} {
				if got, want := c.Expired(tt), o.expired(tt); got != want {
					t.Fatalf("trial %d step %d: Expired(%d)=%v, oracle=%v", trial, step, tt, got, want)
				}
			}
		}
	}
}

func TestHiddenReassemblerWraparound(t *testing.T) {
	iss := uint32(0xffffffe0)
	r := NewReassembler(iss, 256, 3)
	// 20 bytes at +80, then a fully covered overlap, then an overlap that
	// appends ten new bytes.
	first := make([]byte, 20)
	second := make([]byte, 10)
	third := make([]byte, 20)
	for i := range first {
		first[i] = byte(i)
	}
	for i := range second {
		second[i] = byte(100 + i)
	}
	for i := range third {
		third[i] = byte(200 + i)
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss + 80, Payload: first}, 1); got.Status != StoreAccepted || got.NewBytes != 20 {
		t.Fatalf("out-of-order tail: %+v", got)
	}
	if r.Expired(3) || !r.Expired(4) {
		t.Fatalf("timer should arm at now=1, rto=3: Expired(3)=%v Expired(4)=%v", r.Expired(3), r.Expired(4))
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss + 84, Payload: second}, 5); got.Status != StoreDuplicate || got.NewBytes != 0 {
		t.Fatalf("fully covered overlap: %+v", got)
	}
	if !r.Expired(7) {
		t.Fatalf("a duplicate extended (reset) the stall timer")
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss + 90, Payload: third}, 6); got.Status != StoreAccepted || got.NewBytes != 10 {
		t.Fatalf("overlap appending tail: %+v", got)
	}
	if !r.Expired(8) {
		t.Fatalf("accepted data above a gap reset the stall timer")
	}
	prefix := make([]byte, 80)
	for i := range prefix {
		prefix[i] = byte(i)
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss, Payload: prefix}, 10); got.Status != StoreAccepted || got.NewBytes != 80 {
		t.Fatalf("prefix fill: %+v", got)
	}
	if r.Expired(100) {
		t.Fatalf("gap fill left timer armed")
	}
	want := make([]byte, 0, 110)
	for i := 0; i < 80; i++ {
		want = append(want, byte(i))
	}
	for i := 0; i < 20; i++ {
		want = append(want, byte(i))
	}
	for i := 10; i < 20; i++ {
		want = append(want, byte(200+i))
	}
	dst := make([]byte, 53)
	got := make([]byte, 0, 110)
	for {
		n, flags := r.Deliver(dst, len(dst), 11)
		if flags != 0 {
			t.Fatalf("FIN flag before FIN was stored")
		}
		if n == 0 {
			break
		}
		got = append(got, dst[:n]...)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("wraparound delivery mismatch:\n got %x\nwant %x", got, want)
	}
	if r.ReceiveNext() != iss+110 || r.ContiguousBytes() != 110 || r.BufferedBytes() != 0 {
		t.Fatalf("state next=%#x consumed=%d buffered=%d", r.ReceiveNext(), r.ContiguousBytes(), r.BufferedBytes())
	}
	if got := r.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: iss + 110}, 12); got.Status != StoreAccepted || got.NewBytes != 0 {
		t.Fatalf("FIN store: %+v", got)
	}
	if n, flags := r.Deliver(dst, len(dst), 13); n != 0 || flags != FlagFIN {
		t.Fatalf("FIN delivery: n=%d flags=%x", n, flags)
	}
	if n, flags := r.Deliver(dst, len(dst), 14); n != 0 || flags != 0 {
		t.Fatalf("FIN delivered twice: n=%d flags=%x", n, flags)
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss + 110, Payload: []byte("x")}, 15); got.Status != StoreRejected {
		t.Fatalf("store after FIN delivered: %+v", got)
	}
}

func TestHiddenReassemblerFinBoundaries(t *testing.T) {
	iss := uint32(0xffffff00)
	r := NewReassembler(iss, 16, 2)
	if got := r.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: iss + 16}, 0); got.Status != StoreAccepted || got.NewBytes != 0 {
		t.Fatalf("FIN at window end: %+v", got)
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss + 8, Payload: make([]byte, 9)}, 1); got.Status != StoreRejected {
		t.Fatalf("data crossing FIN accepted: %+v", got)
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss + 8, Payload: make([]byte, 8)}, 1); got.Status != StoreAccepted || got.NewBytes != 8 {
		t.Fatalf("data ending at FIN: %+v", got)
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss + 16, Payload: []byte("x")}, 2); got.Status != StoreRejected {
		t.Fatalf("second FIN or data past FIN: %+v", got)
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss, Payload: make([]byte, 8)}, 3); got.Status != StoreAccepted || got.NewBytes != 8 {
		t.Fatalf("prefix before FIN: %+v", got)
	}
	dst := make([]byte, 32)
	if n, flags := r.Deliver(dst, len(dst), 4); n != 16 || flags != FlagFIN {
		t.Fatalf("final delivery n=%d flags=%x", n, flags)
	}
	if r.ReceiveNext() != iss+16 || r.ContiguousBytes() != 16 || r.BufferedBytes() != 0 {
		t.Fatalf("final state next=%#x consumed=%d buffered=%d", r.ReceiveNext(), r.ContiguousBytes(), r.BufferedBytes())
	}
	// Contradictory FINs and input validation.
	g := NewReassembler(100, 32, 1)
	if got := g.Store(&Segment{Type: SegData, Seq: 110, Payload: []byte("hello")}, 0); got.Status != StoreAccepted {
		t.Fatalf("setup store: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 110}, 1); got.Status != StoreRejected {
		t.Fatalf("FIN contradicting buffered bytes accepted: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 100}, 1); got.Status != StoreRejected {
		t.Fatalf("FIN below NF accepted: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 115}, 1); got.Status != StoreAccepted {
		t.Fatalf("FIN at buffered end: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Seq: 115, Payload: []byte("x")}, 2); got.Status != StoreRejected {
		t.Fatalf("data beyond FIN accepted: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 112, Payload: []byte("ab")}, 2); got.Status != StoreRejected {
		t.Fatalf("second FIN at different position accepted: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegAck, Seq: 100}, 2); got.Status != StoreRejected {
		t.Fatalf("ACK segment accepted by STORE: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Flags: FlagSYN | FlagSACK, Seq: 100, Payload: []byte("z")}, 2); got.Status != StoreRejected {
		t.Fatalf("SACK flag on DATA accepted by Store: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Seq: 100, Payload: make([]byte, MaxPayload+1)}, 2); got.Status != StoreRejected {
		t.Fatalf("oversized payload accepted by Store: %+v", got)
	}
}
