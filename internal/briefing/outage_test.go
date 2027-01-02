package briefing_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// testAnswer is one METAR or TAF answer. Without a text and an error it is empty.
type testAnswer struct {
	raw string
	err error
	at  time.Time
}

type testStation struct {
	metar, taf testAnswer
	// replaced is the answer for the TAF valid now, none without one
	replaced *testAnswer
	// category is own without one
	category string
}

const (
	shownMetar = "260900Z 27006KT 9999 FEW045 04/M02 Q1022"
	shownTaf   = "260800Z 2609/2618 27007KT 9999 SCT045"
)

func metarText(icao, rest string) string { return "METAR " + icao + " " + rest }

func tafText(icao, rest string) string { return "TAF " + icao + " " + rest }

// outageCase holds the two runs of a case: the one which wrote the shown briefing and the refresh.
type outageCase struct {
	shown, run     briefing.EvalInput
	shownAt, runAt time.Time
	shownStations  map[string]*testStation
	runStations    map[string]*testStation
}

// newOutageCase has two stations which answer the same in both runs.
func newOutageCase(t *testing.T) *outageCase {
	t.Helper()

	c := &outageCase{
		shownAt: utcTime(2026, time.December, 26, 9, 15),
		runAt:   utcTime(2026, time.December, 26, 9, 35),
	}
	stations := func(at time.Time) map[string]*testStation {
		out := map[string]*testStation{}
		for _, icao := range []string{"LZZ1", "LZZ2"} {
			out[icao] = &testStation{
				metar: testAnswer{raw: metarText(icao, shownMetar), at: at},
				taf:   testAnswer{raw: tafText(icao, shownTaf), at: at},
			}
		}
		return out
	}
	c.shownStations, c.runStations = stations(c.shownAt), stations(c.shownAt)
	base := briefing.EvalInput{
		FlightKind: briefing.FlightKindQuickCheck,
		ETD:        utcTime(2026, time.December, 26, 10, 30),
		Seed:       validSeed(),
		Rules:      loadTestRules(t),
		Aerodromes: []briefing.AerodromeEvalInput{{
			Role:      briefing.RoleQuickCheck,
			Aerodrome: weather.AerodromeRef{ICAO: "LZZ1", Lat: 46.5, Lon: 10.5},
		}},
	}
	base.ETDAfterMin = 30
	c.shown, c.run = base, base
	c.run.Aerodromes = slices.Clone(base.Aerodromes)
	return c
}

// stationReport is a station with its answers, as a run at now reads them.
func stationReport(icao string, st *testStation, now time.Time) briefing.StationReportInput {
	report := briefing.StationReportInput{Selected: weather.SelectedStation{
		Station:  weather.Station{ICAO: icao, Reports: []string{"metar", "taf"}},
		Category: cmp.Or(st.category, weather.StationCategoryOwn),
	}}
	result := func(kind string, a testAnswer) weather.FetchResult {
		status := weather.FetchStatusOK
		if a.raw == "" {
			status = weather.FetchStatusEmpty
		}
		return weather.FetchResult{StationICAO: icao, Kind: kind, Status: status, RawText: a.raw, FetchedAt: a.at}
	}
	briefing.ReportsForTest(&report,
		result(weather.FetchKindMetar, st.metar), st.metar.err,
		result(weather.FetchKindTaf, st.taf), st.taf.err, now)
	if st.replaced != nil {
		briefing.ReplacedTafForTest(&report, result(weather.FetchKindTaf, *st.replaced), st.replaced.err, now)
	}
	return report
}

// outage fails the METAR of the second station, which leaves the other answers as they are.
func (c *outageCase) outage() {
	c.runStations["LZZ2"].metar = testAnswer{err: weather.ErrUpstreamUnreachable, at: c.runAt}
}

func (c *outageCase) keeps(t *testing.T) bool {
	t.Helper()

	build := func(in briefing.EvalInput, stations map[string]*testStation, now time.Time) briefing.EvalInput {
		in.NowUTC = now
		in.Aerodromes = slices.Clone(in.Aerodromes)
		if in.Aerodromes[0].Stations != nil {
			return in
		}
		for _, icao := range slices.Sorted(maps.Keys(stations)) {
			in.Aerodromes[0].Stations = append(in.Aerodromes[0].Stations, stationReport(icao, stations[icao], now))
		}
		return in
	}
	kept, err := briefing.KeepsBriefingForTest(
		build(c.shown, c.shownStations, c.shownAt), build(c.run, c.runStations, c.runAt))
	require.NoError(t, err)
	return kept
}

func TestOutageRule_Errors(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		metar, taf error
		want       bool
	}{
		"no error":                 {},
		"unreachable":              {metar: weather.ErrUpstreamUnreachable, want: true},
		"status":                   {metar: weather.ErrUpstreamStatus, want: true},
		"server status":            {metar: weather.ErrUpstreamServer, want: true},
		"paused":                   {metar: weather.ErrRequestsPaused, want: true},
		"request wait":             {metar: weather.ErrRequestWait, want: true},
		"deadline":                 {metar: fmt.Errorf("fetch: %w", context.DeadlineExceeded), want: true},
		"both reports":             {metar: weather.ErrRequestWait, taf: weather.ErrUpstreamStatus, want: true},
		"invalid text":             {metar: weather.ErrInvalidWeatherText},
		"outage and other station": {metar: weather.ErrUpstreamStatus, taf: weather.ErrStationMismatch},
		"outage and too large":     {metar: weather.ErrUpstreamStatus, taf: weather.ErrResponseTooLarge},
		"outage and bad station":   {metar: weather.ErrUpstreamStatus, taf: weather.ErrInvalidStation},
		"outage and new error":     {metar: weather.ErrUpstreamStatus, taf: errors.New("something new")},
		"outage and canceled":      {metar: weather.ErrUpstreamStatus, taf: context.Canceled},
		"only another error":       {taf: weather.ErrStationMismatch},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOutageCase(t)
			if c.metar != nil {
				o.runStations["LZZ2"].metar = testAnswer{err: c.metar, at: o.runAt}
			}
			if c.taf != nil {
				o.runStations["LZZ2"].taf = testAnswer{err: c.taf, at: o.runAt}
			}
			assert.Equal(t, c.want, o.keeps(t))
		})
	}
}

// the shown briefing has the input before, the refresh answers after next to an outage of another station.
func TestOutageRule_News(t *testing.T) {
	t.Parallel()

	metar := func(rest string) string { return metarText("LZZ1", rest) }
	taf := func(rest string) string { return tafText("LZZ1", rest) }
	old, fresh := utcTime(2026, time.December, 26, 9, 0), utcTime(2026, time.December, 26, 9, 34)
	answer := func(raw string) testAnswer { return testAnswer{raw: raw, at: fresh} }
	failed := testAnswer{err: weather.ErrUpstreamUnreachable, at: fresh}
	empty := testAnswer{at: fresh}

	const calm = " 27006KT 9999 FEW045 04/M02 Q1022"
	nilMetar, newNil := metar("260900Z NIL"), metar("260930Z NIL")
	type pair struct {
		before *testAnswer
		after  testAnswer
		want   bool
	}
	metarCases := map[string]pair{
		"same text":                  {after: answer(metar(shownMetar)), want: true},
		"newer":                      {after: answer(metar("260930Z" + calm))},
		"other text, same time":      {after: answer(metar("260900Z 27012KT 9999 FEW045 04/M02 Q1022"))},
		"older":                      {after: answer(metar("260830Z" + calm)), want: true},
		"older history":              {after: answer(metar(shownMetar) + "\n" + metar("260830Z"+calm)), want: true},
		"empty, fetched later":       {after: empty},
		"empty, fetched earlier":     {after: testAnswer{at: old}, want: true},
		"empty as before":            {before: &empty, after: empty, want: true},
		"report after empty":         {before: &empty, after: answer(metar(shownMetar))},
		"empty after NIL":            {before: new(answer(nilMetar)), after: empty, want: true},
		"newer NIL":                  {after: answer(newNil)},
		"NIL of the same time":       {after: answer(nilMetar)},
		"older NIL":                  {after: answer(metar("260830Z NIL")), want: true},
		"NIL as before":              {before: new(answer(nilMetar)), after: answer(nilMetar)},
		"empty after a failed input": {before: &failed, after: empty},
		"after a failed input":       {before: &failed, after: answer(metar(shownMetar))},
		"same time second report": {
			after: answer(metar(shownMetar) + "\n" + metar("260900Z 27012KT CAVOK 04/M02 Q1022")),
		},
		"unreadable line":          {after: answer(metar(shownMetar) + "\n" + metar("999999Z"))},
		"older, unreadable line":   {after: answer(metar("260830Z"+calm) + "\n" + metar("999999Z"))},
		"future line":              {after: answer(metar(shownMetar) + "\n" + metar("261100Z"+calm))},
		"cannot be read":           {after: answer(metar("999999Z"))},
		"cannot be read as before": {before: new(answer(metar("999999Z"))), after: answer(metar("999999Z"))},
	}
	tafCases := map[string]pair{
		"same text":             {after: answer(taf(shownTaf)), want: true},
		"newer":                 {after: answer(taf("260900Z 2609/2618 27007KT 9999 SCT045"))},
		"other text, same time": {after: answer(taf("260800Z 2609/2618 27017KT 9999 SCT045"))},
		"older":                 {after: answer(taf("260500Z 2606/2615 27007KT 9999 SCT045")), want: true},
		"without an issue time": {after: answer(taf("2609/2618 27007KT 9999 SCT045"))},
		"undated as before": {
			before: new(answer(taf("2609/2618 27007KT 9999 SCT045"))),
			after:  answer(taf("2609/2618 27007KT 9999 SCT045")),
			want:   true,
		},
		"empty, fetched later":       {after: empty},
		"empty, fetched earlier":     {after: testAnswer{at: old}, want: true},
		"empty as before":            {before: &empty, after: empty, want: true},
		"newer CNL":                  {after: answer(taf("260900Z 2609/2618 CNL"))},
		"older CNL":                  {after: answer(taf("260500Z 2609/2618 CNL")), want: true},
		"empty after a failed input": {before: &failed, after: empty},
		"after a failed input":       {before: &failed, after: answer(taf(shownTaf))},
		"same time second report": {
			after: answer(taf(shownTaf) + "\n" + taf("260800Z 2609/2618 27017KT 9999 SCT045")),
		},
		"unreadable report":   {after: answer(taf(shownTaf) + "\n" + taf("999999Z"))},
		"report without time": {after: answer(taf(shownTaf) + "\n" + taf("2609/2618 VRB02KT CAVOK"))},
		"future report":       {after: answer(taf(shownTaf) + "\n" + taf("261100Z 2612/2621 27007KT CAVOK"))},
		"cannot be read":      {after: answer(taf("999999Z"))},
	}
	// a shown input which is stale, NIL or listed with a gap is no baseline for an earlier report
	untrusted := func(before string, after testAnswer) pair {
		b := answer(before)
		return pair{before: &b, after: after}
	}
	olderMetar := answer(metar("260630Z" + calm))
	metarCases["older than a stale input"] = untrusted(metar("260700Z"+calm), olderMetar)
	metarCases["older than NIL"] = untrusted(nilMetar, olderMetar)
	metarCases["older than a report with an unreadable line"] = untrusted(
		metar(shownMetar)+"\n"+metar("999999Z"),
		olderMetar,
	)
	metarCases["older than a report with a second one"] = untrusted(
		metar(shownMetar)+"\n"+metar("260900Z 27012KT CAVOK 04/M02 Q1022"), olderMetar)
	metarCases["empty, fetched earlier than a stale input"] = untrusted(metar("260700Z"+calm), testAnswer{at: old})
	metarCases["stale as before"] = pair{
		before: new(answer(metar("260700Z" + calm))), after: answer(metar("260700Z" + calm)), want: true,
	}

	red := answer(taf("260800Z 2609/2618 27007KT 0500 FG VV001"))
	tafCases["older than a future one"] = untrusted(taf("261100Z 2609/2618 27007KT 9999 SCT045"), red)
	tafCases["older than an expired one"] = untrusted(taf("260850Z 2606/2609 27007KT 9999 SCT045"), red)
	tafCases["older than a future and expired one"] = untrusted(taf("261100Z 2606/2609 27007KT 9999 SCT045"), red)
	tafCases["older than one which misses the window"] = untrusted(
		taf("260900Z 2612/2621 27007KT 9999 SCT045"), red)
	tafCases["older than one with unconfirmed dates"] = untrusted(taf("260900Z 2718/2803 27007KT CAVOK"), red)
	tafCases["older than a report with an unreadable one"] = untrusted(taf(shownTaf)+"\n"+taf("999999Z"),
		answer(taf("260500Z 2606/2615 27007KT 0500 FG VV001")))
	tafCases["older than a CNL"] = untrusted(taf("260900Z 2609/2618 CNL"), red)
	tafCases["empty, fetched earlier than a future one"] = untrusted(
		taf("261100Z 2609/2618 27007KT 9999 SCT045"), testAnswer{at: old})

	for kind, cases := range map[string]map[string]pair{"metar": metarCases, "taf": tafCases} {
		for name, c := range cases {
			t.Run(kind+"/"+name, func(t *testing.T) {
				t.Parallel()
				o := newOutageCase(t)
				o.outage()
				before, after := &o.shownStations["LZZ1"].metar, &o.runStations["LZZ1"].metar
				if kind == "taf" {
					before, after = &o.shownStations["LZZ1"].taf, &o.runStations["LZZ1"].taf
				}
				if c.before != nil {
					*before = *c.before
					before.at = o.shownAt
				}
				*after = c.after
				assert.Equal(t, c.want, o.keeps(t))
			})
		}
	}
}

// the second station is a reference one, so that a gap of its report is not listed while the first one covers.
// Its shown report is no sound baseline, so an earlier one is news.
func TestOutageRule_Baseline(t *testing.T) {
	t.Parallel()

	const redTaf = "260500Z 2609/2618 27007KT 0500 FG VV001"
	type baselineCase struct {
		report, before, after string
		etdAfterMin           int // 0 keeps the case's window of 10:30 to 11:00
		want                  bool
	}
	cases := map[string]baselineCase{
		"TAF which covers the window": {report: "taf", before: shownTaf, after: redTaf, want: true},
		"TAF which starts after the window": {
			report: "taf", before: "260900Z 2612/2621 27007KT 9999 SCT045", after: redTaf,
		},
		"TAF which ends before the window": {
			report: "taf", before: "260850Z 2606/2610 27007KT 9999 SCT045", after: redTaf,
		},
		"TAF which ends inside the window": {
			report: "taf", before: "260850Z 2606/2611 27007KT 9999 SCT045", after: redTaf, etdAfterMin: 60,
		},
		"TAF which starts inside the window": {
			report: "taf", before: "260900Z 2611/2618 27007KT 9999 SCT045", after: redTaf, etdAfterMin: 60,
		},
		"TAF which ends with the window": {
			report: "taf", before: "260850Z 2606/2611 27007KT 9999 SCT045", after: redTaf, want: true,
		},
		"TAF with an unrecognized group": {report: "taf", before: shownTaf + " FOOBAR", after: redTaf},
		"METAR with an unrecognized group": {
			report: "metar", before: shownMetar + " FOOBAR",
			after: "260830Z 27006KT 9999 TSRA FEW045CB 04/M02 Q1022",
		},
		"METAR without present weather": {
			report: "metar", before: "260900Z 27006KT 9999 // FEW045 04/M02 Q1022",
			after: "260830Z 27006KT 9999 TSRA FEW045CB 04/M02 Q1022",
		},
	}
	olderMetar := "260830Z 27030G45KT 9999 FEW045 04/M02 Q1022"
	for name, before := range map[string]string{
		"METAR without wind values":  "260900Z /////KT 9999 FEW045 04/M02 Q1022",
		"METAR without a wind group": "260900Z 9999 FEW045 04/M02 Q1022",
		"METAR without a visibility": "260900Z 27006KT //// FEW045 04/M02 Q1022",
		"METAR without a ceiling":    "260900Z 27006KT 9999 BKN/// 04/M02 Q1022",
		"METAR without sky values":   "260900Z 27006KT 9999 ////// 04/M02 Q1022",
		"METAR without a sky group":  "260900Z 27006KT 9999 04/M02 Q1022",
		"METAR without temperatures": "260900Z 27006KT 9999 FEW045 ///// Q1022",
		"METAR trend without values": shownMetar + " TEMPO /////KT",
		"METAR trend with fog only":  shownMetar + " TEMPO FG",
	} {
		cases[name] = baselineCase{report: "metar", before: before, after: olderMetar}
	}
	for name, before := range map[string]string{
		"TAF without wind values":      "260800Z 2609/2618 /////KT 9999 SCT045",
		"TAF without a visibility":     "260800Z 2609/2618 27007KT //// SCT045",
		"TAF without a ceiling":        "260800Z 2609/2618 27007KT 9999 BKN///",
		"TAF change without wind":      shownTaf + " TEMPO 2612/2614 /////KT",
		"TAF change without a ceiling": shownTaf + " BECMG 2612/2614 BKN///",
		"TAF change with fog only":     shownTaf + " TEMPO 2612/2614 FG",
	} {
		cases[name] = baselineCase{report: "taf", before: before, after: redTaf}
	}
	for name, before := range map[string]string{
		"METAR with calm wind and CAVOK": "260900Z 00000KT CAVOK 04/M02 Q1022",
		"automatic METAR without clouds": "260900Z AUTO VRB02KT 9999 NCD M04/M06 Q1022",
		"METAR with a trend":             shownMetar + " BECMG 27010KT",
	} {
		cases[name] = baselineCase{report: "metar", before: before, after: olderMetar, want: true}
	}
	cases["TAF with change groups"] = baselineCase{
		report: "taf", before: shownTaf + " BECMG 2612/2614 27010KT TEMPO 2614/2616 4000 -RA BKN030",
		after: redTaf, want: true,
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOutageCase(t)
			if c.etdAfterMin != 0 {
				o.shown.ETDAfterMin, o.run.ETDAfterMin = c.etdAfterMin, c.etdAfterMin
			}
			o.shownStations["LZZ2"].category = weather.StationCategoryReference
			o.runStations["LZZ2"].category = weather.StationCategoryReference
			broken := testAnswer{err: weather.ErrUpstreamUnreachable, at: o.runAt}
			before, after, text := &o.shownStations["LZZ2"].taf, &o.runStations["LZZ2"].taf, tafText
			if c.report == "metar" {
				before, after, text = &o.shownStations["LZZ2"].metar, &o.runStations["LZZ2"].metar, metarText
				o.runStations["LZZ1"].metar = broken
			} else {
				o.runStations["LZZ1"].taf = broken
			}
			*before = testAnswer{raw: text("LZZ2", c.before), at: o.shownAt}
			*after = testAnswer{raw: text("LZZ2", c.after), at: o.runAt}
			assert.Equal(t, c.want, o.keeps(t))
		})
	}
}

// departure and destination have their own windows and share the reference station LZZ2, whose shown TAF covers
// only the one of the departure.
func TestOutageRule_BaselineOfASharedStation(t *testing.T) {
	t.Parallel()

	for name, destination := range map[string]string{"other destination": "LZZ3", "round trip": "LZZ1"} {
		for taf, want := range map[string]bool{"2609/2612": false, "2609/2618": true} {
			t.Run(name+"/"+taf, func(t *testing.T) {
				t.Parallel()
				o := newOutageCase(t)
				build := func(in briefing.EvalInput, now time.Time, refresh bool) briefing.EvalInput {
					shared := &testStation{
						category: weather.StationCategoryReference,
						metar:    testAnswer{raw: metarText("LZZ2", shownMetar), at: o.shownAt},
						taf: testAnswer{
							raw: tafText("LZZ2", "260800Z "+taf+" 27007KT 9999 SCT045"),
							at:  o.shownAt,
						},
					}
					if refresh {
						shared.taf.raw = tafText("LZZ2", "260500Z 2609/2618 27007KT 0500 FG VV001")
					}
					own := func(icao string) *testStation {
						st := &testStation{
							metar: testAnswer{raw: metarText(icao, shownMetar), at: o.shownAt},
							taf:   testAnswer{raw: tafText(icao, shownTaf), at: o.shownAt},
						}
						if refresh {
							st.metar = testAnswer{err: weather.ErrUpstreamUnreachable, at: now}
						}
						return st
					}
					aerodrome := func(role, icao string, target time.Time) briefing.AerodromeEvalInput {
						return briefing.AerodromeEvalInput{
							Role:       role,
							Aerodrome:  weather.AerodromeRef{ICAO: icao, Lat: 46.5, Lon: 10.5},
							TargetTime: target,
							Stations: []briefing.StationReportInput{
								stationReport(icao, own(icao), now), stationReport("LZZ2", shared, now),
							},
						}
					}
					in.NowUTC, in.FlightKind = now, briefing.FlightKindRoute
					in.Aerodromes = []briefing.AerodromeEvalInput{
						aerodrome(briefing.RoleDeparture, "LZZ1", in.ETD),
						aerodrome(briefing.RoleDestination, destination, utcTime(2026, time.December, 26, 14, 0)),
					}
					return in
				}
				kept, err := briefing.KeepsBriefingForTest(
					build(o.shown, o.shownAt, false),
					build(o.run, o.runAt, true),
				)
				require.NoError(t, err)
				assert.Equal(t, want, kept)
			})
		}
	}
}

// every answer stays the same next to the outage, something else differs.
func TestOutageRule_Basis(t *testing.T) {
	t.Parallel()

	aircraft := func(rev uuid.UUID) *briefing.AircraftInput {
		return &briefing.AircraftInput{RegistrationID: uuid.Nil, Registration: "D-TEST", TypeRevID: rev, RegRevID: rev}
	}
	revision := uuid.Must(uuid.NewV7())
	station := func(icao string) weather.Station {
		return weather.Station{ICAO: icao, Reports: []string{"metar", "taf"}}
	}
	for name, c := range map[string]struct {
		change func(o *outageCase)
		want   bool
	}{
		"nothing":   {change: func(*outageCase) {}, want: true},
		"departure": {change: func(o *outageCase) { o.run.ETD = o.run.ETD.Add(time.Minute) }},
		"window":    {change: func(o *outageCase) { o.run.ETDAfterMin++ }},
		"aircraft":  {change: func(o *outageCase) { o.run.Aircraft = aircraft(revision) }},
		"same aircraft": {change: func(o *outageCase) {
			o.shown.Aircraft, o.run.Aircraft = aircraft(revision), aircraft(revision)
		}, want: true},
		"aircraft revision": {change: func(o *outageCase) {
			o.shown.Aircraft, o.run.Aircraft = aircraft(revision), aircraft(uuid.Must(uuid.NewV7()))
		}},
		"minima":         {change: func(o *outageCase) { o.run.Minima.RevID, o.run.Minima.Hash = &revision, "other" }},
		"reference data": {change: func(o *outageCase) { o.run.Seed.Hash = "other" }},
		"start of the reference data": {change: func(o *outageCase) {
			o.run.Seed.ValidFrom = new(o.run.Seed.ValidFrom.AddDate(0, 0, -1))
		}},
		"aircraft type no longer unverified": {change: func(o *outageCase) {
			o.shown.Aircraft, o.run.Aircraft = aircraft(revision), aircraft(revision)
			o.shown.Aircraft.TypeUnverified = true
		}},
		"registration no longer unverified": {change: func(o *outageCase) {
			o.shown.Aircraft, o.run.Aircraft = aircraft(revision), aircraft(revision)
			o.shown.Aircraft.RegUnverified = true
		}},
		"end of the reference data": {change: func(o *outageCase) {
			o.run.Seed.ValidTo = new(o.run.Seed.ValidTo.AddDate(0, 1, 0))
		}},
		"reference data disabled": {change: func(o *outageCase) { o.run.Seed.Enabled = false }},
		"rules version": {change: func(o *outageCase) {
			changed := *o.run.Rules
			changed.Version += "-next"
			o.run.Rules = &changed
		}},
		"station removed": {change: func(o *outageCase) {
			o.shownStations["LZZ3"] = &testStation{metar: testAnswer{at: o.shownAt}, taf: testAnswer{at: o.shownAt}}
		}},
		"station category": {change: func(o *outageCase) {
			o.runStations["LZZ1"].category = weather.StationCategoryReference
		}},
		"station added": {change: func(o *outageCase) {
			o.runStations["LZZ3"] = &testStation{metar: testAnswer{at: o.shownAt}, taf: testAnswer{at: o.shownAt}}
		}},
		"missing pin removed": {change: func(o *outageCase) {
			o.shown.Aerodromes[0].MissingPinnedStations = []string{"LZZ9"}
		}},
		"missing pin stays": {change: func(o *outageCase) {
			o.shown.Aerodromes[0].MissingPinnedStations = []string{"LZZ9"}
			o.run.Aerodromes[0].MissingPinnedStations = []string{"LZZ9"}
		}, want: true},
		"station over the limit removed": {change: func(o *outageCase) {
			o.shown.Aerodromes[0].StationsOverLimit = []weather.Station{station("LZZ9")}
		}},
		"departure window ended": {change: func(o *outageCase) {
			o.runAt = o.run.ETD.Add(time.Hour)
			o.outage()
		}},
		"departure window had ended": {change: func(o *outageCase) {
			o.shownAt, o.runAt = o.run.ETD.Add(time.Hour), o.run.ETD.Add(2*time.Hour)
			o.outage()
		}, want: true},
		"METAR starts to count": {change: func(o *outageCase) {
			o.shown.ETD = o.shownAt.Add(3*time.Hour + 10*time.Minute)
			o.run.ETD = o.shown.ETD
		}},
		// the shown ratings ended with the start of the window, so the kept briefing does not pass for checked
		"the run crossed into the refresh window": {change: func(o *outageCase) {
			o.shown.ETD = o.shownAt.Add(2*time.Hour + 10*time.Minute)
			o.run.ETD = o.shown.ETD
		}, want: true},
		"METAR role stays": {change: func(o *outageCase) {
			o.shown.ETD = o.shownAt.Add(5 * time.Hour)
			o.run.ETD = o.shown.ETD
		}, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOutageCase(t)
			o.outage()
			c.change(o)
			assert.Equal(t, c.want, o.keeps(t))
		})
	}
}

func TestOutageRule_IgnoresMetarRolesOfUnratedAerodromes(t *testing.T) {
	t.Parallel()

	o := newOutageCase(t)
	o.outage()
	for _, in := range []*briefing.EvalInput{&o.shown, &o.run} {
		in.FlightKind = briefing.FlightKindRoute
		departure := in.Aerodromes[0]
		departure.Role = briefing.RoleDeparture
		// its METAR becomes primary between the two runs
		in.Aerodromes = []briefing.AerodromeEvalInput{departure, {
			Role:       briefing.RoleDestination,
			Aerodrome:  weather.AerodromeRef{ICAO: "LZZ3", Lat: 47, Lon: 11},
			TargetTime: o.shownAt.Add(2*time.Hour + 10*time.Minute),
			OutOfSeed:  true,
		}}
	}
	assert.True(t, o.keeps(t))
}

// an aerodrome without an arrival time is not rated and stores no inputs.
func TestOutageRule_IgnoresStationsOfUnratedAerodromes(t *testing.T) {
	t.Parallel()

	o := newOutageCase(t)
	o.outage()
	for _, in := range []*briefing.EvalInput{&o.shown, &o.run} {
		in.FlightKind = briefing.FlightKindRoute
		unrated := briefing.AerodromeEvalInput{
			Role:          briefing.RoleDestination,
			Aerodrome:     weather.AerodromeRef{ICAO: "LZZ3", Lat: 47, Lon: 11},
			NoArrivalTime: true,
		}
		report := briefing.StationReportInput{Selected: weather.SelectedStation{
			Station:  weather.Station{ICAO: "LZZ3", Reports: []string{"metar", "taf"}},
			Category: weather.StationCategoryOwn,
		}}
		raw := metarText("LZZ3", shownMetar)
		if in == &o.run {
			raw = metarText("LZZ3", "260930Z 27006KT CAVOK 04/M02 Q1022")
		}
		briefing.ReportsForTest(&report,
			weather.FetchResult{Status: weather.FetchStatusOK, RawText: raw, FetchedAt: o.runAt}, nil,
			weather.FetchResult{Status: weather.FetchStatusEmpty, FetchedAt: o.runAt}, nil, o.runAt)
		unrated.Stations = []briefing.StationReportInput{report}
		departure := in.Aerodromes[0]
		departure.Role = briefing.RoleDeparture
		in.Aerodromes = []briefing.AerodromeEvalInput{departure, unrated}
	}
	assert.True(t, o.keeps(t))
}

// awcUpstream answers as NOAA AWC, by kind (metar, taf or taf-valid for the TAF valid now) with a status or a text
// instead of a calm report.
type awcUpstream struct {
	mu     sync.Mutex
	status map[string]int
	text   map[string]string
	hits   map[string]int
	total  int
}

func (u *awcUpstream) RoundTrip(req *http.Request) (*http.Response, error) {
	station, kind := req.URL.Query().Get("ids"), req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
	if req.URL.Query().Get("time") == "valid" {
		kind += "-valid"
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.total++
	u.hits[kind+":"+station]++
	body := fmt.Sprintf("METAR %s 260900Z 27006KT 9999 FEW045 04/M02 Q1022", station)
	if kind == weather.FetchKindTaf {
		body = fmt.Sprintf("TAF %s 260800Z 2609/2618 27007KT 9999 SCT045", station)
	}
	if text, ok := u.text[kind+":"+station]; ok {
		body = text
	}
	status := http.StatusOK
	if set, ok := u.status[kind]; ok {
		status = set
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func (u *awcUpstream) set(metar, taf int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.status = map[string]int{weather.FetchKindMetar: metar, weather.FetchKindTaf: taf}
}

func (u *awcUpstream) setText(report, text string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.text = map[string]string{report: text}
}

func (u *awcUpstream) requests() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.total
}

func (u *awcUpstream) reports(kind string) []weather.FetchRequest {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []weather.FetchRequest
	for key := range u.hits {
		if station, ok := strings.CutPrefix(key, kind+":"); ok {
			out = append(out, weather.FetchRequest{StationICAO: station, Kind: kind})
		}
	}
	return out
}

func (e *jobEnv) run(t *testing.T, w testWorker, flightID uuid.UUID, trigger, state string) uuid.UUID {
	t.Helper()

	job, existing, err := w.EnqueueJob(context.Background(), e.userID, flightID, trigger)
	require.NoError(t, err)
	require.False(t, existing)
	e.awaitState(t, job.ID, state)
	return job.ID
}

// requireRefreshFailure checks the failure in status, detail and list, and no failure for an empty code.
func (e *jobEnv) requireRefreshFailure(t *testing.T, flightID uuid.UUID, code string) {
	t.Helper()

	ctx := context.Background()
	status, err := e.service.GetBriefingStatus(ctx, e.userID, flightID)
	require.NoError(t, err)
	detail, err := e.service.GetFlight(ctx, e.userID, flightID)
	require.NoError(t, err)
	listed, _, err := e.service.ListFlights(ctx, e.userID, nil)
	require.NoError(t, err)
	failures := []*briefing.RefreshFailure{status.RefreshFailure, detail.Flight.RefreshFailure}
	for _, summary := range listed {
		if summary.ID == flightID {
			failures = append(failures, summary.RefreshFailure)
		}
	}
	require.Len(t, failures, 3)

	assert.Equal(t, code != "", status.RefreshFailed)
	for _, failure := range failures {
		if code == "" {
			assert.Nil(t, failure)
			continue
		}
		require.NotNil(t, failure)
		assert.Equal(t, &code, failure.ErrorCode)
		assert.False(t, failure.FailedAt.IsZero())
	}
}

func TestJobWorker_RefreshDuringOutageKeepsTheBriefing(t *testing.T) {
	env := newJobEnv(t)
	start := env.clock.Now()
	at := func(d time.Duration) { env.clock.Set(start.Add(d)) }
	upstream := &awcUpstream{hits: map[string]int{}}
	client := weather.NewAWCClient(weather.AWCConfig{
		HTTPClient: &http.Client{Transport: upstream}, Now: env.clock.Now, RetryBackoff: time.Millisecond,
		RequestsPerMinute: 100_000, RequestBurst: 1000,
	}, nil)
	env.service = briefing.NewService(
		env.app, loadTestRules(t), client, nil, "test", logging.New(env.logs),
	).WithClock(env.clock.Now)
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)
	// far enough that no METAR role changes during the test
	env.exec(t, `UPDATE app.flight SET etd_utc = etd_utc + interval '10 hours' WHERE id = $1`, flightID)

	refresh := func(state string) uuid.UUID {
		t.Helper()
		return env.run(t, worker, flightID, briefing.TriggerRefresh, state)
	}
	kept := func(snapshots int64, step string) {
		t.Helper()
		id := refresh(briefing.JobStateFailed)
		job := env.job(t, id)
		assert.Equal(t, new(briefing.JobErrorWeatherUnavailable), job.ErrorCode, step)
		assert.Equal(t, int32(1), job.Attempt, step)
		assert.Equal(t, snapshots, env.snapshots(t, flightID), step)
		env.requireRefreshFailure(t, flightID, briefing.JobErrorWeatherUnavailable)
	}
	written := func(snapshots int64, step string) {
		t.Helper()
		refresh(briefing.JobStateSucceeded)
		assert.Equal(t, snapshots, env.snapshots(t, flightID), step)
		env.requireRefreshFailure(t, flightID, "")
	}

	env.run(t, worker, flightID, briefing.TriggerCreate, briefing.JobStateSucceeded)
	// the METAR answers have expired, the TAFs of the briefing are still cached
	at(25 * time.Minute)
	upstream.set(http.StatusInternalServerError, http.StatusInternalServerError)
	kept(1, "failed fetches and cached TAFs of the briefing")
	requests := upstream.requests()
	kept(1, "remembered failures")
	assert.Equal(t, requests, upstream.requests())
	at(50 * time.Minute)
	kept(1, "nothing answers")
	assert.InDelta(t, 3, worker.metric(t, "briefing_job_outcomes_total",
		map[string]string{"outcome": "failed", "failure_class": briefing.JobErrorWeatherUnavailable}), 0)

	// another run of the same stations fetched newer TAFs
	at(55 * time.Minute)
	upstream.set(http.StatusInternalServerError, http.StatusOK)
	upstream.setText("taf:LZZ1", "TAF LZZ1 261000Z 2610/2624 27009KT 9999 SCT045")
	_, errs := client.FetchBatch(context.Background(), upstream.reports(weather.FetchKindTaf))
	for _, err := range errs {
		require.NoError(t, err)
	}
	at(56 * time.Minute)
	written(2, "a newer cached answer")

	at(2 * time.Hour)
	upstream.set(http.StatusOK, http.StatusServiceUnavailable)
	written(3, "answers where the briefing had failed ones")
	at(150 * time.Minute)
	kept(3, "live answers which say the same next to failed ones")

	at(160 * time.Minute)
	upstream.setText("metar:LZZ1", "METAR LZZ1 261130Z 27008KT 9999 FEW045 04/M02 Q1022")
	written(4, "a newer live answer next to failed ones")

	at(3 * time.Hour)
	upstream.set(http.StatusOK, http.StatusInternalServerError)
	upstream.setText("metar:LZZ1", "METAR LZZ1 999999Z")
	written(5, "a report which cannot be read")

	at(4 * time.Hour)
	upstream.set(http.StatusInternalServerError, http.StatusInternalServerError)
	kept(5, "outage again")

	env.delay(t, worker, flightID)
	eventually(t, func(t testingT) bool {
		return env.count(t, `SELECT count(*) FROM app.briefing_snapshot WHERE flight_id = $1`, flightID) == 6
	}, "a changed flight is briefed also during an outage")
	env.requireRefreshFailure(t, flightID, "")

	other := env.flight(t, "LZZ1", nil)
	env.run(t, worker, other, briefing.TriggerCreate, briefing.JobStateSucceeded)
	assert.Equal(t, int64(1), env.snapshots(t, other), "a first briefing during an outage")
}

// the rule reads the shown briefing in the final transaction, not when the run starts.
func TestJobWorker_OutageRuleAppliesAtTheEndOfARun(t *testing.T) {
	cases := map[string]struct {
		before, during, state string
		snapshots             int64
	}{
		"the briefing is hidden during the run": {
			before: "NULL", during: "1", state: briefing.JobStateSucceeded, snapshots: 2,
		},
		"a briefing is shown during the run": {
			before: "1", during: "NULL", state: briefing.JobStateFailed, snapshots: 1,
		},
		"a briefing stays hidden": {before: "1", during: "1", state: briefing.JobStateSucceeded, snapshots: 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			env := newJobEnv(t)
			worker := env.start(t, idleConfig())
			flightID := env.flight(t, "LZZ1", nil)
			env.run(t, worker, flightID, briefing.TriggerCreate, briefing.JobStateSucceeded)
			floor := func(value string) {
				env.exec(t, `UPDATE app.flight SET version_floor = `+value+` WHERE id = $1`, flightID)
			}
			floor(c.before)
			env.fetcher.mu.Lock()
			env.fetcher.down = weather.ErrUpstreamUnreachable
			env.fetcher.mu.Unlock()
			held := env.fetcher.holdFirst()
			job, _, err := worker.EnqueueJob(context.Background(), env.userID, flightID, briefing.TriggerRefresh)
			require.NoError(t, err)
			await(t, held.entered)
			floor(c.during)
			close(held.open)

			env.awaitState(t, job.ID, c.state)
			assert.Equal(t, c.snapshots, env.snapshots(t, flightID))
		})
	}
}

func TestJobWorker_DeletesFlightsAndOldJobsWithTheAppRole(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	cfg := idleConfig()
	cfg.SweepInterval = 10 * time.Millisecond
	worker := env.start(t, cfg)
	registrationID, routeID := env.aircraft(t), uuid.Must(uuid.NewV7())
	deleted := env.flight(t, "LZZ1", &registrationID)
	env.run(t, worker, deleted, briefing.TriggerCreate, briefing.JobStateSucceeded)
	env.exec(t, `INSERT INTO app.route (id, user_id, name, source_format, source_file, source_sha256)
		VALUES ($1, $2, 'test', 'gpx', '', '')`, routeID, env.userID)
	env.exec(t, `INSERT INTO app.route_waypoint (id, route_id, seq, lat, lon, altitude_ft, altitude_ref, kind)
		VALUES (uuidv7(), $1, 0, 46.5, 10.5, NULL, NULL, 'user')`, routeID)
	env.exec(t, `UPDATE app.flight SET target_aerodrome = NULL, route_id = $1 WHERE id = $2`, routeID, deleted)
	kept := env.flight(t, "LZZ1", nil)
	env.run(t, worker, kept, briefing.TriggerCreate, briefing.JobStateSucceeded)

	require.NoError(t, env.service.DeleteFlight(ctx, env.userID, deleted))
	assert.Zero(t, env.count(t, `SELECT (SELECT count(*) FROM app.route) + (SELECT count(*) FROM app.route_waypoint)`))
	assert.Equal(t, int64(1), env.count(t, `SELECT count(DISTINCT snapshot_id) FROM app.snapshot_input`))
	env.exec(t, `UPDATE app.briefing_job SET retain_until = clock_timestamp()`)
	eventually(t, func(t testingT) bool {
		return env.count(t, `SELECT count(*) FROM app.briefing_job`) == 0
	})
	worker.stop()
	assert.NotContains(t, env.logs.String(), `"level":"ERROR"`)
}
