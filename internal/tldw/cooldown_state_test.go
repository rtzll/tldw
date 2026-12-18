package tldw

import (
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"
)

func TestSupersededProbeCannotClearCooldown(t *testing.T) {
	var c YouTubeCooldown
	c.finish(nil, fetchRateLimited, &YouTubeRateLimitError{RetryAfter: time.Second}, trace.SpanContext{})
	c.window.until = time.Now().Add(-time.Second)
	probe, err := c.admit(t.Context(), &youtubeReadBudget{}, nil)
	if err != nil || probe == nil || c.phase != probing {
		t.Fatalf("probe=%v phase=%v err=%v", probe, c.phase, err)
	}
	// A concurrent ordinary read discovers a newer limit while the probe runs.
	c.finish(nil, fetchRateLimited, &YouTubeRateLimitError{RetryAfter: time.Minute}, trace.SpanContext{})
	if c.phase != probing {
		t.Fatal("overlapping read released the in-flight probe")
	}
	c.finish(probe, fetchSucceeded, nil, trace.SpanContext{})
	if c.phase != cooling || time.Until(c.window.until) <= 0 {
		t.Fatal("superseded probe cleared cooldown")
	}
}

func TestSwitchingRateLimitClassRestartsBackoff(t *testing.T) {
	var c YouTubeCooldown
	for _, step := range []struct {
		signIn bool
		want   time.Duration
	}{
		{true, time.Minute},
		{true, 2 * time.Minute},
		{false, 10 * time.Second},
		{false, 20 * time.Second},
		{false, 40 * time.Second},
		{false, 80 * time.Second},
		{true, time.Minute},
	} {
		c.window.until = time.Now().Add(-time.Second)
		probe, err := c.admit(t.Context(), &youtubeReadBudget{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.finish(probe, fetchRateLimited, &YouTubeRateLimitError{SignInRequired: step.signIn}, trace.SpanContext{})
		if c.backoff != step.want {
			t.Fatalf("sign-in=%t backoff=%v, want %v", step.signIn, c.backoff, step.want)
		}
	}
}
