package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

type logEntry struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
	Detail  string    `json:"detail"`
	level   slog.Level
}

// logBuffer keeps the newest messages in memory for Admin > Logs. A restart empties it.
type logBuffer struct {
	mu      sync.Mutex
	entries []logEntry
}

const logLimit = 500

func (b *logBuffer) add(e logEntry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.entries = append(b.entries, e)
	if len(b.entries) > logLimit {
		b.entries = append([]logEntry(nil), b.entries[len(b.entries)-logLimit:]...)
	}
}

// recent lists messages at or above level, newest first.
func (b *logBuffer) recent(level slog.Level) []logEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]logEntry, 0, len(b.entries))
	for i := len(b.entries) - 1; i >= 0; i-- {
		if b.entries[i].level >= level {
			out = append(out, b.entries[i])
		}
	}
	return out
}

// logHandler writes where next does and also fills the buffer.
type logHandler struct {
	slog.Handler
	buffer *logBuffer
	attrs  []slog.Attr
}

func (h *logHandler) Handle(ctx context.Context, r slog.Record) error {
	var detail []string
	add := func(attr slog.Attr) bool {
		detail = append(detail, fmt.Sprintf("%s: %s", attr.Key, attr.Value))
		return true
	}
	for _, attr := range h.attrs {
		add(attr)
	}
	r.Attrs(add)
	h.buffer.add(logEntry{Time: r.Time, Level: r.Level.String(), Message: r.Message, Detail: strings.Join(detail, "\n"), level: r.Level})
	return h.Handler.Handle(ctx, r)
}

func (h *logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &logHandler{h.Handler.WithAttrs(attrs), h.buffer, append(append([]slog.Attr(nil), h.attrs...), attrs...)}
}

func (a *app) listLogs(w http.ResponseWriter, r *http.Request, _ account) {
	level := slog.LevelDebug
	if value := r.URL.Query().Get("level"); value != "" {
		if err := level.UnmarshalText([]byte(value)); err != nil {
			problem(w, 400, "Unknown log level")
			return
		}
	}
	reply(w, 200, a.logs.recent(level))
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// logRequests notes every change and every refused request. Reading is left out, or the
// open pages would soon push everything else out of the list. It names no user or gift:
// administrators cannot open other people's lists.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		started, out := time.Now(), &statusWriter{ResponseWriter: w}
		next.ServeHTTP(out, r)
		status := max(out.status, http.StatusOK)
		if reading := r.Method == "GET" || r.Method == "HEAD"; reading && status < 400 {
			return
		}
		path := r.URL.Path
		if len(path) > 100 { // Strangers choose it, and the list is kept in memory.
			path = path[:100] + "…"
		}
		slog.Info(r.Method+" "+path, "status", status, "took", time.Since(started).Round(time.Millisecond), "address", clientAddress(r))
	})
}
