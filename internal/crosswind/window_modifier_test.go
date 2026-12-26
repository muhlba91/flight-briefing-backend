package crosswind_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
)

// windRank is the order of docs/rules.md, from green to red.
func windRank(t *testing.T, c crosswind.CheckResult) int {
	t.Helper()
	switch {
	case c.Rating == crosswind.RatingGreen:
		return 0
	case c.Rating == crosswind.RatingPurple && c.SubType == crosswind.SubTypeIncomplete:
		return 1
	case c.Rating == crosswind.RatingPurple && !c.ExceedsRed:
		return 2
	case c.Rating == crosswind.RatingAmber && !c.ExceedsRed:
		return 3
	case c.Rating == crosswind.RatingPurple:
		return 4
	case c.Rating == crosswind.RatingAmber:
		return 5
	case c.Rating == crosswind.RatingRed:
		return 6
	default:
		require.FailNow(t, "unrated check", c.Reason)
		return -1
	}
}

// assertRankNeverFalls raises gust and steady wind one knot at a time. The gust spread falls with a rising steady
// wind, so it is compared along the gust alone.
func assertRankNeverFalls(t *testing.T, evaluate func(direction float64, steady, gust int) crosswind.EvalResult) {
	t.Helper()
	const strongest = 40
	// 90 degrees is all crosswind, 180 all tailwind
	for _, direction := range []float64{90, 180} {
		for steady := range strongest + 1 {
			for gust := steady; gust <= strongest; gust++ {
				cur := evaluate(direction, steady, gust)
				label := fmt.Sprintf("%.0f deg %d G%d", direction, steady, gust)
				gustier := evaluate(direction, steady, gust+1)
				assert.GreaterOrEqual(t, windRank(t, gustier.GustSpread), windRank(t, cur.GustSpread), label)
				next := []crosswind.EvalResult{gustier}
				if steady < gust {
					next = append(next, evaluate(direction, steady+1, gust))
				}
				for _, n := range next {
					assert.GreaterOrEqual(t, windRank(t, n.Crosswind), windRank(t, cur.Crosswind), label)
					assert.GreaterOrEqual(t, windRank(t, n.Tailwind), windRank(t, cur.Tailwind), label)
					assert.GreaterOrEqual(t, windRank(t, n.SurfaceWind), windRank(t, cur.SurfaceWind), label)
				}
				if t.Failed() {
					return
				}
			}
		}
	}
}

func TestEvaluate_AStrongerWindNeverRanksBetter(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	runway := []crosswind.Runway{{
		Designator: "36", Status: "open", Usage: "normal", TrueHeading: f64Ptr(360), HeadingSource: "published",
		LengthM: 800, Surface: "Asphalt",
	}}
	notes := map[string]string{
		crosswind.SourceTafTempoOuter:        " (TEMPO outside core window)",
		crosswind.SourceMetarTempoOuter:      " (TEMPO outside core window)",
		crosswind.SourceTafProb:              " (PROB30/40)",
		crosswind.SourceTafBecmgTransition:   " (BECMG in transition)",
		crosswind.SourceMetarBecmgTransition: " (BECMG in transition)",
	}
	evaluate := func(source string, direction, steady, gust float64) crosswind.EvalResult {
		res, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: "LZA1", Runways: runway,
			Aircraft: &crosswind.AircraftLimits{MaxDemonstratedCrosswindKt: 17},
			Fixed:    fixedFromRules(r), Personal: personalFromRules(r),
			WindCases: []crosswind.WindInput{{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn, SourceKind: source,
				DirTrueDeg: f64Ptr(direction), SpeedKt: f64Ptr(steady), GustKt: f64Ptr(gust),
			}},
		})
		require.NoError(t, err)
		return res
	}
	for _, source := range []string{
		crosswind.SourceMetar, crosswind.SourceTafPrevailing, crosswind.SourceTafTempoCore,
		crosswind.SourceTafTempoOuter, crosswind.SourceMetarTempoOuter, crosswind.SourceTafProb,
		crosswind.SourceTafBecmgTransition, crosswind.SourceMetarBecmgTransition,
	} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			assertRankNeverFalls(t, func(direction float64, steady, gust int) crosswind.EvalResult {
				return evaluate(source, direction, float64(steady), float64(gust))
			})
		})
	}

	// steady and gust over the red limit, and gust alone, are amber in a modified group and name the gust
	for source, note := range notes {
		for _, wind := range []struct{ direction, steady, gust float64 }{
			{90, 15, 18}, {90, 11, 18}, {90, 8, 18}, {180, 12, 14}, {180, 7, 14}, {180, 4, 14},
		} {
			res := evaluate(source, wind.direction, wind.steady, wind.gust)
			check := res.Crosswind
			if wind.direction == 180 {
				check = res.Tailwind
			}
			label := fmt.Sprintf("%s %v", source, wind)
			assert.Equal(t, crosswind.RatingAmber, check.Rating, label)
			assert.False(t, check.ExceedsRed, label)
			assert.Contains(t, check.Reason, note, label)
			if wind.gust == 18 && wind.steady < 15 || wind.gust == 14 && wind.steady < 12 {
				assert.Contains(t, check.Reason, fmt.Sprintf("gusts %.0f kt", wind.gust), label)
			}
		}
	}

	prob := evaluate(crosswind.SourceTafProb, 90, 11, 11).Crosswind
	assert.Contains(t, prob.Reason, " (PROB30/40)")
	outer := evaluate(crosswind.SourceTafTempoOuter, 90, 8, 12).Crosswind
	assert.Equal(t, crosswind.RatingPurple, outer.Rating)
}
