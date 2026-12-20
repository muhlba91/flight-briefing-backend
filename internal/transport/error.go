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

type validationBindError struct {
	messages []api.PlausibilityMessage
	cause    error
}

func (e *validationBindError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return http.StatusText(http.StatusUnprocessableEntity)
}

func (e *validationBindError) Unwrap() error {
	return e.cause
}

func (e *validationBindError) StatusCode() int {
	return http.StatusUnprocessableEntity
}

// errorHandler answers with the status text only (or structured validation messages on 422),
// so that no internal detail reaches the client. The error itself is logged by the request logger.
func errorHandler(logger *slog.Logger) echo.HTTPErrorHandler {
	return func(c *echo.Context, err error) {
		if response, uErr := echo.UnwrapResponse(c.Response()); uErr == nil && response.Committed {
			return
		}

		var bindErr *validationBindError
		if errors.As(err, &bindErr) {
			wErr := c.JSON(http.StatusUnprocessableEntity, api.ValidationError{
				Message:  http.StatusText(http.StatusUnprocessableEntity),
				Messages: bindErr.messages,
			})
			if wErr != nil {
				logger.ErrorContext(c.Request().Context(), "failed to write validation error response",
					slog.Any(logging.KeyError, wErr))
			}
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
