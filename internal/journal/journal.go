// Package journal records what happens while the server runs: who watches
// what, how the streams behave, and what goes wrong. Events are printed on
// the standard error at once and handed to a sink (the database) from a
// goroutine of their own, so that recording one never blocks a stream.
package journal

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Levels of an Event.
const (
	Info  = "info"
	Warn  = "warn"
	Error = "error"
)

// Kinds of an Event.
const (
	Access = "access" // a player connects to a channel, or leaves it
	Stream = "stream" // life of a stream: sources, changes, stability
	System = "system" // everything else: playlists, guides, tests, API
)

// Event is one line of the journal.
type Event struct {
	ID      int64  `json:"id"` // given by the sink
	At      int64  `json:"at"` // Unix milliseconds
	Level   string `json:"level"`
	Kind    string `json:"kind"`
	Channel string `json:"channel"` // name of the channel concerned, if any
	Message string `json:"message"`
	Detail  string `json:"detail"` // stack trace, or anything too long for a line
}

const (
	queueSize = 4096
	batchSize = 256
)

var (
	queue   = make(chan Event, queueSize)
	flushes = make(chan chan struct{})
	started atomic.Bool
	dropped atomic.Int64

	outMu sync.Mutex
	out   io.Writer = os.Stderr
)

// Start hands the events to sink, those recorded before the call included.
// It must be called once at most.
func Start(sink func([]Event) error) {
	if started.Swap(true) {
		panic("journal: started twice")
	}
	write := func(batch []Event) {
		if n := dropped.Swap(0); n > 0 {
			batch = append(batch, Event{At: time.Now().UnixMilli(), Level: Warn, Kind: System,
				Message: fmt.Sprintf("journal : %d événement(s) perdu(s), ils arrivaient trop vite", n)})
		}
		if len(batch) == 0 {
			return
		}
		if err := sink(batch); err != nil {
			print(Event{At: time.Now().UnixMilli(), Level: Error, Kind: System, Message: "journal : " + err.Error()})
		}
	}
	drain := func(batch []Event, max int) []Event {
		for len(batch) < max {
			select {
			case e := <-queue:
				batch = append(batch, e)
			default:
				return batch
			}
		}
		return batch
	}
	go func() {
		for {
			select {
			case e := <-queue:
				write(drain([]Event{e}, batchSize))
			case done := <-flushes:
				write(drain(nil, queueSize))
				close(done)
			}
		}
	}()
}

// Flush waits until the events recorded so far have reached the sink.
func Flush() {
	if !started.Load() {
		return
	}
	done := make(chan struct{})
	flushes <- done
	<-done
}

// Add records an event. It never blocks: when the sink cannot keep up, the
// event is only printed.
func Add(e Event) {
	if e.At == 0 {
		e.At = time.Now().UnixMilli()
	}
	if e.Level == "" {
		e.Level = Info
	}
	if e.Kind == "" {
		e.Kind = System
	}
	print(e)
	enqueue(e)
}

func enqueue(e Event) {
	select {
	case queue <- e:
	default:
		dropped.Add(1)
	}
}

func print(e Event) {
	var b strings.Builder
	b.WriteString(time.UnixMilli(e.At).Format("2006/01/02 15:04:05 "))
	if e.Level != Info {
		b.WriteString(strings.ToUpper(e.Level) + " ")
	}
	if e.Channel != "" {
		fmt.Fprintf(&b, "%q: ", e.Channel)
	}
	b.WriteString(e.Message)
	b.WriteByte('\n')
	if e.Detail != "" {
		b.WriteString(strings.TrimRight(e.Detail, "\n"))
		b.WriteByte('\n')
	}
	outMu.Lock()
	io.WriteString(out, b.String())
	outMu.Unlock()
}

// Infof, Warnf and Errorf record an event about the server itself.
func Infof(format string, args ...any) {
	Add(Event{Level: Info, Message: fmt.Sprintf(format, args...)})
}

func Warnf(format string, args ...any) {
	Add(Event{Level: Warn, Message: fmt.Sprintf(format, args...)})
}

// Errorf records an error, with the stack of the goroutine that reports it.
func Errorf(format string, args ...any) {
	Add(Event{Level: Error, Message: fmt.Sprintf(format, args...), Detail: Stack(1)})
}

// Stack describes the stack of the caller, skip frames above it left out.
func Stack(skip int) string {
	pcs := make([]uintptr, 32)
	n := runtime.Callers(skip+2, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	var b strings.Builder
	for {
		f, more := frames.Next()
		if f.Function != "" && f.Function != "runtime.goexit" {
			fmt.Fprintf(&b, "%s\n\t%s:%d\n", f.Function, f.File, f.Line)
		}
		if !more {
			break
		}
	}
	return b.String()
}

// Panicked records a panic that was recovered, with its stack. It must be
// called from the deferred function that recovered v.
func Panicked(where, channel string, v any) {
	Add(Event{Level: Error, Kind: System, Channel: channel,
		Message: fmt.Sprintf("panique dans %s : %v", where, v), Detail: string(debug.Stack())})
}

// Recover records the panic of the goroutine, if any, and lets it carry on
// with its other deferred calls instead of taking the server down. Use it
// as `defer journal.Recover(…)`.
func Recover(where, channel string) {
	if v := recover(); v != nil {
		Panicked(where, channel, v)
	}
}

// Handler answers 500 when next panics, and records the panic.
func Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler { // the usual way to drop a connection
				panic(v)
			}
			Panicked(r.Method+" "+r.URL.Path, "", v)
			// Has no effect if the answer was already on its way.
			http.Error(w, "erreur interne", http.StatusInternalServerError)
		}()
		next.ServeHTTP(w, r)
	})
}

// LogWriter is where the standard logger must write: its lines are printed
// as they are, and recorded as events about the server.
func LogWriter() io.Writer { return logWriter{} }

type logWriter struct{}

func (logWriter) Write(p []byte) (int, error) {
	outMu.Lock()
	out.Write(p)
	outMu.Unlock()

	line := string(bytes.TrimRight(p, "\r\n"))
	// The standard prefix: "2006/01/02 15:04:05 ".
	if len(line) > 20 && line[4] == '/' && line[7] == '/' && line[10] == ' ' && line[19] == ' ' {
		line = line[20:]
	}
	if line == "" {
		return len(p), nil
	}
	e := Event{At: time.Now().UnixMilli(), Level: Info, Kind: System}
	// What the HTTP server says by itself is never good news.
	switch {
	case strings.HasPrefix(line, "http: panic"), strings.HasPrefix(line, "panic"):
		e.Level = Error
	case strings.HasPrefix(line, "http: "), strings.HasPrefix(line, "WARNING"):
		e.Level = Warn
	}
	e.Message, e.Detail, _ = strings.Cut(line, "\n")
	enqueue(e)
	return len(p), nil
}
