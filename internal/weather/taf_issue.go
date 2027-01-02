package weather

import (
	"slices"
	"time"
)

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

// NextTafDue returns when the first listed forecast after the newest TAF of a station is due, which is delay after
// its issue time. It counts from fetchedAt, so that an answer which is read again never ends later. It is false
// without listed issue times.
// newest: The newest TAF of the station.
// fetchedAt: When that TAF was fetched.
// delay: How long after its issue time a forecast is due.
func (s Station) NextTafDue(newest *Taf, fetchedAt time.Time, delay time.Duration) (time.Time, bool) {
	after := fetchedAt.Add(-delay)
	listed := func(time.Time) bool { return true }
	issue, ok := s.NextTafIssue(after, after.Add(tafIssueHorizon), newest, delay, listed)
	return issue.Add(delay), ok
}

// OverdueTafIssue returns the last listed issue which is due at a time, when its forecast has not arrived. It is false
// without listed issue times.
// newest: The newest TAF of the station.
// at: The time at which it counts.
// delay: How long after its issue time a forecast is due.
func (s Station) OverdueTafIssue(newest *Taf, at time.Time, delay time.Duration) (time.Time, bool) {
	var last time.Time
	for date := at.Add(-tafIssueHorizon).UTC().Truncate(day); !date.After(at); date = date.AddDate(0, 0, 1) {
		for _, issue := range s.tafIssuesOn(date) {
			if !issue.Add(delay).After(at) {
				last = issue
			}
		}
	}
	return last, !last.IsZero() && newest != nil && !s.hasArrived(newest, last)
}

// hasArrived reports whether the TAF is the forecast of a listed issue or a later one, however late it was sent. An
// amendment, a correction and a TAF sent before the listed time must also cover what the routine one would, without a
// listed validity length from exactly its start.
func (s Station) hasArrived(taf *Taf, issue time.Time) bool {
	if taf.IssuedAtUTC.Before(issue.Add(-tafEarlyIssue)) {
		return false
	}
	if !isOfForecastBefore(taf, issue) {
		return true
	}
	start := TafValidityStart(issue)
	if s.TafValidityH == nil {
		return taf.ValidFromUTC.Equal(start)
	}
	end := start.Add(time.Duration(*s.TafValidityH) * time.Hour)
	return !taf.ValidFromUTC.Before(start) && !taf.ValidToUTC.Before(end)
}

// isOfForecastBefore reports whether a TAF can belong to the forecast before an issue: an amendment, a correction or
// one sent before the listed time.
func isOfForecastBefore(taf *Taf, issue time.Time) bool {
	return slices.Contains(taf.Modifiers, modAmd) || slices.Contains(taf.Modifiers, modCor) ||
		taf.IssuedAtUTC.Before(issue)
}

// NextTafIssue returns the first listed issue after a time and not after another which fits.
// after: Issues up to this time are past.
// until: The last issue time asked for.
// newest: The newest TAF of the station, whose issue does not count again, nil without one.
// late: How long after its issue time a TAF is still the one of that issue.
// fits: Whether the TAF of an issue time is one asked for.
func (s Station) NextTafIssue(
	after, until time.Time,
	newest *Taf,
	late time.Duration,
	fits func(issue time.Time) bool,
) (time.Time, bool) {
	for date := after.UTC().Truncate(day); !date.After(until); date = date.AddDate(0, 0, 1) {
		for _, issue := range s.tafIssuesOn(date) {
			if issue.After(after) && !issue.After(until) && !s.isIssueOf(newest, issue, late) && fits(issue) {
				return issue, true
			}
		}
	}
	return time.Time{}, false
}

// tafIssuesOn are the issues of a UTC date in order, each by the season at its own time, without those which do not
// apply on that day.
func (s Station) tafIssuesOn(date time.Time) []time.Time {
	hours := s.Hours.Taf
	if hours == nil {
		return nil
	}
	var listed []string
	for _, entry := range slices.Concat(hours.IssueUTC, hours.IssueSummerUTC) {
		listed = append(listed, entry.At)
	}
	slices.Sort(listed)
	var out []time.Time
	for _, hhmm := range slices.Compact(listed) {
		clock, err := time.Parse(TafIssueLayout, hhmm)
		if err != nil {
			continue
		}
		issue := date.Add(time.Duration(clock.Hour())*time.Hour + time.Duration(clock.Minute())*time.Minute)
		season := s.tafIssueTimes(issue)
		at := slices.IndexFunc(season, func(entry TafIssue) bool { return entry.At == hhmm })
		if at >= 0 && isIssueDay(season[at], issue) {
			out = append(out, issue)
		}
	}
	return out
}

// isIssueDay reports whether a listed issue time applies on the day of an issue.
func isIssueDay(entry TafIssue, issue time.Time) bool {
	weekday := issue.UTC().Weekday()
	return entry.Days != TafDaysMonFri || weekday != time.Saturday && weekday != time.Sunday
}

// tafIssueTimes are the issue times of the season of a time, the ones of the whole year without summer times.
func (s Station) tafIssueTimes(at time.Time) []TafIssue {
	hours := s.Hours.Taf
	if hours == nil {
		return nil
	}
	if len(hours.IssueSummerUTC) > 0 && isSummerTime(at) {
		return hours.IssueSummerUTC
	}
	return hours.IssueUTC
}

// isIssueOf reports whether a TAF is the one of a listed issue. An amendment, a correction and a TAF sent before the
// listed time only count when they start where the routine TAF would and, with a listed validity length, end no earlier,
// else they belong to the forecast before it.
func (s Station) isIssueOf(taf *Taf, issue time.Time, late time.Duration) bool {
	if taf == nil || taf.IssuedAtUTC.Before(issue.Add(-tafEarlyIssue)) || taf.IssuedAtUTC.After(issue.Add(late)) {
		return false
	}
	return !isOfForecastBefore(taf, issue) ||
		taf.ValidFromUTC.Equal(TafValidityStart(issue)) && s.hasArrived(taf, issue)
}
