package briefing_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
)

type corpusFindingSpec struct {
	name       string
	rating     string
	subType    string
	exceedsRed bool
}

func unifiedDirectionRank(rating, subType string, exceedsRed bool) int {
	switch rating {
	case briefing.RatingRed:
		return 7
	case briefing.RatingUnknown:
		return 6
	case briefing.RatingAmber:
		if exceedsRed {
			return 5
		}
		return 3
	case briefing.RatingPurple:
		if subType == briefing.SubTypeJudgement {
			if exceedsRed {
				return 4
			}
			return 2
		}
		return 1
	default:
		return 0
	}
}

func findingSubType(f briefing.Finding) string {
	if f.SubType == nil {
		return ""
	}
	return *f.SubType
}

// independentBaselineDirection computes the baseline direction directly from the raw findings
// slice using the literal baseline precedence:
// RED > UNKNOWN > AMBER > PURPLE(judgement, exceeds_red) > PURPLE(incomplete/judgement) > GREEN.
// It tracks exceeds_red directly from the input findings without referencing AggregateDirection
// or the unified ranking helper.
func independentBaselineDirection(findings []briefing.Finding) (briefing.Direction, bool) {
	var (
		hasRed         bool
		hasUnknown     bool
		hasAmber       bool
		hasAmberRed    bool
		hasJudgeRed    bool
		hasPurpleOther bool
		firstPurpleSub *string
	)
	for _, f := range findings {
		if f.Kind != briefing.KindCheck || f.Rating == nil {
			continue
		}
		switch *f.Rating {
		case briefing.RatingRed:
			hasRed = true
		case briefing.RatingUnknown:
			hasUnknown = true
		case briefing.RatingAmber:
			hasAmber = true
			hasAmberRed = hasAmberRed || f.ExceedsRed
		case briefing.RatingPurple:
			sub := findingSubType(f)
			if sub == briefing.SubTypeJudgement && f.ExceedsRed {
				hasJudgeRed = true
				continue
			}
			hasPurpleOther = true
			if firstPurpleSub == nil {
				if sub == "" {
					sub = briefing.SubTypeIncomplete
				}
				firstPurpleSub = &sub
			}
		}
	}

	switch {
	case hasRed:
		return briefing.Direction{Rating: briefing.RatingRed}, false
	case hasUnknown:
		return briefing.Direction{Rating: briefing.RatingUnknown}, false
	case hasAmber:
		return briefing.Direction{Rating: briefing.RatingAmber}, hasAmberRed
	case hasJudgeRed:
		s := briefing.SubTypeJudgement
		return briefing.Direction{Rating: briefing.RatingPurple, SubType: &s}, true
	case hasPurpleOther:
		return briefing.Direction{Rating: briefing.RatingPurple, SubType: firstPurpleSub}, false
	default:
		return briefing.Direction{Rating: briefing.RatingGreen}, false
	}
}

// directionExceedsRedInFindings returns true iff findings contains a check finding matching d's
// rating and sub_type with ExceedsRed set, derived purely from the raw findings slice.
func directionExceedsRedInFindings(d briefing.Direction, findings []briefing.Finding) bool {
	wantSub := directionSubType(d)
	for _, f := range findings {
		if f.Kind != briefing.KindCheck || f.Rating == nil {
			continue
		}
		fSub := ""
		if f.SubType != nil {
			fSub = *f.SubType
		}
		if *f.Rating == d.Rating && fSub == wantSub && f.ExceedsRed {
			return true
		}
	}
	return false
}

// legacyDirectionRank models the previous AggregateDirection precedence:
// GREEN < PURPLE incomplete < PURPLE judgement < AMBER < UNKNOWN < RED.
func legacyDirectionRank(rating, subType string) int {
	switch rating {
	case briefing.RatingRed:
		return 5
	case briefing.RatingUnknown:
		return 4
	case briefing.RatingAmber:
		return 3
	case briefing.RatingPurple:
		if subType == briefing.SubTypeJudgement {
			return 2
		}
		return 1
	default:
		return 0
	}
}

func directionKey(d briefing.Direction) string {
	if d.SubType == nil {
		return d.Rating
	}
	return d.Rating + ":" + *d.SubType
}

func directionSubType(d briefing.Direction) string {
	if d.SubType == nil {
		return ""
	}
	return *d.SubType
}

type subsetEvalSummary struct {
	findings      []briefing.Finding
	bestLegacyDir briefing.Direction
	expectedDir   briefing.Direction
}

func buildSubsetEvalSummary(specs []corpusFindingSpec, mask int) subsetEvalSummary {
	summary := subsetEvalSummary{
		findings:      make([]briefing.Finding, 0, len(specs)),
		bestLegacyDir: briefing.Direction{Rating: briefing.RatingGreen},
		expectedDir:   briefing.Direction{Rating: briefing.RatingGreen},
	}
	bestLegacyRank := -1
	bestUnifiedRank := -1

	for i, sp := range specs {
		if mask&(1<<i) == 0 {
			continue
		}
		r := sp.rating
		var sub *string
		if sp.subType != "" {
			s := sp.subType
			sub = &s
		}
		summary.findings = append(summary.findings, briefing.Finding{
			Kind:       briefing.KindCheck,
			CheckCode:  strPtr(fmt.Sprintf("check_%d", i)),
			Subject:    "LZA1",
			Rating:     &r,
			SubType:    sub,
			ExceedsRed: sp.exceedsRed,
		})

		if rk := legacyDirectionRank(sp.rating, sp.subType); rk > bestLegacyRank {
			bestLegacyRank = rk
			summary.bestLegacyDir = briefing.Direction{Rating: r, SubType: sub}
		}
		if rk := unifiedDirectionRank(sp.rating, sp.subType, sp.exceedsRed); rk > bestUnifiedRank {
			bestUnifiedRank = rk
			summary.expectedDir = briefing.Direction{Rating: r, SubType: sub}
		}
	}
	return summary
}

func TestCorpus_UnifiedJudgementRanking_NeverLowersAgainstBaseline(t *testing.T) {
	t.Parallel()

	specs := []corpusFindingSpec{
		{name: "green", rating: briefing.RatingGreen},
		{name: "purple_incomplete", rating: briefing.RatingPurple, subType: briefing.SubTypeIncomplete},
		{
			name:       "purple_judgement",
			rating:     briefing.RatingPurple,
			subType:    briefing.SubTypeJudgement,
			exceedsRed: false,
		},
		{name: "amber", rating: briefing.RatingAmber, exceedsRed: false},
		{
			name:       "purple_judgement_exceeds_red",
			rating:     briefing.RatingPurple,
			subType:    briefing.SubTypeJudgement,
			exceedsRed: true,
		},
		{name: "amber_exceeds_red", rating: briefing.RatingAmber, exceedsRed: true},
		{name: "unknown", rating: briefing.RatingUnknown},
		{name: "red", rating: briefing.RatingRed},
	}

	totalSubsets := (1 << len(specs)) - 1
	changedVsLegacy := 0
	changedVsBaseline := 0
	legacyTransitions := map[string]int{}
	baselineTransitions := map[string]int{}

	for mask := 1; mask <= totalSubsets; mask++ {
		s := buildSubsetEvalSummary(specs, mask)
		got := briefing.AggregateDirection(s.findings)
		gotExceeds := directionExceedsRedInFindings(got, s.findings)
		baseDir, baseExceeds := independentBaselineDirection(s.findings)

		assert.Equal(t, directionKey(s.expectedDir), directionKey(got),
			"mask=%d mismatched agreed 7-tier direction", mask)

		// Under the unified severity scale, AggregateDirection must never lower any rating
		// compared to the independent baseline oracle.
		assert.GreaterOrEqual(
			t,
			unifiedDirectionRank(got.Rating, directionSubType(got), gotExceeds),
			unifiedDirectionRank(baseDir.Rating, directionSubType(baseDir), baseExceeds),
			"mask=%d lowered vs baseline: got=%s(exceeds=%v) base=%s(exceeds=%v)",
			mask, directionKey(got), gotExceeds, directionKey(baseDir), baseExceeds,
		)

		if directionKey(got) != directionKey(baseDir) {
			changedVsBaseline++
			baselineTransitions[directionKey(baseDir)+" -> "+directionKey(got)]++
		}
		if directionKey(got) != directionKey(s.bestLegacyDir) {
			changedVsLegacy++
			legacyTransitions[directionKey(s.bestLegacyDir)+" -> "+directionKey(got)]++
		}
	}

	assert.Equal(t, 255, totalSubsets)
	assert.Equal(t, 8, changedVsLegacy)
	assert.Equal(t, map[string]int{"amber -> purple:judgement": 8}, legacyTransitions)
	assert.Equal(t, 10, changedVsBaseline)
	assert.Equal(
		t,
		map[string]int{
			"amber -> purple:judgement":             8,
			"purple:incomplete -> purple:judgement": 2,
		},
		baselineTransitions,
	)

	t.Logf(
		"AggregateDirection corpus: total=%d changed_vs_legacy=%d (%v) changed_vs_baseline=%d (%v)",
		totalSubsets, changedVsLegacy, legacyTransitions, changedVsBaseline, baselineTransitions,
	)
}

type corpusTierWind struct {
	label string
	wind  crosswind.WindInput
}

func buildCorpusTierWinds() []corpusTierWind {
	f64 := func(v float64) *float64 { return &v }
	return []corpusTierWind{
		{
			label: "green",
			wind: crosswind.WindInput{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64(140), SpeedKt: f64(6),
			},
		},
		{
			label: "purple_incomplete",
			wind: crosswind.WindInput{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, IsVariable: true, DirectionUnknown: true, SpeedKt: f64(4),
			},
		},
		{
			label: "purple_judgement_false",
			wind: crosswind.WindInput{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64(230), SpeedKt: f64(8), GustKt: f64(12),
			},
		},
		{
			label: "amber_false",
			wind: crosswind.WindInput{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64(230), SpeedKt: f64(12),
			},
		},
		{
			label: "purple_judgement_true",
			wind: crosswind.WindInput{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64(230), SpeedKt: f64(8), GustKt: f64(16),
			},
		},
		{
			label: "amber_true",
			wind: crosswind.WindInput{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64(230), SpeedKt: f64(12), GustKt: f64(16),
			},
		},
		{
			label: "red",
			wind: crosswind.WindInput{
				StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
				SourceKind: crosswind.SourceMetar, DirTrueDeg: f64(230), SpeedKt: f64(16),
			},
		},
	}
}

func assertChosenRunwayMinimizesUnifiedRank(
	t *testing.T,
	res crosswind.EvalResult,
	dir float64,
	speedKt float64,
	gustKt float64,
) {
	t.Helper()
	chosenRank := -1
	minRank := 999
	for _, ev := range res.RunwayEvaluations {
		rk := max(
			unifiedDirectionRank(ev.Crosswind.Rating, ev.Crosswind.SubType, ev.Crosswind.ExceedsRed),
			unifiedDirectionRank(ev.Tailwind.Rating, ev.Tailwind.SubType, ev.Tailwind.ExceedsRed),
		)
		if rk < minRank {
			minRank = rk
		}
		if ev.Runway.Designator == res.ChosenDesignator {
			chosenRank = rk
		}
	}
	assert.Equal(t, minRank, chosenRank,
		"chosen runway %s did not minimize unified rank for dir=%.0f %.1fG%.1f",
		res.ChosenDesignator, dir, speedKt, gustKt)
}

func runCrosswindMergeCorpus(
	t *testing.T,
	ac *crosswind.AircraftLimits,
	fixed crosswind.FixedLimits,
	personal crosswind.PersonalMinima,
) int {
	t.Helper()
	f64 := func(v float64) *float64 { return &v }
	singleRunway := []crosswind.Runway{{
		Designator: "14", Status: crosswind.RunwayStatusOpen, Usage: crosswind.RunwayUsageNormal,
		TrueHeading: f64(140), HeadingSource: crosswind.HeadingSourcePublished, LengthM: 1200, Surface: "Asphalt",
	}}
	tierWinds := buildCorpusTierWinds()
	mergeTotal := 0

	for i := range tierWinds {
		for j := range tierWinds {
			mergeTotal++
			res, err := crosswind.Evaluate(crosswind.EvalInput{
				AerodromeICAO: "LZA1",
				Runways:       singleRunway,
				WindCases:     []crosswind.WindInput{tierWinds[i].wind, tierWinds[j].wind},
				Aircraft:      ac,
				Fixed:         fixed,
				Personal:      personal,
			})
			require.NoError(t, err)
			expectedIdx := max(i, j)
			expectedRes, err := crosswind.Evaluate(crosswind.EvalInput{
				AerodromeICAO: "LZA1",
				Runways:       singleRunway,
				WindCases:     []crosswind.WindInput{tierWinds[expectedIdx].wind},
				Aircraft:      ac,
				Fixed:         fixed,
				Personal:      personal,
			})
			require.NoError(t, err)
			assert.Equal(t, expectedRes.Crosswind.Rating, res.Crosswind.Rating,
				"pair (%s, %s)", tierWinds[i].label, tierWinds[j].label)
			wantSub := expectedRes.Crosswind.SubType
			if expectedRes.Crosswind.Rating == crosswind.RatingAmber &&
				(tierWinds[i].label == "purple_incomplete" || tierWinds[j].label == "purple_incomplete") {
				wantSub = crosswind.SubTypeIncomplete
			}
			assert.Equal(t, wantSub, res.Crosswind.SubType,
				"pair (%s, %s)", tierWinds[i].label, tierWinds[j].label)
			assert.Equal(t, expectedRes.Crosswind.ExceedsRed, res.Crosswind.ExceedsRed,
				"pair (%s, %s)", tierWinds[i].label, tierWinds[j].label)
		}
	}
	return mergeTotal
}

func runCrosswindSelectionCorpus(
	t *testing.T,
	ac *crosswind.AircraftLimits,
	fixed crosswind.FixedLimits,
	personal crosswind.PersonalMinima,
) int {
	t.Helper()
	f64 := func(v float64) *float64 { return &v }
	runwaySets := [][]crosswind.Runway{
		{
			{
				Designator: "05",
				Status:     crosswind.RunwayStatusOpen,
				Usage:      crosswind.RunwayUsageNormal,
				TrueHeading: f64(
					50,
				),
				HeadingSource: crosswind.HeadingSourcePublished,
				LengthM:       1200,
				Surface:       "Asphalt",
			},
			{
				Designator: "09",
				Status:     crosswind.RunwayStatusOpen,
				Usage:      crosswind.RunwayUsageNormal,
				TrueHeading: f64(
					90,
				),
				HeadingSource: crosswind.HeadingSourcePublished,
				LengthM:       1200,
				Surface:       "Asphalt",
			},
		},
		{
			{
				Designator: "09",
				Status:     crosswind.RunwayStatusOpen,
				Usage:      crosswind.RunwayUsageNormal,
				TrueHeading: f64(
					90,
				),
				HeadingSource: crosswind.HeadingSourcePublished,
				LengthM:       1200,
				Surface:       "Asphalt",
			},
			{
				Designator: "36",
				Status:     crosswind.RunwayStatusOpen,
				Usage:      crosswind.RunwayUsageNormal,
				TrueHeading: f64(
					360,
				),
				HeadingSource: crosswind.HeadingSourcePublished,
				LengthM:       1200,
				Surface:       "Asphalt",
			},
		},
		{
			{
				Designator: "14",
				Status:     crosswind.RunwayStatusOpen,
				Usage:      crosswind.RunwayUsageNormal,
				TrueHeading: f64(
					140,
				),
				HeadingSource: crosswind.HeadingSourcePublished,
				LengthM:       1200,
				Surface:       "Asphalt",
			},
			{
				Designator: "32",
				Status:     crosswind.RunwayStatusOpen,
				Usage:      crosswind.RunwayUsageNormal,
				TrueHeading: f64(
					320,
				),
				HeadingSource: crosswind.HeadingSourcePublished,
				LengthM:       1200,
				Surface:       "Asphalt",
			},
			{
				Designator: "05",
				Status:     crosswind.RunwayStatusOpen,
				Usage:      crosswind.RunwayUsageNormal,
				TrueHeading: f64(
					50,
				),
				HeadingSource: crosswind.HeadingSourcePublished,
				LengthM:       1200,
				Surface:       "Asphalt",
			},
		},
	}

	selectionTotal := 0
	for _, rwys := range runwaySets {
		for dir := 0.0; dir < 360.0; dir += 20.0 {
			for _, sg := range [][2]float64{
				{7.5, 9.5},
				{8.0, 12.0},
				{8.0, 16.0},
				{11.5, 13.5},
				{11.5, 16.5},
				{15.0, 24.0},
			} {
				selectionTotal++
				res, err := crosswind.Evaluate(crosswind.EvalInput{
					AerodromeICAO: "LZA1",
					Runways:       rwys,
					WindCases: []crosswind.WindInput{{
						StationICAO: "LZA1", StationCategory: crosswind.StationCategoryOwn,
						SourceKind: crosswind.SourceMetar, DirTrueDeg: f64(dir),
						SpeedKt: f64(sg[0]), GustKt: f64(sg[1]),
					}},
					Aircraft: ac,
					Fixed:    fixed,
					Personal: personal,
				})
				require.NoError(t, err)
				assertChosenRunwayMinimizesUnifiedRank(t, res, dir, sg[0], sg[1])
			}
		}
	}
	return selectionTotal
}

func TestCorpus_CrosswindMergeAndRunwaySelection_UnifiedRanking(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	fixed := crosswind.FixedLimits{
		TailwindRedKt:                r.TailwindSafetyRedKt(),
		SurfaceWindRedKt:             r.SurfaceWindSafetyRedKt(),
		GustSpreadRedKt:              r.GustSpreadSafetyRedKt(),
		AircraftCrosswindRedMarginKt: r.AircraftCrosswindRedMarginKt(),
	}
	personal := crosswind.PersonalMinima{
		CrosswindGreenMaxKt:   10.0,
		TailwindGreenMaxKt:    5.0,
		SurfaceWindGreenMaxKt: 15.0,
		GustSpreadGreenMaxKt:  10.0,
	}
	ac := &crosswind.AircraftLimits{MaxDemonstratedCrosswindKt: 17.0}

	mergeTotal := runCrosswindMergeCorpus(t, ac, fixed, personal)
	selectionTotal := runCrosswindSelectionCorpus(t, ac, fixed, personal)
	t.Logf("Crosswind corpus: merge_pairs=%d runway_selection_cases=%d", mergeTotal, selectionTotal)
}
