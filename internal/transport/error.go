package transport

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

var errGatherMetrics = errors.New("failed to gather metrics")

// errorHandler answers with the status text only, so that no internal detail reaches the client.
// The error itself is logged by the request logger.
func errorHandler(logger *slog.Logger) echo.HTTPErrorHandler {
	return func(c *echo.Context, err error) {
		if response, uErr := echo.UnwrapResponse(c.Response()); uErr == nil && response.Committed {
			return
		}

		status := echo.StatusCode(err)
		if status == 0 {
			status = http.StatusInternalServerError
		}

		var wErr error
		if c.Request().Method == http.MethodHead {
			wErr = c.NoContent(status)
		} else {
			wErr = c.JSON(status, api.Error{Message: http.StatusText(status)})
		}
		if wErr != nil {
			logger.ErrorContext(c.Request().Context(), "failed to write the error response",
				slog.Any(logging.KeyError, wErr))
		}
	}
}
