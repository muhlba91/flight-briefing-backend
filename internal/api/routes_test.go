package api_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/skydemon"
)

const (
	// the aerodromes LZZ1, LZZ2 and LZZ3 of the seed fixture.
	routeStart     = "N463000.00 E0103000.00"
	routeTown      = "N463900.00 E0105100.00"
	routeEnd       = "N464800.00 E0111200.00"
	routeAlternate = "N461200.00 E0105400.00"
	// 2026-12-26T10:00:00Z and 2026-12-20T10:00:00Z.
	routeTime     = `Time="134427528000000000"`
	routePastTime = `Time="134422344000000000"`
)

// routePlan is a route from LZZ1 over a town to LZZ2 with LZZ3 as alternate.
func routePlan(attributes string) string {
	return `<DivelementsFlightPlanner><Aircraft Registration="zz-tst1" />
<PrimaryRoute Rules="Vfr" CruiseProfile="65 % - Performance" Level="3000" Start="` + routeStart +
		`" StartType="Aerodrome" ` + attributes + `>
<RhumbLineRoute To="` + routeTown + `" ToType="Town" Level="MSL" />
<RhumbLineRoute To="` + routeEnd + `" ToType="Aerodrome" Level="6000" />
<Alternate To="` + routeAlternate + `" ToType="Aerodrome" Level="MSL" />
</PrimaryRoute></DivelementsFlightPlanner>`
}

// routeAltitude is that of a leg of routePlan, and of the leg to its alternate.
func routeAltitude(leg int) string {
	if leg == 1 {
		return "6000"
	}
	return "3000"
}

// gpxOf returns the .gpx file of the route of a .flightplan file, without names and codes.
func gpxOf(plan string) (string, bool) {
	parsed, err := skydemon.ParseFlightPlan(plan)
	if err != nil {
		return "", false
	}
	positions := parsed.Points
	if parsed.Alternate != nil {
		positions = append(positions, *parsed.Alternate)
	}
	points := make([][4]string, 0, len(positions))
	for _, p := range positions {
		points = append(points, [4]string{
			strconv.FormatFloat(p.Lat, 'f', 6, 64), strconv.FormatFloat(p.Lon, 'f', 6, 64), "", "",
		})
	}
	return routeGPX("", points...), true
}

// withGPX adds the .gpx file of the .flightplan file of a request which has none.
func withGPX(fields map[string]any) map[string]any {
	plan, _ := fields["flightplan_xml"].(string)
	if _, sent := fields["gpx_xml"]; sent {
		return fields
	}
	gpx, ok := gpxOf(plan)
	if !ok {
		return fields
	}
	out := maps.Clone(fields)
	out["gpx_xml"] = gpx
	return out
}

func routeGPX(name string, points ...[4]string) string {
	var out strings.Builder
	out.WriteString(`<gpx xmlns="http://www.topografix.com/GPX/1/1" version="1.1"><rte><name>` + name + `</name>`)
	for i, p := range points {
		out.WriteString(`<rtept lat="` + p[0] + `" lon="` + p[1] + `"><name>` + p[2] + `</name><sym>` + p[3] +
			`</sym>`)
		// the last point starts no leg
		if i < len(points)-1 {
			out.WriteString(`<extensions><level xmlns="http://www.skydemon.aero/gpxextensions" type="A" value="` +
				routeAltitude(i) + `" /></extensions>`)
		}
		out.WriteString(`</rtept>`)
	}
	out.WriteString(`</rte></gpx>`)
	return out.String()
}

func routePoints() [][4]string {
	return [][4]string{
		{"46.5", "10.5", "Start field", "LZZ1"},
		{"46.65", "10.85", "Old town", "T"},
		{"46.8", "11.2", "", "LZZ2"},
		{"46.2", "10.9", "Spare field", "LZZ3"},
	}
}

func routeBody(t *testing.T, fields map[string]any) string {
	t.Helper()

	body, err := json.Marshal(fields)
	require.NoError(t, err)
	return string(body)
}

func previewRoute(t *testing.T, send sender, fields map[string]any) api.RoutePreview {
	t.Helper()

	w := send(http.MethodPost, "/api/routes/preview", routeBody(t, withGPX(fields)))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var preview api.RoutePreview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &preview))
	return preview
}

func warningCodes(preview api.RoutePreview) []api.RouteWarningCode {
	codes := []api.RouteWarningCode{}
	for _, w := range preview.Warnings {
		codes = append(codes, w.Code)
	}
	return codes
}

// routeAircraft creates a registration with a cruise table of 100 kt at 2000 ft, 110 kt at 4000 ft and 130 kt
// at 8000 ft, and a default speed of 114 kt.
func (e jobsEnv) routeAircraft(t *testing.T, code, registration string, active, confirmed bool) uuid.UUID {
	t.Helper()

	return e.createAircraft(t, code, registration, active, confirmed, routeAircraftData())
}

func routeAircraftData() api.AircraftTypeData {
	data := sampleAircraftTypeData(17)
	points := []map[string]any{}
	for _, p := range [][2]float64{{2000, 100}, {4000, 110}, {8000, 130}} {
		points = append(points, map[string]any{"pressure_alt_ft": p[0], "tas_kt": p[1], "fuel_flow_l_h": 30})
	}
	data.CruiseProfiles = &api.AircraftTypeCruiseProfiles{Profiles: &map[string]api.AircraftCruiseProfile{
		"65_performance": {Label: strPtr("65 % performance"), Points: &points},
	}}
	data.CruiseDefault.Profile = strPtr("65_performance")
	return data
}

func (e jobsEnv) createAircraft(
	t *testing.T, code, registration string, active, confirmed bool, data api.AircraftTypeData,
) uuid.UUID {
	t.Helper()

	typeResp, err := e.h.CreateAircraftType(e.ctx, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{Code: code, Name: "Route trainer", Data: data},
	})
	require.NoError(t, err)
	created, ok := typeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok, "unexpected type response %T", typeResp)
	regResp, err := e.h.CreateRegistration(e.ctx, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: registration, TypeId: created.Id, Active: active, Data: sampleRegistrationData(710),
		},
	})
	require.NoError(t, err)
	registered, ok := regResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok, "unexpected registration response %T", regResp)
	if confirmed {
		_, err = e.h.ConfirmAircraftTypeRevision(e.ctx,
			api.ConfirmAircraftTypeRevisionRequestObject{Id: created.Id, Rev: 1})
		require.NoError(t, err)
		_, err = e.h.ConfirmRegistrationRevision(e.ctx,
			api.ConfirmRegistrationRevisionRequestObject{Id: registered.Id, Rev: 1})
		require.NoError(t, err)
	}
	return registered.Id
}

func (e jobsEnv) storedRows(t *testing.T) int {
	t.Helper()

	var rows int
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM app.route) +
		(SELECT count(*) FROM app.route_waypoint) + (SELECT count(*) FROM app.flight)`).Scan(&rows))
	return rows
}

func TestPreviewRoute_DistancesAndTimes(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "route")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)

	preview := previewRoute(t, send, map[string]any{"flightplan_xml": routePlan(routeTime)})

	assert.Equal(t, "LZZ1 → LZZ2", preview.Name)
	require.Len(t, preview.Points, 3)
	assert.Equal(t, "LZZ1", *preview.Departure.Icao)
	assert.Equal(t, "Alpha Airfield", *preview.Departure.Name)
	assert.True(t, preview.Departure.ReferenceData)
	assert.Equal(t, "LZZ2", *preview.Destination.Icao)
	assert.Equal(t, api.RoutePointKindUnknown, preview.Points[1].Kind)
	assert.Nil(t, preview.Points[1].Icao)

	require.Len(t, preview.Legs, 2)
	assert.InDelta(t, 17.0227, preview.Legs[0].DistanceNm, 1e-3)
	assert.Equal(t, 58, preview.Legs[0].CourseDeg)
	assert.Equal(t, 3000, *preview.Legs[0].AltitudeFt)
	assert.Equal(t, api.RouteAltitudeRefAmsl, preview.Legs[0].AltitudeRef)
	assert.InDelta(t, 105, *preview.Legs[0].TasKt, 1e-9)
	assert.Equal(t, api.RouteTASSourceCruiseProfile, *preview.Legs[0].TasSource)
	assert.InDelta(t, 9.7273, *preview.Legs[0].EteMin, 1e-3)
	assert.InDelta(t, 120, *preview.Legs[1].TasKt, 1e-9)

	totals := preview.Totals
	assert.InDelta(t, 34.0115, totals.DistanceNm, 1e-3)
	assert.Equal(t, 19, *totals.EteMin)
	assert.Equal(t, time.Date(2026, time.December, 26, 10, 19, 0, 0, time.UTC), totals.EtaUtc.UTC())
	assert.InDelta(t, 38.0982, *totals.AlternateDistanceNm, 1e-3)
	assert.Equal(t, 20, *totals.AlternateEteMin)
	assert.Equal(t, time.Date(2026, time.December, 26, 10, 39, 0, 0, time.UTC), totals.AlternateEtaUtc.UTC())
	assert.Equal(t, api.RouteEtaBasisStillAir, totals.EtaBasis)

	require.NotNil(t, preview.Alternate)
	assert.Equal(t, "LZZ3", *preview.Alternate.Icao)
	assert.Equal(t, preview.FileEtdUtc, preview.EtdUtc)
	assert.Equal(t, "zz-tst1", *preview.FileRegistration)
	assert.Equal(t, api.RouteAircraft{
		RegistrationId: regID, Registration: "ZZ-TST1", TypeCode: "ZZT", Source: api.RouteAircraftSourceFlightplan,
	}, *preview.Aircraft)
	assert.Empty(t, preview.Warnings)
	assert.Zero(t, e.storedRows(t))
}

func TestPreviewRoute_GPXAddsNamesAndCodes(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "gpx")

	preview := previewRoute(t, send, map[string]any{
		"flightplan_xml": routePlan(""), "gpx_xml": routeGPX("Hill tour", routePoints()...),
	})

	assert.Equal(t, "Hill tour", preview.Name)
	assert.True(t, preview.NameFromFile)
	require.Len(t, preview.Points, 3)
	assert.Len(t, preview.Legs, 2)
	assert.Equal(t, "Start field", *preview.Points[0].Name)
	assert.Equal(t, "T", *preview.Points[1].Code)
	assert.Nil(t, preview.Points[1].Icao)
	assert.Equal(t, "Bravo Regional", *preview.Points[2].Name)
	assert.Equal(t, "Spare field", *preview.Alternate.Name)
}

func TestPreviewRoute_PointsWithoutReferenceData(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "unknown")
	// all points are moved by about 6 NM, away from the aerodromes of the seed fixture
	plan := strings.NewReplacer("N463000", "N463600", "N464800", "N465400", "N461200", "N461800").
		Replace(routePlan(""))
	points := routePoints()
	points[0][0], points[2][0], points[3][0] = "46.6", "46.9", "46.3"
	points[0][3], points[2][3], points[3][3] = "LZY1", "T", "LZY3"

	preview := previewRoute(t, send, map[string]any{
		"flightplan_xml": plan, "gpx_xml": routeGPX("", points...),
	})

	assert.Equal(t, "LZY1 → 46.9000, 11.2000", preview.Name)
	assert.Equal(t, "LZY1", *preview.Departure.Icao)
	assert.False(t, preview.Departure.ReferenceData)
	assert.Nil(t, preview.Destination.Icao)
	assert.InDelta(t, 46.9, preview.Destination.Lat, 1e-9)
	assert.Equal(t, "LZY3", *preview.Alternate.Icao)
	assert.False(t, preview.Alternate.ReferenceData)
	assert.NotNil(t, preview.Totals.AlternateDistanceNm)
	messages := []string{}
	for _, w := range preview.Warnings {
		if w.Code == api.RouteWarningCodeUnknownAerodrome {
			messages = append(messages, w.Message)
		}
	}
	require.Len(t, messages, 3)
	assert.Contains(t, messages[0], "departure LZY1")
	assert.Contains(t, messages[1], "destination 46.9000, 11.2000")
	assert.Contains(t, messages[2], "alternate LZY3")

	// chosen again, the alternate of the file keeps its position
	chosen := previewRoute(t, send, map[string]any{
		"flightplan_xml": plan, "gpx_xml": routeGPX("", points...), "alternate_icao": "LZY3",
	})
	assert.Equal(t, preview.Alternate, chosen.Alternate)
	assert.Equal(t, preview.Totals, chosen.Totals)

	// codes of aerodromes which the reference data has elsewhere
	points[0][3], points[3][3] = "LZZ1", "LZZ3"
	elsewhere := map[string]any{"flightplan_xml": plan, "gpx_xml": routeGPX("", points...)}
	preview = previewRoute(t, send, elsewhere)
	assert.Nil(t, preview.Departure.Icao)
	assert.Nil(t, preview.Alternate.Icao)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeAerodromeCodeMismatch)
	elsewhere["alternate_icao"] = "LZZ3"
	preview = previewRoute(t, send, elsewhere)
	assert.True(t, preview.Alternate.ReferenceData)
	assert.InDelta(t, 46.2, *preview.Alternate.Lat, 1e-9)
}

func TestPreviewRoute_ChosenAlternateWithoutData(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "chosen")
	points := routePoints()
	points[3][2], points[3][3] = strings.Repeat("x", 81), "LZY3"
	choose := func(icao string) api.RoutePreview {
		return previewRoute(t, send, map[string]any{
			"flightplan_xml": routePlan(""), "gpx_xml": routeGPX("", points...), "alternate_icao": icao,
		})
	}

	// the reference data has another aerodrome at the point of the file
	named := choose("LZY3")
	assert.Equal(t, "LZY3", *named.Alternate.Icao)
	assert.Nil(t, named.Alternate.Lat)
	assert.Contains(t, warningCodes(named), api.RouteWarningCodeUnknownAerodrome)

	// a code which the file cannot give does not remove the chosen one
	points[3][0], points[3][3] = "46.3", "LZY3&#10;"
	moved := previewRoute(t, send, map[string]any{
		"flightplan_xml": strings.Replace(routePlan(""), "N461200", "N461800", 1),
		"gpx_xml":        routeGPX("", points...), "alternate_icao": "LZY3",
	})
	assert.Equal(t, "LZY3", *moved.Alternate.Icao)
	assert.Nil(t, moved.Alternate.Lat)
	points = routePoints()
	points[3][2], points[3][3] = strings.Repeat("x", 81), "LZY3"

	// no warning about the unusable name of the alternate which is replaced
	assert.NotContains(t, warningCodes(choose("LZZQ")), api.RouteWarningCodeInvalidName)
}

func TestPreviewRoute_AerodromeMatch(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "match")
	departure := func(position string, points [][4]string) api.RoutePreview {
		fields := map[string]any{"flightplan_xml": strings.ReplaceAll(routePlan(""), routeStart, position)}
		if points != nil {
			fields["gpx_xml"] = routeGPX("", points...)
		}
		return previewRoute(t, send, fields)
	}

	// 0.0082 degrees of latitude are 0.49 NM, 0.0085 degrees are 0.51 NM
	assert.True(t, departure("N463029.50 E0103000.00", nil).Departure.ReferenceData)
	assert.False(t, departure("N463030.60 E0103000.00", nil).Departure.ReferenceData)

	points := routePoints()
	// a code which is not written in capitals is no ICAO code
	points[0][0], points[0][3] = "46.6", "Echo"
	plan := routePlan("")
	other := previewRoute(t, send, map[string]any{
		"flightplan_xml": strings.ReplaceAll(plan, "N463000", "N463600"), "gpx_xml": routeGPX("", points...),
	})
	assert.Nil(t, other.Departure.Icao)
	assert.Contains(t, warningCodes(other), api.RouteWarningCodeUnknownAerodrome)

	points[0][0], points[0][3] = "46.5", "LZZX"
	preview := departure(routeStart, points)
	assert.Equal(t, "LZZ1", *preview.Departure.Icao)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeAerodromeCodeMismatch)
}

func TestPreviewRoute_AerodromesAlongTheRoute(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "along")
	along := func(position string) api.RoutePreview {
		return previewRoute(t, send, map[string]any{
			"flightplan_xml": strings.ReplaceAll(routePlan(""), routeTown, position),
		})
	}

	known := along(routeAlternate)
	assert.Equal(t, "LZZ3", *known.Points[1].Icao)
	assert.Equal(t, api.RoutePointKindAerodrome, known.Points[1].Kind)
	assert.True(t, known.Points[1].ReferenceData)
	assert.Equal(t, "LZZ2", *known.Destination.Icao)

	unknown := along(routeTown)
	assert.Nil(t, unknown.Points[1].Icao)
	assert.False(t, unknown.Points[1].ReferenceData)
	assert.NotContains(t, warningCodes(unknown), api.RouteWarningCodeUnknownAerodrome)
}

func TestPreviewRoute_CloseAerodromes(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "close")
	owner, err := db.OpenPool(e.ctx, os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	t.Cleanup(owner.Close)
	// 0.3 NM north of LZZ1
	_, err = owner.Exec(e.ctx, `INSERT INTO reference.aerodrome SELECT (jsonb_populate_record(a,
		'{"icao": "LZZ9", "name": "Next field", "lat": 46.505}' || jsonb_build_object('id', uuidv7()))).* FROM reference.aerodrome a WHERE icao = 'LZZ1'`)
	require.NoError(t, err)

	nearest := previewRoute(t, send, map[string]any{"flightplan_xml": routePlan("")})
	assert.Equal(t, "LZZ1", *nearest.Departure.Icao)
	assert.Contains(t, warningCodes(nearest), api.RouteWarningCodeAmbiguousAerodrome)

	points := routePoints()
	points[0][3] = "LZZ9"
	named := previewRoute(t, send, map[string]any{
		"flightplan_xml": routePlan(""), "gpx_xml": routeGPX("", points...),
	})
	assert.Equal(t, "LZZ9", *named.Departure.Icao)
	assert.NotContains(t, warningCodes(named), api.RouteWarningCodeAmbiguousAerodrome)

	points[0][3] = "LZY9"
	other := previewRoute(t, send, map[string]any{
		"flightplan_xml": routePlan(""), "gpx_xml": routeGPX("", points...),
	})
	assert.Contains(t, warningCodes(other), api.RouteWarningCodeAerodromeCodeMismatch)
	assert.NotContains(t, warningCodes(other), api.RouteWarningCodeAmbiguousAerodrome)

	// only the departure is a landing, not the aerodrome along the route
	along := previewRoute(t, send, map[string]any{
		"flightplan_xml": strings.ReplaceAll(routePlan(""), routeTown, routeStart),
	})
	assert.Equal(t, "LZZ1", *along.Points[1].Icao)
	ambiguous := 0
	for _, code := range warningCodes(along) {
		if code == api.RouteWarningCodeAmbiguousAerodrome {
			ambiguous++
		}
	}
	assert.Equal(t, 1, ambiguous)
}

func TestPreviewRoute_AlternateEqualsDestination(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "same")
	plan := strings.ReplaceAll(routePlan(""), routeAlternate, routeEnd)

	for name, fields := range map[string]map[string]any{
		"of the file":    {"flightplan_xml": plan},
		"of the request": {"flightplan_xml": routePlan(""), "alternate_icao": "lzz2"},
	} {
		t.Run(name, func(t *testing.T) {
			preview := previewRoute(t, send, fields)
			assert.Contains(t, warningCodes(preview), api.RouteWarningCodeAlternateEqualsDestination)
			assert.Equal(t, "LZZ2", *preview.Alternate.Icao)
		})
	}
}

func TestPreviewRoute_CloseWithoutCodes(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "near")
	near := func(alternate string) []api.RouteWarningCode {
		plan := strings.NewReplacer(routeEnd, "N465400.00 E0111200.00", routeAlternate, alternate).
			Replace(routePlan(""))
		return warningCodes(previewRoute(t, send, map[string]any{"flightplan_xml": plan}))
	}

	// 0.05 NM and 0.2 NM north of the destination
	assert.Contains(t, near("N465403.00 E0111200.00"), api.RouteWarningCodeAlternateEqualsDestination)
	assert.NotContains(t, near("N465412.00 E0111200.00"), api.RouteWarningCodeAlternateEqualsDestination)
}

func TestPreviewRoute_RoundTrip(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "round")

	preview := previewRoute(t, send, map[string]any{
		"flightplan_xml": strings.ReplaceAll(routePlan(""), routeEnd, routeStart),
	})

	assert.Equal(t, "LZZ1 local", preview.Name)
}

func TestPreviewRoute_UnverifiedAircraft(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "unverified")
	unverified := func(id uuid.UUID) bool {
		return previewRoute(t, send, map[string]any{
			"flightplan_xml": routePlan(""), "registration_id": id,
		}).Aircraft.Unverified
	}
	confirmType := func(id uuid.UUID) {
		var typeID uuid.UUID
		require.NoError(
			t,
			e.pool.QueryRow(e.ctx, "SELECT type_id FROM app.registration WHERE id = $1", id).Scan(&typeID),
		)
		_, err := e.h.ConfirmAircraftTypeRevision(
			e.ctx,
			api.ConfirmAircraftTypeRevisionRequestObject{Id: typeID, Rev: 1},
		)
		require.NoError(t, err)
	}
	confirmRegistration := func(id uuid.UUID) {
		_, err := e.h.ConfirmRegistrationRevision(e.ctx, api.ConfirmRegistrationRevisionRequestObject{Id: id, Rev: 1})
		require.NoError(t, err)
	}
	onlyType := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, false)
	onlyRegistration := e.routeAircraft(t, "ZZU", "ZZ-TST2", true, false)

	confirmType(onlyType)
	confirmRegistration(onlyRegistration)
	assert.True(t, unverified(onlyType))
	assert.True(t, unverified(onlyRegistration))

	confirmRegistration(onlyType)
	assert.False(t, unverified(onlyType))
}

func TestPreviewRoute_UnusableCruiseSpeed(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "slow")
	data := routeAircraftData()
	data.CruiseProfiles, data.CruiseDefault.TasKt = nil, 1e-300
	e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, data)

	preview := previewRoute(t, send, map[string]any{"flightplan_xml": routePlan(routeTime)})

	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeNoCruiseSpeed)
	assert.Nil(t, preview.Legs[0].EteMin)
	assert.Nil(t, preview.Totals.EtaUtc)
}

func TestPreviewRoute_RegistrationWithControlCharacter(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "tab")
	e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)

	preview := previewRoute(t, send, map[string]any{
		"flightplan_xml": strings.Replace(routePlan(""), "zz-tst1", "zz-tst1&#9;", 1),
	})

	assert.Nil(t, preview.FileRegistration)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeInvalidName)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeUnmatchedRegistration)
}

func TestPreviewRoute_MalformedOrWithoutSession(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "malformed")
	assert.Equal(t, http.StatusBadRequest, send(http.MethodPost, "/api/routes/preview", `{"flightplan_xml":`).Code)

	response, err := e.h.PreviewRoute(t.Context(), api.PreviewRouteRequestObject{
		Body: &api.RoutePreviewRequest{GpxXml: routeGPX("", routePoints()...)},
	})
	require.NoError(t, err)
	assert.IsType(t, api.PreviewRoute401JSONResponse{}, response)
}

func TestPreviewRoute_ReplacedValues(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "replaced")
	e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	other := e.routeAircraft(t, "ZZU", "ZZ-TST2", true, true)
	fields := func(name string, value any) map[string]any {
		return map[string]any{"flightplan_xml": routePlan(routeTime), name: value}
	}

	preview := previewRoute(t, send, fields("registration_id", other))
	assert.Equal(t, other, preview.Aircraft.RegistrationId)
	assert.Equal(t, api.RouteAircraftSourceRequested, preview.Aircraft.Source)

	preview = previewRoute(t, send, fields("etd_utc", "2026-12-27T08:00:00Z"))
	assert.Equal(t, time.Date(2026, time.December, 27, 8, 19, 0, 0, time.UTC), preview.Totals.EtaUtc.UTC())
	assert.Equal(t, time.Date(2026, time.December, 26, 10, 0, 0, 0, time.UTC), preview.FileEtdUtc.UTC())

	for _, name := range []string{"registration_id", "etd_utc"} {
		preview = previewRoute(t, send, fields(name, nil))
		assert.Equal(t, api.RouteAircraftSourceFlightplan, preview.Aircraft.Source)
		assert.Equal(t, preview.FileEtdUtc, preview.EtdUtc)
	}

	preview = previewRoute(t, send, fields("alternate_icao", nil))
	assert.Nil(t, preview.Alternate)
	assert.Nil(t, preview.Totals.AlternateDistanceNm)
	assert.Nil(t, preview.Totals.AlternateEteMin)

	preview = previewRoute(t, send, fields("alternate_icao", "LZZ1"))
	assert.Equal(t, "LZZ1", *preview.Alternate.Icao)
	assert.InDelta(t, 46.5, *preview.Alternate.Lat, 1e-9)
	assert.InDelta(t, 34.0114, *preview.Totals.AlternateDistanceNm, 1e-3)

	preview = previewRoute(t, send, fields("alternate_icao", "LZZQ"))
	assert.Equal(t, "LZZQ", *preview.Alternate.Icao)
	assert.Nil(t, preview.Alternate.Lat)
	assert.Nil(t, preview.Totals.AlternateDistanceNm)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeUnknownAerodrome)
}

func TestPreviewRoute_DepartureTime(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "time")
	e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)

	for name, tc := range map[string]struct {
		fields map[string]any
		code   api.RouteWarningCode
	}{
		"none":         {map[string]any{"flightplan_xml": routePlan("")}, api.RouteWarningCodeMissingEtd},
		"past in file": {map[string]any{"flightplan_xml": routePlan(routePastTime)}, api.RouteWarningCodeEtdInPast},
		"past chosen": {
			map[string]any{"flightplan_xml": routePlan(routeTime), "etd_utc": "2026-12-26T09:00:00Z"},
			api.RouteWarningCodeEtdInPast,
		},
	} {
		t.Run(name, func(t *testing.T) {
			preview := previewRoute(t, send, tc.fields)
			assert.Equal(t, []api.RouteWarningCode{tc.code}, warningCodes(preview))
			assert.Nil(t, preview.EtdUtc)
			assert.Nil(t, preview.Totals.EtaUtc)
			assert.Nil(t, preview.Totals.AlternateEtaUtc)
			assert.Equal(t, 19, *preview.Totals.EteMin)
		})
	}
	past := previewRoute(t, send, map[string]any{"flightplan_xml": routePlan(routePastTime)})
	assert.Equal(t, time.Date(2026, time.December, 20, 10, 0, 0, 0, time.UTC), past.FileEtdUtc.UTC())

	// a seed with its own end of validity, before the departure
	ownerPool, err := db.OpenPool(e.ctx, os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	t.Cleanup(ownerPool.Close)
	fixture, err := os.ReadFile("../../deploy/dev/seed-fixture.yaml")
	require.NoError(t, err)
	ending := strings.Replace(string(fixture), `edition_valid_to: "2999-12-31"`, `edition_valid_to: "2027-02-28"`, 1)
	require.NotEqual(t, string(fixture), ending)
	_, err = db.LoadSeedBytes(e.ctx, ownerPool, []byte(ending), db.SeedOptions{})
	require.NoError(t, err)

	outside := previewRoute(t, send, map[string]any{
		"flightplan_xml": routePlan(""), "etd_utc": "2027-03-01T10:00:00Z",
	})
	assert.Equal(t, []api.RouteWarningCode{api.RouteWarningCodeReferenceDataNotCurrent}, warningCodes(outside))
}

func TestPreviewRoute_AircraftOrder(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "order")
	plan := map[string]any{"flightplan_xml": routePlan("")}

	preview := previewRoute(t, send, plan)
	assert.Nil(t, preview.Aircraft)
	assert.Nil(t, preview.Totals.EteMin)
	assert.Nil(t, preview.Totals.AlternateEteMin)
	assert.Nil(t, preview.Legs[0].TasKt)
	assert.Nil(t, preview.Legs[0].EteMin)
	assert.InDelta(t, 34.0115, preview.Totals.DistanceNm, 1e-3)
	assert.NotNil(t, preview.Totals.AlternateDistanceNm)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeNoAircraft)

	// the inactive aircraft of the file does not count
	e.routeAircraft(t, "ZZI", "ZZ-TST1", false, true)
	used := e.routeAircraft(t, "ZZL", "ZZ-LAST", true, true)
	preferred := e.routeAircraft(t, "ZZP", "ZZ-PREF", true, false)
	queueCreate(e.ctx, t, e.h, api.CreateFlightRequest{
		TargetAerodrome: "LZZ1", EtdUtc: e.etd, RegistrationId: &used,
	})
	preview = previewRoute(t, send, plan)
	assert.Equal(t, used, preview.Aircraft.RegistrationId)
	assert.Equal(t, api.RouteAircraftSourceLastUsed, preview.Aircraft.Source)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeUnmatchedRegistration)

	_, err := e.h.PatchSettings(e.ctx, api.PatchSettingsRequestObject{
		Body: &api.SettingsPatch{PreferredRegistrationId: api.Patch[openapi_types.UUID]{Set: true, Value: &preferred}},
	})
	require.NoError(t, err)
	preview = previewRoute(t, send, plan)
	assert.Equal(t, preferred, preview.Aircraft.RegistrationId)
	assert.Equal(t, api.RouteAircraftSourcePreferred, preview.Aircraft.Source)
	assert.True(t, preview.Aircraft.Unverified)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeAircraftUnverified)

	ofFile := e.routeAircraft(t, "ZZG", "ZZ-FILE", true, true)
	preview = previewRoute(t, send, map[string]any{
		"flightplan_xml": strings.Replace(routePlan(""), "zz-tst1", "zz-file", 1),
	})
	assert.Equal(t, ofFile, preview.Aircraft.RegistrationId)
	assert.Equal(t, api.RouteAircraftSourceFlightplan, preview.Aircraft.Source)
}

func TestPreviewRoute_SpeedWarnings(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "speed")
	e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)

	// the setting of the file is not read
	preview := previewRoute(t, send, map[string]any{
		"flightplan_xml": strings.ReplaceAll(routePlan(routeTime), "65 % - Performance", "40 %"),
	})
	assert.InDelta(t, 105, *preview.Legs[0].TasKt, 1e-9)
	assert.Equal(t, "65_performance", preview.PerfOptions.Default)
	assert.Empty(t, preview.Warnings)

	gpx, ok := gpxOf(routePlan(routeTime))
	require.True(t, ok)
	preview = previewRoute(t, send, map[string]any{
		"flightplan_xml": routePlan(routeTime),
		"gpx_xml":        strings.ReplaceAll(gpx, `value="6000"`, `value="9500"`),
	})
	assert.InDelta(t, 130, *preview.Legs[1].TasKt, 1e-9)
	assert.Equal(t, api.RouteTASSourceCruiseProfileClamped, *preview.Legs[1].TasSource)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeAltitudeOutsideCruiseTable)
}

func TestPreviewRoute_WithoutCruiseSetting(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "setting")
	e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, sampleAircraftTypeData(17))

	preview := previewRoute(t, send, map[string]any{"flightplan_xml": routePlan(routeTime)})

	assert.Nil(t, preview.PerfOptions)
	assert.Equal(t, api.RouteTASSourceAircraftCruiseDefault, *preview.Legs[0].TasSource)
	assert.Equal(t, 18, *preview.Totals.EteMin)
	assert.Contains(t, preview.Warnings, api.RouteWarning{
		Code:    api.RouteWarningCodeCruiseProfileFallback,
		Message: "no cruise setting is chosen, so the default cruise speed of the aircraft is used",
	})
}

func TestPreviewRoute_UnusableTexts(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "texts")
	points := routePoints()
	points[0][2] = "two&#10;lines"
	points[1][2] = strings.Repeat("n", 81)
	points[2][2] = "&#x202E;reversed"

	for name, route := range map[string]string{
		"control character before trimming": "Tour&#10;",
		"only invisible characters":         "\u200b\u3164",
		"too long":                          strings.Repeat("n", 81),
	} {
		t.Run(name, func(t *testing.T) {
			preview := previewRoute(t, send, map[string]any{
				"flightplan_xml": routePlan(""), "gpx_xml": routeGPX(route, points...),
			})
			assert.Equal(t, "LZZ1 → LZZ2", preview.Name)
			assert.False(t, preview.NameFromFile)
			assert.Equal(t, "Alpha Airfield", *preview.Points[0].Name)
			assert.Nil(t, preview.Points[1].Name)
			assert.Equal(t, "Bravo Regional", *preview.Points[2].Name)
			assert.Contains(t, warningCodes(preview), api.RouteWarningCodeInvalidName)
		})
	}
}

func TestPreviewRoute_Rejects(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "rejects")
	inactive := e.routeAircraft(t, "ZZI", "ZZ-TST1", false, true)
	foreignSend := e.signIn(e.foreign, t, "stranger")
	foreign := e.routeAircraft(t, "ZZF", "ZZ-TST2", true, true)
	deleted := e.routeAircraft(t, "ZZD", "ZZ-TST3", true, true)
	_, err := e.h.DeleteRegistration(e.ctx, api.DeleteRegistrationRequestObject{Id: deleted})
	require.NoError(t, err)
	plan := routePlan("")
	gpx := routeGPX("", routePoints()...)
	large := strings.Repeat(" ", 2<<20)

	for name, tc := range map[string]struct {
		send   sender
		fields map[string]any
		status int
		code   string
		field  string
	}{
		"only a flight plan": {
			send,
			map[string]any{"flightplan_xml": plan},
			http.StatusUnprocessableEntity,
			"missing_required_field", "gpx_xml",
		},
		"empty flight plan": {
			send,
			map[string]any{"flightplan_xml": "", "gpx_xml": gpx},
			http.StatusUnprocessableEntity,
			"invalid_route_xml", "flightplan_xml",
		},
		"large flight plan": {send, map[string]any{"flightplan_xml": plan + large, "gpx_xml": gpx}, http.StatusUnprocessableEntity, "file_too_large", "flightplan_xml"},
		"large gpx": {
			send, map[string]any{"flightplan_xml": plan, "gpx_xml": large + " "}, http.StatusUnprocessableEntity, "file_too_large", "gpx_xml",
		},
		"DTD": {
			send, map[string]any{"flightplan_xml": "<!DOCTYPE secret><a/>", "gpx_xml": gpx}, http.StatusUnprocessableEntity, "dtd_not_allowed", "flightplan_xml",
		},
		"wrong root": {
			send, map[string]any{"flightplan_xml": "<secret/>", "gpx_xml": gpx}, http.StatusUnprocessableEntity, "wrong_root_element", "flightplan_xml",
		},
		"IFR": {
			send,
			map[string]any{"flightplan_xml": strings.ReplaceAll(plan, `"Vfr"`, `"secret"`), "gpx_xml": gpx},
			http.StatusUnprocessableEntity,
			"unsupported_flight_rules", "flightplan_xml",
		},
		"empty gpx": {send, map[string]any{"flightplan_xml": plan, "gpx_xml": ""}, http.StatusUnprocessableEntity, "gpx_required", "gpx_xml"},
		"gpx of another route": {
			send,
			map[string]any{"flightplan_xml": plan, "gpx_xml": routeGPX("secret", routePoints()[:2]...)},
			http.StatusUnprocessableEntity,
			"gpx_flightplan_mismatch", "gpx_xml",
		},
		"alternate which is no code": {
			send,
			map[string]any{"flightplan_xml": plan, "alternate_icao": "LZ1"},
			http.StatusUnprocessableEntity,
			"invalid_aerodrome_icao", "alternate_icao",
		},
		"departure time of zero": {
			send,
			map[string]any{"flightplan_xml": plan, "etd_utc": "0001-01-01T00:00:00Z"},
			http.StatusUnprocessableEntity,
			"etd_out_of_range", "etd_utc",
		},
		"alternate of spaces": {
			send,
			map[string]any{"flightplan_xml": plan, "alternate_icao": "   "},
			http.StatusUnprocessableEntity,
			"invalid_aerodrome_icao", "alternate_icao",
		},
		"departure time out of range": {
			send,
			map[string]any{"flightplan_xml": plan, "etd_utc": "2200-01-01T00:00:00Z"},
			http.StatusUnprocessableEntity,
			"etd_out_of_range", "etd_utc",
		},
		"inactive aircraft": {
			send,
			map[string]any{"flightplan_xml": plan, "registration_id": inactive},
			http.StatusUnprocessableEntity,
			"inactive_registration", "registration_id",
		},
		"deleted aircraft": {send, map[string]any{"flightplan_xml": plan, "registration_id": deleted}, http.StatusNotFound, "registration_not_found", ""},
		"aircraft of another user": {
			foreignSend, map[string]any{"flightplan_xml": plan, "registration_id": foreign}, http.StatusNotFound, "registration_not_found", "",
		},
		"stored field": {send, map[string]any{"flightplan_xml": plan, "title": "a"}, http.StatusUnprocessableEntity, "unknown_field", "title"},
	} {
		t.Run(name, func(t *testing.T) {
			fields := tc.fields
			if tc.field != "gpx_xml" {
				fields = withGPX(fields)
			}
			w := tc.send(http.MethodPost, "/api/routes/preview", routeBody(t, fields))

			require.Equal(t, tc.status, w.Code, w.Body.String())
			assert.NotContains(t, w.Body.String(), "secret")
			if tc.status == http.StatusNotFound {
				assert.Contains(t, w.Body.String(), `"code":"`+tc.code+`"`)
			} else if tc.code != "" {
				var rejection api.ValidationError
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rejection))
				require.NotEmpty(t, rejection.Messages)
				assert.Equal(t, tc.code, rejection.Messages[0].Code)
				assert.Equal(t, tc.field, *rejection.Messages[0].Field)
			}
		})
	}

	// an aircraft of another user with the registration of the file does not match
	preview := previewRoute(t, foreignSend, map[string]any{"flightplan_xml": plan})
	assert.Nil(t, preview.Aircraft)
}

func TestPreviewRoute_RequestSize(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "size")
	// two files of almost 2 MiB need more than the usual limit of 1 MiB
	padding := strings.Repeat(" ", 2<<20-4096)
	previewRoute(t, send, map[string]any{
		"flightplan_xml": routePlan("") + padding, "gpx_xml": routeGPX("", routePoints()...) + padding,
	})

	body := routeBody(t, map[string]any{"flightplan_xml": routePlan("") + strings.Repeat(" ", 5<<20)})
	assert.Equal(t, http.StatusRequestEntityTooLarge, send(http.MethodPost, "/api/routes/preview", body).Code)

	// another spelling of the path is not found, and its body has the usual limit
	body = routeBody(t, map[string]any{"flightplan_xml": strings.Repeat(" ", 2<<20)})
	assert.Equal(t, http.StatusRequestEntityTooLarge, send(http.MethodPost, "/api/routes%2Fpreview", body).Code)
}
