package weather_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// limit makes the first request of a station answer 429, and delays all requests of the station.
func (f *fakeAWC) limit(icao string, delay time.Duration, retryAfter string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[icao] = []int{http.StatusTooManyRequests}
	f.delays[icao] = delay
	f.retryAfter[icao] = retryAfter
}

func assertPaused(t *testing.T, err error) {
	t.Helper()
	assert.ErrorIs(t, err, weather.ErrRequestsPaused)
}

func TestAWCClient_PauseLength(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	// the clock of a bubble starts at 2000-01-01 00:00:00 UTC
	for name, tc := range map[string]struct {
		retryAfter string
		want       time.Duration
	}{
		"seconds":                     {"30", 30 * time.Second},
		"a date":                      {"Sat, 01 Jan 2000 00:00:20 GMT", 20 * time.Second},
		"at most 60 s":                {"120", time.Minute},
		"a huge number":               {"9223372036854775807", time.Minute},
		"one out of range":            {"99999999999999999999", time.Minute},
		"no header":                   {"", 5 * time.Second},
		"an unreadable one":           {"soon", 5 * time.Second},
		"zero":                        {"0", 5 * time.Second},
		"a negative number":           {"-3", 5 * time.Second},
		"a negative one out of range": {"-99999999999999999999", 5 * time.Second},
		"a date in the past":          {"Fri, 31 Dec 1999 23:59:00 GMT", 5 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				awc := newFakeAWC()
				awc.limit("LZA1", 0, tc.retryAfter)
				client := awc.client(weather.AWCConfig{}, nil)

				_, err := client.FetchMetar(ctx, "LZA1")
				assertPaused(t, err)
				require.ErrorIs(t, err, weather.ErrUpstreamStatus)

				time.Sleep(tc.want - time.Millisecond)
				for _, icao := range []string{"LZA1", "LZA2"} {
					_, err = client.FetchMetar(ctx, icao)
					assertPaused(t, err)
					_, err = client.FetchTaf(ctx, icao)
					assertPaused(t, err)
				}
				assert.Len(t, awc.allRequests(), 1)

				time.Sleep(time.Millisecond)
				// the station of the 429 is asked again at once, as its failure is not remembered
				for _, icao := range []string{"LZA1", "LZA2"} {
					_, err = client.FetchMetar(ctx, icao)
					require.NoError(t, err)
				}
				assert.Len(t, awc.allRequests(), 3)
			})
		})
	}
}

func TestAWCClient_PauseKeepsSentRequestsAndOnlyGetsLonger(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		awc := newFakeAWC()
		awc.limit("LZA1", time.Second, "10")
		awc.limit("LZA2", 2*time.Second, "30")
		awc.limit("LZA3", 3*time.Second, "1")
		awc.delays["LZA4"] = 4 * time.Second
		var logs bytes.Buffer
		reg := prometheus.NewRegistry()
		client := awc.client(weather.AWCConfig{Logger: logging.New(&logs)}, weather.NewMetrics(reg))

		first := fetchAsync(ctx, client, "LZA1")
		longer := fetchAsync(ctx, client, "LZA2")
		shorter := fetchAsync(ctx, client, "LZA3")
		sent := fetchAsync(ctx, client, "LZA4")

		assertPaused(t, <-first)
		assertPaused(t, <-longer)
		assertPaused(t, <-shorter)
		require.NoError(t, <-sent)
		// LZA2 moved the end to 32 s, LZA3 did not move it back
		time.Sleep(32*time.Second - time.Since(awc.start) - time.Millisecond)
		_, err := client.FetchMetar(ctx, "LZA5")
		assertPaused(t, err)
		time.Sleep(time.Millisecond)
		_, err = client.FetchMetar(ctx, "LZA5")
		require.NoError(t, err)

		assert.InDelta(t, 2, counterValue(t, reg, "weather_awc_pauses_total"), 0)
		lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
		require.Len(t, lines, 2)
		assert.Contains(t, lines[0], `"msg":"weather requests paused","pause":10000000000`)
		assert.Contains(t, lines[1], `"msg":"pause of weather requests extended","pause":30000000000`)
		// the three 429 and the two answered requests were sent, the refused one is in no request metric
		assert.InDelta(t, 3, requestCount(t, reg, "error"), 0)
		assert.InDelta(t, 2, requestCount(t, reg, "ok"), 0)
	})
}

func TestAWCClient_PauseReportsExtensionsByAtLeastOneSecond(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		between time.Duration
		want    int
	}{
		"requests sent together are one event": {10 * time.Millisecond, 1},
		// ends 0, 1.2, 2.4 and 3.6 s after the first end
		"short extensions add up": {600 * time.Millisecond, 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				awc := newFakeAWC()
				var logs bytes.Buffer
				reg := prometheus.NewRegistry()
				client := awc.client(weather.AWCConfig{Logger: logging.New(&logs)}, weather.NewMetrics(reg))
				var fetches []<-chan error
				for i := range 8 {
					awc.limit(stationCode(i), time.Second+time.Duration(i)*tc.between, "10")
					fetches = append(fetches, fetchAsync(ctx, client, stationCode(i)))
				}
				for _, done := range fetches {
					assertPaused(t, <-done)
				}

				assert.InDelta(t, tc.want, counterValue(t, reg, "weather_awc_pauses_total"), 0)
				assert.Equal(t, tc.want, strings.Count(logs.String(), "\n"))
				// the last answer moved the end in any case
				time.Sleep(10*time.Second - time.Millisecond)
				_, err := client.FetchMetar(ctx, "LZA9")
				assertPaused(t, err)
				time.Sleep(time.Millisecond)
				_, err = client.FetchMetar(ctx, "LZA9")
				require.NoError(t, err)
			})
		})
	}
}

func TestAWCClient_PauseEndsTheWaitForASlot(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		awc := newFakeAWC()
		awc.limit("LZA1", time.Second, "10")
		client := awc.client(weather.AWCConfig{MaxConcurrency: 1}, nil)

		first := fetchAsync(ctx, client, "LZA1")
		waiting := []<-chan error{fetchAsync(ctx, client, "LZA2"), fetchAsync(ctx, client, "LZA3")}

		assertPaused(t, <-first)
		for _, done := range waiting {
			assertPaused(t, <-done)
		}
		assert.Equal(t, time.Second, time.Since(awc.start))
		assert.Len(t, awc.allRequests(), 1)
		time.Sleep(10 * time.Second)
		// the only slot is free again
		_, err := client.FetchMetar(ctx, "LZA2")
		require.NoError(t, err)
		assert.Equal(t, 11*time.Second, time.Since(awc.start))
	})
}

func TestAWCClient_PauseEndsTheWaitForTheLimitWithoutLosingTokens(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		awc := newFakeAWC()
		awc.limit("LZA1", time.Second, "5")
		client := awc.client(weather.AWCConfig{RequestsPerMinute: 6, RequestBurst: 1}, nil)

		first := fetchAsync(ctx, client, "LZA1")
		var waiting []<-chan error
		for _, icao := range []string{"LZA2", "LZA3", "LZA4", "LZA5"} {
			waiting = append(waiting, fetchAsync(ctx, client, icao))
		}

		assertPaused(t, <-first)
		for _, done := range waiting {
			assertPaused(t, <-done)
		}
		assert.Equal(t, time.Second, time.Since(awc.start))
		time.Sleep(6 * time.Second)
		_, err := client.FetchMetar(ctx, "LZA6")
		require.NoError(t, err)
		_, err = client.FetchMetar(ctx, "LZA7")
		require.NoError(t, err)

		// the tokens of the 10th and the 20th second are still there
		assert.InDelta(t, 10*time.Second, awc.requests("LZA6")[0], float64(time.Millisecond))
		assert.InDelta(t, 20*time.Second, awc.requests("LZA7")[0], float64(time.Millisecond))
		assert.Len(t, awc.allRequests(), 3)
	})
}

func TestAWCClient_PauseAndRetry(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("a blocked retry keeps the failure of the first request and its cooldown", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.status["LZA1"] = []int{http.StatusInternalServerError}
			awc.limit("LZA2", 0, "1")
			client := awc.client(weather.AWCConfig{RetryBackoff: 30 * time.Second}, nil)

			first := fetchAsync(ctx, client, "LZA1")
			_, err := client.FetchMetar(ctx, "LZA2")
			assertPaused(t, err)

			err = <-first
			require.ErrorIs(t, err, weather.ErrUpstreamStatus)
			require.NotErrorIs(t, err, weather.ErrRequestsPaused)
			assert.Zero(t, time.Since(awc.start), "the backoff ends with the pause")
			time.Sleep(2 * time.Second)
			_, err = client.FetchMetar(ctx, "LZA1")
			require.ErrorIs(t, err, weather.ErrUpstreamStatus)
			require.NotErrorIs(t, err, weather.ErrRequestsPaused)
			assert.Len(t, awc.requests("LZA1"), 1)
		})
	})

	t.Run("a retry after the end of a pause is sent", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.status["LZA1"] = []int{http.StatusInternalServerError}
			awc.delays["LZA1"] = 8 * time.Second
			awc.limit("LZA2", 0, "5")
			client := awc.client(weather.AWCConfig{}, nil)

			first := fetchAsync(ctx, client, "LZA1")
			_, err := client.FetchMetar(ctx, "LZA2")
			assertPaused(t, err)

			require.NoError(t, <-first)
			assert.Len(t, awc.requests("LZA1"), 2)
		})
	})
}

func TestAWCClient_PauseScope(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("a cached report is used", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.limit("LZA2", 0, "60")
			client := awc.client(weather.AWCConfig{}, nil)
			_, err := client.FetchMetar(ctx, "LZA1")
			require.NoError(t, err)
			_, err = client.FetchMetar(ctx, "LZA2")
			assertPaused(t, err)

			res, err := client.FetchMetar(ctx, "LZA1")

			require.NoError(t, err)
			assert.True(t, res.CacheHit)
		})
	})

	t.Run("callers of a shared fetch get the same error, a canceled one its own", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.limit("LZA1", time.Second, "10")
			client := awc.client(weather.AWCConfig{}, nil)
			first := fetchAsync(ctx, client, "LZA1")
			joined := fetchAsync(ctx, client, "LZA1")
			canceledCtx, cancel := context.WithCancel(ctx)
			canceled := fetchAsync(canceledCtx, client, "LZA1")
			cancel()

			require.ErrorIs(t, <-canceled, context.Canceled)
			err := <-first
			assertPaused(t, err)
			assert.Equal(t, err, <-joined)
			assert.Len(t, awc.requests("LZA1"), 1)
		})
	})

	t.Run("a 503 with Retry-After pauses only its station", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.status["LZA1"] = []int{http.StatusServiceUnavailable}
			awc.retryAfter["LZA1"] = "30"
			reg := prometheus.NewRegistry()
			client := awc.client(weather.AWCConfig{}, weather.NewMetrics(reg))

			_, err := client.FetchMetar(ctx, "LZA1")
			require.ErrorIs(t, err, weather.ErrUpstreamStatus)
			require.NotErrorIs(t, err, weather.ErrRequestsPaused)
			_, err = client.FetchMetar(ctx, "LZA2")
			require.NoError(t, err)
			time.Sleep(29 * time.Second)
			_, err = client.FetchMetar(ctx, "LZA1")

			require.ErrorIs(t, err, weather.ErrUpstreamStatus)
			assert.Len(t, awc.requests("LZA1"), 1)
			assert.Zero(t, counterValue(t, reg, "weather_awc_pauses_total"))
		})
	})
}

func TestAWCClient_NoRequestAfterA429UnderLoad(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		awc := newFakeAWC()
		awc.delay = time.Second
		// answers between two waves of the other requests
		awc.limit(stationCode(20), 1500*time.Millisecond, "60")
		client := awc.client(weather.AWCConfig{RequestsPerMinute: 600, RequestBurst: 40}, nil)
		var (
			fetches sync.WaitGroup
			paused  atomic.Int32
		)
		for i := range 200 {
			fetches.Go(func() {
				if _, err := client.FetchMetar(ctx, stationCode(i)); errors.Is(err, weather.ErrRequestsPaused) {
					paused.Add(1)
				}
			})
		}
		fetches.Wait()

		sent := awc.allRequests()
		limited := awc.requests(stationCode(20))
		require.Len(t, limited, 1, "the station of the 429 was sent before the pause")
		takenIn := limited[0] + 1500*time.Millisecond
		for _, at := range sent {
			assert.Less(t, at, takenIn)
		}
		assert.Equal(t, 200-len(sent)+1, int(paused.Load()))
	})
}

func TestAWCClient_PauseEndKeepsTheMonotonicClock(t *testing.T) {
	t.Parallel()

	client := weather.NewAWCClient(weather.AWCConfig{
		HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests, Header: http.Header{}, Body: http.NoBody, Request: req,
			}, nil
		})},
	}, nil)

	_, err := client.FetchMetar(context.Background(), "LZA1")

	assertPaused(t, err)
	end := weather.PauseEndForTest(client)
	// Round(0) strips the monotonic reading, so the two differ only while there is one
	assert.NotEqual(t, end.Round(0), end)
}

func counterValue(t *testing.T, reg *prometheus.Registry, name string) float64 {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() == name {
			return family.GetMetric()[0].GetCounter().GetValue()
		}
	}
	t.Fatalf("metric %s not found", name)
	return 0
}

func requestCount(t *testing.T, reg *prometheus.Registry, outcome string) float64 {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	total := 0.0
	for _, family := range families {
		if family.GetName() != "weather_awc_requests_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "outcome" && label.GetValue() == outcome {
					total += metric.GetCounter().GetValue()
				}
			}
		}
	}
	return total
}
