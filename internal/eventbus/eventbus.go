// Package eventbus provides in-process pub/sub, secret scrubbing,
// and a rotating log ring.
package eventbus

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Event is a log/runtime event.
type Event struct {
	Time      time.Time `json:"time"`
	Source    string    `json:"source"`
	Message   string    `json:"message"`
	Level     string    `json:"level"` // debug info warn error
	Direction string    `json:"direction,omitempty"`
	Extra     string    `json:"extra,omitempty"`
}

// Handler receives published events; must not block long.
type Handler func(Event)

// Bus is a synchronous, non-blocking pub/sub bus with a retained ring.
type Bus struct {
	mu        sync.RWMutex
	handlers  []Handler
	ring      []Event
	ringSize  int
	head      int
	dropped   int64
	logFile   io.Writer
	closeFile func()
}

// NewBus creates a bus with the spec's 256-entry ring.
func NewBus() *Bus {
	return &Bus{ringSize: 256}
}

// Subscribe adds a handler (order: publication order of subscription).
func (b *Bus) Subscribe(h Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers = append(b.handlers, h)
}

// Publish delivers an event to every subscriber and retains it in the ring.
// Delivery is synchronous but subscriber panics are contained.
func (b *Bus) Publish(e Event) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	b.mu.Lock()
	if len(b.ring) < b.ringSize {
		b.ring = append(b.ring, e)
	} else {
		b.ring[b.head] = e
		b.head = (b.head + 1) % b.ringSize
		b.dropped++
	}
	handlers := append([]Handler(nil), b.handlers...)
	lf := b.logFile
	b.mu.Unlock()
	for _, h := range handlers {
		func() {
			defer func() { _ = recover() }()
			h(e)
		}()
	}
	if lf != nil {
		fmt.Fprintf(lf, "%s [%s] %s: %s\n", e.Time.Format(time.RFC3339), e.Level, e.Source, e.Message)
	}
}

// PublishInfo is shorthand for an info event.
func (b *Bus) PublishInfo(source, msg string) {
	b.Publish(Event{Source: source, Message: msg, Level: "info"})
}

// PublishError is shorthand for an error event.
func (b *Bus) PublishError(source, msg string) {
	b.Publish(Event{Source: source, Message: msg, Level: "error"})
}

// LogRing returns the retained events in chronological order.
func (b *Bus) LogRing() []Event {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Event, 0, len(b.ring))
	if b.head == 0 || len(b.ring) < b.ringSize {
		out = append(out, b.ring...)
		return out
	}
	out = append(out, b.ring[b.head:]...)
	out = append(out, b.ring[:b.head]...)
	return out
}

// DroppedCount returns how many events were evicted from the ring.
func (b *Bus) DroppedCount() int64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.ring) < b.ringSize {
		return 0
	}
	return b.dropped
}

// SetLogFile enables appending to a rotating log file.
func (b *Bus) SetLogFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	b.mu.Lock()
	if b.closeFile != nil {
		b.closeFile()
	}
	b.logFile = f
	b.closeFile = func() { _ = f.Close() }
	b.mu.Unlock()
	return nil
}

// Close releases the log file.
func (b *Bus) Close() {
	b.mu.Lock()
	if b.closeFile != nil {
		b.closeFile()
		b.logFile = nil
		b.closeFile = nil
	}
	b.mu.Unlock()
}

var (
	reOpenAI   = regexp.MustCompile(`sk-[A-Za-z0-9_-]{8,}`)
	reGroq     = regexp.MustCompile(`gsk_[A-Za-z0-9_-]{12,}`)
	reGoogle   = regexp.MustCompile(`AIza[0-9A-Za-z_-]{20,}`)
	reBearer   = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._-]{4,}`)
	reXAPIKey  = regexp.MustCompile(`(?i)x-api-key:\s*\S+`)
	reGoogAPI  = regexp.MustCompile(`(?i)x-goog-api-key:\s*\S+`)
)

// ScrubSecrets redacts known API-key formats from text.
func ScrubSecrets(text string) string {
	out := reOpenAI.ReplaceAllString(text, "sk-***")
	out = reGroq.ReplaceAllString(out, "gsk_***")
	out = reGoogle.ReplaceAllString(out, "AIza***")
	out = reBearer.ReplaceAllString(out, "Bearer ***")
	out = reXAPIKey.ReplaceAllString(out, "x-api-key: ***")
	out = reGoogAPI.ReplaceAllString(out, "x-goog-api-key: ***")
	// collapse accidental double masks
	out = strings.ReplaceAll(out, "******", "***")
	return out
}
