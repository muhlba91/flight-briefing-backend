package daylight

import (
	"fmt"
	"math"
	"time"
)

// SunTimes holds computed solar twilight and horizon crossing timestamps in UTC and display strings.
type SunTimes struct {
	// BCMT is the raw beginning of civil morning twilight in UTC.
	BCMT time.Time
	// Sunrise is the raw sunrise timestamp in UTC.
	Sunrise time.Time
	// Sunset is the raw sunset timestamp in UTC.
	Sunset time.Time
	// ECET is the raw end of civil evening twilight in UTC.
	ECET time.Time
	// BCMTDisplay is the conservatively rounded-up BCMT string (HHMMZ).
	BCMTDisplay string
	// SunriseDisplay is the conservatively rounded-up sunrise string (HHMMZ).
	SunriseDisplay string
	// SunsetDisplay is the conservatively rounded-down sunset string (HHMMZ).
	SunsetDisplay string
	// ECETDisplay is the conservatively rounded-down ECET string (HHMMZ).
	ECETDisplay string
}

type solarParams struct {
	declRad   float64
	eqTimeMin float64
}

// ComputeSunTimes computes BCMT, sunrise, sunset, and ECET in UTC for an aerodrome ARP on dateUTC.
// lat: WGS-84 latitude in decimal degrees, positive North, in [-90, 90].
// lon: WGS-84 longitude in decimal degrees, positive East, in [-180, 180].
// dateUTC: Calendar date in UTC for which solar events are computed.
func ComputeSunTimes(lat, lon float64, dateUTC time.Time) (SunTimes, error) {
	if err := validateCoordinates(lat, lon); err != nil {
		return SunTimes{}, err
	}
	if dateUTC.IsZero() {
		return SunTimes{}, ErrInvalidDate
	}

	utc := dateUTC.UTC()
	dayStart := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
	jd0 := julianDayUTC(utc.Year(), int(utc.Month()), utc.Day())

	bcmtMin, err := computeEventMinutes(lat, lon, jd0, zenithCivilTwilightDeg, true)
	if err != nil {
		return SunTimes{}, fmt.Errorf("failed to compute BCMT: %w", err)
	}
	sunriseMin, err := computeEventMinutes(lat, lon, jd0, zenithSunriseSunsetDeg, true)
	if err != nil {
		return SunTimes{}, fmt.Errorf("failed to compute sunrise: %w", err)
	}
	sunsetMin, err := computeEventMinutes(lat, lon, jd0, zenithSunriseSunsetDeg, false)
	if err != nil {
		return SunTimes{}, fmt.Errorf("failed to compute sunset: %w", err)
	}
	ecetMin, err := computeEventMinutes(lat, lon, jd0, zenithCivilTwilightDeg, false)
	if err != nil {
		return SunTimes{}, fmt.Errorf("failed to compute ECET: %w", err)
	}

	bcmt := minutesToTime(dayStart, bcmtMin)
	sunrise := minutesToTime(dayStart, sunriseMin)
	sunset := minutesToTime(dayStart, sunsetMin)
	ecet := minutesToTime(dayStart, ecetMin)

	return SunTimes{
		BCMT:           bcmt,
		Sunrise:        sunrise,
		Sunset:         sunset,
		ECET:           ecet,
		BCMTDisplay:    FormatUTC(CeilMinute(bcmt)),
		SunriseDisplay: FormatUTC(CeilMinute(sunrise)),
		SunsetDisplay:  FormatUTC(FloorMinute(sunset)),
		ECETDisplay:    FormatUTC(FloorMinute(ecet)),
	}, nil
}

// CeilMinute conservatively rounds a UTC timestamp upward to the next whole minute when seconds or nanos are non-zero.
// t: The timestamp to round upward.
func CeilMinute(t time.Time) time.Time {
	u := t.UTC()
	truncated := u.Truncate(time.Minute)
	if u.Second() > 0 || u.Nanosecond() > 0 {
		return truncated.Add(solarMinuteCeilingOffset * time.Minute)
	}
	return truncated
}

// FloorMinute conservatively rounds a UTC timestamp downward to the start of its minute.
// t: The timestamp to round downward.
func FloorMinute(t time.Time) time.Time {
	return t.UTC().Truncate(time.Minute)
}

// FormatUTC formats a timestamp as HHMMZ in UTC.
// t: The timestamp to format.
func FormatUTC(t time.Time) string {
	return t.UTC().Format("1504Z")
}

// FormatDisplay formats a conservatively rounded timestamp as HHMMZ and optionally appends local time.
// t: The already-rounded timestamp to format.
// timeDisplay: Either TimeDisplayUTC or TimeDisplayLocal.
// loc: Optional local timezone; falls back to Europe/Vienna when nil and local display is requested.
func FormatDisplay(t time.Time, timeDisplay string, loc *time.Location) string {
	base := FormatUTC(t)
	if timeDisplay != TimeDisplayLocal {
		return base
	}
	targetLoc := loc
	if targetLoc == nil {
		loaded, err := time.LoadLocation(DefaultLocalTimeZone)
		if err != nil {
			return base
		}
		targetLoc = loaded
	}
	return fmt.Sprintf("%s (%s LT)", base, t.In(targetLoc).Format("1504"))
}

func validateCoordinates(lat, lon float64) error {
	if math.IsNaN(lat) || math.IsInf(lat, 0) || math.IsNaN(lon) || math.IsInf(lon, 0) {
		return fmt.Errorf("%w: non-finite coordinates", ErrInvalidCoordinates)
	}
	if lat < minLatDeg || lat > maxLatDeg {
		return fmt.Errorf("%w: latitude %f out of range", ErrInvalidCoordinates, lat)
	}
	if lon < minLonDeg || lon > maxLonDeg {
		return fmt.Errorf("%w: longitude %f out of range", ErrInvalidCoordinates, lon)
	}
	return nil
}

func julianDayUTC(year, month, day int) float64 {
	y := year
	m := month
	if m <= jdMonthThreshold {
		y--
		m += jdMonthShift
	}
	a := y / jdCenturyDivisor
	b := jdGregorianOffset - a + a/jdLeapQuarterDivisor
	return math.Floor(jdYearFactor*float64(y+jdYearOffset)) +
		math.Floor(jdMonthFactor*float64(m+1)) +
		float64(day) + float64(b) - jdEpochOffset
}

func computeSolarParams(jd float64) solarParams {
	t := (jd - jdJ2000) / daysPerJulianCentury

	meanLongDeg := math.Mod(meanLongConst+t*(meanLongLinear+t*meanLongQuad), degreesPerFullCircle)
	if meanLongDeg < 0 {
		meanLongDeg += degreesPerFullCircle
	}
	meanAnomDeg := meanAnomConst + t*(meanAnomLinear-meanAnomQuad*t)
	eccent := eccentConst - t*(eccentLinear+eccentQuad*t)

	meanAnomRad := meanAnomDeg * radiansPerDegree
	eqCenterDeg := math.Sin(meanAnomRad)*(eqCenterSin1Const-t*(eqCenterSin1Linear+eqCenterSin1Quad*t)) +
		math.Sin(doubleAngleFactor*meanAnomRad)*(eqCenterSin2Const-eqCenterSin2Linear*t) +
		math.Sin(tripleAngleFactor*meanAnomRad)*eqCenterSin3Const

	trueLongDeg := meanLongDeg + eqCenterDeg
	omegaDeg := omegaConst - omegaLinear*t
	appLongDeg := trueLongDeg - appLongConst - appLongSinCoeff*math.Sin(omegaDeg*radiansPerDegree)

	meanObliqDeg := obliqDegBase + (obliqMinBase+
		(obliqSecConst-t*(obliqSecLinear+t*(obliqSecQuad-t*obliqSecCubic)))/secondsPerMinute)/secondsPerMinute
	obliqCorrDeg := meanObliqDeg + obliqCorrCosCoeff*math.Cos(omegaDeg*radiansPerDegree)

	obliqCorrRad := obliqCorrDeg * radiansPerDegree
	appLongRad := appLongDeg * radiansPerDegree
	declRad := math.Asin(math.Sin(obliqCorrRad) * math.Sin(appLongRad))

	tanHalfObliq := math.Tan(obliqCorrRad * halfAngleFactor)
	y := tanHalfObliq * tanHalfObliq
	meanLongRad := meanLongDeg * radiansPerDegree

	eqTimeRad := y*math.Sin(doubleAngleFactor*meanLongRad) -
		eqTimeTwo*eccent*math.Sin(meanAnomRad) +
		eqTimeFour*eccent*y*math.Sin(meanAnomRad)*math.Cos(doubleAngleFactor*meanLongRad) -
		eqTimeHalf*y*y*math.Sin(quadAngleFactor*meanLongRad) -
		eqTimeFiveQuarters*eccent*eccent*math.Sin(doubleAngleFactor*meanAnomRad)

	return solarParams{
		declRad:   declRad,
		eqTimeMin: minutesPerDegree * eqTimeRad * degreesPerRadian,
	}
}

func computeEventMinutes(latDeg, lonDeg, jd0, zenithDeg float64, isMorning bool) (float64, error) {
	latRad := latDeg * radiansPerDegree
	zenithRad := zenithDeg * radiansPerDegree
	cosLat := math.Cos(latRad)
	tanLat := math.Tan(latRad)
	cosZenith := math.Cos(zenithRad)

	mins := solarNoonMinutes
	for range ephemerisPasses {
		params := computeSolarParams(jd0 + mins/minutesPerDay)
		denom := cosLat * math.Cos(params.declRad)
		if denom == 0 {
			return 0, ErrPolarSingularity
		}
		cosHA := cosZenith/denom - tanLat*math.Tan(params.declRad)
		if math.IsNaN(cosHA) || math.IsInf(cosHA, 0) || cosHA < -maxCosHourAngle || cosHA > maxCosHourAngle {
			return 0, ErrPolarSingularity
		}
		haDeg := math.Acos(cosHA) * degreesPerRadian
		if isMorning {
			mins = solarNoonMinutes - minutesPerDegree*(lonDeg+haDeg) - params.eqTimeMin
		} else {
			mins = solarNoonMinutes - minutesPerDegree*(lonDeg-haDeg) - params.eqTimeMin
		}
	}
	return mins, nil
}

func minutesToTime(dayStart time.Time, minutes float64) time.Time {
	return dayStart.Add(time.Duration(math.Round(minutes*secondsPerMinute)) * time.Second)
}
