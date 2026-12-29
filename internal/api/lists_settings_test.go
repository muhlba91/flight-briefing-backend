package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

func TestLists_HasMoreAndLimit(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "lists")
	e.create(t)
	e.create(t)

	for _, path := range []string{"/api/flights", "/api/briefing-jobs"} {
		for query, more := range map[string]bool{"": false, "?limit=1": true, "?limit=2": false, "?limit=200": false} {
			w := send(http.MethodGet, path+query, "")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var list struct {
				Items   []json.RawMessage `json:"items"`
				HasMore *bool             `json:"has_more"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
			require.NotNil(t, list.HasMore, path+query)
			assert.Equal(t, more, *list.HasMore, path+query)
			if more {
				assert.Len(t, list.Items, 1)
			}
		}
		for _, query := range []string{"?limit=0", "?limit=201", "?limit=-1"} {
			w := send(http.MethodGet, path+query, "")
			assert.Equal(t, http.StatusUnprocessableEntity, w.Code, path+query)
			assert.Contains(t, w.Body.String(), `"invalid_limit"`, path+query)
		}
	}
}

func TestSettings_NullClears(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "clear")
	settings := func(body string) api.Settings {
		w := send(http.MethodPatch, "/api/settings", body)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var answer api.Settings
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
		return answer
	}

	set := settings(`{"display_name": "Test Pilot", "etd_default_rule": "plus_1h"}`)
	require.NotNil(t, set.DisplayName)
	require.NotNil(t, set.EtdDefaultRule)
	kept := settings(`{}`)
	assert.Equal(t, set.DisplayName, kept.DisplayName)
	assert.Equal(t, set.EtdDefaultRule, kept.EtdDefaultRule)
	cleared := settings(`{"display_name": null, "etd_default_rule": null}`)
	assert.Nil(t, cleared.DisplayName)
	assert.Nil(t, cleared.EtdDefaultRule)

	for _, body := range []string{`{"display_name": 7}`, `{"etd_default_rule": 7}`} {
		w := send(http.MethodPatch, "/api/settings", body)
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code, body)
		assert.Contains(t, w.Body.String(), `"invalid_field_type"`, body)
	}
}

func TestSettings_OfficialBriefingURL(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "briefing")
	const link, prefix = "https://briefing.example.test/vfr?lang=en", "https://briefing.example.test/"
	longest := prefix + strings.Repeat("a", 2048-len(prefix))
	body := func(value any) string {
		out, err := json.Marshal(map[string]any{"official_briefing_url": value})
		require.NoError(t, err)
		return string(out)
	}
	saved := func(sendAs sender, method, path, request string) *string {
		w := sendAs(method, path, request)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var answer struct {
			api.Settings

			Nested *api.Settings `json:"settings"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
		if answer.Nested != nil {
			return answer.Nested.OfficialBriefingUrl
		}
		return answer.OfficialBriefingUrl
	}
	patch := func(request string) *string {
		return saved(send, http.MethodPatch, "/api/settings", request)
	}

	assert.Nil(t, saved(send, http.MethodGet, "/api/settings", ""))
	assert.Equal(t, new(link), patch(body(" \t"+link+"\n")))
	assert.Equal(t, new(link), patch(`{"display_name": "Test Pilot"}`))
	assert.Equal(t, new(link), saved(send, http.MethodGet, "/api/settings", ""))
	assert.Equal(t, new(link), saved(send, http.MethodGet, "/api/me", ""))

	user, err := auth.NewPGStore(e.pool).UpsertUserAndBootstrap(context.Background(), "other", "other@example.test")
	require.NoError(t, err)
	other := e.signIn(auth.WithSession(context.Background(), auth.Session{
		UserID: user.ID, OIDCSub: user.OIDCSub,
	}), t, "other")
	assert.Nil(t, saved(other, http.MethodGet, "/api/settings", ""))
	assert.Nil(t, saved(other, http.MethodGet, "/api/me", ""))
	assert.Equal(t, new(prefix), saved(other, http.MethodPatch, "/api/settings", body(prefix)))
	assert.Equal(t, new(link), saved(send, http.MethodGet, "/api/settings", ""))

	for _, refused := range []string{
		"http://briefing.example.test/",
		"javascript:alert(1)",
		"data:text/html,briefing",
		"HTTPS://briefing.example.test/",
		"briefing.example.test",
		"https://",
		"https:///vfr",
		"https://:443",
		"https://user@briefing.example.test/",
		"https://user:secret@briefing.example.test/",
		"https://briefing.example.test/a\u0007b",
		"https://briefing.example.test/a b",
		"https://briefing.example.test/a\u00a0b",
		longest + "a",
	} {
		w := send(http.MethodPatch, "/api/settings", body(refused))
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code, "%q", refused)
		assert.Contains(t, w.Body.String(), `"invalid_official_briefing_url"`, "%q", refused)
		assert.Contains(t, w.Body.String(), `"field":"official_briefing_url"`, "%q", refused)
	}
	assert.Equal(t, new(link), saved(send, http.MethodGet, "/api/settings", ""))

	assert.Equal(t, new(longest), patch(body(longest)))
	assert.Nil(t, patch(body(nil)))
	assert.Equal(t, new(link), patch(body(link)))
	assert.Nil(t, patch(body("  ")))
}

// renameTracer changes an aircraft after a read of the aerodromes, between two queries of a preview.
type renameTracer struct {
	once   sync.Once
	rename func()
}

type aerodromeQuery struct{}

func (r *renameTracer) TraceQueryStart(
	ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData,
) context.Context {
	return context.WithValue(ctx, aerodromeQuery{}, strings.Contains(data.SQL, "ListCurrentSeedAerodromes"))
}

func (r *renameTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if found, _ := ctx.Value(aerodromeQuery{}).(bool); found {
		r.once.Do(r.rename)
	}
}

func TestPreviewRoute_ReadsOneState(t *testing.T) {
	e := newJobsEnv(t, nil)
	id := e.createAircraft(t, "ZZT", "ZZ-OLD", true, true, routeAircraftData())
	config, err := pgxpool.ParseConfig(os.Getenv("DB_APP_URL"))
	require.NoError(t, err)
	var renamed uuid.UUID
	config.ConnConfig.Tracer = &renameTracer{rename: func() {
		_, execErr := e.pool.Exec(context.Background(),
			`UPDATE app.registration SET registration = 'ZZ-NEW' WHERE id = $1`, id)
		assert.NoError(t, execErr)
		renamed = id
	}}
	traced, err := pgxpool.NewWithConfig(context.Background(), config)
	require.NoError(t, err)
	t.Cleanup(traced.Close)
	loadedRules, err := rules.Load()
	require.NoError(t, err)
	h := api.NewHandler(traced, logging.New(io.Discard)).
		WithBriefingService(briefing.NewService(traced, loadedRules, nil, nil, "test", logging.New(io.Discard)))
	xml := routePlan("")
	gpx := routeGPX("", routePoints()...)

	resp, err := h.PreviewRoute(e.ctx, api.PreviewRouteRequestObject{
		Body: &api.RoutePreviewRequest{GpxXml: gpx, FlightplanXml: &xml, RegistrationId: &id},
	})

	require.NoError(t, err)
	preview, ok := resp.(api.PreviewRoute200JSONResponse)
	require.True(t, ok, "unexpected preview response %T", resp)
	require.Equal(t, id, renamed, "the aircraft was renamed during the preview")
	require.NotNil(t, preview.Aircraft)
	assert.Equal(t, "ZZ-OLD", preview.Aircraft.Registration)
}
