package briefing

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// headline is the sentence which names cause, station and time of a cap, in place of the values of a check. The app
// shows the reason of the deciding check as its headline.
func (wctx *aerodromeWeatherContext) headline(check, capReason string) (string, bool) {
	switch capReason {
	case capReasonHazard:
		clauses := wctx.hazardClauses
		if wctx.otherRunwayShear && !ownMetarComplete(wctx, check) &&
			!ownMetarComplete(wctx, rules.CheckSurfaceWind) {
			clauses = slices.Concat(clauses, wctx.shearClauses)
		}
		if len(clauses) > 0 {
			return strings.Join(clauses, "; ") + ", not rated", true
		}
	case capReasonUnknownGroup:
		if groups := wctx.cappingGroups(check, capReason); len(groups) > 0 {
			return "Unrecognized group at " + strings.Join(groups, "; "), true
		}
	case capReasonNoCoveringTaf:
		return wctx.awaitedTaf()
	}
	return "", false
}

// cappingGroups are the unrecognized groups of the reports which cap a check.
func (wctx *aerodromeWeatherContext) cappingGroups(check, capReason string) []string {
	if wctx.weatherGapCapReason == capReason && len(wctx.unknownGroups) > 0 {
		return wctx.unknownGroups
	}
	// a cap of another station names the groups of that station
	var groups []string
	if !ownMetarComplete(wctx, check) && wctx.otherMetarCapReason == capReason {
		groups = wctx.otherMetarUnknownGroups
	}
	spreadFromOwn := check == rules.CheckDewpointSpread && ownMetarComplete(wctx, check)
	if !ownTafComplete(wctx, check) && !spreadFromOwn && wctx.otherTafCapReason == capReason {
		groups = slices.Concat(groups, wctx.otherTafUnknownGroups)
	}
	return groups
}

// awaitedTaf says when the TAF which serves the window is expected, if a time is known.
func (wctx *aerodromeWeatherContext) awaitedTaf() (string, bool) {
	var expected *time.Time
	for _, item := range wctx.missingItems {
		if item.Source == sourceTaf && item.Status == InputStatusNotYetAvailable {
			expected = minTimePtr(expected, item.ExpectedAt)
		}
	}
	if expected == nil {
		return "", false
	}
	return fmt.Sprintf("No TAF covers your window yet. Expected %s: refresh then.",
		formatExpected(*expected, wctx.now)), true
}

// formatExpected names the time a report is expected at, as seen at now.
func formatExpected(expected, now time.Time) string {
	expected, now = expected.UTC(), now.UTC()
	word := "around"
	if expected.Before(now) {
		word = "since"
	}
	return word + " " + expected.Format("1504Z") + dateSuffix(expected, now)
}

// dateSuffix names the UTC date of a time when it is another one than that of now, such as " on 02 Jan".
func dateSuffix(at, now time.Time) string {
	at = at.UTC()
	if at.Format(time.DateOnly) == now.UTC().Format(time.DateOnly) {
		return ""
	}
	return " on " + at.Format("02 Jan")
}

// hazardGroups are the groups with a hazard of one forecast period, empty for the base forecast and a METAR.
type hazardGroups struct {
	period string
	groups []string
}

// recordHazardClause keeps what a headline says about the unrated hazards of a report.
func recordHazardClause(wctx *aerodromeWeatherContext, stICAO, source string, hazard hazardGroups) {
	var named []string
	for _, group := range hazard.groups {
		text := fmt.Sprintf("%s (%s)", strings.Join(weather.HazardNames(group), ", "), group)
		if !slices.Contains(named, text) {
			named = append(named, text)
		}
	}
	if len(named) == 0 {
		return
	}
	what := []rune(strings.Join(named, ", "))
	what[0] = unicode.ToUpper(what[0])

	clause := fmt.Sprintf("%s reported at %s", string(what), stICAO)
	if source == sourceTaf {
		label := formatSourceLabel(stICAO, source)
		if hazard.period != "" {
			label += ", " + hazard.period
		}
		clause = fmt.Sprintf("%s forecast at %s (%s)", string(what), stICAO, label)
	}
	// wind shear on a runway of another aerodrome caps less than other hazards, as in recordUnratedHazards
	clauses := &wctx.hazardClauses
	if source == sourceMetar && stICAO != wctx.aerodrome.Aerodrome.ICAO &&
		!slices.ContainsFunc(hazard.groups, func(group string) bool { return !isRunwayShear(group) }) {
		clauses = &wctx.shearClauses
	}
	if !slices.Contains(*clauses, clause) {
		*clauses = append(*clauses, clause)
	}
}

// recordUnknownGroups keeps what a headline says about the groups of a report which could not be read.
func recordUnknownGroups(wctx *aerodromeWeatherContext, stICAO, source, detail string) {
	text := fmt.Sprintf("%s (%s): %s", stICAO, formatSourceLabel(stICAO, source), detail)
	if !slices.Contains(wctx.unknownGroups, text) {
		wctx.unknownGroups = append(wctx.unknownGroups, text)
	}
}

// periodSuffix is the forecast period which follows the source of a rating, for a rating which a group can cause.
func periodSuffix(rating, period string) string {
	if period == "" || rating == RatingGreen || rating == RatingUnknown {
		return ""
	}
	return ", " + period
}
