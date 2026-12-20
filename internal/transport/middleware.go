package transport

import (
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"strings"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

// requestID keeps a well-formed request ID of the client, generates one otherwise and adds it to the
// request context.
func requestID() echo.MiddlewareFunc {
	valid := regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	next := middleware.RequestIDWithConfig(middleware.RequestIDConfig{
		RequestIDHandler: func(c *echo.Context, id string) {
			request := c.Request()
			c.SetRequest(request.WithContext(logging.WithRequestID(request.Context(), id)))
		},
	})

	return func(handler echo.HandlerFunc) echo.HandlerFunc {
		wrapped := next(handler)

		return func(c *echo.Context) error {
			header := c.Request().Header
			if !valid.MatchString(header.Get(echo.HeaderXRequestID)) {
				header.Del(echo.HeaderXRequestID)
			}
			return wrapped(c)
		}
	}
}

// requestLogger logs one line per request, without the query string. With failuresOnly it logs
// failed requests only (an error or a status of 500 or above), which keeps probes and scrapes out of the log.
func requestLogger(logger *slog.Logger, failuresOnly bool) echo.MiddlewareFunc {
	return middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		HandleError:  true,
		LogLatency:   true,
		LogMethod:    true,
		LogURIPath:   true,
		LogRoutePath: true,
		LogRequestID: true,
		LogStatus:    true,
		LogValuesFunc: func(c *echo.Context, v middleware.RequestLoggerValues) error {
			failed := v.Status >= http.StatusInternalServerError
			if failuresOnly && v.Error == nil && !failed {
				return nil
			}
			level := slog.LevelInfo
			attributes := []slog.Attr{
				slog.String(logging.KeyRequestID, v.RequestID),
				slog.String(logging.KeyMethod, v.Method),
				slog.String(logging.KeyPath, v.URIPath),
				slog.String(logging.KeyRoute, v.RoutePath),
				slog.Int(logging.KeyStatus, v.Status),
				slog.Duration(logging.KeyLatency, v.Latency),
			}
			if v.Error != nil {
				attributes = append(attributes, slog.Any(logging.KeyError, v.Error))
			}
			if failed {
				level = slog.LevelError
			}
			logger.LogAttrs(c.Request().Context(), level, "request", attributes...)
			return nil
		},
	})
}

// requireJSONContentType rejects non-JSON Content-Type headers on /api/* and non-empty
// POST/PUT/PATCH bodies that omit Content-Type with 415 Unsupported Media Type before Echo's binder runs.
func requireJSONContentType() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			req := c.Request()
			if !strings.HasPrefix(req.URL.Path, "/api/") {
				return next(c)
			}
			ct := strings.TrimSpace(req.Header.Get(echo.HeaderContentType))
			if ct != "" {
				mediaType, _, err := mime.ParseMediaType(ct)
				if err != nil || mediaType != echo.MIMEApplicationJSON {
					return echo.NewHTTPError(
						http.StatusUnsupportedMediaType,
						http.StatusText(http.StatusUnsupportedMediaType),
					)
				}
				return next(c)
			}
			if isBodyBearingMethod(req.Method) && requestHasBody(req) {
				return echo.NewHTTPError(
					http.StatusUnsupportedMediaType,
					http.StatusText(http.StatusUnsupportedMediaType),
				)
			}
			return next(c)
		}
	}
}

func isBodyBearingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return true
	default:
		return false
	}
}

func requestHasBody(req *http.Request) bool {
	if req.ContentLength > 0 || len(req.TransferEncoding) > 0 {
		return true
	}
	if req.ContentLength == 0 || req.Body == nil || req.Body == http.NoBody {
		return false
	}
	var peek [1]byte
	n, err := req.Body.Read(peek[:])
	if n > 0 {
		return true
	}
	return err != nil && !errors.Is(err, io.EOF)
}
