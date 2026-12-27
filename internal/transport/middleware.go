package transport

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

const (
	apiFlightsPath          = "/api/flights"
	apiImportsPath          = "/api/imports"
	apiRoutePreviewPath     = "/api/routes/preview"
	nulPercentEncoded       = "%00"
	codeInvalidNULByte      = "invalid_nul_byte"
	codeInvalidUTF8         = "invalid_utf8"
	msgInvalidNULByte       = "request must not contain NUL bytes"
	msgInvalidUTF8          = "request must be valid UTF-8"
	msgInvalidLoneSurrogate = "request must not contain unpaired UTF-16 surrogates"
	nulEscapeSuffixLen      = 5
	nulEscapeHexOffset      = 2
	nulEscapeEndOffset      = 6
	unicodeEscapeTotalLen   = 6
	surrogatePairAdvance    = 11
	utf16HighSurrogateMin   = 0xD800
	utf16HighSurrogateMax   = 0xDBFF
	utf16LowSurrogateMin    = 0xDC00
	utf16LowSurrogateMax    = 0xDFFF
	hexDigitShift           = 4
	hexLetterBase           = 10
	evenParityDivisor       = 2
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

// requestLogger logs one line per request, without the query string. Statuses below 500
// are logged at debug level so routine traffic stays quiet at the default info level;
// statuses of 500 or above are logged at error level. With failuresOnly it logs failed
// requests only (an error or a status of 500 or above), which keeps probes and scrapes out of the log.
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
			level := slog.LevelDebug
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

// isRouted reports whether a handler takes the method and path of the request. The body of any other request is
// never read.
func isRouted(c *echo.Context) bool {
	name := c.RouteInfo().Name
	return name != echo.NotFoundRouteName && name != echo.MethodNotAllowedRouteName
}

// requireJSONContentType rejects with 415 Unsupported Media Type, before Echo's binder runs, a non-JSON
// Content-Type on every /api/ path and, on a matching route and method, a non-empty POST/PUT/PATCH body without one.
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
			if isRouted(c) && isBodyBearingMethod(req.Method) && requestHasBody(req) {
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

func isBodylessMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// rejectNULBytes rejects any request containing NUL bytes or invalid UTF-8 in its URL or query string, and any
// routed request with them in its body, with 422.
func rejectNULBytes() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			req := c.Request()
			if urlContainsNUL(req.URL, req.RequestURI) {
				return newRequestValidationError(codeInvalidNULByte, "url", msgInvalidNULByte, nil)
			}
			if urlHasInvalidUTF8(req.URL, req.RequestURI) {
				return newRequestValidationError(codeInvalidUTF8, "url", msgInvalidUTF8, nil)
			}
			if isRouted(c) {
				if err := validateRequestBodyNUL(req); err != nil {
					return err
				}
			}
			return next(c)
		}
	}
}

func validateRequestBodyNUL(req *http.Request) error {
	if isBodylessMethod(req.Method) || req.Body == nil || req.Body == http.NoBody {
		return nil
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return bodyReadError(err)
	}
	if bodyContainsNUL(body) {
		return newRequestValidationError(codeInvalidNULByte, "body", msgInvalidNULByte, body)
	}
	if !utf8.Valid(body) {
		return newRequestValidationError(codeInvalidUTF8, "body", msgInvalidUTF8, body)
	}
	if containsJSONLoneSurrogate(body) {
		return newRequestValidationError(codeInvalidUTF8, "body", msgInvalidLoneSurrogate, body)
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	return nil
}

// limitRequestBody refuses a declared length above the limit of the operation before anything is read.
func limitRequestBody() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		limited := map[int64]echo.HandlerFunc{}
		for _, limit := range []int64{bodyLimit, importBodyLimit, routeBodyLimit} {
			limited[limit] = middleware.BodyLimit(limit)(next)
		}
		return func(c *echo.Context) error {
			return limited[requestBodyLimit(c.Request().Method, c.Path())](c)
		}
	}
}

// requestBodyLimit takes the matched route, as another spelling of a path is not found.
func requestBodyLimit(method, route string) int64 {
	if method != http.MethodPost {
		return bodyLimit
	}
	switch route {
	case apiImportsPath:
		return importBodyLimit
	// a route flight is created with the files of a preview
	case apiRoutePreviewPath, apiFlightsPath:
		return routeBodyLimit
	default:
		return bodyLimit
	}
}

func urlContainsNUL(u *url.URL, requestURI string) bool {
	if u != nil {
		if strings.IndexByte(u.Path, 0) >= 0 ||
			strings.IndexByte(u.RawPath, 0) >= 0 ||
			strings.IndexByte(u.RawQuery, 0) >= 0 ||
			strings.Contains(u.RawPath, nulPercentEncoded) ||
			strings.Contains(u.EscapedPath(), nulPercentEncoded) ||
			strings.Contains(u.RawQuery, nulPercentEncoded) {
			return true
		}
		query, _ := url.ParseQuery(u.RawQuery)
		for key, values := range query {
			if strings.IndexByte(key, 0) >= 0 {
				return true
			}
			for _, value := range values {
				if strings.IndexByte(value, 0) >= 0 {
					return true
				}
			}
		}
	}
	return strings.IndexByte(requestURI, 0) >= 0 || strings.Contains(requestURI, nulPercentEncoded)
}

func urlHasInvalidUTF8(u *url.URL, requestURI string) bool {
	if !utf8.ValidString(requestURI) {
		return true
	}
	if u == nil {
		return false
	}
	if !utf8.ValidString(u.Path) || !utf8.ValidString(u.RawPath) || !utf8.ValidString(u.RawQuery) {
		return true
	}
	if u.RawPath != "" {
		if decoded, err := url.PathUnescape(u.RawPath); err == nil && !utf8.ValidString(decoded) {
			return true
		}
	}
	query, _ := url.ParseQuery(u.RawQuery)
	for key, values := range query {
		if !utf8.ValidString(key) {
			return true
		}
		for _, value := range values {
			if !utf8.ValidString(value) {
				return true
			}
		}
	}
	return false
}

func bodyContainsNUL(body []byte) bool {
	if bytes.IndexByte(body, 0) >= 0 {
		return true
	}
	return containsJSONNULEscape(body)
}

func containsJSONNULEscape(body []byte) bool {
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' {
			continue
		}
		start := i
		for i+1 < len(body) && body[i+1] == '\\' {
			i++
		}
		runLen := i - start + 1
		if runLen%evenParityDivisor == 1 && i+nulEscapeSuffixLen < len(body) &&
			(body[i+1] == 'u' || body[i+1] == 'U') &&
			bytes.Equal(body[i+nulEscapeHexOffset:i+nulEscapeEndOffset], []byte("0000")) {
			return true
		}
	}
	return false
}

func containsJSONLoneSurrogate(body []byte) bool {
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' {
			continue
		}
		start := i
		for i+1 < len(body) && body[i+1] == '\\' {
			i++
		}
		if (i-start+1)%evenParityDivisor == 0 {
			continue
		}
		code, ok := parseJSONUnicodeEscape(body, i)
		if !ok {
			continue
		}
		if isHighSurrogate(code) {
			nextCode, nextOK := parseJSONUnicodeEscape(body, i+unicodeEscapeTotalLen)
			if !nextOK || !isLowSurrogate(nextCode) {
				return true
			}
			i += surrogatePairAdvance
			continue
		}
		if isLowSurrogate(code) {
			return true
		}
		i += nulEscapeSuffixLen
	}
	return false
}

func parseJSONUnicodeEscape(body []byte, backslashIdx int) (uint16, bool) {
	if backslashIdx+nulEscapeSuffixLen >= len(body) || body[backslashIdx] != '\\' {
		return 0, false
	}
	uChar := body[backslashIdx+1]
	if uChar != 'u' && uChar != 'U' {
		return 0, false
	}
	var val uint16
	for _, b := range body[backslashIdx+nulEscapeHexOffset : backslashIdx+nulEscapeEndOffset] {
		d, ok := parseHexNibble(b)
		if !ok {
			return 0, false
		}
		val = (val << hexDigitShift) | uint16(d)
	}
	return val, true
}

func parseHexNibble(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + hexLetterBase, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + hexLetterBase, true
	default:
		return 0, false
	}
}

func isHighSurrogate(u uint16) bool {
	return u >= utf16HighSurrogateMin && u <= utf16HighSurrogateMax
}

func isLowSurrogate(u uint16) bool {
	return u >= utf16LowSurrogateMin && u <= utf16LowSurrogateMax
}

func newRequestValidationError(code string, field string, message string, rawBody []byte) error {
	f := field
	return &validationBindError{
		rawBody: rawBody,
		messages: []api.PlausibilityMessage{{
			Severity: api.MessageSeverityError,
			Code:     code,
			Field:    &f,
			Message:  message,
		}},
	}
}
