package briefing_test

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

var weatherChecks = []string{ //nolint:gochecknoglobals // list of the nine weather checks
	rules.CheckCeiling,
	rules.CheckVisibility,
	rules.CheckThunderstorm,
	rules.CheckFreezingPrecip,
	rules.CheckCrosswind,
	rules.CheckTailwind,
	rules.CheckSurfaceWind,
	rules.CheckGustSpread,
	rules.CheckDewpointSpread,
}

func validityStation(icao string) weather.Station {
	return weather.Station{
		ICAO: icao, Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}
}

func evaluateRole(
	t *testing.T,
	role string,
	now, etd time.Time,
	stations ...briefing.StationReportInput,
) briefing.EvalResult {
	t.Helper()
	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
		ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
		Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
		Aerodromes: []briefing.AerodromeEvalInput{{
			Role: role, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
			TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
			CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
			Stations: stations,
		}},
		Rules: loadTestRules(t),
	})
	require.NoError(t, err)
	return res
}

func ownReport(t *testing.T, now time.Time, metar, taf string) briefing.StationReportInput {
	t.Helper()
	return makeStationReport(
		t, validityStation("LZA1"), weather.StationCategoryOwn, 0, 0, 0, now, metar, taf,
	)
}

func TestEvaluate_GreenEndsAtDeparturePhase(t *testing.T) {
	t.Parallel()

	etd := utcTime(2026, time.December, 26, 14, 0)
	phaseStart := utcTime(2026, time.December, 26, 12, 0)
	tafEnd := utcTime(2026, time.December, 27, 6, 0)
	const taf = "TAF LZA1 260500Z 2606/2706 31006KT CAVOK"

	for _, role := range []string{briefing.RoleQuickCheck, briefing.RoleDeparture} {
		for _, now := range []time.Time{utcTime(2026, time.December, 26, 7, 0), phaseStart} {
			t.Run(role+" at "+now.Format("1504Z"), func(t *testing.T) {
				t.Parallel()
				res := evaluateRole(t, role, now, etd, ownReport(t, now, "", taf))
				for _, f := range res.Findings {
					if f.CheckCode == nil || *f.CheckCode == rules.CheckDaylight {
						continue
					}
					require.Equal(t, briefing.RatingGreen, *f.Rating, *f.CheckCode)
					assert.Equal(t, phaseStart, *f.StaleAt, *f.CheckCode)
				}
				daylight := findCheck(t, res.Findings, "LZA1", rules.CheckDaylight)
				assert.Equal(t, utcTime(2027, time.January, 20, 23, 59).Add(59*time.Second), *daylight.StaleAt)
			})
		}
	}

	t.Run("worse rating keeps its stale_at", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 7, 0)
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd,
			ownReport(t, now, "", "TAF LZA1 260500Z 2606/2706 31006KT 6000 FEW040"))
		vis := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
		require.Equal(t, briefing.RatingAmber, *vis.Rating)
		assert.Equal(t, tafEnd, *vis.StaleAt)
	})

	for _, role := range []string{briefing.RoleDestination, briefing.RoleAlternate} {
		t.Run(role+" keeps the forecast end", func(t *testing.T) {
			t.Parallel()
			now := utcTime(2026, time.December, 26, 7, 0)
			res := evaluateRole(t, role, now, etd, ownReport(t, now, "", taf))
			f := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
			require.Equal(t, briefing.RatingGreen, *f.Rating)
			assert.Equal(t, tafEnd, *f.StaleAt)
		})
	}

	t.Run("note has no end", func(t *testing.T) {
		t.Parallel()
		note := []briefing.Finding{{Kind: briefing.KindNote, Subject: "LZA1"}}
		briefing.EndGreenAtDeparturePhaseForTest(note, briefing.AerodromeEvalInput{Role: briefing.RoleQuickCheck},
			briefing.EvalInput{NowUTC: utcTime(2026, time.December, 26, 7, 0), ETD: etd})
		assert.Nil(t, note[0].StaleAt)
	})

	t.Run("departure phase keeps the observation age", func(t *testing.T) {
		t.Parallel()
		now := phaseStart.Add(time.Minute)
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd,
			ownReport(t, now, "METAR LZA1 261150Z 31006KT CAVOK 04/M02 Q1022", taf))
		f := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
		require.Equal(t, briefing.RatingGreen, *f.Rating)
		assert.Equal(t, utcTime(2026, time.December, 26, 13, 20), *f.StaleAt)
	})
}

func TestEvaluate_OnlyGreenEndsAtDeparturePhase(t *testing.T) {
	t.Parallel()

	etd := utcTime(2026, time.December, 26, 14, 0)
	phaseStart := utcTime(2026, time.December, 26, 12, 0)
	now := utcTime(2026, time.December, 26, 7, 0)
	seen := map[string]bool{}
	for name, taf := range map[string]string{
		"red":     "TAF LZA1 260500Z 2606/2706 31006KT 0800 TSRA BKN003CB",
		"purple":  "TAF LZA1 260500Z 2606/2706 31006KT CAVOK XYZZY",
		"unknown": "",
	} {
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, ownReport(t, now, "", taf))
		for _, f := range res.Findings {
			if f.Rating == nil || *f.Rating == briefing.RatingGreen {
				continue
			}
			seen[*f.Rating] = true
			if f.StaleAt != nil {
				assert.NotEqual(t, phaseStart, *f.StaleAt, "%s %s", name, *f.CheckCode)
			}
		}
	}
	assert.True(t, seen[briefing.RatingRed] && seen[briefing.RatingPurple] && seen[briefing.RatingUnknown], seen)
}

// assertOneInput proves that LZA1 has exactly one missing input of the source.
func assertOneInput(t *testing.T, res briefing.EvalResult, source, status string) {
	t.Helper()
	var got []string
	for _, m := range res.InputsStatus.MissingInputs {
		if m.Subject == "LZA1" && m.Source == source {
			got = append(got, m.Status)
		}
	}
	assert.Equal(t, []string{status}, got)
}

func TestEvaluate_FutureLinesAreLimited(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 0)
	etd := utcTime(2026, time.December, 26, 10, 0)
	var lines strings.Builder
	lines.WriteString("METAR LZA1 260850Z 31006KT CAVOK 04/M02 Q1022")
	for _, group := range []string{"27085", "27086", "27087", "27088", "27089"} {
		// the odd prefix lets the limit split a two-byte character
		lines.WriteString("\nMETAR LZA1 270850Z 31006KT CAVOK 04/M02 Q1022 RMK " + group + strings.Repeat("ä", 250))
	}
	metar, err := weather.SelectLatestMetar(lines.String(), now)
	require.NoError(t, err)
	rep := ownReport(t, now, "", "TAF LZA1 260500Z 2606/2706 31006KT CAVOK")
	rep.MetarFetched, rep.MetarFetchedAt, rep.MetarRaw, rep.Metar = true, now, lines.String(), metar
	res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, rep)

	var listed []string
	for _, item := range res.NotChecked {
		if strings.Contains(item.Item, "issue time in the future") {
			listed = append(listed, item.Item)
		}
	}
	require.Len(t, listed, 4)
	for _, item := range listed[:3] {
		assert.Less(t, len(item), 300)
		assert.True(t, utf8.ValidString(item))
	}
	assert.Equal(t, "LZA1 METAR: 2 further report lines with an issue time in the future", listed[3])
	assert.NotEqual(t, briefing.RatingGreen, res.AutoDirection.Rating)
	assertOneInput(t, res, "metar", briefing.InputStatusFailed)
}

func TestEvaluate_OneFurtherFutureLine(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 0)
	const lines = "METAR LZA1 260850Z 31006KT CAVOK 04/M02 Q1022\n" +
		"METAR LZA1 270830Z 31006KT CAVOK 04/M02 Q1022\n" +
		"METAR LZA1 270835Z 31006KT CAVOK 04/M02 Q1022\n" +
		"METAR LZA1 270840Z 31006KT CAVOK 04/M02 Q1022\n" +
		"METAR LZA1 270845Z 31006KT CAVOK 04/M02 Q1022"
	metar, err := weather.SelectLatestMetar(lines, now)
	require.NoError(t, err)
	rep := ownReport(t, now, "", "TAF LZA1 260500Z 2606/2706 31006KT CAVOK")
	rep.MetarFetched, rep.MetarFetchedAt, rep.MetarRaw, rep.Metar = true, now, lines, metar
	res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(time.Hour), rep)

	assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing,
		"LZA1 METAR: 1 further report line with an issue time in the future"))
}

func TestEvaluate_FutureReports(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 0)
	etd := utcTime(2026, time.December, 26, 10, 0)
	const (
		cleanTaf   = "TAF LZA1 260500Z 2606/2706 31006KT CAVOK"
		futureLine = "\nMETAR LZA1 270850Z 31006KT CAVOK 04/M02 Q1022"
		metarGap   = "LZA1 METAR report line with an issue time in the future: " +
			"METAR LZA1 270850Z 31006KT CAVOK 04/M02 Q1022"
	)

	withLines := func(t *testing.T, lines string) briefing.StationReportInput {
		t.Helper()
		rep := ownReport(t, now, "", cleanTaf)
		m, err := weather.SelectLatestMetar(lines, now)
		require.NoError(t, err)
		rep.MetarFetched, rep.MetarFetchedAt, rep.MetarRaw, rep.Metar = true, now, lines, m
		return rep
	}
	assertNoGreenWeather := func(t *testing.T, res briefing.EvalResult) {
		t.Helper()
		for _, code := range weatherChecks {
			for _, f := range res.Findings {
				if f.CheckCode != nil && *f.CheckCode == code {
					assert.NotEqual(t, briefing.RatingGreen, *f.Rating, code)
				}
			}
		}
		assert.NotEqual(t, briefing.RatingGreen, res.AutoDirection.Rating)
	}

	t.Run("each future line is listed with its text", func(t *testing.T) {
		t.Parallel()
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, withLines(t,
			"METAR LZA1 260850Z 31006KT CAVOK 04/M02 Q1022"+futureLine+
				"\nMETAR LZA1 270900Z 31006KT 9999 TSRA FEW045CB 04/M02 Q1022"))
		assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing, metarGap))
		assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing,
			"LZA1 METAR report line with an issue time in the future: "+
				"METAR LZA1 270900Z 31006KT 9999 TSRA FEW045CB 04/M02 Q1022"))
		assertOneInput(t, res, "metar", briefing.InputStatusFailed)
	})

	for name, line := range map[string]string{
		"NIL": "METAR LZA1 270850Z NIL",
		"CNL": "METAR LZA1 270850Z CNL",
	} {
		t.Run("future "+name+" METAR line bars green and is listed", func(t *testing.T) {
			t.Parallel()
			res := evaluateRole(t, briefing.RoleQuickCheck, now, etd,
				withLines(t, "METAR LZA1 260850Z 31006KT CAVOK 04/M02 Q1022\n"+line))
			assertNoGreenWeather(t, res)
			assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing,
				"LZA1 METAR report line with an issue time in the future: "+line))
			assertOneInput(t, res, "metar", briefing.InputStatusFailed)
		})
	}

	for name, taf := range map[string]string{
		"NIL": "TAF LZA1 270500Z NIL",
		"CNL": "TAF LZA1 270500Z CNL",
	} {
		t.Run("future "+name+" TAF bars green and is listed", func(t *testing.T) {
			t.Parallel()
			ref := makeStationReport(t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now,
				"", "TAF LZA2 260500Z 2606/2706 31006KT CAVOK")
			res := evaluateRole(t, briefing.RoleQuickCheck, now, etd,
				ownReport(t, now, "METAR LZA1 260850Z 31006KT CAVOK 04/M02 Q1022", taf), ref)
			assertNoGreenWeather(t, res)
			assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing,
				"LZA1 TAF issue time is in the future"))
			assert.NotContains(t, res.InputsStatus.Summary, "All active weather inputs current")
		})
	}

	t.Run("future METAR which was not selected before is not rated", func(t *testing.T) {
		t.Parallel()
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd,
			ownReport(t, now, "METAR LZA1 260911Z 31006KT CAVOK 04/M02 Q1022", cleanTaf))
		assertNoGreenWeather(t, res)
		assertOneInput(t, res, "metar", briefing.InputStatusFailed)
		assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing,
			"LZA1 METAR report line with an issue time in the future: METAR LZA1 260911Z 31006KT CAVOK 04/M02 Q1022"))
	})

	t.Run("substitute TAF is not named for the METAR", func(t *testing.T) {
		t.Parallel()
		ref := makeStationReport(t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now,
			"", "TAF LZA2 260500Z 2606/2706 31006KT CAVOK")
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd,
			ownReport(t, now, "METAR LZA1 260911Z 31006KT CAVOK 04/M02 Q1022", ""), ref)
		substitutes := map[string]bool{}
		for _, m := range res.InputsStatus.MissingInputs {
			if m.Subject == "LZA1" {
				substitutes[m.Source] = m.Substitute != nil
			}
		}
		assert.Equal(t, map[string]bool{"metar": false, "taf": true}, substitutes)
	})

	t.Run("future TAF outside the window bars green by itself", func(t *testing.T) {
		t.Parallel()
		ref := makeStationReport(t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now,
			"", "TAF LZA2 260500Z 2606/2706 31006KT CAVOK")
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, ownReport(t, now,
			"METAR LZA1 260850Z 31006KT CAVOK 04/M02 Q1022", "TAF LZA1 270500Z 2706/2806 31006KT CAVOK"), ref)
		assertNoGreenWeather(t, res)
		assertOneInput(t, res, "taf", briefing.InputStatusFailed)
		assert.NotContains(t, res.InputsStatus.Summary, "All active weather inputs current")
	})

	t.Run("older METAR is rated, the gap bars green", func(t *testing.T) {
		t.Parallel()
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd,
			withLines(t, "METAR LZA1 260850Z 31006KT CAVOK 04/M02 Q1022"+futureLine))
		assertNoGreenWeather(t, res)
		assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing, metarGap))
		assertOneInput(t, res, "metar", briefing.InputStatusFailed)
		assert.NotContains(t, res.InputsStatus.Summary, "All active weather inputs current")
		assert.Contains(t,
			findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Reason, "issue time in the future")
	})

	t.Run("gap is listed when the older METAR is stale", func(t *testing.T) {
		t.Parallel()
		res := evaluateRole(t, briefing.RoleDestination, now, now.Add(5*time.Hour),
			withLines(t, "METAR LZA1 260600Z 31006KT CAVOK 04/M02 Q1022"+futureLine))
		assertNoGreenWeather(t, res)
		assertOneInput(t, res, "metar", briefing.InputStatusStale)
		assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing, metarGap))
	})

	t.Run("only future METARs with a covering TAF", func(t *testing.T) {
		t.Parallel()
		rep := ownReport(t, now, "", cleanTaf)
		rep.MetarFetched, rep.MetarFetchedAt, rep.MetarRaw = true, now, strings.TrimSpace(futureLine)
		_, rep.MetarParseErr = weather.SelectLatestMetar(rep.MetarRaw, now)
		res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(5*time.Hour), rep)
		assertNoGreenWeather(t, res)
		assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing, metarGap))
		assertOneInput(t, res, "metar", briefing.InputStatusFailed)
	})

	t.Run("future TAF keeps hazards and bars green", func(t *testing.T) {
		t.Parallel()
		res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(5*time.Hour),
			ownReport(t, now, "", "TAF LZA1 270500Z 2606/2706 31006KT 9999 TSRA FEW045"))
		assertNoGreenWeather(t, res)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
		assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing,
			"LZA1 TAF issue time is in the future"))
	})

	t.Run("TAF validity may start in the future", func(t *testing.T) {
		t.Parallel()
		res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(5*time.Hour),
			ownReport(t, now, "", "TAF LZA1 260900Z 2612/2712 31006KT CAVOK"))
		assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
	})
}

func TestEvaluate_UncoveredTaf(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 13, 0)
	const (
		metar       = "METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022"
		partial     = "TAF LZA1 260500Z 2606/2613 31006KT CAVOK"
		ended       = "TAF LZA1 260500Z 2606/2612 31006KT CAVOK"
		covering    = "TAF LZA2 260500Z 2606/2706 31006KT CAVOK"
		ownCovering = "TAF LZA1 260500Z 2606/2706 31006KT CAVOK"
		item        = "LZA1 TAF does not cover the flight window 261245Z to 261400Z"
		allOK       = "All active weather inputs current"
	)
	tafEntries := func(res briefing.EvalResult) []briefing.InputsStatusMissingItem {
		out := make([]briefing.InputsStatusMissingItem, 0)
		for _, m := range res.InputsStatus.MissingInputs {
			if m.Subject == "LZA1" && m.Source == "taf" {
				out = append(out, m)
			}
		}
		return out
	}

	for name, taf := range map[string]string{"in part": partial, "not at all": ended} {
		t.Run("missing when the window is covered "+name, func(t *testing.T) {
			t.Parallel()
			res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, ownReport(t, now, metar, taf))
			assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing, item))
			require.Len(t, tafEntries(res), 1)
			assert.Equal(t, briefing.InputStatusMissing, tafEntries(res)[0].Status)
			assert.NotContains(t, res.InputsStatus.Summary, allOK)
		})

		t.Run("expected later when the window is covered "+name, func(t *testing.T) {
			t.Parallel()
			rep := ownReport(t, now, "", taf)
			validity := 3
			rep.Selected.Station.TafValidityH = &validity
			rep.Selected.Station.Hours.Taf = &weather.TafHours{IssueUTC: []string{"0915", "1115", "1215"}}
			res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, rep)
			want := item
			if taf == ended {
				want = "LZA1 TAF"
			}
			assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonNotYetAvailable, want))
			require.Len(t, tafEntries(res), 1)
			assert.Equal(t, briefing.InputStatusNotYetAvailable, tafEntries(res)[0].Status)
			// valid for 3 h from 1200Z, the one of 1115Z is the first to reach 1400Z
			assert.Equal(t, utcTime(2026, time.December, 26, 11, 15), *tafEntries(res)[0].ExpectedAt)
			assert.NotContains(t, res.InputsStatus.Summary, allOK)
		})
	}

	t.Run("TAF which starts after the window start", func(t *testing.T) {
		t.Parallel()
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd,
			ownReport(t, now, metar, "TAF LZA1 260900Z 2613/2706 31006KT CAVOK"))
		assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing, item))
		require.Len(t, tafEntries(res), 1)
	})

	t.Run("next issue ahead is listed with the substitute when a reference TAF covers", func(t *testing.T) {
		t.Parallel()
		rep := ownReport(t, now, metar, ended)
		validity := 3
		rep.Selected.Station.TafValidityH = &validity
		ref := makeStationReport(
			t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now, "", covering,
		)
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, rep, ref)
		assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonNotYetAvailable, "LZA1 TAF"))
		require.Len(t, tafEntries(res), 1)
		assert.Equal(t, briefing.InputStatusNotYetAvailable, tafEntries(res)[0].Status)
		require.NotNil(t, tafEntries(res)[0].Substitute)
		assert.Contains(t, *tafEntries(res)[0].Substitute, "LZA2 TAF")
	})

	t.Run("unknown reason does not claim missing station data", func(t *testing.T) {
		t.Parallel()
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, ownReport(t, now, "", ended))
		for _, code := range []string{rules.CheckCeiling, rules.CheckCrosswind} {
			f := findCheck(t, res.Findings, "LZA1", code)
			require.Equal(t, briefing.RatingUnknown, *f.Rating)
			assert.Equal(t, "Weather at LZA1 unavailable: no TAF which was read covers the flight window", f.Reason)
		}
	})

	t.Run("the own TAF is listed with its substitute when a reference TAF covers", func(t *testing.T) {
		t.Parallel()
		ref := makeStationReport(
			t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now, "", covering,
		)
		for _, taf := range []string{partial, ended} {
			alone := evaluateRole(t, briefing.RoleQuickCheck, now, etd, ownReport(t, now, metar, ownCovering), ref)
			res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, ownReport(t, now, metar, taf), ref)
			require.Len(t, tafEntries(res), 1)
			assert.Equal(t, briefing.InputStatusMissing, tafEntries(res)[0].Status)
			require.NotNil(t, tafEntries(res)[0].Substitute)
			assert.Contains(t, *tafEntries(res)[0].Substitute, "LZA2 TAF")
			assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing, item))
			assert.Equal(t, alone.AutoDirection, res.AutoDirection)
		}
	})

	t.Run("a partial TAF of another station is not listed", func(t *testing.T) {
		t.Parallel()
		near := makeStationReport(
			t, validityStation("LZA3"), weather.StationCategoryReference, 5, 90, 0, now,
			"", "TAF LZA3 260500Z 2606/2613 31006KT CAVOK",
		)
		ref := makeStationReport(
			t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now, "", covering,
		)
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, ownReport(t, now, metar, ownCovering), near, ref)
		for _, m := range res.InputsStatus.MissingInputs {
			if m.Source == "taf" {
				assert.NotEqual(t, "LZA3", m.Subject)
			}
		}
	})
}

func TestResolveDefaultETD_UnknownRuleIsNextHour(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	nextHour := utcTime(2026, time.December, 26, 10, 0)
	for _, rule := range []*string{nil, strPtr("next_hour"), strPtr("tomorrow")} {
		assert.Equal(t, nextHour, briefing.ResolveDefaultETDForTest(now, rule))
	}
}
