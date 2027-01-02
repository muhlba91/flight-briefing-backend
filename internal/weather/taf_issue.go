package weather

import (
	"encoding/json"
	"slices"
	"time"

	"go.yaml.in/yaml/v4"
)

// TafIssue is one listed issue time of the routine TAFs of a station. Without further keys it is written as "HHMM".
type TafIssue struct {
	// At is the issue time as HHMM in UTC.
	At string `json:"at" yaml:"at"`
	// Days is TafDaysMonFri, empty for every day. It counts by the UTC date of the issue.
	Days string `json:"days,omitempty" yaml:"days"`
	// PublicHolidays is false when the TAF is not issued on public holidays of the country of the station, by the UTC
	// date of the issue, nil when it is.
	PublicHolidays *bool `json:"public_holidays,omitempty" yaml:"public_holidays"`
}

// SkipsPublicHolidays reports whether the TAF of the issue time is not issued on public holidays.
func (i TafIssue) SkipsPublicHolidays() bool {
	return i.PublicHolidays != nil && !*i.PublicHolidays
}

// MarshalJSON writes an issue time without further keys as a string.
func (i TafIssue) MarshalJSON() ([]byte, error) {
	if !i.SkipsPublicHolidays() {
		i.PublicHolidays = nil
	}
	if i == (TafIssue{At: i.At}) {
		return json.Marshal(i.At)
	}
	type object TafIssue
	return json.Marshal(object(i))
}

// UnmarshalJSON reads a string or an object.
// data: The JSON value.
func (i *TafIssue) UnmarshalJSON(data []byte) error {
	var at string
	if err := json.Unmarshal(data, &at); err == nil {
		*i = TafIssue{At: at}
		return nil
	}
	type object TafIssue
	return json.Unmarshal(data, (*object)(i))
}

// UnmarshalYAML reads a string or an object without unknown keys.
// node: The YAML value.
func (i *TafIssue) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*i = TafIssue{At: node.Value}
		return nil
	}
	type object TafIssue
	var decoded object
	if err := node.Load(&decoded, yaml.WithUniqueKeys(), yaml.WithKnownFields()); err != nil {
		return err
	}
	*i = TafIssue(decoded)
	return nil
}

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

// NextTafIssueAfterOffDays returns the next issue of a station when a time listed before it does not apply on its
// day. It is false when the next listed time applies, and without listed issue times.
// newest: The newest TAF of the station.
// at: The time at which it counts.
// delay: How long after its issue time a forecast is due.
func (s Station) NextTafIssueAfterOffDays(newest *Taf, at time.Time, delay time.Duration) (time.Time, bool) {
	after := at.Add(-delay)
	until := after.Add(tafIssueHorizon)
	anyIssue := func(time.Time) bool { return true }
	next, ok := s.NextTafIssue(after, until, newest, delay, anyIssue)
	listed, isListed := s.onEveryDay().NextTafIssue(after, until, newest, delay, anyIssue)
	return next, ok && isListed && listed.Before(next)
}

// onEveryDay is the station with issue times which all apply on every day.
func (s Station) onEveryDay() Station {
	if s.Hours.Taf == nil {
		return s
	}
	every := func(issues []TafIssue) []TafIssue {
		var out []TafIssue
		for _, issue := range issues {
			out = append(out, TafIssue{At: issue.At})
		}
		return out
	}
	s.Hours.Taf = &TafHours{IssueUTC: every(s.Hours.Taf.IssueUTC), IssueSummerUTC: every(s.Hours.Taf.IssueSummerUTC)}
	return s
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
		if at >= 0 && s.isIssueDay(season[at], issue) {
			out = append(out, issue)
		}
	}
	return out
}

// isIssueDay reports whether a listed issue time applies on the day of an issue.
func (s Station) isIssueDay(entry TafIssue, issue time.Time) bool {
	weekday := issue.UTC().Weekday()
	if entry.Days == TafDaysMonFri && (weekday == time.Saturday || weekday == time.Sunday) {
		return false
	}
	return !entry.SkipsPublicHolidays() || !isPublicHoliday(s.Country, issue)
}

// tafIssueTimes are the issue times of the season of a time, the ones of the whole year without summer times.
func (s Station) tafIssueTimes(at time.Time) []TafIssue {
	hours := s.Hours.Taf
	if hours == nil {
		return nil
	}
	issues := hours.IssueUTC
	if len(hours.IssueSummerUTC) > 0 && isSummerTime(at) {
		issues = hours.IssueSummerUTC
	}
	// an entry without a time stays when the hours of a station cannot be read in full
	return slices.DeleteFunc(slices.Clone(issues), func(issue TafIssue) bool {
		_, err := time.Parse(TafIssueLayout, issue.At)
		return err != nil
	})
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
