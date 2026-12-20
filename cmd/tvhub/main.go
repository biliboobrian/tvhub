// tvhub manages live TV channels built from M3U playlists and relays them to
// any number of viewers through a shared buffer.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"tvhub/internal/api"
	"tvhub/internal/config"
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

	if _, err := exec.LookPath(cfg.FFmpegPath); err != nil {
		log.Printf("WARNING: ffmpeg not found (%q): streams will not play", cfg.FFmpegPath)
	}
	// Streams of Stalker portals are stored as pseudo URLs: the link to play
	// is asked to the portal each time one is opened.
	links := stalker.NewResolver(func(id int64) (string, string, error) {
		p, err := st.GetPlaylist(id)
		return p.URL, p.MAC, err
	})
	open := stream.WithResolver(stream.FFmpegOpener(cfg.FFmpegPath, cfg.UserAgent), links.Resolve)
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
					log.Printf("source %d: %v", src.ID, err)
				}
				return
			}
			was, removed, err := st.SourceFailed(src.ID)
			switch {
			case errors.Is(err, store.ErrNotFound): // removed meanwhile
			case err != nil:
				log.Printf("source %d: %v", src.ID, err)
			case removed:
				log.Printf("source %d (%s) removed from channel %d: it did not answer %d times in a row", src.ID, src.Label, was.ChannelID, was.Fails)
			default:
				log.Printf("source %d (%s) did not answer (%d/%d): moved to the end of channel %d", src.ID, src.Label, was.Fails, store.MaxSourceFails, was.ChannelID)
			}
		},
	})
	srv := api.New(cfg, st, mgr, links)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go srv.Background(ctx) // automatic playlist and programme guide refresh

	// No write timeout: streams are endless. Each write has its own deadline.
	httpSrv := &http.Server{Addr: cfg.Addr, Handler: srv.Handler(), ReadHeaderTimeout: 15 * time.Second}
	go func() {
		<-ctx.Done()
		log.Print("shutting down")
		mgr.CloseAll()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		httpSrv.Shutdown(shutdownCtx)
	}()

	if cfg.AdminPassword == "" {
		log.Print("management UI is NOT password protected (set ADMIN_PASSWORD)")
	}
	log.Printf("tvhub listening on %s (data: %s)", cfg.Addr, cfg.DataDir)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
