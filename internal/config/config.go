// Package config loads the runtime configuration from environment variables.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr    string // listen address, e.g. ":8080"
	DataDir string // where the SQLite database lives
	WebDir  string // built web UI (static files)
	BaseURL string // public URL used in the generated M3U; empty = derived from the request

	AdminUser     string
	AdminPassword string // empty = management UI is not protected
	StreamToken   string // empty = playlist and streams are public

	FFmpegPath string
	UserAgent  string // default User-Agent sent to upstream sources

	BurstBytes        int           // recent data replayed to a viewer when it joins
	ClientBufferBytes int           // how far a viewer may lag before being disconnected
	IdleTimeout       time.Duration // upstream kept alive this long after the last viewer left
	StallTimeout      time.Duration // a source that sends nothing for this long is abandoned
	BufferTime        time.Duration // delay kept between a source and the viewers, the failover margin
	SwitchAfter       time.Duration // silence after which a blocked source is replaced
	ReconnectTimeout  time.Duration // how long a stream that was playing keeps trying to come back

	LogoCatalog string // "off" disables the public catalogue of channel logos

	EPGImages  string        // "off" disables the search of missing programme images
	EPGRefresh time.Duration // how often programme guides are downloaded again
	EPGDays    time.Duration // how far ahead programmes are kept

	SourceRetest time.Duration // how often the sources of the channels are tested again; 0 = never

	SolverURL string // FlareSolverr base URL for Cloudflare-protected pages; empty = none
}

func Load() Config {
	return Config{
		Addr:              ":" + env("PORT", "8080"),
		DataDir:           env("DATA_DIR", "./data"),
		WebDir:            env("WEB_DIR", "./web/dist"),
		BaseURL:           strings.TrimRight(env("BASE_URL", ""), "/"),
		AdminUser:         env("ADMIN_USER", "admin"),
		AdminPassword:     env("ADMIN_PASSWORD", ""),
		StreamToken:       env("STREAM_TOKEN", ""),
		FFmpegPath:        env("FFMPEG_PATH", "ffmpeg"),
		UserAgent:         env("USER_AGENT", "VLC/3.0.20 LibVLC/3.0.20"),
		BurstBytes:        int(envFloat("BURST_MB", 2) * 1024 * 1024),
		ClientBufferBytes: int(envFloat("CLIENT_BUFFER_MB", 16) * 1024 * 1024),
		IdleTimeout:       time.Duration(envFloat("IDLE_TIMEOUT_SECONDS", 10) * float64(time.Second)),
		StallTimeout:      time.Duration(envFloat("STALL_TIMEOUT_SECONDS", 20) * float64(time.Second)),
		BufferTime:        time.Duration(envFloat("BUFFER_SECONDS", 5) * float64(time.Second)),
		SwitchAfter:       time.Duration(envFloat("SWITCH_AFTER_SECONDS", 1) * float64(time.Second)),
		ReconnectTimeout:  time.Duration(envFloat("RECONNECT_SECONDS", 120) * float64(time.Second)),
		LogoCatalog:       strings.ToLower(env("LOGO_CATALOG", "on")),
		EPGImages:         strings.ToLower(env("EPG_IMAGES", "on")),
		EPGRefresh:        time.Duration(max(envFloat("EPG_REFRESH_HOURS", 12), 1) * float64(time.Hour)),
		EPGDays:           time.Duration(max(envFloat("EPG_DAYS", 7), 1) * 24 * float64(time.Hour)),
		SourceRetest:      time.Duration(envFloat("SOURCE_RETEST_HOURS", 24) * float64(time.Hour)),
		SolverURL:         strings.TrimRight(env("FLARESOLVERR_URL", ""), "/"),
	}
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envFloat(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv(key)), 64); err == nil && v >= 0 {
		return v
	}
	return def
}
