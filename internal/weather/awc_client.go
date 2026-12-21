package weather

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

// AWCConfig configures the NOAA Aviation Weather Center Data API HTTP client.
type AWCConfig struct {
	// BaseURL is the upstream API root URL, defaults to DefaultAWCBaseURL.
	BaseURL string
	// Timeout is the per-request HTTP timeout, defaults to DefaultAWCTimeout (10s).
	Timeout time.Duration
	// MetarTTL is the in-memory cache TTL for METAR fetches, defaults to DefaultMetarTTL (5m).
	MetarTTL time.Duration
	// TafTTL is the in-memory cache TTL for TAF fetches, defaults to DefaultTafTTL (10m).
	TafTTL time.Duration
	// RefreshCooldown is the minimum interval between cache-bypass fetches, defaults to DefaultRefreshCooldown (15s).
	RefreshCooldown time.Duration
	// RetryBackoff is the wait duration before retrying a retryable 5xx or network error, defaults to 250ms.
	RetryBackoff time.Duration
	// MaxConcurrency caps simultaneous outbound requests globally across the client, defaults to 8.
	MaxConcurrency int
	// UserAgent is the HTTP User-Agent header value, defaults to DefaultUserAgent.
	UserAgent string
	// HTTPClient optionally supplies a custom HTTP client; defaults to a client using Timeout.
	HTTPClient *http.Client
	// Now optionally supplies an injected UTC clock; defaults to time.Now.
	Now func() time.Time
}

type cacheEntry struct {
	hasResult bool
	result    FetchResult
	expiresAt time.Time
	failErr   error
	failUntil time.Time
}

// AWCClient fetches single-station raw METAR and TAF reports from NOAA AWC with singleflight TTL caching.
type AWCClient struct {
	cfg     AWCConfig
	client  *http.Client
	metrics *Metrics
	now     func() time.Time
	sem     chan struct{}

	mu    sync.RWMutex
	cache map[string]cacheEntry
	sf    singleflight.Group
}

// NewAWCClient constructs a configured AWCClient with optional Prometheus metrics.
// cfg: Client timeout, cache TTL, cooldown, concurrency, and base URL configuration.
// metrics: Optional Prometheus metrics collector; may be nil.
func NewAWCClient(cfg AWCConfig, metrics *Metrics) *AWCClient {
	normalized := normalizeAWCConfig(cfg)
	httpClient := normalized.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout:       normalized.Timeout,
			CheckRedirect: rejectRedirects,
		}
	} else {
		cp := *httpClient
		cp.CheckRedirect = rejectRedirects
		httpClient = &cp
	}
	return &AWCClient{
		cfg:     normalized,
		client:  httpClient,
		metrics: metrics,
		now:     normalized.Now,
		sem:     make(chan struct{}, normalized.MaxConcurrency),
		cache:   make(map[string]cacheEntry),
	}
}

// FetchMetar fetches raw METAR lines (hours=3) for a single station ICAO code.
// ctx: Context for cancellation and deadline propagation.
// icao: Four-character uppercase station ICAO identifier.
// bypassCache: When true, refreshes from upstream unless within RefreshCooldown.
func (c *AWCClient) FetchMetar(ctx context.Context, icao string, bypassCache bool) (FetchResult, error) {
	return c.fetch(ctx, FetchKindMetar, icao, bypassCache)
}

// FetchTaf fetches the raw TAF for a single station ICAO code.
// ctx: Context for cancellation and deadline propagation.
// icao: Four-character uppercase station ICAO identifier.
// bypassCache: When true, refreshes from upstream unless within RefreshCooldown.
func (c *AWCClient) FetchTaf(ctx context.Context, icao string, bypassCache bool) (FetchResult, error) {
	return c.fetch(ctx, FetchKindTaf, icao, bypassCache)
}

// FetchBatch concurrently fetches multiple single-station requests bounded by the client's global semaphore.
// ctx: Context for cancellation and deadline propagation.
// reqs: Ordered list of single-station fetch requests.
// bypassCache: When true, requests cache refresh subject to RefreshCooldown.
func (c *AWCClient) FetchBatch(
	ctx context.Context,
	reqs []FetchRequest,
	bypassCache bool,
) ([]FetchResult, []error) {
	results := make([]FetchResult, len(reqs))
	errs := make([]error, len(reqs))

	g, gCtx := errgroup.WithContext(ctx)

	for i, req := range reqs {
		idx := i
		r := req
		g.Go(func() error {
			res, err := c.fetch(gCtx, strings.ToLower(strings.TrimSpace(r.Kind)), r.StationICAO, bypassCache)
			results[idx] = res
			errs[idx] = err
			return nil
		})
	}
	_ = g.Wait()
	return results, errs
}

func (c *AWCClient) fetch(ctx context.Context, kind, rawICAO string, bypassCache bool) (FetchResult, error) {
	icao := strings.ToUpper(strings.TrimSpace(rawICAO))
	if !isICAO(icao) {
		return FetchResult{}, fmt.Errorf("%w: %q", ErrInvalidStation, rawICAO)
	}
	if kind != FetchKindMetar && kind != FetchKindTaf {
		return FetchResult{}, fmt.Errorf("%w: unsupported kind %q", ErrInvalidStation, kind)
	}

	key := "awc:" + kind + ":" + icao
	now := c.now().UTC()

	if cached, ok, cachedErr := c.lookupCache(key, kind, now, bypassCache, true); ok {
		return cached, cachedErr
	}
	if err := ctx.Err(); err != nil {
		return FetchResult{}, err
	}

	maxUpstreamTimeout := c.cfg.Timeout*DefaultMaxRetryAttempts + c.cfg.RetryBackoff
	ch := c.sf.DoChan(key, func() (any, error) {
		fetchNow := c.now().UTC()
		if cached, ok, cachedErr := c.lookupCache(key, kind, fetchNow, bypassCache, false); ok {
			return cached, cachedErr
		}
		detachedCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), maxUpstreamTimeout)
		defer cancel()

		res, retryAfter, fetchErr := c.doFetchWithRetry(detachedCtx, kind, icao)
		if fetchErr != nil {
			c.storeFailureCooldown(key, c.now().UTC(), fetchErr, retryAfter)
			return FetchResult{}, fetchErr
		}
		c.storeCache(key, kind, res)
		return res, nil
	})

	select {
	case <-ctx.Done():
		return FetchResult{}, ctx.Err()
	case sfRes := <-ch:
		if sfRes.Err != nil {
			return FetchResult{}, sfRes.Err
		}
		res, ok := sfRes.Val.(FetchResult)
		if !ok {
			return FetchResult{}, fmt.Errorf("%w: unexpected singleflight result type", ErrUpstreamStatus)
		}
		return res, nil
	}
}

func (c *AWCClient) lookupCache(
	key string,
	kind string,
	now time.Time,
	bypassCache bool,
	recordMetric bool,
) (FetchResult, bool, error) {
	c.mu.RLock()
	entry, exists := c.cache[key]
	c.mu.RUnlock()

	if !exists {
		if recordMetric {
			c.metrics.recordCacheEvent(kind, cacheEventMiss)
		}
		return FetchResult{}, false, nil
	}

	if bypassCache {
		return c.lookupBypassCache(entry, kind, now, recordMetric)
	}
	if entry.hasResult && now.Before(entry.expiresAt) {
		if recordMetric {
			c.metrics.recordCacheEvent(kind, cacheEventHit)
		}
		res := entry.result
		res.CacheHit = true
		return res, true, nil
	}
	if entry.failErr != nil && now.Before(entry.failUntil) {
		if recordMetric {
			c.metrics.recordCacheEvent(kind, cacheEventCooldown)
		}
		return FetchResult{}, true, entry.failErr
	}

	if recordMetric {
		c.metrics.recordCacheEvent(kind, cacheEventMiss)
	}
	return FetchResult{}, false, nil
}

func (c *AWCClient) lookupBypassCache(
	entry cacheEntry,
	kind string,
	now time.Time,
	recordMetric bool,
) (FetchResult, bool, error) {
	if entry.failErr != nil && now.Before(entry.failUntil) {
		if recordMetric {
			c.metrics.recordCacheEvent(kind, cacheEventCooldown)
		}
		return FetchResult{}, true, entry.failErr
	}
	if entry.hasResult && now.Sub(entry.result.FetchedAt) < c.cfg.RefreshCooldown {
		if recordMetric {
			c.metrics.recordCacheEvent(kind, cacheEventCooldown)
		}
		res := entry.result
		res.CacheHit = true
		return res, true, nil
	}
	if recordMetric {
		c.metrics.recordCacheEvent(kind, cacheEventBypass)
	}
	return FetchResult{}, false, nil
}

func (c *AWCClient) storeCache(key, kind string, res FetchResult) {
	ttl := c.cfg.MetarTTL
	if kind == FetchKindTaf {
		ttl = c.cfg.TafTTL
	}
	c.mu.Lock()
	c.evictCacheLocked(res.FetchedAt, key)
	c.cache[key] = cacheEntry{
		hasResult: true,
		result:    res,
		expiresAt: res.FetchedAt.Add(ttl),
	}
	c.mu.Unlock()
}

func (c *AWCClient) storeFailureCooldown(key string, now time.Time, fetchErr error, retryAfter time.Duration) {
	cooldown := defaultFailureCooldown
	if retryAfter > 0 {
		cooldown = retryAfter
		if cooldown > maxRetryAfter {
			cooldown = maxRetryAfter
		}
	} else if cooldown > c.cfg.RefreshCooldown {
		cooldown = c.cfg.RefreshCooldown
	}

	c.mu.Lock()
	c.evictCacheLocked(now, key)
	entry := c.cache[key]
	if entry.hasResult && !now.Before(entry.expiresAt) {
		entry.hasResult = false
		entry.result = FetchResult{}
		entry.expiresAt = time.Time{}
	}
	entry.failErr = fetchErr
	entry.failUntil = now.Add(cooldown)
	c.cache[key] = entry
	c.mu.Unlock()
}

func (c *AWCClient) evictCacheLocked(now time.Time, incomingKey string) {
	for k, e := range c.cache {
		if !now.Before(entryExpiry(e)) {
			delete(c.cache, k)
		}
	}
	if _, exists := c.cache[incomingKey]; exists {
		return
	}
	for len(c.cache) >= maxCacheEntries {
		var (
			oldestKey string
			oldestExp time.Time
			found     bool
		)
		for k, e := range c.cache {
			exp := entryExpiry(e)
			if !found || exp.Before(oldestExp) {
				oldestKey = k
				oldestExp = exp
				found = true
			}
		}
		if !found {
			break
		}
		delete(c.cache, oldestKey)
	}
}

func entryExpiry(e cacheEntry) time.Time {
	var exp time.Time
	if e.hasResult {
		exp = e.expiresAt
	}
	if e.failErr != nil && e.failUntil.After(exp) {
		exp = e.failUntil
	}
	return exp
}

func (c *AWCClient) acquireSem(ctx context.Context) error {
	waitStart := time.Now()
	select {
	case c.sem <- struct{}{}:
		c.metrics.recordSemaphoreWait(time.Since(waitStart).Seconds())
		return nil
	case <-ctx.Done():
		c.metrics.recordSemaphoreWait(time.Since(waitStart).Seconds())
		return ctx.Err()
	}
}

func (c *AWCClient) releaseSem() {
	<-c.sem
}

func (c *AWCClient) doFetchWithRetry(ctx context.Context, kind, icao string) (FetchResult, time.Duration, error) {
	endpoint := c.buildEndpointURL(kind, icao)

	var (
		lastErr        error
		lastRetryAfter time.Duration
	)
	for attempt := range DefaultMaxRetryAttempts {
		if err := c.acquireSem(ctx); err != nil {
			return FetchResult{}, lastRetryAfter, err
		}

		start := c.now().UTC()
		res, retryable, retryAfter, reqErr := c.doSingleRequest(ctx, kind, icao, endpoint)
		c.releaseSem()

		elapsed := c.now().UTC().Sub(start).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}

		if reqErr == nil {
			c.metrics.recordRequest(kind, string(res.Status), elapsed)
			return res, 0, nil
		}

		c.metrics.recordRequest(kind, "error", elapsed)
		lastErr = reqErr
		lastRetryAfter = retryAfter
		if !retryable || attempt == DefaultMaxRetryAttempts-1 || ctx.Err() != nil {
			break
		}
		if err := waitBackoff(ctx, c.cfg.RetryBackoff); err != nil {
			return FetchResult{}, lastRetryAfter, err
		}
	}
	return FetchResult{}, lastRetryAfter, lastErr
}

func waitBackoff(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *AWCClient) doSingleRequest(
	ctx context.Context,
	kind string,
	icao string,
	endpoint string,
) (FetchResult, bool, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return FetchResult{}, false, 0, fmt.Errorf("failed to create awc request: %w", err)
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)

	resp, err := c.client.Do(req)
	if err != nil {
		retryable := ctx.Err() == nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
		return FetchResult{}, retryable, 0, fmt.Errorf("failed to fetch %s for %s: %w", kind, icao, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	fetchedAt := c.now().UTC()
	if resp.StatusCode == http.StatusNoContent {
		return FetchResult{
			StationICAO: icao,
			Kind:        kind,
			Status:      FetchStatusEmpty,
			FetchedAt:   fetchedAt,
		}, false, 0, nil
	}

	retryAfter := parseRetryAfter(resp, fetchedAt)
	if resp.StatusCode >= httpServerErrMin {
		return FetchResult{}, retryAfter == 0, retryAfter, fmt.Errorf("%w: status %d for %s %s",
			ErrUpstreamStatus, resp.StatusCode, kind, icao)
	}
	if resp.StatusCode >= httpClientErrMin && resp.StatusCode <= httpClientErrMax {
		return FetchResult{}, false, retryAfter, fmt.Errorf("%w: status %d for %s %s",
			ErrUpstreamStatus, resp.StatusCode, kind, icao)
	}
	if resp.StatusCode != http.StatusOK {
		return FetchResult{}, false, 0, fmt.Errorf("%w: unexpected status %d for %s %s",
			ErrUpstreamStatus, resp.StatusCode, kind, icao)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxAWCResponseBytes+1))
	if err != nil {
		retryable := ctx.Err() == nil
		return FetchResult{}, retryable, 0, fmt.Errorf("failed to read %s response for %s: %w", kind, icao, err)
	}
	if len(raw) > MaxAWCResponseBytes {
		return FetchResult{}, false, 0, fmt.Errorf("%w: %s %s exceeded %d bytes",
			ErrResponseTooLarge, kind, icao, MaxAWCResponseBytes)
	}

	rawStr := string(raw)
	err = validateWeatherText(rawStr)
	if err != nil {
		return FetchResult{}, false, 0, err
	}

	text := strings.TrimSpace(rawStr)
	if text == "" {
		return FetchResult{
			StationICAO: icao,
			Kind:        kind,
			Status:      FetchStatusEmpty,
			FetchedAt:   fetchedAt,
		}, false, 0, nil
	}

	validatedText, err := validateReportStation(kind, icao, text)
	if err != nil {
		return FetchResult{}, false, 0, err
	}

	return FetchResult{
		StationICAO: icao,
		Kind:        kind,
		Status:      FetchStatusOK,
		RawText:     validatedText,
		FetchedAt:   fetchedAt,
	}, false, 0, nil
}

func validateReportStation(kind, icao, text string) (string, error) {
	if kind == FetchKindMetar {
		return filterMetarLinesForStation(icao, text)
	}
	return validateTafStation(icao, text)
}

func filterMetarLinesForStation(icao, text string) (string, error) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	matched := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if extractMetarHeaderICAO(trimmed) == icao {
			matched = append(matched, trimmed)
		}
	}
	if len(matched) == 0 {
		return "", fmt.Errorf("%w: metar payload contains no report for %s", ErrStationMismatch, icao)
	}
	return strings.Join(matched, "\n"), nil
}

func validateTafStation(icao, text string) (string, error) {
	rejoined := RejoinTafLines(text)
	lines := strings.Split(rejoined, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		got := extractTafHeaderICAO(trimmed)
		if got != icao {
			return "", fmt.Errorf("%w: taf header station %q does not match requested %s",
				ErrStationMismatch, got, icao)
		}
	}
	return text, nil
}

func extractMetarHeaderICAO(line string) string {
	tokens := strings.Fields(cleanRawReport(line))
	idx := 0
	if idx < len(tokens) && (tokens[idx] == ReportKindMetar || tokens[idx] == ReportKindSpeci) {
		idx++
	}
	for idx < len(tokens) && (tokens[idx] == modCor || tokens[idx] == modAmd) {
		idx++
	}
	if idx < len(tokens) && isICAO(tokens[idx]) {
		return tokens[idx]
	}
	return ""
}

func extractTafHeaderICAO(line string) string {
	tokens := strings.Fields(cleanRawReport(line))
	idx := 0
	if idx < len(tokens) && tokens[idx] == ReportKindTaf {
		idx++
	}
	for idx < len(tokens) && (tokens[idx] == modAmd || tokens[idx] == modCor) {
		idx++
	}
	if idx < len(tokens) && isICAO(tokens[idx]) {
		return tokens[idx]
	}
	return ""
}

func parseRetryAfter(resp *http.Response, now time.Time) time.Duration {
	if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusServiceUnavailable {
		return 0
	}
	raw := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func (c *AWCClient) buildEndpointURL(kind, icao string) string {
	base := strings.TrimRight(c.cfg.BaseURL, "/")
	q := url.Values{}
	q.Set("ids", icao)
	if kind == FetchKindMetar {
		q.Set("hours", "3")
	}
	q.Set("format", "raw")
	return fmt.Sprintf("%s/api/data/%s?%s", base, kind, q.Encode())
}

func normalizeAWCConfig(cfg AWCConfig) AWCConfig {
	out := cfg
	if strings.TrimSpace(out.BaseURL) == "" {
		out.BaseURL = DefaultAWCBaseURL
	}
	if out.Timeout <= 0 {
		out.Timeout = DefaultAWCTimeout
	}
	if out.MetarTTL <= 0 {
		out.MetarTTL = DefaultMetarTTL
	}
	if out.TafTTL <= 0 {
		out.TafTTL = DefaultTafTTL
	}
	if out.RefreshCooldown <= 0 {
		out.RefreshCooldown = DefaultRefreshCooldown
	}
	if out.RetryBackoff <= 0 {
		out.RetryBackoff = DefaultRetryBackoff
	}
	if out.MaxConcurrency <= 0 {
		out.MaxConcurrency = DefaultMaxConcurrency
	}
	if strings.TrimSpace(out.UserAgent) == "" {
		out.UserAgent = DefaultUserAgent
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	return out
}

func rejectRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}
