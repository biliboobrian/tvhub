package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tvhub/internal/journal"
	"tvhub/internal/probe"
	"tvhub/internal/store"
)

// testJob is the (single) test run of a playlist, running or finished.
// testSlot lets one playlist be tested at a time: playlists often come from
// the same provider, and two runs would fight for its connections and mark
// healthy streams as cut.
var testSlot = make(chan struct{}, 1)

type testJob struct {
	mu     sync.Mutex
	cancel context.CancelFunc

	Running    bool           `json:"running"`
	Queued     bool           `json:"queued"`  // waiting for the test of another playlist to end
	Current    string         `json:"current"` // stream whose test started last
	Cancelled  bool           `json:"cancelled"`
	Total      int            `json:"total"`
	Done       int            `json:"done"`
	Counts     map[string]int `json:"counts"` // verdict -> entries, for this run
	Parallel   int            `json:"parallel"`
	Limit      int            `json:"limit"`   // parallelism actually used, lowered when the provider cuts streams
	Retried    int            `json:"retried"` // tests run again because they were cut or refused
	Seconds    int            `json:"seconds"`
	StartedAt  int64          `json:"started_at"`
	FinishedAt int64          `json:"finished_at"`
	Added      *addResult     `json:"added"` // outcome of the automatic import, if one was asked
}

type testRequest struct {
	EntryIDs     []int64 `json:"entry_ids"` // empty: every entry matching the filter
	Query        string  `json:"q"`
	Group        *string `json:"group"`
	Verdict      string  `json:"verdict"`
	OnlyUntested bool    `json:"only_untested"`
	Known        bool    `json:"known"` // only the streams of channels that already exist
	Parallel     int     `json:"parallel"`
	Seconds      int     `json:"seconds"`

	// AutoAdd, when set, imports the streams into their corresponding
	// channels once the test is over.
	AutoAdd *addOptions `json:"auto_add"`
}

func (req *testRequest) normalize() {
	if req.Parallel < 1 {
		req.Parallel = 3
	}
	req.Parallel = min(req.Parallel, 16)
	if req.Seconds < 1 {
		req.Seconds = 10
	}
	req.Seconds = min(max(req.Seconds, 4), 120)
}

// startTest launches the test of some entries of a playlist in the background.
func (s *Server) startTest(playlistID int64, req testRequest) (*testJob, error) {
	req.normalize()
	// Never more tests at once than the provider accepts connections.
	if p, err := s.store.GetPlaylist(playlistID); err == nil && p.MaxConns > 0 {
		req.Parallel = min(req.Parallel, p.MaxConns)
	}
	f := store.EntryFilter{PlaylistID: playlistID, Query: strings.TrimSpace(req.Query), Verdict: req.Verdict}
	if req.Group != nil {
		f.Group, f.HasGroup = *req.Group, true
	}
	if req.OnlyUntested {
		f.Verdict = "untested"
	}
	if req.Known {
		f.Imported = "known"
	}
	var entries []store.Entry
	var err error
	if len(req.EntryIDs) > 0 {
		ids := slices.Clone(req.EntryIDs)
		slices.Sort(ids)
		if entries, err = s.store.EntriesByID(slices.Compact(ids)); err != nil {
			return nil, err
		}
		entries = slices.DeleteFunc(entries, func(e store.Entry) bool { return e.PlaylistID != playlistID })
		entries = s.store.Allowed(entries)
	} else if entries, err = s.store.AllEntries(f); err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("aucun flux à tester")
	}

	ctx, cancel := context.WithCancel(context.Background())
	job := &testJob{
		cancel: cancel, Running: true, Total: len(entries), Counts: map[string]int{},
		Parallel: req.Parallel, Limit: req.Parallel, Seconds: req.Seconds, StartedAt: time.Now().Unix(),
	}
	s.testMu.Lock()
	if old := s.tests[playlistID]; old != nil && old.snapshot().Running {
		s.testMu.Unlock()
		cancel()
		return nil, errors.New("un test est déjà en cours sur cette playlist")
	}
	s.tests[playlistID] = job
	s.testMu.Unlock()

	// Providers limit simultaneous connections: some cut the streams already
	// open, others refuse the new one. Neither says anything about the
	// stream itself, so:
	//   - a stream cut while others were being tested lowers the parallelism
	//     and is tested again;
	//   - a refused stream is tested again alone; if it then plays, the
	//     refusal was the limit, and the parallelism is lowered too.
	type item struct {
		e       store.Entry
		solo    bool // must run with nothing else in flight
		refused bool // is being re-run because it was refused
		last    bool // no further retry
	}
	var (
		mu        sync.Mutex
		cond      = sync.NewCond(&mu)
		pending   = make([]item, len(entries))
		inflight  int
		exclusive bool // a solo test is running
		limit     = req.Parallel
	)
	for i, e := range entries {
		pending[i] = item{e: e}
	}
	go func() { // wake the scheduler up when the run is cancelled
		<-ctx.Done()
		cond.Broadcast()
	}()
	lower := func() { // mu held
		if limit > 1 {
			limit--
			job.mu.Lock()
			job.Limit = limit
			job.mu.Unlock()
		}
	}

	run := func(it item, startedLimit int) {
		if it.solo { // let the provider release the connections just closed
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
		ua := it.e.UserAgent
		if ua == "" {
			ua = s.cfg.UserAgent
		}
		job.mu.Lock()
		job.Current = it.e.Name
		job.mu.Unlock()
		var res probe.Result
		if link, err := s.links.Resolve(ctx, it.e.URL); err != nil {
			res = probe.Failed(err.Error())
		} else {
			res = probe.Run(ctx, s.cfg.FFmpegPath, link, ua, time.Duration(req.Seconds)*time.Second)
		}

		mu.Lock()
		inflight--
		if it.solo {
			exclusive = false
		}
		var again *item
		if ctx.Err() == nil && !it.last {
			switch {
			case res.Cut && !it.solo && startedLimit > 1:
				if limit == startedLimit {
					lower()
				}
				again = &item{e: it.e, solo: limit == 1, last: limit == 1}
			case res.Cut && !it.solo: // alone already: one more try after a pause
				again = &item{e: it.e, solo: true, last: true}
			case res.Suspect() && !res.Cut && !it.solo:
				again = &item{e: it.e, solo: true, refused: true, last: true}
			}
		}
		if again == nil && it.refused && res.OK {
			lower() // it plays when alone: the refusal was the connection limit
		}
		if again != nil {
			pending = append([]item{*again}, pending...)
			job.mu.Lock()
			job.Retried++
			job.mu.Unlock()
		}
		mu.Unlock()
		cond.Broadcast()
		if again != nil || ctx.Err() != nil {
			return // an interrupted measurement means nothing
		}
		raw, _ := json.Marshal(res)
		if err := s.store.SaveTest(it.e, res.Verdict, res.Score, raw); err != nil {
			journal.Errorf("test: %v", err)
		}
		job.mu.Lock()
		job.Done++
		job.Counts[res.Verdict]++
		job.mu.Unlock()
	}

	go func() {
		defer cancel()
		select {
		case testSlot <- struct{}{}:
		default:
			job.mu.Lock()
			job.Queued = true
			job.mu.Unlock()
			select {
			case testSlot <- struct{}{}:
			case <-ctx.Done():
			}
			job.mu.Lock()
			job.Queued = false
			job.StartedAt = time.Now().Unix()
			job.mu.Unlock()
		}
		if ctx.Err() == nil {
			defer func() { <-testSlot }()
		}
		var wg sync.WaitGroup
		mu.Lock()
		for {
			canStart := func() bool {
				if len(pending) == 0 || exclusive || inflight >= limit {
					return false
				}
				return !pending[0].solo || inflight == 0
			}
			for ctx.Err() == nil && !canStart() && !(len(pending) == 0 && inflight == 0) {
				cond.Wait()
			}
			if ctx.Err() != nil || len(pending) == 0 {
				break
			}
			it := pending[0]
			pending = pending[1:]
			inflight++
			exclusive = it.solo
			wg.Add(1)
			go func(it item, startedLimit int) {
				defer wg.Done()
				run(it, startedLimit)
			}(it, limit)
		}
		mu.Unlock()
		wg.Wait()

		var added *addResult
		if req.AutoAdd != nil && ctx.Err() == nil {
			if res, err := s.addMatching(playlistID, *req.AutoAdd); err != nil {
				journal.Errorf("test: import automatique: %v", err)
			} else {
				added = &res
			}
		}
		job.mu.Lock()
		job.Added = added
		job.Running, job.Cancelled, job.FinishedAt = false, ctx.Err() != nil && job.Done < job.Total, time.Now().Unix()
		job.mu.Unlock()
	}()
	return job, nil
}

func (j *testJob) snapshot() testJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	counts := make(map[string]int, len(j.Counts))
	for k, v := range j.Counts {
		counts[k] = v
	}
	return testJob{
		Running: j.Running, Cancelled: j.Cancelled, Total: j.Total, Done: j.Done, Counts: counts,
		Parallel: j.Parallel, Seconds: j.Seconds, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt, Added: j.Added,
		Limit: j.Limit, Retried: j.Retried, Queued: j.Queued, Current: j.Current,
	}
}

// activity describes one background task, for the status bar of the UI.
type activity struct {
	Kind       string   `json:"kind"` // "test", "guide", "scrape", "retest" or "watch"
	Name       string   `json:"name"` // playlist, guide or page
	PlaylistID int64    `json:"playlist_id,omitempty"`
	Job        *testJob `json:"job,omitempty"`
	// Progress of the import of the Scraper tab; for a watched page being
	// read, the pages read and the sources added so far.
	Done  int `json:"done,omitempty"`
	Total int `json:"total,omitempty"`
	Tried int `json:"tried,omitempty"`
	Added int `json:"added,omitempty"`
}

// guideBusy holds the name of the guide being downloaded, if any.
var guideBusy atomic.Pointer[string]

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	s.testMu.Lock()
	jobs := make(map[int64]*testJob, len(s.tests))
	for id, j := range s.tests {
		jobs[id] = j
	}
	s.testMu.Unlock()

	out := []activity{}
	for id, j := range jobs {
		snap := j.snapshot()
		if !snap.Running {
			continue
		}
		a := activity{Kind: "test", PlaylistID: id, Job: &snap}
		if p, err := s.store.GetPlaylist(id); err == nil {
			a.Name = p.Name
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, k int) bool { // the running one first, then the queue in order
		if out[i].Job.Queued != out[k].Job.Queued {
			return !out[i].Job.Queued
		}
		return out[i].PlaylistID < out[k].PlaylistID
	})
	if name := guideBusy.Load(); name != nil {
		out = append(out, activity{Kind: "guide", Name: *name})
	}
	if a, ok := s.scrapeActivity(); ok {
		out = append(out, a)
	}
	if a, ok := s.retestActivity(); ok {
		out = append(out, a)
	}
	if a, ok := s.watchActivity(); ok {
		out = append(out, a)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) testJob(playlistID int64) *testJob {
	s.testMu.Lock()
	defer s.testMu.Unlock()
	return s.tests[playlistID]
}

func (s *Server) handleStartTest(w http.ResponseWriter, r *http.Request) {
	var req testRequest
	if !readJSON(w, r, &req) {
		return
	}
	id := pathID(r)
	if _, err := s.store.GetPlaylist(id); err != nil {
		fail(w, err)
		return
	}
	job, err := s.startTest(id, req)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job.snapshot())
}

func (s *Server) handleTestStatus(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	totals, err := s.store.TestCounts(id)
	if err != nil {
		fail(w, err)
		return
	}
	out := map[string]any{"job": nil, "totals": totals}
	if job := s.testJob(id); job != nil {
		out["job"] = job.snapshot()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCancelTest(w http.ResponseWriter, r *http.Request) {
	if job := s.testJob(pathID(r)); job != nil {
		job.cancel()
	}
	w.WriteHeader(http.StatusNoContent)
}

// ------------------------------------------- matching entries to channels

// entryMatch tells which channel a playlist entry corresponds to. Channels
// are locked to a profile (quality, codec, frame rate, bitrate class and
// language), so a tested entry only corresponds to the channel of its own
// profile; when the channel exists in other profiles only, Create holds the
// name of the channel that would have to be created.
type entryMatch struct {
	ChannelID   int64  `json:"channel_id"` // 0 when the channel does not exist yet
	ChannelName string `json:"channel_name"`
	Already     bool   `json:"already"` // the entry is already a source of it
	// Profile of the channel, when it is locked: tells channels of the same name apart.
	ChannelProfile string `json:"channel_profile"`
	Create         string `json:"create"`  // name of the missing channel, if any
	Profile        string `json:"profile"` // profile of the missing channel
	Sibling        string `json:"sibling"` // existing channel of another profile

	sibling *store.Channel
	profile probe.Profile
}

type channelMatcher struct {
	byTvg  map[string][]*store.Channel
	byName map[string][]*store.Channel
}

// nameKey is what two names of the same channel have in common: "FR: TF1
// FHD" and "tf1" give the same key.
func nameKey(name string) string { return store.NameKey(name) }

func (s *Server) newChannelMatcher() (*channelMatcher, error) {
	chans, err := s.store.ListChannels()
	if err != nil {
		return nil, err
	}
	m := &channelMatcher{byTvg: map[string][]*store.Channel{}, byName: map[string][]*store.Channel{}}
	for i := range chans {
		c := &chans[i]
		if c.TvgID != "" {
			k := strings.ToLower(c.TvgID)
			m.byTvg[k] = append(m.byTvg[k], c)
		}
		if k := nameKey(c.Name); k != "" {
			m.byName[k] = append(m.byName[k], c)
		}
	}
	return m, nil
}

// match finds the channel an entry is another source of: same name once the
// quality and country markers are removed (or else same guide id), and same
// profile when the entry was tested.
//
// With claim, a tested entry matched to a channel that has no profile yet
// locks it (in this matcher only), exactly as importing it would: the next
// entries of another quality then go to another channel.
func (m *channelMatcher) match(e store.Entry, claim bool) *entryMatch {
	family := m.byName[nameKey(e.Name)]
	if len(family) == 0 && e.TvgID != "" {
		family = m.byTvg[strings.ToLower(e.TvgID)]
	}
	if len(family) == 0 {
		return nil
	}
	p, tested := probe.ProfileFromJSON(e.Test)
	p = p.WithLang(e.Lang)
	var c *store.Channel
	if tested {
		for _, cand := range family { // the channel of this very profile…
			if cand.Profile() == p {
				c = cand
				break
			}
		}
		for _, cand := range family { // …or one that has no profile yet
			if c == nil && !cand.Profile().Locked() {
				c = cand
				if claim {
					c.SetProfile(p)
				}
			}
		}
		if c == nil {
			return &entryMatch{
				Create: probe.BaseName(family[0].Name), Profile: p.String(), Sibling: family[0].Name,
				sibling: family[0], profile: p,
			}
		}
	} else {
		c = family[0]
	}
	out := &entryMatch{ChannelID: c.ID, ChannelName: c.Name}
	if c.Profile().Locked() {
		out.ChannelProfile = c.Profile().String()
	}
	for _, src := range c.Sources {
		if src.URL == e.URL || (src.PlaylistID == e.PlaylistID && src.EntryKey == e.Key) {
			out.Already = true
		}
	}
	return out
}

// addOptions selects which tested streams become sources of the channel
// they correspond to.
type addOptions struct {
	MinVerdict string `json:"min_verdict"` // "good" (default) or "fair"
	Sort       bool   `json:"sort"`        // then order the sources of those channels by performance
	Create     bool   `json:"create"`      // create the channels that do not exist (at all, or in this quality)
	// KnownOnly leaves aside the streams of channels that do not exist at
	// all: Create then only makes the missing qualities of existing names.
	KnownOnly bool `json:"known_only"`
}

type addResult struct {
	Sources  int `json:"sources"`  // sources added
	Channels int `json:"channels"` // existing channels that received sources
	Created  int `json:"created"`  // channels created
	Sorted   int `json:"sorted"`   // channels whose source order changed
}

// addMatching adds the streams of a playlist that tested well enough as
// sources of their corresponding channel, best score first.
func (s *Server) addMatching(playlistID int64, opts addOptions) (addResult, error) {
	var res addResult
	verdicts := []string{probe.Good}
	if opts.MinVerdict == probe.Fair {
		verdicts = append(verdicts, probe.Fair)
	}
	var entries []store.Entry
	for _, v := range verdicts {
		list, err := s.store.AllEntries(store.EntryFilter{PlaylistID: playlistID, Verdict: v})
		if err != nil {
			return res, err
		}
		entries = append(entries, list...)
	}
	matcher, err := s.newChannelMatcher()
	if err != nil {
		return res, err
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Score > entries[j].Score })

	type variant struct {
		name    string
		sibling *store.Channel
		ids     []int64
	}
	perChannel := map[int64][]int64{}
	touched := map[int64]bool{} // channels these streams belong to, new source or not
	variants := map[string]*variant{}
	newNames := map[string]string{} // name key -> name of the channels being created
	var variantOrder []string
	for _, e := range entries {
		m := matcher.match(e, true)
		if m == nil && opts.Create && !opts.KnownOnly {
			// No channel of that name at all: one is created per measured
			// profile, and the streams of the same channel are grouped in it.
			if p, ok := probe.ProfileFromJSON(e.Test); ok {
				p = p.WithLang(e.Lang)
				m = &entryMatch{Create: probe.BaseName(e.Name), profile: p}
				if name, seen := newNames[nameKey(e.Name)]; seen {
					m.Create = name // same channel, written another way
				} else {
					newNames[nameKey(e.Name)] = m.Create
				}
			}
		}
		switch {
		case m == nil:
		case m.ChannelID != 0:
			touched[m.ChannelID] = true
			if !m.Already {
				perChannel[m.ChannelID] = append(perChannel[m.ChannelID], e.ID)
				res.Sources++
			}
		case opts.Create:
			// One channel per name and per profile.
			key := nameKey(m.Create) + "|" + m.profile.String()
			v := variants[key]
			if v == nil {
				v = &variant{name: m.Create, sibling: m.sibling}
				variants[key] = v
				variantOrder = append(variantOrder, key)
			}
			v.ids = append(v.ids, e.ID)
			res.Sources++
		}
	}
	res.Channels = len(perChannel)
	for channelID, ids := range perChannel {
		if _, err := s.store.ImportEntries(store.ImportRequest{EntryIDs: ids, Mode: store.ImportAppend, ChannelID: channelID}); err != nil {
			return res, err
		}
	}
	for _, key := range variantOrder {
		v := variants[key]
		ids, err := s.store.ImportEntries(store.ImportRequest{EntryIDs: v.ids, Mode: store.ImportMerge, Name: v.name})
		if err != nil {
			return res, err
		}
		// The new channel is the same channel in another profile: it keeps
		// the logo, the group and the guide of its sibling.
		if c, err := s.store.GetChannel(ids[0]); err == nil && v.sibling != nil {
			c.Logo, c.Group, c.TvgID = v.sibling.Logo, v.sibling.Group, v.sibling.TvgID
			s.store.UpdateChannel(c)
		}
		res.Created++
	}
	for channelID := range touched {
		changed := false
		if opts.Sort {
			if changed, err = s.store.SortSourcesByPerformance(channelID); err != nil {
				return res, err
			}
			if changed {
				res.Sorted++
			}
		}
		if changed || perChannel[channelID] != nil {
			s.mgr.Close(hubKey(channelID)) // restart on the new source list
		}
	}
	if res.Created > 0 {
		s.guidesChanged()
	}
	return res, nil
}

func (s *Server) handleAddMatching(w http.ResponseWriter, r *http.Request) {
	var opts addOptions
	if !readJSON(w, r, &opts) {
		return
	}
	res, err := s.addMatching(pathID(r), opts)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleSortSources orders the sources of one channel by performance.
func (s *Server) handleSortSources(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	if _, err := s.store.SortSourcesByPerformance(id); err != nil {
		fail(w, err)
		return
	}
	s.sourcesChanged(w, id)
}

func (s *Server) handleTestHistory(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.TestHistory(pathID(r))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}
