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

// Arrival is an aerodrome which a flight from the departure has to reach in daylight.
type Arrival struct {
	// Aerodrome is where the flight lands.
	Aerodrome Aerodrome
	// AirTime is the time from the takeoff to the landing there.
	AirTime time.Duration
}

// EvalInput supplies all deterministic inputs for evaluating daylight margins.
type EvalInput struct {
	// FlightKind is FlightKindRoute, FlightKindQuickCheck or FlightKindDeparture.
	FlightKind string
	// Dep is the departure aerodrome (or target aerodrome for quick checks).
	Dep Aerodrome
	// Arr is the destination aerodrome for route flights; ignored for quick checks.
	Arr *Aerodrome
	// ETD is the planned departure timestamp in UTC.
	ETD time.Time
	// ETA is the planned destination arrival timestamp in UTC for route flights.
	ETA *time.Time
	// Arrivals are the aerodromes which bound the latest takeoff of a departure. Without one, none is named.
	Arrivals []Arrival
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

// EvalResult holds the deterministic daylight evaluation for the primary leg.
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
	// InCivilTwilight is true when the arrival, or the takeoff of a departure, falls after sunset and on or before
	// ECET.
	InCivilTwilight bool
	// LatestTakeoff is the latest takeoff of a departure with every landing before ECET, or nil.
	LatestTakeoff *time.Time
	// StaleAt is seed ValidTo at 23:59:59Z when SeedValidTo is provided.
	StaleAt *time.Time
	// MissingReason is non-empty when Rating is unknown due to missing or invalid inputs.
	MissingReason string
}

// Evaluate computes solar events and evaluates daylight ratings for a route flight or quick check.
// in: The deterministic flight times, aerodrome coordinates, and margin configuration.
func Evaluate(in EvalInput) EvalResult {
	staleAt := seedStaleAt(in.SeedValidTo)
	// the aerodrome which is rated, named when nothing can be said about it
	rated := in.Dep.ICAO
	if in.FlightKind == FlightKindRoute && in.Arr != nil {
		rated = in.Arr.ICAO
	}
	if in.SunsetGreenMarginMin <= 0 {
		return unknownResult(rated, "missing or non-positive sunset green margin", staleAt)
	}

	if in.ETD.IsZero() {
		return unknownResult(rated, "missing ETD", staleAt)
	}

	depTime, arrTime, arrAD, errReason := resolveCheckedTimes(in)
	if errReason != "" {
		return unknownResult(rated, errReason, staleAt)
	}

	return evaluatePair(in, arrAD, depTime, arrTime, staleAt)
}

func resolveCheckedTimes(in EvalInput) (time.Time, time.Time, Aerodrome, string) {
	etd := in.ETD.UTC()
	switch in.FlightKind {
	case FlightKindDeparture:
		return etd, etd, in.Dep, ""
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
	in EvalInput,
	arrAD Aerodrome,
	depTime time.Time,
	arrTime time.Time,
	staleAt *time.Time,
) EvalResult {
	if arrTime.Before(depTime) {
		return unknownResult(arrAD.ICAO, "arrival time precedes departure time", staleAt)
	}
	depSun, err := solarDay(in.Dep, depTime)
	if err != nil {
		return unknownResult(arrAD.ICAO, err.Error(), staleAt)
	}
	arrSun, err := solarDay(arrAD, arrTime)
	if err != nil {
		return unknownResult(arrAD.ICAO, err.Error(), staleAt)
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

	if in.FlightKind == FlightKindDeparture {
		classifyTakeoff(&res, in)
		if latest, ok := latestTakeoff(res.DepSun, in.Arrivals); ok {
			res.LatestTakeoff = &latest
			res.Reason += "; latest takeoff " + FormatDisplay(latest, in.TimeDisplay, in.LocalLocation)
			if latest.Before(FloorMinute(res.DepTime)) {
				res.Reason += ", before the departure time"
			}
		}
		return res
	}
	classifyDaylightWindow(&res, in, arrAD.ICAO)
	return res
}

// solarDay returns the solar day of an aerodrome in whose civil daylight at lies. Far from Greenwich that day can
// be the one before or after the UTC date. A time at night keeps the UTC date, as each day around it rates the same.
func solarDay(ad Aerodrome, at time.Time) (SunTimes, error) {
	utcDay, err := ComputeSunTimes(ad.Lat, ad.Lon, at)
	if err != nil {
		return SunTimes{}, err
	}
	for _, offset := range []int{-1, 1} {
		// a day without civil twilight, near the pole, cannot hold the time
		day, dayErr := ComputeSunTimes(ad.Lat, ad.Lon, at.AddDate(0, 0, offset))
		if dayErr == nil && !at.Before(day.BCMT) && !at.After(day.ECET) {
			return day, nil
		}
	}
	return utcDay, nil
}

func classifyDaylightWindow(res *EvalResult, in EvalInput, arrICAO string) {
	depTime := res.DepTime
	arrTime := res.ArrTime
	depSun := res.DepSun
	arrSun := res.ArrSun

	end := fmt.Sprintf("Landing %s is", FormatUTC(arrTime))

	bcmtDisp := FormatDisplay(CeilMinute(depSun.BCMT), in.TimeDisplay, in.LocalLocation)
	depEcetDisp := FormatDisplay(FloorMinute(depSun.ECET), in.TimeDisplay, in.LocalLocation)
	arrBcmtDisp := FormatDisplay(CeilMinute(arrSun.BCMT), in.TimeDisplay, in.LocalLocation)
	sunsetDisp := FormatDisplay(FloorMinute(arrSun.Sunset), in.TimeDisplay, in.LocalLocation)
	ecetDisp := FormatDisplay(FloorMinute(arrSun.ECET), in.TimeDisplay, in.LocalLocation)

	if depTime.Before(depSun.BCMT) {
		res.Rating = RatingRed
		res.Basis = BasisLegal
		res.Reason = fmt.Sprintf("Departure %s is before BCMT (%s) at %s", FormatUTC(depTime), bcmtDisp, in.Dep.ICAO)
		return
	}
	if depTime.After(depSun.ECET) {
		res.Rating = RatingRed
		res.Basis = BasisLegal
		res.Reason = fmt.Sprintf("Departure %s is after ECET (%s) at %s", FormatUTC(depTime), depEcetDisp, in.Dep.ICAO)
		return
	}
	if arrTime.Before(arrSun.BCMT) {
		res.Rating = RatingRed
		res.Basis = BasisLegal
		res.Reason = fmt.Sprintf("%s before BCMT (%s) at %s", end, arrBcmtDisp, arrICAO)
		return
	}
	if arrTime.After(arrSun.ECET) || spansNight(res) {
		res.Rating = RatingRed
		res.Basis = BasisLegal
		res.Reason = fmt.Sprintf("%s after ECET (%s) at %s", end, ecetDisp, arrICAO)
		return
	}
	if arrTime.After(arrSun.Sunset) {
		afterSunsetMin := int(math.Floor(arrTime.Sub(arrSun.Sunset).Minutes()))
		res.Rating = RatingAmber
		res.Basis = BasisPersonal
		res.InCivilTwilight = true
		res.Reason = fmt.Sprintf(
			"%s %d min after sunset (%s), %d min before ECET (%s); civil twilight at %s",
			end,
			afterSunsetMin,
			sunsetDisp,
			res.MarginBeforeECETMin,
			ecetDisp,
			arrICAO,
		)
		return
	}
	if res.MarginBeforeSunsetMinRaw < float64(in.SunsetGreenMarginMin) {
		res.Rating = RatingAmber
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf(
			"%s %d min before sunset (%s) at %s",
			end,
			res.MarginBeforeSunsetMin,
			sunsetDisp,
			arrICAO,
		)
		return
	}

	res.Rating = RatingGreen
	res.Basis = BasisPersonal
	res.Reason = fmt.Sprintf("%s %s (%s) at %s", end, res.MarginDisplay, sunsetDisp, arrICAO)
}

// classifyTakeoff rates the takeoff of a route at the ETD. The sunset margin of a landing does not apply to it.
func classifyTakeoff(res *EvalResult, in EvalInput) {
	sun := res.DepSun
	takeoff := fmt.Sprintf("Takeoff %s", FormatUTC(res.DepTime))
	sunsetDisp := FormatDisplay(FloorMinute(sun.Sunset), in.TimeDisplay, in.LocalLocation)
	ecetDisp := FormatDisplay(FloorMinute(sun.ECET), in.TimeDisplay, in.LocalLocation)

	switch {
	case res.DepTime.Before(sun.BCMT):
		bcmtDisp := FormatDisplay(CeilMinute(sun.BCMT), in.TimeDisplay, in.LocalLocation)
		res.Rating, res.Basis = RatingRed, BasisLegal
		res.Reason = fmt.Sprintf("%s is before BCMT (%s) at %s", takeoff, bcmtDisp, in.Dep.ICAO)
	case res.DepTime.After(sun.ECET):
		res.Rating, res.Basis = RatingRed, BasisLegal
		res.Reason = fmt.Sprintf("%s is after ECET (%s) at %s", takeoff, ecetDisp, in.Dep.ICAO)
	case res.DepTime.After(sun.Sunset):
		res.Rating, res.Basis = RatingAmber, BasisPersonal
		res.InCivilTwilight = true
		res.Reason = fmt.Sprintf("%s is after sunset (%s), %d min before ECET (%s); civil twilight at %s",
			takeoff, sunsetDisp, res.MarginBeforeECETMin, ecetDisp, in.Dep.ICAO)
	default:
		res.Rating, res.Basis = RatingGreen, BasisPersonal
		res.Reason = fmt.Sprintf("%s is in daylight at %s", takeoff, in.Dep.ICAO)
	}
}

// latestTakeoff returns the latest takeoff on the solar day of the departure with which the takeoff and every
// landing are before ECET. It returns false without arrivals and when no takeoff of that day allows it.
func latestTakeoff(dep SunTimes, arrivals []Arrival) (time.Time, bool) {
	if len(arrivals) == 0 {
		return time.Time{}, false
	}
	// the middle of the daylight lies on the date of the solar day, also far from Greenwich
	day := dep.Sunrise.Add(dep.Sunset.Sub(dep.Sunrise) / daylightHalves)
	latest := dep.ECET
	suns := make([]SunTimes, len(arrivals))
	for i, arrival := range arrivals {
		sun, err := ComputeSunTimes(arrival.Aerodrome.Lat, arrival.Aerodrome.Lon, day)
		if err != nil {
			return time.Time{}, false
		}
		suns[i] = sun
		if bound := sun.ECET.Add(-arrival.AirTime); bound.Before(latest) {
			latest = bound
		}
	}
	latest = FloorMinute(latest)
	if latest.Before(dep.BCMT) {
		return time.Time{}, false
	}
	for i, arrival := range arrivals {
		if latest.Add(arrival.AirTime).Before(suns[i].BCMT) {
			return time.Time{}, false
		}
	}
	return latest, true
}

// spansNight reports whether a night lies between departure and arrival, both of which are in daylight.
func spansNight(res *EvalResult) bool {
	return res.ArrSun.BCMT.After(res.DepSun.ECET) || res.ArrTime.Sub(res.DepTime) >= 24*time.Hour
}

func seedStaleAt(validTo *time.Time) *time.Time {
	if validTo == nil || validTo.IsZero() {
		return nil
	}
	u := validTo.UTC()
	stale := time.Date(u.Year(), u.Month(), u.Day(), endOfDayHour, endOfDayMinute, endOfDaySecond, 0, time.UTC)
	return &stale
}

func unknownResult(icao, reason string, staleAt *time.Time) EvalResult {
	return EvalResult{
		Rating:        RatingUnknown,
		Reason:        fmt.Sprintf("Daylight unavailable at %s: %s", icao, reason),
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
