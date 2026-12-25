package briefing_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func loadTestRules(t *testing.T) *rules.Rules {
	t.Helper()
	r, err := rules.Load()
	require.NoError(t, err)
	return r
}

func f64Ptr(v float64) *float64 { return &v }
func strPtr(v string) *string   { return &v }

func utcTime(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
}

func validSeed() briefing.SeedInfo {
	id := uuid.Must(uuid.NewV7())
	vf := utcTime(2026, time.December, 25, 0, 0)
	vt := utcTime(2027, time.January, 20, 0, 0)
	return briefing.SeedInfo{
		ID:        &id,
		Enabled:   true,
		Status:    briefing.InputStatusOK,
		Edition:   "261225-syn",
		ValidFrom: &vf,
		ValidTo:   &vt,
		Hash:      "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
	}
}

func defaultMinima() briefing.MinimaInput {
	id := uuid.Must(uuid.NewV7())
	return briefing.MinimaInput{
		RevID: &id,
		Hash:  "1111111111111111111111111111111111111111111111111111111111111111",
		Data:  profiles.DefaultPersonalMinima().PersonalMinima,
	}
}

func confirmedAircraft(maxDemoKt float64) *briefing.AircraftInput {
	return &briefing.AircraftInput{
		RegistrationID:     uuid.Must(uuid.NewV7()),
		Registration:       "ZZ-TST1",
		TypeCode:           "PA-TST",
		TypeName:           "Synthetic Trainer",
		TypeRevID:          uuid.Must(uuid.NewV7()),
		TypeRevHash:        "2222222222222222222222222222222222222222222222222222222222222222",
		TypeUnverified:     false,
		RegRevID:           uuid.Must(uuid.NewV7()),
		RegRevHash:         "3333333333333333333333333333333333333333333333333333333333333333",
		RegUnverified:      false,
		MaxDemoCrosswindKt: maxDemoKt,
	}
}

func primaryFieldRef() weather.AerodromeRef {
	return weather.AerodromeRef{
		ICAO:        "LZA1",
		Lat:         45.200000,
		Lon:         12.400000,
		ElevationFt: 800,
		OwnMetar:    true,
		OwnTaf:      true,
	}
}

func primaryFieldRunways() []crosswind.Runway {
	return []crosswind.Runway{
		{
			Designator:           "31",
			Status:               crosswind.RunwayStatusOpen,
			Usage:                crosswind.RunwayUsageNormal,
			TrueHeading:          f64Ptr(310.0),
			HeadingSource:        crosswind.HeadingSourcePublished,
			LengthM:              1100,
			Surface:              "Asphalt",
			HasDeclaredDistances: true,
		},
		{
			Designator:           "13",
			Status:               crosswind.RunwayStatusOpen,
			Usage:                crosswind.RunwayUsageNormal,
			TrueHeading:          f64Ptr(130.0),
			HeadingSource:        crosswind.HeadingSourcePublished,
			LengthM:              1100,
			Surface:              "Asphalt",
			HasDeclaredDistances: true,
		},
	}
}

func regionalFieldRef() weather.AerodromeRef {
	return weather.AerodromeRef{
		ICAO:        "LZA2",
		Lat:         45.600000,
		Lon:         11.200000,
		ElevationFt: 1000,
		OwnMetar:    true,
		OwnTaf:      true,
	}
}

func regionalFieldRunways() []crosswind.Runway {
	return []crosswind.Runway{
		{
			Designator:           "27",
			Status:               crosswind.RunwayStatusOpen,
			Usage:                crosswind.RunwayUsageNormal,
			TrueHeading:          f64Ptr(270.0),
			HeadingSource:        crosswind.HeadingSourcePublished,
			LengthM:              2200,
			Surface:              "Asphalt",
			HasDeclaredDistances: true,
		},
		{
			Designator:           "09",
			Status:               crosswind.RunwayStatusOpen,
			Usage:                crosswind.RunwayUsageNormal,
			TrueHeading:          f64Ptr(90.0),
			HeadingSource:        crosswind.HeadingSourcePublished,
			LengthM:              2200,
			Surface:              "Asphalt",
			HasDeclaredDistances: true,
		},
	}
}

func uncontrolledFieldRef() weather.AerodromeRef {
	return weather.AerodromeRef{
		ICAO:        "LZA3",
		Lat:         45.500000,
		Lon:         11.000000,
		ElevationFt: 1100,
		OwnMetar:    false,
		OwnTaf:      false,
	}
}

func uncontrolledFieldRunways() []crosswind.Runway {
	return []crosswind.Runway{
		{
			Designator:           "27R",
			Status:               crosswind.RunwayStatusOpen,
			Usage:                crosswind.RunwayUsageNormal,
			TrueHeading:          f64Ptr(270.0),
			HeadingSource:        crosswind.HeadingSourcePublished,
			LengthM:              1200,
			Surface:              "Asphalt",
			HasDeclaredDistances: true,
		},
		{
			Designator:           "09L",
			Status:               crosswind.RunwayStatusOpen,
			Usage:                crosswind.RunwayUsageNormal,
			TrueHeading:          f64Ptr(90.0),
			HeadingSource:        crosswind.HeadingSourcePublished,
			LengthM:              1200,
			Surface:              "Asphalt",
			HasDeclaredDistances: true,
		},
		{
			Designator:           "27L",
			Status:               crosswind.RunwayStatusOpen,
			Usage:                crosswind.RunwayUsageNormal,
			TrueHeading:          f64Ptr(270.0),
			HeadingSource:        crosswind.HeadingSourcePublished,
			LengthM:              750,
			Surface:              "Grass",
			HasDeclaredDistances: false,
		},
	}
}

func makeStationReport(
	t *testing.T,
	st weather.Station,
	category string,
	distNM float64,
	bearing int,
	elevDiff int,
	anchor time.Time,
	metarRaw string,
	tafRaw string,
) briefing.StationReportInput {
	t.Helper()
	rep := briefing.StationReportInput{
		Selected: weather.SelectedStation{
			Station:    st,
			DistanceNM: distNM,
			BearingDeg: bearing,
			ElevDiffFt: elevDiff,
			Category:   category,
		},
	}
	if metarRaw != "" {
		m, err := weather.ParseMetar(metarRaw, anchor)
		require.NoError(t, err)
		rep.MetarFetched = true
		rep.MetarFetchedAt = anchor
		rep.MetarRaw = metarRaw
		rep.Metar = m
	}
	if tafRaw != "" {
		tf, err := weather.ParseTaf(tafRaw, anchor)
		require.NoError(t, err)
		rep.TafFetched = true
		rep.TafFetchedAt = anchor
		rep.TafRaw = tafRaw
		rep.Taf = tf
	}
	return rep
}

// evaluateChecked evaluates and proves for every case of these tests that each green finding has a stale_at.
func evaluateChecked(t *testing.T, in briefing.EvalInput) (briefing.EvalResult, error) {
	t.Helper()
	res, err := briefing.Evaluate(in)
	for _, f := range res.Findings {
		if f.Rating != nil && *f.Rating == briefing.RatingGreen {
			assert.NotNil(t, f.StaleAt, "green finding without stale_at: %s %s", f.Subject, f.Reason)
		}
	}
	return res, err
}

func findCheck(t *testing.T, findings []briefing.Finding, subject, code string) briefing.Finding {
	t.Helper()
	for _, f := range findings {
		if f.Kind == briefing.KindCheck && f.Subject == subject && f.CheckCode != nil && *f.CheckCode == code {
			return f
		}
	}
	t.Fatalf("check %s for %s not found", code, subject)
	return briefing.Finding{}
}

func hasNotCheckedReason(items []briefing.NotCheckedItem, reason string) bool {
	for _, it := range items {
		if it.Reason == reason {
			return true
		}
	}
	return false
}

func hasNotCheckedEntry(items []briefing.NotCheckedItem, reason, item string) bool {
	for _, it := range items {
		if it.Reason == reason && it.Item == item {
			return true
		}
	}
	return false
}

func TestEvaluate_AllClearGreen(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	ad := primaryFieldRef()
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: ad.Lat, Lon: ad.Lon, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "08:00-17:00", IntervalMin: 60}},
	}
	stRef := weather.Station{
		ICAO: "LZA4", Lat: 45.350000, Lon: 12.700000, ElevationFt: 620,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC:       now,
		FlightKind:   briefing.FlightKindQuickCheck,
		ETD:          etd,
		ETDBeforeMin: 15,
		ETDAfterMin:  60,
		TimeDisplay:  "utc",
		Seed:         validSeed(),
		Minima:       defaultMinima(),
		Aircraft:     confirmedAircraft(17),
		Aerodromes: []briefing.AerodromeEvalInput{{
			Role:        briefing.RoleQuickCheck,
			Aerodrome:   ad,
			Runways:     primaryFieldRunways(),
			TargetTime:  etd,
			WindowStart: etd.Add(-15 * time.Minute),
			WindowEnd:   etd.Add(60 * time.Minute),
			CoreStart:   etd.Add(-15 * time.Minute),
			CoreEnd:     etd.Add(60 * time.Minute),
			Stations: []briefing.StationReportInput{
				makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
					"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022",
					"TAF LZA1 260800Z 2609/2618 31007KT 9999 SCT045",
				),
				makeStationReport(t, stRef, weather.StationCategoryReference, 16.0, 55, -180, now,
					"METAR LZA4 260850Z 30008KT CAVOK 05/M01 Q1022",
					"TAF LZA4 260500Z 2606/2712 31008KT CAVOK",
				),
			},
		}},
		Rules: loadTestRules(t),
	})
	require.NoError(t, err)

	assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
	assert.Nil(t, res.AutoDirection.SubType)
	assert.Equal(t, res.AutoDirection, res.Overall)
	assert.Equal(t, 0, res.InputsStatus.DegradedChecks)
	assert.NotNil(t, res.OldestInputAt)
	assert.Equal(t, now, *res.OldestInputAt)

	xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
	assert.Equal(t, "31", xw.Values["chosen_designator"])
	require.NotNil(t, xw.StaleAt)
	assert.Equal(t, utcTime(2026, time.December, 26, 10, 20), *xw.StaleAt)

	dl := findCheck(t, res.Findings, "LZA1", rules.CheckDaylight)
	assert.Equal(t, briefing.RatingGreen, *dl.Rating)
	require.NotNil(t, dl.StaleAt)
	assert.Equal(t, time.Date(2027, time.January, 20, 23, 59, 59, 0, time.UTC), *dl.StaleAt)

	for _, nc := range res.NotChecked {
		assert.Equal(t, briefing.ReasonLaterPhase, nc.Reason)
	}
	assert.Len(t, res.References, 5)
	assert.Equal(t, briefing.ReferenceKindReference, res.References[0].Kind)
	assert.NotNil(t, res.References[0].RefID)
	assert.Equal(t, "261225-syn", res.References[0].Label)
}

func TestEvaluate_RedOverridesMissingSupplementaryStation(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	eta := utcTime(2026, time.December, 26, 11, 0)

	depAD := primaryFieldRef()
	destAD := regionalFieldRef()

	stDepOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}
	stDepMissing := weather.Station{ICAO: "LZA5", ElevationFt: 950, Reports: []string{"metar"}}
	stDestOwn := weather.Station{ICAO: "LZA2", ElevationFt: 1000, Reports: []string{"metar", "taf"}}

	missingRep := briefing.StationReportInput{
		Selected: weather.SelectedStation{
			Station:    stDepMissing,
			DistanceNM: 8.5,
			BearingDeg: 180,
			ElevDiffFt: 150,
			Category:   weather.StationCategoryReference,
		},
		MetarFetched:   true,
		MetarFetchedAt: now,
		MetarFetchErr:  errors.New("upstream timeout"),
	}

	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC:       now,
		FlightKind:   briefing.FlightKindRoute,
		ETD:          etd,
		ETDBeforeMin: 15,
		ETDAfterMin:  60,
		TimeDisplay:  "utc",
		Seed:         validSeed(),
		Minima:       defaultMinima(),
		Aircraft:     confirmedAircraft(17),
		Aerodromes: []briefing.AerodromeEvalInput{
			{
				Role:        briefing.RoleDeparture,
				Aerodrome:   depAD,
				Runways:     primaryFieldRunways(),
				TargetTime:  etd,
				WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd:   etd.Add(60 * time.Minute),
				CoreStart:   etd.Add(-15 * time.Minute),
				CoreEnd:     etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stDepOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31005KT 9999 SCT040 04/M01 Q1020",
						"TAF LZA1 260800Z 2609/2618 31006KT 9999 SCT040",
					),
					missingRep,
				},
			},
			{
				Role:        briefing.RoleDestination,
				Aerodrome:   destAD,
				Runways:     regionalFieldRunways(),
				TargetTime:  eta,
				WindowStart: eta.Add(-60 * time.Minute),
				WindowEnd:   eta.Add(60 * time.Minute),
				CoreStart:   eta.Add(-30 * time.Minute),
				CoreEnd:     eta.Add(30 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stDestOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"",
						"TAF LZA2 260500Z 2606/2706 26010KT 3500 -DZ BKN009",
					),
				},
			},
		},
		Rules: loadTestRules(t),
	})
	require.NoError(t, err)

	assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
	assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating)
	assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA2", rules.CheckCeiling).Rating)
	assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA2", rules.CheckVisibility).Rating)
	assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonMissing))
	assert.Equal(t, briefing.RatingRed, *res.Findings[0].Rating)
}

func TestEvaluate_UnknownOverridesAmberAcrossAerodromes(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	eta := utcTime(2026, time.December, 26, 11, 5)

	stDep := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}
	stDestFail := weather.Station{ICAO: "LZA2", ElevationFt: 1000, Reports: []string{"metar", "taf"}}

	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC:       now,
		FlightKind:   briefing.FlightKindRoute,
		ETD:          etd,
		ETDBeforeMin: 15,
		ETDAfterMin:  60,
		TimeDisplay:  "utc",
		Seed:         validSeed(),
		Minima:       defaultMinima(),
		Aircraft:     confirmedAircraft(17),
		Aerodromes: []briefing.AerodromeEvalInput{
			{
				Role:        briefing.RoleDeparture,
				Aerodrome:   primaryFieldRef(),
				Runways:     primaryFieldRunways(),
				TargetTime:  etd,
				WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd:   etd.Add(60 * time.Minute),
				CoreStart:   etd.Add(-15 * time.Minute),
				CoreEnd:     etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stDep, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 04012KT 9999 FEW040 04/M02 Q1020",
						"TAF LZA1 260800Z 2609/2618 04012KT 9999 FEW040",
					),
				},
			},
			{
				Role:        briefing.RoleDestination,
				Aerodrome:   uncontrolledFieldRef(),
				Runways:     uncontrolledFieldRunways(),
				TargetTime:  eta,
				WindowStart: eta.Add(-60 * time.Minute),
				WindowEnd:   eta.Add(60 * time.Minute),
				CoreStart:   eta.Add(-30 * time.Minute),
				CoreEnd:     eta.Add(30 * time.Minute),
				Stations: []briefing.StationReportInput{{
					Selected: weather.SelectedStation{
						Station:    stDestFail,
						DistanceNM: 10.5,
						BearingDeg: 55,
						ElevDiffFt: -100,
						Category:   weather.StationCategoryReference,
					},
					MetarFetched:   true,
					MetarFetchedAt: now,
					MetarFetchErr:  errors.New("status 503"),
					TafFetched:     true,
					TafFetchedAt:   now,
					TafFetchErr:    errors.New("status 503"),
				}},
			},
		},
		Rules: loadTestRules(t),
	})
	require.NoError(t, err)

	assert.Equal(t, briefing.RatingUnknown, res.AutoDirection.Rating)
	assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
	assert.Equal(t, briefing.RatingUnknown, *findCheck(t, res.Findings, "LZA3", rules.CheckCeiling).Rating)
	assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA3", rules.CheckDaylight).Rating)
	assert.Equal(t, briefing.RatingUnknown, *res.Findings[0].Rating)
}

func TestEvaluate_JudgementExceedsRedAndMergedAmber(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	t.Run("split chip judgement with surface wind amber", func(t *testing.T) {
		t.Parallel()

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC:       now,
			FlightKind:   briefing.FlightKindQuickCheck,
			ETD:          etd,
			ETDBeforeMin: 15,
			ETDAfterMin:  60,
			TimeDisplay:  "utc",
			Seed:         validSeed(),
			Minima:       defaultMinima(),
			Aircraft:     confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role:        briefing.RoleQuickCheck,
				Aerodrome:   primaryFieldRef(),
				Runways:     primaryFieldRunways(),
				TargetTime:  etd,
				WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd:   etd.Add(60 * time.Minute),
				CoreStart:   etd.Add(-15 * time.Minute),
				CoreEnd:     etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 04009G18KT 9999 SCT045 05/M03 Q1018",
						"TAF LZA1 260800Z 2609/2618 04009G18KT 9999 SCT045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		sw := findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind)
		assert.Equal(t, briefing.RatingPurple, *xw.Rating)
		require.NotNil(t, xw.SubType)
		assert.Equal(t, briefing.SubTypeJudgement, *xw.SubType)
		assert.True(t, xw.ExceedsRed)
		assert.Equal(t, briefing.RatingAmber, *sw.Rating)
		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeJudgement, *res.AutoDirection.SubType)
		// crosswind purple(judgement, exceeds_red) must sort ahead of plain surface_wind amber
		assert.Equal(t, rules.CheckCrosswind, *res.Findings[0].CheckCode)
	})

	t.Run("purple judgement exceeds_red beats plain amber when merging", func(t *testing.T) {
		t.Parallel()

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC:       now,
			FlightKind:   briefing.FlightKindQuickCheck,
			ETD:          etd,
			ETDBeforeMin: 15,
			ETDAfterMin:  60,
			TimeDisplay:  "utc",
			Seed:         validSeed(),
			Minima:       defaultMinima(),
			Aircraft:     confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role:        briefing.RoleQuickCheck,
				Aerodrome:   primaryFieldRef(),
				Runways:     primaryFieldRunways(),
				TargetTime:  etd,
				WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd:   etd.Add(60 * time.Minute),
				CoreStart:   etd.Add(-15 * time.Minute),
				CoreEnd:     etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					// METAR steady 12 kt is amber and TAF gust 18 kt is purple judgement exceeds_red
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 04012KT 9999 SCT045 05/M03 Q1018",
						"TAF LZA1 260800Z 2609/2618 04009G18KT 9999 SCT045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingPurple, *xw.Rating)
		require.NotNil(t, xw.SubType)
		assert.Equal(t, briefing.SubTypeJudgement, *xw.SubType)
		assert.True(t, xw.ExceedsRed)
		assert.Equal(t, rules.CheckCrosswind, *res.Findings[0].CheckCode)
	})

	t.Run("overall purple judgement without surface wind amber", func(t *testing.T) {
		t.Parallel()

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC:       now,
			FlightKind:   briefing.FlightKindQuickCheck,
			ETD:          etd,
			ETDBeforeMin: 15,
			ETDAfterMin:  60,
			TimeDisplay:  "utc",
			Seed:         validSeed(),
			Minima:       defaultMinima(),
			Aircraft:     confirmedAircraft(15), // red from 12.0 kt
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role:        briefing.RoleQuickCheck,
				Aerodrome:   primaryFieldRef(),
				Runways:     primaryFieldRunways(),
				TargetTime:  etd,
				WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd:   etd.Add(60 * time.Minute),
				CoreStart:   etd.Add(-15 * time.Minute),
				CoreEnd:     etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 04009G14KT 9999 SCT045 05/M03 Q1018",
						"TAF LZA1 260800Z 2609/2618 04009G14KT 9999 SCT045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeJudgement, *res.AutoDirection.SubType)
		assert.True(t, findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).ExceedsRed)
	})
}

func TestEvaluate_PurpleIncompleteTriggers(t *testing.T) {
	t.Parallel()

	t.Run("missing departure METAR with covering reference TAF", func(t *testing.T) {
		t.Parallel()

		now := utcTime(2026, time.December, 26, 6, 30)
		etd := utcTime(2026, time.December, 26, 7, 15)
		stOwn := weather.Station{
			ICAO: "LZA1", Lat: 45.200000, Lon: 12.400000, ElevationFt: 800,
			Reports: []string{"metar", "taf"},
			Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "08:00-17:00", IntervalMin: 60}},
		}
		stRef := weather.Station{
			ICAO: "LZA4", Lat: 45.350000, Lon: 12.700000, ElevationFt: 620,
			Reports: []string{"metar", "taf"},
			Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
		}

		refRep := makeStationReport(t, stRef, weather.StationCategoryReference, 16.0, 55, -180, now,
			"",
			"TAF LZA4 260500Z 2606/2712 31007KT CAVOK",
		)
		refRep.MetarFetched = true
		refRep.MetarFetchedAt = now

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC:       now,
			FlightKind:   briefing.FlightKindQuickCheck,
			ETD:          etd,
			ETDBeforeMin: 15,
			ETDAfterMin:  60,
			TimeDisplay:  "utc",
			Seed:         validSeed(),
			Minima:       defaultMinima(),
			Aircraft:     confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role:        briefing.RoleQuickCheck,
				Aerodrome:   primaryFieldRef(),
				Runways:     primaryFieldRunways(),
				TargetTime:  etd,
				WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd:   etd.Add(60 * time.Minute),
				CoreStart:   etd.Add(-15 * time.Minute),
				CoreEnd:     etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					{
						Selected:       weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
						MetarFetched:   true,
						MetarFetchedAt: now,
						TafFetched:     true,
						TafFetchedAt:   now,
					},
					refRep,
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonNotYetAvailable))
	})

	t.Run("unknown METAR token bars green", func(t *testing.T) {
		t.Parallel()

		now := utcTime(2026, time.December, 26, 9, 15)
		etd := utcTime(2026, time.December, 26, 10, 0)
		stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC:       now,
			FlightKind:   briefing.FlightKindQuickCheck,
			ETD:          etd,
			ETDBeforeMin: 15,
			ETDAfterMin:  60,
			TimeDisplay:  "utc",
			Seed:         validSeed(),
			Minima:       defaultMinima(),
			Aircraft:     confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role:        briefing.RoleQuickCheck,
				Aerodrome:   primaryFieldRef(),
				Runways:     primaryFieldRunways(),
				TargetTime:  etd,
				WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd:   etd.Add(60 * time.Minute),
				CoreStart:   etd.Add(-15 * time.Minute),
				CoreEnd:     etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31005KT 9999 FEW045 04/M02 Q1022 XYZUNK",
						"TAF LZA1 260800Z 2609/2618 31005KT 9999 FEW045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("seed expired after valid_to and before valid_from caps only seed-dependent checks", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name string
			now  time.Time
			etd  time.Time
		}{
			{
				name: "after valid_to",
				now:  utcTime(2027, time.January, 21, 9, 15),
				etd:  utcTime(2027, time.January, 21, 10, 0),
			},
			{
				name: "before valid_from",
				now:  utcTime(2026, time.December, 24, 9, 15),
				etd:  utcTime(2026, time.December, 24, 10, 0),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}
				dayStr := tc.etd.Format("02")
				res, err := evaluateChecked(t, briefing.EvalInput{
					NowUTC:       tc.now,
					FlightKind:   briefing.FlightKindQuickCheck,
					ETD:          tc.etd,
					ETDBeforeMin: 15,
					ETDAfterMin:  60,
					TimeDisplay:  "utc",
					Seed:         validSeed(),
					Minima:       defaultMinima(),
					Aircraft:     confirmedAircraft(17),
					Aerodromes: []briefing.AerodromeEvalInput{{
						Role:        briefing.RoleQuickCheck,
						Aerodrome:   primaryFieldRef(),
						Runways:     primaryFieldRunways(),
						TargetTime:  tc.etd,
						WindowStart: tc.etd.Add(-15 * time.Minute),
						WindowEnd:   tc.etd.Add(60 * time.Minute),
						CoreStart:   tc.etd.Add(-15 * time.Minute),
						CoreEnd:     tc.etd.Add(60 * time.Minute),
						Stations: []briefing.StationReportInput{
							makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, tc.now,
								"METAR LZA1 "+dayStr+"0900Z 31005KT CAVOK 04/M02 Q1022",
								"TAF LZA1 "+dayStr+"0800Z "+dayStr+"09/"+dayStr+"18 31005KT CAVOK",
							),
						},
					}},
					Rules: loadTestRules(t),
				})
				require.NoError(t, err)

				assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonStale))
				assert.Equal(t, briefing.RatingPurple, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
				assert.Equal(t, briefing.RatingPurple, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
				assert.Equal(t, briefing.RatingPurple, *findCheck(t, res.Findings, "LZA1", rules.CheckDaylight).Rating)
				// non-seed-dependent weather checks stay green
				assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating)
				assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating)
				assert.Equal(
					t,
					briefing.RatingGreen,
					*findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating,
				)
			})
		}
	})

	t.Run("unverified aircraft caps green to purple incomplete and amber to amber incomplete", func(t *testing.T) {
		t.Parallel()

		now := utcTime(2026, time.December, 26, 9, 15)
		etd := utcTime(2026, time.December, 26, 10, 0)
		stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

		ac := confirmedAircraft(17)
		ac.TypeUnverified = true

		// calm or aligned wind caps crosswind from green to purple incomplete
		resGreen, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: ac,
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31005KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31005KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		xwGreen := findCheck(t, resGreen.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingPurple, *xwGreen.Rating)
		require.NotNil(t, xwGreen.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *xwGreen.SubType)
		foundUnverifiedRef := false
		for _, ref := range resGreen.References {
			if ref.Unverified {
				foundUnverifiedRef = true
			}
		}
		assert.True(t, foundUnverifiedRef)

		// 11 kt crosswind yields amber with sub_type incomplete
		resAmber, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: ac,
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 04011KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 04011KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		xwAmber := findCheck(t, resAmber.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingAmber, *xwAmber.Rating)
		require.NotNil(t, xwAmber.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *xwAmber.SubType)
	})
}

func TestEvaluate_CeilingElevationAdjustment(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)

	cases := []struct {
		name           string
		fieldElevFt    int
		stationElevFt  int
		skyToken       string
		expectedField  int
		expectedRaw    int
		expectedRating string
	}{
		{
			name:        "lower station lowers BKN016 below 1500 ft red",
			fieldElevFt: 800, stationElevFt: 620, skyToken: "BKN016",
			expectedField: 1420, expectedRaw: 1600, expectedRating: briefing.RatingRed,
		},
		{
			name:        "lower station lowers VV016 below 1500 ft red",
			fieldElevFt: 800, stationElevFt: 620, skyToken: "VV016",
			expectedField: 1420, expectedRaw: 1600, expectedRating: briefing.RatingRed,
		},
		{
			name:        "mountain field lowered by valley station BKN020",
			fieldElevFt: 2600, stationElevFt: 2000, skyToken: "BKN020",
			expectedField: 1400, expectedRaw: 2000, expectedRating: briefing.RatingRed,
		},
		{
			name:        "higher station never raises BKN016",
			fieldElevFt: 800, stationElevFt: 950, skyToken: "BKN016",
			expectedField: 1600, expectedRaw: 1600, expectedRating: briefing.RatingAmber,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ad := primaryFieldRef()
			ad.ElevationFt = tc.fieldElevFt
			stRef := weather.Station{ICAO: "LZA4", ElevationFt: tc.stationElevFt, Reports: []string{"metar", "taf"}}
			elevDiff := tc.stationElevFt - tc.fieldElevFt

			res, err := evaluateChecked(t, briefing.EvalInput{
				NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
				ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
				Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
				Aerodromes: []briefing.AerodromeEvalInput{{
					Role: briefing.RoleQuickCheck, Aerodrome: ad, Runways: primaryFieldRunways(),
					TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
					CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
					Stations: []briefing.StationReportInput{
						makeStationReport(t, stRef, weather.StationCategoryReference, 12.0, 55, elevDiff, now,
							"METAR LZA4 260900Z 31006KT 9999 "+tc.skyToken+" 04/M02 Q1022",
							"TAF LZA4 260500Z 2606/2712 31006KT 9999 "+tc.skyToken,
						),
					},
				}},
				Rules: loadTestRules(t),
			})
			require.NoError(t, err)

			cig := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
			assert.Equal(t, tc.expectedRating, *cig.Rating)
			assert.Equal(t, tc.expectedField, cig.Values["ceiling_at_field_ft"])
			assert.Equal(t, tc.expectedRaw, cig.Values["base_at_station_ft"])
		})
	}
}

func TestEvaluate_AlternatesInSeedAndOutOfSeed(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 14, 10)
	etaDest := utcTime(2026, time.December, 26, 15, 0)
	etaAlt := utcTime(2026, time.December, 26, 15, 10)

	stDep := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}
	stDest := weather.Station{ICAO: "LZA2", ElevationFt: 1000, Reports: []string{"metar", "taf"}}

	t.Run("in-seed alternate daylight amber while destination green", func(t *testing.T) {
		t.Parallel()

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindRoute, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{
				{
					Role: briefing.RoleDeparture, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
					TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
					CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
					Stations: []briefing.StationReportInput{
						makeStationReport(t, stDep, weather.StationCategoryOwn, 0, 0, 0, now,
							"METAR LZA1 260900Z 31005KT CAVOK 04/M02 Q1022",
							"TAF LZA1 260800Z 2609/2618 31005KT CAVOK",
						),
					},
				},
				{
					Role:        briefing.RoleDestination,
					Aerodrome:   uncontrolledFieldRef(),
					Runways:     uncontrolledFieldRunways(),
					TargetTime:  etaDest,
					WindowStart: etaDest.Add(-60 * time.Minute),
					WindowEnd:   etaDest.Add(60 * time.Minute),
					CoreStart:   etaDest.Add(-30 * time.Minute),
					CoreEnd:     etaDest.Add(30 * time.Minute),
					Stations: []briefing.StationReportInput{
						makeStationReport(t, stDest, weather.StationCategoryReference, 10.5, 55, -100, now,
							"METAR LZA2 260900Z 27006KT CAVOK 04/M02 Q1022",
							"TAF LZA2 260500Z 2606/2706 27006KT CAVOK",
						),
					},
				},
				{
					Role:        briefing.RoleAlternate,
					Aerodrome:   regionalFieldRef(),
					Runways:     regionalFieldRunways(),
					TargetTime:  etaAlt,
					WindowStart: etaAlt.Add(-60 * time.Minute),
					WindowEnd:   etaAlt.Add(60 * time.Minute),
					CoreStart:   etaAlt.Add(-30 * time.Minute),
					CoreEnd:     etaAlt.Add(30 * time.Minute),
					Stations: []briefing.StationReportInput{
						makeStationReport(t, stDest, weather.StationCategoryOwn, 0, 0, 0, now,
							"METAR LZA2 260900Z 26006KT CAVOK 04/M02 Q1022",
							"TAF LZA2 260500Z 2606/2706 26006KT CAVOK",
						),
					},
				},
			},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA3", rules.CheckDaylight).Rating)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA2", rules.CheckDaylight).Rating)
	})

	t.Run("alternate outside the seed bars green and is listed", func(t *testing.T) {
		t.Parallel()

		etdMorning := utcTime(2026, time.December, 26, 10, 0)
		etaMorning := utcTime(2026, time.December, 26, 11, 0)
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindRoute, ETD: etdMorning,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{
				{
					Role:        briefing.RoleDeparture,
					Aerodrome:   primaryFieldRef(),
					Runways:     primaryFieldRunways(),
					TargetTime:  etdMorning,
					WindowStart: etdMorning.Add(-15 * time.Minute),
					WindowEnd:   etdMorning.Add(60 * time.Minute),
					CoreStart:   etdMorning.Add(-15 * time.Minute),
					CoreEnd:     etdMorning.Add(60 * time.Minute),
					Stations: []briefing.StationReportInput{
						makeStationReport(t, stDep, weather.StationCategoryOwn, 0, 0, 0, now,
							"METAR LZA1 260900Z 31005KT CAVOK 04/M02 Q1022",
							"TAF LZA1 260800Z 2609/2618 31005KT CAVOK",
						),
					},
				},
				{
					Role:        briefing.RoleDestination,
					Aerodrome:   regionalFieldRef(),
					Runways:     regionalFieldRunways(),
					TargetTime:  etaMorning,
					WindowStart: etaMorning.Add(-60 * time.Minute),
					WindowEnd:   etaMorning.Add(60 * time.Minute),
					CoreStart:   etaMorning.Add(-30 * time.Minute),
					CoreEnd:     etaMorning.Add(30 * time.Minute),
					Stations: []briefing.StationReportInput{
						makeStationReport(t, stDest, weather.StationCategoryOwn, 0, 0, 0, now,
							"METAR LZA2 260900Z 26006KT CAVOK 04/M02 Q1022",
							"TAF LZA2 260500Z 2606/2706 26006KT CAVOK",
						),
					},
				},
				{
					Role:      briefing.RoleAlternate,
					Aerodrome: weather.AerodromeRef{ICAO: "LZX9"},
					OutOfSeed: true,
				},
			},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
		for _, f := range res.Findings {
			assert.NotEqual(t, "LZX9", f.Subject)
		}
		foundOutOfSeed := false
		for _, nc := range res.NotChecked {
			if nc.Reason == briefing.ReasonMissing &&
				nc.Item == "Alternate aerodrome (LZX9): outside verified reference data" {
				foundOutOfSeed = true
			}
		}
		assert.True(t, foundOutOfSeed)
	})
}

func TestEvaluate_ThunderstormAndFreezingPrecipRules(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	eta := utcTime(2026, time.December, 26, 12, 45)
	st := weather.Station{ICAO: "LZA2", ElevationFt: 1000, Reports: []string{"taf"}}

	evalTafOnly := func(t *testing.T, taf string) briefing.EvalResult {
		t.Helper()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindRoute,
			ETD:          utcTime(2026, time.December, 26, 11, 45),
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleDestination, Aerodrome: regionalFieldRef(), Runways: regionalFieldRunways(),
				TargetTime: eta, WindowStart: eta.Add(-60 * time.Minute), WindowEnd: eta.Add(60 * time.Minute),
				CoreStart: eta.Add(-30 * time.Minute), CoreEnd: eta.Add(30 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, st, weather.StationCategoryOwn, 0, 0, 0, now, "", taf),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return res
	}

	t.Run("TSRA CB prevailing is red", func(t *testing.T) {
		t.Parallel()
		res := evalTafOnly(t, "TAF LZA2 260900Z 2611/2618 26012KT 9999 TSRA SCT040CB")
		ts := findCheck(t, res.Findings, "LZA2", rules.CheckThunderstorm)
		assert.Equal(t, briefing.RatingRed, *ts.Rating)
		assert.Equal(t, briefing.BasisSafety, *ts.Basis)
	})

	t.Run("TEMPO TS outside core window is amber", func(t *testing.T) {
		t.Parallel()
		taf := "TAF LZA2 260900Z 2611/2618 26012KT 9999 SCT045 TEMPO 2611/2612 26018G30KT 6000 TSRA BKN030CB"
		res := evalTafOnly(t, taf)
		ts := findCheck(t, res.Findings, "LZA2", rules.CheckThunderstorm)
		assert.Equal(t, briefing.RatingAmber, *ts.Rating)
		assert.Contains(t, ts.Reason, "TEMPO outside core window")
	})

	t.Run("PROB30 TS is amber", func(t *testing.T) {
		t.Parallel()
		taf := "TAF LZA2 260900Z 2611/2618 26012KT 9999 SCT045 PROB30 2611/2615 TSRA BKN030CB"
		res := evalTafOnly(t, taf)
		ts := findCheck(t, res.Findings, "LZA2", rules.CheckThunderstorm)
		assert.Equal(t, briefing.RatingAmber, *ts.Rating)
		assert.Contains(t, ts.Reason, "PROB30")
	})

	t.Run("TCU alone is green", func(t *testing.T) {
		t.Parallel()
		res := evalTafOnly(t, "TAF LZA2 260900Z 2611/2618 26012KT 9999 SCT040TCU")
		ts := findCheck(t, res.Findings, "LZA2", rules.CheckThunderstorm)
		assert.Equal(t, briefing.RatingGreen, *ts.Rating)
	})

	t.Run("prevailing FZDZ is red", func(t *testing.T) {
		t.Parallel()
		res := evalTafOnly(t, "TAF LZA2 260900Z 2611/2618 26008KT 9999 -FZDZ SCT030")
		fz := findCheck(t, res.Findings, "LZA2", rules.CheckFreezingPrecip)
		assert.Equal(t, briefing.RatingRed, *fz.Rating)
		assert.Equal(t, briefing.BasisAircraft, *fz.Basis)
	})

	t.Run("PROB30 FZRA is amber", func(t *testing.T) {
		t.Parallel()
		res := evalTafOnly(t, "TAF LZA2 260900Z 2611/2618 26008KT 9999 SCT030 PROB30 2611/2614 FZRA")
		fz := findCheck(t, res.Findings, "LZA2", rules.CheckFreezingPrecip)
		assert.Equal(t, briefing.RatingAmber, *fz.Rating)
		assert.Contains(t, fz.Reason, "PROB30")
	})

	t.Run("FZFG is green for freezing_precip while vis and ceiling are red", func(t *testing.T) {
		t.Parallel()
		res := evalTafOnly(t, "TAF LZA2 260900Z 2611/2618 26005KT 0400 FZFG VV001")
		assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA2", rules.CheckFreezingPrecip).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA2", rules.CheckVisibility).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA2", rules.CheckCeiling).Rating)
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
	})
}

func TestEvaluate_NumericBoundariesAndWindRules(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	runQC := func(
		t *testing.T,
		metar, taf string,
		minima briefing.MinimaInput,
		ac *briefing.AircraftInput,
	) briefing.EvalResult {
		t.Helper()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: minima, Aircraft: ac,
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, metar, taf),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return res
	}

	t.Run("dewpoint spread 2C amber vs 3C green", func(t *testing.T) {
		t.Parallel()
		rAmber := runQC(
			t,
			"METAR LZA1 260900Z 31005KT CAVOK 05/03 Q1022",
			"TAF LZA1 260800Z 2609/2618 31005KT CAVOK",
			defaultMinima(),
			confirmedAircraft(17),
		)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, rAmber.Findings, "LZA1", rules.CheckDewpointSpread).Rating)

		rGreen := runQC(
			t,
			"METAR LZA1 260900Z 31005KT CAVOK 06/03 Q1022",
			"TAF LZA1 260800Z 2609/2618 31005KT CAVOK",
			defaultMinima(),
			confirmedAircraft(17),
		)
		assert.Equal(t, briefing.RatingGreen, *findCheck(t, rGreen.Findings, "LZA1", rules.CheckDewpointSpread).Rating)
	})

	t.Run("ceiling boundaries 2500 2400 1500 1400", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			tok  string
			want string
		}{
			{"BKN025", briefing.RatingGreen},
			{"BKN024", briefing.RatingAmber},
			{"BKN015", briefing.RatingAmber},
			{"BKN014", briefing.RatingRed},
		} {
			res := runQC(t,
				"METAR LZA1 260900Z 31005KT 9999 "+tc.tok+" 06/02 Q1022",
				"TAF LZA1 260800Z 2609/2618 31005KT 9999 "+tc.tok,
				defaultMinima(), confirmedAircraft(17),
			)
			assert.Equal(t, tc.want, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating, tc.tok)
		}
	})

	t.Run("visibility boundaries 8000 7000 5000 4900", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			vis  string
			want string
		}{
			{"8000", briefing.RatingGreen},
			{"7000", briefing.RatingAmber},
			{"5000", briefing.RatingAmber},
			{"4900", briefing.RatingRed},
		} {
			res := runQC(t,
				"METAR LZA1 260900Z 31005KT "+tc.vis+" FEW045 06/02 Q1022",
				"TAF LZA1 260800Z 2609/2618 31005KT "+tc.vis+" FEW045",
				defaultMinima(), confirmedAircraft(17),
			)
			assert.Equal(t, tc.want, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating, tc.vis)
		}
	})

	t.Run("tailwind gust beyond RED yields purple judgement exceeds_red", func(t *testing.T) {
		t.Parallel()
		res := runQC(t,
			"METAR LZA1 260900Z VRB04G12KT CAVOK 06/02 Q1022",
			"TAF LZA1 260800Z 2609/2618 VRB04G12KT CAVOK",
			defaultMinima(), confirmedAircraft(17),
		)
		tw := findCheck(t, res.Findings, "LZA1", rules.CheckTailwind)
		assert.Equal(t, briefing.RatingPurple, *tw.Rating)
		require.NotNil(t, tw.SubType)
		assert.Equal(t, briefing.SubTypeJudgement, *tw.SubType)
		assert.True(t, tw.ExceedsRed)
		assert.Equal(t, rules.CheckTailwind, *res.Findings[0].CheckCode)
		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
	})

	t.Run("looser personal crosswind cannot weaken aircraft RED", func(t *testing.T) {
		t.Parallel()
		loose := defaultMinima()
		loose.Data.CrosswindGreenMaxKt = 16
		res := runQC(t,
			"METAR LZA1 260900Z 04015KT CAVOK 06/02 Q1022",
			"TAF LZA1 260800Z 2609/2618 04015KT CAVOK",
			loose, confirmedAircraft(17),
		)
		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingRed, *xw.Rating)
		assert.Equal(t, briefing.BasisAircraft, *xw.Basis)
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
	})
}

func TestEvaluate_DepartureOnlyMetarRule(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	eta := utcTime(2026, time.December, 26, 11, 0)

	stDep := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}
	stDest := weather.Station{ICAO: "LZA2", ElevationFt: 1000, Reports: []string{"metar", "taf"}}

	destRep := makeStationReport(t, stDest, weather.StationCategoryOwn, 0, 0, 0, now,
		"",
		"TAF LZA2 260500Z 2606/2706 27006KT CAVOK",
	)
	destRep.MetarFetched = true
	destRep.MetarFetchedAt = now

	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC: now, FlightKind: briefing.FlightKindRoute, ETD: etd,
		ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
		Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
		Aerodromes: []briefing.AerodromeEvalInput{
			{
				Role: briefing.RoleDeparture, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stDep, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31005KT CAVOK 06/02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
					),
				},
			},
			{
				Role: briefing.RoleDestination, Aerodrome: regionalFieldRef(), Runways: regionalFieldRunways(),
				TargetTime: eta, WindowStart: eta.Add(-60 * time.Minute), WindowEnd: eta.Add(60 * time.Minute),
				CoreStart: eta.Add(-30 * time.Minute), CoreEnd: eta.Add(30 * time.Minute),
				Stations: []briefing.StationReportInput{destRep},
			},
		},
		Rules: loadTestRules(t),
	})
	require.NoError(t, err)

	assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
	assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA2", rules.CheckCeiling).Rating)
	assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonMissing))
}

func TestEvaluate_QuickCheckScenarios(t *testing.T) {
	t.Parallel()

	t.Run("no aircraft registration keeps personal minima active and caps green crosswind", func(t *testing.T) {
		t.Parallel()

		now := utcTime(2026, time.December, 26, 9, 15)
		etd := utcTime(2026, time.December, 26, 10, 0)
		stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

		// 11 kt crosswind yields amber personal
		resAmber, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: nil,
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 04011KT 9999 FEW045 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 04011KT 9999 FEW045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, resAmber.Findings, "LZA1", rules.CheckCrosswind).Rating)
		assert.True(t, hasNotCheckedReason(resAmber.NotChecked, briefing.ReasonNotProvided))

		// 0 kt crosswind yields purple incomplete without aircraft
		resInc, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: nil,
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31005KT 9999 FEW045 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31005KT 9999 FEW045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		xwInc := findCheck(t, resInc.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingPurple, *xwInc.Rating)
		require.NotNil(t, xwInc.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *xwInc.SubType)
	})

	t.Run("uncontrolled field with reference station rates green and chooses paved runway", func(t *testing.T) {
		t.Parallel()

		now := utcTime(2026, time.December, 26, 9, 15)
		etd := utcTime(2026, time.December, 26, 10, 0)
		stRef := weather.Station{ICAO: "LZA2", ElevationFt: 1000, Reports: []string{"metar", "taf"}}

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: uncontrolledFieldRef(), Runways: uncontrolledFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stRef, weather.StationCategoryReference, 10.5, 55, -100, now,
						"METAR LZA2 260850Z 27008KT 9999 SCT040 03/M01 Q1022",
						"TAF LZA2 260500Z 2606/2706 27009KT 9999 SCT040",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
		xw := findCheck(t, res.Findings, "LZA3", rules.CheckCrosswind)
		assert.Equal(t, "27R", xw.Values["chosen_designator"])
	})

	t.Run("pre-opening own station covered by reference H24 METAR and TAF rates green", func(t *testing.T) {
		t.Parallel()

		now := utcTime(2026, time.December, 26, 6, 45)
		etd := utcTime(2026, time.December, 26, 7, 30)
		stOwn := weather.Station{
			ICAO: "LZA1", Lat: 45.200000, Lon: 12.400000, ElevationFt: 800,
			Reports: []string{"metar", "taf"},
			Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "08:00-17:00", IntervalMin: 60}},
		}
		stRef := weather.Station{
			ICAO: "LZA4", Lat: 45.350000, Lon: 12.700000, ElevationFt: 620,
			Reports: []string{"metar", "taf"},
			Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
		}

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					{
						Selected:       weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
						MetarFetched:   true,
						MetarFetchedAt: now,
						TafFetched:     true,
						TafFetchedAt:   now,
					},
					makeStationReport(t, stRef, weather.StationCategoryReference, 16.0, 55, -180, now,
						"METAR LZA4 260620Z 31006KT CAVOK 02/M02 Q1023",
						"TAF LZA4 260500Z 2606/2712 31007KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonNotYetAvailable))
		assert.Contains(t, findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Reason, "LZA4")
	})

	t.Run("estimated heading emits awareness note without affecting rating", func(t *testing.T) {
		t.Parallel()

		now := utcTime(2026, time.December, 26, 9, 15)
		etd := utcTime(2026, time.December, 26, 10, 0)
		stRef := weather.Station{ICAO: "LZA4", ElevationFt: 900, Reports: []string{"metar", "taf"}}
		estRunways := []crosswind.Runway{
			{
				Designator:    "08",
				Status:        crosswind.RunwayStatusOpen,
				Usage:         crosswind.RunwayUsageNormal,
				TrueHeading:   f64Ptr(84.0),
				HeadingSource: crosswind.HeadingSourceEstimated,
				LengthM:       650,
				Surface:       "Grass",
			},
			{
				Designator:    "26",
				Status:        crosswind.RunwayStatusOpen,
				Usage:         crosswind.RunwayUsageNormal,
				TrueHeading:   f64Ptr(264.0),
				HeadingSource: crosswind.HeadingSourceEstimated,
				LengthM:       650,
				Surface:       "Grass",
			},
		}

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: uncontrolledFieldRef(), Runways: estRunways,
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stRef, weather.StationCategoryReference, 10.0, 90, -200, now,
						"METAR LZA4 260900Z 08005KT CAVOK 04/M02 Q1022",
						"TAF LZA4 260500Z 2606/2712 08005KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
		last := res.Findings[len(res.Findings)-1]
		assert.Equal(t, briefing.KindNote, last.Kind)
		require.NotNil(t, last.NoteID)
		assert.Equal(t, briefing.NoteIDEstimatedHeading, *last.NoteID)
		assert.Equal(t, crosswind.NoteIDEstimatedHeading, *last.NoteID)
		assert.Nil(t, last.Rating)
	})

	t.Run("distant proxy only caps green to purple incomplete while amber stands", func(t *testing.T) {
		t.Parallel()

		now := utcTime(2026, time.December, 26, 9, 15)
		etd := utcTime(2026, time.December, 26, 10, 0)
		stProxy := weather.Station{ICAO: "LZA9", ElevationFt: 1200, Reports: []string{"metar", "taf"}}

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: uncontrolledFieldRef(), Runways: uncontrolledFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stProxy, weather.StationCategoryDistantProxy, 41.8, 210, 159, now,
						"METAR LZA9 260900Z 26006KT 6000 FEW045 04/M02 Q1022",
						"TAF LZA9 260500Z 2606/2706 26006KT 6000 FEW045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		// visibility 6.0 km < 8.0 km personal stays amber while clear ceiling caps at purple incomplete
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA3", rules.CheckVisibility).Rating)
		cig := findCheck(t, res.Findings, "LZA3", rules.CheckCeiling)
		assert.Equal(t, briefing.RatingPurple, *cig.Rating)
		require.NotNil(t, cig.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *cig.SubType)
		assert.Equal(t, briefing.RatingAmber, res.AutoDirection.Rating)
	})
}

func TestSortFindings_AndComputeChangeSinceMark(t *testing.T) {
	t.Parallel()

	findings := []briefing.Finding{
		{Kind: briefing.KindNote, NoteID: strPtr(briefing.NoteIDEstimatedHeading), Subject: "LZA1"},
		{
			Kind:      briefing.KindCheck,
			CheckCode: strPtr("visibility"),
			Subject:   "LZA1",
			Rating:    strPtr(briefing.RatingGreen),
		},
		{
			Kind:      briefing.KindCheck,
			CheckCode: strPtr("ceiling"),
			Subject:   "LZA1",
			Rating:    strPtr(briefing.RatingPurple),
			SubType:   strPtr(briefing.SubTypeIncomplete),
		},
		{
			Kind:      briefing.KindCheck,
			CheckCode: strPtr("surface_wind"),
			Subject:   "LZA1",
			Rating:    strPtr(briefing.RatingAmber),
		},
		{
			Kind:      briefing.KindCheck,
			CheckCode: strPtr("dewpoint_spread"),
			Subject:   "LZA1",
			Rating:    strPtr(briefing.RatingUnknown),
		},
		{
			Kind:       briefing.KindCheck,
			CheckCode:  strPtr("tailwind"),
			Subject:    "LZA1",
			Rating:     strPtr(briefing.RatingPurple),
			SubType:    strPtr(briefing.SubTypeJudgement),
			ExceedsRed: true,
		},
		{
			Kind:       briefing.KindCheck,
			CheckCode:  strPtr("crosswind"),
			Subject:    "LZA1",
			Rating:     strPtr(briefing.RatingAmber),
			ExceedsRed: true,
		},
		{
			Kind:      briefing.KindCheck,
			CheckCode: strPtr("thunderstorm"),
			Subject:   "LZA1",
			Rating:    strPtr(briefing.RatingRed),
		},
		{
			Kind:      briefing.KindCheck,
			CheckCode: strPtr("gust_spread"),
			Subject:   "LZA1",
			Rating:    strPtr(briefing.RatingPurple),
			SubType:   strPtr(briefing.SubTypeJudgement),
		},
	}
	briefing.SortFindings(findings)

	gotOrder := make([]string, 0, len(findings))
	for _, f := range findings {
		if f.CheckCode != nil {
			gotOrder = append(gotOrder, *f.CheckCode)
		} else if f.NoteID != nil {
			gotOrder = append(gotOrder, *f.NoteID)
		}
	}
	assert.Equal(t, []string{
		"thunderstorm",
		"crosswind",
		"tailwind",
		"dewpoint_spread",
		"surface_wind",
		"gust_spread",
		"ceiling",
		"visibility",
		briefing.NoteIDEstimatedHeading,
	}, gotOrder)

	marked := briefing.SnapshotDetail{
		AutoDirection: briefing.Direction{Rating: briefing.RatingGreen},
		FlightParams:  map[string]any{"etd_utc": "2026-12-26T10:00:00Z", "registration": "ZZ-TST1"},
		Findings: []briefing.Finding{
			{
				Kind:      briefing.KindCheck,
				CheckCode: strPtr("crosswind"),
				Subject:   "LZA1",
				Rating:    strPtr(briefing.RatingGreen),
			},
		},
	}
	latest := briefing.SnapshotDetail{
		AutoDirection: briefing.Direction{Rating: briefing.RatingAmber},
		FlightParams:  map[string]any{"etd_utc": "2026-12-26T11:00:00Z", "registration": "ZZ-TST1"},
		Findings: []briefing.Finding{
			{
				Kind:      briefing.KindCheck,
				CheckCode: strPtr("crosswind"),
				Subject:   "LZA1",
				Rating:    strPtr(briefing.RatingAmber),
			},
		},
	}

	changes := briefing.ComputeChangeSinceMark(marked, latest)
	require.Len(t, changes, 3)
	assert.Equal(t, "Overall direction", changes[0].Label)
	assert.Equal(t, "GREEN", changes[0].From)
	assert.Equal(t, "AMBER", changes[0].To)
	assert.Equal(t, "LZA1 crosswind", changes[1].Label)
	assert.Equal(t, "ETD", changes[2].Label)
}

func hasNotCheckedItem(items []briefing.NotCheckedItem, substr, reason string) bool {
	for _, it := range items {
		if it.Reason == reason && strings.Contains(it.Item, substr) {
			return true
		}
	}
	return false
}

func TestEvaluate_MissingAndMixedCeilingVisibility(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	runWithMetar := func(t *testing.T, metar *weather.Metar, tafRaw string) briefing.EvalResult {
		t.Helper()
		taf, err := weather.ParseTaf(tafRaw, now)
		require.NoError(t, err)
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{{
					Selected:       weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
					MetarFetched:   true,
					MetarFetchedAt: now,
					MetarRaw:       metar.RawText,
					Metar:          metar,
					TafFetched:     true,
					TafFetchedAt:   now,
					TafRaw:         tafRaw,
					Taf:            taf,
				}},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return res
	}

	t.Run("missing visibility and sky never rate green or fabricate 10 km", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZA1 260900Z 31006KT 04/M02 Q1022", now)
		require.NoError(t, err)
		res := runWithMetar(t, m, "TAF LZA1 260800Z 2609/2618 31006KT CAVOK")

		vis := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
		assert.Equal(t, briefing.RatingPurple, *vis.Rating)
		require.NotNil(t, vis.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *vis.SubType)
		assert.NotContains(t, vis.Reason, ">= 10 km")

		cig := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
		assert.Equal(t, briefing.RatingPurple, *cig.Rating)
		require.NotNil(t, cig.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *cig.SubType)
	})

	t.Run("mixed BKN/// OVC030 and 9999 //// cap green at purple incomplete while red stands", func(t *testing.T) {
		t.Parallel()
		mCap, err := weather.ParseMetar("METAR LZA1 260900Z AUTO 31006KT 9999 //// BKN/// OVC030 04/M02 Q1022", now)
		require.NoError(t, err)
		resCap := runWithMetar(t, mCap, "TAF LZA1 260800Z 2609/2618 31006KT CAVOK")

		vis := findCheck(t, resCap.Findings, "LZA1", rules.CheckVisibility)
		assert.Equal(t, briefing.RatingPurple, *vis.Rating)
		require.NotNil(t, vis.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *vis.SubType)

		cig := findCheck(t, resCap.Findings, "LZA1", rules.CheckCeiling)
		assert.Equal(t, briefing.RatingPurple, *cig.Rating)
		require.NotNil(t, cig.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *cig.SubType)

		mRed, err := weather.ParseMetar("METAR LZA1 260900Z AUTO 31006KT 4000 //// BKN/// OVC012 04/M02 Q1022", now)
		require.NoError(t, err)
		resRed := runWithMetar(t, mRed, "TAF LZA1 260800Z 2609/2618 31006KT CAVOK")

		assert.Equal(t, briefing.RatingRed, *findCheck(t, resRed.Findings, "LZA1", rules.CheckVisibility).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resRed.Findings, "LZA1", rules.CheckCeiling).Rating)
	})
}

func TestEvaluate_AutoPresentWeatherSensorAndSkippedLines(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	t.Run("AUTO // emits not_checked and caps green hazards while //////CB stays red", func(t *testing.T) {
		t.Parallel()
		resClean, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z AUTO 31006KT 9999 // FEW045 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.True(t, hasNotCheckedItem(
			resClean.NotChecked,
			"present weather sensor inoperative (//)",
			briefing.ReasonMissing,
		))
		ts := findCheck(t, resClean.Findings, "LZA1", rules.CheckThunderstorm)
		assert.Equal(t, briefing.RatingPurple, *ts.Rating)
		require.NotNil(t, ts.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *ts.SubType)

		fz := findCheck(t, resClean.Findings, "LZA1", rules.CheckFreezingPrecip)
		assert.Equal(t, briefing.RatingPurple, *fz.Rating)
		require.NotNil(t, fz.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *fz.SubType)

		resCB, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z AUTO 31006KT 9999 // //////CB 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingRed, *findCheck(t, resCB.Findings, "LZA1", rules.CheckThunderstorm).Rating)
		assert.Equal(t, briefing.RatingPurple, *findCheck(t, resCB.Findings, "LZA1", rules.CheckFreezingPrecip).Rating)
		assert.Equal(t, briefing.RatingPurple, *findCheck(t, resCB.Findings, "LZA1", rules.CheckCeiling).Rating)
	})

	t.Run("SelectLatestMetar skipped unparseable lines bar green", func(t *testing.T) {
		t.Parallel()
		rawMulti := "METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022\nBAD UNPARSEABLE LINE"
		m, err := weather.SelectLatestMetar(rawMulti, now)
		require.NoError(t, err)
		require.NotEmpty(t, m.SkippedUnparseableLines)

		taf, err := weather.ParseTaf("TAF LZA1 260800Z 2609/2618 31006KT CAVOK", now)
		require.NoError(t, err)

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{{
					Selected:       weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
					MetarFetched:   true,
					MetarFetchedAt: now,
					MetarRaw:       rawMulti,
					Metar:          m,
					TafFetched:     true,
					TafFetchedAt:   now,
					TafRaw:         taf.RawText,
					Taf:            taf,
				}},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
	})
}

func TestEvaluate_EscalationWindowAndDepartureMissingWind(t *testing.T) {
	t.Parallel()

	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	t.Run("escalation window VV/// //// // escalates green TAF to purple incomplete", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 7, 30)
		etd := utcTime(2026, time.December, 26, 10, 0)

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260700Z AUTO 31006KT //// // VV/// 04/M02 Q1022",
						"TAF LZA1 260500Z 2606/2706 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		for _, code := range []string{
			rules.CheckCeiling,
			rules.CheckVisibility,
			rules.CheckThunderstorm,
			rules.CheckFreezingPrecip,
		} {
			f := findCheck(t, res.Findings, "LZA1", code)
			assert.Equal(t, briefing.RatingPurple, *f.Rating, code)
			require.NotNil(t, f.SubType, code)
			assert.Equal(t, briefing.SubTypeIncomplete, *f.SubType, code)
		}
	})

	t.Run("green escalation METAR does not shorten TAF stale_at", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 7, 0)
		etd := utcTime(2026, time.December, 26, 10, 0)

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260615Z 31006KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260500Z 2606/2706 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
		// the escalation METAR would be stale at 07:45, the TAF at 06:00 the next day; green ends at ETD minus 2 h
		phaseStart := utcTime(2026, time.December, 26, 8, 0)
		for _, code := range []string{
			rules.CheckCeiling,
			rules.CheckVisibility,
			rules.CheckCrosswind,
			rules.CheckSurfaceWind,
		} {
			f := findCheck(t, res.Findings, "LZA1", code)
			require.NotNil(t, f.StaleAt, code)
			assert.Equal(t, phaseStart, *f.StaleAt, code)
		}
	})

	t.Run("escalation window /////KT escalates wind checks to purple incomplete", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 7, 30)
		etd := utcTime(2026, time.December, 26, 10, 0)

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260700Z AUTO /////KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260500Z 2606/2706 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		for _, code := range []string{
			rules.CheckCrosswind,
			rules.CheckTailwind,
			rules.CheckSurfaceWind,
			rules.CheckGustSpread,
		} {
			f := findCheck(t, res.Findings, "LZA1", code)
			assert.Equal(t, briefing.RatingPurple, *f.Rating, code)
			require.NotNil(t, f.SubType, code)
			assert.Equal(t, briefing.SubTypeIncomplete, *f.SubType, code)
		}
	})

	t.Run("departure phase /////KT and nil METAR wind cap wind checks at purple incomplete", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 9, 15)
		etd := utcTime(2026, time.December, 26, 10, 0)

		resSlash, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z AUTO /////KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		for _, code := range []string{
			rules.CheckCrosswind,
			rules.CheckTailwind,
			rules.CheckSurfaceWind,
			rules.CheckGustSpread,
		} {
			f := findCheck(t, resSlash.Findings, "LZA1", code)
			assert.Equal(t, briefing.RatingPurple, *f.Rating, code)
			require.NotNil(t, f.SubType, code)
			assert.Equal(t, briefing.SubTypeIncomplete, *f.SubType, code)
		}

		// also test omitted wind group where Elements.Wind is nil
		mNilWind, err := weather.ParseMetar("METAR LZA1 260900Z CAVOK 04/M02 Q1022", now)
		require.NoError(t, err)
		require.Nil(t, mNilWind.Elements.Wind)
		taf, err := weather.ParseTaf("TAF LZA1 260800Z 2609/2618 31006KT CAVOK", now)
		require.NoError(t, err)

		resNilWind, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{{
					Selected:       weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
					MetarFetched:   true,
					MetarFetchedAt: now,
					MetarRaw:       mNilWind.RawText,
					Metar:          mNilWind,
					TafFetched:     true,
					TafFetchedAt:   now,
					TafRaw:         taf.RawText,
					Taf:            taf,
				}},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		for _, code := range []string{
			rules.CheckCrosswind,
			rules.CheckTailwind,
			rules.CheckSurfaceWind,
			rules.CheckGustSpread,
		} {
			f := findCheck(t, resNilWind.Findings, "LZA1", code)
			assert.Equal(t, briefing.RatingPurple, *f.Rating, code)
			require.NotNil(t, f.SubType, code)
			assert.Equal(t, briefing.SubTypeIncomplete, *f.SubType, code)
		}
	})
}

func TestEvaluate_GoverningWindValuesAndZeroMinima(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	t.Run("METAR 31008KT and TAF 31012G28KT report governing surface wind and gust spread values", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31008KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31012G28KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		sw := findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind)
		assert.Equal(t, briefing.RatingRed, *sw.Rating)
		assert.InDelta(t, 28.0, sw.Values["raw_value"], 1e-9)

		gs := findCheck(t, res.Findings, "LZA1", rules.CheckGustSpread)
		assert.Equal(t, briefing.RatingRed, *gs.Rating)
		assert.InDelta(t, 16.0, gs.Values["raw_value"], 1e-9)
	})

	t.Run("METAR 31005KT and TAF TEMPO 04015KT report governing wind on wind dial", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31005KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31005KT CAVOK TEMPO 2609/2612 04015KT",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingRed, *xw.Rating)
		assert.InDelta(t, 40.0, xw.Values["wind_dir_true_deg"], 1e-9)
		assert.InDelta(t, 15.0, xw.Values["wind_speed_kt"], 1e-9)
	})

	t.Run("METAR 31005KT and TAF TEMPO VRB07KT report governing tailwind values", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31005KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31005KT CAVOK TEMPO 2609/2612 VRB07KT",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		tw := findCheck(t, res.Findings, "LZA1", rules.CheckTailwind)
		assert.Equal(t, briefing.RatingAmber, *tw.Rating)
		assert.InDelta(t, 7.0, tw.Values["steady_tailwind_kt"], 1e-9)
		assert.Equal(t, 7, tw.Values["steady_tailwind_display_kt"])
	})

	t.Run("explicit zero personal tailwind minimum is honored", func(t *testing.T) {
		t.Parallel()
		zeroTW := defaultMinima()
		zeroTW.Data.TailwindGreenMaxKt = 0
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: zeroTW, Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z VRB02KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 VRB02KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		tw := findCheck(t, res.Findings, "LZA1", rules.CheckTailwind)
		assert.Equal(t, briefing.RatingAmber, *tw.Rating)
		assert.InDelta(t, 2.0, tw.Values["steady_tailwind_kt"], 1e-9)
	})
}

func TestEvaluate_SpecRegressionCases(t *testing.T) {
	t.Parallel()

	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	t.Run("mixed BECMG improving fog and deteriorating crosswind", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 6, 0)
		tafRaw := "TAF LZA1 260500Z 2606/2618 31005KT 0400 FG VV001 BECMG 2609/2611 04016KT 9999 FEW045"

		// transition only overlaps window; settled segment starts at 11:00 outside core
		etdTrans := utcTime(2026, time.December, 26, 10, 0)
		resTrans, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etdTrans,
			ETDBeforeMin: 15, ETDAfterMin: 30, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role:        briefing.RoleQuickCheck,
				Aerodrome:   primaryFieldRef(),
				Runways:     primaryFieldRunways(),
				TargetTime:  etdTrans,
				WindowStart: etdTrans.Add(-15 * time.Minute),
				WindowEnd:   etdTrans.Add(30 * time.Minute),
				CoreStart:   etdTrans.Add(-15 * time.Minute),
				CoreEnd:     etdTrans.Add(30 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "", tafRaw),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingRed, *findCheck(t, resTrans.Findings, "LZA1", rules.CheckVisibility).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resTrans.Findings, "LZA1", rules.CheckCeiling).Rating)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, resTrans.Findings, "LZA1", rules.CheckCrosswind).Rating)

		// settled segment overlaps core window so deteriorating crosswind reaches red
		etdSettled := utcTime(2026, time.December, 26, 10, 30)
		resSettled, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etdSettled,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role:        briefing.RoleQuickCheck,
				Aerodrome:   primaryFieldRef(),
				Runways:     primaryFieldRunways(),
				TargetTime:  etdSettled,
				WindowStart: etdSettled.Add(-15 * time.Minute),
				WindowEnd:   etdSettled.Add(60 * time.Minute),
				CoreStart:   etdSettled.Add(-15 * time.Minute),
				CoreEnd:     etdSettled.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "", tafRaw),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resSettled.Findings, "LZA1", rules.CheckCrosswind).Rating)
	})

	t.Run("no covering own or reference TAF with current METAR yields purple incomplete", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 9, 15)
		etd := utcTime(2026, time.December, 26, 10, 0)

		rep := makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
			"METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
			"",
		)
		rep.TafFetched = true
		rep.TafFetchedAt = now

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{rep},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
		assert.Equal(t, briefing.RatingPurple, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating)
		assert.Equal(t, briefing.RatingPurple, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
	})

	t.Run("unverified registration with verified type emits not_checked and keeps green crosswind", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 9, 15)
		etd := utcTime(2026, time.December, 26, 10, 0)
		ac := confirmedAircraft(17)
		ac.RegUnverified = true
		ac.TypeUnverified = false

		resNormal, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: ac,
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		xw := findCheck(t, resNormal.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingGreen, *xw.Rating)
		unverifiedAC, ok := xw.Values["unverified_aircraft"].(bool)
		require.True(t, ok)
		assert.False(t, unverifiedAC)
		assert.True(t, hasNotCheckedItem(
			resNormal.NotChecked,
			"aircraft registration profile ZZ-TST1 (unverified)",
			briefing.ReasonMissing,
		))
		foundRegUnverified := false
		for _, ref := range resNormal.References {
			if ref.Label == "registration:ZZ-TST1" && ref.Unverified {
				foundRegUnverified = true
			}
		}
		assert.True(t, foundRegUnverified)

		// weather outage path must also emit the unverified registration not_checked item
		resOutage, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: ac,
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{{
					Selected:       weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
					MetarFetched:   true,
					MetarFetchedAt: now,
					MetarFetchErr:  errors.New("timeout"),
					TafFetched:     true,
					TafFetchedAt:   now,
					TafFetchErr:    errors.New("timeout"),
				}},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		assert.True(t, hasNotCheckedItem(
			resOutage.NotChecked,
			"aircraft registration profile ZZ-TST1 (unverified)",
			briefing.ReasonMissing,
		))
	})
}

func TestEvaluate_SteadyPersonalAndGustRed(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	t.Run("crosswind steady above personal and gust above red returns amber exceeds_red", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 04011G18KT 9999 SCT045 05/M03 Q1018",
						"TAF LZA1 260800Z 2609/2618 04011G18KT 9999 SCT045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingAmber, *xw.Rating)
		assert.Nil(t, xw.SubType)
		require.NotNil(t, xw.Basis)
		assert.Equal(t, briefing.BasisPersonal, *xw.Basis)
		assert.True(t, xw.ExceedsRed)
		assert.NotContains(t, xw.Reason, "OK")
		assert.Equal(t, rules.CheckCrosswind, *res.Findings[0].CheckCode)
	})

	t.Run("tailwind steady above personal and gust above red returns amber exceeds_red", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z VRB06G11KT 9999 SCT045 05/M03 Q1018",
						"TAF LZA1 260800Z 2609/2618 VRB06G11KT 9999 SCT045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		tw := findCheck(t, res.Findings, "LZA1", rules.CheckTailwind)
		assert.Equal(t, briefing.RatingAmber, *tw.Rating)
		assert.Nil(t, tw.SubType)
		require.NotNil(t, tw.Basis)
		assert.Equal(t, briefing.BasisPersonal, *tw.Basis)
		assert.True(t, tw.ExceedsRed)
		assert.NotContains(t, tw.Reason, "OK")
	})
}

func TestEvaluate_MissingPrevailingTafWind(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 23, 45)
	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	t.Run("prevailing FM omitting wind triggers partial wind gap", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"",
						"TAF LZA1 260800Z 2609/2709 31006KT CAVOK FM270000 CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		for _, code := range []string{
			rules.CheckCrosswind,
			rules.CheckTailwind,
			rules.CheckSurfaceWind,
			rules.CheckGustSpread,
		} {
			f := findCheck(t, res.Findings, "LZA1", code)
			assert.Equal(t, briefing.RatingPurple, *f.Rating)
			require.NotNil(t, f.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *f.SubType)
		}
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonMissing))
	})

	t.Run("prevailing BASE omitting wind yields unknown wind checks", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"",
						"TAF LZA1 260800Z 2609/2709 CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		for _, code := range []string{
			rules.CheckCrosswind,
			rules.CheckTailwind,
			rules.CheckSurfaceWind,
			rules.CheckGustSpread,
		} {
			f := findCheck(t, res.Findings, "LZA1", code)
			assert.Equal(t, briefing.RatingUnknown, *f.Rating)
		}
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonMissing))
	})

	t.Run("BECMG transition with missing before wind triggers partial wind gap", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"",
						"TAF LZA1 260800Z 2609/2709 CAVOK BECMG 2700/2702 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingPurple, *xw.Rating)
		require.NotNil(t, xw.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *xw.SubType)
	})
}

func TestEvaluate_ZeroWidthWindowAtExactTafValidFrom(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 25, 22, 0)
	etd := utcTime(2026, time.December, 26, 11, 0)
	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
		ETDBeforeMin: 0, ETDAfterMin: 0, TimeDisplay: "utc",
		Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
		Aerodromes: []briefing.AerodromeEvalInput{{
			Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
			TargetTime: etd, WindowStart: etd, WindowEnd: etd,
			CoreStart: etd, CoreEnd: etd,
			Stations: []briefing.StationReportInput{
				makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
					"",
					"TAF LZA1 252100Z 2611/2711 31006KT CAVOK",
				),
			},
		}},
		Rules: loadTestRules(t),
	})
	require.NoError(t, err)

	assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
	assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating)
	assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating)
	assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
}

func TestEvaluate_MutatingRulesFlipsRatings(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"metar", "taf"}}

	baseInput := func(r *rules.Rules, metarRaw, tafRaw string, flightETD time.Time) briefing.EvalInput {
		return briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: flightETD,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: flightETD, WindowStart: flightETD.Add(-15 * time.Minute),
				WindowEnd: flightETD.Add(60 * time.Minute), CoreStart: flightETD.Add(-15 * time.Minute),
				CoreEnd: flightETD.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, metarRaw, tafRaw),
				},
			}},
			Rules: r,
		}
	}

	t.Run("mutated ceiling legal red limit flips amber to red", func(t *testing.T) {
		t.Parallel()
		rDefault := loadTestRules(t)
		rStrict := loadTestRules(t)
		rStrict.Fixed.CeilingLegalRedFt = 2000

		metar := "METAR LZA1 260900Z 31006KT 9999 BKN018 04/M02 Q1022"
		taf := "TAF LZA1 260800Z 2609/2618 31006KT 9999 BKN018"

		resDefault, err := evaluateChecked(t, baseInput(rDefault, metar, taf, etd))
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, resDefault.Findings, "LZA1", rules.CheckCeiling).Rating)

		resStrict, err := evaluateChecked(t, baseInput(rStrict, metar, taf, etd))
		require.NoError(t, err)
		ceil := findCheck(t, resStrict.Findings, "LZA1", rules.CheckCeiling)
		assert.Equal(t, briefing.RatingRed, *ceil.Rating)
		assert.Equal(t, 2000, ceil.Values["red_limit_ft"])
		assert.Contains(t, ceil.Reason, "2,000 ft")
	})

	t.Run("mutated tailwind safety red limit flips amber to red", func(t *testing.T) {
		t.Parallel()
		rDefault := loadTestRules(t)
		rStrict := loadTestRules(t)
		rStrict.Fixed.TailwindSafetyRedKt = 7.0

		metar := "METAR LZA1 260900Z VRB08KT 9999 FEW045 04/M02 Q1022"
		taf := "TAF LZA1 260800Z 2609/2618 VRB08KT 9999 FEW045"

		resDefault, err := evaluateChecked(t, baseInput(rDefault, metar, taf, etd))
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, resDefault.Findings, "LZA1", rules.CheckTailwind).Rating)

		resStrict, err := evaluateChecked(t, baseInput(rStrict, metar, taf, etd))
		require.NoError(t, err)
		tw := findCheck(t, resStrict.Findings, "LZA1", rules.CheckTailwind)
		assert.Equal(t, briefing.RatingRed, *tw.Rating)
		assert.InDelta(t, 7.0, tw.Values["red_limit_kt"], 1e-9)
	})

	t.Run("mutated daylight sunset margin flips green to amber", func(t *testing.T) {
		t.Parallel()
		rDefault := loadTestRules(t)
		rStrict := loadTestRules(t)
		rStrict.Fixed.DaylightSunsetMarginMin = 120

		// sunset at LZA1 on Dec 26 is ~15:30Z, so 13:30Z + 60m = 14:30Z (~60m before sunset)
		lateETD := utcTime(2026, time.December, 26, 13, 30)
		metar := "METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022"
		taf := "TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045"

		resDefault, err := evaluateChecked(t, baseInput(rDefault, metar, taf, lateETD))
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingGreen, *findCheck(t, resDefault.Findings, "LZA1", rules.CheckDaylight).Rating)

		resStrict, err := evaluateChecked(t, baseInput(rStrict, metar, taf, lateETD))
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, resStrict.Findings, "LZA1", rules.CheckDaylight).Rating)
	})

	t.Run("rules reference and computed metadata record jurisdiction and version", func(t *testing.T) {
		t.Parallel()
		r := loadTestRules(t)
		res, err := evaluateChecked(t, baseInput(
			r,
			"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022",
			"TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045",
			etd,
		))
		require.NoError(t, err)

		var rulesRef *briefing.SnapshotReference
		for i := range res.References {
			if res.References[i].Kind == briefing.ReferenceKindRules {
				rulesRef = &res.References[i]
				break
			}
		}
		require.NotNil(t, rulesRef)
		assert.Equal(t, r.Jurisdiction+"/"+r.Version, rulesRef.Label)
		assert.Equal(t, r.SHA256, rulesRef.Hash)
		assert.Equal(t, r.Jurisdiction, res.Computed["rules_jurisdiction"])
		assert.Equal(t, r.Version, res.Computed["rules_version"])
	})
}

func TestEvaluate_SafetyHardeningWeatherGroups(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	t.Run("out-of-validity TAF TEMPO and FM bar green", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			tafRaw string
		}{
			{
				name:   "out-of-validity TEMPO",
				tafRaw: "TAF LZA1 260800Z 2609/2618 31006KT CAVOK TEMPO 2619/2622 2000 TSRA BKN008CB",
			},
			{
				name:   "out-of-validity FM",
				tafRaw: "TAF LZA1 260800Z 2609/2618 31006KT CAVOK FM261900 31035KT 1000 BKN005",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				res, err := evaluateChecked(t, briefing.EvalInput{
					NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
					ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
					Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
					Aerodromes: []briefing.AerodromeEvalInput{{
						Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
						TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
						WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
						CoreEnd: etd.Add(60 * time.Minute),
						Stations: []briefing.StationReportInput{
							makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
								"METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
								tc.tafRaw,
							),
						},
					}},
					Rules: loadTestRules(t),
				})
				require.NoError(t, err)
				assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
				require.NotNil(t, res.AutoDirection.SubType)
				assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
				assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
			})
		}
	})

	t.Run("out-of-validity flag alone without tokens bars green", func(t *testing.T) {
		t.Parallel()
		rep := makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
			"METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
			"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
		)
		rep.Taf.HasOutOfValidityGroup = true

		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
				CoreEnd:  etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{rep},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("contradictory weather groups keep red and flag conflict", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			metarRaw string
			redCheck string
		}{
			{
				name:     "low vis and VV001 followed by CAVOK",
				metarRaw: "METAR LZA1 260900Z 31006KT 0300 FG VV001 CAVOK 04/M02 Q1022",
				redCheck: rules.CheckCeiling,
			},
			{
				name:     "strong wind followed by calm wind",
				metarRaw: "METAR LZA1 260900Z 27035G45KT 00000KT 9999 FEW045 04/M02 Q1022",
				redCheck: rules.CheckSurfaceWind,
			},
			{
				name:     "TSRA followed by CAVOK",
				metarRaw: "METAR LZA1 260900Z 31006KT 9999 TSRA CAVOK 04/M02 Q1022",
				redCheck: rules.CheckThunderstorm,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				res, err := evaluateChecked(t, briefing.EvalInput{
					NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
					ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
					Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
					Aerodromes: []briefing.AerodromeEvalInput{{
						Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
						TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
						WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
						CoreEnd: etd.Add(60 * time.Minute),
						Stations: []briefing.StationReportInput{
							makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
								tc.metarRaw,
								"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
							),
						},
					}},
					Rules: loadTestRules(t),
				})
				require.NoError(t, err)
				assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
				assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", tc.redCheck).Rating)
				assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
			})
		}
	})

	t.Run("METAR without dewpoint emits purple incomplete and missing reason", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
				CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31006KT CAVOK ///// Q1022",
						"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)

		dp := findCheck(t, res.Findings, "LZA1", rules.CheckDewpointSpread)
		assert.Equal(t, briefing.RatingPurple, *dp.Rating)
		require.NotNil(t, dp.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *dp.SubType)
		assert.Contains(t, dp.Reason, "METAR missing temperature/dewpoint")

		foundMissing := false
		for _, nc := range res.NotChecked {
			assert.NotContains(t, nc.Item, "TAF has no T/Td")
			if nc.Reason == briefing.ReasonMissing && strings.Contains(nc.Item, "METAR missing temperature/dewpoint") {
				foundMissing = true
			}
		}
		assert.True(t, foundMissing)
	})

	t.Run("distant proxy supplying only dewpoint spread caps dewpoint check at purple incomplete", func(t *testing.T) {
		t.Parallel()
		// own station has covering TAF and METAR without T/Td; distant proxy supplies green T/Td
		stRef := weather.Station{
			ICAO: "LZA4", Lat: 45.35, Lon: 12.70, ElevationFt: 800,
			Reports: []string{"metar", "taf"},
			Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
		}
		stDist := weather.Station{
			ICAO: "LZD9", Lat: 46.20, Lon: 13.50, ElevationFt: 800,
			Reports: []string{"metar"},
			Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
		}
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
				CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stRef, weather.StationCategoryReference, 12.0, 45, 0, now,
						"METAR LZA4 260900Z 31006KT CAVOK ///// Q1022",
						"TAF LZA4 260800Z 2609/2618 31006KT CAVOK",
					),
					makeStationReport(t, stDist, weather.StationCategoryDistantProxy, 60.0, 50, 0, now,
						"METAR LZD9 260900Z 31006KT CAVOK 12/04 Q1022",
						"",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		// ceiling and visibility come from reference station so they remain green
		assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating)
		assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating)

		// dewpoint spread only came from distant proxy LZD9 so it caps at purple incomplete
		dp := findCheck(t, res.Findings, "LZA1", rules.CheckDewpointSpread)
		assert.Equal(t, briefing.RatingPurple, *dp.Rating)
		require.NotNil(t, dp.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *dp.SubType)
		assert.Contains(t, dp.Reason, "LZD9")
		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
	})

	t.Run("partial slash hazard tokens rate red", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			metarRaw string
			redCheck string
		}{
			{
				name:     "unknown cover with CB",
				metarRaw: "METAR LZA1 260900Z 31006KT 9999 ///025CB 04/M02 Q1022",
				redCheck: rules.CheckThunderstorm,
			},
			{
				name:     "unknown direction with high wind and gust",
				metarRaw: "METAR LZA1 260900Z ///35G48KT 9999 FEW045 04/M02 Q1022",
				redCheck: rules.CheckSurfaceWind,
			},
			{
				name:     "gust-only wind preserves red gust hazard",
				metarRaw: "METAR LZA1 260900Z 240//G48KT 9999 FEW045 04/M02 Q1022",
				redCheck: rules.CheckSurfaceWind,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				res, err := evaluateChecked(t, briefing.EvalInput{
					NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
					ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
					Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
					Aerodromes: []briefing.AerodromeEvalInput{{
						Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
						TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
						WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
						CoreEnd: etd.Add(60 * time.Minute),
						Stations: []briefing.StationReportInput{
							makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
								tc.metarRaw,
								"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
							),
						},
					}},
					Rules: loadTestRules(t),
				})
				require.NoError(t, err)
				assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
				assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", tc.redCheck).Rating)
			})
		}
	})

	t.Run("lower station VV001 clamps ceiling display to 0 ft while preserving raw value and red", func(t *testing.T) {
		t.Parallel()
		stLower := weather.Station{
			ICAO: "LZA4", Lat: 45.30, Lon: 12.50, ElevationFt: 620,
			Reports: []string{"metar", "taf"},
			Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
		}
		// field is 800 ft, station is 620 ft (-180 ft), VV001 (100 ft) adjusts to -80 ft
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
				CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stLower, weather.StationCategoryReference, 10.0, 45, -180, now,
						"METAR LZA4 260900Z 31006KT 0400 FG VV001 02/02 Q1022",
						"TAF LZA4 260800Z 2609/2618 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
		assert.Equal(t, briefing.RatingRed, *ceil.Rating)
		assert.Equal(t, -80, ceil.Values["ceiling_at_field_ft"])
		assert.Equal(t, 0, ceil.Values["ceiling_display_ft"])
		assert.Contains(t, ceil.Reason, "CIG 0 ft")
		assert.NotContains(t, ceil.Reason, "-80")
	})
}

func TestEvaluate_SafetyHardeningWindowsAndMetadata(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	t.Run("past departure window caps green checks at purple incomplete and records stale gap", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC:              now,
			FlightKind:          briefing.FlightKindQuickCheck,
			ETD:                 etd,
			ETDBeforeMin:        15,
			ETDAfterMin:         60,
			PastDepartureWindow: true,
			TimeDisplay:         "utc",
			Seed:                validSeed(),
			Minima:              defaultMinima(),
			Aircraft:            confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
				CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
		assert.Equal(t, res.AutoDirection, res.Overall)

		for _, f := range res.Findings {
			if f.Kind == briefing.KindCheck && f.Rating != nil {
				assert.NotEqual(t, briefing.RatingGreen, *f.Rating)
			}
		}

		assert.True(t, hasNotCheckedEntry(
			res.NotChecked,
			briefing.ReasonStale,
			"departure window has already ended",
		))
	})

	t.Run("missing pinned station emits not_checked missing item", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
				CoreEnd:               etd.Add(60 * time.Minute),
				MissingPinnedStations: []string{"LZZX"},
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.True(t, hasNotCheckedEntry(
			res.NotChecked,
			briefing.ReasonMissing,
			"pinned station LZZX not found in active reference seed",
		))
	})

	t.Run("later_features includes planned altitude vs aircraft capability", func(t *testing.T) {
		t.Parallel()
		r := loadTestRules(t)
		found := false
		for _, lf := range r.LaterFeatures {
			if lf.Item == "Planned altitude vs aircraft capability" {
				found = true
				break
			}
		}
		assert.True(t, found)
	})
}

func TestEvaluate_PartialUnknownWind(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	cases := []struct {
		name     string
		metarRaw string
		tafRaw   string
	}{
		{
			name:     "METAR partial-unknown wind ///04KT with clean TAF",
			metarRaw: "METAR LZA1 260900Z ///04KT 9999 FEW045 04/M02 Q1022",
			tafRaw:   "TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045",
		},
		{
			name:     "clean METAR with TAF TEMPO ///04KT",
			metarRaw: "METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022",
			tafRaw:   "TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045 TEMPO 2609/2612 ///04KT",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res, err := evaluateChecked(t, briefing.EvalInput{
				NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
				ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
				Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
				Aerodromes: []briefing.AerodromeEvalInput{{
					Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
					TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
					WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
					CoreEnd: etd.Add(60 * time.Minute),
					Stations: []briefing.StationReportInput{
						makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, tc.metarRaw, tc.tafRaw),
					},
				}},
				Rules: loadTestRules(t),
			})
			require.NoError(t, err)

			assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
			require.NotNil(t, res.AutoDirection.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
			assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))

			for _, code := range []string{
				rules.CheckCrosswind,
				rules.CheckTailwind,
				rules.CheckSurfaceWind,
				rules.CheckGustSpread,
				rules.CheckCeiling,
				rules.CheckVisibility,
				rules.CheckThunderstorm,
				rules.CheckFreezingPrecip,
			} {
				f := findCheck(t, res.Findings, "LZA1", code)
				assert.Equal(t, briefing.RatingPurple, *f.Rating, "check %s must be purple", code)
				require.NotNil(t, f.SubType, "check %s must have sub_type", code)
				assert.Equal(t, briefing.SubTypeIncomplete, *f.SubType, "check %s must be incomplete", code)
			}

			xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
			assert.Contains(t, xw.Reason, "wind direction unknown")
			ends, ok := xw.Values["runway_ends"].([]map[string]any)
			require.True(t, ok)
			require.NotEmpty(t, ends)
			for _, end := range ends {
				assert.NotEqual(t, briefing.RatingGreen, end["rating"])
			}
		})
	}
}

func TestEvaluate_OutOfValidityTafGroups(t *testing.T) {
	t.Parallel()

	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	cases := []struct {
		name      string
		now       time.Time
		etd       time.Time
		metarRaw  string
		tafRaw    string
		redChecks []string
	}{
		{
			name:     "FM before TAF validity preserves red hazards and flags out_of_validity",
			now:      utcTime(2026, time.December, 26, 9, 15),
			etd:      utcTime(2026, time.December, 26, 10, 0),
			metarRaw: "METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022",
			tafRaw:   "TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045 FM260830 27040KT 0500 +TSRA OVC003CB",
			redChecks: []string{
				rules.CheckCeiling, rules.CheckVisibility, rules.CheckThunderstorm,
				rules.CheckSurfaceWind, rules.CheckCrosswind,
			},
		},
		{
			name:     "BECMG starting before TAF validity preserves red hazards and flags out_of_validity",
			now:      utcTime(2026, time.December, 26, 9, 15),
			etd:      utcTime(2026, time.December, 26, 10, 0),
			metarRaw: "METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022",
			tafRaw:   "TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045 BECMG 2608/2610 27040KT 0500 +FZRA OVC003",
			redChecks: []string{
				rules.CheckCeiling, rules.CheckVisibility, rules.CheckFreezingPrecip,
				rules.CheckSurfaceWind, rules.CheckCrosswind,
			},
		},
		{
			name:     "BECMG starting inside and ending outside validity preserves red hazards and flags out_of_validity",
			now:      utcTime(2026, time.December, 26, 16, 0),
			etd:      utcTime(2026, time.December, 26, 16, 30),
			metarRaw: "METAR LZA1 261550Z 31006KT 9999 FEW045 04/M02 Q1022",
			tafRaw:   "TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045 BECMG 2616/2620 27040KT 0500 +TSRA OVC003CB",
			redChecks: []string{
				rules.CheckCeiling, rules.CheckVisibility, rules.CheckThunderstorm,
				rules.CheckSurfaceWind, rules.CheckCrosswind,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res, err := evaluateChecked(t, briefing.EvalInput{
				NowUTC: tc.now, FlightKind: briefing.FlightKindQuickCheck, ETD: tc.etd,
				ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
				Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
				Aerodromes: []briefing.AerodromeEvalInput{{
					Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
					TargetTime: tc.etd, WindowStart: tc.etd.Add(-15 * time.Minute),
					WindowEnd: tc.etd.Add(60 * time.Minute), CoreStart: tc.etd.Add(-15 * time.Minute),
					CoreEnd: tc.etd.Add(60 * time.Minute),
					Stations: []briefing.StationReportInput{
						makeStationReport(
							t, stOwn, weather.StationCategoryOwn, 0, 0, 0, tc.now, tc.metarRaw, tc.tafRaw,
						),
					},
				}},
				Rules: loadTestRules(t),
			})
			require.NoError(t, err)

			assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
			for _, code := range tc.redChecks {
				assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", code).Rating,
					"expected %s red", code)
			}
			foundOOV := false
			for _, nc := range res.NotChecked {
				if nc.Reason == briefing.ReasonUnknownGroup && strings.Contains(nc.Item, "out_of_validity") {
					foundOOV = true
				}
			}
			assert.True(t, foundOOV, "expected unknown_group with out_of_validity diagnostic")
		})
	}
}

func TestEvaluate_ConflictingAndPartialWindHardening(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	evalMetar := func(t *testing.T, metarRaw string) briefing.EvalResult {
		t.Helper()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
				CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						metarRaw,
						"TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return res
	}

	t.Run("repeated variable wind 31014KT 040V220 290V320 rates crosswind RED and flags conflict", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{
			"METAR LZA1 260900Z 31014KT 040V220 290V320 9999 FEW045 04/M02 Q1022",
			"METAR LZA1 260900Z 31014KT 290V320 040V220 9999 FEW045 04/M02 Q1022",
		} {
			res := evalMetar(t, raw)
			xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
			assert.Equal(t, briefing.RatingRed, *xw.Rating)
			assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
		}
	})

	t.Run("contradictory wind 31006G24KT 31022KT rates gust_spread RED 18 kt and flags conflict", func(t *testing.T) {
		t.Parallel()
		res := evalMetar(t, "METAR LZA1 260900Z 31006G24KT 31022KT 9999 FEW045 04/M02 Q1022")
		gs := findCheck(t, res.Findings, "LZA1", rules.CheckGustSpread)
		assert.Equal(t, briefing.RatingRed, *gs.Rating)
		assert.InDelta(t, 18.0, gs.Values["raw_value"], 1e-6)
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("gust-only wind 240//G48KT states steady is unknown and never says XW steady 0 kt OK", func(t *testing.T) {
		t.Parallel()
		res := evalMetar(t, "METAR LZA1 260900Z 240//G48KT 9999 FEW045 04/M02 Q1022")
		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		assert.NotContains(t, xw.Reason, "XW steady 0 kt OK")
		assert.Contains(t, strings.ToLower(xw.Reason), "steady unknown")
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})
}

func TestEvaluate_MetarTrends(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	evalWithWindow := func(t *testing.T, metarRaw string, wStart, wEnd, cStart, cEnd time.Time) briefing.EvalResult {
		t.Helper()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: wStart, WindowEnd: wEnd,
				CoreStart: cStart, CoreEnd: cEnd,
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						metarRaw,
						"TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return res
	}

	t.Run("clean METAR ending in TEMPO 27040KT TSRA rates RED", func(t *testing.T) {
		t.Parallel()
		res := evalWithWindow(
			t,
			"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022 TEMPO 27040KT TSRA",
			etd.Add(-15*time.Minute), etd.Add(60*time.Minute),
			etd.Add(-15*time.Minute), etd.Add(60*time.Minute),
		)
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
	})

	t.Run("BECMG with FM, TL, and AT honors window overlap", func(t *testing.T) {
		t.Parallel()
		// FM1030: outside [09:15, 10:15] stays green, inside [10:30, 11:00] turns red
		resFMOut := evalWithWindow(
			t,
			"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022 BECMG FM1030 27040KT 0500 OVC003",
			utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 10, 15),
			utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 10, 15),
		)
		assert.Equal(t, briefing.RatingGreen, resFMOut.AutoDirection.Rating)

		resFMIn := evalWithWindow(
			t,
			"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022 BECMG FM1030 27040KT 0500 OVC003",
			utcTime(2026, time.December, 26, 10, 30), utcTime(2026, time.December, 26, 11, 0),
			utcTime(2026, time.December, 26, 10, 30), utcTime(2026, time.December, 26, 11, 0),
		)
		assert.Equal(t, briefing.RatingRed, resFMIn.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resFMIn.Findings, "LZA1", rules.CheckCeiling).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resFMIn.Findings, "LZA1", rules.CheckVisibility).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resFMIn.Findings, "LZA1", rules.CheckSurfaceWind).Rating)

		// TL1030: window [09:15, 10:00] is transition-only -> amber; [10:30, 11:00] is settled -> red
		resTLTrans := evalWithWindow(
			t,
			"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022 BECMG TL1030 27040KT 0500 OVC003",
			utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 10, 0),
			utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 10, 0),
		)
		assert.Equal(t, briefing.RatingAmber, resTLTrans.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, resTLTrans.Findings, "LZA1", rules.CheckCeiling).Rating)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, resTLTrans.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Contains(t, findCheck(t, resTLTrans.Findings, "LZA1", rules.CheckSurfaceWind).Reason, "LZA1 METAR")

		resTLSettled := evalWithWindow(
			t,
			"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022 BECMG TL1030 27040KT 0500 OVC003",
			utcTime(2026, time.December, 26, 10, 30), utcTime(2026, time.December, 26, 11, 0),
			utcTime(2026, time.December, 26, 10, 30), utcTime(2026, time.December, 26, 11, 0),
		)
		assert.Equal(t, briefing.RatingRed, resTLSettled.AutoDirection.Rating)

		// AT1030: before AT stays green, at/after AT turns red
		resATOut := evalWithWindow(
			t,
			"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022 BECMG AT1030 27040KT TSRA",
			utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 10, 15),
			utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 10, 15),
		)
		assert.Equal(t, briefing.RatingGreen, resATOut.AutoDirection.Rating)

		resATIn := evalWithWindow(
			t,
			"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022 BECMG AT1030 27040KT TSRA",
			utcTime(2026, time.December, 26, 10, 15), utcTime(2026, time.December, 26, 11, 0),
			utcTime(2026, time.December, 26, 10, 15), utcTime(2026, time.December, 26, 11, 0),
		)
		assert.Equal(t, briefing.RatingRed, resATIn.AutoDirection.Rating)
	})

	t.Run("improving BECMG on adverse base METAR never improves base", func(t *testing.T) {
		t.Parallel()
		res := evalWithWindow(
			t,
			"METAR LZA1 260900Z 27040KT 0500 +TSRA OVC003CB 04/M02 Q1022 BECMG 31006KT CAVOK",
			etd.Add(-15*time.Minute), etd.Add(60*time.Minute),
			etd.Add(-15*time.Minute), etd.Add(60*time.Minute),
		)
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
	})

	t.Run("NOSIG stays clean GREEN without spurious flag", func(t *testing.T) {
		t.Parallel()
		res := evalWithWindow(
			t,
			"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022 NOSIG",
			etd.Add(-15*time.Minute), etd.Add(60*time.Minute),
			etd.Add(-15*time.Minute), etd.Add(60*time.Minute),
		)
		assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
		assert.False(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("unreadable trend emits purple incomplete and unknown_group", func(t *testing.T) {
		t.Parallel()
		res := evalWithWindow(
			t,
			"METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022 TEMPO",
			etd.Add(-15*time.Minute), etd.Add(60*time.Minute),
			etd.Add(-15*time.Minute), etd.Add(60*time.Minute),
		)
		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})
}

func TestEvaluate_DisabledAndNonOKSeedStates(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stRef := weather.Station{
		ICAO: "LZA4", Lat: 45.35, Lon: 11.15, ElevationFt: 900,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	seedCases := []struct {
		name           string
		mutate         func(*briefing.SeedInfo)
		wantItemSubstr string
	}{
		{
			name:           "disabled seed source",
			mutate:         func(s *briefing.SeedInfo) { s.Enabled = false },
			wantItemSubstr: "disabled",
		},
		{
			name:           "stale seed source",
			mutate:         func(s *briefing.SeedInfo) { s.Status = briefing.InputStatusStale },
			wantItemSubstr: "stale",
		},
		{
			name:           "failed seed source",
			mutate:         func(s *briefing.SeedInfo) { s.Status = briefing.InputStatusFailed },
			wantItemSubstr: "failed",
		},
		{
			name:           "running seed source",
			mutate:         func(s *briefing.SeedInfo) { s.Status = "running" },
			wantItemSubstr: "running",
		},
		{
			name:           "missing seed source",
			mutate:         func(s *briefing.SeedInfo) { s.Status = briefing.InputStatusMissing },
			wantItemSubstr: "unavailable",
		},
	}

	for _, tc := range seedCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			seed := validSeed()
			tc.mutate(&seed)

			// uncontrolled field LZA3 using reference station LZA4 (elevation adjustment depends on seed)
			res, err := evaluateChecked(t, briefing.EvalInput{
				NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
				ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
				Seed: seed, Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
				Aerodromes: []briefing.AerodromeEvalInput{
					{
						Role:        briefing.RoleQuickCheck,
						Aerodrome:   uncontrolledFieldRef(),
						Runways:     uncontrolledFieldRunways(),
						TargetTime:  etd,
						WindowStart: etd.Add(-15 * time.Minute),
						WindowEnd:   etd.Add(60 * time.Minute),
						CoreStart:   etd.Add(-15 * time.Minute),
						CoreEnd:     etd.Add(60 * time.Minute),
						Stations: []briefing.StationReportInput{
							makeStationReport(t, stRef, weather.StationCategoryReference, 8.0, 45, -200, now,
								"METAR LZA4 260900Z 27006KT 9999 FEW045 04/M02 Q1022",
								"TAF LZA4 260800Z 2609/2618 27006KT 9999 FEW045",
							),
						},
					},
				},
				Rules: loadTestRules(t),
			})
			require.NoError(t, err)

			assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
			require.NotNil(t, res.AutoDirection.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)

			// seed-dependent checks (including non-own ceiling) must cap at purple incomplete
			for _, code := range []string{
				rules.CheckCrosswind,
				rules.CheckTailwind,
				rules.CheckDaylight,
				rules.CheckCeiling,
			} {
				f := findCheck(t, res.Findings, "LZA3", code)
				assert.Equal(t, briefing.RatingPurple, *f.Rating, "check %s must be purple", code)
				require.NotNil(t, f.SubType)
				assert.Equal(t, briefing.SubTypeIncomplete, *f.SubType)
			}

			// non-seed-dependent weather checks stay green
			assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA3", rules.CheckVisibility).Rating)
			assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA3", rules.CheckSurfaceWind).Rating)

			// not_checked carries truthful reason, never falsely claiming outside validity when dates are valid
			foundSeedNC := false
			for _, nc := range res.NotChecked {
				if strings.Contains(nc.Item, "Aerodrome and runway reference data") {
					foundSeedNC = true
					assert.Contains(t, strings.ToLower(nc.Item), tc.wantItemSubstr)
					assert.NotContains(t, nc.Item, "outside validity")
				}
			}
			assert.True(t, foundSeedNC)

			// runway_ends must not claim green when crosswind is capped at purple incomplete
			xw := findCheck(t, res.Findings, "LZA3", rules.CheckCrosswind)
			ends, ok := xw.Values["runway_ends"].([]map[string]any)
			require.True(t, ok)
			for _, end := range ends {
				assert.NotEqual(t, briefing.RatingGreen, end["rating"])
			}
		})
	}

	t.Run("disabled seed keeps red amber and purple judgement intact", func(t *testing.T) {
		t.Parallel()
		seed := validSeed()
		seed.Enabled = false

		// 22008G18KT on RWY 31/13: steady 8 kt OK, gust 18 kt >= 14 kt red -> purple judgement,
		// BKN018 -> amber ceiling, 0500 -> red visibility.
		stOwn := weather.Station{
			ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
			Reports: []string{"metar", "taf"},
			Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
		}
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: seed, Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
				CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260900Z 22008G18KT 0500 BKN018 04/M02 Q1022",
						"TAF LZA1 260800Z 2609/2618 22008G18KT 0500 BKN018",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)

		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating)
		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingPurple, *xw.Rating)
		require.NotNil(t, xw.SubType)
		assert.Equal(t, briefing.SubTypeJudgement, *xw.SubType)
		assert.True(t, xw.ExceedsRed)
		assert.Equal(t, briefing.RatingPurple, *findCheck(t, res.Findings, "LZA1", rules.CheckDaylight).Rating)
	})
}

func TestEvaluate_PastDepartureWindowCapsRunwayEnds(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC:              now,
		FlightKind:          briefing.FlightKindQuickCheck,
		ETD:                 etd,
		ETDBeforeMin:        15,
		ETDAfterMin:         60,
		PastDepartureWindow: true,
		TimeDisplay:         "utc",
		Seed:                validSeed(),
		Minima:              defaultMinima(),
		Aircraft:            confirmedAircraft(17),
		Aerodromes: []briefing.AerodromeEvalInput{{
			Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
			TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
			WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
			CoreEnd: etd.Add(60 * time.Minute),
			Stations: []briefing.StationReportInput{
				makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
					"METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
					"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
				),
			},
		}},
		Rules: loadTestRules(t),
	})
	require.NoError(t, err)

	xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
	assert.Equal(t, briefing.RatingPurple, *xw.Rating)
	ends, ok := xw.Values["runway_ends"].([]map[string]any)
	require.True(t, ok)
	require.NotEmpty(t, ends)
	for _, end := range ends {
		assert.NotEqual(t, briefing.RatingGreen, end["rating"])
		assert.Equal(t, briefing.RatingPurple, end["rating"])
		assert.Equal(t, briefing.SubTypeIncomplete, end["sub_type"])
	}
}

func TestEvaluate_VarWindOrderAndConflictingWinds(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 9, 30)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	evalWind := func(t *testing.T, windTokens string) briefing.EvalResult {
		t.Helper()
		metarRaw := "METAR LZA1 260900Z " + windTokens + " 9999 FEW045 04/M02 Q1022"
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
				WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
				CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						metarRaw,
						"TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return res
	}

	t.Run("13012KT 300V320 rates tailwind RED", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "13012KT 300V320")
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
	})

	t.Run("300V320 13012KT rates tailwind RED and flags unknown_group", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "300V320 13012KT")
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("040V220 31022KT rates crosswind and tailwind RED and flags unknown_group", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "040V220 31022KT")
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("040V220 31006KT never rates GREEN and flags unknown_group", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "040V220 31006KT")
		assert.NotEqual(t, briefing.RatingGreen, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingPurple, *xw.Rating)
		require.NotNil(t, xw.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *xw.SubType)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))

		// below 5 kt personal tailwind threshold, overall caps at PURPLE incomplete
		resLow := evalWind(t, "040V220 31004KT")
		assert.Equal(t, briefing.RatingPurple, resLow.AutoDirection.Rating)
		require.NotNil(t, resLow.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *resLow.AutoDirection.SubType)
		assert.True(t, hasNotCheckedReason(resLow.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("31006KT 13012KT rates tailwind RED and flags conflict", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "31006KT 13012KT")
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("31022KT 13012KT rates crosswind and tailwind RED and flags conflict", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "31022KT 13012KT")
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("31022KT 22012KT rates RED and flags conflict", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "31022KT 22012KT")
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("31006KT 040V220 31022KT rates RED and flags conflict", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "31006KT 040V220 31022KT")
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("31006G24KT 31022KT rates gust spread RED 18 kt and flags conflict", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "31006G24KT 31022KT")
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		gs := findCheck(t, res.Findings, "LZA1", rules.CheckGustSpread)
		assert.Equal(t, briefing.RatingRed, *gs.Rating)
		assert.InDelta(t, 18.0, gs.Values["raw_value"], 1e-6)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("300V320 040V220 13012KT evaluates both arcs for tailwind RED and crosswind AMBER", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "300V320 040V220 13012KT")
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("040V220 300V320 13012KT evaluates both arcs for crosswind AMBER and tailwind RED", func(t *testing.T) {
		t.Parallel()
		res := evalWind(t, "040V220 300V320 13012KT")
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
		assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup))
	})

	t.Run("31006KT 31022KT 040V220 re-attaches arc and rates crosswind RED", func(t *testing.T) {
		t.Parallel()
		for _, toks := range []string{"31006KT 31022KT 040V220", "31006KT 31022KT 040V220 290V320"} {
			res := evalWind(t, toks)
			assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating, toks)
			assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating, toks)
			assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating, toks)
			assert.True(t, hasNotCheckedReason(res.NotChecked, briefing.ReasonUnknownGroup), toks)
		}
	})
}

func TestEvaluate_OutOfValidityFMAtOrAfterValidToAndOutsideWindowTempo(t *testing.T) {
	t.Parallel()

	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	t.Run("FM at or after TAF valid_to rates thunderstorm and wind RED", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 27, 11, 30)
		etd := utcTime(2026, time.December, 27, 12, 0)
		winStart := etd.Add(-15 * time.Minute)
		winEnd := etd.Add(60 * time.Minute)

		for _, fmTok := range []string{"FM271200", "FM271230", "FM271300"} {
			t.Run(fmTok, func(t *testing.T) {
				t.Parallel()
				tafRaw := "TAF LZA1 261115Z 2612/2712 18008KT CAVOK " + fmTok + " 27040KT TSRA"
				res, err := evaluateChecked(t, briefing.EvalInput{
					NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
					ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
					Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
					Aerodromes: []briefing.AerodromeEvalInput{{
						Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
						TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
						CoreStart: winStart, CoreEnd: winEnd,
						Stations: []briefing.StationReportInput{
							makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
								"METAR LZA1 271120Z 31006KT 9999 FEW045 04/M02 Q1022",
								tafRaw,
							),
						},
					}},
					Rules: loadTestRules(t),
				})
				require.NoError(t, err)
				assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
				assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
				assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
				assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
				assert.True(t, hasNotCheckedEntry(
					res.NotChecked,
					briefing.ReasonUnknownGroup,
					"LZA1 TAF unrecognized group (out_of_validity:"+fmTok+")",
				))
			})
		}
	})

	t.Run("window wholly outside TAF validity still rates overlapping TEMPO TSRA RED", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 27, 11, 0)
		etd := utcTime(2026, time.December, 27, 15, 0)
		winStart := etd.Add(-15 * time.Minute)
		winEnd := etd.Add(60 * time.Minute)

		tafRaw := "TAF LZA1 261115Z 2612/2712 18008KT CAVOK TEMPO 2714/2718 27040KT TSRA"
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
				CoreStart: winStart, CoreEnd: winEnd,
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "", tafRaw),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
		// Clean check cannot rate GREEN because window is outside TAF validity
		assert.NotEqual(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckFreezingPrecip).Rating)
		// Sibling checks not mentioned by the overlay remain UNKNOWN with truthful unavailable wording
		ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
		assert.Equal(t, briefing.RatingUnknown, *ceil.Rating)
		assert.Contains(t, strings.ToLower(ceil.Reason), "unavailable")
		assert.NotContains(t, strings.ToLower(ceil.Reason), "no ceiling")
		vis := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
		assert.Equal(t, briefing.RatingUnknown, *vis.Rating)
		assert.Contains(t, strings.ToLower(vis.Reason), "unavailable")
		assert.NotContains(t, strings.ToLower(vis.Reason), "visibility clear")
		assert.True(t, hasNotCheckedEntry(
			res.NotChecked,
			briefing.ReasonUnknownGroup,
			"LZA1 TAF unrecognized group (out_of_validity:TEMPO 2714/2718)",
		))

		// Wind-only out-of-validity TEMPO leaves hazard checks UNKNOWN without claiming no hazard
		resWindOnly, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
				CoreStart: winStart, CoreEnd: winEnd,
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
						"TAF LZA1 261115Z 2612/2712 18008KT CAVOK TEMPO 2714/2718 27040KT",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		ts := findCheck(t, resWindOnly.Findings, "LZA1", rules.CheckThunderstorm)
		assert.Equal(t, briefing.RatingUnknown, *ts.Rating)
		assert.Contains(t, strings.ToLower(ts.Reason), "unavailable")
		assert.NotContains(t, strings.ToLower(ts.Reason), "no thunderstorm")
		fz := findCheck(t, resWindOnly.Findings, "LZA1", rules.CheckFreezingPrecip)
		assert.Equal(t, briefing.RatingUnknown, *fz.Rating)
		assert.Contains(t, strings.ToLower(fz.Reason), "unavailable")
		assert.NotContains(t, strings.ToLower(fz.Reason), "no freezing precip")
	})

	t.Run("later out-of-validity FM trims earlier FM span", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 15, 0)
		tafRaw := "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261900 27040KT TSRA FM262000 18008KT CAVOK"

		etdLate := utcTime(2026, time.December, 26, 22, 30)
		resLate, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etdLate,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etdLate, WindowStart: etdLate.Add(-15 * time.Minute),
				WindowEnd: etdLate.Add(60 * time.Minute), CoreStart: etdLate.Add(-15 * time.Minute),
				CoreEnd: etdLate.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "", tafRaw),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		tsLate := findCheck(t, resLate.Findings, "LZA1", rules.CheckThunderstorm)
		assert.Equal(t, briefing.RatingPurple, *tsLate.Rating)
		require.NotNil(t, tsLate.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *tsLate.SubType)

		etdMid := utcTime(2026, time.December, 26, 19, 30)
		resMid, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etdMid,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etdMid, WindowStart: etdMid.Add(-15 * time.Minute),
				WindowEnd: etdMid.Add(60 * time.Minute), CoreStart: etdMid.Add(-15 * time.Minute),
				CoreEnd: etdMid.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "", tafRaw),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resMid.Findings, "LZA1", rules.CheckThunderstorm).Rating)
	})

	t.Run("out-of-validity TEMPO and PROB match inclusive window boundary", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 15, 0)
		etd := utcTime(2026, time.December, 26, 18, 0)
		winStart := etd.Add(-15 * time.Minute)
		winEnd := etd.Add(60 * time.Minute)

		resTempo, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
				CoreStart: winStart, CoreEnd: winEnd,
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
						"TAF LZA1 261115Z 2612/2618 18008KT CAVOK TEMPO 2619/2622 27040KT TSRA",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingRed, resTempo.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resTempo.Findings, "LZA1", rules.CheckThunderstorm).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resTempo.Findings, "LZA1", rules.CheckCrosswind).Rating)

		resProb, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
				CoreStart: winStart, CoreEnd: winEnd,
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
						"TAF LZA1 261115Z 2612/2618 18008KT CAVOK PROB30 2619/2622 TSRA",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		tsProb := findCheck(t, resProb.Findings, "LZA1", rules.CheckThunderstorm)
		assert.Equal(t, briefing.RatingAmber, *tsProb.Rating)
		assert.Equal(t, weather.GroupKindPROB30, tsProb.Values["callout"])
	})
}

func TestEvaluate_UnreadableTempoCeilingDoesNotReportCAVOKLabel(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	cases := []struct {
		name      string
		metarRaw  string
		tafRaw    string
		wantLabel string
	}{
		{
			name:      "TAF CAVOK TEMPO VV///",
			metarRaw:  "METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
			tafRaw:    "TAF LZA1 260800Z 2609/2618 31006KT CAVOK TEMPO 2609/2612 VV///",
			wantLabel: "VV///",
		},
		{
			name:      "TAF CAVOK TEMPO BKN///",
			metarRaw:  "METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
			tafRaw:    "TAF LZA1 260800Z 2609/2618 31006KT CAVOK TEMPO 2609/2612 BKN///",
			wantLabel: "BKN///",
		},
		{
			name:      "METAR CAVOK TEMPO VV///",
			metarRaw:  "METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022 TEMPO VV///",
			tafRaw:    "TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
			wantLabel: "VV///",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res, err := evaluateChecked(t, briefing.EvalInput{
				NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
				ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
				Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
				Aerodromes: []briefing.AerodromeEvalInput{{
					Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
					TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
					WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
					CoreEnd: etd.Add(60 * time.Minute),
					Stations: []briefing.StationReportInput{
						makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, tc.metarRaw, tc.tafRaw),
					},
				}},
				Rules: loadTestRules(t),
			})
			require.NoError(t, err)

			ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
			assert.Equal(t, briefing.RatingPurple, *ceil.Rating)
			require.NotNil(t, ceil.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *ceil.SubType)
			assert.NotEqual(t, "CAVOK", ceil.Values["cloud_label"])
			assert.Equal(t, tc.wantLabel, ceil.Values["cloud_label"])
		})
	}
}

func TestEvaluate_RejectsNULAndInvalidUTF8PayloadsWithoutRawText(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	cases := []struct {
		name   string
		report briefing.StationReportInput
	}{
		{
			name: "fetch errors wrapping ErrInvalidWeatherText",
			report: briefing.StationReportInput{
				Selected:       weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
				MetarFetched:   true,
				MetarFetchedAt: now,
				MetarFetchErr:  fmt.Errorf("%w: contains NUL byte", weather.ErrInvalidWeatherText),
				TafFetched:     true,
				TafFetchedAt:   now,
				TafFetchErr:    fmt.Errorf("%w: invalid UTF-8", weather.ErrInvalidWeatherText),
			},
		},
		{
			name: "parse errors wrapping ErrInvalidWeatherText drop raw text",
			report: briefing.StationReportInput{
				Selected:       weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
				MetarFetched:   true,
				MetarFetchedAt: now,
				MetarRaw:       "METAR LZA1 260900Z 31006KT\x00 CAVOK \xff\xfe 04/M02 Q1022",
				MetarParseErr:  fmt.Errorf("%w: contains NUL byte", weather.ErrInvalidWeatherText),
				TafFetched:     true,
				TafFetchedAt:   now,
				TafRaw:         "TAF LZA1 260800Z 2609/2618 31006KT\x00 CAVOK \xff",
				TafParseErr:    fmt.Errorf("%w: invalid UTF-8", weather.ErrInvalidWeatherText),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res, err := evaluateChecked(t, briefing.EvalInput{
				NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
				ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
				Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
				Aerodromes: []briefing.AerodromeEvalInput{{
					Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
					TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute),
					WindowEnd: etd.Add(60 * time.Minute), CoreStart: etd.Add(-15 * time.Minute),
					CoreEnd:  etd.Add(60 * time.Minute),
					Stations: []briefing.StationReportInput{tc.report},
				}},
				Rules: loadTestRules(t),
			})
			require.NoError(t, err)
			require.Len(t, res.Inputs, 2)
			for _, inp := range res.Inputs {
				assert.Equal(t, briefing.InputStatusFailed, inp.Status)
				assert.Nil(t, inp.Payload, "rejected weather text must not keep raw payload")
			}
			assert.True(t, hasNotCheckedEntry(
				res.NotChecked,
				briefing.ReasonMissing,
				"METAR from LZA1 rejected: response contained NUL byte or invalid UTF-8",
			))
			assert.True(t, hasNotCheckedEntry(
				res.NotChecked,
				briefing.ReasonMissing,
				"TAF from LZA1 rejected: response contained NUL byte or invalid UTF-8",
			))
		})
	}
}

func TestEvaluate_CeilingState(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}
	stDistant := weather.Station{
		ICAO: "LZD9", Lat: 46.0, Lon: 13.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	evalWith := func(t *testing.T, evalETD time.Time, stations []briefing.StationReportInput) briefing.Finding {
		t.Helper()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: evalETD,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: evalETD, WindowStart: evalETD.Add(-15 * time.Minute),
				WindowEnd: evalETD.Add(60 * time.Minute), CoreStart: evalETD.Add(-15 * time.Minute),
				CoreEnd:  evalETD.Add(60 * time.Minute),
				Stations: stations,
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
	}

	t.Run("measured ceiling", func(t *testing.T) {
		t.Parallel()
		f := evalWith(t, etd, []briefing.StationReportInput{
			makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
				"METAR LZA1 260900Z 31006KT 9999 BKN020 04/M02 Q1022",
				"TAF LZA1 260800Z 2609/2618 31006KT 9999 BKN020",
			),
		})
		assert.Equal(t, "measured", f.Values["ceiling_state"])
	})

	t.Run("no_ceiling own CAVOK and distant-proxy CAVOK", func(t *testing.T) {
		t.Parallel()
		fOwn := evalWith(t, etd, []briefing.StationReportInput{
			makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
				"METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
				"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
			),
		})
		assert.Equal(t, briefing.RatingGreen, *fOwn.Rating)
		assert.Equal(t, "no_ceiling", fOwn.Values["ceiling_state"])

		fDist := evalWith(t, etd, []briefing.StationReportInput{
			makeStationReport(t, stDistant, weather.StationCategoryDistantProxy, 40, 45, 0, now,
				"METAR LZD9 260900Z 31006KT CAVOK 04/M02 Q1022",
				"TAF LZD9 260800Z 2609/2618 31006KT CAVOK",
			),
		})
		assert.Equal(t, briefing.RatingPurple, *fDist.Rating)
		assert.Equal(t, "no_ceiling", fDist.Values["ceiling_state"])
	})

	t.Run("unreadable on TAF TEMPO VV///, BKN///, and distant-proxy CAVOK TEMPO VV///", func(t *testing.T) {
		t.Parallel()
		fVV := evalWith(t, etd, []briefing.StationReportInput{
			makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
				"METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
				"TAF LZA1 260800Z 2609/2618 31006KT CAVOK TEMPO 2609/2612 VV///",
			),
		})
		assert.Equal(t, briefing.RatingPurple, *fVV.Rating)
		assert.Equal(t, "unreadable", fVV.Values["ceiling_state"])

		fBKN := evalWith(t, etd, []briefing.StationReportInput{
			makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
				"METAR LZA1 260900Z 31006KT 9999 BKN/// 04/M02 Q1022",
				"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
			),
		})
		assert.Equal(t, briefing.RatingPurple, *fBKN.Rating)
		assert.Equal(t, "unreadable", fBKN.Values["ceiling_state"])

		fDistVV := evalWith(t, etd, []briefing.StationReportInput{
			makeStationReport(t, stDistant, weather.StationCategoryDistantProxy, 40, 45, 0, now,
				"METAR LZD9 260900Z 31006KT CAVOK 04/M02 Q1022",
				"TAF LZD9 260800Z 2609/2618 31006KT CAVOK TEMPO 2609/2612 VV///",
			),
		})
		assert.Equal(t, briefing.RatingPurple, *fDistVV.Rating)
		assert.Equal(t, "unreadable", fDistVV.Values["ceiling_state"])
		assert.NotContains(t, strings.ToLower(fDistVV.Reason), "no ceiling")

		fMixedBKN := evalWith(t, etd, []briefing.StationReportInput{
			makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
				"METAR LZA1 260900Z 31006KT 9999 BKN040 BKN/// 04/M02 Q1022",
				"TAF LZA1 260800Z 2609/2618 31006KT CAVOK",
			),
		})
		assert.Equal(t, briefing.RatingPurple, *fMixedBKN.Rating)
		require.NotNil(t, fMixedBKN.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *fMixedBKN.SubType)
		assert.Equal(t, "unreadable", fMixedBKN.Values["ceiling_state"])
	})

	t.Run("unavailable on total outage and outside TAF validity", func(t *testing.T) {
		t.Parallel()
		fOutage := evalWith(t, etd, []briefing.StationReportInput{{
			Selected:       weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
			MetarFetched:   true,
			MetarFetchedAt: now,
			MetarFetchErr:  errors.New("upstream down"),
			TafFetched:     true,
			TafFetchedAt:   now,
			TafFetchErr:    errors.New("upstream down"),
		}})
		assert.Equal(t, briefing.RatingUnknown, *fOutage.Rating)
		assert.Equal(t, "unavailable", fOutage.Values["ceiling_state"])

		etdOutside := utcTime(2026, time.December, 27, 15, 0)
		fOutside := evalWith(t, etdOutside, []briefing.StationReportInput{
			makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
				"TAF LZA1 261115Z 2612/2712 18008KT CAVOK TEMPO 2714/2718 27040KT",
			),
		})
		assert.Equal(t, briefing.RatingUnknown, *fOutside.Rating)
		assert.Equal(t, "unavailable", fOutside.Values["ceiling_state"])
	})
}

func TestParserAndRatingInvariant_MonotonicUnderConflictsAndReordering(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 9, 30)
	winStart := etd.Add(-15 * time.Minute)
	winEnd := etd.Add(60 * time.Minute)
	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}
	testRules := loadTestRules(t)

	evalPair := func(t *testing.T, metarRaw, tafRaw string) briefing.EvalResult {
		t.Helper()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
				CoreStart: winStart, CoreEnd: winEnd,
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, metarRaw, tafRaw),
				},
			}},
			Rules: testRules,
		})
		require.NoError(t, err)
		return res
	}

	allChecks := []string{
		rules.CheckCeiling,
		rules.CheckVisibility,
		rules.CheckCrosswind,
		rules.CheckTailwind,
		rules.CheckSurfaceWind,
		rules.CheckGustSpread,
		rules.CheckDewpointSpread,
		rules.CheckThunderstorm,
		rules.CheckFreezingPrecip,
	}

	assertNotWeaker := func(t *testing.T, label string, base, mut briefing.EvalResult) {
		t.Helper()
		assert.GreaterOrEqual(
			t,
			weather.RatingRank(mut.AutoDirection.Rating),
			weather.RatingRank(base.AutoDirection.Rating),
			"%s weakened overall (%s -> %s)", label, base.AutoDirection.Rating, mut.AutoDirection.Rating,
		)
		for _, code := range allChecks {
			bf := findCheck(t, base.Findings, "LZA1", code)
			mf := findCheck(t, mut.Findings, "LZA1", code)
			assert.GreaterOrEqual(
				t,
				weather.RatingRank(*mf.Rating),
				weather.RatingRank(*bf.Rating),
				"%s weakened %s (%s -> %s)", label, code, *bf.Rating, *mf.Rating,
			)
		}
	}

	cleanTaf := "TAF LZA1 260800Z 2609/2618 31006KT 9999 FEW045"
	cleanMetar := "METAR LZA1 260900Z 31006KT 9999 FEW045 04/M02 Q1022"

	metarCorpus := []briefingMetarInvariantCase{
		{
			name:     "clean CAVOK",
			body:     []string{"31006KT", "CAVOK", "04/M02", "Q1022"},
			hasCAVOK: true,
		},
		{
			name:   "low vis FG VV001 tight spread",
			body:   []string{"27008KT", "0300", "FG", "VV001", "02/02", "Q1015"},
			hasVis: true,
		},
		{
			name:   "var wind tailwind 13012KT 300V320",
			body:   []string{"13012KT", "300V320", "9999", "FEW045", "04/M02", "Q1022"},
			hasVar: true,
			hasVis: true,
		},
		{
			name:   "gust spread 31006G24KT",
			body:   []string{"31006G24KT", "9999", "FEW045", "04/M02", "Q1022"},
			hasVis: true,
		},
		{
			name:   "TSRA FZRA CB",
			body:   []string{"27035KT", "1200", "+TSRA", "-FZRA", "BKN008CB", "00/00", "Q1005"},
			hasVis: true,
		},
		{
			name:        "METAR with TEMPO TSRA trend",
			body:        []string{"31006KT", "9999", "FEW045", "04/M02", "Q1022"},
			trendPrefix: []string{"TEMPO", "FM0915", "TL1030"},
			trendTokens: []string{"27040KT", "0800", "TSRA", "BKN005CB"},
			hasVis:      true,
			trendHasVis: true,
		},
		{
			name:        "METAR with TEMPO variable wind trend",
			body:        []string{"31006KT", "9999", "FEW045", "04/M02", "Q1022"},
			trendPrefix: []string{"TEMPO"},
			trendTokens: []string{"31014KT", "040V220", "4000", "BR", "BKN015"},
			hasVis:      true,
			trendHasVar: true,
			trendHasVis: true,
		},
	}

	contradictions := []briefingContradictionSpec{
		{tok: "CAVOK", alwaysFlags: func(_, _, _, _ bool) bool { return true }},
		{tok: "00000KT", alwaysFlags: func(_, _, _, _ bool) bool { return true }},
		{tok: "31006KT", alwaysFlags: func(_, _, _, _ bool) bool { return true }},
		{tok: "13012KT", alwaysFlags: func(_, _, _, _ bool) bool { return true }},
		{tok: "290V320", alwaysFlags: func(hasVar, _, _, before bool) bool { return before || hasVar }},
		{tok: "9999", alwaysFlags: func(_, hasVis, hasCAVOK, _ bool) bool { return hasVis || hasCAVOK }},
		{tok: "FEW045", alwaysFlags: func(_, _, hasCAVOK, _ bool) bool { return hasCAVOK }},
		{tok: "15/05", alwaysFlags: func(_, _, _, _ bool) bool { return true }},
		{tok: "Q1013", alwaysFlags: func(_, _, _, _ bool) bool { return true }},
	}

	groupContradictions := contradictions[:len(contradictions)-2]

	for _, mc := range metarCorpus {
		t.Run("METAR "+mc.name, func(t *testing.T) {
			t.Parallel()
			runBriefingMetarInvariant(t, mc, contradictions, groupContradictions, cleanTaf, evalPair, assertNotWeaker)
		})
	}

	tafCorpus := []briefingTafInvariantCase{
		{
			name:   "BASE hazardous",
			prefix: "TAF LZA1 260800Z 2609/2618",
			group:  []string{"13012KT", "300V320", "0400", "TSRA", "VV001"},
			hasVar: true,
			hasVis: true,
		},
		{
			name:   "FM hazardous",
			prefix: "TAF LZA1 260800Z 2609/2618 31006KT CAVOK FM260930",
			group:  []string{"27035G52KT", "1200", "-FZRA", "BKN006"},
			hasVis: true,
		},
		{
			name:   "BECMG onto hazardous base",
			prefix: "TAF LZA1 260800Z 2609/2618 31006KT 0400 FG BKN004 BECMG 2609/2610",
			group:  []string{"27030KT", "TSRA"},
		},
		{
			name:   "TEMPO hazardous",
			prefix: "TAF LZA1 260800Z 2609/2618 31006KT CAVOK TEMPO 2609/2612",
			group:  []string{"27035KT", "0800", "TSRA", "BKN005CB"},
			hasVis: true,
		},
		{
			name:   "PROB30 TEMPO hazardous",
			prefix: "TAF LZA1 260800Z 2609/2618 31006KT CAVOK PROB30 TEMPO 2609/2612",
			group:  []string{"27030KT", "1200", "TSRA", "BKN008CB"},
			hasVis: true,
		},
	}

	for _, tc := range tafCorpus {
		t.Run("TAF "+tc.name, func(t *testing.T) {
			t.Parallel()
			runBriefingTafInvariant(t, tc, groupContradictions, cleanMetar, evalPair, assertNotWeaker)
		})
	}
}

type briefingMetarInvariantCase struct {
	name        string
	body        []string
	trendPrefix []string
	trendTokens []string
	hasVar      bool
	hasVis      bool
	hasCAVOK    bool
	trendHasVar bool
	trendHasVis bool
}

type briefingTafInvariantCase struct {
	name     string
	prefix   string
	group    []string
	hasVar   bool
	hasVis   bool
	hasCAVOK bool
}

type briefingContradictionSpec struct {
	tok         string
	alwaysFlags func(hasVar, hasVis, hasCAVOK, before bool) bool
}

func runBriefingMetarInvariant(
	t *testing.T,
	mc briefingMetarInvariantCase,
	contradictions []briefingContradictionSpec,
	trendContradictions []briefingContradictionSpec,
	cleanTaf string,
	evalPair func(t *testing.T, metarRaw, tafRaw string) briefing.EvalResult,
	assertNotWeaker func(t *testing.T, label string, base, mut briefing.EvalResult),
) {
	t.Helper()
	build := func(body, trend []string) string {
		parts := append([]string{"METAR", "LZA1", "260900Z"}, body...)
		parts = append(parts, mc.trendPrefix...)
		parts = append(parts, trend...)
		return strings.Join(parts, " ")
	}
	baseRes := evalPair(t, build(mc.body, mc.trendTokens), cleanTaf)

	for _, c := range contradictions {
		for _, before := range []bool{true, false} {
			var mutBody []string
			if before {
				mutBody = append([]string{c.tok}, mc.body...)
			} else {
				mutBody = append(append([]string(nil), mc.body...), c.tok)
			}
			mutRaw := build(mutBody, mc.trendTokens)
			mutRes := evalPair(t, mutRaw, cleanTaf)
			assertNotWeaker(t, mutRaw, baseRes, mutRes)
			if c.alwaysFlags(mc.hasVar, mc.hasVis, mc.hasCAVOK, before) {
				assert.True(t, hasNotCheckedReason(mutRes.NotChecked, briefing.ReasonUnknownGroup),
					"expected unknown_group for %q", mutRaw)
			}
		}
	}

	rev := reverseStrings(mc.body)
	revRaw := build(rev, mc.trendTokens)
	revRes := evalPair(t, revRaw, cleanTaf)
	assertNotWeaker(t, revRaw, baseRes, revRes)
	if mc.hasVar {
		assert.True(t, hasNotCheckedReason(revRes.NotChecked, briefing.ReasonUnknownGroup),
			"expected unknown_group for reversed var wind %q", revRaw)
	}

	if len(mc.trendTokens) > 0 {
		runBriefingMetarTrendInvariant(t, mc, trendContradictions, cleanTaf, baseRes, build, evalPair, assertNotWeaker)
	}
}

func runBriefingMetarTrendInvariant(
	t *testing.T,
	mc briefingMetarInvariantCase,
	trendContradictions []briefingContradictionSpec,
	cleanTaf string,
	baseRes briefing.EvalResult,
	build func(body, trend []string) string,
	evalPair func(t *testing.T, metarRaw, tafRaw string) briefing.EvalResult,
	assertNotWeaker func(t *testing.T, label string, base, mut briefing.EvalResult),
) {
	t.Helper()
	for _, c := range trendContradictions {
		for _, before := range []bool{true, false} {
			var mutTrend []string
			if before {
				mutTrend = append([]string{c.tok}, mc.trendTokens...)
			} else {
				mutTrend = append(append([]string(nil), mc.trendTokens...), c.tok)
			}
			mutRaw := build(mc.body, mutTrend)
			mutRes := evalPair(t, mutRaw, cleanTaf)
			assertNotWeaker(t, mutRaw, baseRes, mutRes)
			if c.alwaysFlags(mc.trendHasVar, mc.trendHasVis, false, before) {
				assert.True(t, hasNotCheckedReason(mutRes.NotChecked, briefing.ReasonUnknownGroup),
					"expected unknown_group for trend mutation %q", mutRaw)
			}
		}
	}

	revTrend := reverseStrings(mc.trendTokens)
	revRaw := build(mc.body, revTrend)
	revRes := evalPair(t, revRaw, cleanTaf)
	assertNotWeaker(t, revRaw, baseRes, revRes)
	if mc.trendHasVar {
		assert.True(t, hasNotCheckedReason(revRes.NotChecked, briefing.ReasonUnknownGroup),
			"expected unknown_group for reversed trend var wind %q", revRaw)
	}
}

func runBriefingTafInvariant(
	t *testing.T,
	tc briefingTafInvariantCase,
	tafAdditions []briefingContradictionSpec,
	cleanMetar string,
	evalPair func(t *testing.T, metarRaw, tafRaw string) briefing.EvalResult,
	assertNotWeaker func(t *testing.T, label string, base, mut briefing.EvalResult),
) {
	t.Helper()
	baseRaw := tc.prefix + " " + strings.Join(tc.group, " ")
	baseRes := evalPair(t, cleanMetar, baseRaw)

	for _, c := range tafAdditions {
		for _, before := range []bool{true, false} {
			var mutGroup []string
			if before {
				mutGroup = append([]string{c.tok}, tc.group...)
			} else {
				mutGroup = append(append([]string(nil), tc.group...), c.tok)
			}
			mutRaw := tc.prefix + " " + strings.Join(mutGroup, " ")
			mutRes := evalPair(t, cleanMetar, mutRaw)
			assertNotWeaker(t, mutRaw, baseRes, mutRes)
			if c.alwaysFlags(tc.hasVar, tc.hasVis, tc.hasCAVOK, before) {
				assert.True(t, hasNotCheckedReason(mutRes.NotChecked, briefing.ReasonUnknownGroup),
					"expected unknown_group for TAF mutation %q", mutRaw)
			}
		}
	}

	rev := reverseStrings(tc.group)
	revRaw := tc.prefix + " " + strings.Join(rev, " ")
	revRes := evalPair(t, cleanMetar, revRaw)
	assertNotWeaker(t, revRaw, baseRes, revRes)
	if tc.hasVar {
		assert.True(t, hasNotCheckedReason(revRes.NotChecked, briefing.ReasonUnknownGroup),
			"expected unknown_group for reversed TAF var wind %q", revRaw)
	}
}

func TestAggregateDirection_UnifiedJudgementRanking(t *testing.T) {
	t.Parallel()

	t.Run("golden 1: PURPLE judgement (exceeds_red=false) vs AMBER -> AMBER wins", func(t *testing.T) {
		t.Parallel()
		dir := briefing.AggregateDirection([]briefing.Finding{
			{
				Kind:       briefing.KindCheck,
				CheckCode:  strPtr(rules.CheckCrosswind),
				Subject:    "LZA1",
				Rating:     strPtr(briefing.RatingPurple),
				SubType:    strPtr(briefing.SubTypeJudgement),
				ExceedsRed: false,
			},
			{
				Kind:      briefing.KindCheck,
				CheckCode: strPtr(rules.CheckVisibility),
				Subject:   "LZA1",
				Rating:    strPtr(briefing.RatingAmber),
			},
		})
		assert.Equal(t, briefing.RatingAmber, dir.Rating)
		assert.Nil(t, dir.SubType)
	})

	t.Run("golden 2: AMBER vs PURPLE judgement (exceeds_red=true) -> PURPLE judgement wins", func(t *testing.T) {
		t.Parallel()
		dir := briefing.AggregateDirection([]briefing.Finding{
			{
				Kind:      briefing.KindCheck,
				CheckCode: strPtr(rules.CheckVisibility),
				Subject:   "LZA1",
				Rating:    strPtr(briefing.RatingAmber),
			},
			{
				Kind:       briefing.KindCheck,
				CheckCode:  strPtr(rules.CheckCrosswind),
				Subject:    "LZA1",
				Rating:     strPtr(briefing.RatingPurple),
				SubType:    strPtr(briefing.SubTypeJudgement),
				ExceedsRed: true,
			},
		})
		assert.Equal(t, briefing.RatingPurple, dir.Rating)
		require.NotNil(t, dir.SubType)
		assert.Equal(t, briefing.SubTypeJudgement, *dir.SubType)
	})

	t.Run("AMBER (exceeds_red=true) beats PURPLE judgement (exceeds_red=true)", func(t *testing.T) {
		t.Parallel()
		dir := briefing.AggregateDirection([]briefing.Finding{
			{
				Kind:       briefing.KindCheck,
				CheckCode:  strPtr(rules.CheckTailwind),
				Subject:    "LZA1",
				Rating:     strPtr(briefing.RatingPurple),
				SubType:    strPtr(briefing.SubTypeJudgement),
				ExceedsRed: true,
			},
			{
				Kind:       briefing.KindCheck,
				CheckCode:  strPtr(rules.CheckCrosswind),
				Subject:    "LZA1",
				Rating:     strPtr(briefing.RatingAmber),
				ExceedsRed: true,
			},
		})
		assert.Equal(t, briefing.RatingAmber, dir.Rating)
		assert.Nil(t, dir.SubType)
	})
}

func TestEvaluate_OutOfValidityBecmgTransitionAndPostEnd(t *testing.T) {
	t.Parallel()

	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	evalTaf := func(t *testing.T, now, winStart, winEnd time.Time, tafRaw string) briefing.EvalResult {
		t.Helper()
		etd := winStart.Add(15 * time.Minute)
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
				CoreStart: winStart, CoreEnd: winEnd,
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "", tafRaw),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return res
	}

	t.Run("transition retains earlier FM RED wind and PURPLE ceiling/vis", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 15, 0)
		res := evalTaf(
			t,
			now,
			utcTime(2026, time.December, 26, 19, 30),
			utcTime(2026, time.December, 26, 20, 45),
			"TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT BECMG 2619/2621 18008KT CAVOK",
		)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
		assert.Equal(t, briefing.RatingPurple, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating)
		assert.Equal(t, briefing.RatingPurple, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating)
	})

	t.Run("coverage persists after BECMG end with RED wind", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 15, 0)
		res := evalTaf(
			t,
			now,
			utcTime(2026, time.December, 26, 21, 30),
			utcTime(2026, time.December, 26, 22, 45),
			"TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT BECMG 2619/2621 27040KT",
		)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
	})
}

func TestEvaluate_EscalationWindRankAmberRedAboveJudgementRed(t *testing.T) {
	t.Parallel()

	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}
	now := utcTime(2026, time.December, 26, 7, 30)
	etd := utcTime(2026, time.December, 26, 10, 0)
	metarStaleAt := utcTime(2026, time.December, 26, 8, 30)
	tafValidTo := utcTime(2026, time.December, 27, 6, 0)

	evalPair := func(t *testing.T, metarWind, tafWind string) briefing.EvalResult {
		t.Helper()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(60 * time.Minute),
				CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(60 * time.Minute),
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
						"METAR LZA1 260700Z "+metarWind+" CAVOK 04/M02 Q1022",
						"TAF LZA1 260500Z 2606/2706 "+tafWind+" CAVOK",
					),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return res
	}

	t.Run("AMBER exceeds_red escalation METAR escalates PURPLE judgement exceeds_red TAF", func(t *testing.T) {
		t.Parallel()
		// RWY 31/13: 040 is 90 deg crosswind; red limit is 14 kt (17 - 3), personal is 10 kt.
		// TAF 04009G14KT => PURPLE judgement (exceeds_red=true); METAR 04012G14KT => AMBER (exceeds_red=true).
		res := evalPair(t, "04012G14KT", "04009G14KT")
		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingAmber, *xw.Rating)
		assert.Nil(t, xw.SubType)
		assert.True(t, xw.ExceedsRed)
		require.NotNil(t, xw.StaleAt)
		assert.Equal(t, metarStaleAt, *xw.StaleAt)
		assert.Len(t, xw.InputIDs, 2)
		assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckTailwind).Rating)
		assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckGustSpread).Rating)
	})

	t.Run("PURPLE judgement exceeds_red escalation METAR does not escalate AMBER exceeds_red TAF", func(t *testing.T) {
		t.Parallel()
		// Reverse: TAF 04012G14KT => AMBER (exceeds_red=true); METAR 04009G14KT => PURPLE judgement (exceeds_red=true).
		res := evalPair(t, "04009G14KT", "04012G14KT")
		xw := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		assert.Equal(t, briefing.RatingAmber, *xw.Rating)
		assert.Nil(t, xw.SubType)
		assert.True(t, xw.ExceedsRed)
		require.NotNil(t, xw.StaleAt)
		assert.Equal(t, tafValidTo, *xw.StaleAt)
		assert.Len(t, xw.InputIDs, 1)
	})
}

func TestEvaluate_IntervalsOverlapOutOfValidityBoundaries(t *testing.T) {
	t.Parallel()

	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}
	now := utcTime(2026, time.December, 26, 15, 0)

	evalWindow := func(t *testing.T, etd, winStart, winEnd, coreStart, coreEnd time.Time, tafRaw string) briefing.EvalResult {
		t.Helper()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
				CoreStart: coreStart, CoreEnd: coreEnd,
				Stations: []briefing.StationReportInput{
					makeStationReport(t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "", tafRaw),
				},
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return res
	}

	t.Run("TEMPO starting at window/core end 19:00 rates wind and thunderstorm RED", func(t *testing.T) {
		t.Parallel()
		etd := utcTime(2026, time.December, 26, 18, 0)
		winStart := etd.Add(-15 * time.Minute)
		winEnd := etd.Add(60 * time.Minute)
		res := evalWindow(
			t, etd, winStart, winEnd, winStart, winEnd,
			"TAF LZA1 261115Z 2612/2618 18008KT CAVOK TEMPO 2619/2622 27040KT TSRA",
		)
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
	})

	t.Run("TEMPO ending at window start 20:00 is excluded and rates UNKNOWN", func(t *testing.T) {
		t.Parallel()
		etd := utcTime(2026, time.December, 26, 20, 15)
		winStart := etd.Add(-15 * time.Minute)
		winEnd := etd.Add(60 * time.Minute)
		res := evalWindow(
			t, etd, winStart, winEnd, winStart, winEnd,
			"TAF LZA1 261115Z 2612/2618 18008KT CAVOK TEMPO 2617/2620 27040KT TSRA",
		)
		assert.Equal(t, briefing.RatingUnknown, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
		assert.Equal(t, briefing.RatingUnknown, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Equal(t, briefing.RatingUnknown, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
	})

	t.Run("TEMPO overlapping outer window and ending at core start 20:00 stays AMBER outer TEMPO", func(t *testing.T) {
		t.Parallel()
		etd := utcTime(2026, time.December, 26, 20, 30)
		winStart := utcTime(2026, time.December, 26, 19, 30)
		winEnd := utcTime(2026, time.December, 26, 21, 30)
		coreStart := utcTime(2026, time.December, 26, 20, 0)
		coreEnd := utcTime(2026, time.December, 26, 21, 0)
		res := evalWindow(
			t, etd, winStart, winEnd, coreStart, coreEnd,
			"TAF LZA1 261115Z 2612/2618 18008KT CAVOK TEMPO 2617/2620 27040KT TSRA",
		)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
	})
}

func TestAggregateDirection_FailsClosed(t *testing.T) {
	t.Parallel()

	t.Run("empty and note-only findings return purple incomplete", func(t *testing.T) {
		t.Parallel()
		for _, findings := range [][]briefing.Finding{
			nil,
			{},
			{{Kind: briefing.KindNote, Subject: "LZA1"}},
			{{Kind: briefing.KindCheck, Subject: "LZA1", Rating: nil}},
		} {
			dir := briefing.AggregateDirection(findings)
			assert.Equal(t, briefing.RatingPurple, dir.Rating)
			require.NotNil(t, dir.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *dir.SubType)
		}
	})

	t.Run("unrecognized rating string returns purple incomplete and never green", func(t *testing.T) {
		t.Parallel()
		dirOnlyBogus := briefing.AggregateDirection([]briefing.Finding{
			{Kind: briefing.KindCheck, Subject: "LZA1", Rating: strPtr("bogus")},
		})
		assert.Equal(t, briefing.RatingPurple, dirOnlyBogus.Rating)
		require.NotNil(t, dirOnlyBogus.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *dirOnlyBogus.SubType)

		dirWithGreen := briefing.AggregateDirection([]briefing.Finding{
			{Kind: briefing.KindCheck, Subject: "LZA1", Rating: strPtr(briefing.RatingGreen)},
			{Kind: briefing.KindCheck, Subject: "LZA1", Rating: strPtr("bogus")},
		})
		assert.Equal(t, briefing.RatingPurple, dirWithGreen.Rating)
		require.NotNil(t, dirWithGreen.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *dirWithGreen.SubType)

		dirWithRed := briefing.AggregateDirection([]briefing.Finding{
			{Kind: briefing.KindCheck, Subject: "LZA1", Rating: strPtr(briefing.RatingRed)},
			{Kind: briefing.KindCheck, Subject: "LZA1", Rating: strPtr("bogus")},
		})
		assert.Equal(t, briefing.RatingRed, dirWithRed.Rating)
		assert.Nil(t, dirWithRed.SubType)
	})
}

func TestEvaluate_BecmgEndingAtValidToStraddlingWindowRatesRed(t *testing.T) {
	t.Parallel()

	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}
	now := utcTime(2026, time.December, 26, 15, 0)
	etd := utcTime(2026, time.December, 26, 18, 0)
	winStart := etd.Add(-15 * time.Minute)
	winEnd := etd.Add(60 * time.Minute)

	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
		ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
		Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
		Aerodromes: []briefing.AerodromeEvalInput{{
			Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
			TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
			CoreStart: winStart, CoreEnd: winEnd,
			Stations: []briefing.StationReportInput{
				makeStationReport(
					t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now,
					"",
					"TAF LZA1 261115Z 2612/2618 18008KT CAVOK BECMG 2616/2618 27040KT TSRA",
				),
			},
		}},
		Rules: loadTestRules(t),
	})
	require.NoError(t, err)
	assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
	assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
	assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
	assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Rating)
}

func TestEvaluate_FetchTimeoutProducesCouldNotBeChecked(t *testing.T) {
	t.Parallel()

	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}
	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	winStart := etd.Add(-15 * time.Minute)
	winEnd := etd.Add(60 * time.Minute)

	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
		ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
		Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
		Aerodromes: []briefing.AerodromeEvalInput{{
			Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
			TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
			CoreStart: winStart, CoreEnd: winEnd,
			Stations: []briefing.StationReportInput{{
				Selected:       weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
				MetarFetched:   true,
				MetarFetchedAt: now,
				MetarFetchErr:  context.DeadlineExceeded,
				TafFetched:     true,
				TafFetchedAt:   now,
				TafFetchErr:    context.DeadlineExceeded,
			}},
		}},
		Rules: loadTestRules(t),
	})
	require.NoError(t, err)
	assert.Equal(t, briefing.RatingUnknown, res.AutoDirection.Rating)
	assert.True(t, hasNotCheckedEntry(
		res.NotChecked,
		briefing.ReasonMissing,
		"LZA1 METAR (could not be checked: no answer in time, refresh in a minute)",
	))
	assert.True(t, hasNotCheckedEntry(
		res.NotChecked,
		briefing.ReasonMissing,
		"LZA1 TAF (could not be checked: no answer in time, refresh in a minute)",
	))
}

type blockingStubFetcher struct {
	blockFor  time.Duration
	responses map[string]weather.FetchResult
}

func (f *blockingStubFetcher) FetchBatch(
	ctx context.Context,
	reqs []weather.FetchRequest,
) ([]weather.FetchResult, []error) {
	results := make([]weather.FetchResult, len(reqs))
	errs := make([]error, len(reqs))
	for i, req := range reqs {
		key := req.Kind + ":" + req.StationICAO
		if res, ok := f.responses[key]; ok {
			results[i] = res
			continue
		}
		timer := time.NewTimer(f.blockFor)
		select {
		case <-ctx.Done():
			timer.Stop()
			errs[i] = ctx.Err()
		case <-timer.C:
			results[i] = weather.FetchResult{
				StationICAO: req.StationICAO,
				Kind:        req.Kind,
				Status:      weather.FetchStatusEmpty,
			}
		}
	}
	return results, errs
}

func TestFetchAndParseStations_FetchDeadlineScopedOnlyToFetch(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 10, 0)
	winStart := etd.Add(-15 * time.Minute)
	winEnd := etd.Add(60 * time.Minute)

	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}
	stRef := weather.Station{
		ICAO: "LZA2", Lat: 45.3, Lon: 12.5, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	// far above the fetch deadline, so that a slow machine cannot pass for a fetch which waited for the stub
	const stubBlock = 10 * time.Second

	t.Run("all stations time out at fetch deadline while parent ctx stays live", func(t *testing.T) {
		t.Parallel()
		svc := briefing.NewService(
			nil,
			loadTestRules(t),
			&blockingStubFetcher{blockFor: stubBlock},
			nil,
			"test",
			nil,
		).WithFetchDeadline(50 * time.Millisecond)

		parentCtx := context.Background()
		start := time.Now()
		reports := briefing.FetchAndParseStationsForTest(
			parentCtx,
			svc,
			[]weather.SelectedStation{{Station: stOwn, Category: weather.StationCategoryOwn}},
			now,
		)
		elapsed := time.Since(start)

		assert.Less(t, elapsed, stubBlock)
		require.NoError(t, parentCtx.Err())
		require.Len(t, reports, 1)
		require.ErrorIs(t, reports[0].MetarFetchErr, context.DeadlineExceeded)
		require.ErrorIs(t, reports[0].TafFetchErr, context.DeadlineExceeded)

		evalRes, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
				CoreStart: winStart, CoreEnd: winEnd,
				Stations: reports,
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingUnknown, evalRes.AutoDirection.Rating)
		assert.True(t, hasNotCheckedEntry(
			evalRes.NotChecked,
			briefing.ReasonMissing,
			"LZA1 METAR (could not be checked: no answer in time, refresh in a minute)",
		))
		assert.True(t, hasNotCheckedEntry(
			evalRes.NotChecked,
			briefing.ReasonMissing,
			"LZA1 TAF (could not be checked: no answer in time, refresh in a minute)",
		))
	})

	t.Run("one station times out while reference returns clean weather never rates GREEN", func(t *testing.T) {
		t.Parallel()
		svc := briefing.NewService(
			nil,
			loadTestRules(t),
			&blockingStubFetcher{
				blockFor: stubBlock,
				responses: map[string]weather.FetchResult{
					"metar:LZA2": {
						StationICAO: "LZA2",
						Kind:        "metar",
						Status:      weather.FetchStatusOK,
						RawText:     "METAR LZA2 260900Z 31006KT CAVOK 04/M02 Q1022",
						FetchedAt:   now,
					},
				},
			},
			nil,
			"test",
			nil,
		).WithFetchDeadline(50 * time.Millisecond)

		parentCtx := context.Background()
		start := time.Now()
		reports := briefing.FetchAndParseStationsForTest(
			parentCtx,
			svc,
			[]weather.SelectedStation{
				{Station: stOwn, Category: weather.StationCategoryOwn},
				{Station: stRef, Category: weather.StationCategoryReference, DistanceNM: 10},
			},
			now,
		)
		assert.Less(t, time.Since(start), stubBlock)
		require.NoError(t, parentCtx.Err())

		evalRes, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
				CoreStart: winStart, CoreEnd: winEnd,
				Stations: reports,
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		assert.Equal(t, briefing.RatingPurple, evalRes.AutoDirection.Rating)
		require.NotNil(t, evalRes.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *evalRes.AutoDirection.SubType)
		assert.True(t, hasNotCheckedEntry(
			evalRes.NotChecked,
			briefing.ReasonMissing,
			"LZA1 METAR (could not be checked: no answer in time, refresh in a minute)",
		))
	})
}

func TestIntervalsOverlapOutOfValidity_ZeroWidth(t *testing.T) {
	t.Parallel()

	winStart := utcTime(2026, time.December, 26, 18, 0)
	winEnd := utcTime(2026, time.December, 26, 19, 0)

	tests := []struct {
		name  string
		point time.Time
		want  bool
	}{
		{name: "point inside window", point: utcTime(2026, time.December, 26, 18, 30), want: true},
		{name: "point at window start", point: winStart, want: true},
		{name: "point at window end", point: winEnd, want: true},
		{name: "point before window", point: utcTime(2026, time.December, 26, 17, 59), want: false},
		{name: "point after window", point: utcTime(2026, time.December, 26, 19, 1), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := briefing.IntervalsOverlapOutOfValidityForTest(tc.point, tc.point, winStart, winEnd)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("zero-width out-of-validity TEMPO wind classifies core vs outer in briefing evaluation", func(t *testing.T) {
		t.Parallel()
		now := utcTime(2026, time.December, 26, 15, 0)
		etd := utcTime(2026, time.December, 26, 19, 0)
		outerStart := utcTime(2026, time.December, 26, 18, 0)
		outerEnd := utcTime(2026, time.December, 26, 20, 0)
		coreStart := utcTime(2026, time.December, 26, 18, 30)
		coreEnd := utcTime(2026, time.December, 26, 19, 30)

		stOwn := weather.Station{
			ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
			Reports: []string{"taf"},
		}
		validFrom := utcTime(2026, time.December, 26, 12, 0)
		validTo := utcTime(2026, time.December, 26, 18, 0)
		dir270 := 270
		dir180 := 180
		spd40 := 40.0
		spd8 := 8.0
		visTenKm := 10000

		evalPoint := func(t *testing.T, pt time.Time) briefing.EvalResult {
			t.Helper()
			taf := &weather.Taf{
				ReportKind:            weather.ReportKindTaf,
				StationICAO:           "LZA1",
				IssuedAtUTC:           utcTime(2026, time.December, 26, 11, 15),
				ValidFromUTC:          validFrom,
				ValidToUTC:            validTo,
				HasOutOfValidityGroup: true,
				Groups: []weather.TafGroup{
					{
						Kind:         weather.GroupKindBase,
						ValidFromUTC: validFrom,
						ValidToUTC:   validTo,
						Elements: weather.Elements{
							Wind:        &weather.Wind{DirectionDeg: &dir180, SpeedKt: &spd8},
							VisibilityM: &visTenKm,
							CAVOK:       true,
						},
					},
					{
						Kind:          weather.GroupKindTEMPO,
						ValidFromUTC:  pt,
						ValidToUTC:    pt,
						OutOfValidity: true,
						HasWind:       true,
						Elements: weather.Elements{
							Wind: &weather.Wind{DirectionDeg: &dir270, SpeedKt: &spd40},
						},
					},
				},
			}
			res, err := evaluateChecked(t, briefing.EvalInput{
				NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
				ETDBeforeMin: 60, ETDAfterMin: 60, TimeDisplay: "utc",
				Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
				Aerodromes: []briefing.AerodromeEvalInput{{
					Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
					TargetTime: etd, WindowStart: outerStart, WindowEnd: outerEnd,
					CoreStart: coreStart, CoreEnd: coreEnd,
					Stations: []briefing.StationReportInput{{
						Selected:     weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
						TafFetched:   true,
						TafFetchedAt: now,
						Taf:          taf,
					}},
				}},
				Rules: loadTestRules(t),
			})
			require.NoError(t, err)
			return res
		}

		// point at core start 18:30 -> core TEMPO -> RED
		resAtCoreStart := evalPoint(t, coreStart)
		assert.Equal(
			t,
			briefing.RatingRed,
			*findCheck(t, resAtCoreStart.Findings, "LZA1", rules.CheckSurfaceWind).Rating,
		)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resAtCoreStart.Findings, "LZA1", rules.CheckCrosswind).Rating)

		// point in outer window before core 18:15 -> outer TEMPO -> AMBER
		resBeforeCore := evalPoint(t, utcTime(2026, time.December, 26, 18, 15))
		assert.Equal(
			t,
			briefing.RatingAmber,
			*findCheck(t, resBeforeCore.Findings, "LZA1", rules.CheckSurfaceWind).Rating,
		)
		assert.Equal(
			t,
			briefing.RatingAmber,
			*findCheck(t, resBeforeCore.Findings, "LZA1", rules.CheckCrosswind).Rating,
		)

		// point at core end 19:30 -> core TEMPO -> RED
		resAtCoreEnd := evalPoint(t, coreEnd)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resAtCoreEnd.Findings, "LZA1", rules.CheckSurfaceWind).Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, resAtCoreEnd.Findings, "LZA1", rules.CheckCrosswind).Rating)

		// point in outer window after core 19:45 -> outer TEMPO -> AMBER
		resAfterCore := evalPoint(t, utcTime(2026, time.December, 26, 19, 45))
		assert.Equal(
			t,
			briefing.RatingAmber,
			*findCheck(t, resAfterCore.Findings, "LZA1", rules.CheckSurfaceWind).Rating,
		)
		assert.Equal(t, briefing.RatingAmber, *findCheck(t, resAfterCore.Findings, "LZA1", rules.CheckCrosswind).Rating)
	})
}

func TestEvaluate_MultiTafLiftToGreen_MutationKilling(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 13, 0)
	winStart := etd.Add(-15 * time.Minute) // 12:45
	winEnd := etd.Add(60 * time.Minute)    // 14:00

	stOwn := weather.Station{
		ICAO: "LZA1", Lat: 45.2, Lon: 12.4, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}
	stRef := weather.Station{
		ICAO: "LZA2", Lat: 45.3, Lon: 12.5, ElevationFt: 800,
		Reports: []string{"metar", "taf"},
		Hours:   weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "H24", IntervalMin: 30}},
	}

	evalStations := func(t *testing.T, stations []briefing.StationReportInput) briefing.EvalResult {
		t.Helper()
		res, err := evaluateChecked(t, briefing.EvalInput{
			NowUTC: now, FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
			ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
			Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
			Aerodromes: []briefing.AerodromeEvalInput{{
				Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
				TargetTime: etd, WindowStart: winStart, WindowEnd: winEnd,
				CoreStart: winStart, CoreEnd: winEnd,
				Stations: stations,
			}},
			Rules: loadTestRules(t),
		})
		require.NoError(t, err)
		return res
	}

	cleanRefTaf := "TAF LZA2 260500Z 2606/2706 31006KT CAVOK"

	t.Run(
		"own expired TAF with clean out-of-validity FM plus covering clean reference TAF yields GREEN",
		func(t *testing.T) {
			t.Parallel()
			res := evalStations(t, []briefing.StationReportInput{
				makeStationReport(
					t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
					"TAF LZA1 252300Z 2600/2609 31006KT CAVOK FM260900 31006KT CAVOK",
				),
				makeStationReport(t, stRef, weather.StationCategoryReference, 10, 90, 0, now, "", cleanRefTaf),
			})
			assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
			assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating)
			assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating)
			assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
			assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckFreezingPrecip).Rating)
		},
	)

	t.Run(
		"own partial clean TAF ending at window midpoint plus covering clean reference TAF lifts to GREEN",
		func(t *testing.T) {
			t.Parallel()
			// Own TAF valid 06:00-13:00 overlaps [12:45, 14:00) partially -> OutsideValidityCapped=true.
			// Covering reference TAF valid 06:00-06:00+1d lifts own OutsideValidityCapped checks to GREEN.
			res := evalStations(t, []briefing.StationReportInput{
				makeStationReport(
					t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
					"TAF LZA1 260500Z 2606/2613 31006KT CAVOK",
				),
				makeStationReport(t, stRef, weather.StationCategoryReference, 10, 90, 0, now, "", cleanRefTaf),
			})
			assert.Equal(t, briefing.RatingGreen, res.AutoDirection.Rating)
			assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating)
			assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating)
			assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
			assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckFreezingPrecip).Rating)
		},
	)

	t.Run(
		"own partial TAF with unknown token plus covering clean reference TAF stays PURPLE incomplete",
		func(t *testing.T) {
			t.Parallel()
			res := evalStations(t, []briefing.StationReportInput{
				makeStationReport(
					t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
					"TAF LZA1 260500Z 2606/2613 31006KT CAVOK ZZZUNKNOWN",
				),
				makeStationReport(t, stRef, weather.StationCategoryReference, 10, 90, 0, now, "", cleanRefTaf),
			})
			assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
			require.NotNil(t, res.AutoDirection.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
			// Non-lifted own partial check must keep Basis == nil (if lifted then recapped, Basis becomes personal)
			ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
			assert.Equal(t, briefing.RatingPurple, *ceil.Rating)
			assert.Nil(t, ceil.Basis)
		},
	)

	t.Run(
		"own partial TAF with real unreadable ceiling BKN/// plus covering clean reference TAF stays PURPLE incomplete",
		func(t *testing.T) {
			t.Parallel()
			res := evalStations(t, []briefing.StationReportInput{
				makeStationReport(
					t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
					"TAF LZA1 260500Z 2606/2613 31006KT 9999 BKN///",
				),
				makeStationReport(t, stRef, weather.StationCategoryReference, 10, 90, 0, now, "", cleanRefTaf),
			})
			assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
			require.NotNil(t, res.AutoDirection.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
			ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
			assert.Equal(t, briefing.RatingPurple, *ceil.Rating)
			assert.Equal(t, briefing.CeilingStateUnreadable, ceil.Values["ceiling_state"])
		},
	)

	t.Run("own partial TAF with TSRA plus covering clean reference TAF stays RED", func(t *testing.T) {
		t.Parallel()
		res := evalStations(t, []briefing.StationReportInput{
			makeStationReport(
				t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
				"TAF LZA1 260500Z 2606/2613 31006KT 9999 TSRA FEW045",
			),
			makeStationReport(t, stRef, weather.StationCategoryReference, 10, 90, 0, now, "", cleanRefTaf),
		})
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
	})

	t.Run("own partial clean TAF plus covering reference TAF with TSRA stays RED", func(t *testing.T) {
		t.Parallel()
		res := evalStations(t, []briefing.StationReportInput{
			makeStationReport(
				t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
				"TAF LZA1 260500Z 2606/2613 31006KT CAVOK",
			),
			makeStationReport(
				t, stRef, weather.StationCategoryReference, 10, 90, 0, now, "",
				"TAF LZA2 260500Z 2606/2706 31006KT 9999 TSRA FEW045",
			),
		})
		assert.Equal(t, briefing.RatingRed, res.AutoDirection.Rating)
		assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
	})

	t.Run(
		"own partial clean TAF plus non-covering reference TAF stays PURPLE incomplete without lifting",
		func(t *testing.T) {
			t.Parallel()
			res := evalStations(t, []briefing.StationReportInput{
				makeStationReport(
					t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
					"TAF LZA1 260500Z 2606/2613 31006KT CAVOK",
				),
				makeStationReport(
					t, stRef, weather.StationCategoryReference, 10, 90, 0, now, "",
					"TAF LZA2 260500Z 2606/2613 31006KT CAVOK",
				),
			})
			assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
			require.NotNil(t, res.AutoDirection.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
			// Neither TAF covers the window, so own partial check must NOT be lifted (Basis stays nil).
			ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
			assert.Equal(t, briefing.RatingPurple, *ceil.Rating)
			assert.Nil(t, ceil.Basis)
		},
	)

	t.Run("missing own TAF plus non-covering reference TAF stays PURPLE incomplete", func(t *testing.T) {
		t.Parallel()
		res := evalStations(t, []briefing.StationReportInput{
			makeStationReport(
				t, stRef, weather.StationCategoryReference, 10, 90, 0, now, "",
				"TAF LZA2 260500Z 2606/2613 31006KT CAVOK",
			),
		})
		assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
		require.NotNil(t, res.AutoDirection.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
		ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
		assert.Equal(t, briefing.RatingPurple, *ceil.Rating)
		assert.Nil(t, ceil.Basis)
	})

	t.Run(
		"own partial clean TAF plus covering reference TAF with unknown token stays PURPLE incomplete",
		func(t *testing.T) {
			t.Parallel()
			res := evalStations(t, []briefing.StationReportInput{
				makeStationReport(
					t, stOwn, weather.StationCategoryOwn, 0, 0, 0, now, "",
					"TAF LZA1 260500Z 2606/2613 31006KT CAVOK",
				),
				makeStationReport(
					t, stRef, weather.StationCategoryReference, 10, 90, 0, now, "",
					"TAF LZA2 260500Z 2606/2706 31006KT CAVOK ZZZUNKNOWN",
				),
			})
			assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
			require.NotNil(t, res.AutoDirection.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
		},
	)

	t.Run(
		"covering TAF capped by overlapping out-of-validity group without unknown flag is never self-lifted",
		func(t *testing.T) {
			t.Parallel()
			// Guards !pt.coversWindow in effectiveTafCheckRating: a TAF covering the window whose checks were
			// capped via OutsideValidityCapped (e.g. overlapping out-of-validity TEMPO) must NOT lift itself.
			validFrom := utcTime(2026, time.December, 26, 6, 0)
			validTo := utcTime(2026, time.December, 26, 18, 0)
			dir310 := 310
			spd6 := 6.0
			visTenKm := 10000
			syntheticCoveringTaf := &weather.Taf{
				ReportKind:   weather.ReportKindTaf,
				StationICAO:  "LZA1",
				IssuedAtUTC:  utcTime(2026, time.December, 26, 5, 0),
				ValidFromUTC: validFrom,
				ValidToUTC:   validTo,
				Groups: []weather.TafGroup{
					{
						Kind:         weather.GroupKindBase,
						ValidFromUTC: validFrom,
						ValidToUTC:   validTo,
						Elements: weather.Elements{
							Wind:        &weather.Wind{DirectionDeg: &dir310, SpeedKt: &spd6},
							VisibilityM: &visTenKm,
							CAVOK:       true,
						},
					},
					{
						Kind:          weather.GroupKindTEMPO,
						ValidFromUTC:  utcTime(2026, time.December, 26, 12, 0),
						ValidToUTC:    utcTime(2026, time.December, 26, 20, 0),
						OutOfValidity: true,
						HasWind:       true,
						Elements: weather.Elements{
							Wind:        &weather.Wind{DirectionDeg: &dir310, SpeedKt: &spd6},
							VisibilityM: &visTenKm,
							CAVOK:       true,
						},
					},
				},
			}
			res := evalStations(t, []briefing.StationReportInput{{
				Selected:     weather.SelectedStation{Station: stOwn, Category: weather.StationCategoryOwn},
				TafFetched:   true,
				TafFetchedAt: now,
				Taf:          syntheticCoveringTaf,
			}})
			assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
			require.NotNil(t, res.AutoDirection.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
			ceil := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
			assert.Equal(t, briefing.RatingPurple, *ceil.Rating)
			assert.Nil(t, ceil.Basis)
		},
	)
}

func reverseStrings(in []string) []string {
	out := make([]string, len(in))
	for i := range in {
		out[i] = in[len(in)-1-i]
	}
	return out
}

type recordingFetcher struct {
	reqs []weather.FetchRequest
}

func (f *recordingFetcher) FetchBatch(
	_ context.Context,
	reqs []weather.FetchRequest,
) ([]weather.FetchResult, []error) {
	f.reqs = append(f.reqs, reqs...)
	return make([]weather.FetchResult, len(reqs)), make([]error, len(reqs))
}

func TestFetchAndParseStations_PassesMetarInterval(t *testing.T) {
	t.Parallel()

	fetcher := &recordingFetcher{}
	svc := briefing.NewService(nil, loadTestRules(t), fetcher, nil, "test", nil)
	hourly := &weather.MetarHours{IntervalMin: 60}

	briefing.FetchAndParseStationsForTest(context.Background(), svc, []weather.SelectedStation{
		{
			Station: weather.Station{
				ICAO:    "LZA1",
				Reports: []string{"metar"},
				Hours:   weather.StationHours{Metar: hourly},
			},
		},
		{Station: weather.Station{ICAO: "LZA2", Reports: []string{"metar"}}},
	}, utcTime(2026, time.December, 26, 9, 15))

	require.Len(t, fetcher.reqs, 2)
	assert.Equal(t, time.Hour, fetcher.reqs[0].MetarInterval)
	assert.Zero(t, fetcher.reqs[1].MetarInterval)
}
