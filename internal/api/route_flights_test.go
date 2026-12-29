package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func routeRequest(registrationID uuid.UUID, changes map[string]any) map[string]any {
	body := map[string]any{
		"flightplan_xml": routePlan(""), "etd_utc": "2026-12-26T10:00:00Z", "registration_id": registrationID,
	}
	for name, value := range changes {
		body[name] = value
		if value == "" {
			delete(body, name)
		}
	}
	body = withGPX(body)
	if _, sent := body["gpx_xml"]; !sent && changes["gpx_xml"] == nil {
		body["gpx_xml"], _ = gpxOf(routePlan(""))
	}
	return body
}

func createRoute(t *testing.T, send sender, fields map[string]any) api.FlightDetail {
	t.Helper()

	w := send(http.MethodPost, "/api/flights", routeBody(t, withGPX(fields)))
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var accepted api.BriefingRunAccepted
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &accepted))
	return accepted.Flight
}

func sentFlight(t *testing.T, send sender, id uuid.UUID) api.FlightDetail {
	t.Helper()

	return decodeFlight(t, send(http.MethodGet, "/api/flights/"+id.String(), ""))
}

// run starts the worker of the environment and lets its weather requests through.
func (e jobsEnv) run(t *testing.T) {
	t.Helper()

	close(e.release)
	startJobs(t, e.worker)
}

func (e jobsEnv) count(t *testing.T, query string, args ...any) int {
	t.Helper()

	var count int
	require.NoError(t, e.pool.QueryRow(e.ctx, query, args...).Scan(&count))
	return count
}

func (e jobsEnv) exec(t *testing.T, query string, args ...any) {
	t.Helper()

	_, err := e.pool.Exec(e.ctx, query, args...)
	require.NoError(t, err)
}

func roleRatings(t *testing.T, flight api.FlightDetail) map[api.SubjectRole]api.SnapshotAerodrome {
	t.Helper()

	require.NotNil(t, flight.LatestSnapshot, "the run wrote no snapshot")
	require.NotNil(t, flight.LatestSnapshot.Aerodromes)
	ratings := make(map[api.SubjectRole]api.SnapshotAerodrome)
	for _, ad := range *flight.LatestSnapshot.Aerodromes {
		ratings[ad.Role] = ad
	}
	return ratings
}

func TestRouteFlights_EndToEnd(t *testing.T) {
	e := newJobsEnv(t, func(c *briefing.JobConfig) { c.RefreshCooldown = time.Nanosecond })
	send := e.signIn(e.ctx, t, "route-owner")
	stranger := e.signIn(e.foreign, t, "route-stranger")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)

	created := createRoute(t, send, routeRequest(regID, map[string]any{
		"gpx_xml": routeGPX("Hill tour", routePoints()...),
	}))

	assert.Equal(t, "Hill tour", *created.Title)
	assert.Nil(t, created.TargetAerodrome)
	assert.Equal(t, "LZZ3", *created.AlternateIcao)
	assert.Equal(t, "LZZ1", *created.Departure.Icao)
	assert.Equal(t, "LZZ2", *created.Destination.Icao)
	require.NotNil(t, created.Route, "the route is returned before the first briefing")
	require.Len(t, created.Route.Points, 3)
	assert.Equal(t, "T", *created.Route.Points[1].Code)
	assert.Equal(t, "Old town", *created.Route.Points[1].Name)
	require.Len(t, created.Route.Legs, 2)
	assert.Equal(t, 6000, *created.Route.Legs[1].AltitudeFt)
	assert.Equal(t, 19, *created.Route.Totals.EteMin)
	assert.Equal(t, "Spare field", *created.Route.Alternate.Name)
	assert.Nil(t, created.LatestSnapshot)

	for _, path := range []string{"/api/flights", "/api/briefing-jobs"} {
		w := send(http.MethodGet, path, "")
		require.Equal(t, http.StatusOK, w.Code, path)
		assert.Contains(t, w.Body.String(), `"departure":{"icao":"LZZ1"`, path)
		assert.Contains(t, w.Body.String(), `"destination":{"icao":"LZZ2"`, path)
	}

	e.run(t)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, created.Id).State)
	w := send(http.MethodGet, "/api/flights/"+created.Id.String(), "")
	assert.NotContains(t, w.Body.String(), "DivelementsFlightPlanner")
	assert.NotContains(t, w.Body.String(), "<gpx")
	briefed := decodeFlight(t, w)

	ratings := roleRatings(t, briefed)
	require.Len(t, ratings, 3)
	etd := time.Date(2026, time.December, 26, 10, 0, 0, 0, time.UTC)
	departure, destination := ratings[api.Departure], ratings[api.Destination]
	alternate := ratings[api.Alternate]
	assert.Equal(t, etd, departure.TimeUtc.UTC())
	assert.Equal(t, etd.Add(-15*time.Minute), departure.WindowStart.UTC())
	assert.Equal(t, etd.Add(60*time.Minute), departure.WindowEnd.UTC())
	assert.Equal(t, etd.Add(19*time.Minute), destination.TimeUtc.UTC())
	assert.Equal(t, etd.Add((19-60)*time.Minute), destination.WindowStart.UTC())
	assert.Equal(t, etd.Add((19+60)*time.Minute), destination.WindowEnd.UTC())
	assert.Equal(t, etd.Add(39*time.Minute), alternate.TimeUtc.UTC())
	require.NotNil(t, briefed.LatestSnapshot.Deciding)
	assert.Equal(t, briefed.LatestSnapshot.Overall, ratings[briefed.LatestSnapshot.Deciding.Role].Rating)
	assert.NotContains(t, *briefed.LatestSnapshot.FlightParams, "target_aerodrome")
	assert.NotContains(t, *briefed.LatestSnapshot.Computed, "aerodromes")

	roles := make(map[api.SubjectRole]bool)
	for _, input := range briefed.LatestSnapshot.Inputs {
		require.NotNil(t, input.SubjectRole)
		roles[*input.SubjectRole] = true
	}
	assert.Len(t, roles, 3)
	items := []string{}
	for _, item := range briefed.LatestSnapshot.NotChecked {
		items = append(items, item.Item)
		if item.Subject != nil {
			assert.NotNil(t, item.SubjectRole)
		}
	}
	assert.Contains(t, items, "Weather between the aerodromes")

	// a station which serves several aerodromes is fetched once
	status := briefingStatus(e.ctx, t, e.h, created.Id)
	require.NotNil(t, status.BriefingJob.Progress)
	stations := map[string]int{}
	for _, station := range status.BriefingJob.Progress.Stations {
		stations[station.Icao]++
	}
	assert.NotEmpty(t, stations)
	for icao, times := range stations {
		assert.Equal(t, 1, times, icao)
	}

	path := "/api/flights/" + created.Id.String()
	require.Equal(t, http.StatusOK, send(http.MethodPost, path+"/mark", "{}").Code)
	for _, request := range [][2]string{
		{http.MethodGet, path}, {http.MethodPost, path + "/refresh"}, {http.MethodDelete, path},
	} {
		assert.Equal(t, http.StatusNotFound, stranger(request[0], request[1], "").Code, request[0])
	}
	w = send(http.MethodPost, path+"/refresh", "")
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, created.Id).State)
	refreshed := sentFlight(t, send, created.Id)
	assert.NotEqual(t, briefed.LatestSnapshot.Id, refreshed.LatestSnapshot.Id)
	assert.Empty(t, refreshed.ChangeSinceMark)

	renamed := decodeFlight(t, send(http.MethodPatch, path, `{"title": null}`))
	assert.Equal(t, "Hill tour", *renamed.Title)

	// the departure window has ended, the arrival is still ahead
	e.exec(t, `UPDATE app.flight SET etd_utc = '2026-12-26T09:10:00Z', etd_after_min = 0 WHERE id = $1`, created.Id)
	require.Equal(t, http.StatusAccepted, send(http.MethodPost, path+"/refresh", "").Code)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, created.Id).State)
	late := roleRatings(t, sentFlight(t, send, created.Id))
	assert.True(t, late[api.Destination].TimeUtc.After(time.Date(2026, time.December, 26, 9, 15, 0, 0, time.UTC)))
	for role, ad := range late {
		assert.NotEqual(t, "green", string(ad.Rating.Rating), role)
	}

	require.Equal(t, http.StatusNoContent, send(http.MethodDelete, path, "").Code)
	assert.Zero(t, e.storedRows(t), "no route, file, waypoint or flight is left")
	assert.Equal(t, http.StatusNotFound, send(http.MethodGet, path, "").Code)
}

func TestRouteFlights_Alternate(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "alternates")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)

	none := createRoute(t, send, routeRequest(regID, map[string]any{"alternate_icao": nil}))
	assert.Nil(t, none.AlternateIcao)
	assert.Nil(t, none.Route.Alternate)
	unknown := createRoute(t, send, routeRequest(regID, map[string]any{"alternate_icao": "lzy9"}))
	assert.Equal(t, "LZY9", *unknown.AlternateIcao)
	assert.Nil(t, unknown.Route.Alternate.Lat)
	// the alternate of the file has no code, so only its position is kept
	plan := strings.NewReplacer("N461200", "N461800").Replace(routePlan(""))
	unnamed := createRoute(t, send, routeRequest(regID, map[string]any{"flightplan_xml": plan}))
	assert.Nil(t, unnamed.AlternateIcao)
	require.NotNil(t, unnamed.Route.Alternate)
	assert.InDelta(t, 46.3, *unnamed.Route.Alternate.Lat, 1e-9)

	same := createRoute(t, send, routeRequest(regID, map[string]any{"alternate_icao": "LZZ2"}))

	e.run(t)
	for name, tc := range map[string]struct {
		flight api.FlightDetail
		roles  int
	}{"none": {none, 2}, "unknown": {unknown, 3}, "unnamed": {unnamed, 3}, "destination": {same, 2}} {
		require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, tc.flight.Id).State, name)
		briefed := sentFlight(t, send, tc.flight.Id)
		ratings := roleRatings(t, briefed)
		assert.Len(t, ratings, tc.roles, name)
		if tc.roles == 3 {
			alternate := ratings[api.Alternate]
			assert.False(t, alternate.ReferenceData, name)
			assert.Equal(t, "purple", string(alternate.Rating.Rating), name)
			require.NotNil(t, alternate.Rating.SubType, name)
			assert.Equal(t, "incomplete", string(*alternate.Rating.SubType), name)
			assert.NotEqual(t, "green", string(briefed.LatestSnapshot.Overall.Rating), name)
		}
		isListed := slices.ContainsFunc(briefed.LatestSnapshot.NotChecked, func(item api.NotCheckedItem) bool {
			return strings.Contains(item.Item, "no other aerodrome is planned for a diversion")
		})
		assert.Equal(t, name == "destination", isListed, name)
	}
}

func TestRouteFlights_RefreshDuringOutageKeepsTheBriefing(t *testing.T) {
	e := newJobsEnv(t, func(c *briefing.JobConfig) { c.RefreshCooldown = time.Nanosecond })
	send := e.signIn(e.ctx, t, "outage")
	flight := createRoute(t, send, routeRequest(e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true), nil))
	e.run(t)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	briefed := sentFlight(t, send, flight.Id).LatestSnapshot.Id

	refresh := func() api.BriefingJob {
		t.Helper()
		w := send(http.MethodPost, "/api/flights/"+flight.Id.String()+"/refresh", "")
		require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
		return awaitRun(e.ctx, t, e.h, flight.Id)
	}
	e.fetcher.mu.Lock()
	e.fetcher.errs = map[string]error{"metar:LZZ2": weather.ErrUpstreamUnreachable}
	e.fetcher.mu.Unlock()

	job := refresh()
	assert.Equal(t, api.BriefingJobStateFailed, job.State)
	assert.Equal(t, new(api.BriefingJobErrorCodeWeatherUnavailable), job.ErrorCode)
	kept := sentFlight(t, send, flight.Id)
	assert.Equal(t, briefed, kept.LatestSnapshot.Id)
	assert.NotNil(t, kept.RefreshFailure)

	e.fetcher.mu.Lock()
	news := e.fetcher.reports["metar:LZZ1"]
	news.RawText = "METAR LZZ1 260910Z 09008KT 9999 FEW045 04/M02 Q1022"
	e.fetcher.reports["metar:LZZ1"] = news
	e.fetcher.mu.Unlock()

	assert.Equal(t, api.BriefingJobStateSucceeded, refresh().State)
	written := sentFlight(t, send, flight.Id)
	assert.NotEqual(t, briefed, written.LatestSnapshot.Id)
	assert.Nil(t, written.RefreshFailure)
}

func TestRouteFlights_DataWhichLeavesAfterCreation(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "leaving")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	slowData := sampleAircraftTypeData(17)
	slowData.CruiseDefault.TasKt = 5
	slow := e.createAircraft(t, "ZZS", "ZZ-SLOW", true, true, slowData)

	gone := createRoute(t, send, routeRequest(regID, nil))
	// the app role cannot change stored points
	owner, err := db.OpenPool(e.ctx, os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	defer owner.Close()
	_, err = owner.Exec(e.ctx, `UPDATE app.route_waypoint SET icao = 'LZY9' WHERE seq = 2
		AND route_id = (SELECT route_id FROM app.flight WHERE id = $1)`, gone.Id)
	require.NoError(t, err)
	untimed := createRoute(t, send, routeRequest(regID, nil))
	e.exec(t, `UPDATE app.flight SET registration_id = $1 WHERE id = $2`, slow, untimed.Id)

	e.run(t)
	for name, flight := range map[string]api.FlightDetail{"aerodrome": gone, "speed": untimed} {
		require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State, name)
		briefed := sentFlight(t, send, flight.Id)
		ratings := roleRatings(t, briefed)
		assert.Equal(t, "unknown", string(ratings[api.Destination].Rating.Rating), name)
		assert.NotEqual(t, "green", string(briefed.LatestSnapshot.Overall.Rating), name)
		listed := false
		for _, item := range briefed.LatestSnapshot.NotChecked {
			listed = listed || strings.HasPrefix(item.Item, "Destination aerodrome (")
		}
		assert.True(t, listed, name)
	}
	assert.Nil(t, sentFlight(t, send, untimed.Id).Route.Totals.EtaUtc)
}

func TestRouteFlights_RejectedRequestsStoreNothing(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "rejected")
	stranger := e.signIn(e.foreign, t, "rejected-stranger")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	inactive := e.routeAircraft(t, "ZZI", "ZZ-TST2", false, true)
	slowData := sampleAircraftTypeData(17)
	slowData.CruiseDefault.TasKt = 5
	slow := e.createAircraft(t, "ZZS", "ZZ-SLOW", true, true, slowData)
	quick := map[string]any{"target_aerodrome": "LZZ1", "etd_utc": "2026-12-26T10:00:00Z"}

	rejected := func(w *httptest.ResponseRecorder, status int, code, name string) {
		t.Helper()
		assert.Equal(t, status, w.Code, "%s: %s", name, w.Body.String())
		assert.Contains(t, w.Body.String(), `"`+code+`"`, name)
		assert.NotContains(t, w.Body.String(), "DivelementsFlightPlanner", name)
		assert.Zero(t, e.storedRows(t), name)
		assert.Zero(t, e.count(t, `SELECT count(*) FROM app.briefing_job`), name)
	}
	for name, tc := range map[string]struct {
		body   map[string]any
		status int
		code   string
	}{
		"target and route": {routeRequest(regID, map[string]any{"target_aerodrome": "LZZ1"}), http.StatusUnprocessableEntity, "target_and_route"},
		"neither":          {map[string]any{"etd_utc": "2026-12-26T10:00:00Z"}, http.StatusUnprocessableEntity, "required"},
		"alternate without route": {
			map[string]any{"target_aerodrome": "LZZ1", "etd_utc": quick["etd_utc"], "alternate_icao": "LZZ2"},
			http.StatusUnprocessableEntity, "alternate_without_route",
		},
		"flight plan alone": {
			map[string]any{"flightplan_xml": routePlan(""), "etd_utc": quick["etd_utc"], "registration_id": regID},
			http.StatusUnprocessableEntity, "gpx_required",
		},
		"not xml":     {routeRequest(regID, map[string]any{"flightplan_xml": "<a"}), http.StatusUnprocessableEntity, "invalid_route_xml"},
		"no aircraft": {routeRequest(regID, map[string]any{"registration_id": ""}), http.StatusUnprocessableEntity, "no_aircraft"},
		"inactive":    {routeRequest(inactive, nil), http.StatusUnprocessableEntity, "inactive_registration"},
		"unknown":     {routeRequest(uuid.Must(uuid.NewV7()), nil), http.StatusNotFound, "registration_not_found"},
		"no speed":    {routeRequest(slow, nil), http.StatusUnprocessableEntity, "no_cruise_speed"},
		"bad code":    {routeRequest(regID, map[string]any{"alternate_icao": "L!"}), http.StatusUnprocessableEntity, "invalid_aerodrome_icao"},
		"ended window": {
			routeRequest(regID, map[string]any{"etd_utc": "2026-12-20T10:00:00Z"}), http.StatusUnprocessableEntity, "departure_window_ended",
		},
		"ended window goes before the aircraft": {
			routeRequest(uuid.Must(uuid.NewV7()), map[string]any{"etd_utc": "2026-12-20T10:00:00Z"}),
			http.StatusUnprocessableEntity, "departure_window_ended",
		},
	} {
		rejected(send(http.MethodPost, "/api/flights", routeBody(t, tc.body)), tc.status, tc.code, name)
	}
	rejected(stranger(http.MethodPost, "/api/flights", routeBody(t, routeRequest(regID, nil))),
		http.StatusNotFound, "registration_not_found", "foreign aircraft")
}

func TestRouteFlights_FullQueueCreatesNothing(t *testing.T) {
	e := newJobsEnv(t, func(c *briefing.JobConfig) { c.MaxQueuedPerUser = 1 })
	send := e.signIn(e.ctx, t, "queue")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	createRoute(t, send, routeRequest(regID, nil))
	rows := e.storedRows(t)

	w := send(http.MethodPost, "/api/flights", routeBody(t, routeRequest(regID, nil)))

	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), string(api.ErrorCodeBriefingQueueFull))
	assert.Equal(t, rows, e.storedRows(t))
}

func TestRouteFlights_KeepsTextsAndWindow(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "texts-and-window")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)

	created := createRoute(t, send, routeRequest(regID, map[string]any{
		"title": "Christmas hop", "description": "with a friend", "etd_before_min": 30, "etd_after_min": 90,
	}))
	stored := sentFlight(t, send, created.Id)

	for _, flight := range []api.FlightDetail{created, stored} {
		assert.Equal(t, "Christmas hop", *flight.Title)
		assert.Equal(t, "with a friend", *flight.Description)
		assert.Equal(t, 30, *flight.EtdBeforeMin)
		assert.Equal(t, 90, *flight.EtdAfterMin)
	}
	e.run(t)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, created.Id).State)
	departure := roleRatings(t, sentFlight(t, send, created.Id))[api.Departure]
	assert.Equal(t, departure.TimeUtc.Add(-30*time.Minute), *departure.WindowStart)
	assert.Equal(t, departure.TimeUtc.Add(90*time.Minute), *departure.WindowEnd)
}

type logBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// failInserts makes the database refuse every new row of a table, until the returned function is called.
func failInserts(t *testing.T, table string) func() {
	t.Helper()

	owner, err := db.OpenPool(context.Background(), os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	t.Cleanup(owner.Close)
	exec := func(query string) {
		_, execErr := owner.Exec(context.Background(), query)
		require.NoError(t, execErr)
	}
	exec(`CREATE OR REPLACE FUNCTION app.fail_for_test() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'forced failure'; END $$`)
	exec(`CREATE TRIGGER fail_for_test BEFORE INSERT ON app.` + table +
		` FOR EACH ROW EXECUTE FUNCTION app.fail_for_test()`)
	return func() { exec(`DROP TRIGGER fail_for_test ON app.` + table) }
}

func TestRouteFlights_FailuresStoreNothingAndLogNoFileContent(t *testing.T) {
	logs := &logBuffer{}
	e := newLoggedJobsEnv(t, nil, logging.NewWithLevel(logs, slog.LevelDebug))
	send := e.signIn(e.ctx, t, "failures")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	points := routePoints()
	points[0][2], points[1][2] = "Hidden field", "Hidden town"
	body := routeBody(t, routeRequest(regID, map[string]any{"gpx_xml": routeGPX("Hidden tour", points...)}))

	// the job is the last row of a creation, after the route, its points and the flight
	restore := failInserts(t, "briefing_job")
	w := send(http.MethodPost, "/api/flights", body)
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Zero(t, e.storedRows(t), "no route, waypoint or flight stays")
	restore()

	w = send(http.MethodPost, "/api/flights", routeBody(t, routeRequest(regID, map[string]any{
		"flightplan_xml": `<DivelementsFlightPlanner name="Hidden tour">`,
	})))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())

	restore = failInserts(t, "briefing_snapshot")
	var fields map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &fields))
	failed := createRoute(t, send, fields)
	e.run(t)
	require.Equal(t, api.BriefingJobStateFailed, awaitRun(e.ctx, t, e.h, failed.Id).State)
	restore()
	succeeded := createRoute(t, send, fields)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, succeeded.Id).State)

	written := logs.String()
	assert.Contains(t, written, "forced failure", "the failures are logged")
	for _, content := range []string{
		"Hidden", "DivelementsFlightPlanner", "rtept", "RhumbLineRoute", "N463000", "Old town", "Spare field",
		"65 % - Performance",
	} {
		assert.NotContains(t, written, content)
	}
}

func TestRouteFlights_WithoutReferenceDataOrSettings(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "no-reference")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)

	asOwner(t, `DELETE FROM app.settings`)
	created := createRoute(t, send, routeRequest(regID, nil))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM app.settings`), "the defaults are stored")
	_, err := e.pool.Exec(e.ctx, `INSERT INTO app.flight (id, user_id, title, route_id, etd_utc, registration_id)
		SELECT uuidv7(), user_id, title, route_id, etd_utc, registration_id FROM app.flight WHERE id = $1`, created.Id)
	require.ErrorContains(t, err, "uq_flight_route_id")

	rows := e.storedRows(t)
	asOwner(t, `UPDATE reference.source_manifest SET current_version_id = NULL`)
	for name, registration := range map[string]uuid.UUID{"known": regID, "unknown": uuid.Must(uuid.NewV7())} {
		w := send(http.MethodPost, "/api/flights", routeBody(t, routeRequest(registration, nil)))
		assert.Equal(t, http.StatusServiceUnavailable, w.Code, name)
		assert.Contains(t, w.Body.String(), string(api.ErrorCodeReferenceDataMissing), name)
	}
	assert.Equal(t, rows, e.storedRows(t))
}
