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
