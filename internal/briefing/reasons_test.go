package briefing_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	stillMetar = "METAR LZA1 260900Z 31006KT 9999 FEW040 04/M02 Q1022"
	stillTaf   = "TAF LZA1 260815Z 2609/2618 31006KT 9999 FEW040"
)

// reasonsOf evaluates a departure of the own station at 10:00, seen at 09:15.
func reasonsOf(t *testing.T, metar, taf string) []briefing.Finding {
	t.Helper()
	now := atClock(9, 15)
	res := evaluateRole(t, briefing.RoleDeparture, now, atClock(10, 0), ownReport(t, now, metar, taf))
	return res.Findings
}

func requireReason(t *testing.T, findings []briefing.Finding, code, reason string) {
	t.Helper()
	assert.Equal(t, reason, findCheck(t, findings, "LZA1", code).Reason, code)
}

func TestEvaluate_ReasonNamesAnUnratedHazard(t *testing.T) {
	t.Parallel()

	t.Run("reported", func(t *testing.T) {
		t.Parallel()
		findings := reasonsOf(t, "METAR LZA1 260900Z 31006KT 9999 GR FEW040 04/M02 Q1022", stillTaf)
		for _, code := range []string{rules.CheckCeiling, rules.CheckVisibility, rules.CheckSurfaceWind} {
			requireReason(t, findings, code, "Hail (GR) reported at LZA1, not rated")
		}
	})
	t.Run("forecast", func(t *testing.T) {
		t.Parallel()
		findings := reasonsOf(t, stillMetar, stillTaf+" TEMPO 2610/2612 SQ")
		requireReason(t, findings, rules.CheckVisibility,
			"Squalls (SQ) forecast at LZA1 (LZA1 TAF, TEMPO 10-12Z), not rated")
	})
}

func TestEvaluate_ReasonNamesTheTimeOfTheAwaitedTaf(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		now, etd time.Time
		newest   string
		validity int
		reason   string
	}{
		"ahead": {
			now: atClock(9, 15), etd: atClock(19, 0), newest: stillTaf, validity: 9,
			reason: "No TAF covers your window yet. Expected around 1115Z: refresh then.",
		},
		"late": {
			now: atClock(12, 0), etd: atClock(19, 0), newest: stillTaf, validity: 9,
			reason: "No TAF covers your window yet. Expected since 1115Z: refresh then.",
		},
		"on another date": {
			now: atClock(23, 0), etd: atClock(23, 0).Add(16 * time.Hour), validity: 12,
			newest: "TAF LZA1 261715Z 2618/2706 31006KT 9999 FEW040",
			reason: "No TAF covers your window yet. Expected around 0515Z on 27 Dec: refresh then.",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			report := expiryReport(t, c.now, "", c.newest)
			report.Selected.Station.TafValidityH = &c.validity
			res := evaluateRole(t, briefing.RoleDeparture, c.now, c.etd, report)
			requireReason(t, res.Findings, rules.CheckVisibility, c.reason)
			requireReason(t, res.Findings, rules.CheckSurfaceWind, c.reason)
		})
	}
}

func TestEvaluate_ReasonNamesThePeriodOfTheForecast(t *testing.T) {
	t.Parallel()

	t.Run("change group", func(t *testing.T) {
		t.Parallel()
		findings := reasonsOf(t, stillMetar, stillTaf+" TEMPO 2610/2612 04012KT TSRA FEW040CB")
		assert.Contains(t, findCheck(t, findings, "LZA1", rules.CheckCrosswind).Reason, "(LZA1 TAF, TEMPO 10-12Z)")
		requireReason(t, findings, rules.CheckThunderstorm,
			"Thunderstorm/CB active at LZA1 (LZA1 TAF, TEMPO 10-12Z)")
	})
	t.Run("probability", func(t *testing.T) {
		t.Parallel()
		findings := reasonsOf(t, stillMetar, stillTaf+" PROB30 TEMPO 2610/2612 TSRA FEW040CB")
		requireReason(t, findings, rules.CheckThunderstorm,
			"Thunderstorm/CB forecast at LZA1 (LZA1 TAF, PROB30 TEMPO 10-12Z)")
	})
}

func TestEvaluate_ReasonNamesAnUnreadableGroup(t *testing.T) {
	t.Parallel()

	requireReason(t, reasonsOf(t, "METAR LZA1 260900Z 31006KT //// FEW040 04/M02 Q1022", ""),
		rules.CheckVisibility, "Visibility group missing or unreadable at LZA1 (LZA1 METAR): ////")
	requireReason(t, reasonsOf(t, "METAR LZA1 260900Z 31006KT 9999 BKN/// 04/M02 Q1022", ""),
		rules.CheckCeiling, "Ceiling group unreadable at LZA1 (LZA1 METAR): BKN///")
	requireReason(t, reasonsOf(t, stillMetar+" FOOBAR", stillTaf),
		rules.CheckVisibility, "Unrecognized group at LZA1 (LZA1 METAR): FOOBAR")
}

func TestEvaluate_ChecksNameTheStationTheyComeFrom(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	station := validityStation("LZB1")
	reference := makeStationReport(t, station, weather.StationCategoryReference, 9, 90, 30, now,
		"METAR LZB1 260900Z 31006KT 9999 FEW040 04/M02 Q1022", "TAF LZB1 260815Z 2609/2618 31006KT 9999 FEW040")
	res := evaluateRole(t, briefing.RoleDeparture, now, atClock(10, 0), reference)

	named := 0
	for _, f := range res.Findings {
		assert.NotContains(t, f.Reason, "via ")
		if f.Kind != briefing.KindCheck || f.Values["station_icao"] != "LZB1" {
			assert.NotContains(t, f.Values, "via_station", f.Reason)
			continue
		}
		named++
		assert.Equal(t, "LZB1", f.Values["via_station"], f.Reason)
		assert.InDelta(t, 9.0, f.Values["distance_nm"], 0, f.Reason)
		assert.Equal(t, 30, f.Values["elev_diff_ft"], f.Reason)
	}
	require.Positive(t, named)
}

// the headline names only what caps the check.
func TestHeadline_NamesOnlyTheReportsWhichCap(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	own := func(metar, taf string) briefing.StationReportInput { return ownReport(t, now, metar, taf) }
	other := func(metar, taf string) briefing.StationReportInput {
		return makeStationReport(
			t, validityStation(otherICAO), weather.StationCategoryReference, 10, 90, 0, now, metar, taf,
		)
	}
	const calm = "31006KT 9999 FEW045"
	metar := "METAR LZA1 260900Z " + calm + " 04/M02 Q1022"
	taf := "TAF LZA1 260800Z 2609/2618 " + calm
	for name, tc := range map[string]struct {
		etd      time.Time
		check    string
		stations []briefing.StationReportInput
		absent   string
	}{
		"a METAR which is only context": {
			atClock(14, 0), rules.CheckVisibility,
			[]briefing.StationReportInput{own(metar+" METARFOO", taf+" TAFFOO")},
			"METARFOO",
		},
		"the TAF of another station which is only a note": {
			atClock(9, 30), rules.CheckVisibility,
			[]briefing.StationReportInput{
				own("", taf),
				other("METAR LZA2 260900Z "+calm+" 04/M02 Q1022 MFOO", "TAF LZA2 260800Z 2609/2618 "+calm+" TFOO"),
			},
			"TFOO",
		},
		"wind shear of another aerodrome which caps nothing": {
			atClock(10, 30), rules.CheckVisibility,
			[]briefing.StationReportInput{
				own(metar, taf+" TEMPO 2610/2612 SQ"), other("METAR LZA2 260900Z "+calm+" 04/M02 Q1022 WS R27", ""),
			},
			"WS R27",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res := evaluateRole(t, briefing.RoleQuickCheck, now, tc.etd, tc.stations...)
			assert.NotContains(t, findCheck(t, res.Findings, ownICAO, tc.check).Reason, tc.absent)
		})
	}
}
