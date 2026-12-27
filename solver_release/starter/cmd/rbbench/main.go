// Command rbbench is the public workload driver for the rustbucket package.
//
// It runs deterministic, checksummed workloads against the package. The
// numbers are useful for comparing your implementation with the frozen starter
// on the same machine. The hidden grader uses the same kinds of workloads with
// different seeds, sizes and block layouts; it also checks the digests.
package main

import (
	"flag"
	"fmt"
	"runtime"
	"time"

	rb "rustbucket"
)

func mix(h, v uint64) uint64 {
	h ^= v
	return h * 1099511628211
}

func codecBench(seed int64) uint64 {
	const iters = 30000
	const plen = 173
	payload := make([]byte, plen)
	for i := range payload {
		payload[i] = byte(int(seed) + i*131 + i/7)
	}
	base := uint32(seed) + 1000
	var blocks [rb.MaxSACKBlocks]rb.SACKBlock
	blocks[0] = rb.SACKBlock{Start: base + 1000, End: base + 1100}
	blocks[1] = rb.SACKBlock{Start: base + 1200, End: base + 1250}
	blocks[2] = rb.SACKBlock{Start: base + 1260, End: base + 1500}
	var dst [plen]byte
	var wire, ackWire []byte
	h := uint64(1469598103934665603)
	for i := 0; i < iters; i++ {
		st := rb.Segment{Type: rb.SegData, Flags: rb.FlagSYN, Window: uint16(4096 + i&1023), Seq: base, Payload: payload}
		wire = rb.AppendSegment(wire[:0], &st)
		ps, err := rb.ParseSegment(wire)
		if err != nil {
			panic(err)
		}
		h = mix(h, uint64(ps.Type)|uint64(ps.Flags)<<8|uint64(ps.Window)<<16|uint64(ps.Seq)<<32|uint64(ps.Ack))
		h = mix(h, uint64(ps.Payload[0])|uint64(ps.Payload[plen-1])<<8|uint64(len(ps.Payload))<<16)
		// A DATA segment's wire ack field is an opaque timestamp echo.
		ts := uint32(i)*2654435761 + uint32(seed)
		wire[8], wire[9], wire[10], wire[11] = byte(ts), byte(ts>>8), byte(ts>>16), byte(ts>>24)
		pe, err := rb.ParseSegment(wire)
		if err != nil || pe.Ack != ts {
			panic("timestamp echo")
		}
		h = mix(h, uint64(pe.Ack))

		pi, err := rb.ParseSegmentInto(wire, dst[:])
		if err != nil {
			panic(err)
		}
		h = mix(h, uint64(pi.Payload[0])|uint64(pi.Payload[plen-1])<<8|uint64(pi.Seq))
		dst[0] ^= byte(i)
		_ = dst[plen-1]

		ack := rb.Segment{Type: rb.SegAck, Flags: rb.FlagSACK, Window: uint16(2048 + i&255), Seq: base, SACKCount: 3, SACK: blocks}
		ackWire = rb.AppendPaddedACK(ackWire[:0], &ack)
		pa, err := rb.ParseSegment(ackWire)
		if err != nil {
			panic(err)
		}
		h = mix(h, uint64(pa.Flags)|uint64(pa.Seq)<<8|uint64(pa.SACKCount)<<16|uint64(pa.SACK[0].Start)<<32)
		h = mix(h, uint64(pa.SACK[1].Start)|uint64(pa.SACK[2].End)<<32|uint64(pa.Ack))
	}
	return h
}

func fillChunk(buf []byte, off, seed, round int) {
	for j := range buf {
		buf[j] = byte(off + j*131 + seed*17 + round*29)
	}
}

func reasmBench(seed int64) uint64 {
	const capacity = 8192
	const chunk = 32
	const segments = capacity / chunk
	const rounds = 2
	h := uint64(1469598103934665603)
	dst := make([]byte, 512)
	buf := make([]byte, chunk)
	var now int64
	for round := 0; round < rounds; round++ {
		iss := uint32(seed) + uint32(round)*977
		r := rb.NewReassembler(iss, capacity, 7)
		for i := segments - 1; i >= 1; i-- {
			off := i * chunk
			fillChunk(buf, off, int(seed), round)
			res := r.Store(&rb.Segment{Type: rb.SegData, Seq: iss + uint32(off), Payload: buf}, now)
			h = mix(h, uint64(res.Status)|uint64(res.NewBytes)<<8)
			now++
		}
		fillChunk(buf, 0, int(seed), round)
		res := r.Store(&rb.Segment{Type: rb.SegData, Seq: iss, Payload: buf}, now)
		h = mix(h, uint64(res.Status)|uint64(res.NewBytes)<<8)
		now++
		for {
			n, flags := r.Deliver(dst, len(dst), now)
			for j := 0; j < n; j += 17 {
				h = mix(h, uint64(dst[j]))
			}
			h = mix(h, uint64(n)|uint64(flags)<<16)
			now++
			if n == 0 {
				break
			}
		}
		fres := r.Store(&rb.Segment{Type: rb.SegData, Flags: rb.FlagFIN, Seq: iss + capacity}, now)
		n, flags := r.Deliver(dst, len(dst), now)
		h = mix(h, uint64(fres.Status)|uint64(fres.NewBytes)<<8|uint64(n)<<16|uint64(flags)<<24)
		h = mix(h, r.ContiguousBytes()|uint64(r.BufferedBytes())<<32|uint64(r.ReceiveNext()-(iss+capacity))<<40)
		now++
	}
	return h
}

func scoreboardBench(seed int64) uint64 {
	const total = 8 << 20
	const seg = 1460
	const steps = 16
	iss := uint32(seed)
	s := rb.NewLeadScoreboard(iss)
	h := uint64(1469598103934665603)
	for off := 0; off < total; off += seg {
		n := seg
		if off+n > total {
			n = total - off
		}
		s.OnSend(iss+uint32(off), uint32(n))
	}
	h = mix(h, s.Outstanding())
	h = mix(h, s.Retransmitted())
	for i := 0; i < 64; i++ {
		s.OnSend(iss+uint32((i*7919)%total), 100)
		s.OnLost(73)
		s.OnRetransmit()
	}
	h = mix(h, s.Retransmitted())
	h = mix(h, s.Lost())
	stepSize := total / steps
	for k := 0; k < steps; k++ {
		cum := iss + uint32(k*stepSize)
		h = mix(h, uint64(s.OnSACK(cum, nil)))
		lo := uint32(k*stepSize + stepSize/4)
		blocks := []rb.SACKBlock{
			{Start: iss + lo, End: iss + lo + uint32(stepSize/4)},
			{Start: iss + lo + uint32(stepSize/2), End: iss + lo + uint32(stepSize/2) + uint32(stepSize/4-16)},
		}
		h = mix(h, uint64(s.OnSACK(cum, blocks)))
		h = mix(h, s.Outstanding())
	}
	h = mix(h, uint64(s.OnSACK(iss+total, nil)))
	h = mix(h, s.Outstanding())
	h = mix(h, s.DeliveryRate(1234567890))
	h = mix(h, s.DeliveryRate(0))
	h = mix(h, s.DeliveryRate(1))
	h = mix(h, s.DeliveryRate(^uint64(0)))
	return h
}

func main() {
	workload := flag.String("workload", "all", "codec, reasm, scoreboard, or all")
	seed := flag.Int64("seed", 2026122801, "workload seed")
	reps := flag.Int("reps", 1, "repeat each workload and report the average time")
	flag.Parse()
	if *reps < 1 {
		*reps = 1
	}
	runtime.GOMAXPROCS(1)
	run := func(name string, fn func(int64) uint64) {
		var total int64
		var h uint64
		for k := 0; k < *reps; k++ {
			start := time.Now()
			h = fn(*seed)
			total += time.Since(start).Nanoseconds()
		}
		ns := total / int64(*reps)
		fmt.Printf("{\"workload\":%q,\"ns\":%d,\"digest\":\"%016x\",\"seed\":%d,\"reps\":%d}\n", name, ns, h, *seed, *reps)
	}
	switch *workload {
	case "codec":
		run("codec", codecBench)
	case "reasm":
		run("reasm", reasmBench)
	case "scoreboard":
		run("scoreboard", scoreboardBench)
	case "all":
		run("codec", codecBench)
		run("reasm", reasmBench)
		run("scoreboard", scoreboardBench)
	default:
		fmt.Println("unknown workload")
	}
}
