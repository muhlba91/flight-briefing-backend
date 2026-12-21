package weather_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func TestEvaluateMetarWithTrendsAt_TempoAndBecmgAndTimeQualifiers(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)

	t.Run("TEMPO 27040KT TSRA rates RED in core, AMBER outside core, GREEN after 2h", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar(
			"METAR LZA1 260900Z 26008KT CAVOK 10/05 Q1015 TEMPO 27040KT TSRA",
			anchor,
		)
		require.NoError(t, err)
		assert.Empty(t, m.UnrecognizedTokens)
		require.Len(t, m.Trends, 1)
		assert.Equal(t, weather.GroupKindTEMPO, m.Trends[0].Kind)
		assert.Equal(t, time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC), m.Trends[0].ValidFromUTC)
		assert.Equal(t, time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC), m.Trends[0].ValidToUTC)

		inCoreRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          m,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 30, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 45, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 10, 15, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, inCoreRes.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingRed, inCoreRes.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingGreen, inCoreRes.Ceiling.Rating)
		assert.Equal(t, weather.RatingGreen, inCoreRes.Visibility.Rating)
		require.Len(t, inCoreRes.OverlappingTrends, 1)
		require.Len(t, inCoreRes.TrendWinds, 1)
		assert.Equal(t, weather.GroupKindTEMPO, inCoreRes.TrendWinds[0].TrendKind)
		assert.True(t, inCoreRes.TrendWinds[0].InCore)
		require.NotNil(t, inCoreRes.TrendWinds[0].Wind.SpeedKt)
		assert.InDelta(t, 40.0, *inCoreRes.TrendWinds[0].Wind.SpeedKt, 1e-9)

		outerRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          m,
			WindowStartUTC: time.Date(2026, 12, 26, 10, 45, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 11, 15, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 11, 45, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingAmber, outerRes.SurfaceWind.Rating)
		assert.Equal(t, "TEMPO outside core window", outerRes.SurfaceWind.Callout)
		assert.Equal(t, weather.RatingAmber, outerRes.Thunderstorm.Rating)
		require.Len(t, outerRes.TrendWinds, 1)
		assert.False(t, outerRes.TrendWinds[0].InCore)

		afterRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          m,
			WindowStartUTC: time.Date(2026, 12, 26, 11, 15, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 11, 15, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingGreen, afterRes.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingGreen, afterRes.Thunderstorm.Rating)
		assert.Empty(t, afterRes.OverlappingTrends)
		assert.Empty(t, afterRes.TrendWinds)
	})

	t.Run("BECMG without time indicator rates RED across full 2h validity", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar(
			"METAR LZA1 260900Z 26008KT CAVOK 10/05 Q1015 BECMG 27040KT 0500 +FZRA OVC003",
			anchor,
		)
		require.NoError(t, err)
		assert.Empty(t, m.UnrecognizedTokens)

		res, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          m,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.FreezingPrecip.Rating)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
		require.Len(t, res.TrendWinds, 1)
		assert.Equal(t, weather.GroupKindBECMG, res.TrendWinds[0].TrendKind)
		assert.False(t, res.TrendWinds[0].InTransition)
	})

	t.Run("FM, TL, FM+TL, and AT intervals on TEMPO and BECMG", func(t *testing.T) {
		t.Parallel()

		// TEMPO FM0930 TL1000 only applies in [09:30, 10:00]
		mTempoSpan, err := weather.ParseMetar(
			"METAR LZA1 260900Z 26008KT CAVOK 10/05 Q1015 TEMPO FM0930 TL1000 0500 FG VV001",
			anchor,
		)
		require.NoError(t, err)
		assert.Empty(t, mTempoSpan.UnrecognizedTokens)

		beforeRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          mTempoSpan,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 9, 25, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 9, 25, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingGreen, beforeRes.Visibility.Rating)
		assert.Equal(t, weather.RatingGreen, beforeRes.Ceiling.Rating)

		duringRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          mTempoSpan,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 35, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 9, 55, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 35, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 9, 55, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, duringRes.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, duringRes.Ceiling.Rating)

		afterTempoRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          mTempoSpan,
			WindowStartUTC: time.Date(2026, 12, 26, 10, 10, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 10, 45, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 10, 10, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 10, 45, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingGreen, afterTempoRes.Visibility.Rating)

		// BECMG FM0930 TL1000 transitions in [09:30, 10:00] and persists settled in [10:00, 11:00]
		mBecmgSpan, err := weather.ParseMetar(
			"METAR LZA1 260900Z 26008KT CAVOK 10/05 Q1015 BECMG FM0930 TL1000 0500 FG VV001",
			anchor,
		)
		require.NoError(t, err)
		assert.Empty(t, mBecmgSpan.UnrecognizedTokens)

		transOnlyRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          mBecmgSpan,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 30, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 9, 55, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 35, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 9, 50, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingAmber, transOnlyRes.Visibility.Rating)
		assert.Equal(t, "BECMG in transition", transOnlyRes.Visibility.Callout)

		settledRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          mBecmgSpan,
			WindowStartUTC: time.Date(2026, 12, 26, 10, 10, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 10, 45, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 10, 10, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 10, 45, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, settledRes.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, settledRes.Ceiling.Rating)

		// AT1000 applies from 10:00 to obs+2h (11:00)
		mAt, err := weather.ParseMetar(
			"METAR LZA1 260900Z 26008KT CAVOK 10/05 Q1015 BECMG AT1000 27040KT TSRA",
			anchor,
		)
		require.NoError(t, err)
		assert.Empty(t, mAt.UnrecognizedTokens)

		beforeAtRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          mAt,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 9, 45, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 9, 45, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingGreen, beforeAtRes.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingGreen, beforeAtRes.Thunderstorm.Rating)

		atRes, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          mAt,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 50, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 50, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, atRes.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingRed, atRes.Thunderstorm.Rating)
	})

	t.Run("midnight rollover resolves trend times relative to ObsTimeUTC without wall clock", func(t *testing.T) {
		t.Parallel()
		lateAnchor := time.Date(2026, 12, 26, 23, 25, 0, 0, time.UTC)
		m, err := weather.ParseMetar(
			"METAR LZA1 262320Z 26008KT CAVOK 05/02 Q1015 TEMPO FM0015 TL0100 0400 FG VV001",
			lateAnchor,
		)
		require.NoError(t, err)
		assert.Empty(t, m.UnrecognizedTokens)
		require.Len(t, m.Trends, 1)
		assert.Equal(t, time.Date(2026, 12, 27, 0, 15, 0, 0, time.UTC), m.Trends[0].ValidFromUTC)
		assert.Equal(t, time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC), m.Trends[0].ValidToUTC)

		res, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          m,
			WindowStartUTC: time.Date(2026, 12, 27, 0, 20, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 27, 0, 50, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 27, 0, 20, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 27, 0, 50, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
	})

	t.Run("NOSIG adds no hazards and is not unrecognized", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZA1 260900Z 26008KT CAVOK 10/05 Q1015 NOSIG", anchor)
		require.NoError(t, err)
		assert.Empty(t, m.UnrecognizedTokens)

		res, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          m,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Empty(t, res.OverlappingTrends)
		assert.Empty(t, res.TrendWinds)
		assert.Equal(t, weather.RatingGreen, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingGreen, res.Visibility.Rating)
		assert.Equal(t, weather.RatingGreen, res.SurfaceWind.Rating)
	})

	t.Run("improving BECMG trend NEVER improves hazardous base METAR", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar(
			"METAR LZA1 260900Z 27040KT 0400 +TSRA VV001 05/05 Q1005 BECMG TL0930 26005KT CAVOK",
			anchor,
		)
		require.NoError(t, err)
		assert.Empty(t, m.UnrecognizedTokens)

		res, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          m,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 45, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 45, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
	})

	t.Run("unreadable and malformed trends flag UnrecognizedTokens and never drop hazards", func(t *testing.T) {
		t.Parallel()

		// empty TEMPO trend
		mEmpty, err := weather.ParseMetar("METAR LZA1 260900Z 26008KT CAVOK 10/05 Q1015 TEMPO", anchor)
		require.NoError(t, err)
		assert.Contains(t, mEmpty.UnrecognizedTokens, "malformed_trend:TEMPO")

		// unknown token inside TEMPO still preserves hazards
		mUnknown, err := weather.ParseMetar(
			"METAR LZA1 260900Z 26008KT CAVOK 10/05 Q1015 TEMPO XYZZY 27040KT TSRA",
			anchor,
		)
		require.NoError(t, err)
		assert.Contains(t, mUnknown.UnrecognizedTokens, "XYZZY")

		resUnknown, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          mUnknown,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, resUnknown.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingRed, resUnknown.Thunderstorm.Rating)

		// inverted trend times FM1030 TL0930 flag unknown_group and conservatively cover full 2h
		mInv, err := weather.ParseMetar(
			"METAR LZA1 260900Z 26008KT CAVOK 10/05 Q1015 TEMPO FM1030 TL0930 27040KT TSRA",
			anchor,
		)
		require.NoError(t, err)
		assert.NotEmpty(t, mInv.UnrecognizedTokens)

		resInv, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          mInv,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, resInv.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingRed, resInv.Thunderstorm.Rating)

		// partial-unknown wind in trend ///04KT flags partial_unknown and rates purple incomplete
		mPart, err := weather.ParseMetar(
			"METAR LZA1 260900Z 26006KT CAVOK 10/05 Q1015 TEMPO ///04KT",
			anchor,
		)
		require.NoError(t, err)
		assert.Contains(t, mPart.UnrecognizedTokens, "partial_unknown:///04KT")

		resPart, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
			Metar:          mPart,
			WindowStartUTC: time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			WindowEndUTC:   time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC),
			CoreStartUTC:   time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC),
			CoreEndUTC:     time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingPurple, resPart.SurfaceWind.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, resPart.SurfaceWind.SubType)
	})

	t.Run("OverlappingMetarTrendWinds returns all conflicting trend winds and handles TL2400", func(t *testing.T) {
		t.Parallel()
		lateAnchor := time.Date(2026, 12, 26, 22, 35, 0, 0, time.UTC)
		m, err := weather.ParseMetar(
			"METAR LZA1 262230Z 26008KT CAVOK 05/02 Q1015 TEMPO TL2400 31006G24KT 31022KT",
			lateAnchor,
		)
		require.NoError(t, err)
		assert.Contains(t, m.UnrecognizedTokens, "conflict:31022KT")
		require.Len(t, m.Trends, 1)
		assert.Equal(t, time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC), m.Trends[0].ValidToUTC)

		winds := weather.OverlappingMetarTrendWinds(
			m,
			time.Date(2026, 12, 26, 23, 0, 0, 0, time.UTC),
			time.Date(2026, 12, 26, 23, 45, 0, 0, time.UTC),
			time.Date(2026, 12, 26, 23, 0, 0, 0, time.UTC),
			time.Date(2026, 12, 26, 23, 45, 0, 0, time.UTC),
		)
		require.Len(t, winds, 1)
		readings := winds[0].Wind.AllReadings()
		require.Len(t, readings, 2)
		assert.InDelta(t, 6.0, *readings[0].SpeedKt, 1e-9)
		assert.InDelta(t, 24.0, *readings[0].GustKt, 1e-9)
		assert.InDelta(t, 22.0, *readings[1].SpeedKt, 1e-9)

		// after TL2400 no trend winds apply
		none := weather.OverlappingMetarTrendWinds(
			m,
			time.Date(2026, 12, 27, 0, 15, 0, 0, time.UTC),
			time.Date(2026, 12, 27, 0, 45, 0, 0, time.UTC),
			time.Date(2026, 12, 27, 0, 15, 0, 0, time.UTC),
			time.Date(2026, 12, 27, 0, 45, 0, 0, time.UTC),
		)
		assert.Empty(t, none)
	})
}
