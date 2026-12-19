package api

import (
	"net/http"

	"tvhub/internal/probe"
)

// General import: the streams of every playlist and portal that belong to
// the channels that already exist, tested and added in one go.

type generalRow struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Entries  int    `json:"entries"`
	Known    int    `json:"known"`    // streams of existing channels
	Untested int    `json:"untested"` // of which never tested
	Good     int    `json:"good"`
	Fair     int    `json:"fair"`
	Job      any    `json:"job"` // test running or queued, if any
}

func (s *Server) handleGeneralImport(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.ListPlaylists()
	if err != nil {
		fail(w, err)
		return
	}
	counts, err := s.store.KnownCounts()
	if err != nil {
		fail(w, err)
		return
	}
	rows := make([]generalRow, 0, len(ps))
	for _, p := range ps {
		row := generalRow{ID: p.ID, Name: p.Name, Kind: p.Kind, Entries: p.EntryCount}
		for verdict, n := range counts[p.ID] {
			row.Known += n
			switch verdict {
			case "":
				row.Untested = n
			case probe.Good:
				row.Good = n
			case probe.Fair:
				row.Fair = n
			}
		}
		if job := s.testJob(p.ID); job != nil {
			if job.snapshot().Running {
				row.Job = job.snapshot()
			}
		}
		rows = append(rows, row)
	}
	writeJSON(w, http.StatusOK, rows)
}

// handleGeneralTest starts, on every playlist, the test of the streams of
// existing channels. The tests run one playlist after the other.
func (s *Server) handleGeneralTest(w http.ResponseWriter, r *http.Request) {
	var req testRequest
	if !readJSON(w, r, &req) {
		return
	}
	// A stream already tested is never tested again here, be it in this
	// playlist or, under the same address, in another one.
	req.EntryIDs, req.Query, req.Group, req.Verdict, req.Known, req.OnlyUntested = nil, "", nil, "", true, true
	adopted, err := s.store.AdoptTests()
	if err != nil {
		fail(w, err)
		return
	}
	if req.AutoAdd != nil {
		req.AutoAdd.KnownOnly = true
	}
	ps, err := s.store.ListPlaylists()
	if err != nil {
		fail(w, err)
		return
	}
	out := struct {
		Playlists int `json:"playlists"`
		Streams   int `json:"streams"`
		Adopted   int `json:"adopted"` // results taken from the same stream in another playlist
	}{Adopted: adopted}
	for _, p := range ps {
		// A playlist with nothing to test, or already being tested, is skipped.
		if job, err := s.startTest(p.ID, req); err == nil {
			out.Playlists++
			out.Streams += job.snapshot().Total
		}
	}
	writeJSON(w, http.StatusAccepted, out)
}

func (s *Server) handleGeneralCancel(w http.ResponseWriter, r *http.Request) {
	s.testMu.Lock()
	jobs := make([]*testJob, 0, len(s.tests))
	for _, job := range s.tests {
		jobs = append(jobs, job)
	}
	s.testMu.Unlock()
	for _, job := range jobs {
		job.cancel()
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleGeneralAdd adds the tested streams of every playlist to the
// channels they belong to, without creating any channel of a new name.
func (s *Server) handleGeneralAdd(w http.ResponseWriter, r *http.Request) {
	var opts addOptions
	if !readJSON(w, r, &opts) {
		return
	}
	opts.KnownOnly = true
	ps, err := s.store.ListPlaylists()
	if err != nil {
		fail(w, err)
		return
	}
	var total addResult
	for _, p := range ps {
		res, err := s.addMatching(p.ID, opts)
		if err != nil {
			fail(w, err)
			return
		}
		total.Sources += res.Sources
		total.Channels += res.Channels
		total.Created += res.Created
		total.Sorted += res.Sorted
	}
	writeJSON(w, http.StatusOK, total)
}
