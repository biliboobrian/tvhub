package stream

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tvhub/internal/journal"
)

// fakeStream plays a synthetic TS in real time: one frame per millisecond,
// timestamps advancing by one millisecond too. It can end or freeze after a
// number of frames.
type fakeStream struct {
	ctx     context.Context
	start   time.Time
	g       *gen
	tag     byte
	n       int
	base    int64
	endAt   int // > 0: EOF after that many frames
	stallAt int // > 0: freezes after that many frames
}

func (f *fakeStream) Read(p []byte) (int, error) {
	if f.endAt > 0 && f.n >= f.endAt {
		return 0, io.EOF
	}
	if f.stallAt > 0 && f.n >= f.stallAt {
		<-f.ctx.Done()
		return 0, io.EOF
	}
	if f.start.IsZero() {
		f.start = time.Now()
	}
	select {
	case <-f.ctx.Done():
		return 0, io.EOF
	case <-time.After(time.Millisecond):
	}
	// Whatever the precision of the timer, stay exactly in real time.
	due := int(time.Since(f.start)/time.Millisecond) + 1
	var out []byte
	for i := 0; f.n < due && i < 40; i++ {
		if (f.endAt > 0 && f.n >= f.endAt) || (f.stallAt > 0 && f.n >= f.stallAt) {
			break
		}
		if f.n%10 == 0 {
			out = append(out, f.g.psi()...)
		}
		out = append(out, f.g.frame(genVideo, f.tag, f.n, f.base+int64(f.n)*90, f.n%10 == 0)...)
		f.n++
	}
	return copy(p, out), nil
}

func (f *fakeStream) Close() error { return nil }

func live(ctx context.Context, tag byte) *fakeStream {
	return &fakeStream{ctx: ctx, g: newGen(false), tag: tag, base: int64(tag) * 1_000_000}
}

func testOpts() Options {
	return Options{
		BurstBytes: 4 * chunkSize, ClientBufferBytes: 64 * chunkSize,
		IdleTimeout: 50 * time.Millisecond, StallTimeout: 2 * time.Second, RetryDelay: 5 * time.Millisecond,
		BufferTime: 300 * time.Millisecond, SwitchAfter: 40 * time.Millisecond,
	}
}

func read(t *testing.T, c *Client) []byte {
	t.Helper()
	select {
	case b, ok := <-c.C():
		if !ok {
			t.Fatal("client closed unexpectedly")
		}
		return b
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for data")
	}
	return nil
}

// readFor gathers what a viewer receives during d.
func readFor(t *testing.T, c *Client, d time.Duration) []byte {
	t.Helper()
	var out []byte
	deadline := time.After(d)
	for {
		select {
		case b, ok := <-c.C():
			if !ok {
				t.Fatal("client closed unexpectedly")
			}
			out = append(out, b...)
		case <-deadline:
			return out
		}
	}
}

func TestFanOutSharesOneUpstream(t *testing.T) {
	var opens atomic.Int32
	m := NewManager(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		opens.Add(1)
		return live(ctx, 'A'), nil
	}, testOpts())
	src := []Source{{Label: "a", URL: "http://a/"}}

	c1, err := m.Subscribe("ch:1", "one", src, "c1")
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := m.Subscribe("ch:1", "one", src, "c2")
	for i := 0; i < 5; i++ {
		if b := read(t, c1); len(b)%tsPacket != 0 {
			t.Fatalf("chunk of %d bytes is not packet aligned", len(b))
		}
		read(t, c2)
	}
	if n := opens.Load(); n != 1 {
		t.Fatalf("upstream opened %d times, want 1", n)
	}
	st := m.Status()
	if len(st) != 1 || len(st[0].Clients) != 2 || st[0].State != "streaming" {
		t.Fatalf("unexpected status: %+v", st)
	}
	// The stream is held back by about BufferTime.
	if st[0].BufferMs < 150 || st[0].BufferMs > 600 {
		t.Fatalf("buffer of %d ms, want about 300", st[0].BufferMs)
	}

	// The upstream must stop once everybody has left.
	c1.Close()
	c2.Close()
	c2.Close() // idempotent
	deadline := time.Now().Add(2 * time.Second)
	for len(m.Status()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("hub still alive after idle timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFailoverOnError(t *testing.T) {
	m := NewManager(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		if s.Label == "bad" {
			return nil, errors.New("boom")
		}
		return live(ctx, 'B'), nil
	}, testOpts())
	c, err := m.Subscribe("ch:1", "one", []Source{{Label: "bad"}, {Label: "good"}}, "c")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if frames := check(t, readFor(t, c, 700*time.Millisecond)); len(frames) == 0 || frames[0].tag != 'B' {
		t.Fatalf("data does not come from the backup source")
	}
	st := m.Status()[0]
	if st.Source != "good" || st.LastError == "" {
		t.Fatalf("unexpected status: %+v", st)
	}
}

// The heart of the matter: when the current source freezes, the next one is
// started while viewers are served from the buffer, and what they receive is
// one continuous, valid stream.
func TestSeamlessSwitchWhenSourceFreezes(t *testing.T) {
	m := NewManager(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		f := live(ctx, s.Label[0])
		if s.Label == "A" {
			f.stallAt = 300
		}
		return f, nil
	}, testOpts())
	c, err := m.Subscribe("ch:1", "one", []Source{{Label: "A"}, {Label: "B"}}, "c")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	start := time.Now()
	var data []byte
	var gaps []time.Duration
	last := time.Now()
	for time.Since(start) < 1500*time.Millisecond {
		b := read(t, c)
		if d := time.Since(last); len(data) > 0 && d > 100*time.Millisecond {
			gaps = append(gaps, d.Round(time.Millisecond))
		}
		last = time.Now()
		data = append(data, b...)
	}
	frames := check(t, data) // continuity counters and DTS hold across the switch
	junction := -1
	for i, f := range frames {
		if f.tag == 'B' {
			junction = i
			break
		}
	}
	if junction <= 0 {
		t.Fatalf("never switched to the backup source (%d frames)", len(frames))
	}
	if a, b := frames[junction-1], frames[junction]; a.tag != 'A' || !b.key || b.dts-a.dts != 90 {
		t.Fatalf("bad junction: %+v then %+v", a, b)
	}
	// The viewer must not have waited: the buffer covered the switch.
	if len(gaps) > 0 {
		t.Fatalf("viewer starved during the switch: gaps %v", gaps)
	}
	st := m.Status()[0]
	if st.Source != "B" || st.Switches != 1 {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestReconnectsSameSourceWhenItEnds(t *testing.T) {
	var opens atomic.Int32
	m := NewManager(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		f := live(ctx, 'A')
		if opens.Add(1) == 1 {
			f.endAt = 200
		}
		return f, nil
	}, testOpts())
	c, _ := m.Subscribe("ch:1", "one", []Source{{Label: "only"}}, "c")
	defer c.Close()
	// Both connections play the same stream from frame 0: the second one is
	// recognised and resumed exactly where the first one stopped.
	frames := check(t, readFor(t, c, 1200*time.Millisecond))
	for i, f := range frames {
		if f.seq != frames[0].seq+i {
			t.Fatalf("frame %d is %d: repeated or lost frame at the reconnection", i, f.seq)
		}
	}
	if st := m.Status()[0]; st.Switches != 1 || st.Seamless != 1 || len(frames) < 300 {
		t.Fatalf("switches=%d seamless=%d frames=%d", st.Switches, st.Seamless, len(frames))
	}
}

func TestGiveUpWhenNoSourceWorks(t *testing.T) {
	m := NewManager(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		return nil, errors.New("boom")
	}, testOpts())
	c, _ := m.Subscribe("ch:1", "one", []Source{{Label: "a"}, {Label: "b"}}, "c")
	select {
	case _, ok := <-c.C():
		if ok {
			t.Fatal("received data from a dead channel")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("hub never gave up")
	}
	if len(m.Status()) != 0 {
		t.Fatal("dead hub still registered")
	}
}

func TestSlowClientIsDropped(t *testing.T) {
	m := NewManager(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		return live(ctx, 'A'), nil
	}, testOpts())
	src := []Source{{Label: "a"}}
	slow, _ := m.Subscribe("ch:1", "one", src, "slow")
	fast, _ := m.Subscribe("ch:1", "one", src, "fast")
	defer fast.Close()
	readFor(t, fast, 1500*time.Millisecond) // far more than the slow client can queue
	n := 0
	for range slow.C() { // must terminate: the channel was closed by the hub
		n++
	}
	if n == 0 {
		t.Fatal("slow client received nothing before being dropped")
	}
}

// A single source stops sending, then cannot be reopened for a while: the
// viewer stays attached and gets the stream back when the source returns.
func TestReconnectsSingleSourceAfterOutage(t *testing.T) {
	var opens atomic.Int32
	m := NewManager(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		switch n := opens.Add(1); {
		case n == 1:
			f := live(ctx, 'A')
			f.stallAt = 200 // no more packets, connection left open
			return f, nil
		case n <= 6:
			return nil, errors.New("down")
		}
		return live(ctx, 'B'), nil
	}, testOpts())
	c, _ := m.Subscribe("ch:1", "one", []Source{{Label: "only"}}, "c")
	defer c.Close()

	frames := check(t, readFor(t, c, 2500*time.Millisecond))
	var a, b int
	for _, f := range frames {
		switch f.tag {
		case 'A':
			a++
		case 'B':
			b++
		}
	}
	if a < 150 || b < 100 {
		t.Fatalf("frames before the outage: %d, after: %d (opens: %d)", a, b, opens.Load())
	}
	if st := m.Status(); len(st) != 1 || st[0].State != "streaming" {
		t.Fatalf("status after the outage: %+v", st)
	}
}

// The outage lasts longer than ReconnectTimeout: the hub ends.
func TestGiveUpWhenSourceNeverComesBack(t *testing.T) {
	var opens atomic.Int32
	opts := testOpts()
	opts.ReconnectTimeout = 300 * time.Millisecond
	m := NewManager(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		if opens.Add(1) == 1 {
			f := live(ctx, 'A')
			f.endAt = 100
			return f, nil
		}
		return nil, errors.New("down")
	}, opts)
	c, _ := m.Subscribe("ch:1", "one", []Source{{Label: "only"}}, "c")
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-c.C():
			if !ok {
				if n := opens.Load(); n < 4 {
					t.Fatalf("gave up after %d attempts only", n)
				}
				return
			}
		case <-deadline:
			t.Fatal("hub never gave up")
		}
	}
}

// A source that gives nothing while another one plays is reported as
// failed, and the one that plays as working; when no source answers,
// nothing is reported: the fault may be ours.
func TestReportsSources(t *testing.T) {
	var mu sync.Mutex
	got := map[string][]bool{}
	opts := testOpts()
	opts.OnSource = func(s Source, ok bool) {
		mu.Lock()
		got[s.Label] = append(got[s.Label], ok)
		mu.Unlock()
	}
	m := NewManager(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		if s.Label != "good" {
			return nil, errors.New("boom")
		}
		return live(ctx, 'B'), nil
	}, opts)
	c, err := m.Subscribe("ch:1", "one", []Source{{Label: "bad"}, {Label: "good"}}, "c")
	if err != nil {
		t.Fatal(err)
	}
	readFor(t, c, 500*time.Millisecond)
	c.Close()
	c, err = m.Subscribe("ch:2", "two", []Source{{Label: "dead1"}, {Label: "dead2"}}, "c")
	if err == nil {
		for range c.C() { // ends when the hub gives up
		}
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got["bad"]) != 1 || got["bad"][0] || len(got["dead1"])+len(got["dead2"]) != 0 {
		t.Errorf("reports: %v", got)
	}
	for _, ok := range got["good"] {
		if !ok {
			t.Errorf("the playing source was reported as failed: %v", got)
		}
	}
}

// A source whose provider has no connection left is skipped without being
// blamed, and every real connection is reported once it is over.
func TestLimitAndSessions(t *testing.T) {
	lim := NewLimiter()
	var mu sync.Mutex
	var failed []string
	var sessions []Session
	opts := testOpts()
	opts.OnSource = func(src Source, ok bool) {
		if !ok {
			mu.Lock()
			failed = append(failed, src.Label)
			mu.Unlock()
		}
	}
	opts.OnSession = func(se Session) {
		mu.Lock()
		sessions = append(sessions, se)
		mu.Unlock()
	}
	m := NewManager(Limited(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		return live(ctx, s.Label[0]), nil
	}, lim), opts)

	one, err := m.Subscribe("ch:1", "one", []Source{{Label: "A", PlaylistID: 7, MaxConns: 1}}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	read(t, one)
	if lim.InUse(7) != 1 {
		t.Fatalf("connections in use: %d", lim.InUse(7))
	}
	// The second channel has a source on the same account, then another one.
	two, err := m.Subscribe("ch:2", "two", []Source{{Label: "B", PlaylistID: 7, MaxConns: 1}, {Label: "C", PlaylistID: 8}}, "c2")
	if err != nil {
		t.Fatal(err)
	}
	read(t, two)
	st := m.Status()
	for _, h := range st {
		if h.Key == "ch:2" && h.Source != "C" {
			t.Errorf("second channel plays %q, want C", h.Source)
		}
	}
	one.Close()
	two.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := len(sessions)
		mu.Unlock()
		if n >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(failed) != 0 {
		t.Errorf("sources blamed: %v", failed)
	}
	if len(sessions) != 2 {
		t.Fatalf("sessions: %+v", sessions)
	}
	for _, se := range sessions {
		if se.Outcome != Stopped || se.Bytes == 0 || se.Source.Label == "B" {
			t.Errorf("session %+v", se)
		}
	}
	if lim.InUse(7) != 0 || lim.InUse(8) != 0 {
		t.Errorf("connections left in use: %d, %d", lim.InUse(7), lim.InUse(8))
	}
}

// The journal is told about the life of a stream: its start, the source
// that gives nothing, the one that plays, the change of source and the end.
func TestJournalTellsTheStory(t *testing.T) {
	var (
		mu  sync.Mutex
		got []journal.Event
	)
	journal.Start(func(batch []journal.Event) error {
		mu.Lock()
		defer mu.Unlock()
		for _, e := range batch {
			if e.Channel == "story" {
				got = append(got, e)
			}
		}
		return nil
	})
	m := NewManager(func(ctx context.Context, s Source) (io.ReadCloser, error) {
		switch s.Label {
		case "bad":
			return nil, errors.New("boom")
		case "freezes":
			f := live(ctx, 'A')
			f.stallAt = 600
			return f, nil
		}
		return live(ctx, 'B'), nil
	}, testOpts())
	c, err := m.Subscribe("ch:9", "story", []Source{{Label: "bad"}, {Label: "freezes"}, {Label: "good"}}, "10.0.0.9")
	if err != nil {
		t.Fatal(err)
	}
	readFor(t, c, 1500*time.Millisecond)
	m.Close("ch:9")
	journal.Flush()

	mu.Lock()
	defer mu.Unlock()
	want := []struct{ level, text string }{
		{journal.Info, "Flux démarré pour 10.0.0.9 : 3 sources actives"},
		{journal.Warn, "Source « bad » (1/3) : rien reçu"},
		{journal.Info, "Source « freezes » (2/3) connectée"},
		{journal.Warn, "Source « freezes » (2/3) arrêtée"},
		{"", "Changement de source : « freezes » → « good »"},
		{journal.Info, "Flux arrêté (coupé)"},
	}
	i := 0
	for _, e := range got {
		if i < len(want) && strings.HasPrefix(e.Message, want[i].text) && (want[i].level == "" || e.Level == want[i].level) && e.Kind == journal.Stream {
			i++
		}
	}
	if i < len(want) {
		t.Errorf("no %q event (or not in that order) in:", want[i].text)
		for _, e := range got {
			t.Logf("%s %s", e.Level, e.Message)
		}
	}
}
