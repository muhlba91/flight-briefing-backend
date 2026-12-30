package weather

import (
	"slices"
	"time"
)

// TafEarlyIssue is how long before its listed time a TAF may be sent to count as that issue.
const TafEarlyIssue = 30 * time.Minute

// TafValidityStart is the start of validity of the routine TAF of an issue time, the next full hour after it.
// issue: The listed issue time.
func TafValidityStart(issue time.Time) time.Time {
	return issue.UTC().Truncate(time.Hour).Add(time.Hour)
}

// HasTafIssueTimes reports whether the issue times of the TAFs of a station are known for the season of a time.
// at: The time whose season counts.
func (s Station) HasTafIssueTimes(at time.Time) bool {
	return len(s.tafIssueTimes(at)) > 0
}

// NextTafIssue returns the first listed issue after a time and not after another which fits.
// after: Issues up to this time are past.
// until: The last issue time asked for.
// newest: The newest TAF of the station, whose issue does not count again, nil without one.
// fits: Whether the TAF of an issue time is one asked for.
func (s Station) NextTafIssue(
	after, until time.Time,
	newest *Taf,
	fits func(issue time.Time) bool,
) (time.Time, bool) {
	for day := after.UTC().Truncate(day); !day.After(until); day = day.AddDate(0, 0, 1) {
		for _, hhmm := range s.tafIssueTimes(day) {
			clock, err := time.Parse(TafIssueLayout, hhmm)
			if err != nil {
				continue
			}
			issue := day.Add(time.Duration(clock.Hour())*time.Hour + time.Duration(clock.Minute())*time.Minute)
			if issue.After(after) && !issue.After(until) && !isIssueOf(newest, issue) && fits(issue) {
				return issue, true
			}
		}
	}
	return time.Time{}, false
}

// tafIssueTimes are the issue times of the season of a time, the ones of the whole year without summer times.
func (s Station) tafIssueTimes(at time.Time) []string {
	hours := s.Hours.Taf
	if hours == nil {
		return nil
	}
	if len(hours.IssueSummerUTC) > 0 && isSummerTime(at) {
		return hours.IssueSummerUTC
	}
	return hours.IssueUTC
}

// isIssueOf reports whether a TAF is the one of a listed issue. An amendment only counts when it starts where the
// routine TAF would, else it changes the forecast before it.
func isIssueOf(taf *Taf, issue time.Time) bool {
	if taf == nil || taf.IssuedAtUTC.Before(issue.Add(-TafEarlyIssue)) || taf.IssuedAtUTC.After(issue) {
		return false
	}
	return !slices.Contains(taf.Modifiers, modAmd) || taf.ValidFromUTC.Equal(TafValidityStart(issue))
}
