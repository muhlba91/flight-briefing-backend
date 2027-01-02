package briefing_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// the states differ in their wind on runway 09/27 alone, so it decides the rating of an invented aerodrome.
const (
	windGreen     = "27006KT"
	windJudgement = "36007G12KT"
	windAmber     = "36012KT"
	windRed       = "36016KT"
	// the gust is beyond red, the steady wind is below or above the personal limit.
	windJudgementOverRed = "36009G18KT"
	windAmberOverRed     = "36011G18KT"
)

// what an aerodrome of a route is like besides its wind.
const (
	noReports   = "no_reports"
	noData      = "no_data"
	noTime      = "no_arrival_time"
	noMetar     = "no_metar"
	distantOnly = "distant_only"
	sameAsDest  = "same_as_destination"
	noAlternate = ""
)

func routeNow() time.Time {
	return utcTime(2026, time.December, 26, 9, 15)
}

func routeAerodrome(t *testing.T, role, icao, state string, target time.Time) briefing.AerodromeEvalInput {
	t.Helper()
	now := routeNow()
	ref := regionalFieldRef()
	ref.ICAO = icao
	ad := briefing.AerodromeEvalInput{
		Role: role, Aerodrome: ref, Runways: regionalFieldRunways(), TargetTime: target,
		WindowStart: target.Add(-time.Hour), WindowEnd: target.Add(time.Hour),
		CoreStart: target.Add(-30 * time.Minute), CoreEnd: target.Add(30 * time.Minute),
	}
	switch state {
	case noData:
		ad.OutOfSeed, ad.Runways = true, nil
	case noTime:
		ad.NoArrivalTime, ad.TargetTime = true, time.Time{}
		ad.WindowStart, ad.WindowEnd, ad.CoreStart, ad.CoreEnd = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	case sameAsDest:
		ad.SameAsDestination = true
	case noReports:
		ad.Stations = []briefing.StationReportInput{makeStationReport(t,
			weather.Station{ICAO: icao, ElevationFt: 1000, Reports: []string{"metar", "taf"}},
			weather.StationCategoryOwn, 0, 0, 0, now, "", "")}
	case noMetar:
		ad.Stations = []briefing.StationReportInput{makeStationReport(t,
			weather.Station{ICAO: icao, ElevationFt: 1000, Reports: []string{"metar", "taf"}},
			weather.StationCategoryOwn, 0, 0, 0, now, "", "TAF "+icao+" 260800Z 2609/2618 "+windGreen+" CAVOK")}
	case distantOnly:
		ad.Aerodrome.OwnMetar, ad.Aerodrome.OwnTaf = false, false
		ad.Stations = []briefing.StationReportInput{makeStationReport(t,
			weather.Station{ICAO: "LZX9", ElevationFt: 1000, Reports: []string{"metar", "taf"}},
			weather.StationCategoryDistantProxy, 40, 90, 0, now,
			"METAR LZX9 260900Z "+windGreen+" CAVOK 04/M02 Q1022",
			"TAF LZX9 260800Z 2609/2618 "+windGreen+" CAVOK")}
	default:
		ad.Stations = []briefing.StationReportInput{makeStationReport(t,
			weather.Station{ICAO: icao, ElevationFt: 1000, Reports: []string{"metar", "taf"}},
			weather.StationCategoryOwn, 0, 0, 0, now,
			"METAR "+icao+" 260900Z "+state+" CAVOK 04/M02 Q1022",
			"TAF "+icao+" 260800Z 2609/2618 "+state+" CAVOK")}
	}
	return ad
}

func routeInput(t *testing.T, departure, destination, alternate string) briefing.EvalInput {
	t.Helper()
	etd := utcTime(2026, time.December, 26, 10, 0)
	in := briefing.EvalInput{
		NowUTC: routeNow(), FlightKind: briefing.FlightKindRoute, ETD: etd, ETDBeforeMin: 15, ETDAfterMin: 60,
		TimeDisplay: "utc", Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
		Rules: loadTestRules(t),
		Aerodromes: []briefing.AerodromeEvalInput{
			routeAerodrome(t, briefing.RoleDeparture, "LZX1", departure, etd),
			routeAerodrome(t, briefing.RoleDestination, "LZX2", destination, etd.Add(time.Hour)),
		},
	}
	if alternate != noAlternate {
		in.Aerodromes = append(in.Aerodromes,
			routeAerodrome(t, briefing.RoleAlternate, "LZX3", alternate, etd.Add(80*time.Minute)))
	}
	return in
}

func ratingText(d briefing.Direction) string {
	if d.SubType == nil {
		return d.Rating
	}
	return d.Rating + " " + *d.SubType
}

func itemsOf(res briefing.EvalResult, role string) []string {
	var items []string
	for _, item := range res.NotChecked {
		if item.SubjectRole != nil && *item.SubjectRole == role {
			items = append(items, item.Item)
		}
	}
	return items
}

func TestEvaluate_RouteGolden(t *testing.T) {
	t.Parallel()

	const (
		green      = "green"
		judgement  = "purple judgement"
		incomplete = "purple incomplete"
		amber      = "amber"
		red        = "red"
		unknown    = "unknown"
	)
	cases := []struct {
		name                              string
		departure, destination, alternate string
		overall, deciding                 string
		listed                            map[string]string
	}{
		{"all green", windGreen, windGreen, windGreen, green, briefing.RoleDeparture, nil},
		{"no alternate changes nothing", windGreen, windGreen, noAlternate, green, briefing.RoleDeparture, nil},
		{"judgement", windGreen, windJudgement, windGreen, judgement, briefing.RoleDestination, nil},
		{"amber", windGreen, windGreen, windAmber, amber, briefing.RoleAlternate, nil},
		{"red", windRed, windAmber, windGreen, red, briefing.RoleDeparture, nil},
		{"unknown", windGreen, noReports, windAmber, unknown, briefing.RoleDestination, nil},
		{"departure without METAR", noMetar, windGreen, noAlternate, incomplete, briefing.RoleDeparture, nil},
		{"distant station only", windGreen, distantOnly, windGreen, incomplete, briefing.RoleDestination, nil},
		{"judgement beats incomplete", noMetar, windJudgement, windGreen, judgement, briefing.RoleDestination, nil},
		{"amber beats judgement", windJudgement, windAmber, windGreen, amber, briefing.RoleDestination, nil},
		{
			"judgement beyond red beats amber", windAmber, windJudgementOverRed, windAmber, judgement,
			briefing.RoleDestination, nil,
		},
		{
			"amber beyond red beats judgement beyond red", windJudgementOverRed, windAmber, windAmberOverRed, amber,
			briefing.RoleAlternate, nil,
		},
		{
			"unknown beats amber beyond red",
			windAmberOverRed,
			noReports,
			noAlternate,
			unknown,
			briefing.RoleDestination,
			nil,
		},
		{"red beats unknown", noReports, windRed, noAlternate, red, briefing.RoleDestination, nil},
		{"equal ratings", windGreen, windAmber, windAmber, amber, briefing.RoleDestination, nil},
		{
			"departure without data", noData, windGreen, windGreen, unknown, briefing.RoleDeparture,
			map[string]string{briefing.RoleDeparture: "Departure aerodrome (LZX1): outside verified reference data"},
		},
		{
			"destination without data",
			windAmber,
			noData,
			windGreen,
			unknown,
			briefing.RoleDestination,
			map[string]string{
				briefing.RoleDestination: "Destination aerodrome (LZX2): outside verified reference data",
			},
		},
		{
			"alternate without data", windGreen, windGreen, noData, incomplete, briefing.RoleAlternate,
			map[string]string{briefing.RoleAlternate: "Alternate aerodrome (LZX3): outside verified reference data"},
		},
		{"alternate without data keeps amber", windGreen, windAmber, noData, amber, briefing.RoleDestination, nil},
		{"red beats a destination without data", windGreen, noData, windRed, red, briefing.RoleAlternate, nil},
		{"red beats a departure without data", noData, windRed, noAlternate, red, briefing.RoleDestination, nil},
		{
			"destination without arrival time", windGreen, noTime, noAlternate, unknown, briefing.RoleDestination,
			map[string]string{briefing.RoleDestination: "Destination aerodrome (LZX2): no arrival time, " +
				"the aircraft has no usable cruise speed"},
		},
		{
			"alternate without arrival time", windGreen, windGreen, noTime, incomplete, briefing.RoleAlternate,
			map[string]string{briefing.RoleAlternate: "Alternate aerodrome (LZX3): no arrival time, " +
				"the aircraft has no usable cruise speed"},
		},
		{
			"alternate is the destination", windGreen, windGreen, sameAsDest, green, briefing.RoleDeparture,
			map[string]string{briefing.RoleAlternate: "Alternate aerodrome (LZX3): the destination, so no other " +
				"aerodrome is planned for a diversion"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, err := evaluateChecked(t, routeInput(t, tc.departure, tc.destination, tc.alternate))
			require.NoError(t, err)

			assert.Equal(t, tc.overall, ratingText(res.Overall))
			assert.Equal(t, res.Overall, res.AutoDirection)
			require.NotNil(t, res.Deciding)
			assert.Equal(t, tc.deciding, res.Deciding.Role)
			for role, item := range tc.listed {
				assert.Contains(t, itemsOf(res, role), item)
			}
			rated := 2
			if tc.alternate != noAlternate && tc.alternate != sameAsDest {
				rated = 3
			}
			assert.Len(t, res.Aerodromes, rated)
			assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonLaterPhase,
				"Weather between the aerodromes"))
			later := 0
			for _, item := range res.NotChecked {
				if item.Reason == briefing.ReasonLaterPhase {
					later++
				}
			}
			assert.Equal(t, later, res.InputsStatus.LaterPhaseCount)
		})
	}
}

func TestEvaluate_RouteIsNeverGreenWithoutAllAerodromes(t *testing.T) {
	t.Parallel()

	states := []string{
		windGreen,
		windJudgement,
		windAmber,
		windJudgementOverRed,
		windAmberOverRed,
		windRed,
		distantOnly,
		noReports,
		noData,
	}
	for _, departure := range append([]string{noMetar}, states...) {
		for _, destination := range append([]string{noTime}, states...) {
			for _, alternate := range append([]string{noTime, noAlternate, sameAsDest}, states...) {
				res, err := briefing.Evaluate(routeInput(t, departure, destination, alternate))
				require.NoError(t, err)

				allGreen := departure == windGreen && destination == windGreen &&
					(alternate == windGreen || alternate == noAlternate || alternate == sameAsDest)
				name := strings.Join([]string{departure, destination, alternate}, "/")
				assert.Equal(t, allGreen, res.Overall.Rating == briefing.RatingGreen, name)
				for _, ad := range res.Aerodromes {
					if ad.Rating.Rating != briefing.RatingGreen {
						assert.NotEqual(t, briefing.RatingGreen, res.Overall.Rating, name)
					}
				}
			}
		}
	}
}

func TestEvaluate_RoundTrip(t *testing.T) {
	t.Parallel()

	in := routeInput(t, windGreen, windAmber, noAlternate)
	// one code at both ends, with another wind at the arrival
	in.Aerodromes[1] = routeAerodrome(t, briefing.RoleDestination, "LZX1", windAmber, in.ETD.Add(3*time.Hour))
	res, err := evaluateChecked(t, in)
	require.NoError(t, err)

	require.Len(t, res.Aerodromes, 2)
	assert.Equal(t, "green", ratingText(res.Aerodromes[0].Rating))
	assert.Equal(t, "amber", ratingText(res.Aerodromes[1].Rating))
	assert.Equal(t, &briefing.DecidingAerodrome{Role: briefing.RoleDestination, Subject: "LZX1"}, res.Deciding)
	crosswind := map[string]string{}
	for _, f := range res.Findings {
		if f.CheckCode != nil && *f.CheckCode == "crosswind" {
			crosswind[*f.SubjectRole] = *f.Rating
		}
	}
	assert.Equal(t, map[string]string{
		briefing.RoleDeparture: briefing.RatingGreen, briefing.RoleDestination: briefing.RatingAmber,
	}, crosswind)
	roles := map[string]bool{}
	for _, input := range res.Inputs {
		require.NotNil(t, input.SubjectRole)
		roles[*input.SubjectRole] = true
	}
	assert.Len(t, roles, 2)

	// the same gap at both ends stays two items
	gaps := routeInput(t, noReports, noReports, noAlternate)
	gaps.Aerodromes[1] = routeAerodrome(t, briefing.RoleDestination, "LZX1", noReports, gaps.ETD.Add(3*time.Hour))
	res, err = evaluateChecked(t, gaps)
	require.NoError(t, err)
	assert.NotEmpty(t, itemsOf(res, briefing.RoleDeparture))
	assert.NotEmpty(t, itemsOf(res, briefing.RoleDestination))
}

func TestComputeChangeSinceMark_RoundTrip(t *testing.T) {
	t.Parallel()

	snapshot := func(departure, destination string) briefing.SnapshotDetail {
		in := routeInput(t, departure, destination, noAlternate)
		in.Aerodromes[1] = routeAerodrome(t, briefing.RoleDestination, "LZX1", destination, in.ETD.Add(3*time.Hour))
		res, err := briefing.Evaluate(in)
		require.NoError(t, err)
		return briefing.SnapshotDetail{Overall: res.Overall, Findings: res.Findings}
	}

	changes := briefing.ComputeChangeSinceMark(snapshot(windGreen, windGreen), snapshot(windAmber, windGreen))

	var crosswind []briefing.SnapshotChangeItem
	for _, change := range changes {
		if change.CheckCode != nil && *change.CheckCode == "crosswind" {
			crosswind = append(crosswind, change)
		}
	}
	require.Len(t, crosswind, 1)
	assert.Equal(t, briefing.RoleDeparture, *crosswind[0].SubjectRole)
	assert.Equal(t, "LZX1 crosswind (departure)", crosswind[0].Label)
}

func TestEvaluate_QuickCheckHasNoRouteItems(t *testing.T) {
	t.Parallel()

	in := routeInput(t, windGreen, windGreen, noAlternate)
	in.FlightKind = briefing.FlightKindQuickCheck
	in.Aerodromes = in.Aerodromes[:1]
	in.Aerodromes[0].Role = briefing.RoleQuickCheck
	res, err := evaluateChecked(t, in)
	require.NoError(t, err)

	assert.Equal(t, "green", ratingText(res.Overall))
	assert.Empty(t, res.Aerodromes)
	assert.Nil(t, res.Deciding)
	assert.NotContains(t, res.Computed, "aerodromes")
	assert.False(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonLaterPhase, "Weather between the aerodromes"))
}

func departureDaylight(t *testing.T, in briefing.EvalInput) (briefing.Finding, briefing.EvalResult) {
	t.Helper()

	res, err := evaluateChecked(t, in)
	require.NoError(t, err)
	return findCheck(t, res.Findings, "LZX1", "daylight"), res
}

func atETD(in briefing.EvalInput, etd time.Time) briefing.EvalInput {
	in.ETD = etd
	departure := &in.Aerodromes[0]
	departure.TargetTime = etd
	departure.WindowStart, departure.WindowEnd = etd.Add(-15*time.Minute), etd.Add(time.Hour)
	departure.CoreStart, departure.CoreEnd = departure.WindowStart, departure.WindowEnd
	return in
}

// sun times of LZX1 on 2026-12-26 in UTC, from the NOAA general solar position equations, which the ephemeris under
// test does not use: BCMT 0620Z, sunrise 0654Z, sunset 1536Z, ECET 1611Z.
func TestEvaluate_RouteTakeoffDaylightGolden(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		etd    time.Time
		rating string
		reason string
	}{
		"before BCMT":                   {atClock(6, 17), briefing.RatingRed, "is before BCMT ("},
		"right after BCMT":              {atClock(6, 23), briefing.RatingGreen, "Takeoff 0623Z is in daylight"},
		"20 min before sunset":          {atClock(15, 16), briefing.RatingGreen, "Takeoff 1516Z is in daylight"},
		"between sunset and civil dusk": {atClock(15, 45), briefing.RatingAmber, "Takeoff 1545Z is after sunset ("},
		"after ECET":                    {atClock(16, 14), briefing.RatingRed, "is after ECET ("},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			in := atETD(routeInput(t, windGreen, windGreen, noAlternate), tc.etd)
			// the destination is reached at noon or right after the departure, so that it has daylight
			arrival := atClock(12, 0)
			if tc.etd.After(arrival) {
				arrival = tc.etd.Add(5 * time.Minute)
			}
			in.Aerodromes[1] = routeAerodrome(t, briefing.RoleDestination, "LZX2", windGreen, arrival)
			in.NowUTC = tc.etd.Add(-time.Hour)

			finding, res := departureDaylight(t, in)

			assert.Equal(t, tc.rating, *finding.Rating, finding.Reason)
			assert.Contains(t, finding.Reason, tc.reason)
			assert.Contains(t, finding.Reason, "LZX1")
			assert.NotContains(t, finding.Values, "margin_before_sunset_min")
			assert.NotContains(t, finding.Values, "margin_display")
			if tc.rating != briefing.RatingGreen {
				assert.NotEqual(t, briefing.RatingGreen, res.Overall.Rating)
			}
		})
	}
}

func TestEvaluate_QuickCheckDaylightKeepsItsWindow(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		etd    time.Time
		rating string
		reason string
	}{
		"window starts before BCMT": {atClock(6, 23), briefing.RatingRed, "Departure 0608Z is before BCMT"},
		"window ends before sunset": {atClock(14, 16), briefing.RatingAmber, "Landing 1516Z is"},
		"window ends after ECET":    {atClock(15, 45), briefing.RatingRed, "after ECET"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			in := routeInput(t, windGreen, windGreen, noAlternate)
			in.FlightKind = briefing.FlightKindQuickCheck
			in.Aerodromes = in.Aerodromes[:1]
			in.Aerodromes[0].Role = briefing.RoleQuickCheck
			in = atETD(in, tc.etd)
			in.NowUTC = tc.etd.Add(-time.Hour)

			finding, _ := departureDaylight(t, in)

			assert.Equal(t, tc.rating, *finding.Rating, name)
			assert.Contains(t, finding.Reason, tc.reason, name)
			assert.Contains(t, finding.Values, "margin_before_sunset_min", name)
		})
	}
}

func TestComputeChangeSinceMark_CruiseSettings(t *testing.T) {
	t.Parallel()

	snapshot := func(params map[string]any) briefing.SnapshotDetail {
		return briefing.SnapshotDetail{FlightParams: params}
	}
	settings := func(def string, options ...any) map[string]any {
		return map[string]any{"perf_options": map[string]any{"default": def, "options": options}}
	}
	label := func(from, to string) []briefing.SnapshotChangeItem {
		return []briefing.SnapshotChangeItem{{Subject: "flight", Label: "Cruise setting", From: from, To: to}}
	}

	for name, tc := range map[string]struct {
		marked, latest map[string]any
		changes        []briefing.SnapshotChangeItem
	}{
		"another default": {
			settings("65", "65"), settings("55", "55", "65"), label("65", "55 (also 65)"),
		},
		"recorded none after nothing": {
			map[string]any{}, map[string]any{"perf_options": nil}, label("not recorded", "none"),
		},
		"a quick check": {map[string]any{}, map[string]any{}, []briefing.SnapshotChangeItem{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.changes,
				briefing.ComputeChangeSinceMark(snapshot(tc.marked), snapshot(tc.latest)))
		})
	}
}

func TestEvaluate_RouteMissingTafNamesTheRole(t *testing.T) {
	t.Parallel()

	// a round trip whose return lies beyond the TAF
	in := routeInput(t, windGreen, windGreen, noAlternate)
	in.Aerodromes[1] = routeAerodrome(t, briefing.RoleDestination, "LZX1", windGreen,
		utcTime(2026, time.December, 26, 19, 0))

	res, err := evaluateChecked(t, in)
	require.NoError(t, err)

	var roles []string
	for _, item := range res.InputsStatus.MissingInputs {
		if item.Source == "taf" {
			require.NotNil(t, item.SubjectRole, item.Subject)
			roles = append(roles, *item.SubjectRole)
		}
	}
	assert.Equal(t, []string{briefing.RoleDestination}, roles)
}

// a station which two aerodromes share is listed for both roles and named once.
func TestEvaluate_RouteNamesASharedMissingStationOnce(t *testing.T) {
	t.Parallel()

	in := routeInput(t, noReports, noReports, noAlternate)
	in.Aerodromes[1] = routeAerodrome(t, briefing.RoleDestination, "LZX1", noReports,
		utcTime(2026, time.December, 26, 11, 0))

	res, err := evaluateChecked(t, in)
	require.NoError(t, err)

	var roles []string
	for _, item := range res.InputsStatus.MissingInputs {
		if item.Source == "taf" {
			require.NotNil(t, item.SubjectRole, item.Subject)
			roles = append(roles, *item.SubjectRole)
		}
	}
	assert.Equal(t, []string{briefing.RoleDeparture, briefing.RoleDestination}, roles)
	assert.Equal(t, 1, strings.Count(res.InputsStatus.Summary, "LZX1 TAF"), res.InputsStatus.Summary)
}

func TestEvaluate_RouteKeepsTheNamesOfWhatIsNeverChecked(t *testing.T) {
	t.Parallel()

	res, err := evaluateChecked(t, routeInput(t, windGreen, windGreen, noAlternate))
	require.NoError(t, err)

	for _, item := range []string{
		"Weather between the aerodromes", "NOTAMs", "Official synoptic products (GAFOR, SWC, AUP) and advisory summary",
	} {
		assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonLaterPhase, item), item)
	}
}
