package weather_test

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

type handlerRoundTripper struct {
	handler http.Handler
}

func (rt handlerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	done := make(chan *http.Response, 1)
	go func() {
		rec := httptest.NewRecorder()
		rt.handler.ServeHTTP(rec, req)
		resp := rec.Result()
		resp.Request = req
		done <- resp
	}()

	select {
	case <-req.Context().Done():
		return nil, req.Context().Err()
	case resp := <-done:
		return resp, nil
	}
}

func newTestHTTPClient(handler http.Handler, timeout time.Duration) *http.Client {
	srv := httptest.NewUnstartedServer(handler)
	return &http.Client{
		Transport: handlerRoundTripper{handler: srv.Config.Handler},
		Timeout:   timeout,
	}
}

func TestAWCClient_CacheAndSingleflight(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var hits atomic.Int32
		started := make(chan struct{})
		release := make(chan struct{})

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/data/metar", r.URL.Path)
			assert.Equal(t, "LZA1", r.URL.Query().Get("ids"))
			assert.Equal(t, "3", r.URL.Query().Get("hours"))
			assert.Equal(t, "raw", r.URL.Query().Get("format"))
			assert.Equal(t, "vfr-briefing/1.0", r.Header.Get("User-Agent"))

			n := hits.Add(1)
			if n == 1 {
				close(started)
				<-release
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("METAR LZA1 191300Z 31006KT CAVOK 05/01 Q1020\n"))
		})

		var clockMu sync.Mutex
		now := time.Date(2026, 12, 19, 13, 15, 0, 0, time.UTC)
		getNow := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}

		reg := prometheus.NewRegistry()
		metrics := weather.NewMetrics(reg)
		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:    "https://awc.example.test",
			HTTPClient: newTestHTTPClient(handler, 5*time.Second),
			Now:        getNow,
		}, metrics)

		// coalesce concurrent requests via singleflight
		const callers = 4
		results := make([]weather.FetchResult, callers)
		errs := make([]error, callers)
		var wg sync.WaitGroup
		for i := range callers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				results[idx], errs[idx] = client.FetchMetar(context.Background(), "LZA1")
			}(i)
		}
		<-started
		synctest.Wait()
		close(release)
		wg.Wait()

		assert.Equal(t, int32(1), hits.Load())
		for i := range callers {
			require.NoError(t, errs[i])
			assert.Equal(t, weather.FetchStatusOK, results[i].Status)
		}

		// cache hit while the report is current
		resHit, err := client.FetchMetar(context.Background(), "LZA1")
		require.NoError(t, err)
		assert.True(t, resHit.CacheHit)
		assert.Equal(t, int32(1), hits.Load())

		advance(time.Hour)
		resFresh, err := client.FetchMetar(context.Background(), "LZA1")
		require.NoError(t, err)
		assert.False(t, resFresh.CacheHit)
		assert.Equal(t, int32(2), hits.Load())

		metrics.RecordUnknownTokens(weather.ReportKindMetar, 1)
		families, err := reg.Gather()
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(families), 4)
	})
}

func TestAWCClient_StatusHandlingRetriesAndLimits(t *testing.T) {
	t.Parallel()

	t.Run("204 and empty 200 return FetchStatusEmpty without error", func(t *testing.T) {
		t.Parallel()
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("ids") == "LZA1" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.WriteHeader(http.StatusOK)
		})

		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:      "https://awc.example.test",
			HTTPClient:   newTestHTTPClient(handler, 5*time.Second),
			RetryBackoff: time.Millisecond,
		}, nil)
		r1, err := client.FetchMetar(context.Background(), "LZA1")
		require.NoError(t, err)
		assert.Equal(t, weather.FetchStatusEmpty, r1.Status)

		r2, err := client.FetchTaf(context.Background(), "LZA2")
		require.NoError(t, err)
		assert.Equal(t, weather.FetchStatusEmpty, r2.Status)
	})

	t.Run("500 retries once and succeeds on second attempt", func(t *testing.T) {
		t.Parallel()
		var attempts atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("TAF LZA9 161115Z 1612/1712 18008KT CAVOK\n"))
		})

		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:      "https://awc.example.test",
			HTTPClient:   newTestHTTPClient(handler, 5*time.Second),
			RetryBackoff: time.Millisecond,
		}, nil)
		res, err := client.FetchTaf(context.Background(), "LZA9")
		require.NoError(t, err)
		assert.Equal(t, int32(2), attempts.Load())
		assert.Equal(t, weather.FetchStatusOK, res.Status)
	})

	t.Run("302 redirect is rejected without following", func(t *testing.T) {
		t.Parallel()
		var targetHits atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/redirected" {
				targetHits.Add(1)
				w.WriteHeader(http.StatusOK)
				return
			}
			w.Header().Set("Location", "https://awc.example.test/redirected")
			w.WriteHeader(http.StatusFound)
		})

		hc := newTestHTTPClient(handler, 5*time.Second)
		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:    "https://awc.example.test",
			HTTPClient: hc,
		}, nil)
		assert.Nil(t, hc.CheckRedirect)
		_, err := client.FetchMetar(context.Background(), "LZA1")
		require.Error(t, err)
		require.ErrorIs(t, err, weather.ErrUpstreamStatus)
		assert.Equal(t, int32(0), targetHits.Load())
	})

	t.Run("302 redirect is rejected even when caller HTTPClient supplies custom CheckRedirect", func(t *testing.T) {
		t.Parallel()
		var targetHits atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/redirected" {
				targetHits.Add(1)
				w.WriteHeader(http.StatusOK)
				return
			}
			w.Header().Set("Location", "https://awc.example.test/redirected")
			w.WriteHeader(http.StatusFound)
		})

		hc := newTestHTTPClient(handler, 5*time.Second)
		customCalled := false
		hc.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			customCalled = true
			return nil
		}
		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:    "https://awc.example.test",
			HTTPClient: hc,
		}, nil)
		_, err := client.FetchMetar(context.Background(), "LZA1")
		require.Error(t, err)
		require.ErrorIs(t, err, weather.ErrUpstreamStatus)
		assert.Equal(t, int32(0), targetHits.Load())
		assert.False(t, customCalled)
	})

	t.Run("400 does not retry", func(t *testing.T) {
		t.Parallel()
		var attempts atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts.Add(1)
			w.WriteHeader(http.StatusBadRequest)
		})

		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:      "https://awc.example.test",
			HTTPClient:   newTestHTTPClient(handler, 5*time.Second),
			RetryBackoff: time.Millisecond,
		}, nil)
		_, err := client.FetchMetar(context.Background(), "LZA1")
		require.Error(t, err)
		require.ErrorIs(t, err, weather.ErrUpstreamStatus)
		assert.Equal(t, int32(1), attempts.Load())
	})

	t.Run("oversized body returns ErrResponseTooLarge", func(t *testing.T) {
		t.Parallel()
		big := strings.Repeat("A", weather.MaxAWCResponseBytes+64)
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(big))
		})

		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:      "https://awc.example.test",
			HTTPClient:   newTestHTTPClient(handler, 5*time.Second),
			RetryBackoff: time.Millisecond,
		}, nil)
		_, err := client.FetchMetar(context.Background(), "LZA1")
		require.Error(t, err)
		assert.ErrorIs(t, err, weather.ErrResponseTooLarge)
	})

	t.Run("timeout fails cleanly without retry", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			var attempts atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				select {
				case <-time.After(500 * time.Millisecond):
					w.WriteHeader(http.StatusOK)
				case <-r.Context().Done():
				}
			})

			client := weather.NewAWCClient(weather.AWCConfig{
				BaseURL:    "https://awc.example.test",
				HTTPClient: newTestHTTPClient(handler, 30*time.Millisecond),
				Timeout:    30 * time.Millisecond,
			}, nil)
			_, err := client.FetchMetar(context.Background(), "LZA1")
			require.Error(t, err)
			assert.Equal(t, int32(1), attempts.Load())
		})
	})

	t.Run("invalid station ICAO rejected before request", func(t *testing.T) {
		t.Parallel()
		client := weather.NewAWCClient(weather.AWCConfig{BaseURL: "https://awc.example.test"}, nil)
		_, err := client.FetchMetar(context.Background(), "LZA1,LZA2")
		require.Error(t, err)
		assert.ErrorIs(t, err, weather.ErrInvalidStation)
	})
}

func TestAWCClient_BatchCooldownAndResilience(t *testing.T) {
	t.Parallel()

	t.Run("batch enforces concurrency limit and isolates station failures", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			var active, maxSeen atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				cur := active.Add(1)
				for {
					prev := maxSeen.Load()
					if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(25 * time.Millisecond)
				active.Add(-1)

				if r.URL.Query().Get("ids") == "LZA2" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("METAR " + r.URL.Query().Get("ids") + " 191300Z 31006KT CAVOK 05/01 Q1020\n"))
			})

			client := weather.NewAWCClient(weather.AWCConfig{
				BaseURL:        "https://awc.example.test",
				HTTPClient:     newTestHTTPClient(handler, 5*time.Second),
				MaxConcurrency: 2,
			}, nil)
			reqs := []weather.FetchRequest{
				{StationICAO: "LZA1", Kind: "metar"},
				{StationICAO: "LZA2", Kind: "metar"},
				{StationICAO: "LZA3", Kind: "metar"},
				{StationICAO: "LZA4", Kind: "metar"},
			}
			results, errs := client.FetchBatch(context.Background(), reqs)
			assert.LessOrEqual(t, maxSeen.Load(), int32(2))
			require.NoError(t, errs[0])
			assert.Equal(t, weather.FetchStatusOK, results[0].Status)
			require.Error(t, errs[1])
			require.NoError(t, errs[2])
			require.NoError(t, errs[3])
		})
	})

	t.Run("singleflight caller cancellation does not poison peer waiter", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			started := make(chan struct{})
			release := make(chan struct{})
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				close(started)
				<-release
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("METAR LZA1 191300Z 31006KT CAVOK 05/01 Q1020\n"))
			})
			client := weather.NewAWCClient(weather.AWCConfig{
				BaseURL:      "https://awc.example.test",
				HTTPClient:   newTestHTTPClient(handler, 5*time.Second),
				RetryBackoff: time.Millisecond,
			}, nil)

			ctx1, cancel1 := context.WithCancel(context.Background())
			var (
				wg         sync.WaitGroup
				res2       weather.FetchResult
				err1, err2 error
			)
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, err1 = client.FetchMetar(ctx1, "LZA1")
			}()
			<-started
			go func() {
				defer wg.Done()
				res2, err2 = client.FetchMetar(context.Background(), "LZA1")
			}()
			synctest.Wait()
			cancel1()
			synctest.Wait()
			close(release)
			wg.Wait()

			require.ErrorIs(t, err1, context.Canceled)
			require.NoError(t, err2)
			assert.Equal(t, weather.FetchStatusOK, res2.Status)
		})
	})

	t.Run("failure cooldown and Retry-After prevent upstream hammering", func(t *testing.T) {
		t.Parallel()
		var hits atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.Header().Set("Retry-After", "10")
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		var clockMu sync.Mutex
		now := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC)
		getNow := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}

		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:    "https://awc.example.test",
			HTTPClient: newTestHTTPClient(handler, 5*time.Second),
			Now:        getNow,
		}, nil)

		_, err := client.FetchMetar(context.Background(), "LZA1")
		require.Error(t, err)
		assert.Equal(t, int32(1), hits.Load())

		// within Retry-After window (5s < 10s), cached failure returned without hitting upstream
		advance(5 * time.Second)
		_, err = client.FetchMetar(context.Background(), "LZA1")
		require.Error(t, err)
		assert.Equal(t, int32(1), hits.Load())

		// after Retry-After window (11s >= 10s), upstream is retried
		advance(6 * time.Second)
		_, err = client.FetchMetar(context.Background(), "LZA1")
		require.Error(t, err)
		assert.Equal(t, int32(2), hits.Load())
	})

	t.Run("cache eviction enforces max entry cap", func(t *testing.T) {
		t.Parallel()
		var hits atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("METAR " + r.URL.Query().Get("ids") + " 191300Z 31006KT CAVOK 05/01 Q1020\n"))
		})
		var clockMu sync.Mutex
		now := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC)
		getNow := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}

		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:       "https://awc.example.test",
			HTTPClient:    newTestHTTPClient(handler, 5*time.Second),
			MetarCacheMax: 10 * time.Minute,
			Now:           getNow,
			// above the 513 fetches, so that none waits for the rate limit
			RequestBurst: 600,
		}, nil)

		// fill 513 distinct stations (cap is 512) with advancing timestamps so the first entry expires earliest
		for i := range 513 {
			icao := stationCodeForIndex(i)
			res, err := client.FetchMetar(context.Background(), icao)
			require.NoError(t, err)
			assert.False(t, res.CacheHit)
			advance(time.Millisecond)
		}
		assert.Equal(t, int32(513), hits.Load())

		// earliest-expiring entry (index 0) was evicted, so fetching it again misses the cache
		resFirst, err := client.FetchMetar(context.Background(), stationCodeForIndex(0))
		require.NoError(t, err)
		assert.False(t, resFirst.CacheHit)
		assert.Equal(t, int32(514), hits.Load())
	})
}

func TestAWCClient_HardeningConcurrencySemaphore(t *testing.T) {
	t.Parallel()

	t.Run("global concurrency semaphore caps concurrent batches and direct calls", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			var active, maxSeen atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				cur := active.Add(1)
				for {
					prev := maxSeen.Load()
					if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(25 * time.Millisecond)
				active.Add(-1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("METAR " + r.URL.Query().Get("ids") + " 191300Z 31006KT CAVOK 05/01 Q1020\n"))
			})

			client := weather.NewAWCClient(weather.AWCConfig{
				BaseURL:        "https://awc.example.test",
				HTTPClient:     newTestHTTPClient(handler, 5*time.Second),
				MaxConcurrency: 2,
			}, nil)

			var wg sync.WaitGroup
			for b := range 3 {
				wg.Add(1)
				go func(batch int) {
					defer wg.Done()
					reqs := []weather.FetchRequest{
						{StationICAO: stationCodeForIndex(batch*2 + 10), Kind: "metar"},
						{StationICAO: stationCodeForIndex(batch*2 + 11), Kind: "metar"},
					}
					_, errs := client.FetchBatch(context.Background(), reqs)
					for _, err := range errs {
						assert.NoError(t, err)
					}
				}(b)
			}
			wg.Wait()
			assert.LessOrEqual(t, maxSeen.Load(), int32(2))
		})
	})
}

func TestAWCClient_HardeningBackoffRetryAfterAndICAO(t *testing.T) {
	t.Parallel()

	t.Run("Retry-After up to 60s replaces the failure cooldown", func(t *testing.T) {
		t.Parallel()
		var hits atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			if r.URL.Query().Get("ids") == "LZA1" {
				w.Header().Set("Retry-After", "45")
			} else {
				w.Header().Set("Retry-After", "120")
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		})

		var clockMu sync.Mutex
		now := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC)
		getNow := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}

		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:    "https://awc.example.test",
			HTTPClient: newTestHTTPClient(handler, 5*time.Second),
			Now:        getNow,
		}, nil)

		_, err := client.FetchMetar(context.Background(), "LZA1")
		require.Error(t, err)
		assert.Equal(t, int32(1), hits.Load())

		// past the 5s failure cooldown but within 45s Retry-After must not hit upstream
		advance(20 * time.Second)
		_, err = client.FetchMetar(context.Background(), "LZA1")
		require.Error(t, err)
		assert.Equal(t, int32(1), hits.Load())

		// past 45s Retry-After retries upstream
		advance(26 * time.Second)
		_, err = client.FetchMetar(context.Background(), "LZA1")
		require.Error(t, err)
		assert.Equal(t, int32(2), hits.Load())

		// Retry-After 120s is capped at 60s
		_, err = client.FetchMetar(context.Background(), "LZA2")
		require.Error(t, err)
		assert.Equal(t, int32(3), hits.Load())

		advance(59 * time.Second)
		_, err = client.FetchMetar(context.Background(), "LZA2")
		require.Error(t, err)
		assert.Equal(t, int32(3), hits.Load())

		advance(2 * time.Second)
		_, err = client.FetchMetar(context.Background(), "LZA2")
		require.Error(t, err)
		assert.Equal(t, int32(4), hits.Load())
	})

	t.Run("5xx retry waits configured backoff before second attempt", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			var attempts atomic.Int32
			var firstAt, secondAt time.Time
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if attempts.Add(1) == 1 {
					firstAt = time.Now()
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				secondAt = time.Now()
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("TAF LZA9 161115Z 1612/1712 18008KT CAVOK\n"))
			})

			client := weather.NewAWCClient(weather.AWCConfig{
				BaseURL:      "https://awc.example.test",
				HTTPClient:   newTestHTTPClient(handler, 5*time.Second),
				RetryBackoff: 35 * time.Millisecond,
			}, nil)

			res, err := client.FetchTaf(context.Background(), "LZA9")
			require.NoError(t, err)
			assert.Equal(t, weather.FetchStatusOK, res.Status)
			assert.Equal(t, int32(2), attempts.Load())
			assert.Equal(t, 35*time.Millisecond, secondAt.Sub(firstAt))
		})
	})

	t.Run("canceled caller does not end the 5xx retry for others", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			var attempts atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempts.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			})

			client := weather.NewAWCClient(weather.AWCConfig{
				BaseURL:      "https://awc.example.test",
				HTTPClient:   newTestHTTPClient(handler, 5*time.Second),
				RetryBackoff: 200 * time.Millisecond,
			}, nil)

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			_, err := client.FetchTaf(ctx, "LZA9")
			require.Error(t, err)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Equal(t, int32(1), attempts.Load())

			// the fetch goes on for other callers
			time.Sleep(200 * time.Millisecond)
			synctest.Wait()
			assert.Equal(t, int32(2), attempts.Load())
		})
	})

	t.Run("validates returned report station ICAO for METAR and TAF", func(t *testing.T) {
		t.Parallel()
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			switch r.URL.Path + ":" + r.URL.Query().Get("ids") {
			case "/api/data/metar:LZA1":
				_, _ = w.Write([]byte(
					"METAR LZZ9 191300Z 31006KT CAVOK 05/01 Q1020\n" +
						"METAR LZA1 191250Z 27008KT CAVOK 05/01 Q1020\n",
				))
			case "/api/data/metar:LZA2":
				_, _ = w.Write([]byte("METAR LZZ9 191300Z 31006KT CAVOK 05/01 Q1020\n"))
			case "/api/data/taf:LZA3":
				_, _ = w.Write([]byte("TAF LZZ9 161115Z 1612/1712 18008KT CAVOK\n"))
			case "/api/data/taf:LZA4":
				_, _ = w.Write([]byte("TAF AMD LZA4 161115Z 1612/1712 18008KT CAVOK\n"))
			}
		})

		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:    "https://awc.example.test",
			HTTPClient: newTestHTTPClient(handler, 5*time.Second),
		}, nil)

		// multi-line METAR filters out mismatched station line and retains matching station line
		resMixed, err := client.FetchMetar(context.Background(), "LZA1")
		require.NoError(t, err)
		assert.Equal(t, weather.FetchStatusOK, resMixed.Status)
		assert.NotContains(t, resMixed.RawText, "LZZ9")
		assert.Contains(t, resMixed.RawText, "METAR LZA1 191250Z")

		// METAR with zero matching station lines returns ErrStationMismatch
		_, err = client.FetchMetar(context.Background(), "LZA2")
		require.Error(t, err)
		require.ErrorIs(t, err, weather.ErrStationMismatch)

		// TAF with wrong station ICAO returns ErrStationMismatch
		_, err = client.FetchTaf(context.Background(), "LZA3")
		require.Error(t, err)
		require.ErrorIs(t, err, weather.ErrStationMismatch)

		// TAF AMD with matching station ICAO succeeds
		resTaf, err := client.FetchTaf(context.Background(), "LZA4")
		require.NoError(t, err)
		assert.Equal(t, weather.FetchStatusOK, resTaf.Status)
	})

	t.Run("rejects upstream weather text with NUL bytes or invalid UTF-8", func(t *testing.T) {
		t.Parallel()
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			switch r.URL.Path + ":" + r.URL.Query().Get("ids") {
			case "/api/data/metar:LZA1":
				_, _ = w.Write([]byte("METAR LZA1 260900Z 31006KT\x00 CAVOK 04/M02 Q1022\n"))
			case "/api/data/taf:LZA2":
				_, _ = w.Write([]byte("TAF LZA2 260800Z 2609/2618 31006KT \xff\xfe CAVOK\n"))
			}
		})

		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:    "https://awc.example.test",
			HTTPClient: newTestHTTPClient(handler, 5*time.Second),
		}, nil)

		_, err := client.FetchMetar(context.Background(), "LZA1")
		require.ErrorIs(t, err, weather.ErrInvalidWeatherText)

		_, err = client.FetchTaf(context.Background(), "LZA2")
		require.ErrorIs(t, err, weather.ErrInvalidWeatherText)
	})
}

func TestAWCClient_SemaphoreWaitMetric(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		var firstDone atomic.Bool
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			icao := r.URL.Query().Get("ids")
			if icao == "LZA1" && firstDone.CompareAndSwap(false, true) {
				close(started)
				<-release
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("METAR " + icao + " 191300Z 31006KT CAVOK 05/01 Q1020\n"))
		})

		reg := prometheus.NewRegistry()
		metrics := weather.NewMetrics(reg)
		client := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:        "https://awc.example.test",
			HTTPClient:     newTestHTTPClient(handler, 5*time.Second),
			MaxConcurrency: 1,
		}, metrics)

		var wg sync.WaitGroup
		var err1, err2 error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err1 = client.FetchMetar(context.Background(), "LZA1")
		}()
		<-started
		go func() {
			defer wg.Done()
			_, err2 = client.FetchMetar(context.Background(), "LZA2")
		}()
		// the second caller waits for the slot of the first one
		synctest.Wait()
		time.Sleep(40 * time.Millisecond)
		close(release)
		wg.Wait()

		require.NoError(t, err1)
		require.NoError(t, err2)

		sampleCount, sampleSum := findHistogramMetric(t, reg, "weather_awc_semaphore_wait_seconds")
		assert.Equal(t, uint64(2), sampleCount)
		assert.InDelta(t, 0.04, sampleSum, 1e-9)

		// canceled waiter while semaphore is saturated also records wait time
		started2 := make(chan struct{})
		release2 := make(chan struct{})
		handler2 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("ids") == "LZA3" {
				close(started2)
				<-release2
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("METAR " + r.URL.Query().Get("ids") + " 191300Z 31006KT CAVOK 05/01 Q1020\n"))
		})
		client2 := weather.NewAWCClient(weather.AWCConfig{
			BaseURL:        "https://awc.example.test",
			HTTPClient:     newTestHTTPClient(handler2, 5*time.Second),
			MaxConcurrency: 1,
		}, metrics)

		doneHold := make(chan error, 1)
		go func() {
			_, err := client2.FetchMetar(context.Background(), "LZA3")
			doneHold <- err
		}()
		<-started2

		cancelCtx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
		defer cancel()
		_, errCanceled := client2.FetchMetar(cancelCtx, "LZA4")
		require.ErrorIs(t, errCanceled, context.DeadlineExceeded)
		close(release2)
		require.NoError(t, <-doneHold)

		// the fetch of the canceled waiter goes on and records its wait for the slot
		synctest.Wait()
		afterCount, afterSum := findHistogramMetric(t, reg, "weather_awc_semaphore_wait_seconds")
		assert.Equal(t, uint64(4), afterCount)
		assert.InDelta(t, 0.065, afterSum, 1e-9)
	})
}

func TestAWCClient_WaitMetricBuckets(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"weather_awc_semaphore_wait_seconds", "weather_awc_rate_limit_wait_seconds"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := prometheus.NewRegistry()
			_ = weather.NewMetrics(reg)

			bounds := findHistogramFiniteBucketBounds(t, reg, name)

			require.NotEmpty(t, bounds)
			assert.GreaterOrEqual(t, bounds[len(bounds)-1], 40.0, "the buckets must reach 40 s")
			assert.True(t, slices.ContainsFunc(bounds, func(b float64) bool { return b > 10 && b < 40 }),
				"the buckets must tell waits between 10 s and 40 s apart")
		})
	}
}

func findHistogramFiniteBucketBounds(t *testing.T, reg *prometheus.Registry, name string) []float64 {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, fam := range families {
		if fam.GetName() == name && len(fam.GetMetric()) > 0 {
			buckets := fam.GetMetric()[0].GetHistogram().GetBucket()
			bounds := make([]float64, 0, len(buckets))
			for _, b := range buckets {
				if !math.IsInf(b.GetUpperBound(), 1) {
					bounds = append(bounds, b.GetUpperBound())
				}
			}
			return bounds
		}
	}
	require.Failf(t, "histogram metric not found", "%q", name)
	return nil
}

func findHistogramMetric(t *testing.T, reg *prometheus.Registry, name string) (uint64, float64) {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, fam := range families {
		if fam.GetName() == name && len(fam.GetMetric()) > 0 {
			h := fam.GetMetric()[0].GetHistogram()
			return h.GetSampleCount(), h.GetSampleSum()
		}
	}
	require.Failf(t, "histogram metric not found", "%q", name)
	return 0, 0
}

func stationCodeForIndex(i int) string {
	d1 := byte('A' + (i/676)%26)
	d2 := byte('A' + (i/26)%26)
	d3 := byte('A' + i%26)
	return "L" + string([]byte{d1, d2, d3})
}

func TestAWCClient_LinesWithoutReadableStation(t *testing.T) {
	t.Parallel()

	const (
		automatic  = "METAR AUTO LZA1 191250Z 27008KT CAVOK 05/01 Q1020"
		speci      = "SPECI AUTO LZA1 191255Z 27008KT CAVOK 05/01 Q1020"
		unreadable = "METAR AUTO 191300Z 31006KT"
		other      = "METAR AUTO LZZ9 191300Z 31006KT CAVOK 05/01 Q1020"
	)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path + ":" + r.URL.Query().Get("ids") {
		case "/api/data/metar:LZA1":
			_, _ = w.Write([]byte(strings.Join([]string{other, unreadable, automatic, speci}, "\n")))
		case "/api/data/metar:LZA2":
			_, _ = w.Write([]byte("METAR NIL\n"))
		case "/api/data/metar:LZA3":
			_, _ = w.Write([]byte("<html>\n<body>Service unavailable</body>\n</html>\n"))
		case "/api/data/taf:LZA1":
			_, _ = w.Write([]byte("TAF AUTO LZA1 191100Z 1912/2012 27005KT CAVOK\n"))
		case "/api/data/taf:LZA2":
			_, _ = w.Write([]byte("TAF AUTO 191100Z 1912/2012 27005KT CAVOK\n"))
		case "/api/data/taf:LZA3":
			_, _ = w.Write([]byte("TAF AMD 1612/1712 18008KT CAVOK\n"))
		}
	})
	now := time.Date(2026, time.December, 19, 13, 0, 0, 0, time.UTC)
	client := weather.NewAWCClient(weather.AWCConfig{
		BaseURL:    "https://awc.example.test",
		HTTPClient: newTestHTTPClient(handler, 5*time.Second),
		Now:        func() time.Time { return now },
	}, nil)

	res, err := client.FetchMetar(context.Background(), "LZA1")
	require.NoError(t, err)
	for _, line := range []string{automatic, speci, unreadable} {
		assert.Contains(t, res.RawText, line)
	}
	assert.NotContains(t, res.RawText, "LZZ9")
	latest, err := weather.SelectLatestMetar(res.RawText, now)
	require.NoError(t, err)
	assert.Equal(t, "LZA1", latest.StationICAO)
	assert.Equal(t, weather.ReportKindSpeci, latest.ReportKind)
	assert.Equal(t, []string{unreadable}, latest.SkippedUnparseableLines)

	taf, err := client.FetchTaf(context.Background(), "LZA1")
	require.NoError(t, err)
	assert.NotEmpty(t, taf.RawText)

	// without a line of the station nothing is stored as weather, and a modifier is never read as the station
	for name, fetch := range map[string]func() (weather.FetchResult, error){
		"NIL METAR":     func() (weather.FetchResult, error) { return client.FetchMetar(context.Background(), "LZA2") },
		"web page":      func() (weather.FetchResult, error) { return client.FetchMetar(context.Background(), "LZA3") },
		"automatic TAF": func() (weather.FetchResult, error) { return client.FetchTaf(context.Background(), "LZA2") },
		"amended TAF":   func() (weather.FetchResult, error) { return client.FetchTaf(context.Background(), "LZA3") },
	} {
		got, fetchErr := fetch()
		require.ErrorIs(t, fetchErr, weather.ErrStationMismatch, name)
		assert.Empty(t, got.RawText, name)
	}
}

func TestParse_ModifiersBeforeTheStation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 19, 13, 0, 0, 0, time.UTC)
	for _, modifier := range []string{"AUTO", "COR", "AMD"} {
		taf, err := weather.ParseTaf("TAF "+modifier+" LZA1 191100Z 1912/2012 27005KT CAVOK", now)
		require.NoError(t, err, modifier)
		assert.Equal(t, "LZA1", taf.StationICAO, modifier)
		metar, err := weather.ParseMetar("METAR "+modifier+" LZA1 191250Z 27008KT CAVOK 05/01 Q1020", now)
		require.NoError(t, err, modifier)
		assert.Equal(t, "LZA1", metar.StationICAO, modifier)

		_, err = weather.ParseTaf("TAF "+modifier+" 191100Z 1912/2012 27005KT CAVOK", now)
		require.ErrorIs(t, err, weather.ErrInvalidHeader, modifier)
		_, err = weather.ParseMetar("METAR "+modifier+" 191250Z 27008KT CAVOK 05/01 Q1020", now)
		require.ErrorIs(t, err, weather.ErrInvalidHeader, modifier)
	}
}
