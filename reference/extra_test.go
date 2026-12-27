package rustbucket

import (
	"bytes"
	"encoding/binary"
	"math/big"
	"testing"
)

func TestExtraCodecWordBoundaries(t *testing.T) {
	for _, n := range []int{63, 64, 65, 127, 128, 129} {
		payload := make([]byte, n)
		for i := range payload {
			payload[i] = byte(i*31 + 7)
		}
		wire := AppendSegment(nil, &Segment{Type: SegData, Flags: FlagFIN, Window: 0x1234, Seq: 0xabcdef01, Payload: payload})
		if len(wire) != HeaderSize+n {
			t.Fatalf("n=%d: len=%d", n, len(wire))
		}
		seg, err := ParseSegment(wire)
		if err != nil || !bytes.Equal(seg.Payload, payload) || seg.Window != 0x1234 || seg.Seq != 0xabcdef01 || seg.Flags != FlagFIN {
			t.Fatalf("n=%d: roundtrip failed: %+v %v", n, seg, err)
		}
		b := append([]byte(nil), wire...)
		b[15] = 1
		if _, err := ParseSegment(b); err != ErrBadSegment {
			t.Fatalf("n=%d: reserved nonzero accepted: %v", n, err)
		}
		b = append([]byte(nil), wire...)
		binary.LittleEndian.PutUint16(b[12:14], uint16(n-1))
		if _, err := ParseSegment(b); err != ErrBadSegment {
			t.Fatalf("n=%d: wrong length accepted: %v", n, err)
		}
	}
}

func TestExtraScoreboardStraddlingBlock(t *testing.T) {
	s := NewLeadScoreboard(1000)
	s.OnSend(1000, 500)
	if got := s.OnSACK(1100, []SACKBlock{{1090, 1120}}); got != 100+20 {
		t.Fatalf("straddling cumulative/block returned %d, want 120", got)
	}
	if got := s.Outstanding(); got != 380 {
		t.Fatalf("Outstanding=%d, want 380", got)
	}
	if got := s.OnSACK(1500, nil); got != 380 {
		t.Fatalf("final cumulative returned %d, want 380", got)
	}
	if got := s.Outstanding(); got != 0 {
		t.Fatalf("final Outstanding=%d", got)
	}
	want := new(big.Int).Mul(big.NewInt(500), big.NewInt(1_000_000_000))
	if got := s.DeliveryRate(1); uint64(got) != want.Uint64() {
		t.Fatalf("DeliveryRate(1)=%d, want %d", got, want.Uint64())
	}
}

func TestExtraReassemblerOverlapAndTimer(t *testing.T) {
	iss := uint32(0xffffff00)
	r := NewReassembler(iss, 64, 2)
	if got := r.Store(&Segment{Type: SegData, Seq: iss + 8, Payload: []byte("hello")}, 0); got.Status != StoreAccepted || got.NewBytes != 5 {
		t.Fatalf("tail store: %+v", got)
	}
	if r.Expired(1) || !r.Expired(2) {
		t.Fatal("timer did not arm at now=0 with rto=2")
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss + 8, Payload: []byte("hello")}, 3); got.Status != StoreDuplicate {
		t.Fatalf("duplicate changed state: %+v", got)
	}
	if !r.Expired(4) {
		t.Fatal("duplicate reset the stall timer")
	}
	if got := r.Store(&Segment{Type: SegData, Seq: iss, Payload: []byte("01234567")}, 5); got.Status != StoreAccepted || got.NewBytes != 8 {
		t.Fatalf("prefix store: %+v", got)
	}
	if r.Expired(100) {
		t.Fatal("filling the gap left the timer armed")
	}
	dst := make([]byte, 64)
	if n, flags := r.Deliver(dst, 8, 6); n != 8 || flags != 0 || string(dst[:n]) != "01234567" {
		t.Fatalf("prefix delivery n=%d flags=%x out=%q", n, flags, dst[:n])
	}
	if n, flags := r.Deliver(dst, 64, 7); n != 5 || flags != 0 || string(dst[:n]) != "hello" {
		t.Fatalf("tail delivery n=%d flags=%x out=%q", n, flags, dst[:n])
	}
	if r.ContiguousBytes() != 13 || r.BufferedBytes() != 0 || r.ReceiveNext() != iss+13 {
		t.Fatalf("state next=%#x consumed=%d buffered=%d", r.ReceiveNext(), r.ContiguousBytes(), r.BufferedBytes())
	}
	if got := r.Store(&Segment{Type: SegData, Flags: FlagFIN, Seq: iss + 13}, 8); got.Status != StoreAccepted || got.NewBytes != 0 {
		t.Fatalf("FIN store: %+v", got)
	}
	if n, flags := r.Deliver(dst, 64, 9); n != 0 || flags != FlagFIN {
		t.Fatalf("FIN delivery n=%d flags=%x", n, flags)
	}
}
