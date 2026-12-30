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

const (
	ownTafHead = "TAF LZA1 260800Z 2609/2712 "
	otherTaf   = "TAF LZT2 260800Z 2609/2712 "
	badTaf     = otherTaf + "31030G45KT 0300 FG OVC002"
)

// tafChecks are the checks which a TAF can rate.
func tafChecks() []string {
	return []string{
		rules.CheckCeiling, rules.CheckVisibility, rules.CheckThunderstorm, rules.CheckFreezingPrecip,
		rules.CheckCrosswind, rules.CheckTailwind, rules.CheckSurfaceWind, rules.CheckGustSpread,
	}
}

func TestEvaluate_ACompleteOwnTafKeepsOtherTafsFromRating(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, neighbour := range map[string]briefing.StationReportInput{
		"reference":     neighbourReport(t, weather.StationCategoryReference, "", badTaf),
		"distant pin":   neighbourReport(t, weather.StationCategoryDistantPin, "", badTaf),
		"distant proxy": neighbourReport(t, weather.StationCategoryDistantProxy, "", badTaf),
		"pinned taf":    pinnedReport(t, now, "LZT2", "taf", "", badTaf),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			own := reportsAt(t, now, calmMetar, calmTaf)
			alone := evaluateDeparting(t, own)
			res := evaluateDeparting(t, own, neighbour)

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			for _, check := range tafChecks() {
				got, want := findCheck(t, res.Findings, "LZA1", check), findCheck(t, alone.Findings, "LZA1", check)
				assert.Equal(t, want.StaleAt, got.StaleAt, "%s %s", name, check)
				assert.Len(t, got.InputIDs, len(want.InputIDs), "%s %s", name, check)
			}
			assert.Equal(t,
				findCheck(t, alone.Findings, "LZA1", rules.CheckCrosswind).Values["runway_ends"],
				findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Values["runway_ends"], name)
			notes := notesOf(res, briefing.NoteIDOtherStationForecast)
			// a distant proxy is noted for dangerous weather only
			if name == "distant proxy" {
				assert.Empty(t, notes, name)
				return
			}
			require.Len(t, notes, 1, name)
			assert.Contains(t, notes[0].Reason, "Forecast of LZT2 (8 NM), issued 0800Z: ", name)
			for _, want := range []string{"fog", "ceiling 200 ft", "over the red limit"} {
				assert.Contains(t, strings.ToLower(notes[0].Reason), strings.ToLower(want), name)
			}
		})
	}
}

func TestEvaluate_AnIncompleteOwnTafLeavesOtherTafsRating(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		taf   string
		check string
	}{
		"unreadable line":       {"TAF AMD LZA1 ??\n" + calmTaf, rules.CheckSurfaceWind},
		"line from the future":  {"TAF LZA1 261100Z 2611/2712 31006KT 9999 FEW040\n" + calmTaf, rules.CheckSurfaceWind},
		"line without an issue": {"TAF LZA1 2609/2712 31006KT 9999 FEW040\n" + calmTaf, rules.CheckSurfaceWind},
		"same issue time":       {calmTaf + "\n" + ownTafHead + "31006KT 8000 FEW040", rules.CheckSurfaceWind},
		"unrecognized group":    {calmTaf + " ABCDEF", rules.CheckSurfaceWind},
		"corrupt group":         {calmTaf + " TEMPO 26XX 4000", rules.CheckSurfaceWind},
		"out of validity":       {calmTaf + " FM281200 31006KT 9999 FEW040", rules.CheckSurfaceWind},
		"ends before the end":   {"TAF LZA1 260800Z 2609/2610 31006KT 9999 FEW040", rules.CheckSurfaceWind},
		"no visibility":         {ownTafHead + "31006KT FEW040", rules.CheckVisibility},
		"no sky":                {ownTafHead + "31006KT 9999", rules.CheckCeiling},
		"unreadable base":       {ownTafHead + "31006KT 9999 BKN///", rules.CheckCeiling},
		"no wind":               {ownTafHead + "9999 FEW040", rules.CheckSurfaceWind},
		"wind without direction": {
			ownTafHead + "///15KT 9999 FEW040", rules.CheckSurfaceWind,
		},
		"becoming unreadable":  {calmTaf + " BECMG 2610/2611 BKN///", rules.CheckCeiling},
		"tempo fog":            {calmTaf + " TEMPO 2610/2611 FG", rules.CheckVisibility},
		"tempo wind":           {calmTaf + " TEMPO 2610/2611 ///15KT", rules.CheckSurfaceWind},
		"prob unreadable base": {calmTaf + " PROB30 2610/2611 BKN///", rules.CheckCeiling},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reportsAt(t, now, calmMetar, tc.taf),
				neighbourReport(t, weather.StationCategoryReference, "", badTaf))

			assert.Equal(t, briefing.RatingRed, ratingOf(t, res, tc.check), name)
		})
	}
}

func TestEvaluate_AnIncompleteOwnTafCountsPerCheck(t *testing.T) {
	t.Parallel()

	res := evaluateDeparting(t, reportsAt(t, atClock(9, 15), calmMetar, ownTafHead+"31006KT 9999 BKN///"),
		neighbourReport(t, weather.StationCategoryReference, "", badTaf))

	assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckCeiling))
	assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckVisibility))
	assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckSurfaceWind))
}

func TestEvaluate_OwnTafsCoverTheWindowTogether(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	first := reportsAt(t, now, calmMetar, "TAF LZA1 260800Z 2609/2610 31006KT 9999 FEW040")
	second := tafReport(now, "TAF LZA1 260900Z 2610/2712 31006KT 9999 FEW040")
	second.Selected.Station.Reports = []string{"taf"}

	res := evaluateDeparting(t, first, second,
		neighbourReport(t, weather.StationCategoryReference, "", badTaf))

	for _, check := range tafChecks() {
		assert.NotEqual(t, briefing.RatingRed, ratingOf(t, res, check), check)
	}
}

func TestEvaluate_HazardsOfAnotherTafCountBesideACompleteOwnOne(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		groups string
		check  string
		want   string
	}{
		"thunderstorm":    {"31006KT 9999 FEW040 TEMPO 2610/2611 TSRA", rules.CheckThunderstorm, briefing.RatingRed},
		"cumulonimbus":    {"31006KT 9999 FEW040CB", rules.CheckThunderstorm, briefing.RatingRed},
		"freezing rain":   {"31006KT 9999 FZRA FEW040", rules.CheckFreezingPrecip, briefing.RatingRed},
		"hail":            {"31006KT 9999 GR FEW040", rules.CheckVisibility, briefing.RatingPurple},
		"low level shear": {"31006KT 9999 FEW040 WS020/24045KT", rules.CheckCeiling, briefing.RatingPurple},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reportsAt(t, now, calmMetar, calmTaf),
				neighbourReport(t, weather.StationCategoryReference, "", otherTaf+tc.groups))

			assert.Equal(t, tc.want, ratingOf(t, res, tc.check), name)
			assert.NotEqual(t, briefing.RatingGreen, res.Overall.Rating, name)
		})
	}
}

func TestEvaluate_WhatAnotherTafCannotTellSetsNoCapBesideACompleteOwnOne(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	calm := otherTaf + "31006KT 9999 FEW040"
	for name, taf := range map[string]string{
		"unrecognized group": calm + " ABCDEF",
		"unreadable line":    "TAF LZT2 ??\n" + calm,
		"same issue time":    calm + "\n" + otherTaf + "31006KT 8000 FEW040",
		"out of validity":    calm + " FM281200 31006KT 9999 FEW040",
		"unreadable alone":   "TAF LZT2 ??",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reportsAt(t, now, calmMetar, calmTaf),
				neighbourReport(t, weather.StationCategoryReference, "", taf))

			for _, check := range tafChecks() {
				assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, check), "%s %s", name, check)
			}
			notes := notesOf(res, briefing.NoteIDOtherStationForecast)
			require.Len(t, notes, 1, name)
			assert.Contains(t, notes[0].Reason, "unreadable groups", name)
			assert.Contains(t, notCheckedText(res), "LZT2", name)
		})
	}
}

func TestEvaluate_TheForecastStationsFrom2To3HoursFollowTheOwnTaf(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	etd := atClock(11, 45)
	const fog = "31006KT 0300 FG OVC002 02/02 Q1013"
	covering := neighbourReport(t, weather.StationCategoryReference, neighbourHead+calmGroups, neighbourTaf)
	foggy := pinnedReport(t, now, "LZT1", "reference", tafHead+fog, "TAF LZT1 260800Z 2609/2712 31006KT 9999 FEW040")
	short := pinnedReport(t, now, "LZT1", "reference", tafHead+fog, "TAF LZT1 260800Z 2609/2612 31006KT 9999 FEW040")
	for name, tc := range map[string]struct {
		own     string
		station briefing.StationReportInput
		want    string
	}{
		"complete own TAF":         {calmTaf, foggy, briefing.RatingGreen},
		"every covering station":   {ownTafHead + "31006KT FEW040", foggy, briefing.RatingRed},
		"not one which ends early": {ownTafHead + "31006KT FEW040", short, briefing.RatingPurple},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res, err := evaluateChecked(t, quickCheckAt(t, now, etd,
				reportsAt(t, now, calmMetar, tc.own), covering, tc.station))
			require.NoError(t, err)

			if tc.want == briefing.RatingPurple {
				assert.NotEqual(t, briefing.RatingRed, ratingOf(t, res, rules.CheckVisibility), name)
				return
			}
			assert.Equal(t, tc.want, ratingOf(t, res, rules.CheckVisibility), name)
		})
	}
}

func TestEvaluate_AnotherReportShortlyAfterTheWindowIsNoted(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	const after = "31030KT 0300 FG"
	for name, tc := range map[string]struct {
		neighbour briefing.StationReportInput
		noteID    string
	}{
		"METAR trend": {neighbourReport(t, weather.StationCategoryReference,
			"METAR LZT2 260910Z "+calmGroups+" TEMPO FM1105 "+after, ""), briefing.NoteIDOtherStationReport},
		"TAF": {neighbourReport(t, weather.StationCategoryReference, "",
			otherTaf+"31006KT 9999 FEW040 TEMPO 2611/2612 "+after), briefing.NoteIDOtherStationForecast},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reportsAt(t, now, calmMetar, calmTaf), tc.neighbour)

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			notes := notesOf(res, tc.noteID)
			require.Len(t, notes, 1, name)
			assert.Contains(t, notes[0].Reason, ": after the window: fog, ", name)
			assert.Contains(t, notes[0].Reason, "over the red limit", name)
		})
	}
}

func TestEvaluate_AnotherTafRatesAfterTheWindowWhereTheOwnOneDoesNotReach(t *testing.T) {
	t.Parallel()

	// the window ends 1100Z, the own TAF then too
	res := evaluateDeparting(t,
		reportsAt(t, atClock(9, 15), calmMetar, "TAF LZA1 260800Z 2609/2611 31006KT 9999 FEW040"),
		neighbourReport(t, weather.StationCategoryReference, "",
			otherTaf+"31006KT 9999 FEW040 TEMPO 2611/2612 31030KT"))

	assert.Equal(t, briefing.RatingAmber, ratingOf(t, res, rules.CheckSurfaceWind))
}

func TestEvaluate_TheFogOfAnotherTafHidesNoOwnFogAfterTheWindow(t *testing.T) {
	t.Parallel()

	res := evaluateDeparting(t,
		reportsAt(t, atClock(9, 15), calmMetar, calmTaf+" TEMPO 2611/2612 FG"),
		neighbourReport(t, weather.StationCategoryReference, "",
			otherTaf+"31006KT 9999 FEW040 TEMPO 2610/2611 0300 FG"))

	notes := notesOf(res, briefing.NoteIDAfterWindowHazard)
	require.Len(t, notes, 1)
	assert.Contains(t, strings.ToLower(notes[0].Reason), "fog")
}
