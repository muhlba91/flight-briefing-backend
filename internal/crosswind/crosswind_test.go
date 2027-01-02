package crosswind_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

func f64Ptr(v float64) *float64 {
	return &v
}

func loadTestRules(t *testing.T) *rules.Rules {
	t.Helper()
	loaded, err := rules.Load()
	require.NoError(t, err)
	return loaded
}

func fixedFromRules(r *rules.Rules) crosswind.FixedLimits {
	return crosswind.FixedLimits{
		TailwindRedKt:                r.TailwindSafetyRedKt(),
		SurfaceWindRedKt:             r.SurfaceWindSafetyRedKt(),
		GustSpreadRedKt:              r.GustSpreadSafetyRedKt(),
		AircraftCrosswindRedMarginKt: r.AircraftCrosswindRedMarginKt(),
	}
}

func personalFromRules(r *rules.Rules) crosswind.PersonalMinima {
	return crosswind.PersonalMinima{
		CrosswindGreenMaxKt:   r.PersonalDefaults.CrosswindGreenMaxKt,
		TailwindGreenMaxKt:    r.PersonalDefaults.TailwindGreenMaxKt,
		SurfaceWindGreenMaxKt: r.PersonalDefaults.SurfaceWindGreenMaxKt,
		GustSpreadGreenMaxKt:  r.PersonalDefaults.GustSpreadGreenMaxKt,
	}
}

func lza1Runways() []crosswind.Runway {
	return []crosswind.Runway{
		{
			Designator: "09", Status: "closed_permanently", Usage: "normal",
			TrueHeading: f64Ptr(92.0), HeadingSource: "published", LengthM: 450, Surface: "Grass",
			HasDeclaredDistances: true,
		},
		{
			Designator: "27", Status: "closed_permanently", Usage: "normal",
			TrueHeading: f64Ptr(272.0), HeadingSource: "published", LengthM: 450, Surface: "Grass",
			HasDeclaredDistances: true,
		},
		{
			Designator: "14R", Status: "open", Usage: "normal",
			TrueHeading: f64Ptr(139.94), HeadingSource: "published", LengthM: 1000, Surface: "Bitumen",
			HasDeclaredDistances: true,
		},
		{
			Designator: "32L", Status: "open", Usage: "normal",
			TrueHeading: f64Ptr(319.94), HeadingSource: "published", LengthM: 1000, Surface: "Bitumen",
			HasDeclaredDistances: true,
		},
		{
			Designator: "14L", Status: "open", Usage: "normal",
			TrueHeading: f64Ptr(140.0), HeadingSource: "published", LengthM: 700, Surface: "Grass",
			HasDeclaredDistances: true,
		},
		{
			Designator: "32R", Status: "open", Usage: "normal",
			TrueHeading: f64Ptr(320.0), HeadingSource: "published", LengthM: 700, Surface: "Grass",
			HasDeclaredDistances: true,
		},
		{
			Designator: "GLD", Status: "open", Usage: "glider_only",
			TrueHeading: nil, HeadingSource: "", LengthM: 600, Surface: "Grass",
			HasDeclaredDistances: false,
		},
	}
}

func paTstAircraft() *crosswind.AircraftLimits {
	return &crosswind.AircraftLimits{MaxDemonstratedCrosswindKt: 17.0}
}

func aqTstAircraft() *crosswind.AircraftLimits {
	return &crosswind.AircraftLimits{MaxDemonstratedCrosswindKt: 15.0}
}

func TestEvaluate_ExactBoundaryAndRounding(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)

	t.Run("subcase A 08016KT raw below red display rounds up to 14", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(80), SpeedKt: f64Ptr(16),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "14R", res.ChosenDesignator)
		assert.InDelta(t, 13.8480, res.Components.SteadyCrosswindKt, 0.001)
		assert.Equal(t, "L", res.Components.CrosswindSide)
		assert.Equal(t, 14, res.Components.CrosswindDisplayKt)
		assert.InDelta(t, 8.0145, res.Components.SteadyHeadwindKt, 0.001)
		assert.Equal(t, 8, res.Components.HeadwindDisplayKt)
		assert.Equal(t, crosswind.RatingAmber, res.Crosswind.Rating)
		assert.Equal(t, crosswind.BasisPersonal, res.Crosswind.Basis)
		assert.Equal(t, crosswind.RatingAmber, res.SurfaceWind.Rating)
	})

	t.Run("subcase B 05014KT off-cardinal 14R amber beats 14L red", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50), SpeedKt: f64Ptr(14),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "14R", res.ChosenDesignator)
		assert.InDelta(t, 13.999992, res.Components.SteadyCrosswindKt, 1e-5)
		assert.Equal(t, 14, res.Components.CrosswindDisplayKt)
		assert.Equal(t, 0, res.Components.HeadwindDisplayKt)
		assert.Equal(t, crosswind.RatingAmber, res.Crosswind.Rating)
	})

	t.Run("subcase C 21015KT yields red aircraft", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(210), SpeedKt: f64Ptr(15),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "14R", res.ChosenDesignator)
		assert.InDelta(t, 14.1008, res.Components.SteadyCrosswindKt, 0.001)
		assert.Equal(t, "R", res.Components.CrosswindSide)
		assert.Equal(t, 15, res.Components.CrosswindDisplayKt)
		assert.Equal(t, 5, res.Components.HeadwindDisplayKt)
		assert.Equal(t, crosswind.RatingRed, res.Crosswind.Rating)
		assert.Equal(t, crosswind.BasisAircraft, res.Crosswind.Basis)
	})
}

func TestEvaluate_SteadyWithinGustBeyondRed(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)

	t.Run("subcase A 18015G24KT purple judgement exceeds red", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(180), SpeedKt: f64Ptr(15), GustKt: f64Ptr(24),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "14R", res.ChosenDesignator)
		assert.InDelta(t, 9.6538, res.Components.SteadyCrosswindKt, 0.001)
		assert.Equal(t, 10, res.Components.CrosswindDisplayKt)
		assert.Equal(t, 11, res.Components.HeadwindDisplayKt)
		require.NotNil(t, res.Components.GustCrosswindKt)
		assert.InDelta(t, 15.4461, *res.Components.GustCrosswindKt, 0.001)
		assert.Equal(t, 16, *res.Components.GustCrosswindDisplayKt)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, res.Crosswind.SubType)
		assert.True(t, res.Crosswind.ExceedsRed)
		assert.Equal(t, crosswind.RatingAmber, res.SurfaceWind.Rating)
		assert.Equal(t, crosswind.RatingGreen, res.GustSpread.Rating)
	})

	t.Run("subcase B 17015G28KT exact sin(30) snapping and tie-breaker", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(170), SpeedKt: f64Ptr(15), GustKt: f64Ptr(28),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "14R", res.ChosenDesignator)
		assert.InDelta(t, 7.5136, res.Components.SteadyCrosswindKt, 0.001)
		assert.Equal(t, 8, res.Components.CrosswindDisplayKt)
		assert.Equal(t, 12, res.Components.HeadwindDisplayKt)
		require.NotNil(t, res.Components.GustCrosswindKt)
		assert.InDelta(t, 14.0254, *res.Components.GustCrosswindKt, 0.001)
		assert.Equal(t, 15, *res.Components.GustCrosswindDisplayKt)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, res.Crosswind.SubType)
		assert.True(t, res.Crosswind.ExceedsRed)
		assert.Equal(t, crosswind.RatingRed, res.SurfaceWind.Rating)
		assert.Equal(t, crosswind.RatingAmber, res.GustSpread.Rating)

		// verify 14L also got exact 14.0 kt and purple judgement exceeds_red
		for _, ev := range res.RunwayEvaluations {
			if ev.Runway.Designator == "14L" {
				require.NotNil(t, ev.Components.GustCrosswindKt)
				assert.InDelta(t, 14.0, *ev.Components.GustCrosswindKt, 1e-12)
				assert.Equal(t, crosswind.RatingPurple, ev.Crosswind.Rating)
				assert.True(t, ev.Crosswind.ExceedsRed)
			}
		}
	})
}

func TestEvaluate_EstimatedHeadingSweepAndNote(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)

	lza2Runways := []crosswind.Runway{
		{
			Designator: "15L", Status: "open", Usage: "normal",
			TrueHeading: f64Ptr(152.0), HeadingSource: "estimated", LengthM: 600, Surface: "Asphalt",
			HasDeclaredDistances: true,
		},
		{
			Designator: "33R", Status: "open", Usage: "normal",
			TrueHeading: f64Ptr(332.0), HeadingSource: "estimated", LengthM: 600, Surface: "Asphalt",
			HasDeclaredDistances: true,
		},
		{
			Designator: "15R", Status: "open", Usage: "normal",
			TrueHeading: f64Ptr(152.0), HeadingSource: "estimated", LengthM: 600, Surface: "Grass",
			HasDeclaredDistances: true,
		},
		{
			Designator: "33L", Status: "open", Usage: "normal",
			TrueHeading: f64Ptr(332.0), HeadingSource: "estimated", LengthM: 600, Surface: "Grass",
			HasDeclaredDistances: true,
		},
	}

	res, err := crosswind.Evaluate(crosswind.EvalInput{
		AerodromeICAO: "LZA2",
		Runways:       lza2Runways,
		WindCases: []crosswind.WindInput{{
			StationICAO: "LZZ9", StationCategory: crosswind.StationCategoryDistantProxy,
			SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(207), SpeedKt: f64Ptr(14),
		}},
		Aircraft: aqTstAircraft(),
		Fixed:    fixed,
		Personal: personal,
	})
	require.NoError(t, err)

	assert.Equal(t, "15L", res.ChosenDesignator)
	assert.InDelta(t, 12.3613, res.Components.SteadyCrosswindKt, 0.001)
	assert.Equal(t, 13, res.Components.CrosswindDisplayKt)
	assert.InDelta(t, 6.5726, res.Components.SteadyHeadwindKt, 0.001)
	assert.Equal(t, 6, res.Components.HeadwindDisplayKt)
	assert.Equal(t, crosswind.RatingRed, res.Crosswind.Rating)
	assert.Equal(t, crosswind.BasisAircraft, res.Crosswind.Basis)
	require.NotEmpty(t, res.Notes)
	assert.Equal(t, crosswind.NoteIDEstimatedHeading, res.Notes[0].NoteID)
	assert.Equal(t, "estimated_runway_heading", res.Notes[0].NoteID)
	assert.Contains(t, res.Notes[0].Reason, "152 deg T (+/-7 deg band)")

	// estimated 07/25 (075/255 deg T +/- 7 deg) with 160/12KT hits 70 deg T = 12.00 kt RED for AQ-TST
	lza6Runways := []crosswind.Runway{
		{
			Designator: "07", Status: "open", Usage: "normal",
			TrueHeading: f64Ptr(75.0), HeadingSource: "estimated", LengthM: 750, Surface: "Asphalt",
		},
		{
			Designator: "25", Status: "open", Usage: "normal",
			TrueHeading: f64Ptr(255.0), HeadingSource: "estimated", LengthM: 750, Surface: "Asphalt",
		},
	}
	resEst, err := crosswind.Evaluate(crosswind.EvalInput{
		AerodromeICAO: "LZA6",
		Runways:       lza6Runways,
		WindCases: []crosswind.WindInput{{
			StationICAO: "LZA6", StationCategory: crosswind.StationCategoryOwn,
			SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(160), SpeedKt: f64Ptr(12),
		}},
		Aircraft: aqTstAircraft(),
		Fixed:    fixed,
		Personal: personal,
	})
	require.NoError(t, err)
	assert.InDelta(t, 12.0, resEst.Components.SteadyCrosswindKt, 1e-9)
	assert.Equal(t, crosswind.RatingRed, resEst.Crosswind.Rating)
	assert.Equal(t, crosswind.BasisAircraft, resEst.Crosswind.Basis)
	require.NotEmpty(t, resEst.Notes)
}

func TestEvaluate_ClosedAndGliderExclusion(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)

	t.Run("closed runway excluded", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(90), SpeedKt: f64Ptr(18),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "14R", res.ChosenDesignator)
		assert.InDelta(t, 13.7767, res.Components.SteadyCrosswindKt, 0.001)
		assert.Equal(t, 14, res.Components.CrosswindDisplayKt)
		assert.Equal(t, 11, res.Components.HeadwindDisplayKt)
		assert.Equal(t, crosswind.RatingAmber, res.Crosswind.Rating)
		assert.Equal(t, crosswind.RatingAmber, res.SurfaceWind.Rating)
	})

	t.Run("glider strip excluded on duplicate designator", func(t *testing.T) {
		t.Parallel()
		lza3Runways := []crosswind.Runway{
			{
				Designator: "11", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(112.0), HeadingSource: "estimated", LengthM: 850, Surface: "Asphalt",
			},
			{
				Designator: "29", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(292.0), HeadingSource: "estimated", LengthM: 850, Surface: "Asphalt",
			},
			{
				Designator: "11", Status: "open", Usage: "glider_only",
				TrueHeading: f64Ptr(112.0), HeadingSource: "estimated", LengthM: 300, Surface: "Grass",
			},
			{
				Designator: "29", Status: "open", Usage: "glider_only",
				TrueHeading: f64Ptr(292.0), HeadingSource: "estimated", LengthM: 300, Surface: "Grass",
			},
		}
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA3",
			Runways:       lza3Runways,
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA3", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(107), SpeedKt: f64Ptr(10),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "11", res.ChosenDesignator)
		assert.Len(t, res.RunwayEvaluations, 2)
		assert.InDelta(t, 2.0791, res.Components.SteadyCrosswindKt, 0.001)
		assert.Equal(t, 3, res.Components.CrosswindDisplayKt)
		assert.Equal(t, 9, res.Components.HeadwindDisplayKt)
		assert.Equal(t, crosswind.RatingGreen, res.Crosswind.Rating)
		require.NotEmpty(t, res.Notes)
		assert.Equal(t, crosswind.NoteIDEstimatedHeading, res.Notes[0].NoteID)
	})
}

func TestEvaluate_VariableArcCrossingPerpendicular(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	res, err := crosswind.Evaluate(crosswind.EvalInput{
		AerodromeICAO: "LZA1",
		Runways:       lza1Runways(),
		WindCases: []crosswind.WindInput{{
			StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
			SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(20),
			VarFromDeg: f64Ptr(360), VarToDeg: f64Ptr(80), SpeedKt: f64Ptr(14),
		}},
		Aircraft: paTstAircraft(),
		Fixed:    fixedFromRules(r),
		Personal: personalFromRules(r),
	})
	require.NoError(t, err)

	assert.Equal(t, "32L", res.ChosenDesignator)
	assert.InDelta(t, 14.0, res.Components.SteadyCrosswindKt, 1e-6)
	assert.InDelta(t, 7.0127, res.Components.SteadyTailwindKt, 0.001)
	assert.Equal(t, crosswind.RatingRed, res.Crosswind.Rating)
	assert.Equal(t, crosswind.BasisAircraft, res.Crosswind.Basis)
	assert.Equal(t, crosswind.RatingAmber, res.Tailwind.Rating)
}

func TestEvaluate_TieBreaker(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)

	t.Run("VRB05KT declared distances paved longest lexical", func(t *testing.T) {
		t.Parallel()
		lza4Runways := []crosswind.Runway{
			{
				Designator: "06L", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(65.0), HeadingSource: "published", LengthM: 1200, Surface: "Bitumen",
				HasDeclaredDistances: true,
			},
			{
				Designator: "24R", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(245.0), HeadingSource: "published", LengthM: 1200, Surface: "Bitumen",
				HasDeclaredDistances: true,
			},
			{
				Designator: "06C", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(65.0), HeadingSource: "published", LengthM: 950, Surface: "Grass",
				HasDeclaredDistances: false,
			},
			{
				Designator: "24C", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(245.0), HeadingSource: "published", LengthM: 950, Surface: "Grass",
				HasDeclaredDistances: false,
			},
			{
				Designator: "06R", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(65.0), HeadingSource: "published", LengthM: 800, Surface: "Grass",
				HasDeclaredDistances: true,
			},
			{
				Designator: "24L", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(245.0), HeadingSource: "published", LengthM: 800, Surface: "Grass",
				HasDeclaredDistances: true,
			},
		}

		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA4",
			Runways:       lza4Runways,
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA4", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsVariable: true, SpeedKt: f64Ptr(5),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "06L", res.ChosenDesignator)
		assert.Equal(t, crosswind.RatingGreen, res.Crosswind.Rating)
		assert.Equal(t, crosswind.RatingAmber, res.Tailwind.Rating)
		assert.Equal(t, "variable wind; assumed RWY 06L (worst-case all directions evaluated)", res.AssumedReason)
	})

	t.Run("within 1.0 kt picks paved 32L over grass 32R", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(320), SpeedKt: f64Ptr(6),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "32L", res.ChosenDesignator)
		assert.InDelta(t, 0.0063, res.Components.SteadyCrosswindKt, 0.001)
		assert.Equal(t, 1, res.Components.CrosswindDisplayKt)
		assert.Equal(t, crosswind.RatingGreen, res.Crosswind.Rating)
	})
}

func TestEvaluate_NoAircraftAndTailwindGustAndPersonalCannotWeakenRed(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)

	t.Run("no aircraft registration quick check", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(180), SpeedKt: f64Ptr(15), GustKt: f64Ptr(24),
			}},
			Aircraft: nil,
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "14R", res.ChosenDesignator)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, res.Crosswind.SubType)
		assert.False(t, res.Crosswind.ExceedsRed)
		assert.Equal(t, crosswind.RatingAmber, res.SurfaceWind.Rating)
		assert.Equal(t, crosswind.RatingGreen, res.GustSpread.Rating)
		require.NotEmpty(t, res.NotChecked)
		assert.Equal(t, "aircraft crosswind limit", res.NotChecked[0].Item)
		assert.Equal(t, "not_provided", res.NotChecked[0].Reason)

		// calm wind with no aircraft must degrade green crosswind to purple incomplete
		calmRes, calmErr := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsCalm: true, SpeedKt: f64Ptr(0),
			}},
			Aircraft: nil,
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, calmErr)
		assert.Equal(t, crosswind.RatingPurple, calmRes.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, calmRes.Crosswind.SubType)
	})

	t.Run("VRB04G12KT tailwind gust beyond red", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsVariable: true, SpeedKt: f64Ptr(4), GustKt: f64Ptr(12),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "14R", res.ChosenDesignator)
		assert.Equal(t, crosswind.RatingPurple, res.Tailwind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, res.Tailwind.SubType)
		assert.True(t, res.Tailwind.ExceedsRed)
		assert.Equal(t, crosswind.BasisSafety, res.Tailwind.Basis)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, res.Crosswind.SubType)
		assert.False(t, res.Crosswind.ExceedsRed)
		assert.Equal(t, crosswind.RatingGreen, res.SurfaceWind.Rating)
		assert.Equal(t, crosswind.RatingGreen, res.GustSpread.Rating)
	})

	t.Run("personal crosswind looser than aircraft red cannot weaken red", func(t *testing.T) {
		t.Parallel()
		loose := personal
		loose.CrosswindGreenMaxKt = 16.0

		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50), SpeedKt: f64Ptr(15),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: loose,
		})
		require.NoError(t, err)
		assert.Equal(t, "14R", res.ChosenDesignator)
		assert.InDelta(t, 14.999992, res.Components.SteadyCrosswindKt, 1e-5)
		assert.Equal(t, crosswind.RatingRed, res.Crosswind.Rating)
		assert.Equal(t, crosswind.BasisAircraft, res.Crosswind.Basis)
	})
}

func TestEvaluate_RulesSingleSourceOfTruthAndFailClosed(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	personal := personalFromRules(r)

	t.Run("missing fixed red limits return ErrInvalidLimits", func(t *testing.T) {
		t.Parallel()
		invalidFixedCases := []crosswind.FixedLimits{
			{},
			{TailwindRedKt: 0, SurfaceWindRedKt: 25, GustSpreadRedKt: 15, AircraftCrosswindRedMarginKt: 3},
			{TailwindRedKt: 10, SurfaceWindRedKt: 0, GustSpreadRedKt: 15, AircraftCrosswindRedMarginKt: 3},
			{TailwindRedKt: 10, SurfaceWindRedKt: 25, GustSpreadRedKt: 0, AircraftCrosswindRedMarginKt: 3},
			{TailwindRedKt: 10, SurfaceWindRedKt: 25, GustSpreadRedKt: 15, AircraftCrosswindRedMarginKt: 0},
		}
		for _, badFixed := range invalidFixedCases {
			_, err := crosswind.Evaluate(crosswind.EvalInput{
				AerodromeICAO: "LZA1",
				Runways:       lza1Runways(),
				WindCases: []crosswind.WindInput{{
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(320), SpeedKt: f64Ptr(6),
				}},
				Aircraft: paTstAircraft(),
				Fixed:    badFixed,
				Personal: personal,
			})
			require.Error(t, err)
			assert.ErrorIs(t, err, crosswind.ErrInvalidLimits)
		}
	})

	t.Run("changing rules crosswind margin and surface wind red limit flips ratings", func(t *testing.T) {
		t.Parallel()
		// 05021KT on RWY 14R gives ~21 kt crosswind (AMBER at 3 kt margin, RED at 5 kt margin with 20 kt limit)
		baseRes, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50), SpeedKt: f64Ptr(21),
			}},
			Aircraft: &crosswind.AircraftLimits{MaxDemonstratedCrosswindKt: 25.0},
			Fixed:    fixedFromRules(r),
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingAmber, baseRes.Crosswind.Rating)
		assert.Equal(t, crosswind.RatingAmber, baseRes.SurfaceWind.Rating)

		customYAML := customWindRulesYAML()
		customYAML = strings.Replace(
			customYAML,
			"aircraft_crosswind_red_margin_kt: 3.0",
			"aircraft_crosswind_red_margin_kt: 5.0",
			1,
		)
		customYAML = strings.Replace(customYAML, "red_limit: 25.0", "red_limit: 20.0", 1)
		strictRules, parseErr := rules.Parse([]byte(customYAML))
		require.NoError(t, parseErr)

		strictRes, strictErr := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50), SpeedKt: f64Ptr(21),
			}},
			Aircraft: &crosswind.AircraftLimits{MaxDemonstratedCrosswindKt: 25.0},
			Fixed:    fixedFromRules(strictRules),
			Personal: personalFromRules(strictRules),
		})
		require.NoError(t, strictErr)
		assert.Equal(t, crosswind.RatingRed, strictRes.Crosswind.Rating)
		assert.Equal(t, crosswind.RatingRed, strictRes.SurfaceWind.Rating)
	})
}

func TestEvaluate_PartlyUnknownWindForms(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)

	t.Run("unknown direction with known speed and gust sweeps worst direction to RED", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsVariable: true,
				SpeedKt: f64Ptr(35), GustKt: f64Ptr(48),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingRed, res.Crosswind.Rating)
		assert.Equal(t, crosswind.RatingRed, res.Tailwind.Rating)
		assert.Equal(t, crosswind.RatingRed, res.SurfaceWind.Rating)
		assert.Equal(t, crosswind.RatingAmber, res.GustSpread.Rating)
	})

	t.Run("unknown steady speed with strong gust 240//G48KT preserves gust hazards", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(240),
				SpeedKt: nil, GustKt: f64Ptr(48),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, res.Crosswind.SubType)
		assert.True(t, res.Crosswind.ExceedsRed)
		assert.NotContains(t, res.Crosswind.Reason, "steady 0 kt OK")
		assert.Contains(t, res.Crosswind.Reason, "steady unknown")
		assert.NotContains(t, res.Tailwind.Reason, "steady 0 kt OK")
		assert.Contains(t, res.Tailwind.Reason, "steady unknown")
		assert.Equal(t, crosswind.RatingRed, res.SurfaceWind.Rating)
		assert.Equal(t, crosswind.RatingPurple, res.GustSpread.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.GustSpread.SubType)
		require.NotNil(t, res.Components.GustCrosswindKt)
		assert.Greater(t, *res.Components.GustCrosswindKt, 40.0)
	})

	t.Run("unknown steady speed with variable direction /////G48KT flags both XW and TW gusts", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsVariable: true,
				SpeedKt: nil, GustKt: f64Ptr(48),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, res.Crosswind.SubType)
		assert.True(t, res.Crosswind.ExceedsRed)
		assert.Equal(t, crosswind.RatingPurple, res.Tailwind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, res.Tailwind.SubType)
		assert.True(t, res.Tailwind.ExceedsRed)
		assert.NotContains(t, res.Crosswind.Reason, "steady 0 kt OK")
		assert.Contains(t, res.Crosswind.Reason, "steady unknown")
		assert.NotContains(t, res.Tailwind.Reason, "steady 0 kt OK")
		assert.Contains(t, res.Tailwind.Reason, "steady unknown")
		assert.Equal(t, crosswind.RatingRed, res.SurfaceWind.Rating)
		assert.Equal(t, crosswind.RatingPurple, res.GustSpread.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.GustSpread.SubType)
	})

	t.Run("unknown steady speed with benign gust 320//G08KT caps green at purple incomplete", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(320),
				SpeedKt: nil, GustKt: f64Ptr(8),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.Crosswind.SubType)
		assert.NotContains(t, res.Crosswind.Reason, "steady 0 kt OK")
		assert.Contains(t, res.Crosswind.Reason, "steady unknown")
		assert.Equal(t, crosswind.RatingPurple, res.Tailwind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.Tailwind.SubType)
		assert.NotContains(t, res.Tailwind.Reason, "steady 0 kt OK")
		assert.Contains(t, res.Tailwind.Reason, "steady unknown")
		assert.Equal(t, crosswind.RatingPurple, res.SurfaceWind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.SurfaceWind.SubType)
		assert.Contains(t, res.SurfaceWind.Reason, "steady unknown")
		assert.Equal(t, crosswind.RatingPurple, res.GustSpread.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.GustSpread.SubType)
	})

	t.Run("unknown steady speed without gust 240//KT never claims steady 0 kt OK", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(240),
				SpeedKt: nil, GustKt: nil,
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingUnknown, res.Crosswind.Rating)
		assert.NotContains(t, res.Crosswind.Reason, "steady 0 kt OK")
		assert.NotContains(t, res.Tailwind.Reason, "steady 0 kt OK")
	})

	t.Run("unknown direction mild wind ///04KT caps green at purple incomplete", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsVariable: true, DirectionUnknown: true,
				SpeedKt: f64Ptr(4),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.Crosswind.SubType)
		assert.Equal(t, crosswind.RatingPurple, res.Tailwind.Rating)
		assert.Equal(t, crosswind.RatingPurple, res.SurfaceWind.Rating)
		assert.Equal(t, crosswind.RatingPurple, res.GustSpread.Rating)
	})

	t.Run("repeated variable wind 31014KT 040V220 290V320 sweeps every range and stays RED", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			varFrom  float64
			varTo    float64
			extraRng [][2]float64
		}{
			{name: "adverse first", varFrom: 40, varTo: 220, extraRng: [][2]float64{{290, 320}}},
			{name: "adverse second", varFrom: 290, varTo: 320, extraRng: [][2]float64{{40, 220}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				res, err := crosswind.Evaluate(crosswind.EvalInput{
					AerodromeICAO: "LZA1",
					Runways:       lza1Runways(),
					WindCases: []crosswind.WindInput{{
						StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
						SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(310),
						VarFromDeg: f64Ptr(tc.varFrom), VarToDeg: f64Ptr(tc.varTo),
						ExtraVarRanges: tc.extraRng, SpeedKt: f64Ptr(14),
					}},
					Aircraft: paTstAircraft(),
					Fixed:    fixed,
					Personal: personal,
				})
				require.NoError(t, err)
				assert.Equal(t, crosswind.RatingRed, res.Crosswind.Rating)
				assert.InDelta(t, 14.0, res.Components.SteadyCrosswindKt, 1e-9)
			})
		}
	})

	t.Run("contradictory repeated wind 31006G24KT 31022KT retains RED 18 kt gust spread", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{
				{
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(310),
					SpeedKt: f64Ptr(6), GustKt: f64Ptr(24),
				},
				{
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(310),
					SpeedKt: f64Ptr(22),
				},
			},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingRed, res.GustSpread.Rating)
		assert.InDelta(t, 18.0, res.GoverningGustSpreadKt, 1e-9)
		assert.Equal(t, crosswind.RatingAmber, res.SurfaceWind.Rating)
		assert.InDelta(t, 24.0, res.GoverningSurfaceWindKt, 1e-9)
	})
}

func TestEvaluate_DegradedAndEdgeCases(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)

	t.Run("unverified aircraft caps green and flags amber incomplete", func(t *testing.T) {
		t.Parallel()
		ac := &crosswind.AircraftLimits{MaxDemonstratedCrosswindKt: 17.0, Unverified: true}
		greenRes, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(320), SpeedKt: f64Ptr(6),
			}},
			Aircraft: ac,
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, greenRes.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, greenRes.Crosswind.SubType)

		amberRes, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50), SpeedKt: f64Ptr(11),
			}},
			Aircraft: ac,
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingAmber, amberRes.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, amberRes.Crosswind.SubType)
	})

	t.Run("distant proxy only caps green to purple incomplete", func(t *testing.T) {
		t.Parallel()
		stale := time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC)
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA2",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZZ9", StationCategory: crosswind.StationCategoryDistantProxy,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(320), SpeedKt: f64Ptr(6),
				StaleAt: &stale,
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.Crosswind.SubType)
		require.NotNil(t, res.StaleAt)
		assert.Equal(t, stale, *res.StaleAt)
	})

	t.Run("zero eligible runways or NaN inputs return unknown", func(t *testing.T) {
		t.Parallel()
		noRwy, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA5",
			Runways: []crosswind.Runway{{
				Designator: "07", Status: "closed_permanently", Usage: "normal",
				TrueHeading: f64Ptr(75), HeadingSource: "estimated",
			}},
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA5", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(75), SpeedKt: f64Ptr(5),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingUnknown, noRwy.Crosswind.Rating)
		assert.Equal(t, crosswind.RatingUnknown, noRwy.Tailwind.Rating)

		nanWind, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(75), SpeedKt: f64Ptr(math.NaN()),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingUnknown, nanWind.Crosswind.Rating)
		assert.Equal(t, crosswind.RatingUnknown, nanWind.SurfaceWind.Rating)
	})

	t.Run("merge lets purple judgement exceeds_red beat amber", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{
				{
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50), SpeedKt: f64Ptr(12),
				},
				{
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceTafPrevailing, DirTrueDeg: f64Ptr(180),
					SpeedKt: f64Ptr(15), GustKt: f64Ptr(24),
				},
			},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, res.Crosswind.SubType)
		assert.True(t, res.Crosswind.ExceedsRed)
	})

	t.Run("zero steady speed with gusts evaluates gust components", func(t *testing.T) {
		t.Parallel()
		resDir, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(230),
				SpeedKt: f64Ptr(0), GustKt: f64Ptr(20),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.InDelta(t, 0.0, resDir.Components.SteadyCrosswindKt, 1e-9)
		require.NotNil(t, resDir.Components.GustCrosswindKt)
		assert.Greater(t, *resDir.Components.GustCrosswindKt, 19.0)
		assert.Equal(t, crosswind.RatingPurple, resDir.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, resDir.Crosswind.SubType)
		assert.True(t, resDir.Crosswind.ExceedsRed)
		assert.NotContains(t, resDir.AssumedReason, "calm wind")

		resVrb, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsVariable: true,
				SpeedKt: f64Ptr(0), GustKt: f64Ptr(20),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		require.NotNil(t, resVrb.Components.GustCrosswindKt)
		assert.InDelta(t, 20.0, *resVrb.Components.GustCrosswindKt, 1e-9)
		require.NotNil(t, resVrb.Components.GustTailwindKt)
		assert.InDelta(t, 20.0, *resVrb.Components.GustTailwindKt, 1e-9)
		assert.Equal(t, crosswind.RatingPurple, resVrb.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, resVrb.Crosswind.SubType)
		assert.True(t, resVrb.Tailwind.ExceedsRed)
	})

	t.Run("partial wind outage caps green checks and preserves worse ratings", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{
				{
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(320), SpeedKt: f64Ptr(6),
				},
				{
					StationICAO: "LZA2", StationCategory: crosswind.StationCategoryReference,
					SourceKind: crosswind.SourceMetar, SpeedKt: nil,
				},
			},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.Crosswind.SubType)
		assert.Equal(t, crosswind.RatingPurple, res.Tailwind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.Tailwind.SubType)
		assert.Equal(t, crosswind.RatingPurple, res.SurfaceWind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.SurfaceWind.SubType)
		assert.Equal(t, crosswind.RatingPurple, res.GustSpread.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.GustSpread.SubType)

		resWorse, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{
				{
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(180),
					SpeedKt: f64Ptr(15), GustKt: f64Ptr(24),
				},
				{
					StationICAO: "LZA2", StationCategory: crosswind.StationCategoryReference,
					SourceKind: crosswind.SourceMetar, SpeedKt: nil,
				},
			},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, resWorse.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, resWorse.Crosswind.SubType)
		assert.Equal(t, crosswind.RatingAmber, resWorse.SurfaceWind.Rating)
		assert.Equal(t, crosswind.RatingPurple, resWorse.GustSpread.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, resWorse.GustSpread.SubType)
	})

	t.Run("unverified aircraft preserves incomplete subtype after window modifier downgrade", func(t *testing.T) {
		t.Parallel()
		ac := &crosswind.AircraftLimits{MaxDemonstratedCrosswindKt: 17.0, Unverified: true}
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceTafProb, DirTrueDeg: f64Ptr(210), SpeedKt: f64Ptr(18),
			}},
			Aircraft: ac,
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingAmber, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeIncomplete, res.Crosswind.SubType)
	})

	t.Run("governing values and wind input tracked independently per check", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{
				{
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50), SpeedKt: f64Ptr(15),
				},
				{
					StationICAO: "LZA2", StationCategory: crosswind.StationCategoryReference,
					SourceKind: crosswind.SourceTafTempoCore, DirTrueDeg: f64Ptr(320),
					SpeedKt: f64Ptr(14), GustKt: f64Ptr(28),
				},
				{
					StationICAO: "LZA3", StationCategory: crosswind.StationCategoryReference,
					SourceKind: crosswind.SourceTafPrevailing, IsVariable: true, SpeedKt: f64Ptr(7),
				},
			},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)

		assert.Equal(t, crosswind.RatingRed, res.Crosswind.Rating)
		assert.Equal(t, "LZA1", res.Crosswind.StationICAO)
		require.NotNil(t, res.GoverningWind)
		assert.Equal(t, "LZA1", res.GoverningWind.StationICAO)
		assert.InDelta(t, 15.0, *res.GoverningWind.SpeedKt, 1e-9)

		assert.Equal(t, crosswind.RatingRed, res.SurfaceWind.Rating)
		assert.Equal(t, "LZA2", res.SurfaceWind.StationICAO)
		assert.InDelta(t, 28.0, res.GoverningSurfaceWindKt, 1e-9)
		assert.InDelta(t, 28.0, res.SurfaceWind.ValueKt, 1e-9)

		assert.Equal(t, crosswind.RatingAmber, res.GustSpread.Rating)
		assert.Equal(t, "LZA2", res.GustSpread.StationICAO)
		assert.InDelta(t, 14.0, res.GoverningGustSpreadKt, 1e-9)
		assert.InDelta(t, 14.0, res.GustSpread.ValueKt, 1e-9)

		assert.Equal(t, crosswind.RatingAmber, res.Tailwind.Rating)
		assert.Equal(t, "LZA3", res.Tailwind.StationICAO)
		assert.InDelta(t, 7.0, res.GoverningTailwindComponents.SteadyTailwindKt, 1e-9)
		assert.Equal(t, 7, res.GoverningTailwindComponents.TailwindDisplayKt)
		assert.Equal(t, "14R", res.GoverningTailwindDesignator)
		assert.InDelta(t, 7.0, res.Tailwind.ValueKt, 1e-9)
	})

	t.Run("zero personal tailwind minimum honored without defaulting to 5 kt", func(t *testing.T) {
		t.Parallel()
		zeroTW := personal
		zeroTW.TailwindGreenMaxKt = 0

		resPos, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsVariable: true, SpeedKt: f64Ptr(2),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: zeroTW,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingAmber, resPos.Tailwind.Rating)
		assert.Equal(t, crosswind.BasisPersonal, resPos.Tailwind.Basis)

		resZero, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(320), SpeedKt: f64Ptr(6),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: zeroTW,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingGreen, resZero.Tailwind.Rating)
	})
}

func TestEvaluate_SteadyExceedsPersonalAndGustExceedsRed(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)

	t.Run("crosswind steady above personal and gust above red yields amber exceeds_red", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50),
				SpeedKt: f64Ptr(11), GustKt: f64Ptr(18),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingAmber, res.Crosswind.Rating)
		assert.Empty(t, res.Crosswind.SubType)
		assert.Equal(t, crosswind.BasisPersonal, res.Crosswind.Basis)
		assert.True(t, res.Crosswind.ExceedsRed)
		assert.NotContains(t, res.Crosswind.Reason, "OK")
		assert.Contains(t, res.Crosswind.Reason, "personal limit")
		assert.Contains(t, res.Crosswind.Reason, "RED limit")
	})

	t.Run("tailwind steady above personal and gust above red yields amber exceeds_red", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsVariable: true,
				SpeedKt: f64Ptr(6), GustKt: f64Ptr(11),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingAmber, res.Tailwind.Rating)
		assert.Empty(t, res.Tailwind.SubType)
		assert.Equal(t, crosswind.BasisPersonal, res.Tailwind.Basis)
		assert.True(t, res.Tailwind.ExceedsRed)
		assert.NotContains(t, res.Tailwind.Reason, "OK")
		assert.Contains(t, res.Tailwind.Reason, "personal limit")
		assert.Contains(t, res.Tailwind.Reason, "RED limit")
	})

	t.Run("steady within personal and gust above red stays purple judgement exceeds_red", func(t *testing.T) {
		t.Parallel()
		xwRes, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50),
				SpeedKt: f64Ptr(9), GustKt: f64Ptr(18),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, xwRes.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, xwRes.Crosswind.SubType)
		assert.Equal(t, crosswind.BasisAircraft, xwRes.Crosswind.Basis)
		assert.True(t, xwRes.Crosswind.ExceedsRed)

		twRes, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsVariable: true,
				SpeedKt: f64Ptr(4), GustKt: f64Ptr(11),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingPurple, twRes.Tailwind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, twRes.Tailwind.SubType)
		assert.Equal(t, crosswind.BasisSafety, twRes.Tailwind.Basis)
		assert.True(t, twRes.Tailwind.ExceedsRed)
	})
}

func TestEvaluate_VarArcIncludesReportedDirection(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)
	rwy1331 := []crosswind.Runway{
		{
			Designator: "13", Status: crosswind.RunwayStatusOpen, Usage: crosswind.RunwayUsageNormal,
			TrueHeading: f64Ptr(130), HeadingSource: crosswind.HeadingSourcePublished,
			LengthM: 1100, Surface: "Asphalt", HasDeclaredDistances: true,
		},
		{
			Designator: "31", Status: crosswind.RunwayStatusOpen, Usage: crosswind.RunwayUsageNormal,
			TrueHeading: f64Ptr(310), HeadingSource: crosswind.HeadingSourcePublished,
			LengthM: 1100, Surface: "Asphalt", HasDeclaredDistances: true,
		},
	}

	res, err := crosswind.Evaluate(crosswind.EvalInput{
		AerodromeICAO: "LZA1",
		Runways:       rwy1331,
		WindCases: []crosswind.WindInput{{
			StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
			SourceKind: crosswind.SourceMetar,
			DirTrueDeg: f64Ptr(130), VarFromDeg: f64Ptr(300), VarToDeg: f64Ptr(320),
			SpeedKt: f64Ptr(12),
		}},
		Aircraft: paTstAircraft(),
		Fixed:    fixed,
		Personal: personal,
	})
	require.NoError(t, err)
	assert.Equal(t, crosswind.RatingRed, res.Tailwind.Rating)
	assert.InDelta(t, 12.0, res.GoverningTailwindComponents.SteadyTailwindKt, 1e-6)
}

func TestEvaluate_ConflictingReadingsRatedPerRunwayBeforeSelection(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)
	rwy1331 := []crosswind.Runway{
		{
			Designator: "13", Status: crosswind.RunwayStatusOpen, Usage: crosswind.RunwayUsageNormal,
			TrueHeading: f64Ptr(130), HeadingSource: crosswind.HeadingSourcePublished,
			LengthM: 1100, Surface: "Asphalt", HasDeclaredDistances: true,
		},
		{
			Designator: "31", Status: crosswind.RunwayStatusOpen, Usage: crosswind.RunwayUsageNormal,
			TrueHeading: f64Ptr(310), HeadingSource: crosswind.HeadingSourcePublished,
			LengthM: 1100, Surface: "Asphalt", HasDeclaredDistances: true,
		},
	}

	// Conflicting 31022KT and 13012KT in one group: neither RWY 13 nor RWY 31 avoids tailwind RED.
	res, err := crosswind.Evaluate(crosswind.EvalInput{
		AerodromeICAO: "LZA1",
		Runways:       rwy1331,
		WindCases: []crosswind.WindInput{{
			StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
			SourceKind: crosswind.SourceMetar,
			DirTrueDeg: f64Ptr(310), SpeedKt: f64Ptr(22),
			ConflictingReadings: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar,
				DirTrueDeg: f64Ptr(130), SpeedKt: f64Ptr(12),
			}},
		}},
		Aircraft: paTstAircraft(),
		Fixed:    fixed,
		Personal: personal,
	})
	require.NoError(t, err)
	assert.Equal(t, crosswind.RatingRed, res.Tailwind.Rating)
}

func TestEvaluate_UnifiedJudgementRanking(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)

	t.Run("golden 1 merging: PURPLE judgement (exceeds_red=false) vs AMBER -> AMBER wins", func(t *testing.T) {
		t.Parallel()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{
				{
					// RWY 14R/32L (140/320): wind 190 deg (50 deg off) 11.5G13.5 -> steady 8.81, gust 10.34 -> PURPLE judgement (exceeds_red=false)
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(190),
					SpeedKt: f64Ptr(11.5), GustKt: f64Ptr(13.5),
				},
				{
					// RWY 14R/32L: wind 050 deg (90 deg off) 12 kt -> steady 12.0 -> AMBER (exceeds_red=false)
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceTafPrevailing, DirTrueDeg: f64Ptr(50),
					SpeedKt: f64Ptr(12),
				},
			},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, crosswind.RatingAmber, res.Crosswind.Rating)
		assert.False(t, res.Crosswind.ExceedsRed)
	})

	t.Run("golden 1 runway selection: PURPLE judgement (exceeds_red=false) preferred over AMBER", func(t *testing.T) {
		t.Parallel()
		runways := []crosswind.Runway{
			{
				Designator: "05", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(50), HeadingSource: "published", LengthM: 1200, Surface: "Asphalt",
			},
			{
				Designator: "09", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(90), HeadingSource: "published", LengthM: 1200, Surface: "Asphalt",
			},
		}
		// Wind 140 deg 11.5G13.5:
		// RWY 05 (90 deg): steady XW 11.5 kt, gust 13.5 kt -> AMBER (exceeds_red=false)
		// RWY 09 (50 deg): steady XW 8.81 kt, gust 10.34 kt -> PURPLE judgement (exceeds_red=false)
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       runways,
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(140),
				SpeedKt: f64Ptr(11.5), GustKt: f64Ptr(13.5),
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		assert.Equal(t, "09", res.ChosenDesignator)
		assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
		assert.Equal(t, crosswind.SubTypeJudgement, res.Crosswind.SubType)
		assert.False(t, res.Crosswind.ExceedsRed)
	})

	t.Run(
		"golden 2 merging: AMBER vs PURPLE judgement (exceeds_red=true) -> PURPLE judgement wins",
		func(t *testing.T) {
			t.Parallel()
			res, err := crosswind.Evaluate(crosswind.EvalInput{
				AerodromeICAO: "LZA1",
				Runways:       lza1Runways(),
				WindCases: []crosswind.WindInput{
					{
						// RWY 14R/32L: 050 deg 12 kt -> AMBER (exceeds_red=false)
						StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
						SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50),
						SpeedKt: f64Ptr(12),
					},
					{
						// RWY 14R/32L: 180 deg 15G24 -> steady 9.64, gust 15.43 >= 14 -> PURPLE judgement (exceeds_red=true)
						StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
						SourceKind: crosswind.SourceTafPrevailing, DirTrueDeg: f64Ptr(180),
						SpeedKt: f64Ptr(15), GustKt: f64Ptr(24),
					},
				},
				Aircraft: paTstAircraft(),
				Fixed:    fixed,
				Personal: personal,
			})
			require.NoError(t, err)
			assert.Equal(t, crosswind.RatingPurple, res.Crosswind.Rating)
			assert.Equal(t, crosswind.SubTypeJudgement, res.Crosswind.SubType)
			assert.True(t, res.Crosswind.ExceedsRed)
		},
	)

	t.Run("golden 2 runway selection: AMBER preferred over PURPLE judgement (exceeds_red=true)", func(t *testing.T) {
		t.Parallel()
		runways := []crosswind.Runway{
			{
				Designator: "09", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(90), HeadingSource: "published", LengthM: 1200, Surface: "Asphalt",
			},
			{
				Designator: "36", Status: "open", Usage: "normal",
				TrueHeading: f64Ptr(360), HeadingSource: "published", LengthM: 1200, Surface: "Asphalt",
			},
		}
		lightAc := &crosswind.AircraftLimits{MaxDemonstratedCrosswindKt: 12.0} // RED XW = 9.0 kt
		lightPersonal := personal
		lightPersonal.CrosswindGreenMaxKt = 8.0
		// Wind 270 deg 7.5G9.5:
		// RWY 09 (180 deg): XW 0 (GREEN), TW steady 7.5 / gust 9.5 -> AMBER (exceeds_red=false)
		// RWY 36 (90 deg): TW 0 (GREEN), XW steady 7.5 (<8) / gust 9.5 (>=9) -> PURPLE judgement (exceeds_red=true)
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       runways,
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(270),
				SpeedKt: f64Ptr(7.5), GustKt: f64Ptr(9.5),
			}},
			Aircraft: lightAc,
			Fixed:    fixed,
			Personal: lightPersonal,
		})
		require.NoError(t, err)
		assert.Equal(t, "09", res.ChosenDesignator)
		assert.Equal(t, crosswind.RatingGreen, res.Crosswind.Rating)
		assert.Equal(t, crosswind.RatingAmber, res.Tailwind.Rating)
		assert.False(t, res.Tailwind.ExceedsRed)
	})

	t.Run(
		"merging AMBER (exceeds_red=true) with PURPLE judgement (exceeds_red=true) keeps AMBER (exceeds_red=true)",
		func(t *testing.T) {
			t.Parallel()
			res, err := crosswind.Evaluate(crosswind.EvalInput{
				AerodromeICAO: "LZA1",
				Runways:       lza1Runways(),
				WindCases: []crosswind.WindInput{
					{
						// RWY 14R/32L: 050 deg 12G16 -> steady 12 (AMBER), gust 16 >= 14 (exceeds_red=true)
						StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
						SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(50),
						SpeedKt: f64Ptr(12), GustKt: f64Ptr(16),
					},
					{
						// RWY 14R/32L: 180 deg 15G24 -> PURPLE judgement (exceeds_red=true)
						StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
						SourceKind: crosswind.SourceTafPrevailing, DirTrueDeg: f64Ptr(180),
						SpeedKt: f64Ptr(15), GustKt: f64Ptr(24),
					},
				},
				Aircraft: paTstAircraft(),
				Fixed:    fixed,
				Personal: personal,
			})
			require.NoError(t, err)
			assert.Equal(t, crosswind.RatingAmber, res.Crosswind.Rating)
			assert.True(t, res.Crosswind.ExceedsRed)
		},
	)
}

func customWindRulesYAML() string {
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
  taf_publication_delay_min: 50
  shortly_after_window_min: 30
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

func TestEvaluate_WindVariationWithoutSpanIsAFullCircle(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	for name, tc := range map[string]struct {
		direction, from, to float64
	}{
		"000V360 along the runway": {320, 0, 360},
		"360V360":                  {320, 360, 360},
		"one direction twice":      {320, 320, 320},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res, err := crosswind.Evaluate(crosswind.EvalInput{
				AerodromeICAO: "LZA1",
				Runways:       lza1Runways(),
				WindCases: []crosswind.WindInput{{
					StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
					SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(tc.direction), SpeedKt: f64Ptr(12),
					VarFromDeg: f64Ptr(tc.from), VarToDeg: f64Ptr(tc.to),
				}},
				Aircraft: paTstAircraft(),
				Fixed:    fixedFromRules(r),
				Personal: personalFromRules(r),
			})
			require.NoError(t, err, name)
			assert.InDelta(t, 12.0, res.Components.SteadyCrosswindKt, 0.001, name)
			assert.InDelta(t, 12.0, res.Components.SteadyTailwindKt, 0.001, name)
		})
	}
}

func TestEvaluate_ARunwayEndShowsItsWorstRatingAcrossAllWinds(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	runway := func(designator string, heading float64) crosswind.Runway {
		return crosswind.Runway{
			Designator: designator, Status: "open", Usage: "normal", TrueHeading: f64Ptr(heading),
			HeadingSource: "published", LengthM: 800, Surface: "Grass",
		}
	}
	// the strong wind is across runway 36/18 and along runway 27/09
	strong := crosswind.WindInput{
		StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
		SourceKind: crosswind.SourceTafPrevailing, DirTrueDeg: f64Ptr(270), SpeedKt: f64Ptr(25),
	}
	// the light variable wind makes the chosen runway worse than the strong one does
	light := crosswind.WindInput{
		StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
		SourceKind: crosswind.SourceMetar, IsVariable: true, SpeedKt: f64Ptr(5),
	}
	for name, winds := range map[string][]crosswind.WindInput{
		"strong first":       {strong, light},
		"light first":        {light, strong},
		"between light ones": {light, strong, light},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res, err := crosswind.Evaluate(crosswind.EvalInput{
				AerodromeICAO: "LZA1",
				Runways:       []crosswind.Runway{runway("36", 360), runway("27", 270)},
				WindCases:     winds,
				Aircraft:      paTstAircraft(),
				Fixed:         fixedFromRules(r),
				Personal:      personalFromRules(r),
			})
			require.NoError(t, err)

			assert.Equal(t, "27", res.ChosenDesignator, name)
			ends := map[string]crosswind.RunwayEvaluation{}
			for _, end := range res.RunwayEvaluations {
				ends[end.Runway.Designator] = end
			}
			assert.Equal(t, crosswind.RatingRed, ends["36"].Crosswind.Rating, name)
			assert.InDelta(t, 25, ends["36"].Components.CrosswindDisplayKt, 8, name)
			assert.NotEqual(t, crosswind.RatingRed, ends["27"].Crosswind.Rating, name)
		})
	}
}

func TestEvaluate_ExactSurfaceWindAndGustSpreadLimits(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := fixedFromRules(r)
	personal := personalFromRules(r)
	swPersonal, swRed := personal.SurfaceWindGreenMaxKt, fixed.SurfaceWindRedKt
	gsPersonal, gsRed := personal.GustSpreadGreenMaxKt, fixed.GustSpreadRedKt
	const steady = 5.0

	evaluate := func(t *testing.T, speed float64, gust *float64) crosswind.EvalResult {
		t.Helper()
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1",
			Runways:       lza1Runways(),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64Ptr(140), SpeedKt: f64Ptr(speed), GustKt: gust,
			}},
			Aircraft: paTstAircraft(),
			Fixed:    fixed,
			Personal: personal,
		})
		require.NoError(t, err)
		return res
	}

	// a personal limit of surface wind counts when reached, every other limit only when exceeded
	for name, tc := range map[string]struct {
		speed float64
		want  string
	}{
		"1 kt under personal": {swPersonal - 1, crosswind.RatingGreen},
		"at personal":         {swPersonal, crosswind.RatingAmber},
		"1 kt over personal":  {swPersonal + 1, crosswind.RatingAmber},
		"at red":              {swRed, crosswind.RatingAmber},
		"1 kt over red":       {swRed + 1, crosswind.RatingRed},
	} {
		t.Run("surface wind "+name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, evaluate(t, tc.speed, nil).SurfaceWind.Rating)
		})
	}

	for name, tc := range map[string]struct {
		spread float64
		want   string
	}{
		"at personal":        {gsPersonal, crosswind.RatingGreen},
		"1 kt over personal": {gsPersonal + 1, crosswind.RatingAmber},
		"at red":             {gsRed, crosswind.RatingAmber},
		"1 kt over red":      {gsRed + 1, crosswind.RatingRed},
	} {
		t.Run("gust spread "+name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, evaluate(t, steady, f64Ptr(steady+tc.spread)).GustSpread.Rating)
		})
	}
}
