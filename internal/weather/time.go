package weather

import (
	"fmt"
	"time"
)

// ResolveDayHour resolves a METAR/TAF day-of-month, hour, and minute against anchorUTC.
// day: Day of month (1..31).
// hour: Hour of day (0..24; 24 normalizes to 00:00 of the following day).
// minute: Minute of hour (0..59).
// anchorUTC: Reference UTC timestamp used to disambiguate month and year rollovers.
func ResolveDayHour(day, hour, minute int, anchorUTC time.Time) (time.Time, error) {
	if anchorUTC.IsZero() {
		return time.Time{}, fmt.Errorf("%w: anchor time is zero", ErrInvalidTimestamp)
	}
	if day < minDay || day > maxDay || hour < minHour || hour > maxHour || minute < 0 || minute > maxMinute {
		return time.Time{}, fmt.Errorf("%w: invalid day/hour/minute %02d%02d%02d",
			ErrInvalidTimestamp, day, hour, minute)
	}
	if hour == maxHour && minute != 0 {
		return time.Time{}, fmt.Errorf("%w: hour 24 requires minute 00", ErrInvalidTimestamp)
	}

	addDay := 0
	normHour := hour
	if normHour == maxHour {
		normHour = 0
		addDay = 1
	}

	anchor := anchorUTC.UTC()
	var (
		best    time.Time
		bestAbs time.Duration
		found   bool
	)

	for _, offset := range [3]int{-1, 0, 1} {
		cand, ok := candidateDate(anchor.Year(), anchor.Month(), offset, day, normHour, minute, addDay)
		if !ok {
			continue
		}
		diff := cand.Sub(anchor)
		if diff < 0 {
			diff = -diff
		}
		if !found || diff < bestAbs {
			best = cand
			bestAbs = diff
			found = true
		}
	}

	if !found {
		return time.Time{}, fmt.Errorf("%w: day %d does not exist near %s",
			ErrInvalidTimestamp, day, anchor.Format(time.DateOnly))
	}
	return best, nil
}

// ResolveValidityPeriod resolves a TAF DDHH/DDHH validity span and validates its ordering and 48-hour bound.
// fromDay: Validity start day of month (1..31).
// fromHour: Validity start hour (0..24).
// toDay: Validity end day of month (1..31).
// toHour: Validity end hour (0..24).
// anchorUTC: Reference UTC timestamp for month and year rollover resolution.
func ResolveValidityPeriod(
	fromDay, fromHour, toDay, toHour int,
	anchorUTC time.Time,
) (time.Time, time.Time, error) {
	validFrom, err := ResolveDayHour(fromDay, fromHour, 0, anchorUTC)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: invalid validity start: %w", ErrInvalidValidity, err)
	}
	validTo, err := ResolveDayHour(toDay, toHour, 0, validFrom)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: invalid validity end: %w", ErrInvalidValidity, err)
	}
	if !validFrom.Before(validTo) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: validity start %s is not before end %s",
			ErrInvalidValidity, validFrom.Format(time.RFC3339), validTo.Format(time.RFC3339))
	}
	if validTo.Sub(validFrom) > maxTafValidityHours*time.Hour {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: validity span %s exceeds %dh",
			ErrInvalidValidity, validTo.Sub(validFrom), maxTafValidityHours)
	}
	return validFrom, validTo, nil
}

func candidateDate(
	anchorYear int,
	anchorMonth time.Month,
	monthOffset int,
	day int,
	hour int,
	minute int,
	addDay int,
) (time.Time, bool) {
	monthStart := time.Date(anchorYear, anchorMonth+time.Month(monthOffset), 1, 0, 0, 0, 0, time.UTC)
	targetYear := monthStart.Year()
	targetMonth := monthStart.Month()

	cand := time.Date(targetYear, targetMonth, day, hour, minute, 0, 0, time.UTC)
	if cand.Year() != targetYear || cand.Month() != targetMonth || cand.Day() != day {
		return time.Time{}, false
	}
	if addDay > 0 {
		cand = cand.AddDate(0, 0, addDay)
	}
	return cand, true
}
