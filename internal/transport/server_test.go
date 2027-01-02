package transport_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/transport"
)

const (
	secret    = "internal detail"
	bodyLimit = 1 << 20
)

var errSecret = errors.New(secret)

type failingHandler struct {
	api.Handler
}

func (failingHandler) GetHealth(context.Context, api.GetHealthRequestObject) (api.GetHealthResponseObject, error) {
	return nil, errSecret
}

type requestIDHandler struct {
	api.Handler

	got *string
}

func (h requestIDHandler) GetHealth(
	ctx context.Context,
	_ api.GetHealthRequestObject,
) (api.GetHealthResponseObject, error) {
	*h.got = logging.RequestID(ctx)
	return api.GetHealth200JSONResponse{Status: api.Ok}, nil
}

type failingCollector struct{ desc *prometheus.Desc }

func (c failingCollector) Describe(descs chan<- *prometheus.Desc) { descs <- c.desc }

func (c failingCollector) Collect(metrics chan<- prometheus.Metric) {
	metrics <- prometheus.NewInvalidMetric(c.desc, errSecret)
}

func listen(t *testing.T) net.Listener {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	return listener
}

func get(url string) (int, error) {
	r, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		return 0, err
	}
	return response.StatusCode, response.Body.Close()
}

func wait(t *testing.T, done <-chan error) error {
	t.Helper()

	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		require.FailNow(t, "servers did not shut down")
		return nil
	}
}

func request(handler http.Handler, method string, path string, header http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(context.Background(), method, path, nil)
	for key, values := range header {
		r.Header[key] = values
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestNew_Health(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})

	for name, w := range map[string]*httptest.ResponseRecorder{
		"api":      request(servers.API, http.MethodGet, "/api/health", nil),
		"internal": request(servers.Internal, http.MethodGet, "/healthz", nil),
	} {
		assert.Equal(t, http.StatusOK, w.Code, name)
		assert.JSONEq(t, `{"status":"ok"}`, w.Body.String(), name)
	}
}

func TestNew_Errors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		method      string
		path        string
		status      int
		loggedInfo  bool
		loggedDebug bool
	}{
		{
			name:        "handler error",
			method:      http.MethodGet,
			path:        "/api/health",
			status:      500,
			loggedInfo:  true,
			loggedDebug: true,
		},
		{name: "panic", method: http.MethodGet, path: "/panic", status: 500, loggedInfo: true, loggedDebug: true},
		{
			name:        "http error",
			method:      http.MethodGet,
			path:        "/http-error",
			status:      400,
			loggedInfo:  false,
			loggedDebug: true,
		},
		{name: "unknown path", method: http.MethodGet, path: "/nope", status: 404},
		{name: "wrong method", method: http.MethodPost, path: "/api/health", status: 405},
		{name: "metrics are internal", method: http.MethodGet, path: "/metrics", status: 404},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var infoLogs bytes.Buffer
			servers := transport.New(logging.New(&infoLogs), failingHandler{})
			servers.API.GET("/panic", func(*echo.Context) error { panic(secret) })
			servers.API.GET("/http-error", func(*echo.Context) error {
				return echo.NewHTTPError(http.StatusBadRequest, secret)
			})

			w := request(servers.API, tc.method, tc.path, nil)

			var body api.Error
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.Equal(t, tc.status, w.Code)
			assert.Equal(t, http.StatusText(tc.status), body.Message)
			assert.NotContains(t, w.Body.String(), secret)
			if tc.loggedInfo {
				assert.Contains(t, infoLogs.String(), secret)
			} else {
				assert.Empty(t, infoLogs.String())
			}

			if tc.loggedDebug {
				var debugLogs bytes.Buffer
				debugServers := transport.New(logging.NewWithLevel(&debugLogs, slog.LevelDebug), failingHandler{})
				debugServers.API.GET("/panic", func(*echo.Context) error { panic(secret) })
				debugServers.API.GET("/http-error", func(*echo.Context) error {
					return echo.NewHTTPError(http.StatusBadRequest, secret)
				})
				request(debugServers.API, tc.method, tc.path, nil)
				assert.Contains(t, debugLogs.String(), secret)
			}
		})
	}
}

func TestNew_RequestLog(t *testing.T) {
	t.Parallel()

	t.Run("quiet at default info level for statuses below 500", func(t *testing.T) {
		t.Parallel()

		var logs bytes.Buffer
		servers := transport.New(logging.New(&logs), api.Handler{})

		w := request(servers.API, http.MethodGet, "/api/health?token=x", nil)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Empty(t, logs.String())
	})

	tests := []struct {
		name string
		id   string
		kept bool
	}{
		{name: "generated", id: ""},
		{name: "kept", id: "abc-123", kept: true},
		{name: "too long", id: strings.Repeat("a", 65)},
		{name: "invalid characters", id: "a b"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			servers := transport.New(logging.NewWithLevel(&logs, slog.LevelDebug), api.Handler{})

			w := request(servers.API, http.MethodGet, "/api/health?token=x",
				http.Header{echo.HeaderXRequestID: {tc.id}})

			id := w.Header().Get(echo.HeaderXRequestID)
			assert.NotEmpty(t, id)
			assert.Equal(t, tc.kept, id == tc.id, "request id %q", id)
			var line map[string]any
			require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
			assert.Equal(t, "DEBUG", line["level"])
			assert.Equal(t, id, line[logging.KeyRequestID])
			assert.Equal(t, "/api/health", line[logging.KeyPath])
		})
	}
}

func TestNew_InternalLog(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	servers := transport.New(logging.New(&logs), api.Handler{})
	servers.Internal.GET("/panic", func(*echo.Context) error { panic(secret) })

	request(servers.Internal, http.MethodGet, "/healthz", nil)
	assert.Empty(t, logs.String())

	w := request(servers.Internal, http.MethodGet, "/panic", nil)
	assert.NotContains(t, w.Body.String(), secret)
	assert.Contains(t, logs.String(), secret)
}

func TestNew_Metrics(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})
	request(servers.API, http.MethodGet, "/api/health", nil)
	request(servers.API, "BREW", "/nope", nil)

	body := request(servers.Internal, http.MethodGet, "/metrics", nil).Body.String()

	for _, want := range []string{
		`http_requests_total{method="GET",route="/api/health",status="200"} 1`,
		`http_requests_total{method="other",route="unmatched",status="404"} 1`,
		"go_goroutines",
	} {
		assert.Contains(t, body, want)
	}
}

func TestNew_RequestContext(t *testing.T) {
	t.Parallel()

	var got string
	servers := transport.New(logging.New(io.Discard), requestIDHandler{got: &got})

	w := request(servers.API, http.MethodGet, "/api/health", http.Header{echo.HeaderXRequestID: {"abc-123"}})

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "abc-123", got)
}

func TestNew_FailureStatus(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	servers := transport.New(logging.New(&logs), api.Handler{})
	servers.Internal.GET("/unavailable", func(c *echo.Context) error {
		return c.NoContent(http.StatusServiceUnavailable)
	})

	request(servers.Internal, http.MethodGet, "/unavailable", nil)

	var line map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
	assert.Equal(t, "ERROR", line["level"])
	assert.Equal(t, "/unavailable", line[logging.KeyPath])
}

func TestMetricsHandler_GatherError(t *testing.T) {
	t.Parallel()

	registry := prometheus.NewRegistry()
	registry.MustRegister(failingCollector{desc: prometheus.NewDesc("failing", "Always fails.", nil, nil)})
	var logs bytes.Buffer

	w := request(transport.MetricsHandler(logging.New(&logs), registry), http.MethodGet, "/metrics", nil)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), secret)
	assert.Contains(t, logs.String(), secret)
}

func TestNew_BodyLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		size    int
		chunked bool
		status  int
	}{
		{name: "at the limit", size: bodyLimit, status: http.StatusOK},
		{name: "declared length", size: bodyLimit + 1, status: http.StatusRequestEntityTooLarge},
		{name: "unknown length", size: bodyLimit + 1, chunked: true, status: http.StatusRequestEntityTooLarge},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			servers := transport.New(logging.New(io.Discard), api.Handler{})
			servers.API.POST("/body", func(c *echo.Context) error {
				if _, err := io.ReadAll(c.Request().Body); err != nil {
					return err
				}
				return c.NoContent(http.StatusOK)
			})
			r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/body",
				strings.NewReader(strings.Repeat("a", tc.size)))
			if tc.chunked {
				r.ContentLength = -1
			}
			w := httptest.NewRecorder()

			servers.API.ServeHTTP(w, r)

			assert.Equal(t, tc.status, w.Code)
		})
	}
}

func TestNew_BodyWhichArrivesTooSlowly(t *testing.T) {
	t.Parallel()

	server := httptest.NewUnstartedServer(transport.New(logging.New(io.Discard), api.Handler{}).API)
	server.Config.ReadTimeout = 200 * time.Millisecond
	server.Start()
	t.Cleanup(server.Close)
	conn, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", server.Listener.Addr().String())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))

	// the rest of the declared length never follows
	_, err = io.WriteString(conn, "POST /api/imports HTTP/1.1\r\nHost: example.test\r\n"+
		"Content-Type: application/json\r\nContent-Length: 100\r\n\r\n{")
	require.NoError(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	assert.Equal(t, http.StatusRequestTimeout, resp.StatusCode)
	assert.JSONEq(t, `{"message":"Request Timeout","code":"request_timeout"}`, string(body))
}

func TestServers_Serve(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})
	public, internal := listen(t), listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- servers.Serve(ctx, public, internal) }()

	for _, url := range []string{
		"http://" + public.Addr().String() + "/api/health",
		"http://" + internal.Addr().String() + "/healthz",
	} {
		status, err := get(url)
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, status, url)
	}

	cancel()
	require.NoError(t, wait(t, done))
}

func TestServers_Serve_ListenerFailure(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})
	public, internal := listen(t), listen(t)
	done := make(chan error, 1)
	go func() { done <- servers.Serve(context.Background(), public, internal) }()

	url := "http://" + internal.Addr().String() + "/healthz"
	_, err := get(url)
	require.NoError(t, err)
	require.NoError(t, public.Close())

	require.ErrorIs(t, wait(t, done), net.ErrClosed)
	_, err = (&net.Dialer{}).DialContext(context.Background(), "tcp", internal.Addr().String())
	assert.Error(t, err, "the internal listener still accepts connections")
}

func TestServers_Serve_Drain(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})
	started, release := make(chan struct{}), make(chan struct{})
	servers.API.GET("/slow", func(c *echo.Context) error {
		close(started)
		<-release
		return c.NoContent(http.StatusOK)
	})
	public, internal := listen(t), listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- servers.Serve(ctx, public, internal) }()

	var status int
	response := make(chan error, 1)
	go func() {
		var err error
		status, err = get("http://" + public.Addr().String() + "/slow")
		response <- err
	}()
	<-started
	cancel()

	// the shutdown has begun once the listener refuses connections
	deadline := time.Now().Add(5 * time.Second)
	for {
		connection, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", public.Addr().String())
		if err != nil {
			break
		}
		_ = connection.Close()
		if time.Now().After(deadline) {
			require.FailNow(t, "the listener still accepts connections")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-done:
		require.FailNow(t, "shut down with a running request", "error: %v", err)
	default:
	}
	close(release)

	require.NoError(t, <-response)
	assert.Equal(t, http.StatusOK, status)
	require.NoError(t, wait(t, done))
}

func TestNew_InternalStatus(t *testing.T) {
	t.Parallel()

	t.Run("default missing seed status", func(t *testing.T) {
		t.Parallel()

		servers := transport.New(logging.New(io.Discard), api.Handler{})
		w := request(servers.Internal, http.MethodGet, "/status", nil)
		assert.Equal(t, http.StatusOK, w.Code)
		var body api.SystemStatusResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, "seed", body.Seed.Source)
		assert.Equal(t, api.SourceHealthStatusMissing, body.Seed.Status)
		assert.True(t, body.Seed.Expired)
	})

	t.Run("custom status callback ok", func(t *testing.T) {
		t.Parallel()

		edition := "261225-dev-r3"
		servers := transport.New(
			logging.New(io.Discard),
			api.Handler{},
			transport.WithStatusFunc(func(context.Context) (api.SystemStatusResponse, error) {
				return api.SystemStatusResponse{
					Seed: api.SourceStatus{
						Source:  "seed",
						Enabled: true,
						Mode:    api.Manual,
						Status:  api.SourceHealthStatusOk,
						Edition: &edition,
						Expired: false,
					},
				}, nil
			}),
		)
		w := request(servers.Internal, http.MethodGet, "/status", nil)
		assert.Equal(t, http.StatusOK, w.Code)
		var body api.SystemStatusResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, api.SourceHealthStatusOk, body.Seed.Status)
		require.NotNil(t, body.Seed.Edition)
		assert.Equal(t, "261225-dev-r3", *body.Seed.Edition)
	})

	t.Run("status callback error returns 503 without leaking details", func(t *testing.T) {
		t.Parallel()

		var logs bytes.Buffer
		servers := transport.New(
			logging.New(&logs),
			api.Handler{},
			transport.WithStatusFunc(func(context.Context) (api.SystemStatusResponse, error) {
				return api.SystemStatusResponse{}, errSecret
			}),
		)
		w := request(servers.Internal, http.MethodGet, "/status", nil)
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		assert.JSONEq(t, `{"message":"Service Unavailable"}`, w.Body.String())
		assert.NotContains(t, w.Body.String(), secret)
		assert.Contains(t, logs.String(), secret)
	})
}

func TestNew_WithAuthAndMetrics(t *testing.T) {
	t.Parallel()

	registry := prometheus.NewRegistry()
	authSvc := auth.NewService(
		auth.Config{AuthRateLimit: 10},
		auth.NewPGStore(nil),
		logging.New(io.Discard),
		registry,
	)
	servers := transport.New(
		logging.New(io.Discard),
		api.Handler{},
		transport.WithAuth(authSvc),
		transport.WithRegistry(registry),
	)

	// /api/health stays public
	healthResp := request(servers.API, http.MethodGet, "/api/health", nil)
	assert.Equal(t, http.StatusOK, healthResp.Code)

	// /api/me requires session cookie and sets Cache-Control: no-store
	meResp := request(servers.API, http.MethodGet, "/api/me", nil)
	assert.Equal(t, http.StatusUnauthorized, meResp.Code)
	assert.Equal(t, "no-store", meResp.Header().Get("Cache-Control"))

	// /metrics exposes both HTTP and auth metrics
	metricsBody := request(servers.Internal, http.MethodGet, "/metrics", nil).Body.String()
	assert.Contains(t, metricsBody, `auth_session_rejections_total{reason="missing"} 1`)
}

func TestNew_AuthLogoutRateLimitedBeforeAuthAndNoStore(t *testing.T) {
	t.Parallel()

	registry := prometheus.NewRegistry()
	authSvc := auth.NewService(
		auth.Config{AuthRateLimit: 2},
		auth.NewPGStore(nil),
		logging.New(io.Discard),
		registry,
	)
	servers := transport.New(
		logging.New(io.Discard),
		api.Handler{},
		transport.WithAuth(authSvc),
		transport.WithRegistry(registry),
	)

	// first two unauthenticated requests reach auth middleware (401) and still receive Cache-Control: no-store
	for range 2 {
		w := request(servers.API, http.MethodPost, "/api/auth/logout", nil)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}

	// third request hits rate limiter before touching auth/session store and receives 429 with Cache-Control: no-store
	limited := request(servers.API, http.MethodPost, "/api/auth/logout", nil)
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.Equal(t, "no-store", limited.Header().Get("Cache-Control"))
	assert.NotEmpty(t, limited.Header().Get("Retry-After"))
}

func TestNew_SecurityHeaders(t *testing.T) {
	t.Parallel()

	authSvc := auth.NewService(
		auth.Config{AuthRateLimit: 10},
		auth.NewPGStore(nil),
		logging.New(io.Discard),
		prometheus.NewRegistry(),
	)
	servers := transport.New(
		logging.New(io.Discard),
		api.Handler{},
		transport.WithAuth(authSvc),
	)

	for _, path := range []string{"/api/health", "/api/auth/login"} {
		w := request(servers.API, http.MethodGet, path, nil)
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"), path)
		assert.Equal(t, "DENY", w.Header().Get("X-Frame-Options"), path)
		assert.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"), path)
		assert.Equal(t, "default-src 'none'; frame-ancestors 'none'", w.Header().Get("Content-Security-Policy"), path)
	}
}

func TestNew_AboutNeedsNoSessionAndNoDatabase(t *testing.T) {
	t.Parallel()

	authSvc := auth.NewService(
		auth.Config{AuthRateLimit: 100},
		auth.NewPGStore(nil),
		logging.New(io.Discard),
		prometheus.NewRegistry(),
	)

	for name, tc := range map[string]struct {
		text string
		want string
	}{
		"without text":     {text: "", want: `{"operator_text":null}`},
		"markup and lines": {text: "Run by the test club.\n<b>Second line</b>", want: `{"operator_text":"Run by the test club.\n<b>Second line</b>"}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			servers := transport.New(
				logging.New(io.Discard),
				api.NewHandler(nil, logging.New(io.Discard)).WithOperatorText(tc.text),
				transport.WithAuth(authSvc),
			)
			w := request(servers.API, http.MethodGet, "/api/about", nil)
			assert.Equal(t, http.StatusOK, w.Code)
			assert.JSONEq(t, tc.want, w.Body.String())
			assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		})
	}
}

func TestNew_DefaultDenyRouteCoverage(t *testing.T) {
	t.Parallel()

	authSvc := auth.NewService(
		auth.Config{AuthRateLimit: 100},
		auth.NewPGStore(nil),
		logging.New(io.Discard),
		prometheus.NewRegistry(),
	)
	servers := transport.New(
		logging.New(io.Discard),
		api.Handler{},
		transport.WithAuth(authSvc),
	)

	publicRoutes := map[string]bool{
		"GET /api/about":         true,
		"GET /api/health":        true,
		"GET /api/auth/login":    true,
		"GET /api/auth/callback": true,
	}

	routes := servers.API.Router().Routes()
	checked := 0
	for _, rt := range routes {
		if !strings.HasPrefix(rt.Path, "/api/") {
			continue
		}
		key := rt.Method + " " + rt.Path
		if publicRoutes[key] {
			continue
		}
		checked++
		concretePath := strings.NewReplacer(
			":id", "0194b8c0-0000-7000-8000-000000000001",
			":rev", "1",
			":icao", "LZZ1",
		).Replace(rt.Path)
		w := request(servers.API, rt.Method, concretePath, nil)
		assert.Equal(t, http.StatusUnauthorized, w.Code, "route %s must fail closed with 401", key)
	}
	assert.GreaterOrEqual(t, checked, 20, "expected at least 20 protected /api/* routes")

	// non-/api/ routes added on the API listener also fail closed
	servers.API.GET("/extra", func(c *echo.Context) error {
		return c.NoContent(http.StatusOK)
	})
	extraResp := request(servers.API, http.MethodGet, "/extra", nil)
	assert.Equal(t, http.StatusUnauthorized, extraResp.Code)
}

func TestNew_StrictJSONValidationAndImportBodyLimit(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})

	t.Run("PUT /api/profiles/minima missing temp_dewpoint_spread_green_min_c returns 422", func(t *testing.T) {
		t.Parallel()

		body := `{
			"base_rev_no": 1,
			"personal_minima": {
				"ceiling_aal_green_min_ft": 2500,
				"visibility_green_min_km": 8,
				"crosswind_green_max_kt": 10,
				"tailwind_green_max_kt": 5,
				"surface_wind_green_max_kt": 15,
				"gust_spread_green_max_kt": 10
			},
			"fuel_margins": {"contingency_pct": 5, "extra_margin_min": 0, "final_reserve_min": 30}
		}`
		r := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/profiles/minima",
			strings.NewReader(body))
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
		assert.Contains(t, w.Body.String(), "temp_dewpoint_spread_green_min_c")
	})

	t.Run("PUT /api/profiles/minima unknown key returns 422", func(t *testing.T) {
		t.Parallel()

		body := `{
			"base_rev_no": 1,
			"extra_key": 123,
			"personal_minima": {
				"ceiling_aal_green_min_ft": 2500,
				"visibility_green_min_km": 8,
				"crosswind_green_max_kt": 10,
				"tailwind_green_max_kt": 5,
				"surface_wind_green_max_kt": 15,
				"gust_spread_green_max_kt": 10,
				"temp_dewpoint_spread_green_min_c": 3
			},
			"fuel_margins": {"contingency_pct": 5, "extra_margin_min": 0, "final_reserve_min": 30}
		}`
		r := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/profiles/minima",
			strings.NewReader(body))
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
		assert.Contains(t, w.Body.String(), "unknown_field")
	})

	t.Run("POST /api/aircraft/types with only crosswind 99 returns 422", func(t *testing.T) {
		t.Parallel()

		body := `{"code":"TST","name":"Test","data":{"limitations":{"max_demonstrated_crosswind_kt":99}}}`
		r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/aircraft/types",
			strings.NewReader(body))
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
		assert.Contains(t, w.Body.String(), "missing_required_field")
	})

	t.Run("POST /api/aircraft/types with flat root alias returns 422", func(t *testing.T) {
		t.Parallel()

		body := `{"code":"TST","name":"Test","data":{"max_demo_crosswind_kt":15,"mtow_kg":1150}}`
		r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/aircraft/types",
			strings.NewReader(body))
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
		assert.Contains(t, w.Body.String(), "unknown_field")
	})

	t.Run("POST /api/aircraft/registrations with active string false returns 422", func(t *testing.T) {
		t.Parallel()

		body := `{"registration":"OE-TST","type_id":"0194b8c0-0000-7000-8000-000000000001","active":"false","data":{"weight_and_balance":{"empty_mass_kg":700,"empty_arm_m":2.1}}}`
		r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/aircraft/registrations",
			strings.NewReader(body))
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
		assert.Contains(t, w.Body.String(), "invalid_field_type")
	})

	t.Run("PATCH /api/settings top-level null or array returns 400", func(t *testing.T) {
		t.Parallel()

		for _, payload := range []string{"null", "  null\n", "[]"} {
			r := httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/api/settings",
				strings.NewReader(payload))
			r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			w := httptest.NewRecorder()
			servers.API.ServeHTTP(w, r)
			assert.Equal(t, http.StatusBadRequest, w.Code, "payload %q", payload)
			assert.JSONEq(t, `{"message":"Bad Request"}`, w.Body.String(), "payload %q", payload)
		}
	})

	t.Run("POST /api/imports allows 1.5 MiB JSON body and rejects > 2 MiB with 413", func(t *testing.T) {
		t.Parallel()

		within := `{"kind":"pilot","document":"` + strings.Repeat("a", 1500<<10) + `"}`
		r1 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/imports",
			strings.NewReader(within))
		r1.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		w1 := httptest.NewRecorder()
		servers.API.ServeHTTP(w1, r1)
		// without auth wrapper, handler itself checks session and returns 401 (proving body limit allowed it through)
		assert.Equal(t, http.StatusUnauthorized, w1.Code)

		tooBig := `{"kind":"pilot","document":"` + strings.Repeat("a", 2100<<10) + `"}`
		r2 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/imports",
			strings.NewReader(tooBig))
		r2.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		w2 := httptest.NewRecorder()
		servers.API.ServeHTTP(w2, r2)
		assert.Equal(t, http.StatusRequestEntityTooLarge, w2.Code)
	})

	t.Run("POST /api/flights allows the two files of a route", func(t *testing.T) {
		t.Parallel()

		body := `{"flightplan_xml":"` + strings.Repeat("a", 4<<20) + `","etd_utc":"2026-12-26T10:00:00Z"}`
		r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/flights",
			strings.NewReader(body))
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("a declared length above the limit is refused before the body is read", func(t *testing.T) {
		t.Parallel()

		for _, path := range []string{"/api/imports", "/api/routes/preview", "/api/flights"} {
			body := strings.NewReader("{}")
			r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, body)
			r.ContentLength = 100 << 20
			r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			w := httptest.NewRecorder()
			servers.API.ServeHTTP(w, r)
			assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code, path)
			assert.Equal(t, 2, body.Len(), path)
		}
	})

	t.Run("a method which is not allowed has the usual limit", func(t *testing.T) {
		t.Parallel()

		for _, path := range []string{"/api/imports", "/api/routes/preview", "/api/flights"} {
			r := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, path,
				strings.NewReader(strings.Repeat(" ", bodyLimit+1)))
			r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			w := httptest.NewRecorder()
			servers.API.ServeHTTP(w, r)
			assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code, path)
		}
	})
}

func TestNew_UnsupportedMediaType(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})

	t.Run("PUT /api/profiles/minima with application/xml returns 415", func(t *testing.T) {
		t.Parallel()

		r := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/profiles/minima",
			strings.NewReader("<minima/>"))
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationXML)
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnsupportedMediaType, w.Code)
		assert.JSONEq(t, `{"message":"Unsupported Media Type"}`, w.Body.String())
	})

	t.Run("POST /api/imports with application/xml returns 415", func(t *testing.T) {
		t.Parallel()

		r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/imports",
			strings.NewReader("<import/>"))
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationXML)
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnsupportedMediaType, w.Code)
		assert.JSONEq(t, `{"message":"Unsupported Media Type"}`, w.Body.String())
	})

	t.Run("POST /api/imports with non-empty body and missing Content-Type returns 415", func(t *testing.T) {
		t.Parallel()

		r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/imports",
			strings.NewReader(`{"kind":"pilot","document":"x"}`))
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnsupportedMediaType, w.Code)
		assert.JSONEq(t, `{"message":"Unsupported Media Type"}`, w.Body.String())
	})

	t.Run("POST /api/imports with application/json; charset=utf-8 passes content-type check", func(t *testing.T) {
		t.Parallel()

		r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/imports",
			strings.NewReader(`{"kind":"pilot","document":"format_version: 1\nkind: pilot\n"}`))
		r.Header.Set(echo.HeaderContentType, "application/json; charset=utf-8")
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		// without auth wrapper, handler runs and returns 401 (proving middleware accepted the media type)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("bodyless POST without Content-Type passes content-type check", func(t *testing.T) {
		t.Parallel()

		r := httptest.NewRequestWithContext(
			context.Background(),
			http.MethodPost,
			"/api/aircraft/types/0194b8c0-0000-7000-8000-000000000001/revisions/1/confirm",
			nil,
		)
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		// handler runs and returns 401 (not 415)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})
}

// clientIP returns the client address the server takes for a request of the peer with the forwarded address.
func clientIP(servers *transport.Servers, peer string, forwarded string) string {
	var got string
	servers.API.GET("/ip", func(c *echo.Context) error {
		got = c.RealIP()
		return c.NoContent(http.StatusOK)
	})
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/ip", nil)
	r.RemoteAddr = net.JoinHostPort(peer, "54321")
	r.Header.Set("X-Forwarded-For", forwarded)
	servers.API.ServeHTTP(httptest.NewRecorder(), r)
	return got
}

func TestNew_TrustsOnlyLoopbackProxiesByDefault(t *testing.T) {
	t.Parallel()

	const forwarded = "203.0.113.7"
	tests := []struct {
		peer string
		want string
	}{
		{peer: "127.0.0.1", want: forwarded},
		{peer: "::1", want: forwarded},
		{peer: "198.51.100.20", want: "198.51.100.20"},
		{peer: "10.42.0.5", want: "10.42.0.5"},
		{peer: "169.254.0.5", want: "169.254.0.5"},
		{peer: "fd00::5", want: "fd00::5"},
	}
	for _, tc := range tests {
		t.Run(tc.peer, func(t *testing.T) {
			t.Parallel()

			servers := transport.New(logging.New(io.Discard), api.Handler{})

			assert.Equal(t, tc.want, clientIP(servers, tc.peer, forwarded))
		})
	}
}

func TestNew_WithTrustedProxies(t *testing.T) {
	t.Parallel()

	_, private, err := net.ParseCIDR("10.42.0.0/16")
	require.NoError(t, err)
	const forwarded = "203.0.113.7"
	tests := []struct {
		peer string
		want string
	}{
		{peer: "10.42.0.5", want: forwarded},
		{peer: "::ffff:10.42.0.5", want: forwarded},
		{peer: "10.43.0.5", want: "10.43.0.5"},
		// the list replaces the default
		{peer: "127.0.0.1", want: "127.0.0.1"},
	}
	for _, tc := range tests {
		t.Run(tc.peer, func(t *testing.T) {
			t.Parallel()

			servers := transport.New(logging.New(io.Discard), api.Handler{},
				transport.WithTrustedProxies([]*net.IPNet{private}))

			assert.Equal(t, tc.want, clientIP(servers, tc.peer, forwarded))
		})
	}
}

func TestNew_CacheControlDefault(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})

	for _, tc := range []struct{ method, path string }{
		{method: http.MethodGet, path: "/api/health"},
		{method: http.MethodGet, path: "/api/flights/unknown/path"},
		{method: http.MethodPost, path: "/api/health"},
		{method: http.MethodGet, path: "/api"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			t.Parallel()

			w := request(servers.API, tc.method, tc.path, nil)

			assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		})
	}
}

type countingReader struct{ reads *int }

func (r countingReader) Read([]byte) (int, error) {
	*r.reads++
	return 0, io.EOF
}

func TestNew_UnroutedRequestsSkipBodyChecks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		method string
		path   string
		status int
	}{
		{name: "unknown path", method: http.MethodPost, path: "/api/nope", status: http.StatusNotFound},
		{name: "wrong method", method: http.MethodPost, path: "/api/health", status: http.StatusMethodNotAllowed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			servers := transport.New(logging.New(io.Discard), api.Handler{})
			for _, contentType := range []string{"", echo.MIMEApplicationJSON} {
				reads := 0
				r := httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, countingReader{&reads})
				r.ContentLength = -1
				if contentType != "" {
					r.Header.Set(echo.HeaderContentType, contentType)
				}
				w := httptest.NewRecorder()

				servers.API.ServeHTTP(w, r)

				assert.Equal(t, tc.status, w.Code, contentType)
				assert.Zero(t, reads, contentType)
			}

			// the checks of the URL and of the declared size stay
			w := request(servers.API, tc.method, tc.path+"?q=%00", nil)
			assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
			large := httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, nil)
			large.ContentLength = bodyLimit + 1
			w = httptest.NewRecorder()
			servers.API.ServeHTTP(w, large)
			assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
		})
	}
}

func TestNew_RejectsNULBytes(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})
	var echoedBody string
	servers.API.POST("/api/echo-test", func(c *echo.Context) error {
		raw, err := io.ReadAll(c.Request().Body)
		if err != nil {
			return err
		}
		echoedBody = string(raw)
		return c.NoContent(http.StatusOK)
	})

	rejectCases := []struct {
		name   string
		method string
		target string
		body   string
	}{
		{
			name:   "PATCH /api/settings display_name with JSON escaped NUL",
			method: http.MethodPatch,
			target: "/api/settings",
			body:   `{"display_name":"Pilot\u0000Name"}`,
		},
		{
			name:   "PATCH /api/settings etd_default_rule with JSON escaped NUL",
			method: http.MethodPatch,
			target: "/api/settings",
			body:   `{"etd_default_rule":"next_hour\u0000"}`,
		},
		{
			name:   "POST /api/aircraft/types name with JSON escaped NUL",
			method: http.MethodPost,
			target: "/api/aircraft/types",
			body:   `{"code":"TST","name":"Type\u0000One","data":{"limitations":{"max_demonstrated_crosswind_kt":15,"mtow_kg":1150},"fuel":{"total_l":180,"unusable_l":8,"usable_l":172},"cruise_default":{"tas_kt":110,"fuel_flow_l_h":34}}}`,
		},
		{
			name:   "POST /api/aircraft/types engine_model with JSON escaped NUL",
			method: http.MethodPost,
			target: "/api/aircraft/types",
			body:   `{"code":"TST","name":"Type One","data":{"identity":{"engine_model":"O-360\u0000A4M"},"limitations":{"max_demonstrated_crosswind_kt":15,"mtow_kg":1150},"fuel":{"total_l":180,"unusable_l":8,"usable_l":172},"cruise_default":{"tas_kt":110,"fuel_flow_l_h":34}}}`,
		},
		{
			name:   "POST body with uppercase JSON NUL escape",
			method: http.MethodPatch,
			target: "/api/settings",
			body:   `{"display_name":"Pilot\U0000Name"}`,
		},
		{
			name:   "POST body with three backslashes before u0000",
			method: http.MethodPatch,
			target: "/api/settings",
			body:   `{"display_name":"Pilot\\\u0000Name"}`,
		},
		{
			name:   "POST body with raw NUL byte",
			method: http.MethodPatch,
			target: "/api/settings",
			body:   "{\"display_name\":\"Pilot\x00Name\"}",
		},
		{
			name:   "GET /api/aerodromes query percent-encoded NUL",
			method: http.MethodGet,
			target: "/api/aerodromes?q=%00",
		},
		{
			name:   "GET /api/aerodromes path percent-encoded NUL",
			method: http.MethodGet,
			target: "/api/aerodromes/LZ%00",
		},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var bodyReader io.Reader
			if tc.body != "" {
				bodyReader = strings.NewReader(tc.body)
			}
			r := httptest.NewRequestWithContext(context.Background(), tc.method, tc.target, bodyReader)
			if tc.body != "" {
				r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			}
			w := httptest.NewRecorder()

			servers.API.ServeHTTP(w, r)

			assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
			var errResp api.ValidationError
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
			assert.Equal(t, http.StatusText(http.StatusUnprocessableEntity), errResp.Message)
			require.NotEmpty(t, errResp.Messages)
			assert.Equal(t, "invalid_nul_byte", errResp.Messages[0].Code)
		})
	}

	t.Run("escaped literal backslash before u0000 is allowed and body preserved", func(t *testing.T) {
		payload := `{"display_name":"literal \\u0000 text"}`
		r := httptest.NewRequestWithContext(
			context.Background(),
			http.MethodPost,
			"/api/echo-test",
			strings.NewReader(payload),
		)
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		w := httptest.NewRecorder()

		servers.API.ServeHTTP(w, r)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, payload, echoedBody)
	})
}

type failingReader struct {
	err error
}

func (f failingReader) Read([]byte) (int, error) {
	return 0, f.err
}

func TestNew_BodylessAndBrokenBodies(t *testing.T) {
	t.Parallel()

	t.Run("GET /api/health ignores broken request body and returns 200", func(t *testing.T) {
		t.Parallel()

		servers := transport.New(logging.New(io.Discard), api.Handler{})
		r := httptest.NewRequestWithContext(
			context.Background(),
			http.MethodGet,
			"/api/health",
			io.NopCloser(failingReader{err: io.ErrUnexpectedEOF}),
		)
		r.ContentLength = -1
		w := httptest.NewRecorder()

		servers.API.ServeHTTP(w, r)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `{"status":"ok"}`, w.Body.String())
	})

	t.Run("POST with broken body returns 400 Bad Request without error log", func(t *testing.T) {
		t.Parallel()

		var logs bytes.Buffer
		servers := transport.New(logging.New(&logs), api.Handler{})
		r := httptest.NewRequestWithContext(
			context.Background(),
			http.MethodPost,
			"/api/flights",
			io.NopCloser(failingReader{err: io.ErrUnexpectedEOF}),
		)
		r.ContentLength = -1
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		w := httptest.NewRecorder()

		servers.API.ServeHTTP(w, r)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.JSONEq(t, `{"message":"Bad Request"}`, w.Body.String())
		assert.NotContains(t, logs.String(), `"level":"ERROR"`)
	})
}

func TestNew_RejectsInvalidUTF8(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})

	cases := []struct {
		name   string
		method string
		target string
		body   []byte
	}{
		{
			name:   "GET /api/aerodromes query invalid UTF-8",
			method: http.MethodGet,
			target: "/api/aerodromes?q=%ff",
		},
		{
			name:   "GET /api/aerodromes path invalid UTF-8",
			method: http.MethodGet,
			target: "/api/aerodromes/%ff",
		},
		{
			name:   "PATCH /api/settings body invalid UTF-8",
			method: http.MethodPatch,
			target: "/api/settings",
			body:   []byte("{\"display_name\":\"bad\xffbyte\"}"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var bodyReader io.Reader
			if len(tc.body) > 0 {
				bodyReader = bytes.NewReader(tc.body)
			}
			r := httptest.NewRequestWithContext(context.Background(), tc.method, tc.target, bodyReader)
			if len(tc.body) > 0 {
				r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			}
			w := httptest.NewRecorder()

			servers.API.ServeHTTP(w, r)

			assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
			var errResp api.ValidationError
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
			assert.Equal(t, http.StatusText(http.StatusUnprocessableEntity), errResp.Message)
			require.NotEmpty(t, errResp.Messages)
			assert.Equal(t, "invalid_utf8", errResp.Messages[0].Code)
		})
	}
}

func TestNew_ImportsMiddleware422MatchesImportResponseSchema(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})

	cases := []struct {
		name     string
		body     []byte
		wantCode string
		wantKind string
	}{
		{
			name: "NUL escape in POST /api/imports body with registration kind",
			body: []byte(
				`{"kind":"registration","document":"format_version: 1\nkind: registration\nregistration: OE-\u0000"}`,
			),
			wantCode: "invalid_nul_byte",
			wantKind: string(api.Registration),
		},
		{
			name:     "invalid UTF-8 in POST /api/imports body with minima kind",
			body:     []byte("{\"kind\":\"minima\",\"document\":\"format_version: 1\\nkind: minima\\n\xff\"}"),
			wantCode: "invalid_utf8",
			wantKind: string(api.Minima),
		},
		{
			name:     "missing kind in rejected POST /api/imports does not fabricate pilot or nil UUID",
			body:     []byte(`{"document":"format_version: 1\n\u0000"}`),
			wantCode: "invalid_nul_byte",
			wantKind: "",
		},
		{
			name:     "bogus kind in rejected POST /api/imports does not fabricate pilot or nil UUID",
			body:     []byte(`{"kind":"bogus","document":"format_version: 1\n\u0000"}`),
			wantCode: "invalid_nul_byte",
			wantKind: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := httptest.NewRequestWithContext(
				context.Background(),
				http.MethodPost,
				"/api/imports",
				bytes.NewReader(tc.body),
			)
			r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			w := httptest.NewRecorder()

			servers.API.ServeHTTP(w, r)

			assert.Equal(t, http.StatusUnprocessableEntity, w.Code)

			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Nil(t, raw["import_id"], "middleware-rejected import must not emit a fabricated import_id")
			if tc.wantKind == "" {
				assert.Nil(t, raw["kind"], "missing or unknown kind must not fabricate pilot")
			} else {
				assert.Equal(t, tc.wantKind, raw["kind"])
			}
			assert.Contains(t, raw, "result")
			assert.Contains(t, raw, "file_sha256")
			assert.Contains(t, raw, "messages")
			assert.Contains(t, raw, "diff_from_previous")

			var resp api.ImportResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, api.ImportResultRejected, resp.Result)
			assert.Len(t, resp.FileSha256, 64)
			assert.NotNil(t, resp.DiffFromPrevious)
			assert.Empty(t, resp.DiffFromPrevious)
			require.NotEmpty(t, resp.Messages)
			assert.Equal(t, tc.wantCode, resp.Messages[0].Code)
		})
	}
}

func TestNew_RejectsJSONLoneSurrogates(t *testing.T) {
	t.Parallel()

	servers := transport.New(logging.New(io.Discard), api.Handler{})

	rejectCases := []struct {
		name string
		body string
	}{
		{name: "lone high surrogate d800", body: `{"display_name":"bad\ud800"}`},
		{name: "lone high surrogate dbff", body: `{"display_name":"bad\udbff"}`},
		{name: "lone low surrogate dc00", body: `{"display_name":"bad\udc00"}`},
		{name: "lone low surrogate dfff", body: `{"display_name":"bad\udfff"}`},
		{name: "reversed surrogate pair dc00 d800", body: `{"display_name":"bad\udc00\ud800"}`},
		{name: "odd backslash run before lone surrogate", body: `{"display_name":"bad\\\ud800"}`},
		{name: "high followed by high then low", body: `{"display_name":"bad\ud83d\ud83d\ude00"}`},
		{name: "valid pair followed by lone low", body: `{"display_name":"ok\ud83d\ude00\udc00"}`},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := httptest.NewRequestWithContext(
				context.Background(),
				http.MethodPatch,
				"/api/settings",
				strings.NewReader(tc.body),
			)
			r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			w := httptest.NewRecorder()

			servers.API.ServeHTTP(w, r)

			assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
			var errResp api.ValidationError
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
			require.NotEmpty(t, errResp.Messages)
			assert.Equal(t, "invalid_utf8", errResp.Messages[0].Code)
			assert.Contains(t, errResp.Messages[0].Message, "unpaired UTF-16 surrogates")
		})
	}

	allowCases := []struct {
		name string
		body string
	}{
		{name: "valid surrogate pair lowercase", body: `{"display_name":"ok\ud83d\ude00"}`},
		{name: "valid surrogate pair uppercase", body: `{"display_name":"ok\uD83D\uDE00"}`},
		{name: "escaped literal backslash u d800", body: `{"display_name":"ok\\ud800"}`},
	}

	for _, tc := range allowCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := httptest.NewRequestWithContext(
				context.Background(),
				http.MethodPatch,
				"/api/settings",
				strings.NewReader(tc.body),
			)
			r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			w := httptest.NewRecorder()

			servers.API.ServeHTTP(w, r)

			assert.NotEqual(t, http.StatusUnprocessableEntity, w.Code)
		})
	}
}

func TestTimeoutConstants(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 60*time.Second, transport.WriteTimeout)
	assert.Equal(t, 65*time.Second, transport.ShutdownTimeout)
	assert.Greater(t, transport.ShutdownTimeout, transport.WriteTimeout)
}
