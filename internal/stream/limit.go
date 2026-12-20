package stream

import (
	"context"
	"errors"
	"io"
	"sync"
)

// ErrBusy: the provider of a source already has as many connections open as
// it accepts. The source itself is not at fault.
var ErrBusy = errors.New("limite de connexions du fournisseur atteinte")

// Limiter counts the connections open on each playlist (one playlist is one
// account at a provider), and refuses those past the limit of the playlist.
type Limiter struct {
	mu   sync.Mutex
	used map[int64]int
}

func NewLimiter() *Limiter { return &Limiter{used: map[int64]int{}} }

// Acquire takes a connection of the playlist, unless max (> 0) are taken
// already. Each success must be paired with a Release.
func (l *Limiter) Acquire(playlistID int64, max int) bool {
	if playlistID == 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if max > 0 && l.used[playlistID] >= max {
		return false
	}
	l.used[playlistID]++
	return true
}

func (l *Limiter) Release(playlistID int64) {
	if playlistID == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.used[playlistID]--; l.used[playlistID] <= 0 {
		delete(l.used, playlistID)
	}
}

// InUse is the number of connections open on the playlist.
func (l *Limiter) InUse(playlistID int64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.used[playlistID]
}

// Limited makes an opener that fails with ErrBusy, without connecting, when
// the playlist of the source has no connection left.
func Limited(open Opener, l *Limiter) Opener {
	return func(ctx context.Context, src Source) (io.ReadCloser, error) {
		if !l.Acquire(src.PlaylistID, src.MaxConns) {
			return nil, ErrBusy
		}
		rc, err := open(ctx, src)
		if err != nil {
			l.Release(src.PlaylistID)
			return nil, err
		}
		return &limited{ReadCloser: rc, release: func() { l.Release(src.PlaylistID) }}, nil
	}
}

type limited struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (r *limited) Close() error {
	err := r.ReadCloser.Close()
	r.once.Do(r.release)
	return err
}
