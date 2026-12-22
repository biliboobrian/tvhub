// tvhub manages live TV channels built from M3U playlists and relays them to
// any number of viewers through a shared buffer.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"tvhub/internal/api"
	"tvhub/internal/config"
	"tvhub/internal/journal"
	"tvhub/internal/stalker"
	"tvhub/internal/store"
	"tvhub/internal/stream"
)

func main() {
	cfg := config.Load()

	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		log.Fatalf("data dir: %v", err)
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "tvhub.db"))
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer st.Close()
	// From here on, what the server says is kept in the database as well.
	log.SetOutput(journal.LogWriter())
	journal.Start(st.AddJournal)
	defer journal.Flush()

	if _, err := exec.LookPath(cfg.FFmpegPath); err != nil {
		journal.Warnf("ffmpeg introuvable (%q) : aucun flux ne pourra être lu", cfg.FFmpegPath)
	}
	// Streams of Stalker portals are stored as pseudo URLs: the link to play
	// is asked to the portal each time one is opened.
	links := stalker.NewResolver(func(id int64) (string, string, error) {
		p, err := st.GetPlaylist(id)
		return p.URL, p.MAC, err
	})
	// Providers accept a set number of connections per account: a source
	// whose playlist has none left is skipped rather than opened.
	conns := stream.NewLimiter()
	open := stream.Limited(stream.WithResolver(stream.FFmpegOpener(cfg.FFmpegPath, cfg.UserAgent), links.Resolve), conns)
	mgr := stream.NewManager(open, stream.Options{
		BurstBytes:        cfg.BurstBytes,
		ClientBufferBytes: cfg.ClientBufferBytes,
		IdleTimeout:       cfg.IdleTimeout,
		StallTimeout:      cfg.StallTimeout,
		BufferTime:        cfg.BufferTime,
		SwitchAfter:       cfg.SwitchAfter,
		ReconnectTimeout:  cfg.ReconnectTimeout,
		// A source that gives nothing while another one of its channel
		// plays goes to the end of the list, and is removed when it has
		// failed too many times in a row.
		OnSource: func(src stream.Source, ok bool) {
			if src.ID == 0 { // a preview, not the source of a channel
				return
			}
			if ok {
				if err := st.SourceWorked(src.ID); err != nil {
					journal.Errorf("source %d: %v", src.ID, err)
				}
				return
			}
			was, removed, err := st.SourceFailed(src.ID)
			switch {
			case errors.Is(err, store.ErrNotFound): // removed meanwhile
			case err != nil:
				journal.Errorf("source %d: %v", src.ID, err)
			case removed:
				journal.Add(journal.Event{Level: journal.Warn, Kind: journal.Stream, Channel: channelName(st, was.ChannelID),
					Message: fmt.Sprintf("Source « %s » retirée de la chaîne : elle n’a pas répondu %d fois de suite", src.Label, was.Fails)})
			default:
				journal.Add(journal.Event{Level: journal.Warn, Kind: journal.Stream, Channel: channelName(st, was.ChannelID),
					Message: fmt.Sprintf("Source « %s » sans réponse (%d/%d) : placée en dernier dans la chaîne", src.Label, was.Fails, store.MaxSourceFails)})
			}
		},
		// The history of what was played, and how each source behaved.
		OnSession: func(se stream.Session) {
			id, ok := strings.CutPrefix(se.Key, "ch:")
			if !ok { // a preview
				return
			}
			channel, _ := strconv.ParseInt(id, 10, 64)
			if err := st.AddPlaySession(store.PlaySession{
				ChannelID: channel, Channel: se.Name, SourceID: se.Source.ID, Source: se.Source.Label,
				PlaylistID: se.Source.PlaylistID, StartedAt: se.Started.Unix(), Seconds: int(se.Duration.Round(time.Second) / time.Second),
				Bytes: se.Bytes, Outcome: se.Outcome, Error: se.Err,
			}); err != nil {
				journal.Errorf("history: %v", err)
			}
		},
	})
	srv := api.New(cfg, st, mgr, links, conns)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go srv.Background(ctx) // automatic playlist and programme guide refresh

	// No write timeout: streams are endless. Each write has its own deadline.
	httpSrv := &http.Server{Addr: cfg.Addr, Handler: srv.Handler(), ReadHeaderTimeout: 15 * time.Second}
	go func() {
		<-ctx.Done()
		journal.Infof("Arrêt du serveur")
		mgr.CloseAll()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		httpSrv.Shutdown(shutdownCtx)
	}()

	if cfg.AdminPassword == "" {
		journal.Warnf("L’interface de gestion n’est PAS protégée par un mot de passe (définir ADMIN_PASSWORD)")
	}
	journal.Infof("tvhub démarré sur %s (données : %s)", cfg.Addr, cfg.DataDir)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		journal.Errorf("serveur HTTP : %v", err)
		journal.Flush()
		os.Exit(1)
	}
}

// channelName is the name of a channel for the journal, or its number when
// it cannot be read.
func channelName(st *store.Store, id int64) string {
	if c, err := st.GetChannel(id); err == nil {
		return c.Name
	}
	return "chaîne " + strconv.FormatInt(id, 10)
}
