package eventbus

import (
	"strings"
	"testing"
)

func TestScrubSecrets(t *testing.T) {
	cases := []struct{ in, mustNotContain string }{
		{"key sk-abcdef1234567890", "sk-abcdef1234567890"},
		{"groq gsk_abcdefghijklmnop", "gsk_abcdefghijklmnop"},
		{"google AIzaSyABCDEFGHIJKLMNOPQRSTUVWXYZ", "AIzaSyABCDEFGHIJKLMNOPQRSTUVWXYZ"},
		{"Authorization: Bearer abc.def-ghi", "abc.def-ghi"},
		{"x-api-key: supersecretvalue", "supersecretvalue"},
		{"x-goog-api-key: anothersecret", "anothersecret"},
	}
	for _, c := range cases {
		out := ScrubSecrets(c.in)
		if strings.Contains(out, c.mustNotContain) {
			t.Errorf("scrub left %q in %q", c.mustNotContain, out)
		}
	}
}

func TestRingAndDropped(t *testing.T) {
	b := NewBus()
	for i := 0; i < 300; i++ {
		b.Publish(Event{Source: "t", Message: "m", Level: "info"})
	}
	ring := b.LogRing()
	if len(ring) != 256 {
		t.Fatalf("ring len = %d", len(ring))
	}
	if b.DroppedCount() != 44 {
		t.Errorf("dropped = %d, want 44", b.DroppedCount())
	}
}

func TestSubscriberPanicIsolated(t *testing.T) {
	b := NewBus()
	got := 0
	b.Subscribe(func(Event) { panic("boom") })
	b.Subscribe(func(Event) { got++ })
	b.Publish(Event{})
	if got != 1 {
		t.Errorf("second subscriber did not run")
	}
}
