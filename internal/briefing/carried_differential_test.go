package briefing_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	ownICAO, otherICAO = "LZA1", "LZA2"
	// bothICAO stands for both stations as the failing one.
	bothICAO           = "both"
	metarKind, tafKind = "metar", "taf"
)

// metarAnswers are the METAR answers of a station by what they hold.
func metarAnswers(icao string) map[string]string {
	line := func(at, rest string) string { return fmt.Sprintf("METAR %s %s %s", icao, at, rest) }
	const calm = "31006KT 9999 FEW045 04/M02 Q1022"
	clearLine := line("260900Z", calm)
	red := line("260900Z", "31030G45KT 0500 +TSRA FG OVC002 04/04 Q1022")
	future := line("261100Z", "31030G45KT 0500 +TSRA FG OVC002 04/04 Q1022")
	garbled := "METAR " + icao + " 26X900Z TSRA"
	return map[string]string{
		"clear":         clearLine,
		"red":           red,
		"hazard":        line("260900Z", "31006KT 9999 GR FEW045 04/M02 Q1022"),
		"unknown group": clearLine + " FOOBAR",
		"slashes":       line("260900Z", "31006KT //// FEW045 04/M02 Q1022"),
		"garbled line":  clearLine + "\n" + garbled,
		"garbled only":  garbled,
		"future line":   clearLine + "\n" + future,
		"future only":   future,
		"same time":     clearLine + "\n" + red,
		"NIL":           line("260900Z", "NIL"),
		"NIL with tail": line("260900Z", "NIL TSRA"),
		"empty":         "",
	}
}

// tafAnswers are the TAF answers of a station by what they hold.
func tafAnswers(icao string) map[string]string {
	report := func(at, rest string) string { return fmt.Sprintf("TAF %s %s %s", icao, at, rest) }
	const calm, bad = "31006KT 9999 FEW045", "31030G45KT 0500 +TSRA FG OVC002"
	clearTaf := report("260800Z", "2609/2618 "+calm)
	red := report("260800Z", "2609/2618 "+bad)
	future := report("261100Z", "2609/2618 "+bad)
	garbled := "TAF " + icao + " 26X800Z 2609/2618 TSRA"
	short := report("260800Z", "2609/2610 "+calm)
	return map[string]string{
		"clear":             clearTaf,
		"red":               red,
		"hazard":            report("260800Z", "2609/2618 31006KT 9999 GR FEW045"),
		"unknown group":     clearTaf + " FOOBAR",
		"slashes":           report("260800Z", "2609/2618 31006KT //// FEW045"),
		"garbled line":      clearTaf + "=\n" + garbled,
		"garbled only":      garbled,
		"future line":       clearTaf + "=\n" + future,
		"future only":       future,
		"undated line":      clearTaf + "=\nTAF " + icao + " 2609/2618 " + bad,
		"same time":         clearTaf + "=\n" + red,
		"short":             short,
		"short and garbled": short + "=\n" + garbled,
		"NIL":               report("260800Z", "NIL"),
		"CNL":               report("260800Z", "2609/2618 CNL"),
		"empty":             "",
	}
}

// answers are what one station answers in a run. With a replaced answer the TAF is the one of 11:00.
type answers struct {
	metar, taf, replaced string
}

type failure struct {
	metar, taf, replaced bool
}

// differentialRun builds the answers of both stations, of which the one of failing fails as failed says.
func differentialRun(
	t *testing.T,
	now, etd time.Time,
	stations map[string]answers,
	failing string,
	failed failure,
) briefing.EvalInput {
	t.Helper()

	var reports []briefing.StationReportInput
	for _, icao := range slices.Sorted(maps.Keys(stations)) {
		category, distance := weather.StationCategoryOwn, 0.0
		if icao == otherICAO {
			category, distance = weather.StationCategoryReference, 10
		}
		rep := briefing.StationReportInput{Selected: weather.SelectedStation{
			Station: validityStation(icao), Category: category, DistanceNM: distance, BearingDeg: 90,
		}}
		result := func(kind, raw string) weather.FetchResult {
			status := weather.FetchStatusOK
			if raw == "" {
				status = weather.FetchStatusEmpty
			}
			return weather.FetchResult{StationICAO: icao, Kind: kind, Status: status, RawText: raw, FetchedAt: now}
		}
		var fails failure
		if icao == failing || failing == bothICAO {
			fails = failed
		}
		errOf := func(fails bool) error {
			if fails {
				return weather.ErrUpstreamUnreachable
			}
			return nil
		}
		a := stations[icao]
		briefing.ReportsForTest(&rep, result(metarKind, a.metar), errOf(fails.metar),
			result(tafKind, a.taf), errOf(fails.taf), now)
		// the replaced TAF is asked for only while the newest one is not valid yet
		if a.replaced != "" && !fails.taf {
			briefing.ReplacedTafForTest(&rep, result(tafKind, a.replaced), errOf(fails.replaced), now)
		}
		reports = append(reports, rep)
	}
	return quickCheckAt(t, now, etd, reports...)
}

// tier names the place of a rating in the seven-tier order of docs/rules.md, with unknown below red as across checks.
func tier(rating, subType string, exceedsRed bool) (int, string) {
	switch {
	case rating == briefing.RatingGreen:
		return 0, "green"
	case rating == briefing.RatingPurple && subType != briefing.SubTypeJudgement:
		return 1, "incomplete"
	case rating == briefing.RatingPurple && !exceedsRed:
		return 2, "judgement"
	case rating == briefing.RatingAmber && !exceedsRed:
		return 3, "amber"
	case rating == briefing.RatingPurple:
		return 4, "judgement_red"
	case rating == briefing.RatingAmber:
		return 5, "amber_red"
	case rating == briefing.RatingRed:
		return 7, "red"
	default:
		return 6, "unknown"
	}
}

func subTypeOf(subType *string) string {
	if subType == nil {
		return ""
	}
	return *subType
}

type rated struct {
	rank    int
	name    string
	staleAt *time.Time
}

// ratedParts are the checks and their runway ends, by "check" and "check end designator".
func ratedParts(t *testing.T, s briefing.SnapshotDetail) map[string]rated {
	t.Helper()

	overallRank, overallName := tier(s.Overall.Rating, subTypeOf(s.Overall.SubType), false)
	out := map[string]rated{"overall": {rank: overallRank, name: overallName}}
	for _, f := range s.Findings {
		if f.Kind != briefing.KindCheck || *f.CheckCode == rules.CheckDaylight {
			continue
		}
		rank, name := tier(*f.Rating, subTypeOf(f.SubType), f.ExceedsRed)
		out[*f.CheckCode] = rated{rank: rank, name: name, staleAt: f.StaleAt}
		raw, ok := f.Values["runway_ends"]
		if !ok {
			continue
		}
		ends, ok := raw.([]any)
		require.True(t, ok)
		for _, item := range ends {
			end, isMap := item.(map[string]any)
			require.True(t, isMap)
			endRating, _ := end["rating"].(string)
			endSubType, _ := end["sub_type"].(string)
			endRed, _ := end["exceeds_red"].(bool)
			endRank, endName := tier(endRating, endSubType, endRed)
			out[fmt.Sprintf("%s end %v", *f.CheckCode, end["designator"])] = rated{rank: endRank, name: endName}
		}
	}
	return out
}

// better lists what after rates better than before, or keeps for longer.
func better(t *testing.T, before, after briefing.SnapshotDetail) []string {
	t.Helper()

	was, is := ratedParts(t, before), ratedParts(t, after)
	var out []string
	for _, part := range slices.Sorted(maps.Keys(was)) {
		old := was[part]
		current, ok := is[part]
		switch {
		case !ok:
			// an unknown check has no runway ends, which rates none of them better
			if check, _, isEnd := strings.Cut(part, " "); !isEnd || is[check].name != "unknown" {
				out = append(out, part+" missing")
			}
		case current.rank < old.rank:
			out = append(out, fmt.Sprintf("%s %s->%s", part, old.name, current.name))
		}
		// an unknown check has no end, and says nothing which could run out
		if ok && current.name != "unknown" && old.staleAt != nil &&
			(current.staleAt == nil || current.staleAt.After(*old.staleAt)) {
			out = append(out, part+" stale_at later")
		}
	}
	return out
}

// differentialCase is a first run which is answered and later ones in which requests for one station fail.
type differentialCase struct {
	name     string
	stations map[string]answers
	failing  string
	failed   []failure
	// later are the answers of the later runs where they differ from the first one, as after a new TAF
	later map[string]answers
}

// differentialCases puts each content on each report of the own and of the other station, next to another station
// which is clear, dangerous or silent.
func differentialCases() []differentialCase {
	both := func(icao, name string) answers {
		return answers{metar: metarAnswers(icao)[name], taf: tafAnswers(icao)[name]}
	}
	var out []differentialCase
	for _, subject := range []string{ownICAO, otherICAO} {
		companion := otherICAO
		if subject == otherICAO {
			companion = ownICAO
		}
		for _, backdrop := range []string{"clear", "red", "empty"} {
			add := func(name string, a answers, failed ...failure) {
				out = append(out, differentialCase{
					name:     fmt.Sprintf("%s %s, %s %s", subject, name, companion, backdrop),
					stations: map[string]answers{subject: a, companion: both(companion, backdrop)},
					failing:  subject,
					failed:   failed,
				})
			}
			clearAnswers := both(subject, "clear")
			newest := "TAF " + subject + " 260900Z 2611/2620 31006KT 9999 FEW045"
			for name, text := range metarAnswers(subject) {
				a := clearAnswers
				a.metar = text
				add("METAR "+name, a, failure{metar: true}, failure{metar: true, taf: true})
			}
			for name, text := range tafAnswers(subject) {
				a := clearAnswers
				a.taf = text
				add("TAF "+name, a, failure{taf: true}, failure{metar: true, taf: true})
				// a new TAF is out by the later runs, and the request for the one valid now fails
				add("handover from TAF "+name, a, failure{replaced: true}, failure{taf: true})
				handedOver := a
				handedOver.taf, handedOver.replaced = newest, text
				out[len(out)-1].later = map[string]answers{subject: handedOver, companion: both(companion, backdrop)}
				a.taf = newest
				a.replaced = text
				add(
					"replaced TAF "+name,
					a,
					failure{replaced: true},
					failure{taf: true},
					failure{metar: true, taf: true},
				)
			}
		}
	}
	return out
}

// improvedBy runs a case with one failure in each of two later runs and returns what either rates better than the
// answered run.
func improvedBy(t *testing.T, c differentialCase, etd time.Time, failing string, steps [2]failure) []string {
	t.Helper()

	run := func(shown briefing.SnapshotDetail, in briefing.EvalInput) briefing.SnapshotDetail {
		out, err := briefing.CarriedRunForTest(shown, in)
		require.NoError(t, err)
		return out
	}
	before := run(briefing.SnapshotDetail{}, differentialRun(t, atClock(9, 15), etd, c.stations, "", failure{}))
	shown, later := before, c.stations
	// after a new TAF, what the run would give with every request answered is what counts
	if c.later != nil {
		later = c.later
		before = run(briefing.SnapshotDetail{}, differentialRun(t, atClock(9, 35), etd, later, "", failure{}))
	}
	var out []string
	// the second run carries from a briefing which carried itself
	for i, now := range []time.Time{atClock(9, 35), atClock(9, 55)} {
		shown = run(shown, differentialRun(t, now, etd, later, failing, steps[i]))
		out = append(out, better(t, before, shown)...)
	}
	return out
}

// A request failure never improves a result while the earlier one has not expired.
func TestCarriedReportsNeverImproveARating(t *testing.T) {
	t.Parallel()

	// one example of each change
	found := map[string]string{}
	for _, c := range differentialCases() {
		// every order of the ways of failing in the two later runs
		var steps [][2]failure
		for _, first := range c.failed {
			for _, second := range c.failed {
				steps = append(steps, [2]failure{first, second})
			}
		}
		// within the refresh window, and before it, where the METAR is only context
		for _, etd := range []time.Time{atClock(10, 30), atClock(14, 0)} {
			for _, failing := range []string{c.failing, bothICAO} {
				for _, step := range steps {
					for _, diff := range improvedBy(t, c, etd, failing, step) {
						key := c.name + ": " + diff
						found[key] = fmt.Sprintf("%s, %s failing %+v, ETD %s", key, failing, step, etd.Format("15:04"))
					}
				}
			}
		}
	}
	examples := slices.Sorted(maps.Values(found))
	assert.Empty(t, examples, "%d cases:\n%s", len(examples), strings.Join(examples, "\n"))
}
