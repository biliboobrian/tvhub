package stream

import (
	"testing"
	"time"
)

// ---- synthetic MPEG-TS source -------------------------------------------

const (
	genPMT   = 0x30
	genVideo = 0x31
	genAudio = 0x34
)

// gen produces a minimal but valid TS: one packet per frame.
type gen struct {
	cc    map[int]byte
	audio bool
}

func newGen(audio bool) *gen { return &gen{cc: map[int]byte{}, audio: audio} }

func (g *gen) psi() []byte {
	streams := []pmtStream{{streamType: 0x1B, pid: genVideo}}
	if g.audio {
		streams = append(streams, pmtStream{streamType: 0x0F, pid: genAudio})
	}
	return append(buildPAT(genPMT), buildPMT(genPMT, genVideo, 0, streams)...)
}

// frame builds the packet of one frame. tag+seq make its content unique.
func (g *gen) frame(pid int, tag byte, seq int, dts int64, key bool) []byte {
	const payload = 19 + 8 // PES header + content
	pkt := make([]byte, tsPacket)
	g.cc[pid] = (g.cc[pid] + 1) & 0x0F
	pkt[0], pkt[1], pkt[2], pkt[3] = 0x47, 0x40|byte(pid>>8), byte(pid), 0x30|g.cc[pid]
	af := tsPacket - 4 - 1 - payload
	pkt[4], pkt[5] = byte(af), 0x10 // PCR present
	if key {
		pkt[5] |= 0x40 // random access
	}
	putPCR(pkt[6:], dts)
	for i := 12; i < 5+af; i++ {
		pkt[i] = 0xFF
	}
	p := pkt[5+af:]
	copy(p, []byte{0, 0, 1, 0xE0, 0, 0, 0x80, 0xC0, 10, 0x31, 0, 1, 0, 1, 0x11, 0, 1, 0, 1})
	putTS(p[9:], dts+2*3600) // PTS > DTS, as with B-frames
	putTS(p[14:], dts)
	p[19], p[20], p[21], p[22], p[23] = tag, byte(seq>>24), byte(seq>>16), byte(seq>>8), byte(seq)
	return pkt
}

// video returns frames [from, to) of a stream whose frame n has the content
// (tag, n) and the DTS base+n*3600. A keyframe every 10 frames.
func (g *gen) video(tag byte, from, to int, base int64) []byte {
	var out []byte
	for n := from; n < to; n++ {
		if n%10 == 0 {
			out = append(out, g.psi()...)
		}
		out = append(out, g.frame(genVideo, tag, n, base+int64(n)*3600, n%10 == 0)...)
		if g.audio {
			out = append(out, g.frame(genAudio, tag, n, base+int64(n)*3600, true)...)
		}
	}
	return out
}

// ---- output checker -----------------------------------------------------

type outFrame struct {
	tag byte
	seq int
	dts int64
	pts int64
	pcr int64
	key bool
}

// check verifies what a player needs (known PIDs, continuity counters,
// increasing DTS) and returns the video frames.
func check(t *testing.T, data []byte) []outFrame {
	t.Helper()
	if len(data)%tsPacket != 0 {
		t.Fatalf("output is not packet aligned (%d bytes)", len(data))
	}
	cc := map[int]int{}
	last := map[int]int64{}
	var frames []outFrame
	sawPMT := false
	for i := 0; i < len(data); i += tsPacket {
		pkt := data[i : i+tsPacket]
		if pkt[0] != 0x47 {
			t.Fatalf("packet %d: bad sync byte", i/tsPacket)
		}
		pid := int(pkt[1]&0x1F)<<8 | int(pkt[2])
		if prev, ok := cc[pid]; ok && int(pkt[3]&0x0F) != (prev+1)&0x0F {
			t.Fatalf("packet %d: continuity error on PID %#x (%d after %d)", i/tsPacket, pid, pkt[3]&0x0F, prev)
		}
		cc[pid] = int(pkt[3] & 0x0F)
		switch pid {
		case 0:
			if parsePAT(pkt) != outPMTPID {
				t.Fatalf("bad PAT")
			}
		case outPMTPID:
			if st := parsePMT(pkt); len(st) == 0 || st[0].pid != outVideoPID {
				t.Fatalf("bad PMT: %+v", st)
			}
			sawPMT = true
		case outVideoPID, outAudioPID:
			if !sawPMT {
				t.Fatalf("frame before the PMT")
			}
			p := pkt[5+int(pkt[4]):]
			f := outFrame{tag: p[19], seq: int(p[20])<<24 | int(p[21])<<16 | int(p[22])<<8 | int(p[23]),
				dts: getTS(p[14:]), pts: getTS(p[9:]), pcr: getPCR(pkt[6:]), key: pkt[5]&0x40 != 0}
			if prev, ok := last[pid]; ok && f.dts <= prev {
				t.Fatalf("PID %#x: DTS goes backwards (%d after %d) at %c%d", pid, f.dts, prev, f.tag, f.seq)
			}
			last[pid] = f.dts
			if f.pts != f.dts+2*3600 || f.pcr != f.dts {
				t.Fatalf("PTS/PCR not shifted with the DTS: %+v", f)
			}
			if pid == outVideoPID {
				frames = append(frames, f)
			}
		default:
			t.Fatalf("unexpected PID %#x", pid)
		}
	}
	return frames
}

func collect(s *Splicer) *[]byte {
	var out []byte
	s.emit = func(u Unit) { out = append(out, u.Data...) }
	return &out
}

// ---- tests --------------------------------------------------------------

func TestSplicerPassthrough(t *testing.T) {
	s := NewSplicer(nil)
	out := collect(s)
	g := newGen(true)
	s.NewSource()
	// Starts in the middle of a group of pictures: frames 3..9 must be skipped.
	s.Write(g.video('A', 3, 60, 1000))
	frames := check(t, *out)
	if len(frames) == 0 || frames[0].seq != 10 || !frames[0].key {
		t.Fatalf("must start on the first keyframe, got %+v", frames[:1])
	}
	if got := frames[len(frames)-1].seq; got != 58 { // 59 is only complete when 60 starts
		t.Fatalf("last frame %d, want 58", got)
	}
	for i := 1; i < len(frames); i++ {
		if frames[i].seq != frames[i-1].seq+1 || frames[i].dts-frames[i-1].dts != 3600 {
			t.Fatalf("gap between %+v and %+v", frames[i-1], frames[i])
		}
	}
}

// Same encoded stream on the new source (the provider replays the last
// seconds on reconnection): the output must be frame-exact.
func TestSplicerResumesOnExactFrame(t *testing.T) {
	s := NewSplicer(nil)
	out := collect(s)
	s.NewSource()
	s.Write(newGen(true).video('A', 0, 100, 5000)) // frames 0..98 sent, 99 unfinished

	s.NewSource()
	// Other connection: other timestamps, starts 40 frames back, goes further.
	s.Write(newGen(true).video('A', 60, 200, 77_000_000))

	frames := check(t, *out)
	for i, f := range frames {
		if f.seq != i {
			t.Fatalf("frame %d of the output is %c%d: repeated or lost frame", i, f.tag, f.seq)
		}
		if i > 0 && f.dts-frames[i-1].dts != 3600 {
			t.Fatalf("timeline broken at frame %d (%d after %d)", i, f.dts, frames[i-1].dts)
		}
	}
	if len(frames) != 199 || s.Matched != 1 || s.Switches != 1 {
		t.Fatalf("%d frames, matched=%d switches=%d", len(frames), s.Matched, s.Switches)
	}
}

// Different stream on the new source: it is joined on a keyframe, on a
// continuous timeline.
func TestSplicerJoinsOtherStreamOnKeyframe(t *testing.T) {
	s := NewSplicer(nil)
	clock := time.Now()
	s.now = func() time.Time { return clock }
	out := collect(s)
	s.NewSource()
	s.Write(newGen(true).video('A', 0, 50, 5000))

	s.NewSource()
	g := newGen(false) // and this one has no audio: the PMT changes
	s.Write(g.video('B', 7, 30, 900_000))
	if frames := check(t, *out); frames[len(frames)-1].tag != 'A' {
		t.Fatal("joined before looking for matching frames")
	}
	clock = clock.Add(spliceWait) // no match found in time
	s.Write(g.video('B', 30, 60, 900_000))

	frames := check(t, *out)
	var firstB *outFrame
	for i := range frames {
		if frames[i].tag == 'B' {
			firstB = &frames[i]
			if prev := frames[i-1]; prev.tag != 'A' || prev.seq != 48 || firstB.dts-prev.dts != 3600 {
				t.Fatalf("bad junction: %+v then %+v", prev, *firstB)
			}
			break
		}
	}
	if firstB == nil || firstB.seq != 10 || !firstB.key {
		t.Fatalf("must join on the first keyframe of the new source, got %+v", firstB)
	}
	if last := frames[len(frames)-1]; last.tag != 'B' || last.seq != 58 || s.Matched != 0 {
		t.Fatalf("last frame %+v, matched=%d", last, s.Matched)
	}
}

// A jump in the timestamps of a source must not show in the output.
func TestSplicerAbsorbsTimestampJumps(t *testing.T) {
	s := NewSplicer(nil)
	out := collect(s)
	g := newGen(true)
	s.NewSource()
	s.Write(g.video('A', 0, 30, 5000))
	s.Write(g.video('A', 30, 60, 5000+40*tsClock))  // +40 s
	s.Write(g.video('A', 60, 90, 5000-500*tsClock)) // far back (wraps below zero)
	frames := check(t, *out)
	for i := 1; i < len(frames); i++ {
		if d := frames[i].dts - frames[i-1].dts; d != 3600 {
			t.Fatalf("jump of %d ticks leaked at frame %d", d, frames[i].seq)
		}
	}
	if len(frames) != 89 {
		t.Fatalf("%d frames", len(frames))
	}
}

func TestTimestampCodec(t *testing.T) {
	for _, v := range []int64{0, 1, 123456789, tsWrap - 1} {
		b := []byte{0x31, 0, 1, 0, 1}
		putTS(b, v)
		if getTS(b) != v || b[0]&0xF1 != 0x31 || b[2]&1 != 1 || b[4]&1 != 1 {
			t.Errorf("PTS %d -> % x -> %d", v, b, getTS(b))
		}
		p := []byte{0, 0, 0, 0, 0x7E, 0x55}
		putPCR(p, v)
		if getPCR(p) != v || p[4]&0x7F != 0x7E || p[5] != 0x55 {
			t.Errorf("PCR %d -> % x -> %d", v, p, getPCR(p))
		}
	}
	if crc32MPEG([]byte("123456789")) != 0x0376E6E7 {
		t.Error("wrong CRC-32/MPEG-2")
	}
}
