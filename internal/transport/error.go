package transport

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"

	"github.com/labstack/echo/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

const importKindMatchGroups = 2

var errGatherMetrics = errors.New("failed to gather metrics")

type validationBindError struct {
	messages []api.PlausibilityMessage
	cause    error
	rawBody  []byte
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

func buildRejectedImportResponse(bindErr *validationBindError, kindPattern *regexp.Regexp) api.ImportResponse {
	kind, shaInput := extractRejectedImportMeta(bindErr.rawBody, kindPattern)
	sum := sha256.Sum256(shaInput)
	return api.ImportResponse{
		ImportId:         nil,
		Kind:             kind,
		Result:           api.ImportResultRejected,
		FileSha256:       hex.EncodeToString(sum[:]),
		Messages:         bindErr.messages,
		DiffFromPrevious: []api.RevisionDiffItem{},
	}
}

func extractRejectedImportMeta(rawBody []byte, kindPattern *regexp.Regexp) (*api.ImportKind, []byte) {
	if len(rawBody) == 0 {
		return nil, nil
	}
	var env struct {
		Kind     api.ImportKind `json:"kind"`
		Document string         `json:"document"`
	}
	if err := json.Unmarshal(rawBody, &env); err == nil {
		if env.Kind.Valid() {
			k := env.Kind
			return &k, []byte(env.Document)
		}
		return nil, []byte(env.Document)
	}
	if match := kindPattern.FindSubmatch(rawBody); len(match) == importKindMatchGroups {
		if candidate := api.ImportKind(match[1]); candidate.Valid() {
			return &candidate, rawBody
		}
	}
	return nil, rawBody
}

// statusBody is the answer of a status, with the code of one which a client can act on.
func statusBody(status int) api.Error {
	body := api.Error{Message: http.StatusText(status)}
	if status == http.StatusRequestTimeout {
		body.Code = new(api.ErrorCodeRequestTimeout)
	}
	return body
}

// errorHandler answers with the status text only (or structured validation messages on 422),
// so that no internal detail reaches the client. The error itself is logged by the request logger.
func errorHandler(logger *slog.Logger) echo.HTTPErrorHandler {
	importKindPattern := regexp.MustCompile(`"kind"\s*:\s*"(pilot|minima|aircraft_type|registration)"`)

	return func(c *echo.Context, err error) {
		if response, uErr := echo.UnwrapResponse(c.Response()); uErr == nil && response.Committed {
			return
		}

		var bindErr *validationBindError
		if errors.As(err, &bindErr) {
			var payload any = api.ValidationError{
				Message:  http.StatusText(http.StatusUnprocessableEntity),
				Messages: bindErr.messages,
			}
			if c.Request().Method == http.MethodPost && c.Request().URL.Path == apiImportsPath {
				payload = buildRejectedImportResponse(bindErr, importKindPattern)
			}
			wErr := c.JSON(http.StatusUnprocessableEntity, payload)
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
			wErr = c.JSON(status, statusBody(status))
		}
		if wErr != nil {
			logger.ErrorContext(c.Request().Context(), "failed to write the error response",
				slog.Any(logging.KeyError, wErr))
		}
	}
}
