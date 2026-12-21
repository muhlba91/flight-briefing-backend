package daylight

import (
	"fmt"
	"math"
	"time"
)

// Aerodrome identifies an aerodrome and its WGS-84 ARP coordinates.
type Aerodrome struct {
	// ICAO is the four-letter ICAO code of the aerodrome.
	ICAO string
	// Lat is the WGS-84 latitude in decimal degrees, positive North.
	Lat float64
	// Lon is the WGS-84 longitude in decimal degrees, positive East.
	Lon float64
}

// EvalInput supplies all deterministic inputs for evaluating daylight margins.
type EvalInput struct {
	// FlightKind is either FlightKindRoute or FlightKindQuickCheck.
	FlightKind string
	// Dep is the departure aerodrome (or target aerodrome for quick checks).
	Dep Aerodrome
	// Arr is the destination aerodrome for route flights; ignored for quick checks.
	Arr *Aerodrome
	// Alt is an optional in-seed alternate aerodrome for route flights.
	Alt *Aerodrome
	// ETD is the planned departure timestamp in UTC.
	ETD time.Time
	// ETA is the planned destination arrival timestamp in UTC for route flights.
	ETA *time.Time
	// ETAAlt is the planned alternate arrival timestamp in UTC when Alt is set.
	ETAAlt *time.Time
	// ETDBeforeMin is the minutes before ETD checked in quick-check mode.
	ETDBeforeMin int
	// ETDAfterMin is the minutes after ETD checked in quick-check mode.
	ETDAfterMin int
	// SunsetGreenMarginMin is the green sunset margin in minutes sourced from rules (must be > 0).
	SunsetGreenMarginMin int
	// SeedValidTo is the inclusive reference seed validity end date; when set, sets StaleAt to 23:59:59Z.
	SeedValidTo *time.Time
	// TimeDisplay selects TimeDisplayUTC or TimeDisplayLocal formatting.
	TimeDisplay string
	// LocalLocation overrides the timezone used when TimeDisplay is TimeDisplayLocal.
	LocalLocation *time.Location
}

// EvalResult holds the deterministic daylight evaluation for the primary leg and optional alternate.
type EvalResult struct {
	// Rating is green, amber, red, or unknown.
	Rating string
	// Basis is legal for red ratings, personal for green/amber ratings, or empty when unknown.
	Basis string
	// Reason is a concise single-line summary of the governing daylight condition.
	Reason string
	// DepTime is the evaluated departure or window-start timestamp in UTC.
	DepTime time.Time
	// ArrTime is the evaluated arrival or window-end timestamp in UTC.
	ArrTime time.Time
	// DepSun holds the computed solar events at the departure aerodrome.
	DepSun SunTimes
	// ArrSun holds the computed solar events at the arrival aerodrome.
	ArrSun SunTimes
	// MarginBeforeSunsetMinRaw is the raw unrounded sunset margin in minutes.
	MarginBeforeSunsetMinRaw float64
	// MarginBeforeSunsetMin is the conservatively floored integer sunset margin in minutes.
	MarginBeforeSunsetMin int
	// MarginBeforeECETMinRaw is the raw unrounded ECET margin in minutes.
	MarginBeforeECETMinRaw float64
	// MarginBeforeECETMin is the conservatively floored integer ECET margin in minutes.
	MarginBeforeECETMin int
	// MarginDisplay is a human-readable summary of the sunset margin.
	MarginDisplay string
	// InCivilTwilight is true when arrival falls after sunset and on or before ECET.
	InCivilTwilight bool
	// StaleAt is seed ValidTo at 23:59:59Z when SeedValidTo is provided.
	StaleAt *time.Time
	// Alternate holds the independent daylight evaluation for the alternate aerodrome when provided.
	Alternate *EvalResult
	// MissingReason is non-empty when Rating is unknown due to missing or invalid inputs.
	MissingReason string
}

// Evaluate computes solar events and evaluates daylight ratings for a route flight or quick check.
// in: The deterministic flight times, aerodrome coordinates, and margin configuration.
func Evaluate(in EvalInput) EvalResult {
	staleAt := seedStaleAt(in.SeedValidTo)
	if in.SunsetGreenMarginMin <= 0 {
		return unknownResult("missing or non-positive sunset green margin", staleAt)
	}
	marginMin := in.SunsetGreenMarginMin

	if in.ETD.IsZero() {
		return unknownResult("missing ETD", staleAt)
	}

	depTime, arrTime, arrAD, errReason := resolveCheckedTimes(in)
	if errReason != "" {
		return unknownResult(errReason, staleAt)
	}

	primary := evaluatePair(in.Dep, arrAD, depTime, arrTime, marginMin, staleAt, in.TimeDisplay, in.LocalLocation)
	if in.FlightKind == FlightKindRoute && in.Alt != nil && in.ETAAlt != nil {
		alt := evaluatePair(
			in.Dep,
			*in.Alt,
			depTime,
			in.ETAAlt.UTC(),
			marginMin,
			staleAt,
			in.TimeDisplay,
			in.LocalLocation,
		)
		primary.Alternate = &alt
	}
	return primary
}

func resolveCheckedTimes(in EvalInput) (time.Time, time.Time, Aerodrome, string) {
	etd := in.ETD.UTC()
	switch in.FlightKind {
	case FlightKindQuickCheck:
		if in.ETDBeforeMin < 0 || in.ETDAfterMin < 0 {
			return time.Time{}, time.Time{}, Aerodrome{}, "negative quick-check window offset"
		}
		depTime := etd.Add(-time.Duration(in.ETDBeforeMin) * time.Minute)
		arrTime := etd.Add(time.Duration(in.ETDAfterMin) * time.Minute)
		return depTime, arrTime, in.Dep, ""
	case FlightKindRoute:
		if in.Arr == nil || in.ETA == nil || in.ETA.IsZero() {
			return time.Time{}, time.Time{}, Aerodrome{}, "missing destination aerodrome or ETA"
		}
		return etd, in.ETA.UTC(), *in.Arr, ""
	default:
		return time.Time{}, time.Time{}, Aerodrome{}, "unsupported flight kind"
	}
}

func evaluatePair(
	depAD Aerodrome,
	arrAD Aerodrome,
	depTime time.Time,
	arrTime time.Time,
	sunsetMarginMin int,
	staleAt *time.Time,
	timeDisplay string,
	loc *time.Location,
) EvalResult {
	if arrTime.Before(depTime) {
		return unknownResult("arrival time precedes departure time", staleAt)
	}
	depSun, err := ComputeSunTimes(depAD.Lat, depAD.Lon, depTime)
	if err != nil {
		return unknownResult(err.Error(), staleAt)
	}
	arrSun, err := ComputeSunTimes(arrAD.Lat, arrAD.Lon, arrTime)
	if err != nil {
		return unknownResult(err.Error(), staleAt)
	}

	sunsetMarginRaw := arrSun.Sunset.Sub(arrTime).Minutes()
	ecetMarginRaw := arrSun.ECET.Sub(arrTime).Minutes()
	sunsetMarginFloor := int(math.Floor(sunsetMarginRaw))
	ecetMarginFloor := int(math.Floor(ecetMarginRaw))

	res := EvalResult{
		DepTime:                  depTime,
		ArrTime:                  arrTime,
		DepSun:                   depSun,
		ArrSun:                   arrSun,
		MarginBeforeSunsetMinRaw: sunsetMarginRaw,
		MarginBeforeSunsetMin:    sunsetMarginFloor,
		MarginBeforeECETMinRaw:   ecetMarginRaw,
		MarginBeforeECETMin:      ecetMarginFloor,
		MarginDisplay:            formatSunsetMargin(sunsetMarginFloor),
		StaleAt:                  staleAt,
	}

	classifyDaylightWindow(&res, depAD.ICAO, arrAD.ICAO, sunsetMarginMin, timeDisplay, loc)
	return res
}

func classifyDaylightWindow(
	res *EvalResult,
	depICAO string,
	arrICAO string,
	sunsetMarginMin int,
	timeDisplay string,
	loc *time.Location,
) {
	depTime := res.DepTime
	arrTime := res.ArrTime
	depSun := res.DepSun
	arrSun := res.ArrSun

	bcmtDisp := FormatDisplay(CeilMinute(depSun.BCMT), timeDisplay, loc)
	depEcetDisp := FormatDisplay(FloorMinute(depSun.ECET), timeDisplay, loc)
	arrBcmtDisp := FormatDisplay(CeilMinute(arrSun.BCMT), timeDisplay, loc)
	sunsetDisp := FormatDisplay(FloorMinute(arrSun.Sunset), timeDisplay, loc)
	ecetDisp := FormatDisplay(FloorMinute(arrSun.ECET), timeDisplay, loc)

	if depTime.Before(depSun.BCMT) {
		res.Rating = RatingRed
		res.Basis = BasisLegal
		res.Reason = fmt.Sprintf("Departure %s is before BCMT (%s) at %s", FormatUTC(depTime), bcmtDisp, depICAO)
		return
	}
	if depTime.After(depSun.ECET) {
		res.Rating = RatingRed
		res.Basis = BasisLegal
		res.Reason = fmt.Sprintf("Departure %s is after ECET (%s) at %s", FormatUTC(depTime), depEcetDisp, depICAO)
		return
	}
	if arrTime.Before(arrSun.BCMT) {
		res.Rating = RatingRed
		res.Basis = BasisLegal
		res.Reason = fmt.Sprintf("Landing %s is before BCMT (%s) at %s", FormatUTC(arrTime), arrBcmtDisp, arrICAO)
		return
	}
	if arrTime.After(arrSun.ECET) || spansOvernight(depTime, arrTime, depSun.ECET) {
		res.Rating = RatingRed
		res.Basis = BasisLegal
		res.Reason = fmt.Sprintf("Landing %s is after ECET (%s) at %s", FormatUTC(arrTime), ecetDisp, arrICAO)
		return
	}
	if arrTime.After(arrSun.Sunset) {
		afterSunsetMin := int(math.Floor(arrTime.Sub(arrSun.Sunset).Minutes()))
		res.Rating = RatingAmber
		res.Basis = BasisPersonal
		res.InCivilTwilight = true
		res.Reason = fmt.Sprintf(
			"Landing %s is %d min after sunset (%s), %d min before ECET (%s); civil twilight",
			FormatUTC(arrTime),
			afterSunsetMin,
			sunsetDisp,
			res.MarginBeforeECETMin,
			ecetDisp,
		)
		return
	}
	if res.MarginBeforeSunsetMinRaw < float64(sunsetMarginMin) {
		res.Rating = RatingAmber
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf(
			"Landing %s is %d min before sunset (%s)",
			FormatUTC(arrTime),
			res.MarginBeforeSunsetMin,
			sunsetDisp,
		)
		return
	}

	res.Rating = RatingGreen
	res.Basis = BasisPersonal
	res.Reason = fmt.Sprintf("Landing %s is %s (%s)", FormatUTC(arrTime), res.MarginDisplay, sunsetDisp)
}

func spansOvernight(depTime, arrTime, depECET time.Time) bool {
	dy, dm, dd := depTime.UTC().Date()
	ay, am, ad := arrTime.UTC().Date()
	if dy == ay && dm == am && dd == ad {
		return false
	}
	return arrTime.After(depECET)
}

func seedStaleAt(validTo *time.Time) *time.Time {
	if validTo == nil || validTo.IsZero() {
		return nil
	}
	u := validTo.UTC()
	stale := time.Date(u.Year(), u.Month(), u.Day(), endOfDayHour, endOfDayMinute, endOfDaySecond, 0, time.UTC)
	return &stale
}

func unknownResult(reason string, staleAt *time.Time) EvalResult {
	return EvalResult{
		Rating:        RatingUnknown,
		Reason:        fmt.Sprintf("Daylight unavailable: %s", reason),
		StaleAt:       staleAt,
		MissingReason: reason,
	}
}

func formatSunsetMargin(minutes int) string {
	if minutes < 0 {
		return fmt.Sprintf("%d min after sunset", -minutes)
	}
	if minutes >= minutesPerHour {
		hours := minutes / minutesPerHour
		rem := minutes % minutesPerHour
		return fmt.Sprintf("%d h %d min before sunset", hours, rem)
	}
	return fmt.Sprintf("%d min before sunset", minutes)
}
