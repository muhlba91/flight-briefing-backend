package weather_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// replacedUpstream answers the newest TAF and the one valid now and records the queries.
type replacedUpstream struct {
	mu      sync.Mutex
	valid   string
	queries []string
}

func (u *replacedUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.queries = append(u.queries, r.URL.RawQuery)
	body := "TAF LZA1 191215Z 1913/1922 31006KT CAVOK"
	if r.URL.Query().Get("time") == "valid" {
		body = u.valid
	}
	_, _ = w.Write([]byte(body))
}

func (u *replacedUpstream) requests() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.queries)
}

func replacedClient(u *replacedUpstream, clock *cacheClock) *weather.AWCClient {
	cfg := scheduleConfig()
	cfg.Now = clock.Now
	cfg.HTTPClient = newTestHTTPClient(u, 5*time.Second)
	return weather.NewAWCClient(cfg, nil)
}

func fetchReplaced(t *testing.T, client *weather.AWCClient, replacedAt time.Time) weather.FetchResult {
	t.Helper()
	results, errs := client.FetchBatch(context.Background(), []weather.FetchRequest{
		{StationICAO: "LZA1", Kind: weather.FetchKindTaf, ReplacedAt: replacedAt},
	})
	require.NoError(t, errs[0])
	return results[0]
}

func TestAWCClient_ReplacedTafRequest(t *testing.T) {
	t.Parallel()

	upstream := &replacedUpstream{valid: "TAF LZA1 190915Z 1910/1919 27006KT CAVOK"}
	client := replacedClient(upstream, newCacheClock(0))
	at := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)

	newest := fetchReplaced(t, client, time.Time{})
	valid := fetchReplaced(t, client, at)

	assert.Contains(t, newest.RawText, "1913/1922")
	assert.Contains(t, valid.RawText, "1910/1919", "the answers are cached apart")
	assert.Equal(t, []string{
		"format=raw&ids=LZA1",
		"date=2026-12-19T13%3A00%3A00Z&format=raw&ids=LZA1&time=valid",
	}, upstream.queries)
}

// the answers are fetched at 13:00, or later by the given time, and kept for 40 min at most.
func TestAWCClient_ReplacedTafCacheTime(t *testing.T) {
	t.Parallel()

	const long = "TAF LZA1 190915Z 1910/1919 27006KT CAVOK"
	at := func(hour, minute int) time.Time { return time.Date(2026, 12, 19, hour, minute, 0, 0, time.UTC) }
	for name, tc := range map[string]struct {
		body       string
		replacedAt time.Time
		later      time.Duration
		lifetime   time.Duration
	}{
		"until the new start":        {long, at(13, 20), 0, 20 * time.Minute},
		"until the fetch cache time": {long, at(15, 0), 0, weather.DefaultTafTTL},
		"one which has ended":        {"TAF LZA1 190415Z 1905/1913 27006KT CAVOK", at(15, 0), 0, time.Minute},
		"until 1 min after the old one ends": {
			"TAF LZA1 190415Z 1905/1914 27006KT CAVOK", at(15, 0), 30 * time.Minute, 31 * time.Minute,
		},
		"a valid one which ends soon": {
			"TAF LZA1 190415Z 1905/1914 27006KT CAVOK", at(15, 0), 0, weather.DefaultTafTTL,
		},
		"an empty answer":       {"", at(15, 0), 0, time.Minute},
		"one not valid yet":     {"TAF LZA1 191215Z 1914/1922 27006KT CAVOK", at(15, 0), 0, time.Minute},
		"one which cannot read": {"TAF LZA1 FOOBAR", at(15, 0), 0, time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			upstream := &replacedUpstream{valid: tc.body}
			clock := newCacheClock(0)
			client := replacedClient(upstream, clock)
			clock.Advance(tc.later)

			fetchReplaced(t, client, tc.replacedAt)
			clock.Advance(tc.lifetime - time.Second)
			fetchReplaced(t, client, tc.replacedAt)
			require.Equal(t, 1, upstream.requests(), "cached")

			clock.Advance(time.Second)
			fetchReplaced(t, client, tc.replacedAt)
			assert.Equal(t, 2, upstream.requests(), "expired")
		})
	}
}
