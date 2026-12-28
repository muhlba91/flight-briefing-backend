package daylight

const (
	// FlightKindRoute evaluates departure and destination times.
	FlightKindRoute = "route"
	// FlightKindQuickCheck evaluates an ETD window around a single target aerodrome.
	FlightKindQuickCheck = "quick_check"
	// FlightKindDeparture checks the window of a departure like a quick check, and words its end as such.
	FlightKindDeparture = "departure"

	// TimeDisplayUTC formats display times in UTC only.
	TimeDisplayUTC = "utc"
	// TimeDisplayLocal formats display times in UTC alongside local time.
	TimeDisplayLocal = "local"

	// RatingGreen indicates daylight margins meet personal and legal limits.
	RatingGreen = "green"
	// RatingAmber indicates landing within sunset margin or in civil twilight.
	RatingAmber = "amber"
	// RatingRed indicates departure or landing outside legal civil twilight.
	RatingRed = "red"
	// RatingUnknown indicates daylight could not be evaluated due to missing or invalid inputs.
	RatingUnknown = "unknown"

	// BasisLegal indicates a legal day-VFR civil twilight limit.
	BasisLegal = "legal"
	// BasisPersonal indicates a personal daylight margin limit.
	BasisPersonal = "personal"

	// DefaultLocalTimeZone is the default IANA timezone used when TimeDisplayLocal is selected.
	DefaultLocalTimeZone = "Europe/Vienna"

	minLatDeg = -90.0
	maxLatDeg = 90.0
	minLonDeg = -180.0
	maxLonDeg = 180.0

	zenithSunriseSunsetDeg = 90.833
	// sun center 6 degrees below the horizon: night in SERA, Article 2(97), Regulation (EU) No 923/2012,
	// https://eur-lex.europa.eu/eli/reg_impl/2012/923/oj, terms on the same page; checked: consolidated 2025-05-01
	zenithCivilTwilightDeg = 96.0
	ephemerisPasses        = 3
	solarNoonMinutes       = 720.0
	minutesPerDay          = 1440.0
	secondsPerMinute       = 60.0
	minutesPerHour         = 60
	minutesPerDegree       = 4.0
	degreesPerHalfCircle   = 180.0
	degreesPerFullCircle   = 360.0
	radiansPerDegree       = 3.14159265358979323846 / 180.0
	degreesPerRadian       = 180.0 / 3.14159265358979323846

	// Meeus / NOAA solar ephemeris polynomial constants. NOAA Solar Calculator, after Jean Meeus, Astronomical
	// Algorithms: https://gml.noaa.gov/grad/solcalc/calcdetails.html, terms:
	// https://gml.noaa.gov/about/disclaimer.html
	jdJ2000                  = 2451545.0
	daysPerJulianCentury     = 36525.0
	jdYearOffset             = 4716
	jdMonthThreshold         = 2
	jdMonthShift             = 12
	jdCenturyDivisor         = 100
	jdLeapQuarterDivisor     = 4
	jdGregorianOffset        = 2
	jdYearFactor             = 365.25
	jdMonthFactor            = 30.6001
	jdEpochOffset            = 1524.5
	meanLongConst            = 280.46646
	meanLongLinear           = 36000.76983
	meanLongQuad             = 0.0003032
	meanAnomConst            = 357.52911
	meanAnomLinear           = 35999.05029
	meanAnomQuad             = 0.0001537
	eccentConst              = 0.016708634
	eccentLinear             = 0.000042037
	eccentQuad               = 0.0000001267
	eqCenterSin1Const        = 1.914602
	eqCenterSin1Linear       = 0.004817
	eqCenterSin1Quad         = 0.000014
	eqCenterSin2Const        = 0.019993
	eqCenterSin2Linear       = 0.000101
	eqCenterSin3Const        = 0.000289
	omegaConst               = 125.04
	omegaLinear              = 1934.136
	appLongConst             = 0.00569
	appLongSinCoeff          = 0.00478
	obliqDegBase             = 23.0
	obliqMinBase             = 26.0
	obliqSecConst            = 21.448
	obliqSecLinear           = 46.815
	obliqSecQuad             = 0.00059
	obliqSecCubic            = 0.001813
	obliqCorrCosCoeff        = 0.00256
	eqTimeTwo                = 2.0
	eqTimeFour               = 4.0
	eqTimeHalf               = 0.5
	eqTimeFiveQuarters       = 1.25
	endOfDayHour             = 23
	endOfDayMinute           = 59
	endOfDaySecond           = 59
	maxCosHourAngle          = 1.0
	doubleAngleFactor        = 2.0
	tripleAngleFactor        = 3.0
	quadAngleFactor          = 4.0
	halfAngleFactor          = 0.5
	solarMinuteCeilingOffset = 1
)
