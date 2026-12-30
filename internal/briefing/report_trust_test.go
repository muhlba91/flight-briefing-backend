package briefing_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func ownStation() weather.Station {
	ad := primaryFieldRef()
	return weather.Station{
		ICAO: "LZA1", Lat: ad.Lat, Lon: ad.Lon, ElevationFt: 800, Reports: []string{"metar", "taf"},
	}
}

// quickCheckAt evaluates a quick check of the invented aerodrome with the given reports.
func quickCheckAt(t *testing.T, now, etd time.Time, reports ...briefing.StationReportInput) briefing.EvalInput {
	t.Helper()
	seed := validSeed()
	from, to := now.AddDate(0, -1, 0), now.AddDate(0, 2, 0)
	seed.ValidFrom, seed.ValidTo = &from, &to
	return briefing.EvalInput{
		NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd, ETDBeforeMin: 15, ETDAfterMin: 60,
		TimeDisplay: "utc", Seed: seed, Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
		Rules: loadTestRules(t),
		Aerodromes: []briefing.AerodromeEvalInput{{
			Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
			TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(time.Hour),
			CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(time.Hour),
			Stations: reports,
		}},
	}
}

func tafReport(now time.Time, raw string) briefing.StationReportInput {
	rep := briefing.StationReportInput{
		Selected: weather.SelectedStation{Station: ownStation(), Category: weather.StationCategoryOwn},
	}
	briefing.TafReportForTest(&rep, raw, now)
	return rep
}

func evaluateTaf(t *testing.T, now, etd time.Time, raw string) briefing.EvalResult {
	t.Helper()
	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, tafReport(now, raw)))
	require.NoError(t, err)
	return res
}

func greenWeatherChecks(res briefing.EvalResult) []string {
	var codes []string
	for _, f := range res.Findings {
		if f.Rating != nil && *f.Rating == briefing.RatingGreen && *f.CheckCode != rules.CheckDaylight {
			codes = append(codes, *f.CheckCode)
		}
	}
	return codes
}

func notCheckedText(res briefing.EvalResult) string {
	var items []string
	for _, item := range res.NotChecked {
		if item.Reason != briefing.ReasonLaterPhase {
			items = append(items, item.Item)
		}
	}
	return strings.Join(items, "\n")
}

func missingStatus(res briefing.EvalResult, subject, source string) []string {
	var statuses []string
	for _, m := range res.InputsStatus.MissingInputs {
		if m.Subject == subject && m.Source == source {
			statuses = append(statuses, m.Status)
		}
	}
	return statuses
}

func TestEvaluate_TafDatesWhichCannotBeConfirmedAreNeverGreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, raw, text string
		now, etd        time.Time
	}{
		{
			name: "no issue time", raw: "TAF LZA1 1212/1312 31006KT CAVOK",
			now: utcTime(2026, time.February, 26, 13, 0), etd: utcTime(2026, time.March, 12, 14, 0),
			text: "LZA1 TAF has no issue time, so its validity dates cannot be confirmed",
		},
		{
			name: "validity long after the issue time", raw: "TAF LZA1 101100Z 1212/1312 31006KT CAVOK",
			now: utcTime(2026, time.March, 10, 13, 0), etd: utcTime(2026, time.March, 12, 14, 0),
			text: "LZA1 TAF validity starts more than 24 h after its issue time",
		},
		{
			name: "validity long after now", raw: "TAF LZA1 101305Z 1113/1213 31006KT CAVOK",
			now: utcTime(2026, time.March, 10, 12, 55), etd: utcTime(2026, time.March, 11, 16, 0),
			text: "LZA1 TAF validity starts more than 24 h from now",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := evaluateTaf(t, tc.now, tc.etd, tc.raw)

			assert.Empty(t, greenWeatherChecks(res))
			assert.Contains(t, notCheckedText(res), tc.text)
			assert.Equal(t, []string{briefing.InputStatusFailed}, missingStatus(res, "LZA1", "taf"))

			hazard := evaluateTaf(t, tc.now, tc.etd, strings.Replace(tc.raw, "CAVOK", "9999 +TSRA BKN030CB", 1))
			ts := findCheck(t, hazard.Findings, "LZA1", rules.CheckThunderstorm)
			assert.Equal(t, briefing.RatingRed, *ts.Rating)
		})
	}
}

func TestEvaluate_TafWithConfirmedDatesCanBeGreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, raw string
		now, etd  time.Time
	}{
		{
			name: "24 h", raw: "TAF LZA1 101100Z 1012/1112 31006KT CAVOK",
			now: utcTime(2026, time.March, 10, 11, 5), etd: utcTime(2026, time.March, 10, 16, 0),
		},
		{
			name: "30 h read from the cache a day later", raw: "TAF LZA1 100500Z 1006/1112 31006KT CAVOK",
			now: utcTime(2026, time.March, 11, 6, 0), etd: utcTime(2026, time.March, 11, 10, 0),
		},
		{
			name: "month end", raw: "TAF LZA1 282300Z 0100/0206 31006KT CAVOK",
			now: utcTime(2026, time.February, 28, 23, 5), etd: utcTime(2026, time.March, 1, 10, 0),
		},
		{
			name: "year end", raw: "TAF LZA1 312300Z 0100/0206 31006KT CAVOK",
			now: utcTime(2026, time.December, 31, 23, 5), etd: utcTime(2027, time.January, 1, 10, 0),
		},
		{
			name: "validity exactly 24 h after the issue time", raw: "TAF LZA1 101100Z 1111/1211 31006KT CAVOK",
			now: utcTime(2026, time.March, 10, 11, 0), etd: utcTime(2026, time.March, 11, 14, 0),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := evaluateTaf(t, tc.now, tc.etd, tc.raw)
			vis := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
			assert.Equal(t, briefing.RatingGreen, *vis.Rating, vis.Reason)
		})
	}
}

func TestEvaluate_SeveralTafsOfAnAnswer(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	const fair = "TAF LZA1 260500Z 2606/2712 31006KT CAVOK="
	const storm = "TAF LZA1 260800Z 2609/2712 31006KT 9999 +TSRA BKN030CB="
	rating := func(t *testing.T, res briefing.EvalResult, code string) string {
		t.Helper()
		return *findCheck(t, res.Findings, "LZA1", code).Rating
	}

	t.Run("a single TAF over several lines", func(t *testing.T) {
		t.Parallel()
		res := evaluateTaf(t, now, etd, "TAF LZA1 260800Z 2609/2712 31006KT CAVOK\n  TEMPO 2613/2616 TSRA BKN030CB=")
		assert.Equal(t, briefing.RatingRed, rating(t, res, rules.CheckThunderstorm))
		assert.NotContains(t, notCheckedText(res), "LZA1 TAF")
	})
	t.Run("the newest one counts", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{fair + "\n" + storm, storm + "\n" + fair} {
			res := evaluateTaf(t, now, etd, raw)
			assert.Equal(t, briefing.RatingRed, rating(t, res, rules.CheckThunderstorm))
			assert.NotContains(t, notCheckedText(res), "LZA1 TAF")
		}
	})
	t.Run("an amended one wins over a routine one", func(t *testing.T) {
		t.Parallel()
		routine := "TAF LZA1 260800Z 2609/2712 31006KT CAVOK="
		amended := "TAF AMD LZA1 260800Z 2609/2712 31006KT 9999 +TSRA BKN030CB="
		for _, raw := range []string{routine + "\n" + amended, amended + "\n" + routine} {
			assert.Equal(t, briefing.RatingRed, rating(t, evaluateTaf(t, now, etd, raw), rules.CheckThunderstorm))
		}
	})
	for name, tc := range map[string]struct{ extra, text string }{
		"unreadable":    {"TAF LZA1 260900Z XXXX 31006KT", "LZA1 TAF unreadable report: TAF LZA1 260900Z XXXX 31006KT"},
		"future":        {"TAF LZA1 261200Z 2612/2718 31006KT CAVOK=", "LZA1 TAF report line with an issue time in the future: TAF LZA1 261200Z"},
		"no issue time": {"TAF LZA1 2609/2712 31006KT +TSRA=", "LZA1 TAF report without an issue time, not rated: TAF LZA1 2609/2712 31006KT +TSRA"},
	} {
		t.Run("a skipped report prevents green: "+name, func(t *testing.T) {
			t.Parallel()
			res := evaluateTaf(t, now, etd, fair+"\n"+tc.extra)
			assert.Empty(t, greenWeatherChecks(res))
			assert.Contains(t, notCheckedText(res), tc.text)
			assert.Equal(t, []string{briefing.InputStatusFailed}, missingStatus(res, "LZA1", "taf"))
		})
	}
	for name, newest := range map[string]string{
		"NIL": "TAF LZA1 260800Z NIL=", "CNL": "TAF AMD LZA1 260800Z 2609/2712 CNL=",
	} {
		t.Run("a newer "+name+" replaces the forecast", func(t *testing.T) {
			t.Parallel()
			res := evaluateTaf(t, now, etd, fair+"\n"+newest)
			assert.Equal(t, briefing.RatingUnknown, rating(t, res, rules.CheckVisibility))
		})
	}
}

func TestEvaluate_TafsWithTheSameIssueTime(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	const (
		header = "TAF LZA1 260800Z 2609/2712 "
		fair   = header + "31006KT CAVOK"
		storm  = header + "31006KT 0800 +TSRA BKN003CB"
		calm   = header + "00000KT CAVOK"
		item   = "LZA1 TAF further report with the same issue time: "
	)
	ratings := func(res briefing.EvalResult) map[string]string {
		out := map[string]string{"overall": res.Overall.Rating}
		for _, f := range res.Findings {
			if f.Rating != nil {
				out[*f.CheckCode] = *f.Rating
			}
		}
		return out
	}

	for name, reports := range map[string][]string{
		"two": {fair, storm}, "three": {fair, storm, calm},
		"different validity": {fair, "TAF LZA1 260800Z 2609/2612 31006KT 0800 +TSRA BKN003CB"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reversed := slices.Clone(reports)
			slices.Reverse(reversed)
			first := evaluateTaf(t, now, etd, strings.Join(reports, "\n"))
			second := evaluateTaf(t, now, etd, strings.Join(reversed, "\n"))

			assert.Equal(t, ratings(first), ratings(second))
			assert.Equal(t, first.InputsStatus, second.InputsStatus)
			for _, res := range []briefing.EvalResult{first, second} {
				assert.Empty(t, greenWeatherChecks(res))
				assert.Equal(t, []string{briefing.InputStatusFailed}, missingStatus(res, "LZA1", "taf"))
				assert.Equal(t, len(reports)-1, strings.Count(notCheckedText(res), item))
			}
			assert.Contains(t, notCheckedText(first), item+reports[1])
		})
	}

	t.Run("copies are one report", func(t *testing.T) {
		t.Parallel()
		copies := []string{fair, "LZA1 260800Z 2609/2712  31006KT CAVOK=", "TAF LZA1 260800Z 2609/2712 31006KT CAVOK ="}
		res := evaluateTaf(t, now, etd, strings.Join(copies, "\n"))
		assert.NotContains(t, notCheckedText(res), "LZA1 TAF")
		assert.Empty(t, missingStatus(res, "LZA1", "taf"))
		assert.NotEmpty(t, greenWeatherChecks(res))
	})
}

func TestEvaluate_FutureTafOutsideTheWindowIsFailed(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	res := evaluateTaf(t, now, etd, "TAF LZA1 261200Z 2618/2718 31006KT CAVOK")
	assert.Equal(t, []string{briefing.InputStatusFailed}, missingStatus(res, "LZA1", "taf"))
}

func TestEvaluate_EqualRatingsShowTheWorseValue(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	res := evaluateTaf(t, now, etd, "TAF LZA1 260800Z 2609/2712 31006KT CAVOK FM261400 31006G09KT 9999 BKN030")

	ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
	assert.Equal(t, briefing.CeilingStateMeasured, ceil.Values["ceiling_state"])
	assert.Equal(t, 3000, ceil.Values["ceiling_at_field_ft"])
}

func TestEvaluate_MissingPinsAreMissingInputs(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	in := quickCheckAt(t, now, etd, tafReport(now, "TAF LZA1 260800Z 2609/2712 31006KT CAVOK"))
	in.Aerodromes[0].MissingPinnedStations = []string{"LZX7"}
	res, err := briefing.Evaluate(in)
	require.NoError(t, err)
	assert.Equal(t, []string{briefing.InputStatusMissing}, missingStatus(res, "LZX7", "reference"))
}

func TestEvaluate_GreenCeilingOfAnotherStationEndsWithTheReferenceData(t *testing.T) {
	t.Parallel()

	now := utcTime(2027, time.January, 20, 20, 0)
	// within the refresh window, which else ends every rating earlier
	etd := utcTime(2027, time.January, 20, 21, 30)
	rep := tafReport(now, "TAF LZA4 202000Z 2020/2118 31006KT CAVOK")
	rep.Selected = weather.SelectedStation{
		Station:  weather.Station{ICAO: "LZA4", ElevationFt: 800, Reports: []string{"taf"}},
		Category: weather.StationCategoryReference,
	}
	in := quickCheckAt(t, now, etd, rep)
	in.Seed = validSeed()
	// a destination needs no METAR of its own
	in.FlightKind, in.Aerodromes[0].Role = briefing.FlightKindRoute, briefing.RoleDestination
	res, err := briefing.Evaluate(in)
	require.NoError(t, err)

	ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
	require.Equal(t, briefing.RatingGreen, *ceil.Rating, ceil.Reason)
	require.NotNil(t, ceil.StaleAt)
	assert.Equal(t, time.Date(2027, time.January, 20, 23, 59, 59, 0, time.UTC), *ceil.StaleAt)
}

func TestEvaluate_ReferenceDataHoldsOnEveryDayOfTheWindows(t *testing.T) {
	t.Parallel()

	// the window reaches into the day after the last one of the data
	now := utcTime(2027, time.January, 20, 20, 0)
	etd := utcTime(2027, time.January, 20, 23, 30)
	in := quickCheckAt(t, now, etd, tafReport(now, "TAF LZA1 202000Z 2020/2118 31006KT CAVOK"))
	in.Seed = validSeed()
	res, err := briefing.Evaluate(in)
	require.NoError(t, err)

	xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
	assert.Equal(t, briefing.RatingPurple, *xw.Rating, xw.Reason)
	assert.Contains(t, notCheckedText(res), "outside validity 2026-12-25 to 2027-01-20")

	// and into the day before the first one
	now = utcTime(2026, time.December, 24, 20, 0)
	etd = utcTime(2026, time.December, 25, 0, 5)
	in = quickCheckAt(t, now, etd, tafReport(now, "TAF LZA1 242000Z 2420/2518 31006KT CAVOK"))
	in.Seed = validSeed()
	res, err = briefing.Evaluate(in)
	require.NoError(t, err)
	assert.Contains(t, notCheckedText(res), "outside validity 2026-12-25 to 2027-01-20")
}

func TestEvaluate_LongDepartureWindowOfARoute(t *testing.T) {
	t.Parallel()

	const item = "Destination and alternate for a departure more than 60 min before or after ETD"
	for _, tc := range []struct {
		name          string
		before, after int
		listed        bool
	}{
		{name: "within", before: 60, after: 60},
		{name: "after", before: 15, after: 61, listed: true},
		{name: "before", before: 61, after: 60, listed: true},
		{name: "both", before: 90, after: 120, listed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := routeInput(t, windGreen, windGreen, windGreen)
			in.ETDBeforeMin, in.ETDAfterMin = tc.before, tc.after
			res, err := briefing.Evaluate(in)
			require.NoError(t, err)

			assert.Equal(t, tc.listed, hasNotCheckedEntry(res.NotChecked, briefing.ReasonNotProvided, item))
			assert.Equal(t, len(in.Rules.LaterFeatures)+1, res.InputsStatus.LaterPhaseCount)
			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating)
		})
	}

	in := quickCheckAt(t, routeNow(), routeNow().Add(time.Hour))
	in.ETDAfterMin = 120
	res, err := briefing.Evaluate(in)
	require.NoError(t, err)
	assert.NotContains(t, notCheckedText(res), "Destination and alternate")
}

func TestEvaluate_EscalatingMetarKeepsTheEndOfClearWindChecks(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 11, 45)
	rep := makeStationReport(t, ownStation(), weather.StationCategoryOwn, 0, 0, 0, now,
		// runway 31: the METAR breaks the personal crosswind limit and has a little more, still clear, wind
		// than the forecast
		"METAR LZA1 260900Z 22011KT CAVOK 05/M01 Q1022",
		"TAF LZA1 260800Z 2609/2712 31005KT CAVOK",
	)
	in := quickCheckAt(t, now, etd, rep)
	// a shorter window, so that it ends nothing before the METAR does
	in.RefreshWindow = time.Hour
	res, err := evaluateChecked(t, in)
	require.NoError(t, err)

	xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
	require.Equal(t, briefing.RatingAmber, *xw.Rating, xw.Reason)
	assert.Equal(t, utcTime(2026, time.December, 26, 10, 30), *xw.StaleAt)
	for _, code := range []string{rules.CheckSurfaceWind, rules.CheckGustSpread} {
		f := findCheck(t, res.Findings, "LZA1", code)
		require.Equal(t, briefing.RatingGreen, *f.Rating, f.Reason)
		assert.Equal(t, etd.Add(-time.Hour), *f.StaleAt, code)
		assert.Len(t, f.InputIDs, 2, code)
	}
}

func TestEvaluate_EqualRatingsShowTheValueWithinABecmgTransitionAndAcrossSources(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	res := evaluateTaf(t, now, etd, "TAF LZA1 260800Z 2609/2712 31006KT CAVOK BECMG 2613/2616 9999 BKN030")
	ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
	assert.Equal(t, 3000, ceil.Values["ceiling_at_field_ft"])

	// the METAR has no visibility at all, the forecast ends within the window: both are incomplete
	etd = now.Add(time.Hour)
	rep := makeStationReport(t, ownStation(), weather.StationCategoryOwn, 0, 0, 0, now,
		"METAR LZA1 260900Z 31006KT //// FEW045 04/M02 Q1022",
		"TAF LZA1 260800Z 2609/2611 31006KT CAVOK",
	)
	res, err := briefing.Evaluate(quickCheckAt(t, now, etd, rep))
	require.NoError(t, err)
	vis := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
	assert.Equal(t, 10000, vis.Values["visibility_m"], vis.Reason)
}

func TestEvaluate_AnUnreadableTafPreventsGreen(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	ref := tafReport(now, "TAF LZA4 260800Z 2609/2712 31006KT CAVOK")
	ref.Selected = weather.SelectedStation{
		Station:  weather.Station{ICAO: "LZA4", ElevationFt: 800, Reports: []string{"taf"}},
		Category: weather.StationCategoryReference,
	}
	res, err := briefing.Evaluate(quickCheckAt(t, now, etd, tafReport(now, "TAF LZA1 260800Z XXXX +TSRA"), ref))
	require.NoError(t, err)
	assert.Empty(t, greenWeatherChecks(res))
}

func TestEvaluate_MetarWhichLeavesAWindCheckIncompleteIsKept(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := now.Add(150 * time.Minute)
	// the TAF forecasts no readable wind, so the METAR rates the wind checks
	in := quickCheckAt(t, now, etd, tafReport(now, "TAF LZA1 260800Z 2609/2712 /////KT CAVOK"))
	metar, err := weather.ParseMetar("LZA1 260850Z 360//G12KT CAVOK 10/05 Q1013", now)
	require.NoError(t, err)
	in.Aerodromes[0].Stations[0].Metar, in.Aerodromes[0].Stations[0].MetarFetchedAt = metar, now
	in.RefreshWindow = time.Hour
	res, err := briefing.Evaluate(in)
	require.NoError(t, err)

	xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
	require.Equal(t, briefing.RatingPurple, *xw.Rating, xw.Reason)
	assert.Len(t, xw.InputIDs, 2)
	assert.Equal(t, utcTime(2026, time.December, 26, 10, 20), *xw.StaleAt)
}

func TestEvaluate_MetarsWithTheSameIssueTime(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 9, 45)
	const (
		fair  = "METAR LZA1 260850Z 31006KT CAVOK 10/02 Q1013"
		storm = "METAR LZA1 260850Z 31006KT 0800 +TSRA BKN003CB 10/09 Q1013"
		item  = "LZA1 METAR further report with the same issue time: "
	)
	evaluate := func(t *testing.T, etd time.Time, lines ...string) briefing.EvalResult {
		t.Helper()
		report := tafReport(now, "TAF LZA1 260800Z 2609/2712 31006KT CAVOK")
		metar, err := weather.SelectLatestMetar(strings.Join(lines, "\n"), now)
		require.NoError(t, err)
		report.Metar, report.MetarFetchedAt = metar, now
		res, err := evaluateChecked(t, quickCheckAt(t, now, etd, report))
		require.NoError(t, err)
		return res
	}
	thunderstorm := func(t *testing.T, res briefing.EvalResult) string {
		t.Helper()
		return *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating
	}

	t.Run("differing lines", func(t *testing.T) {
		t.Parallel()
		first, second := evaluate(t, etd, fair, storm), evaluate(t, etd, storm, fair)
		assert.Equal(t, first.Overall.Rating, second.Overall.Rating)
		assert.Equal(t, first.InputsStatus, second.InputsStatus)
		assert.Contains(t, notCheckedText(first), item+storm)
		assert.Contains(t, notCheckedText(second), item+fair)
		for _, res := range []briefing.EvalResult{first, second} {
			assert.Empty(t, greenWeatherChecks(res))
			assert.Equal(t, briefing.RatingRed, thunderstorm(t, res))
			assert.Equal(t, []string{briefing.InputStatusFailed}, missingStatus(res, "LZA1", "metar"))
		}
	})
	t.Run("a chosen NIL report", func(t *testing.T) {
		t.Parallel()
		res := evaluate(t, etd, "METAR LZA1 260850Z NIL", "METAR LZA1 260850Z NIL RMK TEST")
		assert.Empty(t, greenWeatherChecks(res))
		assert.Contains(t, notCheckedText(res), item)
	})
	t.Run("a METAR which does not count", func(t *testing.T) {
		t.Parallel()
		res := evaluate(t, now.Add(20*time.Hour), fair, storm)
		assert.NotEmpty(t, greenWeatherChecks(res))
		assert.Contains(t, notCheckedText(res), item+storm)
		assert.Equal(t, []string{briefing.InputStatusFailed}, missingStatus(res, "LZA1", "metar"))
	})
	t.Run("copies are one report", func(t *testing.T) {
		t.Parallel()
		res := evaluate(t, etd, fair, "LZA1 260850Z 31006KT  CAVOK 10/02 Q1013=",
			"SPECI LZA1 260850Z 31006KT CAVOK 10/02 Q1013 =")
		assert.NotContains(t, notCheckedText(res), item)
		assert.Empty(t, missingStatus(res, "LZA1", "metar"))
		assert.NotEmpty(t, greenWeatherChecks(res))
	})
}

func TestEvaluate_SeveralTafsWithoutAnIssueTime(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	const (
		storm = "TAF LZA1 2609/2712 31006KT 0800 +TSRA BKN003CB"
		item  = "LZA1 TAF further report without an issue time: "
	)
	for name, other := range map[string]string{
		"fair":            "TAF LZA1 2609/2712 31006KT CAVOK",
		"NIL":             "TAF LZA1 NIL",
		"canceled":        "TAF LZA1 2609/2712 CNL",
		"expired":         "TAF LZA1 2600/2606 31006KT CAVOK",
		"amended":         "TAF AMD LZA1 2609/2712 31006KT CAVOK",
		"corrected":       "TAF COR LZA1 2609/2712 31006KT CAVOK",
		"expired amended": "TAF AMD LZA1 2600/2606 31006KT CAVOK",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, reports := range [][]string{{other, storm}, {storm, other}} {
				res := evaluateTaf(t, now, etd, strings.Join(reports, "=\n"))
				assert.Empty(t, greenWeatherChecks(res))
				assert.Equal(t, []string{briefing.InputStatusFailed}, missingStatus(res, "LZA1", "taf"))
				assert.NotContains(t, notCheckedText(res), "same issue time")
				assert.Equal(t, briefing.RatingRed,
					*findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
				// which one is newer is unknown, so a report without a forecast is listed and replaces nothing
				if name == "NIL" || name == "canceled" {
					assert.Contains(t, notCheckedText(res), "LZA1 TAF report without an issue time, not rated: "+other)
				} else {
					assert.NotContains(t, notCheckedText(res), "not rated")
				}
			}
			if name == "fair" {
				res := evaluateTaf(t, now, etd, other+"\n"+storm)
				assert.Contains(t, notCheckedText(res), item+storm)
			}
		})
	}
	t.Run("copies of a skipped report are listed once", func(t *testing.T) {
		t.Parallel()
		nilTaf := "TAF LZA1 NIL"
		res := evaluateTaf(t, now, etd, storm+"=\n"+nilTaf+"=\nLZA1 NIL=\n"+nilTaf)
		assert.Equal(t, 1, strings.Count(notCheckedText(res), "LZA1 NIL"))
	})
	t.Run("copies are one report", func(t *testing.T) {
		t.Parallel()
		res := evaluateTaf(t, now, etd, storm+"=\n"+strings.TrimPrefix(storm, "TAF ")+"=\n"+storm)
		assert.NotContains(t, notCheckedText(res), "report without an issue time")
		assert.NotContains(t, notCheckedText(res), "further report")
	})
}

func TestEvaluate_UnreadableCeilingOfTwoPurpleReports(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 9, 45)
	report := tafReport(now, "TAF LZA1 260800Z 2609/2610 31006KT 9999 BKN045")
	metar, err := weather.ParseMetar("METAR LZA1 260850Z 31006KT 9999 BKN/// 10/02 Q1013", now)
	require.NoError(t, err)
	report.Metar, report.MetarFetchedAt = metar, now
	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, report))
	require.NoError(t, err)

	ceiling := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
	require.Equal(t, briefing.RatingPurple, *ceiling.Rating, ceiling.Reason)
	assert.Equal(t, briefing.CeilingStateUnreadable, ceiling.Values["ceiling_state"])
}

func TestEvaluate_SeveralTafsFromTheFuture(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	const (
		fair  = "TAF LZA1 261200Z 2612/2718 31006KT CAVOK"
		storm = "TAF LZA1 261200Z 2612/2718 31006KT 0800 +TSRA BKN003CB"
		item  = "LZA1 TAF further report with the same issue time: "
	)
	for _, reports := range [][]string{{fair, storm, fair}, {storm, fair}} {
		res := evaluateTaf(t, now, etd, strings.Join(reports, "\n"))
		assert.Empty(t, greenWeatherChecks(res))
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
		assert.Equal(t, 1, strings.Count(notCheckedText(res), item))
		assert.NotContains(t, notCheckedText(res), "report line with an issue time in the future")
	}
}

func TestEvaluate_TafAnswerWithoutReadableReportListsItsText(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	res := evaluateTaf(t, now, etd, "TAF LZA1 260800Z XXXX +TSRA=\nTAF LZA1 260900Z XXXX FZRA")

	assert.Contains(t, notCheckedText(res), "LZA1 TAF unreadable report: TAF LZA1 260800Z XXXX +TSRA=")
	assert.Contains(t, notCheckedText(res), "LZA1 TAF unreadable report: TAF LZA1 260900Z XXXX FZRA")
	assert.Equal(t, []string{briefing.InputStatusFailed}, missingStatus(res, "LZA1", "taf"))
}

func TestEvaluate_LengthOfListedReports(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	groups := func(n int) string { return strings.Repeat(" TEMPO 2613/2616 9999", n) }

	t.Run("a TAF keeps its end", func(t *testing.T) {
		t.Parallel()
		long := "TAF LZA1 260800Z XXXX" + groups(20) + " +FZRA"
		res := evaluateTaf(t, now, etd, long)
		assert.Contains(t, notCheckedText(res), long)

		res = evaluateTaf(t, now, etd, "TAF LZA1 260800Z XXXX"+groups(60)+" +FZRA")
		assert.Contains(t, notCheckedText(res), "...")
		assert.NotContains(t, notCheckedText(res), "+FZRA")
	})
	t.Run("a METAR line is cut earlier", func(t *testing.T) {
		t.Parallel()
		report := tafReport(now, "TAF LZA1 260800Z 2609/2712 31006KT CAVOK")
		metar, err := weather.SelectLatestMetar("METAR LZA1 260850Z 31006KT CAVOK 10/02 Q1013\n"+
			"METAR LZA1 261200Z 31006KT"+strings.Repeat(" 9999", 40)+" +FZRA", now)
		require.NoError(t, err)
		report.Metar, report.MetarFetchedAt = metar, now
		res, err := evaluateChecked(t, quickCheckAt(t, now, etd, report))
		require.NoError(t, err)
		assert.Contains(t, notCheckedText(res), "...")
		assert.NotContains(t, notCheckedText(res), "+FZRA")
	})
}

func TestEvaluate_EscalatingMetarChangesOnlyTheEndOfWindChecks(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 11, 45)
	rep := makeStationReport(t, ownStation(), weather.StationCategoryOwn, 0, 0, 0, now,
		// the METAR has tailwind for runway 13, so it counts, but leaves the crosswind of runway 31 clear
		"METAR LZA1 260900Z 27015KT CAVOK 05/M01 Q1022",
		"TAF LZA1 260800Z 2609/2712 13004KT CAVOK",
	)
	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, rep))
	require.NoError(t, err)

	xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
	require.Equal(t, briefing.RatingGreen, *xw.Rating, xw.Reason)
	assert.Contains(t, xw.Reason, "RWY 31 within limits (LZA1 METAR)")
	assert.Len(t, xw.InputIDs, 2)
	assert.Equal(t, etd.Add(-2*time.Hour), *xw.StaleAt)
}

func TestEvaluate_GroupsAfterNilOrCnlPreventGreen(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 9, 45)
	reference := func(t *testing.T) briefing.StationReportInput {
		t.Helper()
		return makeStationReport(t, weather.Station{ICAO: "LZA4", ElevationFt: 800, Reports: []string{"metar", "taf"}},
			weather.StationCategoryReference, 5, 0, 0, now,
			"METAR LZA4 260900Z 31006KT CAVOK 10/02 Q1013", "TAF LZA4 260800Z 2609/2712 31006KT CAVOK")
	}
	for name, tc := range map[string]struct {
		metar, taf, item string
		isGreen          bool
	}{
		"plain NIL": {metar: "METAR LZA1 260900Z NIL", taf: "TAF LZA1 260800Z NIL", isGreen: true},
		"TAF NIL": {
			metar: "METAR LZA1 260900Z NIL", taf: "TAF LZA1 260800Z NIL TEMPO 2609/2612 +TSRA",
			item: "LZA1 TAF unrecognized group (TEMPO, 2609/2612, +TSRA)",
		},
		"TAF CNL": {
			metar: "METAR LZA1 260900Z NIL", taf: "TAF LZA1 260800Z 2609/2712 CNL +TSRA",
			item: "LZA1 TAF unrecognized group (+TSRA)",
		},
		"METAR NIL": {
			metar: "METAR LZA1 260900Z NIL +TSRA", taf: "TAF LZA1 260800Z NIL",
			item: "LZA1 METAR unrecognized group (+TSRA)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			own := tafReport(now, tc.taf)
			metar, err := weather.SelectLatestMetar(tc.metar, now)
			require.NoError(t, err)
			own.Metar, own.MetarFetchedAt = metar, now
			res, err := briefing.Evaluate(quickCheckAt(t, now, etd, own, reference(t)))
			require.NoError(t, err)
			assert.Equal(t, tc.isGreen, len(greenWeatherChecks(res)) > 0)
			assert.Contains(t, notCheckedText(res), tc.item)
		})
	}
}
