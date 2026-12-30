package weather

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
)

// AWCConfig configures the NOAA Aviation Weather Center Data API HTTP client.
//
// Source of the METAR and TAF reports: NOAA Aviation Weather Center, https://aviationweather.gov/. Terms:
// https://www.weather.gov/disclaimer and the API rules on https://aviationweather.gov/data/api/.
type AWCConfig struct {
	// BaseURL is the upstream API root URL, defaults to DefaultAWCBaseURL.
	BaseURL string
	// Timeout is the per-request HTTP timeout, defaults to DefaultAWCTimeout (10s).
	Timeout time.Duration
	// MetarCacheMargin is added to the time the next METAR is due; it has no default, and a negative value counts as 0.
	MetarCacheMargin time.Duration
	// MetarCacheMax is the longest a METAR is cached after its fetch, defaults to DefaultMetarCacheMax (20m).
	MetarCacheMax time.Duration
	// MetarDefaultInterval is the report interval of a station without a known one, defaults to
	// DefaultMetarInterval (30m).
	MetarDefaultInterval time.Duration
	// TafTTL is the longest a TAF is cached after its fetch, defaults to DefaultTafTTL (40m).
	TafTTL time.Duration
	// CacheRecheck is the shortest a fetched answer is cached, and the time a SPECI, an answer without a usable
	// current report, a TAF whose dates cannot be confirmed or an answer with a skipped or further report
	// (unreadable, from the future, without an issue time or with the same one) is cached, defaults to
	// DefaultCacheRecheck (1m).
	CacheRecheck time.Duration
	// RetryBackoff is the wait duration before retrying a retryable 5xx or network error, defaults to 250ms.
	RetryBackoff time.Duration
	// MaxConcurrency caps simultaneous outbound requests globally across the client, defaults to 8.
	MaxConcurrency int
	// RequestsPerMinute is the rate of outbound requests of the client, retries included, defaults to 60.
	RequestsPerMinute int
	// RequestBurst is the number of requests which may be sent at once, defaults to 40.
	RequestBurst int
	// UserAgent is the HTTP User-Agent header value, defaults to DefaultUserAgent.
	UserAgent string
	// HTTPClient optionally supplies a custom HTTP client; defaults to a client using Timeout.
	HTTPClient *http.Client
	// Now optionally supplies an injected UTC clock; defaults to time.Now.
	Now func() time.Time
	// Logger receives the pauses after a status 429; without one they are discarded.
	Logger *slog.Logger
}

// cacheEntry holds either the result of a fetch or its failure.
type cacheEntry struct {
	result    FetchResult
	failErr   error
	expiresAt time.Time
}

// AWCClient fetches single-station raw METAR and TAF reports from NOAA AWC with singleflight caching.
type AWCClient struct {
	cfg     AWCConfig
	client  *http.Client
	metrics *Metrics
	now     func() time.Time
	sem     chan struct{}
	limiter *rate.Limiter
	// tokenTurn lets one request at a time wait for the rate limit
	tokenTurn chan struct{}
	pause     *pause
	logger    *slog.Logger

	mu    sync.RWMutex
	cache map[string]cacheEntry
	sf    singleflight.Group
}

// NewAWCClient constructs a configured AWCClient with optional Prometheus metrics.
// cfg: Client timeout, cache times, concurrency, and base URL configuration.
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
		logger:  normalized.Logger,
		pause:   newPause(normalized.Now),
		limiter: rate.NewLimiter(rate.Limit(float64(normalized.RequestsPerMinute)/time.Minute.Seconds()),
			normalized.RequestBurst),
		tokenTurn: make(chan struct{}, 1),
		cache:     make(map[string]cacheEntry),
	}
}

// FetchMetar fetches raw METAR lines (hours=3) for a single station ICAO code, cached for the default report
// interval.
// ctx: Context for cancellation and deadline propagation.
// icao: Four-character uppercase station ICAO identifier.
func (c *AWCClient) FetchMetar(ctx context.Context, icao string) (FetchResult, error) {
	return c.fetch(ctx, FetchRequest{StationICAO: icao, Kind: FetchKindMetar})
}

// FetchTaf fetches the raw TAF for a single station ICAO code.
// ctx: Context for cancellation and deadline propagation.
// icao: Four-character uppercase station ICAO identifier.
func (c *AWCClient) FetchTaf(ctx context.Context, icao string) (FetchResult, error) {
	return c.fetch(ctx, FetchRequest{StationICAO: icao, Kind: FetchKindTaf})
}

// FetchBatch concurrently fetches multiple single-station requests bounded by the client's global semaphore.
// ctx: Context for cancellation and deadline propagation.
// reqs: Ordered list of single-station fetch requests.
func (c *AWCClient) FetchBatch(ctx context.Context, reqs []FetchRequest) ([]FetchResult, []error) {
	results := make([]FetchResult, len(reqs))
	errs := make([]error, len(reqs))

	g, gCtx := errgroup.WithContext(ctx)

	for i, req := range reqs {
		idx := i
		r := req
		g.Go(func() error {
			r.Kind = strings.ToLower(strings.TrimSpace(r.Kind))
			res, err := c.fetch(gCtx, r)
			results[idx] = res
			errs[idx] = err
			return nil
		})
	}
	_ = g.Wait()
	return results, errs
}

func (c *AWCClient) fetch(ctx context.Context, request FetchRequest) (FetchResult, error) {
	kind := request.Kind
	icao := strings.ToUpper(strings.TrimSpace(request.StationICAO))
	if !isICAO(icao) {
		return FetchResult{}, fmt.Errorf("%w: %q", ErrInvalidStation, request.StationICAO)
	}
	if kind != FetchKindMetar && kind != FetchKindTaf {
		return FetchResult{}, fmt.Errorf("%w: unsupported kind %q", ErrInvalidStation, kind)
	}

	key := "awc:" + kind + ":" + icao
	if !request.ReplacedAt.IsZero() {
		key = "awc:" + kind + "-valid:" + icao
	}
	now := c.now().UTC()

	if cached, ok, cachedErr := c.lookupCache(key, kind, now, true); ok {
		return cached, cachedErr
	}
	if err := ctx.Err(); err != nil {
		return FetchResult{}, err
	}

	ch := c.sf.DoChan(key, func() (any, error) {
		fetchNow := c.now().UTC()
		if cached, ok, cachedErr := c.lookupCache(key, kind, fetchNow, false); ok {
			return cached, cachedErr
		}
		// detached, so that the cancel of the first caller does not end the fetch which others share
		res, retryAfter, fetchErr := c.doFetchWithRetry(
			context.WithoutCancel(ctx),
			kind,
			icao,
			!request.ReplacedAt.IsZero(),
		)
		if fetchErr != nil {
			// a fetch which got no turn or met the pause says nothing about the station, so the next one asks again
			if !errors.Is(fetchErr, ErrRequestWait) && !errors.Is(fetchErr, ErrRequestsPaused) {
				c.storeFailureCooldown(key, c.now().UTC(), fetchErr, retryAfter)
			}
			return FetchResult{}, fetchErr
		}
		c.storeCache(key, res, request)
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

func (c *AWCClient) lookupCache(key, kind string, now time.Time, recordMetric bool) (FetchResult, bool, error) {
	c.mu.RLock()
	entry, exists := c.cache[key]
	c.mu.RUnlock()

	event := cacheEventMiss
	found := exists && now.Before(entry.expiresAt)
	switch {
	case found && entry.failErr != nil:
		event = cacheEventCooldown
	case found:
		event = cacheEventHit
	}
	if recordMetric {
		c.metrics.recordCacheEvent(kind, event)
	}
	if !found {
		return FetchResult{}, false, nil
	}
	if entry.failErr != nil {
		return FetchResult{}, true, entry.failErr
	}
	res := entry.result
	res.CacheHit = true
	return res, true, nil
}

func (c *AWCClient) storeCache(key string, res FetchResult, request FetchRequest) {
	expiresAt := c.cacheExpiry(res, request)
	c.mu.Lock()
	c.evictCacheLocked(res.FetchedAt, key)
	c.cache[key] = cacheEntry{result: res, expiresAt: expiresAt}
	c.mu.Unlock()
}

func (c *AWCClient) storeFailureCooldown(key string, now time.Time, fetchErr error, retryAfter time.Duration) {
	cooldown := defaultFailureCooldown
	switch {
	case retryAfter > 0:
		cooldown = min(retryAfter, maxRetryAfter)
	// the answer arrived, so it is cached like any other one which cannot be read
	case errors.Is(fetchErr, ErrInvalidWeatherText):
		cooldown = c.cfg.CacheRecheck
	}

	c.mu.Lock()
	c.evictCacheLocked(now, key)
	c.cache[key] = cacheEntry{failErr: fetchErr, expiresAt: now.Add(cooldown)}
	c.mu.Unlock()
}

func (c *AWCClient) evictCacheLocked(now time.Time, incomingKey string) {
	for k, e := range c.cache {
		if !now.Before(e.expiresAt) {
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
			if !found || e.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = e.expiresAt
				found = true
			}
		}
		if !found {
			break
		}
		delete(c.cache, oldestKey)
	}
}

// awaitRequest waits for the backoff of a retry, then for a concurrency slot, which the caller releases, and then
// for a request token of the rate limit. The token comes last, so that it stands for a request which is sent now.
// A pause ends each of these waits.
func (c *AWCClient) awaitRequest(ctx context.Context, backoff time.Duration) error {
	ctx, release := c.pause.bind(ctx)
	defer release()

	// without a slot, so that other stations are fetched in the meantime
	if backoff > 0 {
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
		}
	}
	err := c.acquireSem(ctx)
	acquired := err == nil
	if acquired {
		waitStart := time.Now()
		err = c.takeToken(ctx)
		c.metrics.recordRateLimitWait(time.Since(waitStart).Seconds())
	}
	// asked last, as a pause may have started during the waits
	if c.pause.active() || errors.Is(context.Cause(ctx), ErrRequestsPaused) {
		err = ErrRequestsPaused
	}
	if err != nil && acquired {
		c.releaseSem()
	}
	return err
}

// takeToken waits for a request token. Only one request at a time holds a reservation, as the limiter gives the
// token of a canceled one back only while no later reservation exists.
func (c *AWCClient) takeToken(ctx context.Context) error {
	select {
	case c.tokenTurn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.tokenTurn }()
	// the context of a pause which just started may not be canceled yet
	if c.pause.active() {
		return ErrRequestsPaused
	}
	// fails at once, without taking a token, when the token would come after the deadline
	return c.limiter.Wait(ctx)
}

func (c *AWCClient) acquireSem(ctx context.Context) error {
	// select would take a free slot half of the time
	if err := ctx.Err(); err != nil {
		return err
	}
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

func (c *AWCClient) doFetchWithRetry(
	ctx context.Context,
	kind, icao string,
	validNow bool,
) (FetchResult, time.Duration, error) {
	endpoint := c.buildEndpointURL(kind, icao, validNow)

	// limits all waits of this fetch; each request has a timeout of its own, which they do not shorten
	waitCtx, cancelWait := context.WithTimeout(ctx, MaxRequestWait)
	defer cancelWait()

	var (
		lastErr        error
		lastRetryAfter time.Duration
	)
	for attempt := range DefaultMaxRetryAttempts {
		var backoff time.Duration
		if attempt > 0 {
			backoff = c.cfg.RetryBackoff
		}
		if err := c.awaitRequest(waitCtx, backoff); err != nil {
			// the failure of a first request stands, so that it is remembered
			if lastErr != nil {
				break
			}
			if errors.Is(err, ErrRequestsPaused) {
				return FetchResult{}, 0, fmt.Errorf("%w for %s %s", err, kind, icao)
			}
			return FetchResult{}, 0, fmt.Errorf("%w for %s %s: %w", ErrRequestWait, kind, icao, err)
		}

		start := c.now().UTC()
		res, retryable, retryAfter, reqErr := c.sendInSlot(ctx, kind, icao, endpoint)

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
		if !retryable {
			break
		}
	}
	return FetchResult{}, lastRetryAfter, lastErr
}

// sendInSlot sends one request with its own timeout and releases the slot which awaitRequest took.
func (c *AWCClient) sendInSlot(
	ctx context.Context,
	kind string,
	icao string,
	endpoint string,
) (FetchResult, bool, time.Duration, error) {
	defer c.releaseSem()
	requestCtx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	return c.doSingleRequest(requestCtx, kind, icao, endpoint)
}

// isRetryable is false for a timeout, as the retry would likely run into it again.
func isRetryable(ctx context.Context, err error) bool {
	return ctx.Err() == nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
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
		return FetchResult{}, isRetryable(ctx, err), 0, fmt.Errorf("%w: failed to fetch %s for %s: %w",
			ErrUpstreamUnreachable, kind, icao, err)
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
	// before the slot is released, so that the next request sees the pause
	if resp.StatusCode == http.StatusTooManyRequests {
		c.pauseRequests(ctx, retryAfter)
		return FetchResult{}, false, 0, fmt.Errorf("%w: %w: status %d for %s %s",
			ErrRequestsPaused, ErrUpstreamStatus, resp.StatusCode, kind, icao)
	}
	if resp.StatusCode >= httpServerErrMin {
		return FetchResult{}, retryAfter == 0, retryAfter, fmt.Errorf("%w: status %d for %s %s",
			ErrUpstreamServer, resp.StatusCode, kind, icao)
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
		retryable := isRetryable(ctx, err)
		return FetchResult{}, retryable, 0, fmt.Errorf("%w: failed to read %s response for %s: %w",
			ErrUpstreamUnreachable, kind, icao, err)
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
	return filterTafReportsForStation(icao, text)
}

func filterMetarLinesForStation(icao, text string) (string, error) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	matched := make([]string, 0, len(lines))
	found := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		// a line without a readable station stays, so that it is listed as unreadable
		if got := headerStation(trimmed); got == icao || got == "" {
			matched = append(matched, trimmed)
			found = found || got == icao
		}
	}
	// an answer without any line of the station, such as a web page, is never stored as weather
	if !found {
		return "", fmt.Errorf("%w: metar payload contains no report for %q", ErrStationMismatch, icao)
	}
	return strings.Join(matched, "\n"), nil
}

// filterTafReportsForStation is filterMetarLinesForStation for reports which may span several lines.
func filterTafReportsForStation(icao, text string) (string, error) {
	var matched []string
	found, dropped := false, false
	for _, report := range splitTafReports(text) {
		got := headerStation(report)
		if got != icao && got != "" {
			dropped = true
			continue
		}
		// the end of the report before may have been told only by the dropped one
		if last := len(matched) - 1; dropped && last >= 0 && !strings.HasSuffix(matched[last], "=") {
			matched[last] += "="
		}
		dropped = false
		matched = append(matched, report)
		found = found || got == icao
	}
	if !found {
		return "", fmt.Errorf("%w: taf payload contains no report for %q", ErrStationMismatch, icao)
	}
	return strings.Join(matched, "\n"), nil
}

// headerStation returns the station of a report, or "" when the line has no header which can be read. A group such
// as TSRA has the shape of a station, so the report kind has to precede it, or an issue time, NIL or CNL has to
// follow. A validity is not enough: it also follows a mistyped TEMPO or BECMG.
func headerStation(line string) string {
	tokens := strings.Fields(cleanRawReport(line))
	idx := 0
	for idx < len(tokens) && isReportKind(tokens[idx]) {
		idx++
	}
	named := idx > 0
	for idx < len(tokens) && isHeaderModifier(tokens[idx]) {
		idx++
	}
	if idx >= len(tokens) || !isICAO(tokens[idx]) {
		return ""
	}
	if named || (idx+1 < len(tokens) && followsStation(tokens[idx+1])) {
		return tokens[idx]
	}
	return ""
}

func followsStation(token string) bool {
	return isTimestampZ(token) || token == tokNil || token == tokCnl
}

func parseRetryAfter(resp *http.Response, now time.Time) time.Duration {
	if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusServiceUnavailable {
		return 0
	}
	raw := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	// a number out of range comes back as the nearest one in range
	if secs, err := strconv.Atoi(raw); err == nil || errors.Is(err, strconv.ErrRange) {
		if secs <= 0 {
			return 0
		}
		// capped, as a huge number would overflow the duration
		return time.Duration(min(secs, int(maxRetryAfter/time.Second))) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

// buildEndpointURL asks for the newest reports, or with validNow for the TAF which holds now, as the service
// returns the newest one also when it starts later.
func (c *AWCClient) buildEndpointURL(kind, icao string, validNow bool) string {
	base := strings.TrimRight(c.cfg.BaseURL, "/")
	q := url.Values{}
	q.Set("ids", icao)
	if kind == FetchKindMetar {
		q.Set("hours", "3")
	}
	if validNow {
		q.Set("date", c.now().UTC().Format(time.RFC3339))
		q.Set("time", "valid")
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
	out.MetarCacheMargin = max(out.MetarCacheMargin, 0)
	if out.MetarCacheMax <= 0 {
		out.MetarCacheMax = DefaultMetarCacheMax
	}
	if out.MetarDefaultInterval <= 0 {
		out.MetarDefaultInterval = DefaultMetarInterval
	}
	if out.TafTTL <= 0 {
		out.TafTTL = DefaultTafTTL
	}
	if out.CacheRecheck <= 0 {
		out.CacheRecheck = DefaultCacheRecheck
	}
	if out.RetryBackoff <= 0 {
		out.RetryBackoff = DefaultRetryBackoff
	}
	if out.MaxConcurrency <= 0 {
		out.MaxConcurrency = DefaultMaxConcurrency
	}
	if out.RequestsPerMinute <= 0 {
		out.RequestsPerMinute = DefaultRequestsPerMinute
	}
	if out.RequestBurst <= 0 {
		out.RequestBurst = DefaultRequestBurst
	}
	if strings.TrimSpace(out.UserAgent) == "" {
		out.UserAgent = DefaultUserAgent
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.Logger == nil {
		out.Logger = slog.New(slog.DiscardHandler)
	}
	return out
}

func rejectRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}
