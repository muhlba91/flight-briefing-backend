package weather_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func loadTestRules(t *testing.T) *rules.Rules {
	t.Helper()
	loaded, err := rules.Load()
	require.NoError(t, err)
	return loaded
}

func thresholdsFromRules(r *rules.Rules) weather.TafThresholds {
	return weather.TafThresholds{
		CeilingRedFt:          r.CeilingLegalRedFt(),
		VisibilityRedM:        r.VisibilityLegalRedM(),
		SurfaceWindRedKt:      r.SurfaceWindSafetyRedKt(),
		GustSpreadRedKt:       r.GustSpreadSafetyRedKt(),
		CeilingGreenMinFt:     r.PersonalDefaults.CeilingGreenMinFt,
		VisibilityGreenMinM:   r.PersonalDefaults.VisibilityGreenMinM,
		SurfaceWindGreenMaxKt: r.PersonalDefaults.SurfaceWindGreenMaxKt,
		GustSpreadGreenMaxKt:  r.PersonalDefaults.GustSpreadGreenMaxKt,
	}
}

func TestEvaluateTafAt_ContinuationAndOverlappingTempo(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))

	// exact meteorological groups with synthetic ICAO LZA9
	raw := "TAF LZA9 161415Z 1615/1721 13007KT 6000 FEW003 BKN005 TX03/1615Z TNM00/1700Z\n" +
		"  TEMPO 1615/1618 23005KT 4000 BR OVC003\n" +
		"  BECMG 1618/1620 1200 BCFG BKN002\n" +
		"  TEMPO 1622/1709 0400 FG VV001\n" +
		"  TEMPO 1700/1712 -DZ\n" +
		"  BECMG 1709/1711 2000 BR BKN005\n" +
		"  PROB30\n" +
		"    TEMPO 1718/1721 1200 -DZ BCFG BKN002="
	anchor := time.Date(2026, 12, 16, 15, 40, 0, 0, time.UTC)
	taf, err := weather.ParseTaf(raw, anchor)
	require.NoError(t, err)
	assert.Empty(t, taf.UnrecognizedTokens)
	assert.False(t, taf.HasOutOfValidityGroup)
	require.Len(t, taf.Temperatures, 2)
	assert.Equal(t, 3, taf.Temperatures[0].TempC)
	assert.Equal(t, 0, taf.Temperatures[1].TempC)
	require.Len(t, taf.Groups, 7)

	// verify wrapped PROB30 + TEMPO parsed as single PROB30 TEMPO group
	lastGroup := taf.Groups[len(taf.Groups)-1]
	assert.Equal(t, weather.GroupKindPROB30TEMPO, lastGroup.Kind)

	eta := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	res, err := weather.EvaluateTafAt(weather.TafEvalInput{
		Taf:            taf,
		TargetTimeUTC:  eta,
		WindowStartUTC: eta.Add(-60 * time.Minute),
		WindowEndUTC:   eta.Add(60 * time.Minute),
		CoreStartUTC:   eta.Add(-30 * time.Minute),
		CoreEndUTC:     eta.Add(30 * time.Minute),
		IsOwnStation:   true,
		Thresholds:     th,
	})
	require.NoError(t, err)
	assert.False(t, res.OutsideValidity)

	// verify prevailing BECMG 1618/1620 inherited 13007KT with 1200 BCFG BKN002
	require.NotEmpty(t, res.PrevailingSegments)
	assert.Equal(t, weather.GroupKindBECMG, res.PrevailingSegments[0].Kind)
	require.NotNil(t, res.PrevailingSegments[0].Elements.Wind)
	require.NotNil(t, res.PrevailingSegments[0].Elements.Wind.SpeedKt)
	assert.InDelta(t, 7.0, *res.PrevailingSegments[0].Elements.Wind.SpeedKt, 1e-9)
	require.NotNil(t, res.PrevailingSegments[0].Elements.VisibilityM)
	assert.Equal(t, 1200, *res.PrevailingSegments[0].Elements.VisibilityM)
	require.NotNil(t, res.PrevailingSegments[0].Elements.CeilingFtAGL)
	assert.Equal(t, 200, *res.PrevailingSegments[0].Elements.CeilingFtAGL)

	// verify overlapping TEMPO 1622/1709 (0400 FG VV001) and TEMPO 1700/1712 (-DZ)
	require.Len(t, res.OverlappingChangeGroups, 2)
	assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
	assert.Equal(t, weather.BasisLegal, res.Visibility.Basis)
	require.NotNil(t, res.Visibility.VisibilityM)
	assert.Equal(t, 400, *res.Visibility.VisibilityM)
	assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
	require.NotNil(t, res.Ceiling.AdjustedCeilingFt)
	assert.Equal(t, 100, *res.Ceiling.AdjustedCeilingFt)
}

func TestEvaluateTafAt_TempoInsideVsOutsideCore(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, 12, 16, 11, 30, 0, 0, time.UTC)
	taf, err := weather.ParseTaf("TAF LZA9 161115Z 1612/1712 13007KT CAVOK TEMPO 1618/1622 0400 FG VV001", anchor)
	require.NoError(t, err)

	t.Run("outside core downgrades RED to AMBER with callout", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 16, 17, 15, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-60 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-30 * time.Minute),
			CoreEndUTC:     eta.Add(30 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingAmber, res.Visibility.Rating)
		assert.Equal(t, "TEMPO outside core window", res.Visibility.Callout)
		assert.Equal(t, weather.RatingAmber, res.Ceiling.Rating)
		assert.Equal(t, "TEMPO outside core window", res.Ceiling.Callout)
	})

	t.Run("inside core retains RED legal", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 16, 18, 15, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-60 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-30 * time.Minute),
			CoreEndUTC:     eta.Add(30 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.BasisLegal, res.Visibility.Basis)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
	})
}

func TestEvaluateTafAt_ImprovingVsDeterioratingBecmg(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)
	raw := "TAF LZA9 160500Z 1606/1712 13006KT 0400 FG VV001 " +
		"BECMG 1608/1610 9999 FEW030 " +
		"BECMG 1614/1616 1200 BCFG BKN003"
	taf, err := weather.ParseTaf(raw, anchor)
	require.NoError(t, err)

	t.Run("subcase A improving BECMG inside transition keeps worse before RED", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-60 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-30 * time.Minute),
			CoreEndUTC:     eta.Add(30 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
	})

	t.Run("subcase B after improving BECMG settles yields GREEN", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 16, 11, 30, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-60 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-30 * time.Minute),
			CoreEndUTC:     eta.Add(30 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingGreen, res.Visibility.Rating)
		assert.Equal(t, weather.RatingGreen, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingGreen, res.SurfaceWind.Rating)
	})

	t.Run("subcase C deteriorating BECMG inside transition yields AMBER callout", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 16, 14, 30, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-60 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-30 * time.Minute),
			CoreEndUTC:     eta.Add(30 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingAmber, res.Visibility.Rating)
		assert.Equal(t, "BECMG in transition", res.Visibility.Callout)
		assert.Equal(t, weather.RatingAmber, res.Ceiling.Rating)
		assert.Equal(t, "BECMG in transition", res.Ceiling.Callout)
	})

	t.Run("subcase D deteriorating BECMG settled overlapping core yields RED", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 16, 16, 30, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-60 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-30 * time.Minute),
			CoreEndUTC:     eta.Add(30 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
	})

	t.Run("subcase E deteriorating BECMG settling inside departure window yields RED", func(t *testing.T) {
		t.Parallel()
		depTaf, parseErr := weather.ParseTaf(
			"TAF LZA1 160800Z 1609/1618 31006KT 9999 FEW030 BECMG 1609/1610 0400 FG VV001",
			time.Date(2026, 12, 16, 8, 30, 0, 0, time.UTC),
		)
		require.NoError(t, parseErr)
		etd := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            depTaf,
			TargetTimeUTC:  etd,
			WindowStartUTC: etd.Add(-15 * time.Minute),
			WindowEndUTC:   etd.Add(60 * time.Minute),
			CoreStartUTC:   etd.Add(-15 * time.Minute),
			CoreEndUTC:     etd.Add(60 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
	})

	t.Run("subcase F mixed BECMG evaluated independently per check", func(t *testing.T) {
		t.Parallel()
		mixedTaf, parseErr := weather.ParseTaf(
			"TAF LZA1 160500Z 1606/1712 31006KT 0400 FG VV001 BECMG 1608/1610 04026KT 9999 FEW030",
			anchor,
		)
		require.NoError(t, parseErr)
		eta := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            mixedTaf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-60 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-30 * time.Minute),
			CoreEndUTC:     eta.Add(30 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingAmber, res.SurfaceWind.Rating)
		assert.Equal(t, "BECMG in transition", res.SurfaceWind.Callout)
	})
}

func TestAdjustCeilingForElevation_AndTafElevationAdjustment(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	assert.Equal(t, 1400, weather.AdjustCeilingForElevation(1600, 1000, 1200))
	assert.Equal(t, 1400, weather.AdjustCeilingForElevation(2000, 2000, 2600))
	assert.Equal(t, 1600, weather.AdjustCeilingForElevation(1600, 1400, 1200))

	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
	eta := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	t.Run("lower station BKN016 and VV016 adjust below 1500 ft RED", func(t *testing.T) {
		t.Parallel()
		for _, cloud := range []string{"BKN016", "VV016"} {
			taf, err := weather.ParseTaf("TAF LZA9 260800Z 2609/2618 31006KT 9999 "+cloud, anchor)
			require.NoError(t, err)
			res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
				Taf:            taf,
				TargetTimeUTC:  eta,
				WindowStartUTC: eta.Add(-15 * time.Minute),
				WindowEndUTC:   eta.Add(60 * time.Minute),
				CoreStartUTC:   eta.Add(-15 * time.Minute),
				CoreEndUTC:     eta.Add(60 * time.Minute),
				StationElevFt:  1000,
				FieldElevFt:    1200,
				IsOwnStation:   false,
				Thresholds:     th,
			})
			require.NoError(t, evalErr)
			assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
			require.NotNil(t, res.Ceiling.RawBaseAtStationFt)
			require.NotNil(t, res.Ceiling.AdjustedCeilingFt)
			assert.Equal(t, 1600, *res.Ceiling.RawBaseAtStationFt)
			assert.Equal(t, 1400, *res.Ceiling.AdjustedCeilingFt)
		}
	})

	t.Run("higher station BKN016 never raises ceiling stays AMBER", func(t *testing.T) {
		t.Parallel()
		taf, err := weather.ParseTaf("TAF LZA4 260800Z 2609/2618 31006KT 9999 BKN016", anchor)
		require.NoError(t, err)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-15 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(60 * time.Minute),
			StationElevFt:  1400,
			FieldElevFt:    1200,
			IsOwnStation:   false,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingAmber, res.Ceiling.Rating)
		require.NotNil(t, res.Ceiling.AdjustedCeilingFt)
		assert.Equal(t, 1600, *res.Ceiling.AdjustedCeilingFt)
	})
}

func TestEvaluateTafAt_RulesSingleSourceOfTruthAndFailClosed(t *testing.T) {
	t.Parallel()

	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
	eta := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	taf, err := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 26021KT 9999 BKN018", anchor)
	require.NoError(t, err)

	t.Run("missing fixed RED thresholds fail closed with ErrInvalidThresholds", func(t *testing.T) {
		t.Parallel()
		valid := thresholdsFromRules(loadTestRules(t))
		invalidCases := []weather.TafThresholds{
			{},
			{
				CeilingRedFt: 0, VisibilityRedM: valid.VisibilityRedM,
				SurfaceWindRedKt: valid.SurfaceWindRedKt, GustSpreadRedKt: valid.GustSpreadRedKt,
			},
			{
				CeilingRedFt: valid.CeilingRedFt, VisibilityRedM: 0,
				SurfaceWindRedKt: valid.SurfaceWindRedKt, GustSpreadRedKt: valid.GustSpreadRedKt,
			},
			{
				CeilingRedFt: valid.CeilingRedFt, VisibilityRedM: valid.VisibilityRedM,
				SurfaceWindRedKt: 0, GustSpreadRedKt: valid.GustSpreadRedKt,
			},
			{
				CeilingRedFt: valid.CeilingRedFt, VisibilityRedM: valid.VisibilityRedM,
				SurfaceWindRedKt: valid.SurfaceWindRedKt, GustSpreadRedKt: 0,
			},
		}
		for _, bad := range invalidCases {
			_, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
				Taf:            taf,
				TargetTimeUTC:  eta,
				WindowStartUTC: eta.Add(-30 * time.Minute),
				WindowEndUTC:   eta.Add(30 * time.Minute),
				CoreStartUTC:   eta.Add(-15 * time.Minute),
				CoreEndUTC:     eta.Add(15 * time.Minute),
				IsOwnStation:   true,
				Thresholds:     bad,
			})
			require.Error(t, evalErr)
			assert.ErrorIs(t, evalErr, weather.ErrInvalidThresholds)
		}
	})

	t.Run("changing rules ceiling and surface wind RED limits flips TAF ratings", func(t *testing.T) {
		t.Parallel()
		baseRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-30 * time.Minute),
			WindowEndUTC:   eta.Add(30 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     thresholdsFromRules(loadTestRules(t)),
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingAmber, baseRes.Ceiling.Rating)
		assert.Equal(t, weather.RatingAmber, baseRes.SurfaceWind.Rating)

		customYAML := customTafRulesYAML()
		customYAML = strings.Replace(customYAML, "red_limit: 1500.0", "red_limit: 2000.0", 1)
		customYAML = strings.Replace(customYAML, "red_limit: 25.0", "red_limit: 20.0", 1)
		strictRules, parseErr := rules.Parse([]byte(customYAML))
		require.NoError(t, parseErr)

		strictRes, strictErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-30 * time.Minute),
			WindowEndUTC:   eta.Add(30 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     thresholdsFromRules(strictRules),
		})
		require.NoError(t, strictErr)
		assert.Equal(t, weather.RatingRed, strictRes.Ceiling.Rating)
		assert.Equal(t, weather.RatingRed, strictRes.SurfaceWind.Rating)
	})
}

func TestRateCeilingFt_AndRatingRank(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	greenMin := r.PersonalDefaults.CeilingGreenMinFt
	redBelow := r.CeilingLegalRedFt()

	assert.Equal(t, weather.RatingRed, weather.RateCeilingFt(intPtr(1400), false, true, greenMin, redBelow).Rating)
	assert.Equal(t, weather.RatingAmber, weather.RateCeilingFt(intPtr(2000), false, true, greenMin, redBelow).Rating)
	assert.Equal(t, weather.RatingGreen, weather.RateCeilingFt(intPtr(3000), false, true, greenMin, redBelow).Rating)
	assert.Equal(t, weather.RatingPurple, weather.RateCeilingFt(intPtr(3000), true, true, greenMin, redBelow).Rating)
	assert.Equal(t, weather.RatingGreen, weather.RateCeilingFt(nil, false, true, greenMin, redBelow).Rating)
	assert.Equal(t, weather.RatingPurple, weather.RateCeilingFt(nil, true, true, greenMin, redBelow).Rating)
	assert.Equal(t, weather.RatingPurple, weather.RateCeilingFt(nil, false, false, greenMin, redBelow).Rating)

	assert.Less(t, weather.RatingRank(weather.RatingUnknown), weather.RatingRank(weather.RatingGreen))
	assert.Less(t, weather.RatingRank(weather.RatingGreen), weather.RatingRank(weather.RatingPurple))
	assert.Less(t, weather.RatingRank(weather.RatingPurple), weather.RatingRank(weather.RatingAmber))
	assert.Less(t, weather.RatingRank(weather.RatingAmber), weather.RatingRank(weather.RatingRed))
}

func TestEvaluateTafAt_YearEndRolloverAndHazards(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, 12, 31, 17, 15, 0, 0, time.UTC)
	taf, err := weather.ParseTaf("TAF LZA9 311700Z 3118/0124 18005KT 9999 FEW040 TEMPO 0100/0104 3000 -SN", anchor)
	require.NoError(t, err)
	eta := time.Date(2027, 1, 1, 2, 0, 0, 0, time.UTC)
	res, err := weather.EvaluateTafAt(weather.TafEvalInput{
		Taf:            taf,
		TargetTimeUTC:  eta,
		WindowStartUTC: eta.Add(-60 * time.Minute),
		WindowEndUTC:   eta.Add(60 * time.Minute),
		CoreStartUTC:   eta.Add(-30 * time.Minute),
		CoreEndUTC:     eta.Add(30 * time.Minute),
		IsOwnStation:   true,
		Thresholds:     th,
	})
	require.NoError(t, err)
	assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
	require.NotNil(t, res.Visibility.VisibilityM)
	assert.Equal(t, 3000, *res.Visibility.VisibilityM)

	t.Run("thunderstorm and freezing precip rules", func(t *testing.T) {
		t.Parallel()
		a := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
		e := time.Date(2026, 12, 26, 12, 45, 0, 0, time.UTC)

		tsTaf, parseErr := weather.ParseTaf(
			"TAF LZA5 260900Z 2611/2618 26012KT 9999 SCT045 PROB30 2611/2615 TSRA BKN030CB",
			a,
		)
		require.NoError(t, parseErr)
		tsRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            tsTaf,
			TargetTimeUTC:  e,
			WindowStartUTC: e.Add(-60 * time.Minute),
			WindowEndUTC:   e.Add(60 * time.Minute),
			CoreStartUTC:   e.Add(-30 * time.Minute),
			CoreEndUTC:     e.Add(30 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingAmber, tsRes.Thunderstorm.Rating)
		assert.Equal(t, weather.GroupKindPROB30, tsRes.Thunderstorm.Callout)

		fzfgTaf, parseErr := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 26012KT 0400 FZFG VV001", a)
		require.NoError(t, parseErr)
		fzfgRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            fzfgTaf,
			TargetTimeUTC:  e,
			WindowStartUTC: e.Add(-60 * time.Minute),
			WindowEndUTC:   e.Add(60 * time.Minute),
			CoreStartUTC:   e.Add(-30 * time.Minute),
			CoreEndUTC:     e.Add(30 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingGreen, fzfgRes.FreezingPrecip.Rating)
		assert.Equal(t, weather.RatingRed, fzfgRes.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, fzfgRes.Ceiling.Rating)
	})

	t.Run("partly unknown hazard tokens rate RED for CB and strong gust while capping green", func(t *testing.T) {
		t.Parallel()
		a := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
		e := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

		cbTaf, parseErr := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 240//G48KT 9999 ///025CB", a)
		require.NoError(t, parseErr)
		cbRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            cbTaf,
			TargetTimeUTC:  e,
			WindowStartUTC: e.Add(-30 * time.Minute),
			WindowEndUTC:   e.Add(30 * time.Minute),
			CoreStartUTC:   e.Add(-15 * time.Minute),
			CoreEndUTC:     e.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingRed, cbRes.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingPurple, cbRes.Ceiling.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, cbRes.Ceiling.SubType)
		assert.Equal(t, weather.RatingRed, cbRes.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingPurple, cbRes.GustSpread.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, cbRes.GustSpread.SubType)

		mildGustTaf, parseErr := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 240//G12KT CAVOK", a)
		require.NoError(t, parseErr)
		mildRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            mildGustTaf,
			TargetTimeUTC:  e,
			WindowStartUTC: e.Add(-30 * time.Minute),
			WindowEndUTC:   e.Add(30 * time.Minute),
			CoreStartUTC:   e.Add(-15 * time.Minute),
			CoreEndUTC:     e.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingPurple, mildRes.SurfaceWind.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, mildRes.SurfaceWind.SubType)
	})

	t.Run("missing or mixed visibility ceiling and auto unknown weather cap green to purple", func(t *testing.T) {
		t.Parallel()
		a := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
		e := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

		missingTaf, parseErr := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 26008KT", a)
		require.NoError(t, parseErr)
		missingRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            missingTaf,
			TargetTimeUTC:  e,
			WindowStartUTC: e.Add(-30 * time.Minute),
			WindowEndUTC:   e.Add(30 * time.Minute),
			CoreStartUTC:   e.Add(-15 * time.Minute),
			CoreEndUTC:     e.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingPurple, missingRes.Visibility.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, missingRes.Visibility.SubType)
		assert.Equal(t, weather.RatingPurple, missingRes.Ceiling.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, missingRes.Ceiling.SubType)

		mixedTaf, parseErr := weather.ParseTaf(
			"TAF LZA5 260900Z 2611/2618 26008KT 9999 //// // BKN040 OVC///",
			a,
		)
		require.NoError(t, parseErr)
		mixedRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            mixedTaf,
			TargetTimeUTC:  e,
			WindowStartUTC: e.Add(-30 * time.Minute),
			WindowEndUTC:   e.Add(30 * time.Minute),
			CoreStartUTC:   e.Add(-15 * time.Minute),
			CoreEndUTC:     e.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingPurple, mixedRes.Visibility.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, mixedRes.Visibility.SubType)
		assert.Equal(t, weather.RatingPurple, mixedRes.Ceiling.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, mixedRes.Ceiling.SubType)
		assert.Equal(t, weather.RatingPurple, mixedRes.Thunderstorm.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, mixedRes.Thunderstorm.SubType)
		assert.Equal(t, weather.RatingPurple, mixedRes.FreezingPrecip.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, mixedRes.FreezingPrecip.SubType)

		cbUnknownWxTaf, parseErr := weather.ParseTaf(
			"TAF LZA5 260900Z 2611/2618 26008KT 4000 //// // BKN010 OVC/// //////CB",
			a,
		)
		require.NoError(t, parseErr)
		cbRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            cbUnknownWxTaf,
			TargetTimeUTC:  e,
			WindowStartUTC: e.Add(-30 * time.Minute),
			WindowEndUTC:   e.Add(30 * time.Minute),
			CoreStartUTC:   e.Add(-15 * time.Minute),
			CoreEndUTC:     e.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingRed, cbRes.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, cbRes.Ceiling.Rating)
		assert.Equal(t, weather.RatingRed, cbRes.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingPurple, cbRes.FreezingPrecip.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, cbRes.FreezingPrecip.SubType)
	})

	t.Run("zero personal thresholds are honored instead of replaced with defaults", func(t *testing.T) {
		t.Parallel()
		a := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
		e := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		zeroTaf, parseErr := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 26008G11KT 9999 FEW040", a)
		require.NoError(t, parseErr)

		zeroTh := th
		zeroTh.GustSpreadGreenMaxKt = 0
		zeroTh.SurfaceWindGreenMaxKt = 0

		zeroRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            zeroTaf,
			TargetTimeUTC:  e,
			WindowStartUTC: e.Add(-30 * time.Minute),
			WindowEndUTC:   e.Add(30 * time.Minute),
			CoreStartUTC:   e.Add(-15 * time.Minute),
			CoreEndUTC:     e.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     zeroTh,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingAmber, zeroRes.GustSpread.Rating)
		assert.Equal(t, weather.RatingAmber, zeroRes.SurfaceWind.Rating)
	})

	t.Run("window outside TAF validity with zero segments returns unknown", func(t *testing.T) {
		t.Parallel()
		a := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
		outsideTaf, parseErr := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 26008KT CAVOK", a)
		require.NoError(t, parseErr)
		late := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		outsideRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            outsideTaf,
			TargetTimeUTC:  late,
			WindowStartUTC: late.Add(-30 * time.Minute),
			WindowEndUTC:   late.Add(30 * time.Minute),
			CoreStartUTC:   late.Add(-15 * time.Minute),
			CoreEndUTC:     late.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.True(t, outsideRes.OutsideValidity)
		assert.Equal(t, weather.RatingUnknown, outsideRes.Ceiling.Rating)
		assert.Equal(t, weather.RatingUnknown, outsideRes.Visibility.Rating)
		assert.Equal(t, weather.RatingUnknown, outsideRes.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingUnknown, outsideRes.FreezingPrecip.Rating)
		assert.Equal(t, weather.RatingUnknown, outsideRes.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingUnknown, outsideRes.GustSpread.Rating)
	})
}

func TestEvaluateTafAt_MissingAndSlashMaskedWind(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)

	t.Run("prevailing base without wind rates incomplete", func(t *testing.T) {
		t.Parallel()
		taf, err := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 CAVOK", anchor)
		require.NoError(t, err)
		eta := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-30 * time.Minute),
			WindowEndUTC:   eta.Add(30 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingPurple, res.SurfaceWind.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, res.SurfaceWind.SubType)
		assert.Equal(t, weather.RatingPurple, res.GustSpread.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, res.GustSpread.SubType)
	})

	t.Run("prevailing FM without wind rates incomplete", func(t *testing.T) {
		t.Parallel()
		taf, err := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 26008KT CAVOK FM261200 CAVOK", anchor)
		require.NoError(t, err)
		eta := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-30 * time.Minute),
			WindowEndUTC:   eta.Add(30 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingPurple, res.SurfaceWind.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, res.SurfaceWind.SubType)
		assert.Equal(t, weather.RatingPurple, res.GustSpread.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, res.GustSpread.SubType)
	})

	t.Run("prevailing and overlay slash-masked wind rate incomplete", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

		prevTaf, err := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 /////KT CAVOK", anchor)
		require.NoError(t, err)
		prevRes, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            prevTaf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-30 * time.Minute),
			WindowEndUTC:   eta.Add(30 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingPurple, prevRes.SurfaceWind.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, prevRes.SurfaceWind.SubType)
		assert.Equal(t, weather.RatingPurple, prevRes.GustSpread.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, prevRes.GustSpread.SubType)

		overlayTaf, err := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 26008KT CAVOK TEMPO 2611/2614 /////KT", anchor)
		require.NoError(t, err)
		overlayRes, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            overlayTaf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-30 * time.Minute),
			WindowEndUTC:   eta.Add(30 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingPurple, overlayRes.SurfaceWind.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, overlayRes.SurfaceWind.SubType)
		assert.Equal(t, weather.RatingPurple, overlayRes.GustSpread.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, overlayRes.GustSpread.SubType)
	})
}

func TestEvaluateTafAt_ZeroWidthWindowAtExactValidFrom(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
	taf, err := weather.ParseTaf("TAF LZA5 260900Z 2611/2618 26008KT CAVOK", anchor)
	require.NoError(t, err)

	exactStart := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)
	resStart, err := weather.EvaluateTafAt(weather.TafEvalInput{
		Taf:            taf,
		TargetTimeUTC:  exactStart,
		WindowStartUTC: exactStart,
		WindowEndUTC:   exactStart,
		CoreStartUTC:   exactStart,
		CoreEndUTC:     exactStart,
		IsOwnStation:   true,
		Thresholds:     th,
	})
	require.NoError(t, err)
	assert.False(t, resStart.OutsideValidity)
	require.Len(t, resStart.PrevailingSegments, 1)
	assert.Equal(t, weather.RatingGreen, resStart.Ceiling.Rating)
	assert.Equal(t, weather.RatingGreen, resStart.Visibility.Rating)
	assert.Equal(t, weather.RatingGreen, resStart.SurfaceWind.Rating)

	exactEnd := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
	resEnd, err := weather.EvaluateTafAt(weather.TafEvalInput{
		Taf:            taf,
		TargetTimeUTC:  exactEnd,
		WindowStartUTC: exactEnd,
		WindowEndUTC:   exactEnd,
		CoreStartUTC:   exactEnd,
		CoreEndUTC:     exactEnd,
		IsOwnStation:   true,
		Thresholds:     th,
	})
	require.NoError(t, err)
	assert.Empty(t, resEnd.PrevailingSegments)
	assert.Equal(t, weather.RatingUnknown, resEnd.Ceiling.Rating)
}

func TestEvaluateTafAt_PartialUnknownWindAndConflictsAndOutOfValidity(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)

	t.Run("TEMPO ///04KT flags partial_unknown and never rates green", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZA1 260800Z 2609/2618 26006KT CAVOK TEMPO 2609/2612 ///04KT"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.Contains(t, taf.UnrecognizedTokens, "partial_unknown:///04KT")

		eta := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-15 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(60 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingPurple, res.SurfaceWind.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, res.SurfaceWind.SubType)
		assert.Equal(t, weather.RatingPurple, res.GustSpread.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, res.GustSpread.SubType)
	})

	t.Run("out-of-validity FM260830 preserves RED hazards and flags out_of_validity", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZA1 260800Z 2609/2618 26008KT CAVOK FM260830 27040KT 0500 +TSRA OVC003CB"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)
		assert.Contains(t, taf.UnrecognizedTokens, "out_of_validity:FM260830")

		eta := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-15 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(60 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
	})

	t.Run("out-of-validity BECMG 2608/2610 preserves RED hazards and flags out_of_validity", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZA1 260800Z 2609/2618 26008KT CAVOK BECMG 2608/2610 27040KT 0500 +FZRA OVC003"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)
		assert.Contains(t, taf.UnrecognizedTokens, "out_of_validity:BECMG 2608/2610")

		eta := time.Date(2026, 12, 26, 9, 30, 0, 0, time.UTC)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-15 * time.Minute),
			WindowEndUTC:   eta.Add(15 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.FreezingPrecip.Rating)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
	})

	t.Run("out-of-validity BECMG 2616/2620 ending outside validity preserves RED hazards", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZA1 260800Z 2609/2618 26008KT CAVOK BECMG 2616/2620 27040KT 0500 +TSRA OVC003CB"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)
		assert.Contains(t, taf.UnrecognizedTokens, "out_of_validity:BECMG 2616/2620")

		eta := time.Date(2026, 12, 26, 17, 0, 0, 0, time.UTC)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-30 * time.Minute),
			WindowEndUTC:   eta.Add(30 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(15 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
	})

	t.Run("contradictory repeated wind 31006G24KT 31022KT retains RED 18 kt gust spread", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZA1 260800Z 2609/2618 31006G24KT 31022KT CAVOK"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.Contains(t, taf.UnrecognizedTokens, "conflict:31022KT")

		eta := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-15 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(60 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, res.GustSpread.Rating)
		require.NotNil(t, res.GustSpread.GustSpreadKt)
		assert.InDelta(t, 18.0, *res.GustSpread.GustSpreadKt, 1e-9)
	})

	t.Run("out-of-validity benign FM260830 CAVOK does not weaken RED base", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZA1 260800Z 2609/2618 27040KT 0500 +TSRA OVC003CB FM260830 26008KT CAVOK"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)

		eta := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  eta,
			WindowStartUTC: eta.Add(-15 * time.Minute),
			WindowEndUTC:   eta.Add(60 * time.Minute),
			CoreStartUTC:   eta.Add(-15 * time.Minute),
			CoreEndUTC:     eta.Add(60 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingRed, res.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
	})

	t.Run(
		"out-of-validity FM at or after valid_to evaluates hazards including window end boundary",
		func(t *testing.T) {
			t.Parallel()
			etd := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
			winStart := etd.Add(-15 * time.Minute)
			winEnd := etd.Add(60 * time.Minute)

			for _, fmTok := range []string{"FM271200", "FM271230", "FM271300"} {
				t.Run(fmTok, func(t *testing.T) {
					t.Parallel()
					raw := "TAF LZA1 261115Z 2612/2712 18008KT CAVOK " + fmTok + " 27040KT TSRA"
					taf, err := weather.ParseTaf(raw, anchor)
					require.NoError(t, err)
					assert.True(t, taf.HasOutOfValidityGroup)
					assert.Contains(t, taf.UnrecognizedTokens, "out_of_validity:"+fmTok)

					res, err := weather.EvaluateTafAt(weather.TafEvalInput{
						Taf:            taf,
						TargetTimeUTC:  etd,
						WindowStartUTC: winStart,
						WindowEndUTC:   winEnd,
						CoreStartUTC:   winStart,
						CoreEndUTC:     winEnd,
						IsOwnStation:   true,
						Thresholds:     th,
					})
					require.NoError(t, err)
					assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
					assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
				})
			}
		})

	t.Run(
		"window wholly outside TAF validity still evaluates overlapping out-of-validity TEMPO TSRA",
		func(t *testing.T) {
			t.Parallel()
			raw := "TAF LZA1 261115Z 2612/2712 18008KT CAVOK TEMPO 2714/2718 27040KT TSRA"
			taf, err := weather.ParseTaf(raw, anchor)
			require.NoError(t, err)
			assert.True(t, taf.HasOutOfValidityGroup)
			assert.Contains(t, taf.UnrecognizedTokens, "out_of_validity:TEMPO 2714/2718")

			etd := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
			res, err := weather.EvaluateTafAt(weather.TafEvalInput{
				Taf:            taf,
				TargetTimeUTC:  etd,
				WindowStartUTC: etd.Add(-15 * time.Minute),
				WindowEndUTC:   etd.Add(60 * time.Minute),
				CoreStartUTC:   etd.Add(-15 * time.Minute),
				CoreEndUTC:     etd.Add(60 * time.Minute),
				IsOwnStation:   true,
				Thresholds:     th,
			})
			require.NoError(t, err)
			assert.True(t, res.OutsideValidity)
			assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
			assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
			require.Len(t, res.OverlappingChangeGroups, 1)
		},
	)

	t.Run("later out-of-validity FM trims earlier out-of-validity FM span", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261900 27040KT TSRA FM262000 18008KT CAVOK"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)

		// At ETD 22:30 (window 22:15-23:30), FM261900 ended at 20:00 so TSRA does not leak in.
		etdLate := time.Date(2026, 12, 26, 22, 30, 0, 0, time.UTC)
		resLate, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  etdLate,
			WindowStartUTC: etdLate.Add(-15 * time.Minute),
			WindowEndUTC:   etdLate.Add(60 * time.Minute),
			CoreStartUTC:   etdLate.Add(-15 * time.Minute),
			CoreEndUTC:     etdLate.Add(60 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.NotEqual(t, weather.RatingRed, resLate.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingPurple, resLate.Thunderstorm.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, resLate.Thunderstorm.SubType)

		// At ETD 19:30 (window 19:15-20:30), FM261900 [19:00, 20:00] overlaps and rates RED.
		etdMid := time.Date(2026, 12, 26, 19, 30, 0, 0, time.UTC)
		resMid, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  etdMid,
			WindowStartUTC: etdMid.Add(-15 * time.Minute),
			WindowEndUTC:   etdMid.Add(60 * time.Minute),
			CoreStartUTC:   etdMid.Add(-15 * time.Minute),
			CoreEndUTC:     etdMid.Add(60 * time.Minute),
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, resMid.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingRed, resMid.SurfaceWind.Rating)
	})

	t.Run("consistent inclusive boundary overlap for out-of-validity TEMPO and PROB and FM", func(t *testing.T) {
		t.Parallel()

		t.Run("TEMPO 2619/2622 TSRA at ETD 18:00 (window 17:45-19:00) rates RED", func(t *testing.T) {
			t.Parallel()
			raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK TEMPO 2619/2622 TSRA"
			taf, err := weather.ParseTaf(raw, anchor)
			require.NoError(t, err)
			assert.True(t, taf.HasOutOfValidityGroup)

			etd := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
			res, err := weather.EvaluateTafAt(weather.TafEvalInput{
				Taf:            taf,
				TargetTimeUTC:  etd,
				WindowStartUTC: etd.Add(-15 * time.Minute),
				WindowEndUTC:   etd.Add(60 * time.Minute),
				CoreStartUTC:   etd.Add(-15 * time.Minute),
				CoreEndUTC:     etd.Add(60 * time.Minute),
				IsOwnStation:   true,
				Thresholds:     th,
			})
			require.NoError(t, err)
			assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
			require.Len(t, res.OverlappingChangeGroups, 1)
		})

		t.Run("PROB30 2619/2622 TSRA at ETD 18:00 (window 17:45-19:00) rates AMBER with PROB30", func(t *testing.T) {
			t.Parallel()
			raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK PROB30 2619/2622 TSRA"
			taf, err := weather.ParseTaf(raw, anchor)
			require.NoError(t, err)
			assert.True(t, taf.HasOutOfValidityGroup)

			etd := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
			res, err := weather.EvaluateTafAt(weather.TafEvalInput{
				Taf:            taf,
				TargetTimeUTC:  etd,
				WindowStartUTC: etd.Add(-15 * time.Minute),
				WindowEndUTC:   etd.Add(60 * time.Minute),
				CoreStartUTC:   etd.Add(-15 * time.Minute),
				CoreEndUTC:     etd.Add(60 * time.Minute),
				IsOwnStation:   true,
				Thresholds:     th,
			})
			require.NoError(t, err)
			assert.Equal(t, weather.RatingAmber, res.Thunderstorm.Rating)
			assert.Equal(t, weather.GroupKindPROB30, res.Thunderstorm.Callout)
			require.Len(t, res.OverlappingChangeGroups, 1)
		})
	})
}

func TestEvaluateTafAt_OutOfValidityBecmgAndUncoveredOverlay(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))

	t.Run("later out-of-validity BECMG preserves earlier FM hazards during transition", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 26, 11, 15, 0, 0, time.UTC)
		raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT BECMG 2619/2621 18008KT CAVOK"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)

		winStart := time.Date(2026, 12, 26, 19, 30, 0, 0, time.UTC)
		winEnd := time.Date(2026, 12, 26, 20, 45, 0, 0, time.UTC)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart,
			WindowEndUTC:   winEnd,
			CoreStartUTC:   winStart,
			CoreEndUTC:     winEnd,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingPurple, res.Ceiling.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, res.Ceiling.SubType)
		assert.Equal(t, weather.RatingPurple, res.Visibility.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, res.Visibility.SubType)
	})

	t.Run(
		"month rollover out-of-validity BECMG preserves earlier FM wind and TS during transition",
		func(t *testing.T) {
			t.Parallel()
			anchor := time.Date(2026, 12, 31, 11, 15, 0, 0, time.UTC)
			raw := "TAF LZA1 311115Z 3112/3118 18008KT CAVOK FM011900 27040KT TSRA BECMG 0121/0123 18008KT CAVOK"
			taf, err := weather.ParseTaf(raw, anchor)
			require.NoError(t, err)
			assert.True(t, taf.HasOutOfValidityGroup)

			winStart := time.Date(2027, 1, 1, 21, 30, 0, 0, time.UTC)
			winEnd := time.Date(2027, 1, 1, 22, 45, 0, 0, time.UTC)
			res, err := weather.EvaluateTafAt(weather.TafEvalInput{
				Taf:            taf,
				TargetTimeUTC:  winStart.Add(15 * time.Minute),
				WindowStartUTC: winStart,
				WindowEndUTC:   winEnd,
				CoreStartUTC:   winStart,
				CoreEndUTC:     winEnd,
				IsOwnStation:   true,
				Thresholds:     th,
			})
			require.NoError(t, err)
			assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
			assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
			assert.Equal(t, weather.RatingPurple, res.Ceiling.Rating)
			assert.Equal(t, weather.RatingPurple, res.Visibility.Rating)
		},
	)

	t.Run("coverage persists after out-of-validity BECMG end and inherits unmodified fields", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 26, 11, 15, 0, 0, time.UTC)
		raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT BECMG 2619/2621 27040KT"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)

		winStart := time.Date(2026, 12, 26, 21, 30, 0, 0, time.UTC)
		winEnd := time.Date(2026, 12, 26, 22, 45, 0, 0, time.UTC)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart,
			WindowEndUTC:   winEnd,
			CoreStartUTC:   winStart,
			CoreEndUTC:     winEnd,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingPurple, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingPurple, res.Visibility.Rating)

		rawPartial := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT 0500 +TSRA OVC003CB BECMG 2619/2621 18008KT"
		tafPartial, err := weather.ParseTaf(rawPartial, anchor)
		require.NoError(t, err)
		resPartial, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            tafPartial,
			TargetTimeUTC:  winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart,
			WindowEndUTC:   winEnd,
			CoreStartUTC:   winStart,
			CoreEndUTC:     winEnd,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingPurple, resPartial.SurfaceWind.Rating)
		assert.Equal(t, weather.SubTypeIncomplete, resPartial.SurfaceWind.SubType)
		assert.Equal(t, weather.RatingRed, resPartial.Ceiling.Rating)
		assert.Equal(t, weather.RatingRed, resPartial.Visibility.Rating)
		assert.Equal(t, weather.RatingRed, resPartial.Thunderstorm.Rating)
	})

	t.Run("out-of-validity TEMPO ending at window start returns UNKNOWN", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 26, 11, 15, 0, 0, time.UTC)
		raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK TEMPO 2617/2620 18008KT CAVOK"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)

		winStart := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
		winEnd := time.Date(2026, 12, 26, 21, 15, 0, 0, time.UTC)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart,
			WindowEndUTC:   winEnd,
			CoreStartUTC:   winStart,
			CoreEndUTC:     winEnd,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Empty(t, res.OverlappingChangeGroups)
		assert.Equal(t, weather.RatingUnknown, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingUnknown, res.Visibility.Rating)
		assert.Equal(t, weather.RatingUnknown, res.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingUnknown, res.FreezingPrecip.Rating)
		assert.Equal(t, weather.RatingUnknown, res.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingUnknown, res.GustSpread.Rating)
	})

	t.Run("clean overlay alone without prevailing coverage never turns uncovered window GREEN", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 26, 11, 15, 0, 0, time.UTC)
		raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK TEMPO 2617/2622 18008KT CAVOK"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)

		winStart := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
		winEnd := time.Date(2026, 12, 26, 21, 15, 0, 0, time.UTC)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart,
			WindowEndUTC:   winEnd,
			CoreStartUTC:   winStart,
			CoreEndUTC:     winEnd,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		assert.Equal(t, weather.RatingUnknown, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingUnknown, res.Visibility.Rating)
		assert.Equal(t, weather.RatingUnknown, res.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingUnknown, res.FreezingPrecip.Rating)
		assert.Equal(t, weather.RatingUnknown, res.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingUnknown, res.GustSpread.Rating)
	})
}

func TestEvaluateTafAt_OutsideValidityNeverRatesGreen(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, time.December, 26, 11, 15, 0, 0, time.UTC)

	evalWindow := func(t *testing.T, raw string, winStart, winEnd time.Time) weather.TafEvalResult {
		t.Helper()
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		res, err := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart,
			WindowEndUTC:   winEnd,
			CoreStartUTC:   winStart,
			CoreEndUTC:     winEnd,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, err)
		return res
	}

	assertAllPurpleIncomplete := func(t *testing.T, res weather.TafEvalResult) {
		t.Helper()
		checks := []struct {
			name string
			cr   weather.CheckRating
		}{
			{"ceiling", res.Ceiling},
			{"visibility", res.Visibility},
			{"thunderstorm", res.Thunderstorm},
			{"freezing_precip", res.FreezingPrecip},
			{"surface_wind", res.SurfaceWind},
			{"gust_spread", res.GustSpread},
		}
		for _, ch := range checks {
			assert.Equal(t, weather.RatingPurple, ch.cr.Rating, ch.name)
			assert.Equal(t, weather.SubTypeIncomplete, ch.cr.SubType, ch.name)
		}
	}

	t.Run(
		"wholly outside TAF validity covered by clean out-of-validity FM rates purple incomplete",
		func(t *testing.T) {
			t.Parallel()
			res := evalWindow(
				t,
				"TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 18008KT CAVOK",
				time.Date(2026, time.December, 26, 19, 30, 0, 0, time.UTC),
				time.Date(2026, time.December, 26, 20, 45, 0, 0, time.UTC),
			)
			assert.True(t, res.OutsideValidity)
			assertAllPurpleIncomplete(t, res)
		})

	t.Run(
		"wholly outside TAF validity keeps RED hazards while capping clean checks to purple",
		func(t *testing.T) {
			t.Parallel()
			res := evalWindow(
				t,
				"TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT CAVOK",
				time.Date(2026, time.December, 26, 19, 30, 0, 0, time.UTC),
				time.Date(2026, time.December, 26, 20, 45, 0, 0, time.UTC),
			)
			assert.True(t, res.OutsideValidity)
			assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
			assert.Equal(t, weather.RatingPurple, res.Ceiling.Rating)
			assert.Equal(t, weather.SubTypeIncomplete, res.Ceiling.SubType)
			assert.Equal(t, weather.RatingPurple, res.Visibility.Rating)
			assert.Equal(t, weather.SubTypeIncomplete, res.Visibility.SubType)
			assert.Equal(t, weather.RatingPurple, res.Thunderstorm.Rating)
			assert.Equal(t, weather.SubTypeIncomplete, res.Thunderstorm.SubType)
			assert.Equal(t, weather.RatingPurple, res.FreezingPrecip.Rating)
			assert.Equal(t, weather.SubTypeIncomplete, res.FreezingPrecip.SubType)
			assert.Equal(t, weather.RatingPurple, res.GustSpread.Rating)
			assert.Equal(t, weather.SubTypeIncomplete, res.GustSpread.SubType)
		})

	t.Run("partially past TAF valid_to rates purple incomplete instead of green", func(t *testing.T) {
		t.Parallel()
		res := evalWindow(
			t,
			"TAF LZA1 261115Z 2612/2618 18008KT CAVOK",
			time.Date(2026, time.December, 26, 17, 30, 0, 0, time.UTC),
			time.Date(2026, time.December, 26, 18, 45, 0, 0, time.UTC),
		)
		assert.True(t, res.OutsideValidity)
		assertAllPurpleIncomplete(t, res)
	})

	t.Run("partially before TAF valid_from rates purple incomplete instead of green", func(t *testing.T) {
		t.Parallel()
		res := evalWindow(
			t,
			"TAF LZA1 261115Z 2612/2618 18008KT CAVOK",
			time.Date(2026, time.December, 26, 11, 30, 0, 0, time.UTC),
			time.Date(2026, time.December, 26, 12, 30, 0, 0, time.UTC),
		)
		assert.True(t, res.OutsideValidity)
		assertAllPurpleIncomplete(t, res)
	})

	t.Run("in-validity clean window remains green", func(t *testing.T) {
		t.Parallel()
		res := evalWindow(
			t,
			"TAF LZA1 261115Z 2612/2618 18008KT CAVOK",
			time.Date(2026, time.December, 26, 12, 30, 0, 0, time.UTC),
			time.Date(2026, time.December, 26, 13, 30, 0, 0, time.UTC),
		)
		assert.False(t, res.OutsideValidity)
		assert.Equal(t, weather.RatingGreen, res.Ceiling.Rating)
		assert.Equal(t, weather.RatingGreen, res.Visibility.Rating)
		assert.Equal(t, weather.RatingGreen, res.Thunderstorm.Rating)
		assert.Equal(t, weather.RatingGreen, res.FreezingPrecip.Rating)
		assert.Equal(t, weather.RatingGreen, res.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingGreen, res.GustSpread.Rating)
	})
}

func TestEvaluateTafAt_OutOfValidityFMInsideBecmgTrimsSettledSegment(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, time.December, 26, 11, 15, 0, 0, time.UTC)
	raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK " +
		"FM261800 18008KT CAVOK BECMG 2619/2621 27040KT TSRA FM262000 18008KT CAVOK"
	taf, err := weather.ParseTaf(raw, anchor)
	require.NoError(t, err)
	assert.True(t, taf.HasOutOfValidityGroup)

	t.Run("window 19:15-19:45 before FM262000 still sees BECMG_TRANSITION RED", func(t *testing.T) {
		t.Parallel()
		winStart := time.Date(2026, time.December, 26, 19, 15, 0, 0, time.UTC)
		winEnd := time.Date(2026, time.December, 26, 19, 45, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart,
			WindowEndUTC:   winEnd,
			CoreStartUTC:   winStart,
			CoreEndUTC:     winEnd,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
		assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
	})

	t.Run(
		"window 21:30-22:45 after FM262000 is not poisoned by superseded BECMG settled segment",
		func(t *testing.T) {
			t.Parallel()
			winStart := time.Date(2026, time.December, 26, 21, 30, 0, 0, time.UTC)
			winEnd := time.Date(2026, time.December, 26, 22, 45, 0, 0, time.UTC)
			res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
				Taf:            taf,
				TargetTimeUTC:  winStart.Add(15 * time.Minute),
				WindowStartUTC: winStart,
				WindowEndUTC:   winEnd,
				CoreStartUTC:   winStart,
				CoreEndUTC:     winEnd,
				IsOwnStation:   true,
				Thresholds:     th,
			})
			require.NoError(t, evalErr)
			assert.NotEqual(t, weather.RatingRed, res.SurfaceWind.Rating)
			assert.NotEqual(t, weather.RatingRed, res.Thunderstorm.Rating)
			assert.Equal(t, weather.RatingPurple, res.SurfaceWind.Rating)
			assert.Equal(t, weather.SubTypeIncomplete, res.SurfaceWind.SubType)
			assert.Equal(t, weather.RatingPurple, res.Thunderstorm.Rating)
			assert.Equal(t, weather.SubTypeIncomplete, res.Thunderstorm.SubType)
			assert.Equal(t, weather.RatingPurple, res.Ceiling.Rating)
			assert.Equal(t, weather.RatingPurple, res.Visibility.Rating)
		})
}

func TestEvaluateTafAt_OutOfValidity24HourPersistenceCutoff(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, time.December, 26, 11, 15, 0, 0, time.UTC)
	raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT"
	taf, err := weather.ParseTaf(raw, anchor)
	require.NoError(t, err)
	assert.True(t, taf.HasOutOfValidityGroup)

	t.Run("window 27T17:59-27T19:00 before 24h cutoff rates wind RED", func(t *testing.T) {
		t.Parallel()
		winStart := time.Date(2026, time.December, 27, 17, 59, 0, 0, time.UTC)
		winEnd := time.Date(2026, time.December, 27, 19, 0, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart,
			WindowEndUTC:   winEnd,
			CoreStartUTC:   winStart,
			CoreEndUTC:     winEnd,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.True(t, res.OutsideValidity)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
	})

	t.Run("window 27T18:00-27T19:15 at exact 24h cutoff rates wind UNKNOWN", func(t *testing.T) {
		t.Parallel()
		winStart := time.Date(2026, time.December, 27, 18, 0, 0, 0, time.UTC)
		winEnd := time.Date(2026, time.December, 27, 19, 15, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart,
			WindowEndUTC:   winEnd,
			CoreStartUTC:   winStart,
			CoreEndUTC:     winEnd,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.True(t, res.OutsideValidity)
		assert.Empty(t, res.PrevailingSegments)
		assert.Equal(t, weather.RatingUnknown, res.SurfaceWind.Rating)
	})
}

func TestEvaluateTafAt_BecmgEndingAtValidTo(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, time.December, 26, 11, 15, 0, 0, time.UTC)
	raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK BECMG 2616/2618 27040KT TSRA"
	taf, err := weather.ParseTaf(raw, anchor)
	require.NoError(t, err)
	assert.False(t, taf.HasOutOfValidityGroup)

	evalWin := func(t *testing.T, winStart, winEnd, coreStart, coreEnd time.Time) weather.TafEvalResult {
		t.Helper()
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  winStart.Add(15 * time.Minute),
			WindowStartUTC: winStart,
			WindowEndUTC:   winEnd,
			CoreStartUTC:   coreStart,
			CoreEndUTC:     coreEnd,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		return res
	}

	t.Run("core straddling valid_to 17:45-19:00 settles BECMG and rates TSRA and wind RED", func(t *testing.T) {
		t.Parallel()
		ws := time.Date(2026, time.December, 26, 17, 45, 0, 0, time.UTC)
		we := time.Date(2026, time.December, 26, 19, 0, 0, 0, time.UTC)
		res := evalWin(t, ws, we, ws, we)
		assert.True(t, res.OutsideValidity)
		assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
		assert.Empty(t, res.Thunderstorm.Callout)
		assert.Equal(t, weather.RatingRed, res.SurfaceWind.Rating)
		assert.Empty(t, res.SurfaceWind.Callout)
	})

	t.Run("core inside transition 16:30-17:30 stays AMBER BECMG in transition", func(t *testing.T) {
		t.Parallel()
		ws := time.Date(2026, time.December, 26, 16, 30, 0, 0, time.UTC)
		we := time.Date(2026, time.December, 26, 17, 30, 0, 0, time.UTC)
		res := evalWin(t, ws, we, ws, we)
		assert.False(t, res.OutsideValidity)
		assert.Equal(t, weather.RatingAmber, res.Thunderstorm.Rating)
		assert.Equal(t, "BECMG in transition", res.Thunderstorm.Callout)
		assert.Equal(t, weather.RatingAmber, res.SurfaceWind.Rating)
	})

	t.Run("core ending right at valid_to 16:45-18:00 stays AMBER BECMG in transition", func(t *testing.T) {
		t.Parallel()
		ws := time.Date(2026, time.December, 26, 16, 45, 0, 0, time.UTC)
		we := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
		res := evalWin(t, ws, we, ws, we)
		assert.False(t, res.OutsideValidity)
		assert.Equal(t, weather.RatingAmber, res.Thunderstorm.Rating)
		assert.Equal(t, "BECMG in transition", res.Thunderstorm.Callout)
	})

	t.Run("window strictly after valid_to 18:00-19:00 and 18:30-19:30 yields UNKNOWN", func(t *testing.T) {
		t.Parallel()
		for _, ws := range []time.Time{
			time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC),
			time.Date(2026, time.December, 26, 18, 30, 0, 0, time.UTC),
		} {
			we := ws.Add(time.Hour)
			res := evalWin(t, ws, we, ws, we)
			assert.True(t, res.OutsideValidity)
			assert.Empty(t, res.PrevailingSegments)
			assert.Equal(t, weather.RatingUnknown, res.Thunderstorm.Rating)
			assert.Equal(t, weather.RatingUnknown, res.SurfaceWind.Rating)
		}
	})
}

func TestIntervalsOverlapOutOfValidity_ZeroWidth(t *testing.T) {
	t.Parallel()

	winStart := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
	winEnd := time.Date(2026, time.December, 26, 19, 0, 0, 0, time.UTC)

	tests := []struct {
		name  string
		point time.Time
		want  bool
	}{
		{name: "point inside window", point: time.Date(2026, time.December, 26, 18, 30, 0, 0, time.UTC), want: true},
		{name: "point at window start", point: winStart, want: true},
		{name: "point at window end", point: winEnd, want: true},
		{name: "point before window", point: time.Date(2026, time.December, 26, 17, 59, 0, 0, time.UTC), want: false},
		{name: "point after window", point: time.Date(2026, time.December, 26, 19, 1, 0, 0, time.UTC), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, weather.IntervalsOverlapOutOfValidity(tc.point, tc.point, winStart, winEnd))
		})
	}

	t.Run("EvaluateTafAt evaluates zero-width out-of-validity TEMPO against window boundaries", func(t *testing.T) {
		t.Parallel()
		th := thresholdsFromRules(loadTestRules(t))
		validFrom := time.Date(2026, time.December, 26, 12, 0, 0, 0, time.UTC)
		validTo := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
		baseSpeed := 8.0
		visTenKm := 10000

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				taf := &weather.Taf{
					ReportKind:            weather.ReportKindTaf,
					StationICAO:           "LZA1",
					IssuedAtUTC:           time.Date(2026, time.December, 26, 11, 15, 0, 0, time.UTC),
					ValidFromUTC:          validFrom,
					ValidToUTC:            validTo,
					HasOutOfValidityGroup: true,
					Groups: []weather.TafGroup{
						{
							Kind:         weather.GroupKindBase,
							ValidFromUTC: validFrom,
							ValidToUTC:   validTo,
							Elements: weather.Elements{
								Wind:        &weather.Wind{SpeedKt: &baseSpeed},
								VisibilityM: &visTenKm,
								CAVOK:       true,
							},
						},
						{
							Kind:          weather.GroupKindTEMPO,
							ValidFromUTC:  tc.point,
							ValidToUTC:    tc.point,
							OutOfValidity: true,
							HasWeather:    true,
							Elements:      weather.Elements{HasTS: true},
						},
					},
				}

				res, err := weather.EvaluateTafAt(weather.TafEvalInput{
					Taf:            taf,
					TargetTimeUTC:  winStart.Add(15 * time.Minute),
					WindowStartUTC: winStart,
					WindowEndUTC:   winEnd,
					CoreStartUTC:   winStart,
					CoreEndUTC:     winEnd,
					IsOwnStation:   true,
					Thresholds:     th,
				})
				require.NoError(t, err)
				if tc.want {
					assert.Equal(t, weather.RatingRed, res.Thunderstorm.Rating)
					assert.Len(t, res.OverlappingChangeGroups, 1)
				} else {
					assert.Equal(t, weather.RatingUnknown, res.Thunderstorm.Rating)
					assert.Empty(t, res.OverlappingChangeGroups)
				}
			})
		}
	})
}

func TestEvaluateTafAt_InsideValidityWithOutOfValidityGroups(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	anchor := time.Date(2026, time.December, 26, 11, 15, 0, 0, time.UTC)

	t.Run(
		"non-overlapping out-of-validity FM261900 keeps strictly inside window 14:00-15:15 GREEN",
		func(t *testing.T) {
			t.Parallel()
			raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261900 27040KT TSRA"
			taf, err := weather.ParseTaf(raw, anchor)
			require.NoError(t, err)
			assert.True(t, taf.HasOutOfValidityGroup)

			ws := time.Date(2026, time.December, 26, 14, 0, 0, 0, time.UTC)
			we := time.Date(2026, time.December, 26, 15, 15, 0, 0, time.UTC)
			res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
				Taf:            taf,
				TargetTimeUTC:  ws.Add(15 * time.Minute),
				WindowStartUTC: ws,
				WindowEndUTC:   we,
				CoreStartUTC:   ws,
				CoreEndUTC:     we,
				IsOwnStation:   true,
				Thresholds:     th,
			})
			require.NoError(t, evalErr)
			assert.False(t, res.OutsideValidity)
			for name, chk := range map[string]weather.CheckRating{
				"ceiling":         res.Ceiling,
				"visibility":      res.Visibility,
				"thunderstorm":    res.Thunderstorm,
				"freezing_precip": res.FreezingPrecip,
				"surface_wind":    res.SurfaceWind,
				"gust_spread":     res.GustSpread,
			} {
				assert.Equal(t, weather.RatingGreen, chk.Rating, name)
				assert.False(t, chk.OutsideValidityCapped, name)
			}
		})

	t.Run("overlapping out-of-validity TEMPO 2615/2620 caps inside window 15:30-16:30 to PURPLE", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK TEMPO 2615/2620 18008KT CAVOK"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)

		ws := time.Date(2026, time.December, 26, 15, 30, 0, 0, time.UTC)
		we := time.Date(2026, time.December, 26, 16, 30, 0, 0, time.UTC)
		res, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
			Taf:            taf,
			TargetTimeUTC:  ws.Add(15 * time.Minute),
			WindowStartUTC: ws,
			WindowEndUTC:   we,
			CoreStartUTC:   ws,
			CoreEndUTC:     we,
			IsOwnStation:   true,
			Thresholds:     th,
		})
		require.NoError(t, evalErr)
		assert.False(t, res.OutsideValidity)
		assert.Len(t, res.OverlappingChangeGroups, 1)
		for name, chk := range map[string]weather.CheckRating{
			"ceiling":         res.Ceiling,
			"visibility":      res.Visibility,
			"thunderstorm":    res.Thunderstorm,
			"freezing_precip": res.FreezingPrecip,
			"surface_wind":    res.SurfaceWind,
			"gust_spread":     res.GustSpread,
		} {
			assert.Equal(t, weather.RatingPurple, chk.Rating, name)
			assert.Equal(t, weather.SubTypeIncomplete, chk.SubType, name)
			assert.True(t, chk.OutsideValidityCapped, name)
		}
	})
}

func customTafRulesYAML() string {
	return `---
schema_version: 1
version: "1.0.0"
jurisdiction: AT
defaults:
  etd_before_min: 15
  etd_after_min: 60
  eta_window_min: 60
  core_eta_window_min: 30
  reference_max_distance_nm: 25.0
  reference_max_elev_diff_ft: 1500
  aircraft_crosswind_red_margin_kt: 3.0
  metar_stale_after_min: 90
checks:
  - code: ceiling
    unit: ft
    direction: higher_is_better
    green_default: 2500.0
    red_limit: 1500.0
    red_basis: legal
  - code: visibility
    unit: km
    direction: higher_is_better
    green_default: 8.0
    red_limit: 5.0
    red_basis: legal
  - code: crosswind
    unit: kt
    direction: lower_is_better
    green_default: 10.0
    red_basis: aircraft
  - code: tailwind
    unit: kt
    direction: lower_is_better
    green_default: 5.0
    red_limit: 10.0
    red_basis: safety
  - code: surface_wind
    unit: kt
    direction: lower_is_better
    green_default: 15.0
    red_limit: 25.0
    red_basis: safety
  - code: gust_spread
    unit: kt
    direction: lower_is_better
    green_default: 10.0
    red_limit: 15.0
    red_basis: safety
  - code: dewpoint_spread
    unit: C
    direction: higher_is_better
    green_default: 3.0
  - code: thunderstorm
    unit: categorical
    direction: categorical
    red_basis: safety
  - code: freezing_precip
    unit: categorical
    direction: categorical
    red_basis: aircraft
  - code: daylight
    unit: min
    direction: higher_is_better
    green_default: 30.0
    red_basis: legal
later_features:
  - "NOTAMs"
`
}

func TestMergeCheck_AnUnknownCeilingStaysKnownAsSuch(t *testing.T) {
	t.Parallel()

	ceiling := 4500
	unknown := weather.CheckRating{
		Rating: weather.RatingPurple, SubType: weather.SubTypeIncomplete, CeilingUnknown: true,
	}
	measured := weather.CheckRating{
		Rating: weather.RatingPurple, SubType: weather.SubTypeIncomplete, AdjustedCeilingFt: &ceiling,
	}
	for _, merged := range []weather.CheckRating{
		weather.MergeCheckForTest(unknown, measured),
		weather.MergeCheckForTest(measured, unknown),
	} {
		assert.True(t, merged.CeilingUnknown)
		require.NotNil(t, merged.AdjustedCeilingFt)
		assert.Equal(t, ceiling, *merged.AdjustedCeilingFt)
	}
}
