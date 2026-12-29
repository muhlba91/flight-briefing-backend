package api_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/skydemon"
)

func requireValidation(t *testing.T, w *httptest.ResponseRecorder, code, field string) {
	t.Helper()

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	var rejection api.ValidationError
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rejection))
	require.NotEmpty(t, rejection.Messages)
	assert.Equal(t, code, rejection.Messages[0].Code)
	assert.Equal(t, field, *rejection.Messages[0].Field)
}

// gpxRoute is the route of routePlan from the .gpx file alone, with LZZ3 as its last point.
func gpxRoute(name string) string {
	return routeGPX(name, routePoints()...)
}

// dropAltitude removes the altitude from the leg which has the given one.
func dropAltitude(gpx, value string) string {
	return strings.Replace(gpx, `<extensions><level xmlns="http://www.skydemon.aero/gpxextensions" type="A" `+
		`value="`+value+`" /></extensions>`, "", 1)
}

func TestPreviewRoute_GPXAlone(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "alone")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)

	preview := previewRoute(t, send, map[string]any{
		"gpx_xml": routeGPX("Short hop", routePoints()[0], routePoints()[2]), "registration_id": regID,
		"etd_utc": "2026-12-26T10:00:00Z",
	})

	// two points leave no question
	assert.False(t, preview.LastPointRequired)
	require.Len(t, preview.Legs, 1)
	assert.Equal(t, 3000, *preview.Legs[0].AltitudeFt)
	assert.False(t, preview.Legs[0].AltitudeTyped)
	require.NotNil(t, preview.Destination)
	require.NotNil(t, preview.Totals)
	assert.NotNil(t, preview.Totals.EtaUtc)
	assert.Nil(t, preview.Alternate)
	assert.Nil(t, preview.FileEtdUtc)
	assert.Nil(t, preview.FileRegistration)
	assert.Empty(t, preview.Warnings)
}

func TestPreviewRoute_LastPoint(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "last")
	e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	read := func(name string, fields map[string]any) api.RoutePreview {
		body := map[string]any{"gpx_xml": gpxRoute(name), "etd_utc": "2026-12-26T10:00:00Z"}
		maps.Copy(body, fields)
		return previewRoute(t, send, body)
	}

	open := read("Hill tour", map[string]any{"alternate_icao": "LZZ1"})
	assert.True(t, open.LastPointRequired)
	assert.Nil(t, open.LastPointHint)
	assert.Len(t, open.Points, 4)
	assert.Equal(t, "LZZ3", *open.Points[3].Icao)
	assert.Empty(t, open.Legs)
	assert.Nil(t, open.Totals)
	assert.Nil(t, open.Destination)
	assert.Nil(t, open.Alternate)

	for name, want := range map[string]*api.RouteLastPoint{
		"Start field - Spare field": new(api.RouteLastPointDestination),
		"Start field - Nowhere":     nil,
	} {
		assert.Equal(t, want, read(name, nil).LastPointHint, name)
	}
	points := routePoints()
	points[2][2] = "Hill"
	hinted := previewRoute(t, send, map[string]any{"gpx_xml": routeGPX("Start field - hill", points...)})
	assert.Equal(t, new(api.RouteLastPointAlternate), hinted.LastPointHint)

	alternate := read("Hill tour", map[string]any{"last_point": "alternate"})
	assert.False(t, alternate.LastPointRequired)
	assert.Len(t, alternate.Points, 3)
	assert.Equal(t, "LZZ2", *alternate.Destination.Icao)
	assert.Equal(t, "LZZ3", *alternate.Alternate.Icao)
	assert.Equal(t, "Spare field", *alternate.Alternate.Name)

	// the answer is separate from the chosen alternate
	none := read("Hill tour", map[string]any{"last_point": "alternate", "alternate_icao": nil})
	assert.Len(t, none.Points, 3)
	assert.Nil(t, none.Alternate)

	destination := read("Hill tour", map[string]any{"last_point": "destination"})
	assert.Len(t, destination.Points, 4)
	require.Len(t, destination.Legs, 3)
	assert.Equal(t, "LZZ3", *destination.Destination.Icao)
	assert.Nil(t, destination.Alternate)
}

func TestPreviewRoute_FileDecidesTheLastPoint(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "contradiction")

	preview := previewRoute(t, send, map[string]any{
		"flightplan_xml": routePlan(""), "gpx_xml": gpxRoute(""), "last_point": "destination", "alternate_icao": "LZZ1",
	})

	assert.False(t, preview.LastPointRequired)
	assert.Len(t, preview.Points, 3)
	assert.Equal(t, "LZZ1", *preview.Alternate.Icao)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeLastPointReplaced)

	agreeing := previewRoute(t, send, map[string]any{
		"flightplan_xml": routePlan(""), "gpx_xml": gpxRoute(""), "last_point": "alternate",
	})
	assert.NotContains(t, warningCodes(agreeing), api.RouteWarningCodeLastPointReplaced)
}

func TestPreviewRoute_MissingAltitude(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "altitude")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	gpx := dropAltitude(routeGPX("", routePoints()[:3]...), "6000")

	missing := previewRoute(t, send, map[string]any{
		"gpx_xml": gpx, "last_point": "destination", "registration_id": regID,
	})

	require.Len(t, missing.Legs, 2)
	assert.Equal(t, 3000, *missing.Legs[0].AltitudeFt)
	assert.Nil(t, missing.Legs[1].AltitudeFt)
	for _, leg := range missing.Legs {
		assert.Nil(t, leg.TasKt)
		assert.Nil(t, leg.EteMin)
	}
	assert.Nil(t, missing.Totals.EteMin)
	assert.Contains(t, warningCodes(missing), api.RouteWarningCodeMissingAltitude)

	typed := previewRoute(t, send, map[string]any{
		"gpx_xml": gpx, "last_point": "destination", "missing_altitude_ft": 4500, "registration_id": regID,
	})
	assert.Equal(t, 3000, *typed.Legs[0].AltitudeFt)
	assert.False(t, typed.Legs[0].AltitudeTyped)
	assert.Equal(t, 4500, *typed.Legs[1].AltitudeFt)
	assert.True(t, typed.Legs[1].AltitudeTyped)
	assert.NotNil(t, typed.Totals.EteMin)
	assert.NotContains(t, warningCodes(typed), api.RouteWarningCodeMissingAltitude)
}

func TestPreviewRoute_CodeOfTheGPXFile(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "capitals")
	// all points are away from the aerodromes of the seed fixture
	points := [][4]string{
		{"46.6", "10.5", "", "lzy1"}, {"46.66", "10.85", "", "LZY2"}, {"46.9", "11.2", "", "LZY3"},
	}

	preview := previewRoute(t, send, map[string]any{
		"gpx_xml": routeGPX("", points...), "last_point": "destination",
	})

	assert.Nil(t, preview.Departure.Icao)
	assert.Nil(t, preview.Points[1].Icao, "a point along the route has no code of the file")
	assert.Equal(t, "LZY3", *preview.Destination.Icao)
}

func TestRouteFlights_FromTheGPXFile(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "gpx-only")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	gpx := dropAltitude(gpxRoute("Hill tour"), "6000")
	fields := map[string]any{"gpx_xml": gpx, "registration_id": regID, "etd_utc": "2026-12-26T10:00:00Z"}

	for _, tc := range []struct {
		name  string
		extra map[string]any
		code  string
		field string
	}{
		{"unanswered", map[string]any{"missing_altitude_ft": 4500}, "last_point_required", "last_point"},
		{"no altitude", map[string]any{"last_point": "alternate"}, "altitude_required", "missing_altitude_ft"},
		{"altitude above limit", map[string]any{"missing_altitude_ft": 60001}, "invalid_altitude", "missing_altitude_ft"},
		{"negative altitude", map[string]any{"missing_altitude_ft": -1}, "invalid_altitude", "missing_altitude_ft"},
		{"other answer", map[string]any{"last_point": "secret"}, "invalid_last_point", "last_point"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{}
			for _, m := range []map[string]any{fields, tc.extra} {
				maps.Copy(body, m)
			}
			w := send(http.MethodPost, "/api/flights", routeBody(t, body))

			requireValidation(t, w, tc.code, tc.field)
			assert.Zero(t, e.storedRows(t))
		})
	}

	fields["last_point"], fields["missing_altitude_ft"] = "alternate", 4500
	created := createRoute(t, send, fields)

	assert.Equal(t, "LZZ3", *created.AlternateIcao)
	require.Len(t, created.Route.Legs, 2)
	assert.True(t, created.Route.Legs[1].AltitudeTyped)
	stored := sentFlight(t, send, created.Id)
	assert.Equal(t, 4500, *stored.Route.Legs[1].AltitudeFt)
	assert.True(t, stored.Route.Legs[1].AltitudeTyped)
	assert.False(t, stored.Route.Legs[0].AltitudeTyped)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM app.route WHERE source_format = 'gpx'
		AND gpx_file IS NULL AND source_file = $1`, []byte(gpx)))
}

func TestCreateFlight_RouteValuesWithoutRoute(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "quick")
	for field, tc := range map[string]struct {
		value any
		code  string
	}{
		"last_point":          {"alternate", "last_point_without_route"},
		"missing_altitude_ft": {3000, "altitude_without_route"},
	} {
		w := send(http.MethodPost, "/api/flights", routeBody(t, map[string]any{
			"target_aerodrome": "LZZ1", "etd_utc": "2026-12-26T10:00:00Z", field: tc.value,
		}))

		requireValidation(t, w, tc.code, field)
	}
}

func TestPreviewRoute_OpenQuestionWithoutRouteName(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "unnamed")

	preview := previewRoute(t, send, map[string]any{"gpx_xml": gpxRoute("")})

	// the last point may be the alternate, so it is no part of the name
	assert.Equal(t, "LZZ1", preview.Name)
	assert.False(t, preview.NameFromFile)
}

func TestPreviewRoute_TwoPointsHaveNoAlternate(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "two")
	gpx := routeGPX("", routePoints()[0], routePoints()[2])

	for answer, warned := range map[string]bool{"alternate": true, "destination": false} {
		preview := previewRoute(t, send, map[string]any{"gpx_xml": gpx, "last_point": answer})

		assert.Len(t, preview.Points, 2, answer)
		assert.Nil(t, preview.Alternate, answer)
		assert.Equal(t, warned, slices.Contains(warningCodes(preview), api.RouteWarningCodeLastPointReplaced), answer)
	}
}

func TestPreviewRoute_PointLimit(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "limit")
	// 500 legs and the alternate
	points := slices.Repeat([][4]string{routePoints()[1]}, skydemon.MaxLegs+2)
	gpx := routeGPX("", points...)

	open := previewRoute(t, send, map[string]any{"gpx_xml": gpx})
	assert.Len(t, open.Points, skydemon.MaxLegs+2)
	alternate := previewRoute(t, send, map[string]any{"gpx_xml": gpx, "last_point": "alternate"})
	assert.Len(t, alternate.Legs, skydemon.MaxLegs)

	w := send(http.MethodPost, "/api/routes/preview", routeBody(t, map[string]any{
		"gpx_xml": gpx, "last_point": "destination",
	}))
	requireValidation(t, w, "too_many_legs", "gpx_xml")
}

func TestPreviewRoute_AlternateOfTheFlightPlanAlone(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "plan-alternate")

	preview := previewRoute(t, send, map[string]any{
		"flightplan_xml": routePlan(""), "gpx_xml": routeGPX("", routePoints()[:3]...), "last_point": "alternate",
	})

	assert.Equal(t, "LZZ2", *preview.Destination.Icao)
	assert.Equal(t, "LZZ3", *preview.Alternate.Icao)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeLastPointReplaced)
}

func TestRouteFlights_BothFilesWithMissingAltitude(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "both")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	fields := routeRequest(regID, map[string]any{"gpx_xml": dropAltitude(gpxRoute(""), "6000")})

	requireValidation(t, send(http.MethodPost, "/api/flights", routeBody(t, fields)),
		"altitude_required", "missing_altitude_ft")
	assert.Zero(t, e.storedRows(t))

	fields["missing_altitude_ft"] = 4500
	created := createRoute(t, send, fields)
	assert.True(t, created.Route.Legs[1].AltitudeTyped)

	changed := decodeFlight(t, send(http.MethodPatch, flightPath(created.Id), `{"alternate_icao": "LZZ1"}`))
	assert.True(t, changed.Route.Legs[1].AltitudeTyped)
	assert.Equal(t, 4500, *changed.Route.Legs[1].AltitudeFt)
	assert.False(t, changed.Route.Legs[0].AltitudeTyped)
}

// earlierRoute turns a route into one which was stored from a .flightplan file alone, with a flight level.
func (e jobsEnv) earlierRoute(t *testing.T) {
	t.Helper()

	owner, err := db.OpenPool(e.ctx, os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	t.Cleanup(owner.Close)
	_, err = owner.Exec(e.ctx, `UPDATE app.route SET source_format = 'flightplan', gpx_file = NULL,
		gpx_sha256 = NULL, plan_meta = plan_meta - 'typed_legs' - 'file_alternate'`)
	require.NoError(t, err)
	_, err = owner.Exec(e.ctx, `UPDATE app.route_waypoint SET altitude_ft = 6500, altitude_ref = 'fl' WHERE seq = 2`)
	require.NoError(t, err)
}

func TestRouteFlights_StoredFromAFlightPlanAlone(t *testing.T) {
	e := newJobsEnv(t, func(c *briefing.JobConfig) { c.RefreshCooldown = time.Nanosecond })
	send := e.signIn(e.ctx, t, "stored-before")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	created := createRoute(t, send, routeRequest(regID, nil))
	e.earlierRoute(t)
	path := flightPath(created.Id)
	requireLevels := func(flight api.FlightDetail) {
		t.Helper()
		require.Len(t, flight.Route.Legs, 2)
		assert.Equal(t, 6500, *flight.Route.Legs[1].AltitudeFt)
		assert.Equal(t, api.RouteAltitudeRefFl, flight.Route.Legs[1].AltitudeRef)
		assert.False(t, flight.Route.Legs[1].AltitudeTyped)
		assert.NotNil(t, flight.Route.Totals.EtaUtc)
	}

	requireLevels(sentFlight(t, send, created.Id))
	e.run(t)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, created.Id).State)
	require.Equal(t, http.StatusAccepted, send(http.MethodPost, path+"/refresh", "").Code)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, created.Id).State)
	requireLevels(sentFlight(t, send, created.Id))
	requireLevels(decodeFlight(t, send(http.MethodPatch, path, `{"alternate_icao": "LZZ1"}`)))
}

func TestUpdateFlight_KeepsTheAlternateOfAnEarlierRoute(t *testing.T) {
	// the alternate of the files is away from the aerodromes of the seed fixture
	plan := strings.NewReplacer("N461200", "N461800").Replace(routePlan(""))
	points := routePoints()
	points[3] = [4]string{"46.3", points[3][1], "Far field", "LZY8"}

	for name, between := range map[string]string{
		"another alternate": `{"alternate_icao": "LZZ3"}`,
		"no alternate":      `{"alternate_icao": null}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newJobsEnv(t, nil)
			send := e.signIn(e.ctx, t, "kept")
			regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
			created := createRoute(t, send, routeRequest(regID, map[string]any{
				"flightplan_xml": plan, "gpx_xml": routeGPX("", points...),
			}))
			e.earlierRoute(t)
			path := flightPath(created.Id)

			decodeFlight(t, send(http.MethodPatch, path, between))
			back := decodeFlight(t, send(http.MethodPatch, path, `{"alternate_icao": "LZY8"}`))

			assert.Equal(t, "Far field", *back.Route.Alternate.Name)
			require.NotNil(t, back.Route.Alternate.Lat)
			assert.InDelta(t, 46.3, *back.Route.Alternate.Lat, 1e-9)
		})
	}
}
