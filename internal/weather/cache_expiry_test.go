package weather_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// cacheCase is an upstream answer fetched at 13:00 UTC, moved by fetched, and the time it is expected to be cached.
type cacheCase struct {
	name     string
	status   int
	body     string
	fetched  time.Duration
	interval time.Duration
	lifetime time.Duration
}

type cacheClock struct {
	now atomic.Pointer[time.Time]
}

func newCacheClock(offset time.Duration) *cacheClock {
	c := &cacheClock{}
	start := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC).Add(offset)
	c.now.Store(&start)
	return c
}

func (c *cacheClock) Now() time.Time {
	return *c.now.Load()
}

func (c *cacheClock) Advance(d time.Duration) {
	next := c.Now().Add(d)
	c.now.Store(&next)
}

func scheduleConfig() weather.AWCConfig {
	return weather.AWCConfig{
		BaseURL:          "https://awc.example.test",
		MetarCacheMargin: time.Minute,
		RetryBackoff:     time.Millisecond,
	}
}

func assertCachedFor(t *testing.T, cfg weather.AWCConfig, kind string, tc cacheCase) {
	t.Helper()

	var hits atomic.Int32
	clock := newCacheClock(tc.fetched)
	cfg.Now = clock.Now
	cfg.HTTPClient = newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if tc.status != 0 {
			w.WriteHeader(tc.status)
			return
		}
		_, _ = w.Write([]byte(tc.body))
	}), 5*time.Second)
	client := weather.NewAWCClient(cfg, nil)

	fetch := func() weather.FetchResult {
		results, errs := client.FetchBatch(context.Background(), []weather.FetchRequest{
			{StationICAO: "LZA1", Kind: kind, MetarInterval: tc.interval},
		})
		require.NoError(t, errs[0])
		return results[0]
	}

	first := fetch()
	clock.Advance(tc.lifetime - time.Second)
	cached := fetch()
	assert.True(t, cached.CacheHit, "cached just before %s", tc.lifetime)
	assert.Equal(t, first.RawText, cached.RawText)
	assert.Equal(t, first.FetchedAt, cached.FetchedAt)
	assert.Equal(t, int32(1), hits.Load())

	clock.Advance(time.Second)
	assert.False(t, fetch().CacheHit, "fetched again at %s", tc.lifetime)
	assert.Equal(t, int32(2), hits.Load())
}

func metarLine(issued string) string {
	return "METAR LZA1 " + issued + " 31006KT CAVOK 05/01 Q1020\n"
}

func TestAWCClient_MetarCacheFollowsSchedule(t *testing.T) {
	t.Parallel()

	const half, hour = 30 * time.Minute, time.Hour
	tests := []cacheCase{
		{name: "half-hourly station", body: metarLine("191240Z"), interval: half, lifetime: 11 * time.Minute},
		{name: "missing interval", body: metarLine("191245Z"), lifetime: 16 * time.Minute},
		{name: "negative interval", body: metarLine("191245Z"), interval: -hour, lifetime: 16 * time.Minute},
		{name: "hourly station", body: metarLine("191205Z"), interval: hour, lifetime: 6 * time.Minute},
		{name: "capped by the maximum", body: metarLine("191250Z"), interval: hour, lifetime: 20 * time.Minute},
		{name: "late report", body: metarLine("191200Z"), interval: half, lifetime: time.Minute},
		{name: "next report due now", body: metarLine("191229Z"), interval: half, lifetime: time.Minute},
		{name: "issued within the lead", body: metarLine("191310Z"), interval: half, lifetime: 20 * time.Minute},
		{
			name: "older NIL behind a report", interval: half, lifetime: 11 * time.Minute,
			body: metarLine("191240Z") + "METAR LZA1 191210Z NIL\n",
		},
		{
			name: "unreadable line of another station", interval: half, lifetime: 11 * time.Minute,
			body: metarLine("191240Z") + "METAR LZB1 GARBAGE\n",
		},
		{
			name: "future line of another station", interval: half, lifetime: 11 * time.Minute,
			body: metarLine("191240Z") + "METAR LZB1 191311Z 31006KT CAVOK 05/01 Q1020\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertCachedFor(t, scheduleConfig(), weather.FetchKindMetar, tc)
		})
	}
}

func TestAWCClient_NegativeCacheMarginCountsAsZero(t *testing.T) {
	t.Parallel()

	cfg := scheduleConfig()
	cfg.MetarCacheMargin = -5 * time.Minute
	assertCachedFor(t, cfg, weather.FetchKindMetar, cacheCase{
		body: metarLine("191240Z"), interval: 30 * time.Minute, lifetime: 10 * time.Minute,
	})
}

func TestAWCClient_MetarWithoutUsableReportIsRechecked(t *testing.T) {
	t.Parallel()

	tests := []cacheCase{
		{name: "no content", status: http.StatusNoContent},
		{name: "empty body"},
		{name: "NIL", body: "METAR LZA1 191250Z NIL\n"},
		{name: "newer NIL", body: metarLine("191240Z") + "METAR LZA1 191250Z NIL\n"},
		{name: "CNL", body: "METAR LZA1 191250Z CNL\n"},
		{name: "unreadable", body: "METAR LZA1 GARBAGE\n"},
		{name: "future report", body: metarLine("191311Z")},
		{name: "future line beside a report", body: metarLine("191250Z") + metarLine("191311Z")},
		{name: "unreadable line beside a report", body: metarLine("191250Z") + "METAR LZA1 GARBAGE\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.lifetime = time.Minute
			assertCachedFor(t, scheduleConfig(), weather.FetchKindMetar, tc)
		})
	}
}

func TestAWCClient_SpecialReportIsRechecked(t *testing.T) {
	t.Parallel()

	const special = "SPECI LZA1 191245Z 31006KT CAVOK 05/01 Q1020\n"
	tests := []cacheCase{
		{
			name: "newest report", body: special + metarLine("191220Z"),
			interval: 30 * time.Minute, lifetime: time.Minute,
		},
		{
			name: "older than the routine report", body: metarLine("191250Z") + special,
			interval: 30 * time.Minute, lifetime: 20 * time.Minute,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertCachedFor(t, scheduleConfig(), weather.FetchKindMetar, tc)
		})
	}
}

func TestAWCClient_TafCacheFollowsValidity(t *testing.T) {
	t.Parallel()

	const current = "TAF LZA1 191100Z 1912/2012 18008KT CAVOK\n"
	tests := []cacheCase{
		{name: "full time", body: current, lifetime: 40 * time.Minute},
		{name: "validity starts later", body: "TAF LZA1 191100Z 1915/2015 18008KT CAVOK\n", lifetime: 40 * time.Minute},
		{
			name:     "issued within the lead",
			body:     "TAF LZA1 191310Z 1914/2014 18008KT CAVOK\n",
			lifetime: 40 * time.Minute,
		},
		{
			name: "close to its end", fetched: -20 * time.Minute, lifetime: 21 * time.Minute,
			body: "TAF LZA1 190400Z 1904/1913 18008KT CAVOK\n",
		},
		{name: "ended", body: "TAF LZA1 190200Z 1903/1909 18008KT CAVOK\n", lifetime: time.Minute},
		{name: "no content", status: http.StatusNoContent, lifetime: time.Minute},
		{name: "NIL", body: "TAF LZA1 191100Z NIL\n", lifetime: time.Minute},
		{name: "NIL with a validity", body: "TAF LZA1 191100Z 1912/2012 NIL\n", lifetime: time.Minute},
		{name: "CNL", body: "TAF AMD LZA1 191100Z 1912/2012 CNL\n", lifetime: time.Minute},
		{name: "unreadable", body: "TAF LZA1 191100Z GARBAGE\n", lifetime: time.Minute},
		{name: "issued in the future", body: "TAF LZA1 191311Z 1914/2014 18008KT CAVOK\n", lifetime: time.Minute},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertCachedFor(t, scheduleConfig(), weather.FetchKindTaf, tc)
		})
	}
}

func TestAWCClient_CacheTimesAreConfigurable(t *testing.T) {
	t.Parallel()

	cfg := scheduleConfig()
	cfg.MetarCacheMargin = 0
	cfg.MetarCacheMax = 15 * time.Minute
	cfg.MetarDefaultInterval = time.Hour
	cfg.TafTTL = 5 * time.Minute
	cfg.CacheRecheck = 2 * time.Minute

	tests := []struct {
		cacheCase

		kind string
	}{
		{cacheCase{name: "no margin", body: metarLine("191210Z"), lifetime: 10 * time.Minute}, weather.FetchKindMetar},
		{cacheCase{name: "maximum", body: metarLine("191250Z"), lifetime: 15 * time.Minute}, weather.FetchKindMetar},
		{cacheCase{name: "recheck", body: metarLine("191200Z"), lifetime: 2 * time.Minute}, weather.FetchKindMetar},
		{cacheCase{
			name: "TAF time", body: "TAF LZA1 191100Z 1912/2012 18008KT CAVOK\n", lifetime: 5 * time.Minute,
		}, weather.FetchKindTaf},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertCachedFor(t, cfg, tc.kind, tc.cacheCase)
		})
	}
}

func TestAWCClient_FailedAnswerIsRemembered(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		status   int
		body     string
		want     error
		lifetime time.Duration
	}{
		"failed fetch":       {http.StatusBadRequest, "", weather.ErrUpstreamStatus, 5 * time.Second},
		"invalid characters": {http.StatusOK, "METAR LZA1\x00", weather.ErrInvalidWeatherText, time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var hits atomic.Int32
			clock := newCacheClock(0)
			cfg := scheduleConfig()
			cfg.Now = clock.Now
			cfg.HTTPClient = newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}), 5*time.Second)
			client := weather.NewAWCClient(cfg, nil)

			for _, step := range []struct {
				advance time.Duration
				hits    int32
			}{{0, 1}, {tc.lifetime - time.Second, 1}, {time.Second, 2}} {
				clock.Advance(step.advance)
				_, err := client.FetchMetar(context.Background(), "LZA1")
				require.ErrorIs(t, err, tc.want)
				assert.Equal(t, step.hits, hits.Load())
			}
		})
	}
}

func TestAWCClient_TafWithoutUsableForecastIsRechecked(t *testing.T) {
	t.Parallel()

	const good = "TAF LZA1 191100Z 1912/2012 31006KT CAVOK="
	ttl := weather.DefaultTafTTL
	for _, tc := range []cacheCase{
		{name: "usable", body: good, lifetime: ttl},
		{name: "two usable", body: "TAF LZA1 190500Z 1906/2006 31006KT CAVOK=\n" + good, lifetime: ttl},
		{name: "no issue time", body: "TAF LZA1 1912/2012 31006KT CAVOK", lifetime: time.Minute},
		{name: "validity long after the issue time", body: "TAF LZA1 191100Z 2112/2212 31006KT CAVOK", lifetime: time.Minute},
		{
			name: "validity long after now", body: "TAF LZA1 191305Z 2013/2113 31006KT CAVOK", fetched: -5 * time.Minute,
			lifetime: time.Minute,
		},
		{name: "unreadable report", body: good + "\nTAF LZA1 191200Z XXXX", lifetime: time.Minute},
		{name: "future report", body: good + "\nTAF LZA1 191400Z 1914/2014 31006KT CAVOK", lifetime: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertCachedFor(t, scheduleConfig(), weather.FetchKindTaf, tc)
		})
	}
}
