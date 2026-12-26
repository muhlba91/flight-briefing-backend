package transport_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/transport"
)

// bodyHandler records whether a handler was reached and whether it got a body.
type bodyHandler struct {
	api.Handler

	reached, body *bool
}

func (h bodyHandler) PatchSettings(
	_ context.Context,
	request api.PatchSettingsRequestObject,
) (api.PatchSettingsResponseObject, error) {
	*h.reached, *h.body = true, request.Body != nil
	return api.PatchSettings200JSONResponse{}, nil
}

func (h bodyHandler) MarkFlightBriefed(
	_ context.Context,
	request api.MarkFlightBriefedRequestObject,
) (api.MarkFlightBriefedResponseObject, error) {
	*h.reached, *h.body = true, request.Body != nil
	return api.MarkFlightBriefed200JSONResponse{}, nil
}

func TestNew_EmptyBody(t *testing.T) {
	t.Parallel()

	const mark = "/api/flights/0196f000-0000-7000-8000-000000000000/mark"
	tests := []struct {
		name, method, path, contentType, content string
		length                                   int64
		status                                   int
		reached, body                            bool
		field                                    string
	}{
		{
			name: "required, length 0", method: http.MethodPatch, path: "/api/settings",
			contentType: echo.MIMEApplicationJSON, status: http.StatusBadRequest,
		},
		{
			name: "required, empty chunked", method: http.MethodPatch, path: "/api/settings",
			contentType: echo.MIMEApplicationJSON, length: -1, status: http.StatusBadRequest,
		},
		{
			name: "required, only blanks", method: http.MethodPatch, path: "/api/settings",
			contentType: echo.MIMEApplicationJSON, content: " \n", length: 2, status: http.StatusBadRequest,
		},
		{
			name: "required, without a type", method: http.MethodPatch, path: "/api/settings",
			status: http.StatusBadRequest,
		},
		{
			name: "another type", method: http.MethodPatch, path: "/api/settings",
			contentType: "text/plain", status: http.StatusUnsupportedMediaType,
		},
		{
			name: "optional, length 0", method: http.MethodPost, path: mark,
			contentType: echo.MIMEApplicationJSON, status: http.StatusOK, reached: true,
		},
		{
			name: "optional, empty chunked", method: http.MethodPost, path: mark,
			contentType: echo.MIMEApplicationJSON, length: -1, status: http.StatusOK, reached: true,
		},
		{
			name: "optional, without a type", method: http.MethodPost, path: mark,
			status: http.StatusOK, reached: true,
		},
		{
			name: "optional, only blanks", method: http.MethodPost, path: mark,
			contentType: echo.MIMEApplicationJSON, content: " ", length: 1, status: http.StatusBadRequest,
		},
		{
			name: "a value of another type", method: http.MethodPatch, path: "/api/settings",
			contentType: echo.MIMEApplicationJSON, content: `{"etd_before_min_default":"x"}`, length: -1,
			status: http.StatusUnprocessableEntity,
		},
		{
			name: "a removed field", method: http.MethodPatch, path: "/api/settings",
			contentType: echo.MIMEApplicationJSON, content: `{"clear_preferred_registration":true}`, length: -1,
			status: http.StatusUnprocessableEntity, field: "clear_preferred_registration",
		},
		{
			name: "null", method: http.MethodPatch, path: "/api/settings", contentType: echo.MIMEApplicationJSON,
			content: `{"preferred_registration_id":null,"etd_after_min_default":null}`, length: -1,
			status: http.StatusOK, reached: true, body: true,
		},
		{
			name: "optional, with a body", method: http.MethodPost, path: mark,
			contentType: echo.MIMEApplicationJSON, content: "{}", length: 2, status: http.StatusOK,
			reached: true, body: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var reached, body bool
			servers := transport.New(logging.New(io.Discard), bodyHandler{reached: &reached, body: &body})
			r := httptest.NewRequestWithContext(
				context.Background(), tc.method, tc.path, io.NopCloser(strings.NewReader(tc.content)))
			r.ContentLength = tc.length
			if tc.contentType != "" {
				r.Header.Set(echo.HeaderContentType, tc.contentType)
			}
			w := httptest.NewRecorder()

			servers.API.ServeHTTP(w, r)

			assert.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Equal(t, tc.reached, reached)
			assert.Equal(t, tc.body, body)
			if tc.field != "" {
				assert.Contains(t, w.Body.String(), `"field":"`+tc.field+`"`)
			}
		})
	}
}
