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

	resp, err := h.PreviewRoute(e.ctx, api.PreviewRouteRequestObject{
		Body: &api.RoutePreviewRequest{FlightplanXml: xml, RegistrationId: &id},
	})

	require.NoError(t, err)
	preview, ok := resp.(api.PreviewRoute200JSONResponse)
	require.True(t, ok, "unexpected preview response %T", resp)
	require.Equal(t, id, renamed, "the aircraft was renamed during the preview")
	require.NotNil(t, preview.Aircraft)
	assert.Equal(t, "ZZ-OLD", preview.Aircraft.Registration)
}
