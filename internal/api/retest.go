package api

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"tvhub/internal/journal"
	"tvhub/internal/probe"
	"tvhub/internal/store"
)

// retestSeconds is how long each source is measured by the periodic test.
const retestSeconds = 10

// retestState follows the periodic test of the sources of the channels.
type retestState struct {
	mu      sync.Mutex
	running bool
	done    int
	total   int
}

// retestSources tests again the sources of the published channels whose last
// test is older than SOURCE_RETEST_HOURS, one at a time, then moves those
// that no longer play behind the others. It is called every minute, and does
// nothing while a pass or the test of a playlist is running.
//
// A source is left for a later pass when its channel is being watched (it
// visibly works), or when something else of its playlist is being played:
// most providers accept one connection per account, and a test would cut
// what the viewer is watching.
func (s *Server) retestSources(ctx context.Context) {
	if s.cfg.SourceRetest <= 0 {
		return
	}
	s.retest.mu.Lock()
	if s.retest.running {
		s.retest.mu.Unlock()
		return
	}
	s.retest.running = true
	s.retest.done, s.retest.total = 0, 0
	s.retest.mu.Unlock()
	defer func() {
		s.retest.mu.Lock()
		s.retest.running, s.retest.total = false, 0
		s.retest.mu.Unlock()
	}()

	due, err := s.store.SourcesDue(time.Now().Add(-s.cfg.SourceRetest))
	if err != nil {
		journal.Errorf("retest: %v", err)
		return
	}
	free := func(d store.DueSource) bool {
		return !s.watched(d.ChannelID) && (d.PlaylistID == 0 || s.conns.InUse(d.PlaylistID) == 0)
	}
	n := 0
	for _, d := range due {
		if free(d) {
			due[n] = d
			n++
		}
	}
	if due = due[:n]; n == 0 {
		return
	}
	select {
	case testSlot <- struct{}{}:
		defer func() { <-testSlot }()
	default:
		return // a playlist is being tested: next minute
	}
	s.retest.mu.Lock()
	s.retest.total = n
	s.retest.mu.Unlock()

	counts := map[string]int{}
	for _, d := range due {
		if ctx.Err() != nil {
			return
		}
		if free(d) && s.conns.Acquire(d.PlaylistID, d.MaxConns) {
			res := s.probeSource(ctx, d)
			s.conns.Release(d.PlaylistID)
			if ctx.Err() != nil {
				return // an interrupted measurement means nothing
			}
			raw, _ := json.Marshal(res)
			if err := s.store.SaveSourceTest(d, res.Verdict, res.Score, raw); err != nil {
				journal.Errorf("retest: source %d: %v", d.ID, err)
			}
			counts[res.Verdict]++
		}
		s.retest.mu.Lock()
		s.retest.done++
		s.retest.mu.Unlock()
	}
	moved, err := s.store.DemoteDeadSources()
	if err != nil {
		journal.Errorf("retest: %v", err)
	}
	journal.Infof("retest: %d sources of channels tested again (%d good, %d fair, %d poor, %d dead), order changed in %d channels",
		counts[probe.Good]+counts[probe.Fair]+counts[probe.Poor]+counts[probe.Dead],
		counts[probe.Good], counts[probe.Fair], counts[probe.Poor], counts[probe.Dead], moved)
}

// probeSource measures one source. A stream that was cut or refused is
// measured once more after a pause: the provider may just have been busy.
func (s *Server) probeSource(ctx context.Context, d store.DueSource) probe.Result {
	ua := d.UserAgent
	if ua == "" {
		ua = s.cfg.UserAgent
	}
	var res probe.Result
	for try := 0; try < 2; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return res
			case <-time.After(3 * time.Second):
			}
		}
		link, err := s.links.Resolve(ctx, d.URL)
		if err != nil {
			res = probe.Failed(err.Error())
		} else {
			res = probe.Run(ctx, s.cfg.FFmpegPath, link, ua, retestSeconds*time.Second)
		}
		if !res.Suspect() {
			break
		}
	}
	return res
}

// watched tells whether a channel is being played.
func (s *Server) watched(channelID int64) bool {
	key := hubKey(channelID)
	for _, h := range s.mgr.Status() {
		if h.Key == key {
			return true
		}
	}
	return false
}

func (s *Server) retestActivity() (activity, bool) {
	s.retest.mu.Lock()
	defer s.retest.mu.Unlock()
	if !s.retest.running || s.retest.total == 0 {
		return activity{}, false
	}
	return activity{Kind: "retest", Name: "sources des chaînes", Done: s.retest.done, Total: s.retest.total}, true
}
