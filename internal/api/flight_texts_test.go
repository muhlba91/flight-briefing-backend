package api_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/transport"
)

// sender sends requests over HTTP as the user of a session.
type sender func(method, path, body string) *httptest.ResponseRecorder

func (e jobsEnv) signIn(ctx context.Context, t *testing.T, token string) sender {
	t.Helper()

	user, ok := auth.SessionFromContext(ctx)
	require.True(t, ok)
	hash := sha256.Sum256([]byte(token))
	store := auth.NewPGStore(e.pool)
	_, err := store.CreateSession(ctx, auth.CreateSessionInput{
		UserID: user.UserID, TokenHash: hex.EncodeToString(hash[:]), CSRFToken: "csrf",
		ExpiresAt: time.Now().Add(time.Hour), HardExpiresAt: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	logger := logging.New(io.Discard)
	config := auth.Config{AuthRateLimit: 100, AllowedSubs: []string{user.OIDCSub}}
	servers := transport.New(logger, e.h, transport.WithAuth(auth.NewService(config, store, logger, nil)))

	return func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Cookie", auth.SessionCookieName+"="+token)
		r.Header.Set(auth.CSRFHeaderName, "csrf")
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		return w
	}
}

func decodeFlight(t *testing.T, w *httptest.ResponseRecorder) api.FlightDetail {
	t.Helper()

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var flight api.FlightDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &flight))
	return flight
}

func TestUpdateFlight_ChangesOnlyTheSentTexts(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "texts")
	path := "/api/flights/" + e.create(t).Id.String()
	const automatic = "Quick check: LZZ1"

	for _, step := range []struct {
		body        string
		title       string
		description *string
	}{
		{`{"title": "  Christmas hop  "}`, "Christmas hop", nil},
		{`{"description": " first line\r\nsecond line \n"}`, "Christmas hop", new("first line\nsecond line")},
		{`{"title": null}`, automatic, new("first line\nsecond line")},
		{`{"title": "\u200b \u3164\u2800"}`, automatic, new("first line\nsecond line")},
		{`{"title": "Again", "description": null}`, "Again", nil},
		{`{"title": " ", "description": "note"}`, automatic, new("note")},
		{`{"description": "\u200b"}`, automatic, nil},
		{`{"description": "` + strings.Repeat(`\u200b`, 501) + `"}`, automatic, nil},
		{
			`{"title": " ` + strings.Repeat("ü", 80) + ` ", "description": "\n` + strings.Repeat("ß", 500) + ` "}`,
			strings.Repeat("ü", 80), new(strings.Repeat("ß", 500)),
		},
	} {
		flight := decodeFlight(t, send(http.MethodPatch, path, step.body))
		assert.Equal(t, step.title, *flight.Title, step.body)
		assert.Equal(t, step.description, flight.Description, step.body)
	}

	list := send(http.MethodGet, "/api/flights", "")
	jobs := send(http.MethodGet, "/api/briefing-jobs", "")
	for _, w := range []*httptest.ResponseRecorder{list, jobs} {
		require.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), strings.Repeat("ü", 80))
		assert.NotContains(t, w.Body.String(), "description")
	}
}

func TestUpdateFlight_Rejects(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "own")
	flight := e.create(t)
	path := "/api/flights/" + flight.Id.String()

	for name, tc := range map[string]struct {
		body string
		code string
	}{
		"no field":                       {`{}`, "required"},
		"unknown field":                  {`{"title": "a", "etd_utc": "2026-12-26T10:00:00Z"}`, "unknown_field"},
		"wrong type":                     {`{"title": 7}`, "invalid_field_type"},
		"long title":                     {`{"title": "` + strings.Repeat("ü", 81) + `"}`, "text_too_long"},
		"long description":               {`{"description": "` + strings.Repeat("ß", 501) + `"}`, "text_too_long"},
		"title of two lines":             {`{"title": "a\nb"}`, "invalid_characters"},
		"title with a line separator":    {`{"title": "a\u2028b"}`, "invalid_characters"},
		"title with a direction control": {`{"title": "a\u202eb"}`, "invalid_characters"},
		"control character":              {`{"description": "a\u0007b"}`, "invalid_characters"},
		"control character at the end":   {`{"description": "a\u000b"}`, "invalid_characters"},
		"carriage return at the start":   {`{"description": "\ra"}`, "invalid_characters"},
		"a valid and an invalid text":    {`{"title": "ok", "description": "a\u0007b"}`, "invalid_characters"},
	} {
		t.Run(name, func(t *testing.T) {
			w := send(http.MethodPatch, path, tc.body)
			assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
			assert.Contains(t, w.Body.String(), `"`+tc.code+`"`)
		})
	}
	assert.Equal(t, http.StatusBadRequest, send(http.MethodPatch, path, `{"title":`).Code)
	assert.Equal(t, http.StatusNotFound,
		send(http.MethodPatch, "/api/flights/"+uuid.NewString(), `{"title": "a"}`).Code)
	assert.Equal(t, http.StatusNotFound,
		e.signIn(e.foreign, t, "foreign")(http.MethodPatch, path, `{"title": "a"}`).Code)
	assert.Equal(t, flight.Title, getFlight(e.ctx, t, e.h, flight.Id).Title)
}

func TestUpdateFlight_KeepsAnOlderLongTitle(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "long")
	flight := e.create(t)
	longTitle := strings.Repeat("n", 128)
	_, err := e.pool.Exec(e.ctx, `UPDATE app.flight SET title = $1 WHERE id = $2`, longTitle, flight.Id)
	require.NoError(t, err)

	updated := decodeFlight(t, send(http.MethodPatch, "/api/flights/"+flight.Id.String(), `{"description": "note"}`))

	assert.Equal(t, longTitle, *updated.Title)
	assert.Equal(t, "note", *updated.Description)
}

func TestUpdateFlight_LeavesTheBriefingAlone(t *testing.T) {
	e := newJobsEnv(t, func(cfg *briefing.JobConfig) { cfg.RefreshCooldown = 0 })
	startJobs(t, e.worker)
	send := e.signIn(e.ctx, t, "briefing")
	flight := e.create(t)
	path := "/api/flights/" + flight.Id.String()
	e.release <- struct{}{}
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	require.Equal(t, http.StatusOK, send(http.MethodPost, path+"/mark", `{}`).Code)

	before := decodeFlight(t, send(http.MethodGet, path, ""))
	after := decodeFlight(t, send(http.MethodPatch, path, `{"title": "Named", "description": "note"}`))
	before.Title, before.Description, before.UpdatedAt = after.Title, after.Description, after.UpdatedAt
	assert.Equal(t, before, after)

	queueRefresh(e.ctx, t, e.h, flight.Id)
	require.Eventually(t, func() bool {
		return briefingStatus(e.ctx, t, e.h, flight.Id).BriefingJob.State == api.BriefingJobStateRunning
	}, runWait, runPoll)
	during := decodeFlight(t, send(http.MethodPatch, path, `{"title": "Renamed"}`))
	assert.True(t, during.Refreshing)
	e.release <- struct{}{}
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	assert.Equal(t, "Renamed", *getFlight(e.ctx, t, e.h, flight.Id).Title)
}

func TestCreateFlight_Description(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "create")
	create := func(texts string) *httptest.ResponseRecorder {
		return send(http.MethodPost, "/api/flights",
			`{"target_aerodrome": "LZZ1", "etd_utc": "`+e.etd.Format(time.RFC3339)+`"`+texts+`}`)
	}

	w := create(`, "description": " two\r\nlines "`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var accepted api.BriefingRunAccepted
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &accepted))
	assert.Equal(t, "two\nlines", *accepted.Flight.Description)
	assert.Equal(t, "Quick check: LZZ1", *accepted.Flight.Title)

	assert.Equal(t, http.StatusUnprocessableEntity, create(`, "title": "`+strings.Repeat("n", 81)+`"`).Code)
	assert.Equal(t, http.StatusUnprocessableEntity, create(`, "description": "`+strings.Repeat("n", 501)+`"`).Code)
}
