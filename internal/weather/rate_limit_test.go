package weather_test

import (
	"context"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// fakeAWC answers each METAR request after a delay and notes when it was sent. It runs inside a synctest bubble,
// whose clock only advances while every goroutine waits.
type fakeAWC struct {
	mu    sync.Mutex
	start time.Time
	delay time.Duration
	// status holds the status of the first requests of a station, which answer 200 afterwards
	status map[string][]int
	sent   map[string][]time.Duration
	// delays and retryAfter replace the delay and add the Retry-After header for a station
	delays     map[string]time.Duration
	retryAfter map[string]string
}

func newFakeAWC() *fakeAWC {
	return &fakeAWC{
		start: time.Now(), status: map[string][]int{}, sent: map[string][]time.Duration{},
		delays: map[string]time.Duration{}, retryAfter: map[string]string{},
	}
}

func (f *fakeAWC) RoundTrip(req *http.Request) (*http.Response, error) {
	icao := req.URL.Query().Get("ids")
	f.mu.Lock()
	f.sent[icao] = append(f.sent[icao], time.Since(f.start))
	status := http.StatusOK
	if queued := f.status[icao]; len(queued) > 0 {
		status, f.status[icao] = queued[0], queued[1:]
	}
	delay := f.delay
	if own, ok := f.delays[icao]; ok {
		delay = own
	}
	header := http.Header{}
	if value := f.retryAfter[icao]; value != "" && status != http.StatusOK {
		header.Set("Retry-After", value)
	}
	f.mu.Unlock()

	select {
	case <-req.Context().Done():
		return nil, req.Context().Err()
	case <-time.After(delay):
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader("METAR " + icao + " 010000Z 31006KT CAVOK 05/01 Q1020")),
		Request:    req,
	}, nil
}

func (f *fakeAWC) requests(icao string) []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent[icao]
}

func (f *fakeAWC) allRequests() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(slices.Values(slices.Concat(slices.Collect(maps.Values(f.sent))...)))
}

func (f *fakeAWC) answerAfter(delay time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delay = delay
}

func stationCode(i int) string {
	return "L" + string(rune('A'+i/26)) + string(rune('A'+i%26)) + "9"
}

func (f *fakeAWC) client(cfg weather.AWCConfig, metrics *weather.Metrics) *weather.AWCClient {
	cfg.HTTPClient = &http.Client{Transport: f}
	return weather.NewAWCClient(cfg, metrics)
}

// fetchAsync starts a fetch and waits until it waits itself.
func fetchAsync(ctx context.Context, client *weather.AWCClient, icao string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := client.FetchMetar(ctx, icao)
		done <- err
	}()
	synctest.Wait()
	return done
}

func TestAWCClient_RequestRateLimit(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("requests above the burst follow the rate", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			client := awc.client(weather.AWCConfig{RequestsPerMinute: 30, RequestBurst: 2}, nil)

			for _, icao := range []string{"LZA1", "LZA2", "LZA3", "LZA4"} {
				_, err := client.FetchMetar(ctx, icao)
				require.NoError(t, err)
			}

			assert.Equal(t, []time.Duration{0}, awc.requests("LZA2"))
			assert.Equal(t, []time.Duration{2 * time.Second}, awc.requests("LZA3"))
			assert.Equal(t, []time.Duration{4 * time.Second}, awc.requests("LZA4"))
		})
	})

	t.Run("the defaults are a burst of 40 and 60 per minute", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			client := awc.client(weather.AWCConfig{}, nil)
			reqs := make([]weather.FetchRequest, 40)
			for i := range reqs {
				reqs[i] = weather.FetchRequest{StationICAO: stationCode(i), Kind: weather.FetchKindMetar}
			}

			_, errs := client.FetchBatch(ctx, reqs)
			for _, err := range errs {
				require.NoError(t, err)
			}
			assert.Zero(t, time.Since(awc.start))
			_, err := client.FetchMetar(ctx, "LZZ1")
			require.NoError(t, err)

			assert.Equal(t, []time.Duration{time.Second}, awc.requests("LZZ1"))
		})
	})

	t.Run("a retry takes a token", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.status["LZA1"] = []int{http.StatusInternalServerError}
			client := awc.client(weather.AWCConfig{RequestsPerMinute: 30, RequestBurst: 1}, nil)

			_, err := client.FetchMetar(ctx, "LZA1")

			require.NoError(t, err)
			assert.Equal(t, []time.Duration{0, 2 * time.Second}, awc.requests("LZA1"))
		})
	})

	t.Run("a cache hit, a cooldown and a joining caller take no token", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.delay = time.Second
			awc.status["LZA2"] = []int{http.StatusBadRequest}
			client := awc.client(weather.AWCConfig{RequestsPerMinute: 1, RequestBurst: 3}, nil)

			first := fetchAsync(ctx, client, "LZA1")
			joined := fetchAsync(ctx, client, "LZA1")
			require.NoError(t, <-first)
			require.NoError(t, <-joined)
			_, err := client.FetchMetar(ctx, "LZA1")
			require.NoError(t, err)
			for range 2 {
				_, err = client.FetchMetar(ctx, "LZA2")
				require.ErrorIs(t, err, weather.ErrUpstreamStatus)
			}

			_, err = client.FetchMetar(ctx, "LZA3")

			require.NoError(t, err)
			assert.Len(t, awc.requests("LZA1"), 1)
			assert.Len(t, awc.requests("LZA2"), 1)
		})
	})

	t.Run("no wait shortens the time of the request", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.delay = 25 * time.Second
			client := awc.client(weather.AWCConfig{
				Timeout: 30 * time.Second, MaxConcurrency: 1, RequestsPerMinute: 2, RequestBurst: 1,
			}, nil)

			first := fetchAsync(ctx, client, "LZA1")
			second := fetchAsync(ctx, client, "LZA2")
			require.NoError(t, <-first)

			require.NoError(t, <-second)
			require.Len(t, awc.requests("LZA2"), 1)
			assert.InDelta(t, 30*time.Second, awc.requests("LZA2")[0], float64(time.Millisecond))
		})
	})

	t.Run("a request has its own timeout", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.delay = time.Minute
			client := awc.client(weather.AWCConfig{Timeout: 10 * time.Second}, nil)

			_, err := client.FetchMetar(ctx, "LZA1")

			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NotErrorIs(t, err, weather.ErrRequestWait)
			assert.Equal(t, 10*time.Second, time.Since(awc.start))
		})
	})

	t.Run("the slot comes before the token and both waits are measured", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.delay = time.Second
			reg := prometheus.NewRegistry()
			client := awc.client(weather.AWCConfig{
				MaxConcurrency: 1, RequestsPerMinute: 30, RequestBurst: 1,
			}, weather.NewMetrics(reg))

			first := fetchAsync(ctx, client, "LZA1")
			second := fetchAsync(ctx, client, "LZA2")
			require.NoError(t, <-first)
			require.NoError(t, <-second)

			count, sum := findHistogramMetric(t, reg, "weather_awc_rate_limit_wait_seconds")
			assert.Equal(t, uint64(2), count)
			assert.InDelta(t, 1, sum, 0.001)
			_, sum = findHistogramMetric(t, reg, "weather_awc_semaphore_wait_seconds")
			assert.InDelta(t, 1, sum, 0.001)
		})
	})

	t.Run("the backoff before a retry holds no slot", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.status["LZA1"] = []int{http.StatusInternalServerError}
			client := awc.client(weather.AWCConfig{MaxConcurrency: 1, RetryBackoff: 5 * time.Second}, nil)

			first := fetchAsync(ctx, client, "LZA1")
			second := fetchAsync(ctx, client, "LZA2")
			require.NoError(t, <-first)
			require.NoError(t, <-second)

			assert.Equal(t, []time.Duration{0}, awc.requests("LZA2"))
		})
	})
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type stalledBody struct{ ctx context.Context }

func (b stalledBody) Read([]byte) (int, error) {
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (stalledBody) Close() error { return nil }

func TestAWCClient_StalledBodyIsNotRetried(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		requests := 0
		client := weather.NewAWCClient(weather.AWCConfig{
			Timeout: 10 * time.Second,
			HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				return &http.Response{
					StatusCode: http.StatusOK, Header: http.Header{}, Body: stalledBody{req.Context()}, Request: req,
				}, nil
			})},
		}, nil)
		start := time.Now()

		_, err := client.FetchMetar(context.Background(), "LZA1")

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 1, requests)
		assert.Equal(t, 10*time.Second, time.Since(start))
	})
}

func TestAWCClient_SlowAnswersDoNotPileUpRequests(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	synctest.Test(t, func(t *testing.T) {
		awc := newFakeAWC()
		awc.delay = 9 * time.Second
		client := awc.client(weather.AWCConfig{}, nil)
		var fetches sync.WaitGroup
		for i := range 240 {
			if i == 120 {
				awc.answerAfter(0)
			}
			// a fetch which gets no turn is fine here, only the sent requests count
			fetches.Go(func() { _, _ = client.FetchMetar(ctx, stationCode(i)) })
			time.Sleep(500 * time.Millisecond)
		}
		fetches.Wait()

		sent := awc.allRequests()
		require.Greater(t, len(sent), 100)
		for i := 100; i < len(sent); i++ {
			assert.GreaterOrEqual(t, sent[i]-sent[i-100], time.Minute, "request %d", i)
		}
	})
}

func TestAWCClient_RequestWaitWithoutTurn(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("a token which comes too late fails at once, frees the slot and is not remembered", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			reg := prometheus.NewRegistry()
			client := awc.client(weather.AWCConfig{
				MaxConcurrency: 1, RequestsPerMinute: 1, RequestBurst: 1,
			}, weather.NewMetrics(reg))
			_, err := client.FetchMetar(ctx, "LZA1")
			require.NoError(t, err)

			_, err = client.FetchMetar(ctx, "LZA2")
			require.ErrorIs(t, err, weather.ErrRequestWait)
			assert.Zero(t, time.Since(awc.start))
			// no token was taken, so the one of the next minute is within reach after 30 s
			time.Sleep(30 * time.Second)
			_, err = client.FetchMetar(ctx, "LZA2")

			require.NoError(t, err)
			assert.Equal(t, []time.Duration{time.Minute}, awc.requests("LZA2"))
			count, sum := findHistogramMetric(t, reg, "weather_awc_rate_limit_wait_seconds")
			assert.Equal(t, uint64(3), count)
			assert.InDelta(t, 30, sum, 0.001, "the refused token counts as no wait")
		})
	})

	t.Run("a slot which stays taken ends the wait before the caller and is not remembered", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.delay = 25 * time.Second
			client := awc.client(weather.AWCConfig{Timeout: 30 * time.Second, MaxConcurrency: 1}, nil)
			first := fetchAsync(ctx, client, "LZA1")
			second := fetchAsync(ctx, client, "LZA2")
			callerCtx, cancel := context.WithTimeout(ctx, briefing.DefaultFetchDeadline)
			defer cancel()
			third := fetchAsync(callerCtx, client, "LZA3")

			err := <-third
			require.ErrorIs(t, err, weather.ErrRequestWait)
			assert.Equal(t, weather.MaxRequestWait, time.Since(awc.start))
			assert.Empty(t, awc.requests("LZA3"))
			_, err = client.FetchMetar(ctx, "LZA3")

			require.NoError(t, err)
			require.NoError(t, <-first)
			require.NoError(t, <-second)
		})
	})

	t.Run("the end of the waits ends the backoff before a retry", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			reg := prometheus.NewRegistry()
			client := awc.client(weather.AWCConfig{RetryBackoff: time.Minute}, weather.NewMetrics(reg))
			// often enough to show that a free slot is never taken by chance
			const fetches = 20
			for i := range fetches {
				awc.status[stationCode(i)] = []int{http.StatusInternalServerError}
				start := time.Now()

				_, err := client.FetchMetar(ctx, stationCode(i))

				require.ErrorIs(t, err, weather.ErrUpstreamStatus)
				assert.Equal(t, weather.MaxRequestWait, time.Since(start))
			}
			count, _ := findHistogramMetric(t, reg, "weather_awc_rate_limit_wait_seconds")
			assert.Equal(t, uint64(fetches), count)
		})
	})

	t.Run("a failure whose retry gets no turn is remembered", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			awc.status["LZA1"] = []int{http.StatusInternalServerError}
			client := awc.client(weather.AWCConfig{RequestsPerMinute: 1, RequestBurst: 1}, nil)

			_, err := client.FetchMetar(ctx, "LZA1")

			require.ErrorIs(t, err, weather.ErrUpstreamStatus)
			require.NotErrorIs(t, err, weather.ErrRequestWait)
			_, err = client.FetchMetar(ctx, "LZA1")
			require.ErrorIs(t, err, weather.ErrUpstreamStatus)
			assert.Len(t, awc.requests("LZA1"), 1)
		})
	})

	t.Run("the cancel or deadline of the first caller does not end the shared wait", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			awc := newFakeAWC()
			client := awc.client(weather.AWCConfig{RequestsPerMinute: 2, RequestBurst: 1}, nil)
			_, err := client.FetchMetar(ctx, "LZA1")
			require.NoError(t, err)

			firstCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			first := fetchAsync(firstCtx, client, "LZA2")
			second := fetchAsync(ctx, client, "LZA2")

			require.ErrorIs(t, <-first, context.DeadlineExceeded)
			assert.Equal(t, 10*time.Second, time.Since(awc.start))
			require.NoError(t, <-second)
			assert.Equal(t, []time.Duration{30 * time.Second}, awc.requests("LZA2"))
		})
	})
}
