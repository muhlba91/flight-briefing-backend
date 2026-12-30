package briefing_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func noteOf(t *testing.T, res briefing.EvalResult, noteID string) briefing.Finding {
	t.Helper()
	notes := notesOf(res, noteID)
	require.Len(t, notes, 1, noteID)
	return notes[0]
}

// besideOwn evaluates another station beside the calm own METAR and TAF.
func besideOwn(t *testing.T, category, metar, taf string) briefing.EvalResult {
	t.Helper()
	return evaluateDeparting(t, reportsAt(t, atClock(9, 15), calmMetar, calmTaf),
		neighborReport(t, category, metar, taf))
}

func TestEvaluate_TheNoteOfAnotherStationNamesItsDistanceAndConditions(t *testing.T) {
	t.Parallel()

	res := besideOwn(t, weather.StationCategoryReference,
		neighborHead+"31006KT 0300 FZFG FEW040 02/02 Q1013", "")

	note := noteOf(t, res, briefing.NoteIDOtherStationReport)
	assert.Equal(t,
		"Report of LZT2 (8 NM), 0900Z: Freezing fog, temp/dewpoint spread 0.0 C. Not part of the rating.",
		note.Reason)
	assert.Equal(t, map[string]any{
		"station_icao": "LZT2", "distance_nm": 8.0, "elev_diff_ft": 30, "issued_at_utc": "2026-12-26T09:00:00Z",
		"conditions": []string{"Freezing fog", "Temp/dewpoint spread 0.0 C"}, "closing": "not_rated",
	}, note.Values)
}

func TestEvaluate_HazardsInANoteSayThatOnlyTheyCount(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		metar, taf string
		noteID     string
		want       string
	}{
		"METAR": {
			neighborHead + "31006KT 0300 TSRA FEW040CB 10/02 Q1013", "", briefing.NoteIDOtherStationReport,
			"Report of LZT2 (8 NM), 0900Z: Thunderstorm, visibility 0.3 km. Only hazards count.",
		},
		"METAR hail alone": {
			neighborHead + "31006KT 9999 GR FEW040", "", briefing.NoteIDOtherStationReport,
			"Report of LZT2 (8 NM), 0900Z: GR. Only hazards count.",
		},
		"METAR recent": {
			neighborHead + "31006KT 9999 FEW040 RETS", "", briefing.NoteIDOtherStationReport,
			"Report of LZT2 (8 NM), 0900Z: RETS. Only hazards count.",
		},
		"TAF": {
			"", otherTaf + "31006KT 9999 FZRA FEW040", briefing.NoteIDOtherStationForecast,
			"Forecast of LZT2 (8 NM), issued 0800Z: Freezing precipitation. Only hazards count.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := besideOwn(t, weather.StationCategoryReference, tc.metar, tc.taf)

			assert.Equal(t, tc.want, noteOf(t, res, tc.noteID).Reason, name)
		})
	}
}

func TestEvaluate_TwoTafsOfAStationAreOneNoteWithTheLaterIssueTime(t *testing.T) {
	t.Parallel()

	first := neighborReport(t, weather.StationCategoryReference, "",
		"TAF LZT2 260800Z 2609/2610 31006KT 0300 FG")
	second := neighborReport(t, weather.StationCategoryReference, "",
		"TAF LZT2 260900Z 2610/2712 31006KT 9999 OVC002")

	res := evaluateDeparting(t, reportsAt(t, atClock(9, 15), calmMetar, calmTaf), first, second)

	note := noteOf(t, res, briefing.NoteIDOtherStationForecast)
	assert.Contains(t, note.Reason, "issued 0900Z: ")
	assert.Contains(t, note.Reason, "Fog")
	assert.Contains(t, note.Reason, "eiling 200 ft")
	assert.Len(t, note.InputIDs, 2)
}

func TestEvaluate_ADistantProxyIsNotedForDangerousWeatherOnly(t *testing.T) {
	t.Parallel()

	const low = "31030KT 0300 FG OVC002 02/02 Q1013 ABCDEF"
	proxy := weather.StationCategoryDistantProxy
	quiet := besideOwn(t, proxy, neighborHead+low, otherTaf+low)
	assert.Empty(t, notesOf(quiet, briefing.NoteIDOtherStationReport))
	assert.Empty(t, notesOf(quiet, briefing.NoteIDOtherStationForecast))

	hail := besideOwn(t, proxy, neighborHead+"31030KT 0300 GR OVC002 WS R29", otherTaf+"31006KT 0300 GR OVC002")
	assert.Equal(t, "Report of LZT2 (8 NM), 0900Z: GR. Only hazards count.",
		noteOf(t, hail, briefing.NoteIDOtherStationReport).Reason)
	assert.Equal(t, "Forecast of LZT2 (8 NM), issued 0800Z: GR. Only hazards count.",
		noteOf(t, hail, briefing.NoteIDOtherStationForecast).Reason)
}

func TestEvaluate_AnIgnoredDistantProxyMetarIsNotedForDangerousWeatherOnly(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		groups string
		want   string
	}{
		"low cloud": {"31030KT 0300 FG OVC002", ""},
		"storm": {
			"31030KT 0300 TSRA OVC002",
			"Report of LZT2 (8 NM), 0900Z: Thunderstorm. Not part of the rating.",
		},
		"hail in a trend": {
			calmGroups + " TEMPO GR", "Report of LZT2 (8 NM), 0900Z: GR. Not part of the rating.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			in := quickCheckAt(t, now, atClock(10, 0), reportsAt(t, now, calmMetar, calmTaf),
				neighborReport(t, weather.StationCategoryDistantProxy, neighborHead+tc.groups, ""))
			in.Aerodromes[0].Role = briefing.RoleDestination
			res, err := evaluateChecked(t, in)
			require.NoError(t, err)

			assert.Empty(t, notesOf(res, briefing.NoteIDLatestReport), name)
			if tc.want == "" {
				assert.Empty(t, notesOf(res, briefing.NoteIDOtherStationReport), name)
				return
			}
			assert.Equal(t, tc.want, noteOf(t, res, briefing.NoteIDOtherStationReport).Reason, name)
		})
	}
}

func TestEvaluate_TheLatestReportOfAnotherStationNamesItsDistance(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		category string
		groups   string
		want     string
	}{
		"reference": {
			weather.StationCategoryReference, "31006KT 0300 FG FEW040",
			"Latest report from LZT2 (8 NM), 0900Z. Fog. Not part of the rating.",
		},
		"clear distant proxy": {weather.StationCategoryDistantProxy, "31006KT 0300 FG FEW040", ""},
		"distant proxy with hail": {
			weather.StationCategoryDistantProxy, "31006KT 0300 FG GR WS R29",
			"Latest report from LZT2 (8 NM), 0900Z. GR. Not part of the rating.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res, err := evaluateChecked(t, quickCheckAt(t, now, atClock(14, 0), reportsAt(t, now, calmMetar, calmTaf),
				neighborReport(t, tc.category, neighborHead+tc.groups, "")))
			require.NoError(t, err)

			if tc.want == "" {
				assert.Empty(t, notesOf(res, briefing.NoteIDLatestReport), name)
				return
			}
			note := noteOf(t, res, briefing.NoteIDLatestReport)
			assert.Equal(t, tc.want, note.Reason, name)
			assert.InDelta(t, 8.0, note.Values["distance_nm"], 1e-9, name)
		})
	}
}

func TestEvaluate_TheAfterWindowNoteNamesTheDistanceOfAnotherStation(t *testing.T) {
	t.Parallel()

	res := besideOwn(t, weather.StationCategoryReference, "", otherTaf+"31006KT 9999 FEW040 TEMPO 2611/2612 GR")

	note := noteOf(t, res, briefing.NoteIDAfterWindowHazard)
	assert.Contains(t, note.Reason, "From LZT2 TAF (8 NM), 0800Z.")
	// what lies only after the window neither rates nor bars green
	assert.Equal(t, "Forecast of LZT2 (8 NM), issued 0800Z: after the window: GR. Not part of the rating.",
		noteOf(t, res, briefing.NoteIDOtherStationForecast).Reason)
	assert.InDelta(t, 8.0, note.Values["distance_nm"], 1e-9)
}

func TestEvaluate_AnUnreadablePartOfAnotherStationSetsNoCapOnTheOwnSpread(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ metar, taf string }{
		"METAR": {neighborHead + calmGroups + " ABCDEF", ""},
		"TAF":   {"", otherTaf + "31006KT 9999 FEW040 ABCDEF"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := besideOwn(t, weather.StationCategoryReference, tc.metar, tc.taf)

			assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckDewpointSpread), name)
			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
		})
	}
}

func TestEvaluate_ANoteNamesTheVisibilityAndWindWhichCannotBeRead(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		category, metar, taf string
		noteID               string
		want                 []string
	}{
		"TAF visibility": {
			weather.StationCategoryReference, "", otherTaf + "31006KT //// FEW040",
			briefing.NoteIDOtherStationForecast,
			[]string{"visibility not readable"},
		},
		"TAF change group wind": {
			weather.StationCategoryReference, "", otherTaf + "31006KT 9999 FEW040 TEMPO 2610/2611 /////KT",
			briefing.NoteIDOtherStationForecast,
			[]string{"wind not readable"},
		},
		"METAR without visibility": {
			weather.StationCategoryDistantPin, neighborHead + "31006KT //// FEW040 10/02 Q1013", "",
			briefing.NoteIDOtherStationReport,
			[]string{"visibility not readable"},
		},
		"METAR unreadable wind": {
			weather.StationCategoryDistantPin, neighborHead + "/////KT 9999 FEW040 10/02 Q1013", "",
			briefing.NoteIDOtherStationReport,
			[]string{"wind not readable"},
		},
		"METAR without wind and visibility": {
			weather.StationCategoryReference, neighborHead + "/////KT //// FEW040 10/02 Q1013", "",
			briefing.NoteIDOtherStationReport,
			[]string{"visibility not readable", "wind not readable"},
		},
		"METAR trend wind": {
			weather.StationCategoryReference, neighborHead + calmGroups + " TEMPO /////KT", "",
			briefing.NoteIDOtherStationReport,
			[]string{"wind not readable"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := besideOwn(t, tc.category, tc.metar, tc.taf)

			note := noteOf(t, res, tc.noteID)
			for _, want := range tc.want {
				assert.Contains(t, strings.ToLower(note.Reason), want, name)
			}
		})
	}
}

func TestEvaluate_AnOwnMetarWithAnUnreadableTrendIsNotComplete(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ own, neighbor, check string }{
		"cloud base": {
			"31006KT 9999 BKN018 10/02 Q1013 TEMPO BKN///", "31006KT 9999 OVC002 10/02 Q1013", rules.CheckCeiling,
		},
		"fog without visibility": {
			"31006KT 6000 BR FEW040 10/02 Q1013 TEMPO FG", "31006KT 0200 FG 10/02 Q1013", rules.CheckVisibility,
		},
		"visibility": {
			"31006KT 6000 BR FEW040 10/02 Q1013 TEMPO ////", "31006KT 0200 FG 10/02 Q1013", rules.CheckVisibility,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reportsAt(t, atClock(9, 15), ownHead+tc.own, calmTaf),
				neighborReport(t, weather.StationCategoryReference, neighborHead+tc.neighbor, ""))

			assert.Equal(t, briefing.RatingRed, ratingOf(t, res, tc.check), name)
		})
	}
}

func TestEvaluate_AStormOrFreezingRainAfterTheWindowSaysThatOnlyHazardsCount(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ group, check, want string }{
		"storm":         {"TSRA", rules.CheckThunderstorm, "thunderstorm"},
		"freezing rain": {"FZRA", rules.CheckFreezingPrecip, "freezing precipitation"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := besideOwn(t, weather.StationCategoryReference, "",
				otherTaf+"31006KT 9999 FEW040 TEMPO 2611/2612 "+tc.group)

			assert.Equal(t, briefing.RatingAmber, ratingOf(t, res, tc.check), name)
			assert.Equal(t,
				"Forecast of LZT2 (8 NM), issued 0800Z: after the window: "+tc.want+". Only hazards count.",
				noteOf(t, res, briefing.NoteIDOtherStationForecast).Reason, name)
		})
	}
}

func TestEvaluate_TheClosingSentenceFollowsWhatRatesAfterTheWindow(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ group, rating, want string }{
		"CB": {
			"TEMPO 2611/2612 FEW040CB", briefing.RatingAmber,
			"Forecast of LZT2 (8 NM), issued 0800Z: after the window: CB. Only hazards count.",
		},
		"PROB30 storm": {
			"PROB30 2611/2612 TSRA", briefing.RatingGreen,
			"Forecast of LZT2 (8 NM), issued 0800Z: after the window: thunderstorm. Not part of the rating.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := besideOwn(t, weather.StationCategoryReference, "", otherTaf+"31006KT 9999 FEW040 "+tc.group)

			assert.Equal(t, tc.rating, ratingOf(t, res, rules.CheckThunderstorm), name)
			assert.Equal(t, tc.want, noteOf(t, res, briefing.NoteIDOtherStationForecast).Reason, name)
		})
	}
}

func TestEvaluate_ANoteOnUnreadableGroupsWhichCapACheckHasNoClosingSentence(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ ownMetar, ownTaf, metar, taf, noteID, want string }{
		"METAR, own one without temperature": {
			ownHead + "31006KT 9999 FEW040 Q1013", calmTaf,
			neighborHead + calmGroups + " ABCDEF", "",
			briefing.NoteIDOtherStationReport, "Report of LZT2 (8 NM), 0900Z: unreadable groups.",
		},
		"TAF, own one without sky": {
			calmMetar, ownTafHead + "31006KT 9999",
			"", otherTaf + "31006KT 9999 FEW040 ABCDEF",
			briefing.NoteIDOtherStationForecast, "Forecast of LZT2 (8 NM), issued 0800Z: unreadable groups.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reportsAt(t, atClock(9, 15), tc.ownMetar, tc.ownTaf),
				neighborReport(t, weather.StationCategoryReference, tc.metar, tc.taf))

			assert.Equal(t, tc.want, noteOf(t, res, tc.noteID).Reason, name)
		})
	}
}

func TestEvaluate_ANoteNamesEachInputOnce(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	const storm = neighborHead + "31006KT 9999 TSRA FEW040CB"
	in := quickCheckAt(t, now, atClock(10, 0), reportsAt(t, now, calmMetar, calmTaf),
		neighborReport(t, weather.StationCategoryDistantProxy, storm+" 10/02\n"+storm+" 11/02", ""))
	in.Aerodromes[0].Role = briefing.RoleDestination
	res, err := evaluateChecked(t, in)
	require.NoError(t, err)

	assert.Len(t, noteOf(t, res, briefing.NoteIDOtherStationReport).InputIDs, 1)
}

// forecastStationBeside evaluates 2 h ahead the calm own METAR without an own TAF, beside another station with
// a complete TAF and the given METAR groups.
func forecastStationBeside(t *testing.T, groups string) briefing.EvalResult {
	t.Helper()
	now := atClock(9, 15)
	// late enough for the escalation, early enough for the trends of the METAR to reach the window
	res, err := evaluateChecked(t, quickCheckAt(t, now, atClock(11, 16), ownMetarOnly(t),
		neighborReport(t, weather.StationCategoryReference, "METAR LZT2 260910Z "+groups, neighborTaf)))
	require.NoError(t, err)
	return res
}

func TestEvaluate_TheForecastStationsMetarMakesNoCheckIncompleteBesideACompleteOwnOne(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ groups, check string }{
		"broken without base":    {"31006KT 9999 BKN/// 10/02 Q1013", rules.CheckCeiling},
		"vertical visibility":    {"31006KT 9999 VV/// 10/02 Q1013", rules.CheckCeiling},
		"unreadable in trend":    {"31006KT 9999 FEW040 10/02 Q1013 TEMPO ////", rules.CheckVisibility},
		"fog without visibility": {"31006KT 9999 FEW040 10/02 Q1013 TEMPO FG", rules.CheckVisibility},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := forecastStationBeside(t, tc.groups)

			assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, tc.check), name)
		})
	}
}

func TestEvaluate_WhatTheForecastStationsMetarDoesNotRateIsNoted(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		groups     string
		noted, not []string
	}{
		"precipitation and shear": {
			"31006KT //// +SHRA FEW040 10/02 Q1013 WS R29",
			[]string{"visibility not readable", "+SHRA", "WS R29"},
			nil,
		},
		"obscuration, base and wind": {
			"/////KT //// HZ BKN/// 10/02 Q1013",
			[]string{"visibility not readable", "HZ", "cloud base not readable", "wind not readable"},
			nil,
		},
		"what rates is not noted": {
			"31030KT 0300 RA FG OVC002 10/02 Q1013",
			[]string{"RA"},
			[]string{"fog", "eiling", "over"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			note := noteOf(t, forecastStationBeside(t, tc.groups), briefing.NoteIDOtherStationReport)

			for _, want := range tc.noted {
				assert.Contains(t, note.Reason, want, name)
			}
			for _, unwanted := range tc.not {
				assert.NotContains(t, strings.ToLower(note.Reason), unwanted, name)
			}
		})
	}
}

func TestEvaluate_AnOwnTafWithUnknownGroupsOutsideTheWindowIsNotComplete(t *testing.T) {
	t.Parallel()

	later := reportsAt(t, atClock(9, 15), calmMetar, "TAF LZA1 260800Z 2614/2620 31006KT 9999 FEW040 ABCDEF")
	later.Metar = nil

	res := evaluateDeparting(t, reportsAt(t, atClock(9, 15), calmMetar, calmTaf), later,
		neighborReport(t, weather.StationCategoryReference, "", otherTaf+"31006KT 0300 FG OVC002"))

	assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckVisibility))
}

func TestEvaluate_RunwayShearElsewhereCapsNothingBesideACompleteOwnWind(t *testing.T) {
	t.Parallel()

	res := evaluateDeparting(t,
		reportsAt(t, atClock(9, 15), ownHead+"31006KT 9999 FEW040 Q1013", calmTaf),
		neighborReport(t, weather.StationCategoryReference, neighborHead+calmGroups+" WS R29", ""))

	assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckDewpointSpread))
}

func TestEvaluate_RunwayShearElsewhereCapsOnlyWhatTheOwnMetarLacksWithItsWind(t *testing.T) {
	t.Parallel()

	res := evaluateDeparting(t,
		reportsAt(t, atClock(9, 15), ownHead+"/////KT 9999 FEW040 10/02 Q1013", calmTaf),
		neighborReport(t, weather.StationCategoryReference, neighborHead+calmGroups+" WS R29", ""))

	assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckDewpointSpread))
	assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckVisibility))
}

func TestEvaluate_TheLatestReportNamesAThunderstormInTheVicinity(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	res, err := evaluateChecked(t, quickCheckAt(t, now, atClock(14, 0), reportsAt(t, now, calmMetar, calmTaf),
		neighborReport(t, weather.StationCategoryReference, neighborHead+"31006KT 9999 VCTS FEW040", "")))
	require.NoError(t, err)

	assert.Equal(t, "Latest report from LZT2 (8 NM), 0900Z. VCTS. Not part of the rating.",
		noteOf(t, res, briefing.NoteIDLatestReport).Reason)
}

func TestEvaluate_ANoteKeepsTheIssueTimeOfAReportWhichDoesNotReachTheWindow(t *testing.T) {
	t.Parallel()

	for name, taf := range map[string]string{
		"outside the window": "TAF LZT2 260800Z 2614/2620 31006KT 9999 FEW040 ABCDEF",
		"cancelled":          "TAF LZT2 260800Z 2609/2712 CNL ABCDEF",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			note := noteOf(t, besideOwn(t, weather.StationCategoryReference, "", taf),
				briefing.NoteIDOtherStationForecast)

			assert.Contains(t, note.Reason, "issued 0800Z: unreadable groups.", name)
			assert.Equal(t, "2026-12-26T08:00:00Z", note.Values["issued_at_utc"], name)
		})
	}
}

func TestEvaluate_NoteClosing(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		taf     string
		closing any
	}{
		"not rated":    {"31006KT 0500 FG VV001", "not_rated"},
		"hazards only": {"31006KT 9999 TS FEW040CB", "hazards_only"},
		"neither":      {"31006KT 9999 FEW040 FOOBAR", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			now := atClock(9, 15)
			other := makeStationReport(t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now,
				"", "TAF LZA2 260815Z 2609/2618 "+tc.taf)
			res := evaluateRole(t, briefing.RoleDestination, now, atClock(10, 0),
				ownReport(t, now, "", morning), other)

			notes := notesOf(res, briefing.NoteIDOtherStationForecast)
			require.Len(t, notes, 1)
			assert.Equal(t, tc.closing, notes[0].Values["closing"], notes[0].Reason)
		})
	}
}
