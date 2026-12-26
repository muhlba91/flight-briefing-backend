package weather

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

// pause holds back all requests to NOAA AWC after a status 429.
type pause struct {
	// now is used without UTC(), which strips the monotonic reading; that reading keeps a changed system clock from
	// making the pause longer
	now func() time.Time

	mu    sync.Mutex
	until time.Time
	// reportedUntil is the end which was logged last, so that several short extensions add up
	reportedUntil time.Time
	// started is closed when a pause starts, which wakes the waiting requests
	started chan struct{}
}

func newPause(now func() time.Time) *pause {
	return &pause{now: now, started: make(chan struct{})}
}

// extend moves the end of the pause to length from now, unless it is that late already. It returns whether to report
// this, and whether a pause was running.
func (p *pause) extend(length time.Duration) (bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	end := now.Add(length)
	running := now.Before(p.until)
	if !end.After(p.until) {
		return false, running
	}
	p.until = end
	if !running {
		close(p.started)
		p.started = make(chan struct{})
	}
	if running && end.Sub(p.reportedUntil) < minReportedExtension {
		return false, running
	}
	p.reportedUntil = end
	return true, running
}

func (p *pause) active() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.now().Before(p.until)
}

// bind returns a context which also ends, with the cause ErrRequestsPaused, when a pause is running or starts.
func (p *pause) bind(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	release := func() { cancel(nil) }

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.now().Before(p.until) {
		cancel(ErrRequestsPaused)
		return ctx, release
	}
	started := p.started
	go func() {
		select {
		case <-started:
			cancel(ErrRequestsPaused)
		case <-ctx.Done():
		}
	}()
	return ctx, release
}

// pauseRequests starts or extends the pause after a status 429. retryAfter is 0 without a usable header.
func (c *AWCClient) pauseRequests(ctx context.Context, retryAfter time.Duration) {
	length := defaultPause
	if retryAfter > 0 {
		length = min(retryAfter, maxRetryAfter)
	}
	report, running := c.pause.extend(length)
	if !report {
		return
	}
	c.metrics.recordPause()
	message := "weather requests paused"
	if running {
		message = "pause of weather requests extended"
	}
	c.logger.WarnContext(ctx, message, slog.Duration(logging.KeyPause, length))
}
