package briefing_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	neighbourHead = "METAR LZT2 260900Z "
	neighbourTaf  = "TAF LZT2 260800Z 2609/2712 31006KT 9999 FEW040"
)

// neighbourReport are the reports of another station of the given category.
func neighbourReport(t *testing.T, category, metar, taf string) briefing.StationReportInput {
	t.Helper()
	rep := pinnedReport(t, atClock(9, 15), "LZT2", "", metar, taf)
	rep.Selected.Category = category
	return rep
}

// ownMetarOnly is the METAR of the aerodrome itself, which has no TAF.
func ownMetarOnly(t *testing.T) briefing.StationReportInput {
	t.Helper()
	rep := pinnedReport(t, atClock(9, 15), "LZA1", "", calmMetar, "")
	rep.Selected.Category, rep.Selected.DistanceNM, rep.Selected.ElevDiffFt = weather.StationCategoryOwn, 0, 0
	return rep
}

// inputsOfStation are the ids of the METAR inputs of a station.
func inputsOfStation(res briefing.EvalResult, icao string) []uuid.UUID {
	var ids []uuid.UUID
	for _, in := range res.Inputs {
		if in.StationICAO != nil && *in.StationICAO == icao && in.Source == "metar" {
			ids = append(ids, in.ID)
		}
	}
	return ids
}

func assertNoInputOf(t *testing.T, res briefing.EvalResult, icao, name string) {
	t.Helper()
	ids := inputsOfStation(res, icao)
	require.NotEmpty(t, ids, name)
	for _, f := range res.Findings {
		if f.Kind != briefing.KindCheck {
			continue
		}
		for _, id := range ids {
			assert.NotContains(t, f.InputIDs, id, "%s: %s", name, f.Reason)
		}
	}
}

func TestEvaluate_ACompleteOwnMetarKeepsOtherMetarsFromRating(t *testing.T) {
	t.Parallel()

	const bad = "31030G45KT 0300 FG OVC002 02/02 Q1013"
	now := atClock(9, 15)
	for _, category := range []string{
		weather.StationCategoryReference, weather.StationCategoryDistantPin, weather.StationCategoryDistantProxy,
	} {
		t.Run(category, func(t *testing.T) {
			t.Parallel()

			own := reportsAt(t, now, calmMetar, calmTaf)
			alone := evaluateDeparting(t, own)
			res := evaluateDeparting(t, own, neighbourReport(t, category, neighbourHead+bad, ""))

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, category)
			assertNoInputOf(t, res, "LZT2", category)
			for _, f := range res.Findings {
				if f.Kind != briefing.KindCheck || f.Subject != "LZA1" || f.CheckCode == nil {
					continue
				}
				assert.Equal(t, findCheck(t, alone.Findings, "LZA1", *f.CheckCode).StaleAt, f.StaleAt, f.Reason)
			}
			assert.Equal(t,
				findCheck(t, alone.Findings, "LZA1", rules.CheckCrosswind).Values["runway_ends"],
				findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Values["runway_ends"], category)
			notes := notesOf(res, briefing.NoteIDOtherStationReport)
			// a distant proxy is noted for dangerous weather only
			if category == weather.StationCategoryDistantProxy {
				assert.Empty(t, notes, category)
				return
			}
			require.Len(t, notes, 1, category)
			assert.Contains(t, notes[0].Reason, "Report of LZT2 (8 NM), 0900Z: ", category)
			for _, want := range []string{"fog", "ceiling 200 ft", "over the red limit", "spread 0.0 C"} {
				assert.Contains(t, strings.ToLower(notes[0].Reason), strings.ToLower(want), category)
			}
		})
	}
}

func TestEvaluate_AnIncompleteOwnMetarLeavesOtherMetarsRating(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, own := range map[string]string{
		"without wind": ownHead + "/////KT 9999 FEW040 10/02 Q1013",
		"too old":      "METAR LZA1 260600Z " + calmGroups,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reportsAt(t, now, own, calmTaf), neighbourReport(t,
				weather.StationCategoryReference, neighbourHead+"31030KT 9999 FEW040 10/02 Q1013", ""))

			assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckSurfaceWind), name)
		})
	}
}

func TestEvaluate_HazardsOfAnotherMetarCountBesideACompleteOwnOne(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		groups string
		check  string
		want   string
	}{
		"thunderstorm":        {"31006KT 9999 TSRA FEW040CB", rules.CheckThunderstorm, briefing.RatingRed},
		"recent storm":        {"31006KT 9999 FEW040 RETS", rules.CheckThunderstorm, briefing.RatingAmber},
		"freezing in a trend": {calmGroups + " TEMPO FZRA", rules.CheckFreezingPrecip, briefing.RatingRed},
		"hail":                {"31006KT 9999 GR FEW040", rules.CheckVisibility, briefing.RatingPurple},
		"recent squall":       {"31006KT 9999 FEW040 RESQ", rules.CheckCeiling, briefing.RatingPurple},
		"hail beside shear":   {"31006KT 9999 GR FEW040 WS R31", rules.CheckSurfaceWind, briefing.RatingPurple},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reportsAt(t, now, calmMetar, calmTaf),
				neighbourReport(t, weather.StationCategoryReference, neighbourHead+tc.groups, ""))

			assert.Equal(t, tc.want, ratingOf(t, res, tc.check), name)
			assert.NotEqual(t, briefing.RatingGreen, res.Overall.Rating, name)
		})
	}
}

func TestEvaluate_WhatAnotherMetarCannotTellSetsNoCapBesideACompleteOwnOne(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		metar string
		want  string
	}{
		"runway wind shear":   {neighbourHead + calmGroups + " WS R29", "WS R29"},
		"shear on all":        {neighbourHead + calmGroups + " WS ALL RWY", "WS ALL RWY"},
		"unrecognized group":  {neighbourHead + calmGroups + " ABCDEF", "unreadable groups"},
		"unreadable line":     {"METAR LZT2 ??\n" + neighbourHead + calmGroups, "unreadable groups"},
		"line from future":    {"METAR LZT2 261100Z " + calmGroups + "\n" + neighbourHead + calmGroups, "unreadable"},
		"no present weather":  {neighbourHead + "31006KT 9999 // FEW040 10/02 Q1013", "present weather not reported"},
		"unreadable alone":    {"METAR LZT2 ??", "unreadable groups"},
		"unknown and no wind": {neighbourHead + "9999 FEW040 10/02 ABCDEF", "unreadable groups"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			neighbour := neighbourReport(t, weather.StationCategoryReference, tc.metar, "")
			res := evaluateDeparting(t, reportsAt(t, now, calmMetar, calmTaf), neighbour)

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			notes := notesOf(res, briefing.NoteIDOtherStationReport)
			require.Len(t, notes, 1, name)
			assert.Contains(t, notes[0].Reason, tc.want, name)
			assert.Contains(t, notCheckedText(res), "LZT2", name)

			// without a complete own report the same answer bars green
			alone := evaluateDeparting(t,
				reportsAt(t, now, ownHead+"31006KT FEW040 10/02 Q1013", calmTaf), neighbour)
			assert.NotEqual(t, briefing.RatingGreen, ratingOf(t, alone, rules.CheckVisibility), name)
		})
	}
}

func TestEvaluate_TheCapsOfAnotherMetarApplyPerCheck(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	res := evaluateDeparting(t,
		reportsAt(t, now, ownHead+"31006KT FEW040 10/02 Q1013", calmTaf),
		neighbourReport(t, weather.StationCategoryReference, neighbourHead+calmGroups+" ABCDEF", ""))

	assert.Equal(t, briefing.RatingPurple, ratingOf(t, res, rules.CheckVisibility))
	assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckSurfaceWind))
}

func TestEvaluate_TheForecastStationMetarWorsensFrom2To3Hours(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	etd := atClock(11, 45)
	const fog = "31006KT 0300 FG OVC002 02/02 Q1013"
	evaluate := func(t *testing.T, reports ...briefing.StationReportInput) briefing.EvalResult {
		t.Helper()
		res, err := evaluateChecked(t, quickCheckAt(t, now, etd, reports...))
		require.NoError(t, err)
		return res
	}
	forecast := map[string]func(t *testing.T, metar string) briefing.StationReportInput{
		"reference": func(t *testing.T, metar string) briefing.StationReportInput {
			t.Helper()
			return neighbourReport(t, weather.StationCategoryReference, neighbourHead+metar, neighbourTaf)
		},
		"pinned taf": func(t *testing.T, metar string) briefing.StationReportInput {
			t.Helper()
			return pinnedReport(t, now, "LZT2", "taf", neighbourHead+metar, neighbourTaf)
		},
	}
	for name, station := range forecast {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluate(t, ownMetarOnly(t), station(t, fog))
			assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckVisibility), name)
			assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckCeiling), name)
			// no TAF has a dewpoint, so the own METAR keeps that check
			assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckDewpointSpread), name)
			notes := notesOf(res, briefing.NoteIDOtherStationReport)
			require.Len(t, notes, 1, name)
			assert.Contains(t, notes[0].Reason, "spread 0.0 C", name)
			assert.NotContains(t, strings.ToLower(notes[0].Reason), "fog", name)

			clearSky := evaluate(t, ownMetarOnly(t), station(t, calmGroups))
			assertNoInputOf(t, clearSky, "LZT2", name)
		})
	}

	t.Run("not the forecast station", func(t *testing.T) {
		t.Parallel()

		other := pinnedReport(t, now, "LZT1", "reference", tafHead+fog, "")
		res := evaluate(t, ownMetarOnly(t), forecast["reference"](t, calmGroups), other)

		assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckVisibility))
		assertNoInputOf(t, res, "LZT1", "not the forecast station")
	})

	t.Run("no covering TAF", func(t *testing.T) {
		t.Parallel()

		short := neighbourReport(t, weather.StationCategoryReference, neighbourHead+fog,
			"TAF LZT2 260800Z 2609/2612 31006KT 9999 FEW040")
		res := evaluate(t, ownMetarOnly(t), short)

		assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckVisibility))
	})
}
