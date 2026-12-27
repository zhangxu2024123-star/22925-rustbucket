package rustbucket

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/big"
	"testing"
)

func TestParseRoundTripData(t *testing.T) {
	payload := []byte("rustbucket")
	want := make([]byte, HeaderSize+len(payload))
	want[0] = SegData
	want[1] = FlagSYN
	binary.LittleEndian.PutUint16(want[2:], 4096)
	binary.LittleEndian.PutUint32(want[4:], 0x10203040)
	binary.LittleEndian.PutUint16(want[12:], uint16(len(payload)))
	copy(want[HeaderSize:], payload)
	got := AppendSegment(nil, &Segment{Type: SegData, Flags: FlagSYN, Window: 4096, Seq: 0x10203040, Payload: payload})
	if !bytes.Equal(got, want) {
		t.Fatalf("encoded DATA mismatch:\n got %x\nwant %x", got, want)
	}
	seg, err := ParseSegment(want)
	if err != nil {
		t.Fatal(err)
	}
	if seg.Type != SegData || seg.Flags != FlagSYN || seg.Window != 4096 || seg.Seq != 0x10203040 || seg.Ack != 0 || seg.SACKCount != 0 {
		t.Fatalf("decoded header mismatch: %+v", seg)
	}
	// The timestamp echo is opaque and must be preserved, not validated.
	echoed := append([]byte{}, want...)
	echoed[10] = 0xaa
	if es, err := ParseSegment(echoed); err != nil || es.Ack != 0xaa0000 {
		t.Fatalf("timestamp echo lost: %+v %v", es, err)
	}
	if !bytes.Equal(seg.Payload, payload) || len(seg.Payload) != len(payload) {
		t.Fatalf("decoded payload mismatch: %q", seg.Payload)
	}
	res := append([]byte{}, want...)
	res[15] = 1
	if _, err := ParseSegment(res); !errors.Is(err, ErrBadSegment) {
		t.Fatalf("nonzero reserved accepted: %v", err)
	}
}

func TestAppendPaddedACKBytes(t *testing.T) {
	s := &Segment{Type: SegAck, Flags: FlagSACK, Window: 3000, Seq: 1000, SACKCount: 1}
	s.SACK[0] = SACKBlock{Start: 1100, End: 1200}
	got := AppendPaddedACK(nil, s)
	want := make([]byte, 32)
	want[0] = SegAck
	want[1] = FlagSACK
	binary.LittleEndian.PutUint16(want[2:], 3000)
	binary.LittleEndian.PutUint32(want[4:], 1000)
	binary.LittleEndian.PutUint32(want[8:], 1)
	binary.LittleEndian.PutUint32(want[16:], 1100)
	binary.LittleEndian.PutUint32(want[20:], 1200)
	if !bytes.Equal(got, want) || len(got) != 32 {
		t.Fatalf("padded ACK mismatch:\n got %x\nwant %x", got, want)
	}
	if len(AppendSegment(nil, s)) != HeaderSize+SACKBlockSize {
		t.Fatal("AppendSegment must not pad")
	}
	if len(AppendSegment(make([]byte, 5, 64), &Segment{Type: SegAck, Seq: 7})) != 21 {
		t.Fatal("AppendSegment must append after existing dst bytes")
	}
	back, err := ParseSegment(got)
	if err != nil {
		t.Fatal(err)
	}
	if back.Type != SegAck || back.Flags != FlagSACK || back.Seq != 1000 || back.Ack != 1 || back.SACKCount != 1 || back.SACK[0] != s.SACK[0] {
		t.Fatalf("decoded ACK mismatch: %+v", back)
	}
	bad := append([]byte{}, got...)
	bad[24] = 1
	if _, err := ParseSegment(bad); !errors.Is(err, ErrBadSegment) {
		t.Fatalf("nonzero padding accepted: %v", err)
	}
	// Two blocks fill exactly 32 bytes, no padding; three blocks pad to 48.
	two := &Segment{Type: SegAck, Flags: FlagSACK, Seq: 1000, SACKCount: 2, SACK: [MaxSACKBlocks]SACKBlock{{1100, 1200}, {1300, 1350}}}
	if b := AppendPaddedACK(nil, two); len(b) != 32 || len(AppendSegment(nil, two)) != 32 {
		t.Fatalf("two-block lengths: padded=%d bare=%d", len(AppendPaddedACK(nil, two)), len(AppendSegment(nil, two)))
	}
	three := &Segment{Type: SegAck, Flags: FlagSACK, Seq: 1000, SACKCount: 3, SACK: [MaxSACKBlocks]SACKBlock{{1100, 1200}, {1300, 1350}, {1400, 1410}}}
	if b := AppendPaddedACK(nil, three); len(b) != 48 || b[40] != 0 || len(AppendSegment(nil, three)) != 40 {
		t.Fatalf("three-block lengths: padded=%d bare=%d", len(AppendPaddedACK(nil, three)), len(AppendSegment(nil, three)))
	}
	if PaddedACKSize(0) != 16 || PaddedACKSize(1) != 32 || PaddedACKSize(2) != 32 || PaddedACKSize(3) != 48 || PaddedACKSize(8) != 80 {
		t.Fatalf("PaddedACKSize table wrong: %d %d %d %d %d", PaddedACKSize(0), PaddedACKSize(1), PaddedACKSize(2), PaddedACKSize(3), PaddedACKSize(8))
	}
}

func mustPanic(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: expected panic", name)
		}
	}()
	fn()
}

func TestAppendPanicsOnInvalid(t *testing.T) {
	syn := FlagSYN
	mustPanic(t, "bad type", func() { AppendSegment(nil, &Segment{Type: 9}) })
	mustPanic(t, "data no flags no payload", func() { AppendSegment(nil, &Segment{Type: SegData}) })
	mustPanic(t, "data unknown flag", func() { AppendSegment(nil, &Segment{Type: SegData, Flags: 0x40, Payload: []byte("x")}) })
	mustPanic(t, "data sack flag", func() { AppendSegment(nil, &Segment{Type: SegData, Flags: syn | FlagSACK, Payload: []byte("x")}) })
	mustPanic(t, "data too big", func() { AppendSegment(nil, &Segment{Type: SegData, Payload: make([]byte, MaxPayload+1)}) })
	mustPanic(t, "ack bad flags", func() { AppendSegment(nil, &Segment{Type: SegAck, Flags: FlagFIN}) })
	mustPanic(t, "ack sack no blocks", func() { AppendSegment(nil, &Segment{Type: SegAck, Flags: FlagSACK}) })
	if b := AppendSegment(nil, &Segment{Type: SegAck, Seq: 11, SACKCount: 3}); len(b) != HeaderSize {
		t.Fatalf("plain ACK with ignored blocks: len=%d", len(b))
	}
	badBlocks := [][2]SACKBlock{
		{{100, 110}, {100, 120}},
		{{100, 110}, {111, 120}},
		{{101, 101}, {103, 104}},
		{{101, 105}, {104, 110}},
		{{105, 110}, {104, 120}},
	}
	for _, bb := range badBlocks {
		s := &Segment{Type: SegAck, Flags: FlagSACK, Seq: 100, SACKCount: 2}
		s.SACK[0], s.SACK[1] = bb[0], bb[1]
		mustPanic(t, "bad SACK blocks", func() { AppendSegment(nil, s) })
		mustPanic(t, "bad padded SACK blocks", func() { AppendPaddedACK(nil, s) })
	}
	s := &Segment{Type: SegAck, Flags: FlagSACK, Seq: 100, SACKCount: 1, SACK: [MaxSACKBlocks]SACKBlock{{Start: 100, End: 105}}}
	mustPanic(t, "block at ack", func() { AppendSegment(nil, s) })
}

func TestParseRejectsMalformed(t *testing.T) {
	good := AppendSegment(nil, &Segment{Type: SegData, Flags: FlagSYN, Window: 10, Seq: 5, Payload: []byte("abc")})
	cases := map[string][]byte{
		"short":        good[:HeaderSize-1],
		"bad type":     append([]byte{2}, good[1:]...),
		"bad flag":     append([]byte{0, 0x80}, good[2:]...),
		"len mismatch": append(append([]byte{}, good[:12]...), append([]byte{4, 0}, good[14:]...)...),
		"truncated":    good[:len(good)-1],
		"extra":        append(append([]byte{}, good...), 0),
		"empty data":   append([]byte{SegData, 0}, make([]byte, HeaderSize-2)...),
	}
	ack := make([]byte, HeaderSize)
	ack[0] = SegAck
	cases["ack with length"] = func() []byte { b := append([]byte{}, ack...); b[12] = 1; return b }()
	cases["ack bad flag"] = func() []byte { b := append([]byte{}, ack...); b[1] = FlagFIN; return b }()
	cases["ack with payload"] = append(append([]byte{}, ack...), 1)
	cases["ack reserved"] = func() []byte { b := append([]byte{}, ack...); b[14] = 1; return b }()
	for name, b := range cases {
		if _, err := ParseSegment(b); !errors.Is(err, ErrBadSegment) {
			t.Errorf("%s: err=%v, want ErrBadSegment", name, err)
		}
		if _, err := ParseSegmentInto(b, make([]byte, 32)); !errors.Is(err, ErrBadSegment) {
			t.Errorf("%s: ParseSegmentInto err=%v, want ErrBadSegment", name, err)
		}
	}
	plain, err := ParseSegment(ack)
	if err != nil || plain.Type != SegAck || plain.Flags != 0 || plain.Ack != 0 {
		t.Fatalf("plain ACK rejected: %+v %v", plain, err)
	}
	if _, err := ParseSegmentInto(good, make([]byte, 2)); !errors.Is(err, ErrShortBuffer) {
		t.Fatalf("short dst: err=%v", err)
	}
	if _, err := ParseSegmentInto(ack, make([]byte, 32)); !errors.Is(err, ErrBadSegment) {
		t.Fatalf("ACK into ParseSegmentInto: err=%v", err)
	}
	mk := func(blocks ...SACKBlock) []byte {
		b := make([]byte, HeaderSize, 16+len(blocks)*SACKBlockSize+16)
		b[0], b[1] = SegAck, FlagSACK
		binary.LittleEndian.PutUint16(b[2:], 1234)
		binary.LittleEndian.PutUint32(b[4:], 100)
		binary.LittleEndian.PutUint32(b[8:], uint32(len(blocks)))
		for _, blk := range blocks {
			b = binary.LittleEndian.AppendUint32(b, blk.Start)
			b = binary.LittleEndian.AppendUint32(b, blk.End)
		}
		return b
	}
	badBlocks := map[string][]byte{
		"too many":   mk(SACKBlock{101, 102}, SACKBlock{103, 104}, SACKBlock{105, 106}, SACKBlock{107, 108}, SACKBlock{109, 110}, SACKBlock{111, 112}, SACKBlock{113, 114}, SACKBlock{115, 116}, SACKBlock{117, 118}),
		"at ack":     mk(SACKBlock{100, 102}),
		"below ack":  mk(SACKBlock{90, 102}),
		"empty":      mk(SACKBlock{105, 105}),
		"reversed":   mk(SACKBlock{110, 105}),
		"adjacent":   mk(SACKBlock{105, 110}, SACKBlock{110, 115}),
		"overlap":    mk(SACKBlock{105, 112}, SACKBlock{110, 115}),
		"unsorted":   mk(SACKBlock{120, 125}, SACKBlock{110, 115}),
		"zero count": func() []byte { b := mk(SACKBlock{105, 110}); binary.LittleEndian.PutUint32(b[8:], 0); return b }(),
		"huge count": func() []byte {
			b := mk(SACKBlock{105, 110})
			binary.LittleEndian.PutUint32(b[8:], 0xffffffff)
			return b
		}(),
		"truncated": mk(SACKBlock{105, 110})[:HeaderSize+7],
		"short pad": mk(SACKBlock{105, 110})[:HeaderSize+9],
	}
	for name, b := range badBlocks {
		if _, err := ParseSegment(b); !errors.Is(err, ErrBadSegment) {
			t.Errorf("bad blocks %s: err=%v, want ErrBadSegment (len=%d)", name, err, len(b))
		}
	}
	for _, blks := range [][]SACKBlock{{{105, 110}, {110, 115}}, {{105, 112}, {110, 115}}, {{105, 110}, {109, 115}}} {
		b := mk(blks...)
		for len(b) < PaddedACKSize(len(blks)) {
			b = append(b, 0)
		}
		if _, err := ParseSegment(b); !errors.Is(err, ErrBadSegment) {
			t.Errorf("adjacent/overlap padded accepted: %v", blks)
		}
	}
	for n := 1; n <= MaxSACKBlocks; n++ {
		blks := make([]SACKBlock, n)
		for i := range blks {
			blks[i] = SACKBlock{Start: uint32(200 + i*10), End: uint32(200 + i*10 + 5)}
		}
		bare := mk(blks...)
		pad := append([]byte{}, bare...)
		for len(pad) < PaddedACKSize(n) {
			pad = append(pad, 0)
		}
		for _, form := range [][]byte{bare, pad} {
			got, err := ParseSegment(form)
			if err != nil {
				t.Fatalf("valid n=%d len=%d rejected: %v", n, len(form), err)
			}
			if int(got.SACKCount) != n || got.Ack != uint32(n) || got.Window != 1234 || got.Seq != 100 || got.Type != SegAck || got.Flags != FlagSACK {
				t.Fatalf("valid n=%d decoded wrong: %+v", n, got)
			}
			for i, blk := range blks {
				if got.SACK[i] != blk {
					t.Fatalf("valid n=%d block %d wrong: %+v", n, i, got.SACK[i])
				}
			}
		}
	}
}

func TestParseSegmentIntoDetaches(t *testing.T) {
	raw := AppendSegment(nil, &Segment{Type: SegData, Flags: FlagFIN, Window: 64, Seq: 9, Payload: []byte("hello")})
	dst := make([]byte, 16)
	seg, err := ParseSegmentInto(raw, dst)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] = '?'
	if string(seg.Payload) != "hello" {
		t.Fatalf("payload aliases wire buffer: %q", seg.Payload)
	}
	seg.Payload[0] = 'H'
	if string(dst[:5]) != "Hello" || seg.Seq != 9 || seg.Window != 64 || seg.Flags != FlagFIN || seg.Type != SegData || seg.SACKCount != 0 {
		t.Fatalf("payload does not alias dst or header wrong: %+v", seg)
	}
	zero := AppendSegment(nil, &Segment{Type: SegData, Flags: FlagSYN, Window: 77, Seq: 3})
	seg, err = ParseSegmentInto(zero, nil)
	if err != nil || seg.Seq != 3 || seg.Flags != FlagSYN || seg.Window != 77 || len(seg.Payload) != 0 {
		t.Fatalf("empty SYN: %+v %v", seg, err)
	}
}

func TestScoreboardBasic(t *testing.T) {
	s := NewLeadScoreboard(100)
	if s.Outstanding() != 0 || s.DeliveryRate(1) != 0 || s.OnSACK(100, nil) != 0 {
		t.Fatal("fresh scoreboard must be empty")
	}
	s.OnSend(100, 100)
	s.OnSend(200, 100)
	s.OnSend(200, 100) // pure retransmission
	s.OnSend(150, 10)  // starts below high-water mark
	if got := s.Retransmitted(); got != 2 {
		t.Fatalf("retrans=%d, want 2", got)
	}
	if got := s.Outstanding(); got != 200 {
		t.Fatalf("outstanding=%d, want 200", got)
	}
	if got := s.OnSACK(100, []SACKBlock{{300, 320}}); got != 20 {
		t.Fatalf("SACK for unsent bytes newly acked=%d, want 20", got)
	}
	if got := s.Outstanding(); got != 200 {
		t.Fatalf("unsent SACK must not change outstanding: %d", got)
	}
	if got := s.OnSACK(120, []SACKBlock{{240, 300}, {150, 170}, {170, 180}, {200, 220}, {100, 110}}); got != 20+60+20+10+20+0 {
		t.Fatalf("newly acked=%d, want 130", got)
	}
	if got := s.Outstanding(); got != 70 {
		t.Fatalf("outstanding=%d, want 70", got)
	}
	if got := s.OnSACK(100, []SACKBlock{{150, 170}, {150, 170}}); got != 0 {
		t.Fatalf("duplicate SACK counted %d", got)
	}
	if got := s.OnSACK(300, nil); got != 70 {
		t.Fatalf("cumulative advance newly acked=%d, want 70", got)
	}
	if s.Outstanding() != 0 || s.OnSACK(300, nil) != 0 || s.OnSACK(250, []SACKBlock{{400, 450}}) != 50 {
		t.Fatal("regressed cumulative ack mishandled")
	}
	if got := s.DeliveryRate(1_000_000_000); got != 270 {
		t.Fatalf("rate=%d, want 270", got)
	}
	s.OnLost(500)
	s.OnRetransmit()
	s.OnSend(500, 0)
	if s.Lost() != 500 || s.Retransmitted() != 3 || s.Outstanding() != 0 {
		t.Fatalf("counters lost=%d retrans=%d outstanding=%d", s.Lost(), s.Retransmitted(), s.Outstanding())
	}
}

func TestScoreboardUnsignedRange(t *testing.T) {
	const iss = uint32(0xffffff00)
	s := NewLeadScoreboard(iss)
	seq := func(d uint32) uint32 { return iss + d }
	s.OnSend(iss, 512)
	if got := s.Outstanding(); got != 512 {
		t.Fatalf("outstanding=%d", got)
	}
	if got := s.OnSACK(seq(256), []SACKBlock{{seq(384), seq(512)}}); got != 384 {
		t.Fatalf("newly acked=%d, want 384", got)
	}
	if got := s.Outstanding(); got != 128 {
		t.Fatalf("outstanding=%d, want 128", got)
	}
}

func TestScoreboardRateIsExact(t *testing.T) {
	const step = 123457
	var iss uint32 = 0xfffff000
	s := NewLeadScoreboard(iss)
	cur := iss
	var total uint64
	for i := 0; i < 401; i++ {
		s.OnSend(cur, step)
		if got := s.OnSACK(cur+step, nil); got != step {
			t.Fatalf("iteration %d: newly acked=%d, want %d", i, got, step)
		}
		cur += step
		total += step
	}
	// With elapsedNs == 1 the true rate total*1e9 is above 2^53, so a
	// float64 route loses low bits. The reference value is computed exactly.
	const elapsed = 1
	num := new(big.Int).Mul(new(big.Int).SetUint64(total), big.NewInt(1_000_000_000))
	num.Quo(num, new(big.Int).SetUint64(elapsed))
	if got, want := s.DeliveryRate(elapsed), num.Uint64(); got != want {
		t.Fatalf("rate=%d, want exact %d (float64 would give %d)", got, want, uint64(float64(total)*1e9/float64(elapsed)))
	}
	h := NewLeadScoreboard(5)
	h.OnSend(5, 1)
	if got := h.OnSACK(6, nil); got != 1 {
		t.Fatalf("single byte acked=%d", got)
	}
	if got := h.DeliveryRate(300_000_000); got != 3 {
		t.Fatalf("1e9/3e8 = %d, want 3", got)
	}
	if got := h.DeliveryRate(0); got != 0 {
		t.Fatalf("zero elapsed: %d", got)
	}
}

func TestReassemblerReorderAndFIN(t *testing.T) {
	r := NewReassembler(1000, 64, 10)
	if r.Expired(100) {
		t.Fatal("fresh receiver must not be expired")
	}
	if got := r.Store(&Segment{Type: SegData, Seq: 1005, Payload: []byte("world")}, 1); got.Status != StoreAccepted || got.NewBytes != 5 {
		t.Fatalf("store out-of-order: %+v", got)
	}
	if r.ReceiveNext() != 1000 || r.BufferedBytes() != 5 || r.ContiguousBytes() != 0 {
		t.Fatal("unexpected state after out-of-order store")
	}
	if r.Expired(10) || !r.Expired(11) {
		t.Fatal("stall timer should fire 10 ticks after the gap appeared")
	}
	if got := r.Store(&Segment{Type: SegData, Seq: 1000, Payload: []byte("hello")}, 20); got.Status != StoreAccepted || got.NewBytes != 5 {
		t.Fatalf("store filling gap: %+v", got)
	}
	if r.Expired(25) {
		t.Fatal("timer must be disarmed when the gap is filled")
	}
	if got := r.Store(&Segment{Type: SegData, Seq: 1000, Payload: []byte("hello")}, 20); got.Status != StoreDuplicate || got.NewBytes != 0 {
		t.Fatalf("duplicate in-order: %+v", got)
	}
	out := make([]byte, 3)
	n, flags := r.Deliver(out, 3, 26)
	if n != 3 || string(out) != "hel" || flags != 0 {
		t.Fatalf("partial delivery n=%d flags=%d out=%q", n, flags, out)
	}
	if n, _ := r.Deliver(nil, 0, 27); n != 0 {
		t.Fatalf("zero-limit delivered %d", n)
	}
	rest := make([]byte, 16)
	n, flags = r.Deliver(rest, 16, 30)
	if n != 7 || string(rest[:7]) != "loworld" || flags != 0 {
		t.Fatalf("deliver tail n=%d flags=%d out=%q", n, flags, rest[:n])
	}
	if r.BufferedBytes() != 0 || r.ReceiveNext() != 1010 || r.ContiguousBytes() != 10 || r.Expired(1000) {
		t.Fatalf("state after drain: next=%d buffered=%d consumed=%d", r.ReceiveNext(), r.BufferedBytes(), r.ContiguousBytes())
	}
	if got := r.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 1010}, 31); got.Status != StoreAccepted || got.NewBytes != 0 {
		t.Fatalf("FIN-only segment: %+v", got)
	}
	if got := r.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 1010}, 32); got.Status != StoreDuplicate || got.NewBytes != 0 {
		t.Fatalf("duplicate FIN: %+v", got)
	}
	n, flags = r.Deliver(rest, 8, 33)
	if n != 0 || flags != FlagFIN {
		t.Fatalf("FIN not reported: n=%d flags=%x", n, flags)
	}
	if n, flags = r.Deliver(rest, 8, 34); n != 0 || flags != 0 {
		t.Fatalf("FIN reported twice: n=%d flags=%x", n, flags)
	}
	if got := r.Store(&Segment{Type: SegData, Seq: 1010, Payload: []byte("late")}, 35); got.Status != StoreRejected {
		t.Fatalf("store after FIN delivered: %+v", got)
	}
	if r.Expired(1000) || r.ContiguousBytes() != 10 || r.ReceiveNext() != 1010 {
		t.Fatal("finished stream changed state")
	}
}

func TestReassemblerWindowAndFinRules(t *testing.T) {
	r2 := NewReassembler(0, 32, 5)
	if got := r2.Store(&Segment{Type: SegData, Seq: 32, Payload: []byte("x")}, 0); got.Status != StoreRejected {
		t.Fatalf("segment past window accepted: %+v", got)
	}
	if got := r2.Store(&Segment{Type: SegData, Seq: 25, Payload: []byte("abcdefgh")}, 0); got.Status != StoreRejected || got.NewBytes != 0 {
		t.Fatalf("segment straddling window end accepted: %+v", got)
	}
	if got := r2.Store(&Segment{Type: SegData, Seq: 25, Payload: []byte("abcdefg")}, 1); got.Status != StoreAccepted || got.NewBytes != 7 {
		t.Fatalf("out-of-order tail: %+v", got)
	}
	if got := r2.Store(&Segment{Type: SegData, Seq: 25, Payload: []byte("abcdefg")}, 2); got.Status != StoreDuplicate || got.NewBytes != 0 {
		t.Fatalf("duplicate tail: %+v", got)
	}

	// First writer wins on overlap; newer bytes are still appended.
	r4 := NewReassembler(100, 32, 5)
	if got := r4.Store(&Segment{Type: SegData, Seq: 100, Payload: []byte("hello")}, 0); got.Status != StoreAccepted || got.NewBytes != 5 {
		t.Fatalf("prefix: %+v", got)
	}
	if got := r4.Store(&Segment{Type: SegData, Seq: 103, Payload: []byte("LO!")}, 1); got.Status != StoreAccepted || got.NewBytes != 1 {
		t.Fatalf("overlap must keep first-written bytes: %+v", got)
	}
	if got := r4.Store(&Segment{Type: SegData, Seq: 100, Payload: []byte("help!")}, 2); got.Status != StoreDuplicate || got.NewBytes != 0 {
		t.Fatalf("fully covered overlap: %+v", got)
	}
	if got := r4.Store(&Segment{Type: SegData, Seq: 110, Payload: []byte("NEW")}, 3); got.Status != StoreAccepted || got.NewBytes != 3 {
		t.Fatalf("second hole: %+v", got)
	}
	dst := make([]byte, 64)
	if n, flags := r4.Deliver(dst, 3, 4); n != 3 || flags != 0 || string(dst[:n]) != "hel" {
		t.Fatalf("partial drain n=%d flags=%x out=%q", n, flags, dst[:n])
	}
	if n, flags := r4.Deliver(dst, 64, 5); n != 3 || flags != 0 || string(dst[:n]) != "lo!" {
		t.Fatalf("blocked at second hole n=%d flags=%x out=%q", n, flags, dst[:n])
	}
	if r4.Expired(9) || !r4.Expired(10) {
		t.Fatal("stall timer must re-arm at now=5 after partial delivery")
	}
	if got := r4.Store(&Segment{Type: SegData, Seq: 106, Payload: []byte("abcd")}, 11); got.Status != StoreAccepted || got.NewBytes != 4 {
		t.Fatalf("fill second hole: %+v", got)
	}
	if r4.Expired(100) {
		t.Fatal("timer must be disarmed once the gap is filled")
	}
	if n, flags := r4.Deliver(dst, 64, 12); n != 7 || flags != 0 || string(dst[:n]) != "abcdNEW" {
		t.Fatalf("deliver second hole n=%d flags=%x out=%q", n, flags, dst[:n])
	}
	if got := r4.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 113}, 13); got.Status != StoreAccepted || got.NewBytes != 0 {
		t.Fatalf("FIN-only segment: %+v", got)
	}
	if n, flags := r4.Deliver(dst, 64, 14); n != 0 || flags != FlagFIN {
		t.Fatalf("FIN not reported: n=%d flags=%x", n, flags)
	}
	if n, flags := r4.Deliver(dst, 64, 15); n != 0 || flags != 0 {
		t.Fatalf("FIN reported twice: n=%d flags=%x", n, flags)
	}
	if got := r4.Store(&Segment{Type: SegData, Seq: 113, Payload: []byte("z")}, 16); got.Status != StoreRejected {
		t.Fatalf("store after FIN delivered: %+v", got)
	}

	// A recorded FIN bounds all later data and must stay where it was set.
	f := NewReassembler(200, 16, 2)
	if got := f.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 204, Payload: []byte("mnop")}, 0); got.Status != StoreAccepted || got.NewBytes != 4 {
		t.Fatalf("FIN with data: %+v", got)
	}
	if got := f.Store(&Segment{Type: SegData, Seq: 206, Payload: []byte("XY")}, 1); got.Status != StoreDuplicate || got.NewBytes != 0 {
		t.Fatalf("data fully covered by buffered bytes: %+v", got)
	}
	if got := f.Store(&Segment{Type: SegData, Seq: 207, Payload: []byte("Zz")}, 1); got.Status != StoreRejected {
		t.Fatalf("data crossing recorded FIN accepted: %+v", got)
	}
	if got := f.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 206, Payload: []byte("XY")}, 1); got.Status != StoreDuplicate {
		t.Fatalf("earlier FIN at the same position is redundant: %+v", got)
	}
	if got := f.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 210}, 2); got.Status != StoreRejected {
		t.Fatalf("contradictory FIN accepted: %+v", got)
	}
	if got := f.Store(&Segment{Type: SegData, Seq: 203, Payload: []byte("abcdef")}, 2); got.Status != StoreRejected {
		t.Fatalf("data beyond recorded FIN accepted: %+v", got)
	}
	if got := f.Store(&Segment{Type: SegData, Seq: 203, Payload: []byte("abcde")}, 2); got.Status != StoreAccepted || got.NewBytes != 1 {
		t.Fatalf("data ending at recorded FIN: %+v", got)
	}
	if got := f.Store(&Segment{Type: SegData, Seq: 200, Payload: []byte("012")}, 3); got.Status != StoreAccepted || got.NewBytes != 3 {
		t.Fatalf("prefix before FIN: %+v", got)
	}
	if n, flags := f.Deliver(dst, 64, 4); n != 8 || flags != FlagFIN || string(dst[:n]) != "012amnop" {
		t.Fatalf("final delivery n=%d flags=%x out=%q", n, flags, dst[:n])
	}
	if f.ReceiveNext() != 208 || f.ContiguousBytes() != 8 || f.BufferedBytes() != 0 {
		t.Fatalf("final state next=%d consumed=%d buffered=%d", f.ReceiveNext(), f.ContiguousBytes(), f.BufferedBytes())
	}
	if got := f.Store(&Segment{Type: SegData, Seq: 200, Payload: []byte("late")}, 5); got.Status != StoreRejected {
		t.Fatalf("store after FIN delivered: %+v", got)
	}

	// Zero-length data segments need SYN or FIN, and FIN-only segments obey
	// the same window test as data segments.
	g := NewReassembler(0, 8, 1)
	if got := g.Store(&Segment{Type: SegData, Seq: 0}, 0); got.Status != StoreRejected {
		t.Fatalf("empty DATA without flags accepted: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Seq: 9}, 0); got.Status != StoreRejected {
		t.Fatalf("empty DATA beyond window accepted: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Flags: FlagSYN, Seq: 9}, 0); got.Status != StoreRejected {
		t.Fatalf("empty SYN beyond window accepted: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 8}, 1); got.Status != StoreAccepted || got.NewBytes != 0 {
		t.Fatalf("FIN at window end: %+v", got)
	}
	if got := g.Store(&Segment{Type: SegData, Flags: FlagSYN, Seq: 4}, 1); got.Status != StoreDuplicate {
		t.Fatalf("in-window empty SYN: %+v", got)
	}
}
func TestReassemblerFINWithData(t *testing.T) {
	r := NewReassembler(500, 100, 3)
	if got := r.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 514, Payload: []byte("mnop")}, 0); got.Status != StoreAccepted || got.NewBytes != 4 {
		t.Fatalf("FIN+data ahead: %+v", got)
	}
	if got := r.Store(&Segment{Type: SegData, Flags: FlagSYN, Seq: 500, Payload: []byte("abcdefghijk")}, 1); got.Status != StoreAccepted || got.NewBytes != 11 {
		t.Fatalf("prefix: %+v", got)
	}
	dst := make([]byte, 64)
	if n, flags := r.Deliver(dst, 11, 5); n != 11 || flags != 0 || string(dst[:11]) != "abcdefghijk" {
		t.Fatalf("first delivery n=%d flags=%x out=%q", n, flags, dst[:n])
	}
	if r.Expired(7) || !r.Expired(8) {
		t.Fatal("timer must re-arm at now=5 when NF advances into the gap behind buffered bytes")
	}
	if n, flags := r.Deliver(dst, 64, 6); n != 0 || flags != 0 {
		t.Fatalf("blocked delivery n=%d flags=%x", n, flags)
	}
	if got := r.Store(&Segment{Type: SegData, Seq: 500, Payload: []byte("abc")}, 6); got.Status != StoreDuplicate || got.NewBytes != 0 {
		t.Fatalf("old duplicate: %+v", got)
	}
	if got := r.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: 514, Payload: []byte("mnop")}, 6); got.Status != StoreDuplicate || got.NewBytes != 0 {
		t.Fatalf("buffered FIN duplicate: %+v", got)
	}
	if !r.Expired(8) {
		t.Fatal("duplicates must not re-arm the stall timer")
	}
	if got := r.Store(&Segment{Type: SegData, Seq: 512, Payload: []byte("nop")}, 8); got.Status != StoreAccepted || got.NewBytes != 2 {
		t.Fatalf("retransmit overlapping only buffered bytes: %+v", got)
	}
	if n, flags := r.Deliver(dst, 64, 8); n != 0 || flags != 0 {
		t.Fatalf("delivery with gap: n=%d flags=%x", n, flags)
	}
	if got := r.Store(&Segment{Type: SegData, Seq: 511, Payload: []byte("l")}, 9); got.Status != StoreAccepted || got.NewBytes != 1 {
		t.Fatalf("last gap byte: %+v", got)
	}
	// 511='l' is new; 512 and 513 are new ("no"), and 514..517 keep the
	// first-written bytes "mnop".
	dn, df := r.Deliver(dst, 64, 10)
	if dn != 7 || df != FlagFIN || string(dst[:7]) != "lnomnop" {
		t.Fatalf("final delivery n=%d flags=%x out=%q", dn, df, dst[:dn])
	}
	if r.ReceiveNext() != 518 || r.ContiguousBytes() != 18 || r.Expired(100) || r.BufferedBytes() != 0 {
		t.Fatalf("final state next=%d consumed=%d buffered=%d", r.ReceiveNext(), r.ContiguousBytes(), r.BufferedBytes())
	}
}
