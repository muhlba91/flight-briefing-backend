package skydemon

const (
	// FieldFlightPlan is the request field of the .flightplan file.
	FieldFlightPlan = "flightplan_xml"
	// FieldGPX is the request field of the .gpx file.
	FieldGPX = "gpx_xml"

	nameFlightPlanForUser = "the .flightplan file"
	nameGPXForUser        = "the .gpx file"

	// MaxLegs is the largest number of legs of a route.
	MaxLegs = 500

	// KindAerodrome marks a point which is an aerodrome.
	KindAerodrome = "aerodrome"
	// KindUnknown marks any other point.
	KindUnknown = "unknown"

	// RefAMSL marks a level in feet above mean sea level.
	RefAMSL = "amsl"

	// MaxAltitudeFt is the highest altitude of a leg in feet; the lowest is 0.
	MaxAltitudeFt = 60000

	rootFlightPlan = "DivelementsFlightPlanner"
	elementLeg     = "RhumbLineRoute"
	elementAlt     = "Alternate"

	minutesPerDeg  = 60
	secondsPerDeg  = 3600
	maxLatitude    = 90
	maxLongitude   = 180
	fullCircle     = 360
	ticksPerSecond = 10_000_000
	nanosPerTick   = 100
	// seconds from 1601-01-01, the start of a Windows FILETIME, to 1970-01-01.
	filetimeEpochOffset = 11_644_473_600
	minETDYear          = 2000
	maxETDYear          = 2100

	namespaceGPX = "http://www.topografix.com/GPX/1/1"
	namespaceSKD = "http://www.skydemon.aero/gpxextensions"
	// the only type which is read: feet above mean sea level.
	altitudeTypeAMSL = "A"
	// a departure and a destination.
	minPoints = 2
	// largest difference in degrees between a point of both files.
	pointTolerance = 0.002
	// absorbs the rounding of the binary numbers.
	floatSlack = 1e-9

	maxFileBytes = 2 << 20
	// deeper than any file of SkyDemon.
	maxDepth = 32
	// far more than a route has; tiny elements take many times the memory of their text.
	maxElements = 10_000
	// comparing the names of very many attributes takes seconds.
	maxAttributes = 100
)
