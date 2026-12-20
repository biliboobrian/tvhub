package api

import (
	"net/http"
	"time"

	"tvhub/internal/store"
)

var startedAt = time.Now()

// stats is what the statistics screen shows: what is stored, and what is
// being played right now.
type stats struct {
	store.Stats
	History       store.PlayHistory `json:"history"`
	BufferSeconds float64           `json:"buffer_seconds"`
	RetestHours   float64           `json:"retest_hours"`   // 0: sources are not tested again by themselves
	ActiveStreams int               `json:"active_streams"` // channels being played
	Viewers       int               `json:"viewers"`
	Switches      int               `json:"switches"`   // source changes of the streams being played
	StartedAt     int64             `json:"started_at"` // start of the server
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.Stats()
	if err != nil {
		fail(w, err)
		return
	}
	hist, err := s.store.PlayHistory()
	if err != nil {
		fail(w, err)
		return
	}
	out := stats{Stats: st, History: hist, StartedAt: startedAt.Unix(),
		BufferSeconds: s.cfg.BufferTime.Seconds(), RetestHours: s.cfg.SourceRetest.Hours()}
	for _, h := range s.mgr.Status() {
		out.ActiveStreams++
		out.Viewers += len(h.Clients)
		out.Switches += h.Switches
	}
	writeJSON(w, http.StatusOK, out)
}
