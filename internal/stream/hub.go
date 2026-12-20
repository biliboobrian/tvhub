// Package stream relays live streams: one upstream connection per channel,
// shared by every viewer through an in-memory buffer, with seamless failover
// between the sources of the channel.
package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	tsPacket  = 188
	chunkSize = tsPacket * 64 // ~12 KB, unit of the viewers' queues
	// A hub that never played gives up after this many passes over its
	// sources without a byte. One that was playing keeps reconnecting for
	// Options.ReconnectTimeout instead.
	maxEmptyRounds = 2
	// Longest pause between two passes over the sources while reconnecting.
	maxRetryDelay = 5 * time.Second
	// Media kept waiting at most, whatever the source sends in advance.
	maxHold = 45 * time.Second
	// A source that closes by itself after playing at least this long is
	// reconnected rather than replaced: many servers end the connection
	// every few tens of seconds and expect the player to come back.
	minSession = 5 * time.Second
)

// Source is one upstream URL able to feed a channel.
type Source struct {
	ID        int64
	Label     string
	URL       string
	UserAgent string
	// PlaylistID is the playlist the source comes from (0: none), and
	// MaxConns the connections its provider accepts at once (0: no limit).
	// See Limited.
	PlaylistID int64
	MaxConns   int
}

// Outcomes of a Session.
const (
	Stopped = "stopped" // the hub closed: no viewer left, or cut by hand
	Ended   = "ended"   // the source closed the connection after playing
	Stalled = "stalled" // the source stopped sending and was abandoned
	Failed  = "failed"  // the source gave nothing
)

// Session is one connection to a source, from its opening to its end.
type Session struct {
	Key, Name string // of the hub
	Source    Source
	Started   time.Time
	Duration  time.Duration
	Bytes     int64
	Outcome   string
	Err       string
}

// Opener starts reading a source and returns it as an MPEG-TS byte stream.
// Cancelling ctx must unblock pending reads.
type Opener func(ctx context.Context, src Source) (io.ReadCloser, error)

type Options struct {
	BurstBytes        int           // recent data replayed to a viewer when it joins
	ClientBufferBytes int           // max backlog of a viewer before it is dropped
	IdleTimeout       time.Duration // upstream kept alive after the last viewer left
	StallTimeout      time.Duration // max silence from a source that never sent anything
	RetryDelay        time.Duration // pause before retrying when nothing works
	ReconnectTimeout  time.Duration // how long a stream that was playing keeps trying to come back
	BufferTime        time.Duration // media held back before being sent (failover margin)
	SwitchAfter       time.Duration // silence after which a source that is running dry is replaced

	// OnSource, when set, is told how the sources behave: ok when one has
	// played for a while, not ok when one gave nothing while another source
	// of the same channel then did. A source that fails with all the others
	// is not reported: the fault is then more likely ours (network, limit
	// of connections) than its own.
	OnSource func(src Source, ok bool)

	// OnSession, when set, is told about each connection to a source once
	// it is over. Sources refused for ErrBusy are not connections.
	OnSession func(Session)
}

type Manager struct {
	open Opener
	opts Options

	mu   sync.Mutex
	hubs map[string]*Hub
}

func NewManager(open Opener, opts Options) *Manager {
	if opts.StallTimeout <= 0 {
		opts.StallTimeout = 20 * time.Second
	}
	if opts.RetryDelay <= 0 {
		opts.RetryDelay = time.Second
	}
	if opts.ReconnectTimeout <= 0 {
		opts.ReconnectTimeout = 2 * time.Minute
	}
	if opts.BufferTime <= 0 {
		opts.BufferTime = 5 * time.Second
	}
	if opts.SwitchAfter <= 0 {
		opts.SwitchAfter = time.Second
	}
	if opts.BurstBytes < 0 {
		opts.BurstBytes = 0
	}
	// A viewer must at least be able to hold the burst it receives on join.
	if opts.ClientBufferBytes < opts.BurstBytes+64*chunkSize {
		opts.ClientBufferBytes = opts.BurstBytes + 64*chunkSize
	}
	return &Manager{open: open, opts: opts, hubs: map[string]*Hub{}}
}

// Subscribe attaches a viewer to the hub identified by key, starting it (and
// its upstream connection) if needed. The sources are only used when the hub
// is created; call Close(key) after changing them.
func (m *Manager) Subscribe(key, name string, sources []Source, remote string) (*Client, error) {
	if len(sources) == 0 {
		return nil, errors.New("aucune source active")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for {
		h := m.hubs[key]
		if h == nil {
			h = newHub(m, key, name, sources)
			m.hubs[key] = h
			go h.run()
			go h.playout()
		}
		if c := h.addClient(remote); c != nil {
			return c, nil
		}
		delete(m.hubs, key) // the hub was shutting down: start a fresh one
	}
}

// Close stops a hub and disconnects its viewers (players reconnect by themselves).
func (m *Manager) Close(key string) {
	m.mu.Lock()
	h := m.hubs[key]
	m.mu.Unlock()
	if h != nil {
		h.shutdown()
	}
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	hubs := make([]*Hub, 0, len(m.hubs))
	for _, h := range m.hubs {
		hubs = append(hubs, h)
	}
	m.mu.Unlock()
	for _, h := range hubs {
		h.shutdown()
	}
}

func (m *Manager) remove(h *Hub) {
	m.mu.Lock()
	if m.hubs[h.key] == h {
		delete(m.hubs, h.key)
	}
	m.mu.Unlock()
}

func (m *Manager) Status() []Status {
	m.mu.Lock()
	hubs := make([]*Hub, 0, len(m.hubs))
	for _, h := range m.hubs {
		hubs = append(hubs, h)
	}
	m.mu.Unlock()
	out := make([]Status, 0, len(hubs))
	for _, h := range hubs {
		out = append(out, h.status())
	}
	return out
}

type ClientInfo struct {
	Remote string `json:"remote"`
	Since  int64  `json:"since"`
}

type Status struct {
	Key         string       `json:"key"`
	Name        string       `json:"name"`
	State       string       `json:"state"` // "connecting", "streaming" or "reconnecting"
	Source      string       `json:"source"`
	SourceIndex int          `json:"source_index"`
	SourceCount int          `json:"source_count"`
	Clients     []ClientInfo `json:"clients"`
	StartedAt   int64        `json:"started_at"`
	Bytes       int64        `json:"bytes"`
	LastError   string       `json:"last_error"`
	BufferMs    int64        `json:"buffer_ms"` // media ready to be sent: the failover margin
	Switches    int          `json:"switches"`  // source changes since the hub started
	Seamless    int          `json:"seamless"`  // of which resumed on the exact next frame
}

// Hub owns the upstream connection of one channel and fans it out.
//
// Data path: source -> Splicer (one continuous stream whatever the source)
// -> hold queue (released on the stream's own clock, BufferTime late)
// -> viewers. While the queue empties during a stall, the next source is
// started and spliced in behind it.
type Hub struct {
	m       *Manager
	key     string
	name    string
	sources []Source
	ctx     context.Context
	cancel  context.CancelFunc
	started time.Time
	bytes   atomic.Int64

	feedMu sync.Mutex // serialises the writes to the splicer
	sp     *Splicer

	mu        sync.Mutex
	closed    bool
	clients   map[*Client]struct{}
	ring      [][]byte // most recent chunks, replayed to new viewers
	ringBytes int
	idle      *time.Timer
	state     string
	srcIndex  int
	lastErr   string

	// Hold queue and its clock (under mu).
	hold      []Unit
	preface   []byte // PAT/PMT received before the first frame
	haveDTS   bool
	firstAt   time.Time // arrival of the first frame
	firstDTS  int64
	lastDTS   int64
	playing   bool
	clockBase time.Time // wall time at which clockDTS is due
	clockDTS  int64
}

func newHub(m *Manager, key, name string, sources []Source) *Hub {
	ctx, cancel := context.WithCancel(context.Background())
	h := &Hub{
		m: m, key: key, name: name, sources: sources,
		ctx: ctx, cancel: cancel, started: time.Now(),
		clients: map[*Client]struct{}{}, state: "connecting",
	}
	h.sp = NewSplicer(h.enqueue)
	h.sp.Log = func(format string, args ...any) { log.Printf("stream %q: "+format, append([]any{name}, args...)...) }
	return h
}

// Client is one viewer. Read chunks from C until it is closed.
type Client struct {
	hub    *Hub
	ch     chan []byte
	remote string
	since  time.Time
}

// C delivers the stream. It is closed when the hub stops or when the viewer
// is too slow to keep up.
func (c *Client) C() <-chan []byte { return c.ch }

// Close detaches the viewer. It is safe to call more than once.
func (c *Client) Close() { c.hub.removeClient(c) }

func (h *Hub) addClient(remote string) *Client {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	if h.idle != nil {
		h.idle.Stop()
		h.idle = nil
	}
	c := &Client{
		hub:    h,
		ch:     make(chan []byte, h.m.opts.ClientBufferBytes/chunkSize+len(h.ring)),
		remote: remote,
		since:  time.Now(),
	}
	for _, chunk := range h.ring {
		c.ch <- chunk
	}
	h.clients[c] = struct{}{}
	return c
}

func (h *Hub) removeClient(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[c]; ok {
		h.dropLocked(c)
	}
}

func (h *Hub) dropLocked(c *Client) {
	delete(h.clients, c)
	close(c.ch)
	if len(h.clients) == 0 && !h.closed {
		h.idle = time.AfterFunc(h.m.opts.IdleTimeout, func() {
			h.mu.Lock()
			empty := len(h.clients) == 0
			h.mu.Unlock()
			if empty {
				h.shutdown()
			}
		})
	}
}

func (h *Hub) broadcast(chunk []byte) {
	h.bytes.Add(int64(len(chunk)))
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if burst := h.m.opts.BurstBytes; burst > 0 {
		h.ring = append(h.ring, chunk)
		h.ringBytes += len(chunk)
		for h.ringBytes > burst {
			h.ringBytes -= len(h.ring[0])
			h.ring[0] = nil
			h.ring = h.ring[1:]
		}
	}
	for c := range h.clients {
		select {
		case c.ch <- chunk:
		default:
			// The viewer does not read fast enough: disconnect it rather than
			// corrupt its stream or slow everybody else down.
			h.dropLocked(c)
		}
	}
}

func (h *Hub) shutdown() {
	h.cancel()
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	if h.idle != nil {
		h.idle.Stop()
	}
	for c := range h.clients {
		close(c.ch)
	}
	h.clients = map[*Client]struct{}{}
	h.ring, h.ringBytes, h.hold = nil, 0, nil
	h.mu.Unlock()
	h.m.remove(h)
}

func (h *Hub) status() Status {
	h.feedMu.Lock()
	switches, seamless := h.sp.Switches, h.sp.Matched
	h.feedMu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	st := Status{
		Key: h.key, Name: h.name, State: h.state,
		Source: h.sources[h.srcIndex].Label, SourceIndex: h.srcIndex, SourceCount: len(h.sources),
		Clients: make([]ClientInfo, 0, len(h.clients)), StartedAt: h.started.Unix(),
		Bytes: h.bytes.Load(), LastError: h.lastErr,
		Switches: switches, Seamless: seamless,
	}
	if m := h.marginLocked(time.Now()); h.playing && m > 0 {
		st.BufferMs = m.Milliseconds()
	} else if !h.playing && h.haveDTS {
		st.BufferMs = ticks(h.lastDTS - h.firstDTS).Milliseconds()
	}
	for c := range h.clients {
		st.Clients = append(st.Clients, ClientInfo{Remote: c.remote, Since: c.since.Unix()})
	}
	return st
}

// ---------------------------------------------------------------- playout

func ticks(n int64) time.Duration { return time.Duration(n) * time.Second / tsClock }

// due is the wall time at which a frame of the given DTS must leave.
func (h *Hub) dueLocked(dts int64) time.Time { return h.clockBase.Add(ticks(dts - h.clockDTS)) }

// marginLocked tells for how long the hold queue can keep feeding the
// viewers if the source sends nothing more.
func (h *Hub) marginLocked(now time.Time) time.Duration {
	if !h.playing {
		if !h.haveDTS {
			return time.Hour // nothing received yet: StallTimeout decides
		}
		return ticks(h.lastDTS - h.firstDTS) // still filling: what is in hand
	}
	if len(h.hold) == 0 {
		return 0
	}
	return h.dueLocked(h.lastDTS).Sub(now)
}

func (h *Hub) isPlaying() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.playing
}

func (h *Hub) margin() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.marginLocked(time.Now())
}

// enqueue receives the continuous stream from the splicer.
func (h *Hub) enqueue(u Unit) {
	now := time.Now()
	buf := h.m.opts.BufferTime
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.state = "streaming"
	if u.DTS < 0 { // PAT/PMT: travels with the frame that follows
		if !h.haveDTS {
			h.preface = append(h.preface, u.Data...)
			return
		}
		u.DTS = h.lastDTS
	} else if !h.haveDTS {
		h.haveDTS, h.firstAt, h.firstDTS, h.lastDTS = true, now, u.DTS, u.DTS
		if h.preface != nil {
			u.Data = append(h.preface, u.Data...)
			h.preface = nil
		}
	}
	if h.playing && len(h.hold) == 0 && h.dueLocked(u.DTS).Before(now) {
		// The queue ran dry: viewers are already waiting. Restart the clock
		// and rebuild part of the margin rather than run on empty.
		h.clockDTS, h.clockBase = u.DTS, now.Add(buf/2)
	}
	h.hold = append(h.hold, u)
	if u.DTS > h.lastDTS {
		h.lastDTS = u.DTS
	}
	if !h.playing && now.Sub(h.firstAt) >= buf {
		// The buffering delay has elapsed: start sending. A source that
		// opened with a burst (HLS) keeps that burst as extra margin, which
		// covers the silence between two of its segments.
		h.playing, h.clockDTS, h.clockBase = true, h.hold[0].DTS, now
	}
	if h.playing {
		// Bound the memory: beyond maxHold, send faster.
		if over := h.dueLocked(h.lastDTS).Sub(now) - maxHold; over > 0 {
			h.clockBase = h.clockBase.Add(-over)
		}
	}
}

// playout sends the held frames to the viewers at the pace of the stream.
func (h *Hub) playout() {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case now := <-tick.C:
			var out []byte
			h.mu.Lock()
			if !h.playing && h.haveDTS && len(h.hold) > 0 && now.Sub(h.firstAt) >= h.m.opts.BufferTime {
				// The source went quiet while the buffer was filling: the
				// delay is over, send what we have.
				h.playing, h.clockDTS, h.clockBase = true, h.hold[0].DTS, now
			}
			n := 0
			for n < len(h.hold) && h.playing && !h.dueLocked(h.hold[n].DTS).After(now) {
				out = append(out, h.hold[n].Data...)
				h.hold[n].Data = nil
				n++
			}
			h.hold = h.hold[n:]
			h.mu.Unlock()
			for len(out) > 0 {
				c := min(len(out), 8*chunkSize)
				h.broadcast(out[:c:c])
				out = out[c:]
			}
		}
	}
}

// ----------------------------------------------------------------- source

// run feeds the hub from its sources, in priority order, switching to the
// next one whenever the current one fails or stalls. A source that simply
// closes the connection after playing for a while is reconnected.
//
// Once the stream has played, losing every source (even the only one) does
// not end it: the hub keeps reconnecting, viewers stay attached and the
// picture resumes as soon as a source answers again.
func (h *Hub) run() {
	defer h.shutdown()
	empty := 0             // consecutive attempts that produced nothing
	var lastData time.Time // when a source last delivered something; zero = never
	var silent []int       // sources that gave nothing since one last delivered
	report := func(i int, ok bool) {
		if h.m.opts.OnSource != nil {
			go h.m.opts.OnSource(h.sources[i], ok)
		}
	}
	for idx := 0; h.ctx.Err() == nil; {
		h.mu.Lock()
		h.srcIndex = idx
		if !h.playing || len(h.hold) == 0 {
			h.state = "connecting"
			if !lastData.IsZero() {
				h.state = "reconnecting"
			}
		}
		h.mu.Unlock()

		began := time.Now()
		current := idx
		n, stalled, err := h.pump(h.sources[idx], func() {
			// Data comes in, so the channel is reachable: the sources that
			// stayed silent just before failed by themselves.
			for _, i := range silent {
				if i != current {
					report(i, false)
				}
			}
			silent = silent[:0]
		}, func() { report(current, true) })
		busy := errors.Is(err, ErrBusy)
		if h.m.opts.OnSession != nil && !busy {
			se := Session{Key: h.key, Name: h.name, Source: h.sources[idx], Started: began, Duration: time.Since(began), Bytes: n}
			switch {
			case h.ctx.Err() != nil:
				se.Outcome = Stopped
			case stalled:
				se.Outcome = Stalled
			case n == 0:
				se.Outcome = Failed
			default:
				se.Outcome = Ended
			}
			if err != nil && se.Outcome != Stopped {
				se.Err = err.Error()
			}
			go h.m.opts.OnSession(se)
		}
		if h.ctx.Err() != nil {
			return
		}
		played := idx
		if n == 0 || stalled || time.Since(began) < minSession {
			idx = (idx + 1) % len(h.sources)
		}
		h.mu.Lock()
		h.lastErr = fmt.Sprintf("%s: %v", h.sources[played].Label, err)
		margin := h.marginLocked(time.Now())
		h.mu.Unlock()
		log.Printf("stream %q: source %d/%d (%s) stopped after %d bytes, %s in the buffer: %v",
			h.name, played+1, len(h.sources), h.sources[played].Label, n, margin.Round(100*time.Millisecond), err)

		// A source refused for the limit of its provider did not fail.
		if n == 0 && !busy && !slices.Contains(silent, played) {
			silent = append(silent, played)
		}
		if n > 0 {
			empty, lastData = 0, time.Now()
			continue // it was working: carry on at once, viewers are on the buffer
		}
		empty++
		if lastData.IsZero() {
			if empty >= maxEmptyRounds*len(h.sources) {
				return // never played: tell the viewer at once
			}
		} else if time.Since(lastData) >= h.m.opts.ReconnectTimeout {
			log.Printf("stream %q: no source came back in %s, giving up", h.name, h.m.opts.ReconnectTimeout)
			return
		}
		if empty%len(h.sources) == 0 { // every source just failed: breathe, longer each time
			delay := min(h.m.opts.RetryDelay<<min(empty/len(h.sources)-1, 6), maxRetryDelay)
			select {
			case <-h.ctx.Done():
				return
			case <-time.After(delay):
			}
		}
	}
}

// pump relays one source until it fails and returns how much it delivered,
// and whether it was abandoned because it stopped sending.
//
// onData is called once, when the source delivers its first bytes, and
// onPlayed once it has been delivering for minSession.
func (h *Hub) pump(src Source, onData, onPlayed func()) (int64, bool, error) {
	started := time.Now()
	played := false
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()

	rc, err := h.m.open(ctx, src)
	if err != nil {
		return 0, false, err
	}
	defer rc.Close()

	h.feedMu.Lock()
	// Looking for the frames we stopped on must not eat the buffer, but a
	// deep buffer allows a longer search.
	h.sp.wait = min(max(min(spliceWait, h.m.opts.BufferTime/4), h.margin()/4), h.m.opts.BufferTime, 3*time.Second)
	h.sp.NewSource()
	h.feedMu.Unlock()

	var (
		total    atomic.Int64
		lastRead atomic.Int64
		reason   atomic.Pointer[string]
		rhythm   atomic.Int64 // longest recent pause between two deliveries (ns)
		trough   atomic.Int64 // buffer level usually left when data arrives after a pause (ns)
	)
	lastRead.Store(time.Now().UnixNano())
	opts := h.m.opts
	low := max(opts.BufferTime-opts.SwitchAfter/2, opts.BufferTime/2)
	noData := min(opts.StallTimeout, max(8*time.Second, 2*opts.BufferTime))
	go func() { // watches the source
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				silence := now.Sub(time.Unix(0, lastRead.Load()))
				var why string
				switch {
				case silence >= opts.StallTimeout:
					why = fmt.Sprintf("aucune donnée reçue pendant %s", opts.StallTimeout)
				case total.Load() == 0 && silence >= noData && h.isPlaying():
					// Viewers are living on the buffer: a replacement that
					// does not even start is not worth waiting for.
					why = fmt.Sprintf("aucune donnée reçue pendant %s", noData)
				case total.Load() > 0 && silence >= max(opts.SwitchAfter, 2*time.Duration(rhythm.Load()), min(h.margin()/4, 8*time.Second)) &&
					h.margin() < max(low, time.Duration(trough.Load())-opts.SwitchAfter):
					// Blocked: silent for twice as long as its usual pauses,
					// and the buffer has fallen under the level it normally
					// keeps. Both are needed: many providers send well ahead
					// of real time, in bursts separated by pauses, and such
					// a source is not late, it is waiting for us. Acting as
					// soon as the level drops (rather than when the buffer
					// is nearly empty) leaves the replacement a chance to
					// still carry the frames we stopped on. A deep buffer buys
					// patience: there is no hurry while it holds many times
					// the silence.
					why = fmt.Sprintf("flux bloqué depuis %s", silence.Round(100*time.Millisecond))
				default:
					continue
				}
				reason.Store(&why)
				cancel()
				return
			}
		}
	}()

	buf := make([]byte, 64*1024)
	carry := 0 // bytes of an incomplete TS packet kept from the previous read
	for {
		n, err := rc.Read(buf[carry:])
		if n > 0 {
			now := time.Now().UnixNano()
			if gap := now - lastRead.Load(); total.Load() > 0 && gap > int64(100*time.Millisecond) {
				rhythm.Store(max(gap, rhythm.Load()*9/10))
				// Follows drops at once and recoveries slowly.
				if m, t := int64(h.margin()), trough.Load(); t == 0 || m < t {
					trough.Store(m)
				} else if m < int64(time.Hour) {
					trough.Store(t + (m-t)/4)
				}
			}
			lastRead.Store(now)
			if total.Load() == 0 {
				onData()
			}
			if !played && time.Since(started) >= minSession {
				played = true
				onPlayed()
			}
			total.Add(int64(n))
			avail := carry + n
			whole := avail - avail%tsPacket
			h.feedMu.Lock()
			h.sp.Write(buf[:whole])
			h.feedMu.Unlock()
			carry = copy(buf, buf[whole:avail])
		}
		if err != nil {
			why := reason.Load()
			if why != nil {
				err = errors.New(*why)
			} else if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				err = errors.New("flux terminé par la source")
			}
			return total.Load(), why != nil, err
		}
	}
}
