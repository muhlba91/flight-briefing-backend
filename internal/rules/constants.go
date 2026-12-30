package rules

const (
	// CheckCeiling identifies the cloud ceiling check.
	CheckCeiling = "ceiling"
	// CheckVisibility identifies the surface visibility check.
	CheckVisibility = "visibility"
	// CheckCrosswind identifies the runway crosswind component check.
	CheckCrosswind = "crosswind"
	// CheckTailwind identifies the runway tailwind component check.
	CheckTailwind = "tailwind"
	// CheckSurfaceWind identifies the total surface wind check.
	CheckSurfaceWind = "surface_wind"
	// CheckGustSpread identifies the wind gust spread check.
	CheckGustSpread = "gust_spread"
	// CheckDewpointSpread identifies the temperature-dewpoint spread check.
	CheckDewpointSpread = "dewpoint_spread"
	// CheckThunderstorm identifies the thunderstorm and cumulonimbus check.
	CheckThunderstorm = "thunderstorm"
	// CheckFreezingPrecip identifies the freezing precipitation check.
	CheckFreezingPrecip = "freezing_precip"
	// CheckDaylight identifies the solar twilight and sunset margin check.
	CheckDaylight = "daylight"

	// UnitFeet denotes altitude or cloud base in feet.
	UnitFeet = "ft"
	// UnitKilometers denotes horizontal visibility in kilometers.
	UnitKilometers = "km"
	// UnitKnots denotes wind speed in knots.
	UnitKnots = "kt"
	// UnitCelsius denotes temperature difference in degrees Celsius.
	UnitCelsius = "C"
	// UnitMinutes denotes time margin in minutes.
	UnitMinutes = "min"
	// UnitCategorical denotes presence or absence of a hazard phenomenon.
	UnitCategorical = "categorical"

	// DirectionHigherIsBetter indicates that larger values are safer.
	DirectionHigherIsBetter = "higher_is_better"
	// DirectionLowerIsBetter indicates that smaller values are safer.
	DirectionLowerIsBetter = "lower_is_better"
	// DirectionCategorical indicates non-numeric hazard evaluation.
	DirectionCategorical = "categorical"

	// BasisLegal identifies a legal VFR minimum.
	BasisLegal = "legal"
	// BasisAircraft identifies an aircraft operating limitation.
	BasisAircraft = "aircraft"
	// BasisSafety identifies a general flight safety boundary.
	BasisSafety = "safety"
	// BasisPersonal identifies a pilot personal minimum.
	BasisPersonal = "personal"

	// LaterPhaseReason is the standard reason value for unbuilt planned checks.
	LaterPhaseReason = "later_phase"

	expectedSchemaVersion = 1
	jurisdictionCodeLen   = 2
	semVerPartCount       = 3
	metersPerKilometer    = 1000.0
	limitsFileName        = "limits.yaml"
	maxRulesYAMLSize      = 256 << 10
	maxYAMLDepth          = 16
	maxYAMLNodes          = 4096

	minCeilingFt           = 100.0
	maxCeilingFt           = 50000.0
	minVisibilityKm        = 0.5
	maxVisibilityKm        = 100.0
	minWindKt              = 1.0
	maxWindKt              = 100.0
	minDewpointSpreadC     = 0.5
	maxDewpointSpreadC     = 50.0
	minDaylightMarginM     = 1.0
	maxDaylightMarginM     = 360.0
	maxWindowMin           = 1440
	maxMetarStaleMin       = 1440
	maxShortlyAfterMin     = 180
	maxPublicationDelayMin = 180
	maxRefDistanceNM       = 500.0
	maxRefElevDiffFt       = 20000
	maxCrosswindMarginK    = 30.0
)
