package stream

import (
	"fmt"
	"hash"
	"hash/fnv"
	"time"
)

// The Splicer turns the successive sources of a channel into ONE continuous
// MPEG-TS stream, so that a player does not notice when the hub switches
// from a source to another:
//
//   - the stream is cut into access units (one frame = one PES), and only
//     complete frames are ever forwarded;
//   - PIDs are normalised and the PAT/PMT are regenerated, so every source
//     looks the same on the wire;
//   - continuity counters, PTS, DTS and PCR are rewritten to continue across
//     a switch;
//   - at a switch, the frames of the new source are compared (by content
//     hash) with those already sent. When the new source carries the same
//     encoded stream (same provider, or the same source reconnected), the
//     exact frame following the last one sent is found and the stream
//     resumes there: nothing is repeated, nothing is lost. Otherwise the new
//     source is joined on its first keyframe, right after the last frame sent.

const (
	tsClock = 90000 // PTS/DTS ticks per second
	tsWrap  = int64(1) << 33

	outPMTPID   = 0x1000
	outVideoPID = 0x100
	outAudioPID = 0x101

	kVideo = 0
	kAudio = 1

	historySize   = 4096                   // frames remembered for matching (> 1 min)
	matchRun      = 4                      // consecutive identical frames required
	spliceWait    = 300 * time.Millisecond // default time spent looking for a match
	spliceMaxScan = 1500                   // max frames scanned for a match
)

// Unit is a piece of the output stream: one frame, or the PAT/PMT.
type Unit struct {
	Data []byte // whole TS packets
	DTS  int64  // decoding time on the output timeline (90 kHz); -1 for PAT/PMT
}

type esUnit struct {
	data         []byte
	kind         int
	key          bool
	dts, pts     int64 // source timeline, unwrapped
	ptsPos       int   // position of the PTS field in data, -1 if none
	dtsPos       int
	pcrPos       []int
	payloadStart int
	h            hash.Hash64
	sum          uint64
}

type pmtStream struct {
	kind        int
	streamType  byte
	pid         int
	descriptors []byte
}

type histEntry struct {
	sum uint64
	dts int64
}

type Splicer struct {
	// OnJoin, when set, is told about each source change: whether the new
	// source resumed on the exact next frame, and how the decision was made.
	OnJoin func(matched bool, detail string)

	emit func(Unit)
	now  func() time.Time
	wait time.Duration // max time spent looking for matching frames at a switch

	// Demultiplexing of the current source.
	pmtPID  int
	pids    [2]int // source PID of the video and audio streams, -1 if none
	streams []pmtStream
	gotPMT  bool
	cur     [2]*esUnit
	lastSrc [2]int64
	haveSrc [2]bool
	seenKey bool

	// Output.
	cc         map[int]byte
	started    bool
	lastOut    [2]int64
	haveOut    [2]bool
	frameDur   [2]int64
	offset     int64 // output time = source time + offset
	prevOffset int64
	reanchored bool
	catchUp    [2]bool // dropping frames already sent, after a splice
	pmtVersion byte
	pmtSig     string
	psiSent    bool

	// Frames already sent, for matching.
	hist    []histEntry    // ring, indexed by sequence number % historySize
	histSeq int            // sequence number of the next frame
	histIdx map[uint64]int // content hash -> latest sequence number

	// Switch in progress.
	splicing    bool
	pending     []*esUnit
	pendingVid  []int // indexes of the video units in pending
	checked     int   // video units of pending already compared
	spliceStart time.Time

	Switches int // sources joined after the first one
	Matched  int // of which frame-accurate
}

func NewSplicer(emit func(Unit)) *Splicer {
	return &Splicer{
		emit: emit, now: time.Now, wait: spliceWait, cc: map[int]byte{},
		pmtPID: -1, pids: [2]int{-1, -1},
		frameDur: [2]int64{3600, 1920},
		hist:     make([]histEntry, historySize), histIdx: map[uint64]int{},
	}
}

// NewSource must be called before feeding the packets of another source (or
// of the same one after a reconnection).
func (s *Splicer) NewSource() {
	s.pmtPID, s.pids, s.streams, s.gotPMT = -1, [2]int{-1, -1}, nil, false
	s.cur = [2]*esUnit{} // an unfinished frame is never sent
	s.haveSrc = [2]bool{}
	s.seenKey = false
	s.pending, s.pendingVid, s.checked, s.spliceStart = nil, nil, 0, time.Time{}
	s.splicing = s.started
}

// Write feeds whole TS packets of the current source.
func (s *Splicer) Write(b []byte) {
	for ; len(b) >= tsPacket; b = b[tsPacket:] {
		pkt := b[:tsPacket]
		if pkt[0] != 0x47 || pkt[1]&0x80 != 0 { // lost sync or transport error
			continue
		}
		pid := int(pkt[1]&0x1F)<<8 | int(pkt[2])
		switch {
		case pid == 0:
			if p := parsePAT(pkt); p >= 0 {
				s.pmtPID = p
			}
			// Mirror the PAT/PMT cadence of the source.
			if s.psiSent && !s.splicing {
				s.emitPSI()
			}
		case pid == s.pmtPID:
			if st := parsePMT(pkt); st != nil {
				s.setStreams(st)
			}
		case pid == s.pids[kVideo] && pid >= 0:
			s.es(kVideo, pkt)
		case pid == s.pids[kAudio] && pid >= 0:
			s.es(kAudio, pkt)
		}
	}
	if s.splicing && len(s.pending) > 0 {
		s.trySplice()
	}
}

func (s *Splicer) setStreams(all []pmtStream) {
	pids := [2]int{-1, -1}
	var kept []pmtStream
	for _, st := range all { // first video and first audio stream only
		if st.kind >= 0 && pids[st.kind] < 0 {
			pids[st.kind] = st.pid
			kept = append(kept, st)
		}
	}
	if s.gotPMT && pids == s.pids {
		return
	}
	s.pids, s.streams, s.gotPMT = pids, kept, true
}

// es handles one packet of an elementary stream.
func (s *Splicer) es(kind int, pkt []byte) {
	pusi := pkt[1]&0x40 != 0
	afc := pkt[3] >> 4 & 3
	ps, rai, pcrAt := 4, false, -1
	if afc&2 != 0 {
		l := int(pkt[4])
		if l > 0 {
			rai = pkt[5]&0x40 != 0
			if pkt[5]&0x10 != 0 && l >= 7 {
				pcrAt = 6
			}
		}
		ps = 5 + l
	}
	if pusi {
		s.finish(kind)
		u := &esUnit{kind: kind, key: rai, ptsPos: -1, dtsPos: -1, dts: s.lastSrc[kind], h: fnv.New64a()}
		u.pts = u.dts
		if afc&1 != 0 && ps+9 <= tsPacket && pkt[ps] == 0 && pkt[ps+1] == 0 && pkt[ps+2] == 1 {
			flags := pkt[ps+7] >> 6
			if flags&2 != 0 && ps+14 <= tsPacket {
				ptsRaw := getTS(pkt[ps+9:])
				dtsRaw := ptsRaw
				u.ptsPos = ps + 9
				if flags == 3 && ps+19 <= tsPacket {
					dtsRaw = getTS(pkt[ps+14:])
					u.dtsPos = ps + 14
				}
				u.dts = s.unwrap(kind, dtsRaw)
				u.pts = u.dts + wrapDelta(ptsRaw-dtsRaw)
			}
			u.payloadStart = ps + 9 + int(pkt[ps+8])
		}
		s.cur[kind] = u
	}
	u := s.cur[kind]
	if u == nil { // middle of a frame whose start was not seen
		return
	}
	base := len(u.data)
	u.data = append(u.data, pkt...)
	if pcrAt >= 0 {
		u.pcrPos = append(u.pcrPos, base+pcrAt)
	}
	if kind == kVideo && afc&1 != 0 {
		start := ps
		if pusi && u.payloadStart > start {
			start = u.payloadStart
		}
		if start < tsPacket {
			u.h.Write(pkt[start:])
		}
	}
}

// unwrap turns a 33-bit timestamp into a monotonic 64-bit one.
func (s *Splicer) unwrap(kind int, raw int64) int64 {
	ref := kind
	if !s.haveSrc[kind] {
		if ref = 1 - kind; !s.haveSrc[ref] { // very first timestamp of the source
			s.haveSrc[kind], s.lastSrc[kind] = true, raw
			return raw
		}
	}
	v := s.lastSrc[ref] + wrapDelta(raw-s.lastSrc[ref])
	s.haveSrc[kind], s.lastSrc[kind] = true, v
	return v
}

func wrapDelta(d int64) int64 {
	d &= tsWrap - 1
	if d >= tsWrap/2 {
		d -= tsWrap
	}
	return d
}

// finish closes the frame being assembled on a stream and routes it.
func (s *Splicer) finish(kind int) {
	u := s.cur[kind]
	s.cur[kind] = nil
	if u == nil {
		return
	}
	u.sum = u.h.Sum64()
	u.h = nil
	hasVideo := s.pids[kVideo] >= 0
	switch {
	case s.splicing:
		if kind == kVideo {
			s.pendingVid = append(s.pendingVid, len(s.pending))
		}
		s.pending = append(s.pending, u)
	case !s.seenKey && hasVideo:
		// A source is always joined on a keyframe.
		if kind == kVideo && u.key {
			s.seenKey = true
			s.output(u)
		}
	default:
		s.output(u)
	}
}

// output forwards a frame of the current source, keeping the output
// timeline continuous even when the source's own timestamps jump.
func (s *Splicer) output(u *esUnit) {
	k, off := u.kind, s.offset
	out := u.dts + off
	if s.catchUp[k] {
		if s.haveOut[k] && out <= s.lastOut[k] {
			return // already sent before the switch
		}
		s.catchUp[k] = false
	}
	const back, ahead = tsClock / 2, 2 * tsClock
	if d := out - s.lastOut[k]; s.haveOut[k] && (d < -back || d > ahead) {
		// Timestamp jump. A frame of the other stream may still belong to
		// the time base in use before the jump was handled.
		if alt := u.dts + s.prevOffset - s.lastOut[k]; s.reanchored && alt >= -back && alt <= ahead {
			off = s.prevOffset
		} else if k == kVideo || s.pids[kVideo] < 0 { // the video stream drives the time base
			s.prevOffset, s.reanchored = s.offset, true
			s.offset += s.lastOut[k] + s.frameDur[k] - out
			off = s.offset
		}
	}
	s.write(u, off)
}

// write stamps a frame with its output identity and sends it.
func (s *Splicer) write(u *esUnit, off int64) {
	if !s.psiSent {
		s.emitPSI()
	}
	k := u.kind
	pid := outVideoPID
	if k == kAudio {
		pid = outAudioPID
	}
	for i := 0; i+tsPacket <= len(u.data); i += tsPacket {
		s.stamp(u.data[i:i+tsPacket], pid)
	}
	if u.ptsPos >= 0 {
		putTS(u.data[u.ptsPos:], u.pts+off)
	}
	if u.dtsPos >= 0 {
		putTS(u.data[u.dtsPos:], u.dts+off)
	}
	for _, p := range u.pcrPos {
		putPCR(u.data[p:], getPCR(u.data[p:])+off)
	}
	out := u.dts + off
	if d := out - s.lastOut[k]; s.haveOut[k] && d > 0 && d < tsClock/5 {
		s.frameDur[k] = d
	}
	if !s.haveOut[k] || out > s.lastOut[k] {
		s.lastOut[k], s.haveOut[k] = out, true
	}
	if k == kVideo {
		s.hist[s.histSeq%historySize] = histEntry{sum: u.sum, dts: out}
		s.histIdx[u.sum] = s.histSeq
		s.histSeq++
		if s.histSeq%historySize == 0 { // forget the hashes that left the ring
			for h, seq := range s.histIdx {
				if seq < s.histSeq-historySize {
					delete(s.histIdx, h)
				}
			}
		}
	}
	s.started = true
	s.emit(Unit{Data: u.data, DTS: out})
}

// stamp sets the PID and the continuity counter of an outgoing packet.
func (s *Splicer) stamp(pkt []byte, pid int) {
	pkt[1] = pkt[1]&0xE0 | byte(pid>>8)
	pkt[2] = byte(pid)
	if pkt[3]&0x10 != 0 { // the counter only advances on packets with payload
		s.cc[pid] = (s.cc[pid] + 1) & 0x0F
	}
	pkt[3] = pkt[3]&0xF0 | s.cc[pid]
}

// emitPSI sends our own PAT and PMT, describing the current source.
func (s *Splicer) emitPSI() {
	sig, pcr := "", outAudioPID
	out := make([]pmtStream, 0, len(s.streams))
	for _, st := range s.streams {
		pid := outAudioPID
		if st.kind == kVideo {
			pid, pcr = outVideoPID, outVideoPID
		}
		out = append(out, pmtStream{streamType: st.streamType, pid: pid, descriptors: st.descriptors})
		sig += string([]byte{st.streamType, byte(len(st.descriptors))}) + string(st.descriptors)
	}
	if s.psiSent && sig != s.pmtSig {
		s.pmtVersion = (s.pmtVersion + 1) & 0x1F // the stream layout changed
	}
	s.pmtSig, s.psiSent = sig, true
	data := append(buildPAT(outPMTPID), buildPMT(outPMTPID, pcr, s.pmtVersion, out)...)
	s.stamp(data[:tsPacket], 0)
	s.stamp(data[tsPacket:], outPMTPID)
	s.emit(Unit{Data: data, DTS: -1})
}

// trySplice decides where the new source joins the output.
func (s *Splicer) trySplice() {
	if s.spliceStart.IsZero() {
		s.spliceStart = s.now()
	}
	timeout := s.now().Sub(s.spliceStart) >= s.wait || len(s.pendingVid) >= spliceMaxScan

	// 1. Same encoded stream? Look for a run of frames already sent.
	if s.haveOut[kVideo] {
		for ; s.checked < len(s.pendingVid); s.checked++ {
			u := s.pending[s.pendingVid[s.checked]]
			seq, ok := s.histIdx[u.sum]
			if !ok || seq < s.histSeq-historySize {
				continue
			}
			need := min(matchRun, s.histSeq-seq)
			if s.checked+need > len(s.pendingVid) {
				if timeout {
					continue
				}
				return // wait for the following frames to confirm
			}
			same := true
			for t := 1; t < need && same; t++ {
				same = s.pending[s.pendingVid[s.checked+t]].sum == s.hist[(seq+t)%historySize].sum
			}
			if same {
				s.Matched++
				s.join(0, s.hist[seq%historySize].dts-u.dts, true)
				return
			}
		}
	}
	if !timeout {
		return
	}

	// 2. Different stream: join on its first keyframe (or first audio frame
	// for a radio), right after the last frame sent.
	anchor := -1
	if s.pids[kVideo] >= 0 {
		for _, i := range s.pendingVid {
			if s.pending[i].key {
				anchor = i
				break
			}
		}
	} else if s.gotPMT {
		anchor = 0
	}
	if anchor < 0 {
		return // no keyframe yet
	}
	u := s.pending[anchor]
	k := u.kind
	if !s.haveOut[k] {
		k = 1 - k
	}
	s.join(anchor, s.lastOut[k]+s.frameDur[k]-u.dts, false)
}

// join releases the frames collected from the new source, from index
// `from`, on the output timeline given by offset.
func (s *Splicer) join(from int, offset int64, matched bool) {
	if s.OnJoin != nil {
		first, last := int64(0), int64(0)
		if n := len(s.pendingVid); n > 0 {
			first, last = s.pending[s.pendingVid[0]].dts, s.pending[s.pendingVid[n-1]].dts
		}
		s.OnJoin(matched, fmt.Sprintf("from=%d pending=%d video=%d (%.2fs) checked=%d history=%d waited=%s overlap=%.2fs",
			from, len(s.pending), len(s.pendingVid),
			float64(last-first)/tsClock, s.checked, min(s.histSeq, historySize), s.now().Sub(s.spliceStart).Round(time.Millisecond),
			float64(s.lastOut[kVideo]-(first+offset))/tsClock))
	}
	pending := s.pending
	s.pending, s.pendingVid, s.checked, s.splicing = nil, nil, 0, false
	s.offset, s.prevOffset, s.reanchored = offset, offset, false
	s.catchUp = [2]bool{true, true}
	s.seenKey = true
	s.Switches++
	s.emitPSI()
	for i, u := range pending {
		// Video starts at the join point. Audio is not interleaved the same
		// way in every stream: the frames found before the join point that
		// come after the last one sent fill what would otherwise be a gap
		// (output drops the others).
		if i >= from || (u.kind == kAudio && s.haveOut[kAudio] && s.pids[kVideo] >= 0) {
			s.output(u)
		}
	}
}

// ------------------------------------------------------------ TS helpers

func payloadOffset(pkt []byte) int {
	ps := 4
	if pkt[3]&0x20 != 0 {
		ps = 5 + int(pkt[4])
	}
	if pkt[1]&0x40 != 0 && ps < tsPacket { // pointer field
		ps += 1 + int(pkt[ps])
	}
	return ps
}

// parsePAT returns the PID of the PMT of the first program, or -1.
func parsePAT(pkt []byte) int {
	ps := payloadOffset(pkt)
	if pkt[3]&0x10 == 0 || ps+8 > tsPacket || pkt[ps] != 0x00 {
		return -1
	}
	end := ps + 3 + (int(pkt[ps+1]&0x0F)<<8 | int(pkt[ps+2])) - 4
	for i := ps + 8; i+4 <= end && i+4 <= tsPacket; i += 4 {
		if pkt[i] != 0 || pkt[i+1] != 0 {
			return int(pkt[i+2]&0x1F)<<8 | int(pkt[i+3])
		}
	}
	return -1
}

// parsePMT lists the elementary streams of a program (nil if unreadable).
func parsePMT(pkt []byte) []pmtStream {
	ps := payloadOffset(pkt)
	if pkt[3]&0x10 == 0 || ps+12 > tsPacket || pkt[ps] != 0x02 {
		return nil
	}
	end := ps + 3 + (int(pkt[ps+1]&0x0F)<<8 | int(pkt[ps+2])) - 4
	if end > tsPacket {
		return nil
	}
	i := ps + 12 + (int(pkt[ps+10]&0x0F)<<8 | int(pkt[ps+11]))
	out := []pmtStream{}
	for i+5 <= end {
		st := pmtStream{streamType: pkt[i], pid: int(pkt[i+1]&0x1F)<<8 | int(pkt[i+2])}
		n := int(pkt[i+3]&0x0F)<<8 | int(pkt[i+4])
		if i+5+n > end {
			break
		}
		st.descriptors = append([]byte{}, pkt[i+5:i+5+n]...)
		st.kind = streamKind(st.streamType, st.descriptors)
		out = append(out, st)
		i += 5 + n
	}
	return out
}

func streamKind(t byte, descriptors []byte) int {
	switch t {
	case 0x01, 0x02, 0x10, 0x1B, 0x24, 0x33, 0x42, 0xD1, 0xEA:
		return kVideo
	case 0x03, 0x04, 0x0F, 0x11, 0x81, 0x82, 0x87:
		return kAudio
	case 0x06: // private data: audio only when a descriptor says so
		for i := 0; i+2 <= len(descriptors); i += 2 + int(descriptors[i+1]) {
			switch descriptors[i] {
			case 0x6A, 0x7A, 0x7B, 0x7C: // AC-3, E-AC-3, DTS, AAC
				return kAudio
			case 0x05: // registration: "AC-3", "EAC3", "Opus", "DTS…"
				return kAudio
			}
		}
	}
	return -1
}

func buildPAT(pmtPID int) []byte {
	return psiPacket(0, []byte{0x00, 0xB0, 0x0D, 0x00, 0x01, 0xC1, 0x00, 0x00,
		0x00, 0x01, 0xE0 | byte(pmtPID>>8), byte(pmtPID)})
}

func buildPMT(pid, pcrPID int, version byte, streams []pmtStream) []byte {
	var body []byte
	for _, st := range streams {
		n := len(st.descriptors)
		body = append(body, st.streamType, 0xE0|byte(st.pid>>8), byte(st.pid), 0xF0|byte(n>>8), byte(n))
		body = append(body, st.descriptors...)
	}
	n := 9 + len(body) + 4
	sec := []byte{0x02, 0xB0 | byte(n>>8), byte(n), 0x00, 0x01, 0xC1 | version<<1, 0x00, 0x00,
		0xE0 | byte(pcrPID>>8), byte(pcrPID), 0xF0, 0x00}
	return psiPacket(pid, append(sec, body...))
}

// psiPacket wraps a section (without its CRC) into one TS packet.
func psiPacket(pid int, section []byte) []byte {
	crc := crc32MPEG(section)
	pkt := make([]byte, tsPacket)
	pkt[0], pkt[1], pkt[2], pkt[3] = 0x47, 0x40|byte(pid>>8), byte(pid), 0x10
	n := 5 + copy(pkt[5:], section) // pkt[4] = pointer field = 0
	pkt[n], pkt[n+1], pkt[n+2], pkt[n+3] = byte(crc>>24), byte(crc>>16), byte(crc>>8), byte(crc)
	for i := n + 4; i < tsPacket; i++ {
		pkt[i] = 0xFF
	}
	return pkt
}

func crc32MPEG(b []byte) uint32 {
	crc := uint32(0xFFFFFFFF)
	for _, c := range b {
		crc ^= uint32(c) << 24
		for i := 0; i < 8; i++ {
			if crc&0x80000000 != 0 {
				crc = crc<<1 ^ 0x04C11DB7
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

// getTS / putTS read and write the 33-bit timestamp of a PES header.
func getTS(b []byte) int64 {
	return int64(b[0]>>1&7)<<30 | int64(b[1])<<22 | int64(b[2]>>1)<<15 | int64(b[3])<<7 | int64(b[4]>>1)
}

func putTS(b []byte, v int64) {
	v &= tsWrap - 1
	b[0] = b[0]&0xF1 | byte(v>>30&7)<<1
	b[1] = byte(v >> 22)
	b[2] = byte(v>>15&0x7F)<<1 | 1
	b[3] = byte(v >> 7)
	b[4] = byte(v&0x7F)<<1 | 1
}

// getPCR / putPCR handle the 33-bit base of a program clock reference.
func getPCR(b []byte) int64 {
	return int64(b[0])<<25 | int64(b[1])<<17 | int64(b[2])<<9 | int64(b[3])<<1 | int64(b[4]>>7)
}

func putPCR(b []byte, v int64) {
	v &= tsWrap - 1
	b[0], b[1], b[2], b[3] = byte(v>>25), byte(v>>17), byte(v>>9), byte(v>>1)
	b[4] = byte(v&1)<<7 | b[4]&0x7F
}
