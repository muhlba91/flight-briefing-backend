package transport_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/transport"
)

const (
	secret    = "internal detail"
	bodyLimit = 1 << 20
)

var errSecret = errors.New(secret)

type failingHandler struct{}

func (failingHandler) GetHealth(context.Context, api.GetHealthRequestObject) (api.GetHealthResponseObject, error) {
	return nil, errSecret
}

type requestIDHandler struct{ got *string }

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
		name   string
		method string
		path   string
		status int
		logged bool
	}{
		{name: "handler error", method: http.MethodGet, path: "/api/health", status: 500, logged: true},
		{name: "panic", method: http.MethodGet, path: "/panic", status: 500, logged: true},
		{name: "http error", method: http.MethodGet, path: "/http-error", status: 400, logged: true},
		{name: "unknown path", method: http.MethodGet, path: "/nope", status: 404},
		{name: "wrong method", method: http.MethodPost, path: "/api/health", status: 405},
		{name: "metrics are internal", method: http.MethodGet, path: "/metrics", status: 404},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			servers := transport.New(logging.New(&logs), failingHandler{})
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
			if tc.logged {
				assert.Contains(t, logs.String(), secret)
			}
		})
	}
}

func TestNew_RequestLog(t *testing.T) {
	t.Parallel()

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
			servers := transport.New(logging.New(&logs), api.Handler{})

			w := request(servers.API, http.MethodGet, "/api/health?token=x",
				http.Header{echo.HeaderXRequestID: {tc.id}})

			id := w.Header().Get(echo.HeaderXRequestID)
			assert.NotEmpty(t, id)
			assert.Equal(t, tc.kept, id == tc.id, "request id %q", id)
			var line map[string]any
			require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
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
