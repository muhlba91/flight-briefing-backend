package weather_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

type metarInvariantCase struct {
	name               string
	header             string
	bodyTokens         []string
	trendPrefix        []string
	trendTokens        []string
	hasVarWind         bool
	hasPrevVis         bool
	hasClouds          bool
	hasNonClearCl      bool
	hasWeather         bool
	hasCAVOK           bool
	hasTemp            bool
	hasQNH             bool
	trendHasVarWind    bool
	trendHasPrevVis    bool
	trendHasNonClearCl bool
	trendHasWeather    bool
	trendHasCAVOK      bool
}

type tafInvariantCase struct {
	name          string
	header        string
	groupPrefix   []string
	groupTokens   []string
	suffixTokens  []string
	hasVarWind    bool
	hasPrevVis    bool
	hasNonClearCl bool
	hasWeather    bool
	hasCAVOK      bool
}

func invariantThresholds() weather.TafThresholds {
	return weather.TafThresholds{
		CeilingRedFt:          1500,
		VisibilityRedM:        5000,
		SurfaceWindRedKt:      25,
		GustSpreadRedKt:       15,
		CeilingGreenMinFt:     2500,
		VisibilityGreenMinM:   8000,
		SurfaceWindGreenMaxKt: 15,
		GustSpreadGreenMaxKt:  10,
	}
}

func metarInvariantCorpus() []metarInvariantCase {
	return []metarInvariantCase{
		{
			name:       "clean CAVOK",
			header:     "METAR LZA1 260900Z",
			bodyTokens: []string{"31006KT", "CAVOK", "10/05", "Q1018"},
			hasCAVOK:   true,
			hasTemp:    true,
			hasQNH:     true,
		},
		{
			name:          "clean 9999 FEW045",
			header:        "METAR LZA1 260900Z",
			bodyTokens:    []string{"31006KT", "9999", "FEW045", "10/05", "Q1018"},
			hasPrevVis:    true,
			hasClouds:     true,
			hasNonClearCl: true,
			hasTemp:       true,
			hasQNH:        true,
		},
		{
			name:          "low vis FG VV001 tight spread",
			header:        "METAR LZA1 260900Z",
			bodyTokens:    []string{"27008KT", "0300", "FG", "VV001", "02/02", "Q1015"},
			hasPrevVis:    true,
			hasClouds:     true,
			hasNonClearCl: true,
			hasWeather:    true,
			hasTemp:       true,
			hasQNH:        true,
		},
		{
			name:          "TSRA CB gusty variable wind",
			header:        "METAR LZA1 260900Z",
			bodyTokens:    []string{"13012G28KT", "300V320", "3000", "+TSRA", "BKN012CB", "08/06", "Q1008"},
			hasVarWind:    true,
			hasPrevVis:    true,
			hasClouds:     true,
			hasNonClearCl: true,
			hasWeather:    true,
			hasTemp:       true,
			hasQNH:        true,
		},
		{
			name:          "FZRA OVC005",
			header:        "METAR LZA1 260900Z",
			bodyTokens:    []string{"09010KT", "1200", "-FZRA", "OVC005", "M01/M01", "Q1011"},
			hasPrevVis:    true,
			hasClouds:     true,
			hasNonClearCl: true,
			hasWeather:    true,
			hasTemp:       true,
			hasQNH:        true,
		},
		{
			name:          "gust spread hazard 31006G24KT",
			header:        "METAR LZA1 260900Z",
			bodyTokens:    []string{"31006G24KT", "9999", "FEW045", "04/M02", "Q1022"},
			hasPrevVis:    true,
			hasClouds:     true,
			hasNonClearCl: true,
			hasTemp:       true,
			hasQNH:        true,
		},
		{
			name:               "METAR with TEMPO TSRA trend",
			header:             "METAR LZA1 260900Z",
			bodyTokens:         []string{"31006KT", "9999", "FEW045", "04/M02", "Q1022"},
			trendPrefix:        []string{"TEMPO", "FM0915", "TL1030"},
			trendTokens:        []string{"27035G45KT", "1200", "TSRA", "BKN008CB"},
			hasPrevVis:         true,
			hasClouds:          true,
			hasNonClearCl:      true,
			hasTemp:            true,
			hasQNH:             true,
			trendHasPrevVis:    true,
			trendHasNonClearCl: true,
			trendHasWeather:    true,
		},
		{
			name:               "METAR with BECMG low vis trend",
			header:             "METAR LZA1 260900Z",
			bodyTokens:         []string{"31006KT", "9999", "FEW045", "04/M02", "Q1022"},
			trendPrefix:        []string{"BECMG", "AT0930"},
			trendTokens:        []string{"27030KT", "0400", "FG", "VV002"},
			hasPrevVis:         true,
			hasClouds:          true,
			hasNonClearCl:      true,
			hasTemp:            true,
			hasQNH:             true,
			trendHasPrevVis:    true,
			trendHasNonClearCl: true,
			trendHasWeather:    true,
		},
		{
			name:               "METAR with TEMPO variable wind trend",
			header:             "METAR LZA1 260900Z",
			bodyTokens:         []string{"31006KT", "9999", "FEW045", "04/M02", "Q1022"},
			trendPrefix:        []string{"TEMPO"},
			trendTokens:        []string{"31014KT", "040V220", "4000", "BR", "BKN015"},
			hasPrevVis:         true,
			hasClouds:          true,
			hasNonClearCl:      true,
			hasTemp:            true,
			hasQNH:             true,
			trendHasVarWind:    true,
			trendHasPrevVis:    true,
			trendHasNonClearCl: true,
			trendHasWeather:    true,
		},
	}
}

func tafInvariantCorpus() []tafInvariantCase {
	return []tafInvariantCase{
		{
			name:        "BASE CAVOK",
			header:      "TAF LZA1 260800Z 2609/2618",
			groupTokens: []string{"31006KT", "CAVOK"},
			hasCAVOK:    true,
		},
		{
			name:          "BASE hazardous TSRA low ceiling",
			header:        "TAF LZA1 260800Z 2609/2618",
			groupTokens:   []string{"27030G46KT", "0400", "TSRA", "VV001"},
			hasPrevVis:    true,
			hasNonClearCl: true,
			hasWeather:    true,
		},
		{
			name:          "FM hazardous FZRA",
			header:        "TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
			groupPrefix:   []string{"FM260930"},
			groupTokens:   []string{"13012KT", "300V320", "1500", "-FZRA", "OVC006"},
			hasVarWind:    true,
			hasPrevVis:    true,
			hasNonClearCl: true,
			hasWeather:    true,
		},
		{
			name:        "BECMG deteriorating onto hazardous base",
			header:      "TAF LZA1 260800Z 2609/2618 31006KT 0400 FG BKN004",
			groupPrefix: []string{"BECMG", "2609/2610"},
			groupTokens: []string{"27030KT", "TSRA"},
			hasWeather:  true,
		},
		{
			name:          "TEMPO hazardous TSRA",
			header:        "TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
			groupPrefix:   []string{"TEMPO", "2609/2612"},
			groupTokens:   []string{"27035G52KT", "0800", "+TSRA", "BKN005CB"},
			hasPrevVis:    true,
			hasNonClearCl: true,
			hasWeather:    true,
		},
		{
			name:          "PROB30 TEMPO hazardous",
			header:        "TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
			groupPrefix:   []string{"PROB30", "TEMPO", "2609/2612"},
			groupTokens:   []string{"27030KT", "1200", "TSRA", "BKN008CB"},
			hasPrevVis:    true,
			hasNonClearCl: true,
			hasWeather:    true,
		},
		{
			name:          "PROB40 hazardous",
			header:        "TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
			groupPrefix:   []string{"PROB40", "2609/2612"},
			groupTokens:   []string{"1500", "-FZRA", "OVC005"},
			hasPrevVis:    true,
			hasNonClearCl: true,
			hasWeather:    true,
		},
	}
}

func buildMetarRaw(tc metarInvariantCase, body, trend []string) string {
	parts := []string{tc.header}
	parts = append(parts, body...)
	if len(tc.trendPrefix) > 0 {
		parts = append(parts, tc.trendPrefix...)
		parts = append(parts, trend...)
	}
	return strings.Join(parts, " ")
}

func buildTafRaw(tc tafInvariantCase, group []string) string {
	parts := []string{tc.header}
	parts = append(parts, tc.groupPrefix...)
	parts = append(parts, group...)
	parts = append(parts, tc.suffixTokens...)
	return strings.Join(parts, " ")
}

func assertMetarNotWeaker(
	t *testing.T,
	label string,
	base weather.MetarEvalResult,
	baseM *weather.Metar,
	mut weather.MetarEvalResult,
	mutM *weather.Metar,
) {
	t.Helper()
	assert.GreaterOrEqual(t, weather.RatingRank(mut.Ceiling.Rating), weather.RatingRank(base.Ceiling.Rating),
		"%s weakened ceiling (%s -> %s)", label, base.Ceiling.Rating, mut.Ceiling.Rating)
	assert.GreaterOrEqual(t, weather.RatingRank(mut.Visibility.Rating), weather.RatingRank(base.Visibility.Rating),
		"%s weakened visibility (%s -> %s)", label, base.Visibility.Rating, mut.Visibility.Rating)
	assert.GreaterOrEqual(t, weather.RatingRank(mut.Thunderstorm.Rating), weather.RatingRank(base.Thunderstorm.Rating),
		"%s weakened thunderstorm (%s -> %s)", label, base.Thunderstorm.Rating, mut.Thunderstorm.Rating)
	assert.GreaterOrEqual(
		t,
		weather.RatingRank(mut.FreezingPrecip.Rating),
		weather.RatingRank(base.FreezingPrecip.Rating),
		"%s weakened freezing_precip (%s -> %s)", label, base.FreezingPrecip.Rating, mut.FreezingPrecip.Rating,
	)
	assert.GreaterOrEqual(t, weather.RatingRank(mut.SurfaceWind.Rating), weather.RatingRank(base.SurfaceWind.Rating),
		"%s weakened surface_wind (%s -> %s)", label, base.SurfaceWind.Rating, mut.SurfaceWind.Rating)
	assert.GreaterOrEqual(t, weather.RatingRank(mut.GustSpread.Rating), weather.RatingRank(base.GustSpread.Rating),
		"%s weakened gust_spread (%s -> %s)", label, base.GustSpread.Rating, mut.GustSpread.Rating)
	if baseM.SpreadC != nil && mutM.SpreadC != nil {
		assert.LessOrEqual(t, *mutM.SpreadC, *baseM.SpreadC+1e-9, "%s widened temp/dewpoint spread", label)
	}
}

func assertTafNotWeaker(t *testing.T, label string, base, mut weather.TafEvalResult) {
	t.Helper()
	assert.GreaterOrEqual(t, weather.RatingRank(mut.Ceiling.Rating), weather.RatingRank(base.Ceiling.Rating),
		"%s weakened ceiling (%s -> %s)", label, base.Ceiling.Rating, mut.Ceiling.Rating)
	assert.GreaterOrEqual(t, weather.RatingRank(mut.Visibility.Rating), weather.RatingRank(base.Visibility.Rating),
		"%s weakened visibility (%s -> %s)", label, base.Visibility.Rating, mut.Visibility.Rating)
	assert.GreaterOrEqual(t, weather.RatingRank(mut.Thunderstorm.Rating), weather.RatingRank(base.Thunderstorm.Rating),
		"%s weakened thunderstorm (%s -> %s)", label, base.Thunderstorm.Rating, mut.Thunderstorm.Rating)
	assert.GreaterOrEqual(
		t,
		weather.RatingRank(mut.FreezingPrecip.Rating),
		weather.RatingRank(base.FreezingPrecip.Rating),
		"%s weakened freezing_precip (%s -> %s)", label, base.FreezingPrecip.Rating, mut.FreezingPrecip.Rating,
	)
	assert.GreaterOrEqual(t, weather.RatingRank(mut.SurfaceWind.Rating), weather.RatingRank(base.SurfaceWind.Rating),
		"%s weakened surface_wind (%s -> %s)", label, base.SurfaceWind.Rating, mut.SurfaceWind.Rating)
	assert.GreaterOrEqual(t, weather.RatingRank(mut.GustSpread.Rating), weather.RatingRank(base.GustSpread.Rating),
		"%s weakened gust_spread (%s -> %s)", label, base.GustSpread.Rating, mut.GustSpread.Rating)
}

type metarAdditionSpec struct {
	tok           string
	expectFlagged func(tc metarInvariantCase, before bool) bool
}

type tafAdditionSpec struct {
	tok           string
	expectFlagged func(tc tafInvariantCase, before bool) bool
}

func runMetarInvariantCase(
	t *testing.T,
	tc metarInvariantCase,
	additions []metarAdditionSpec,
	trendAdditions []metarAdditionSpec,
	anchor, winStart, winEnd time.Time,
	th weather.TafThresholds,
) {
	t.Helper()
	baseRaw := buildMetarRaw(tc, tc.bodyTokens, tc.trendTokens)
	baseM, err := weather.ParseMetar(baseRaw, anchor)
	require.NoError(t, err)
	baseRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
		Metar: baseM, WindowStartUTC: winStart, WindowEndUTC: winEnd,
		CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
	})
	require.NoError(t, err)

	for _, add := range additions {
		for _, before := range []bool{true, false} {
			mutBody := prependOrAppend(tc.bodyTokens, add.tok, before)
			mutRaw := buildMetarRaw(tc, mutBody, tc.trendTokens)
			mutM, mutErr := weather.ParseMetar(mutRaw, anchor)
			require.NoError(t, mutErr, mutRaw)
			mutRes, evalErr := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
				Metar: mutM, WindowStartUTC: winStart, WindowEndUTC: winEnd,
				CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
			})
			require.NoError(t, evalErr, mutRaw)
			assertMetarNotWeaker(t, mutRaw, baseRes, baseM, mutRes, mutM)
			if add.expectFlagged(tc, before) {
				assert.NotEmpty(t, mutM.UnrecognizedTokens, "expected conflict/order flag for %q", mutRaw)
			}
		}
	}

	revBody := slices.Clone(tc.bodyTokens)
	slices.Reverse(revBody)
	revRaw := buildMetarRaw(tc, revBody, tc.trendTokens)
	revM, err := weather.ParseMetar(revRaw, anchor)
	require.NoError(t, err, revRaw)
	revRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
		Metar: revM, WindowStartUTC: winStart, WindowEndUTC: winEnd,
		CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
	})
	require.NoError(t, err, revRaw)
	assertMetarNotWeaker(t, revRaw, baseRes, baseM, revRes, revM)
	if tc.hasVarWind {
		assert.NotEmpty(t, revM.UnrecognizedTokens, "expected out_of_order flag for %q", revRaw)
	}

	if len(tc.trendTokens) > 0 {
		runMetarTrendMutations(t, tc, trendAdditions, baseRes, baseM, anchor, winStart, winEnd, th)
	}
}

func runMetarTrendMutations(
	t *testing.T,
	tc metarInvariantCase,
	trendAdditions []metarAdditionSpec,
	baseRes weather.MetarEvalResult,
	baseM *weather.Metar,
	anchor, winStart, winEnd time.Time,
	th weather.TafThresholds,
) {
	t.Helper()
	for _, add := range trendAdditions {
		for _, before := range []bool{true, false} {
			mutTrend := prependOrAppend(tc.trendTokens, add.tok, before)
			mutRaw := buildMetarRaw(tc, tc.bodyTokens, mutTrend)
			mutM, mutErr := weather.ParseMetar(mutRaw, anchor)
			require.NoError(t, mutErr, mutRaw)
			mutRes, evalErr := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
				Metar: mutM, WindowStartUTC: winStart, WindowEndUTC: winEnd,
				CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
			})
			require.NoError(t, evalErr, mutRaw)
			assertMetarNotWeaker(t, mutRaw, baseRes, baseM, mutRes, mutM)
			if add.expectFlagged(tc, before) {
				assert.NotEmpty(t, mutM.UnrecognizedTokens, "expected trend conflict/order flag for %q", mutRaw)
			}
		}
	}

	revTrend := slices.Clone(tc.trendTokens)
	slices.Reverse(revTrend)
	revRaw := buildMetarRaw(tc, tc.bodyTokens, revTrend)
	revM, err := weather.ParseMetar(revRaw, anchor)
	require.NoError(t, err, revRaw)
	revRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
		Metar: revM, WindowStartUTC: winStart, WindowEndUTC: winEnd,
		CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
	})
	require.NoError(t, err, revRaw)
	assertMetarNotWeaker(t, revRaw, baseRes, baseM, revRes, revM)
	if tc.trendHasVarWind {
		assert.NotEmpty(t, revM.UnrecognizedTokens, "expected trend out_of_order flag for %q", revRaw)
	}
}

func runTafInvariantCase(
	t *testing.T,
	tc tafInvariantCase,
	additions []tafAdditionSpec,
	anchor, winStart, winEnd time.Time,
	th weather.TafThresholds,
) {
	t.Helper()
	baseRaw := buildTafRaw(tc, tc.groupTokens)
	baseT, err := weather.ParseTaf(baseRaw, anchor)
	require.NoError(t, err)
	baseRes, err := weather.EvaluateTafAt(weather.TafEvalInput{
		Taf: baseT, TargetTimeUTC: winStart.Add(15 * time.Minute),
		WindowStartUTC: winStart, WindowEndUTC: winEnd,
		CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
	})
	require.NoError(t, err)

	for _, add := range additions {
		for _, before := range []bool{true, false} {
			mutGroup := prependOrAppend(tc.groupTokens, add.tok, before)
			mutRaw := buildTafRaw(tc, mutGroup)
			mutT, mutErr := weather.ParseTaf(mutRaw, anchor)
			require.NoError(t, mutErr, mutRaw)
			mutRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
				Taf: mutT, TargetTimeUTC: winStart.Add(15 * time.Minute),
				WindowStartUTC: winStart, WindowEndUTC: winEnd,
				CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
			})
			require.NoError(t, evalErr, mutRaw)
			assertTafNotWeaker(t, mutRaw, baseRes, mutRes)
			if add.expectFlagged(tc, before) {
				assert.NotEmpty(t, mutT.UnrecognizedTokens, "expected conflict/order flag for %q", mutRaw)
			}
		}
	}

	revGroup := slices.Clone(tc.groupTokens)
	slices.Reverse(revGroup)
	revRaw := buildTafRaw(tc, revGroup)
	revT, err := weather.ParseTaf(revRaw, anchor)
	require.NoError(t, err, revRaw)
	revRes, err := weather.EvaluateTafAt(weather.TafEvalInput{
		Taf: revT, TargetTimeUTC: winStart.Add(15 * time.Minute),
		WindowStartUTC: winStart, WindowEndUTC: winEnd,
		CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
	})
	require.NoError(t, err, revRaw)
	assertTafNotWeaker(t, revRaw, baseRes, revRes)
	if tc.hasVarWind {
		assert.NotEmpty(t, revT.UnrecognizedTokens, "expected out_of_order flag for %q", revRaw)
	}
}

func prependOrAppend(tokens []string, tok string, before bool) []string {
	if before {
		return append([]string{tok}, tokens...)
	}
	return append(slices.Clone(tokens), tok)
}

func TestParserInvariant_MonotonicUnderConflictsAndReordering(t *testing.T) {
	t.Parallel()

	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
	winStart := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
	winEnd := time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC)
	th := invariantThresholds()

	t.Run("METAR body and trend additions and reorderings never weaken ratings", func(t *testing.T) {
		t.Parallel()
		additions := []metarAdditionSpec{
			{tok: "CAVOK", expectFlagged: func(_ metarInvariantCase, _ bool) bool { return true }},
			{tok: "00000KT", expectFlagged: func(_ metarInvariantCase, _ bool) bool { return true }},
			{tok: "31006KT", expectFlagged: func(_ metarInvariantCase, _ bool) bool { return true }},
			{tok: "13012KT", expectFlagged: func(_ metarInvariantCase, _ bool) bool { return true }},
			{tok: "290V320", expectFlagged: func(tc metarInvariantCase, before bool) bool {
				return before || tc.hasVarWind
			}},
			{
				tok: "9999",
				expectFlagged: func(tc metarInvariantCase, _ bool) bool {
					return tc.hasPrevVis || tc.hasCAVOK
				},
			},
			{tok: "FEW045", expectFlagged: func(tc metarInvariantCase, _ bool) bool { return tc.hasCAVOK }},
			{
				tok: "NSC",
				expectFlagged: func(tc metarInvariantCase, _ bool) bool {
					return tc.hasCAVOK || tc.hasNonClearCl
				},
			},
			{
				tok: "NSW",
				expectFlagged: func(tc metarInvariantCase, _ bool) bool {
					return tc.hasCAVOK || tc.hasWeather
				},
			},
			{tok: "15/05", expectFlagged: func(tc metarInvariantCase, _ bool) bool { return tc.hasTemp }},
			{tok: "Q1013", expectFlagged: func(tc metarInvariantCase, _ bool) bool { return tc.hasQNH }},
		}

		trendAdditions := []metarAdditionSpec{
			{tok: "CAVOK", expectFlagged: func(tc metarInvariantCase, _ bool) bool {
				return tc.trendHasCAVOK || tc.trendHasPrevVis || tc.trendHasNonClearCl || tc.trendHasWeather
			}},
			{tok: "00000KT", expectFlagged: func(_ metarInvariantCase, _ bool) bool { return true }},
			{tok: "31006KT", expectFlagged: func(_ metarInvariantCase, _ bool) bool { return true }},
			{tok: "13012KT", expectFlagged: func(_ metarInvariantCase, _ bool) bool { return true }},
			{tok: "290V320", expectFlagged: func(tc metarInvariantCase, before bool) bool {
				return before || tc.trendHasVarWind
			}},
			{tok: "9999", expectFlagged: func(tc metarInvariantCase, _ bool) bool {
				return tc.trendHasPrevVis || tc.trendHasCAVOK
			}},
			{tok: "FEW045", expectFlagged: func(tc metarInvariantCase, _ bool) bool { return tc.trendHasCAVOK }},
			{tok: "NSC", expectFlagged: func(tc metarInvariantCase, _ bool) bool {
				return tc.trendHasCAVOK || tc.trendHasNonClearCl
			}},
			{tok: "NSW", expectFlagged: func(tc metarInvariantCase, _ bool) bool {
				return tc.trendHasCAVOK || tc.trendHasWeather
			}},
		}

		for _, tc := range metarInvariantCorpus() {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				runMetarInvariantCase(t, tc, additions, trendAdditions, anchor, winStart, winEnd, th)
			})
		}
	})

	t.Run("TAF group additions and reorderings never weaken ratings", func(t *testing.T) {
		t.Parallel()
		additions := []tafAdditionSpec{
			{tok: "CAVOK", expectFlagged: func(tc tafInvariantCase, _ bool) bool {
				return tc.hasCAVOK || tc.hasPrevVis || tc.hasNonClearCl || tc.hasWeather
			}},
			{tok: "00000KT", expectFlagged: func(tc tafInvariantCase, _ bool) bool {
				return slices.ContainsFunc(tc.groupTokens, func(s string) bool { return strings.HasSuffix(s, "KT") })
			}},
			{tok: "31006KT", expectFlagged: func(tc tafInvariantCase, _ bool) bool {
				return slices.ContainsFunc(tc.groupTokens, func(s string) bool { return strings.HasSuffix(s, "KT") })
			}},
			{tok: "13012KT", expectFlagged: func(tc tafInvariantCase, _ bool) bool {
				return slices.ContainsFunc(tc.groupTokens, func(s string) bool { return strings.HasSuffix(s, "KT") })
			}},
			{tok: "290V320", expectFlagged: func(tc tafInvariantCase, before bool) bool {
				return before || tc.hasVarWind
			}},
			{
				tok:           "9999",
				expectFlagged: func(tc tafInvariantCase, _ bool) bool { return tc.hasPrevVis || tc.hasCAVOK },
			},
			{tok: "FEW045", expectFlagged: func(tc tafInvariantCase, _ bool) bool { return tc.hasCAVOK }},
			{
				tok:           "NSC",
				expectFlagged: func(tc tafInvariantCase, _ bool) bool { return tc.hasCAVOK || tc.hasNonClearCl },
			},
			{tok: "NSW", expectFlagged: func(tc tafInvariantCase, _ bool) bool { return tc.hasCAVOK || tc.hasWeather }},
		}

		for _, tc := range tafInvariantCorpus() {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				runTafInvariantCase(t, tc, additions, anchor, winStart, winEnd, th)
			})
		}
	})

	t.Run("multiple variable arcs before wind and re-attach after conflicting winds", func(t *testing.T) {
		t.Parallel()
		runMultiVarWindInvariantCases(t, anchor)
	})
}

func runMultiVarWindInvariantCases(t *testing.T, anchor time.Time) {
	t.Helper()
	cases := []struct {
		name         string
		windTokens   string
		wantRanges   [][2]int
		wantReadings int
	}{
		{
			name:         "300V320 040V220 13012KT",
			windTokens:   "300V320 040V220 13012KT",
			wantRanges:   [][2]int{{300, 320}, {40, 220}},
			wantReadings: 1,
		},
		{
			name:         "040V220 300V320 13012KT",
			windTokens:   "040V220 300V320 13012KT",
			wantRanges:   [][2]int{{40, 220}, {300, 320}},
			wantReadings: 1,
		},
		{
			name:         "31006KT 31022KT 040V220",
			windTokens:   "31006KT 31022KT 040V220",
			wantRanges:   [][2]int{{40, 220}},
			wantReadings: 2,
		},
		{
			name:         "31006KT 31022KT 040V220 290V320",
			windTokens:   "31006KT 31022KT 040V220 290V320",
			wantRanges:   [][2]int{{40, 220}, {290, 320}},
			wantReadings: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertMultiVarWindInvariantCase(t, anchor, tc.windTokens, tc.wantRanges, tc.wantReadings)
		})
	}
}

func assertMultiVarWindInvariantCase(
	t *testing.T,
	anchor time.Time,
	windTokens string,
	wantRanges [][2]int,
	wantReadings int,
) {
	t.Helper()
	m, err := weather.ParseMetar("METAR LZA1 260900Z "+windTokens+" 9999 FEW045 04/M02 Q1022", anchor)
	require.NoError(t, err)
	assert.NotEmpty(t, m.UnrecognizedTokens)
	require.NotNil(t, m.Elements.Wind)
	assert.Equal(t, wantRanges, m.Elements.Wind.AllVarRanges())
	readings := m.Elements.AllWinds()
	require.Len(t, readings, wantReadings)
	for i, rd := range readings {
		assert.Equal(t, wantRanges, rd.AllVarRanges(), "METAR reading %d", i)
	}

	mTr, err := weather.ParseMetar(
		"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022 TEMPO "+windTokens,
		anchor,
	)
	require.NoError(t, err)
	assert.NotEmpty(t, mTr.UnrecognizedTokens)
	require.Len(t, mTr.Trends, 1)
	require.NotNil(t, mTr.Trends[0].Elements.Wind)
	assert.Equal(t, wantRanges, mTr.Trends[0].Elements.Wind.AllVarRanges())
	for i, rd := range mTr.Trends[0].Elements.AllWinds() {
		assert.Equal(t, wantRanges, rd.AllVarRanges(), "METAR trend reading %d", i)
	}

	taf, err := weather.ParseTaf("TAF LZA1 260800Z 2609/2618 "+windTokens+" 9999 FEW045", anchor)
	require.NoError(t, err)
	assert.NotEmpty(t, taf.UnrecognizedTokens)
	require.Len(t, taf.Groups, 1)
	require.NotNil(t, taf.Groups[0].Elements.Wind)
	assert.Equal(t, wantRanges, taf.Groups[0].Elements.Wind.AllVarRanges())
	for i, rd := range taf.Groups[0].Elements.AllWinds() {
		assert.Equal(t, wantRanges, rd.AllVarRanges(), "TAF reading %d", i)
	}
}

func FuzzParserInvariant_NoWeakening(f *testing.F) {
	f.Add(uint8(0), uint8(0), uint8(0), uint8(1))
	f.Add(uint8(2), uint8(3), uint8(1), uint8(2))
	f.Add(uint8(3), uint8(4), uint8(2), uint8(0))
	f.Add(uint8(4), uint8(1), uint8(3), uint8(3))
	f.Add(uint8(6), uint8(5), uint8(0), uint8(4))

	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
	winStart := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
	winEnd := time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC)
	th := invariantThresholds()
	metars := metarInvariantCorpus()
	tafs := tafInvariantCorpus()
	extraTokens := []string{
		"CAVOK", "00000KT", "31006KT", "13012KT", "290V320", "040V220",
		"9999", "FEW045", "NSC", "NSW", "15/05", "Q1013",
	}

	f.Fuzz(func(t *testing.T, reportIdx, tokIdx, posIdx, rotIdx uint8) {
		tok := extraTokens[int(tokIdx)%len(extraTokens)]
		groupTok := extraTokens[int(tokIdx)%(len(extraTokens)-2)]
		mc := metars[int(reportIdx)%len(metars)]
		fuzzCheckMetarInvariant(t, mc, tok, groupTok, int(posIdx), int(rotIdx), anchor, winStart, winEnd, th)

		// TAF fuzz mutation (exclude METAR-only temp/QNH tokens).
		tafTok := groupTok
		tc := tafs[int(reportIdx)%len(tafs)]
		baseTafRaw := buildTafRaw(tc, tc.groupTokens)
		baseT, err := weather.ParseTaf(baseTafRaw, anchor)
		if err != nil {
			t.Fatalf("baseline taf failed: %v", err)
		}
		baseTafRes, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf: baseT, TargetTimeUTC: winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart, WindowEndUTC: winEnd,
			CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
		})
		if err != nil {
			t.Fatalf("baseline taf eval failed: %v", err)
		}

		mutGroup := insertAtPos(rotateSlice(tc.groupTokens, int(rotIdx)), int(posIdx), tafTok)
		mutTafRaw := buildTafRaw(tc, mutGroup)
		mutT, err := weather.ParseTaf(mutTafRaw, anchor)
		if err != nil {
			t.Fatalf("mutated taf %q failed: %v", mutTafRaw, err)
		}
		mutTafRes, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf: mutT, TargetTimeUTC: winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart, WindowEndUTC: winEnd,
			CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
		})
		if err != nil {
			t.Fatalf("mutated taf eval %q failed: %v", mutTafRaw, err)
		}
		assertTafNotWeaker(t, mutTafRaw, baseTafRes, mutTafRes)
	})
}

func fuzzCheckMetarInvariant(
	t *testing.T,
	mc metarInvariantCase,
	tok string,
	groupTok string,
	posIdx int,
	rotIdx int,
	anchor time.Time,
	winStart time.Time,
	winEnd time.Time,
	th weather.TafThresholds,
) {
	t.Helper()
	baseRaw := buildMetarRaw(mc, mc.bodyTokens, mc.trendTokens)
	baseM, err := weather.ParseMetar(baseRaw, anchor)
	if err != nil {
		t.Fatalf("baseline metar failed: %v", err)
	}
	baseRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
		Metar: baseM, WindowStartUTC: winStart, WindowEndUTC: winEnd,
		CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
	})
	if err != nil {
		t.Fatalf("baseline metar eval failed: %v", err)
	}

	mutBody := insertAtPos(rotateSlice(mc.bodyTokens, rotIdx), posIdx, tok)
	mutRaw := buildMetarRaw(mc, mutBody, mc.trendTokens)
	mutM, mutErr := weather.ParseMetar(mutRaw, anchor)
	if mutErr != nil {
		t.Fatalf("mutated metar %q failed: %v", mutRaw, mutErr)
	}
	mutRes, mutEvalErr := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
		Metar: mutM, WindowStartUTC: winStart, WindowEndUTC: winEnd,
		CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
	})
	if mutEvalErr != nil {
		t.Fatalf("mutated metar eval %q failed: %v", mutRaw, mutEvalErr)
	}
	assertMetarNotWeaker(t, mutRaw, baseRes, baseM, mutRes, mutM)

	if len(mc.trendTokens) == 0 {
		return
	}
	mutTrend := insertAtPos(rotateSlice(mc.trendTokens, rotIdx), posIdx, groupTok)
	mutTrendRaw := buildMetarRaw(mc, mc.bodyTokens, mutTrend)
	mutTM, trendErr := weather.ParseMetar(mutTrendRaw, anchor)
	if trendErr != nil {
		t.Fatalf("mutated trend metar %q failed: %v", mutTrendRaw, trendErr)
	}
	mutTRes, trendEvalErr := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
		Metar: mutTM, WindowStartUTC: winStart, WindowEndUTC: winEnd,
		CoreStartUTC: winStart, CoreEndUTC: winEnd, IsOwnStation: true, Thresholds: th,
	})
	if trendEvalErr != nil {
		t.Fatalf("mutated trend metar eval %q failed: %v", mutTrendRaw, trendEvalErr)
	}
	assertMetarNotWeaker(t, mutTrendRaw, baseRes, baseM, mutTRes, mutTM)
}

func rotateSlice(in []string, shift int) []string {
	if len(in) == 0 {
		return nil
	}
	k := shift % len(in)
	out := make([]string, 0, len(in))
	out = append(out, in[k:]...)
	out = append(out, in[:k]...)
	return out
}

func insertAtPos(in []string, pos int, tok string) []string {
	idx := pos % (len(in) + 1)
	out := make([]string, 0, len(in)+1)
	out = append(out, in[:idx]...)
	out = append(out, tok)
	out = append(out, in[idx:]...)
	return out
}
