package crosswind

const (
	// RunwayStatusOpen marks an operational runway.
	RunwayStatusOpen = "open"
	// RunwayUsageNormal marks a powered-aircraft normal operations runway.
	RunwayUsageNormal = "normal"

	// HeadingSourcePublished indicates an official published true bearing.
	HeadingSourcePublished = "published"
	// HeadingSourceChart indicates a chart-derived magnetic bearing converted with published variation.
	HeadingSourceChart = "chart"
	// HeadingSourceEstimated indicates an estimated heading requiring a +-7 degree sweep and an awareness note.
	HeadingSourceEstimated = "estimated"

	// StationCategoryOwn identifies the target aerodrome's own reporting station.
	StationCategoryOwn = "own"
	// StationCategoryReference identifies a nearby reference reporting station.
	StationCategoryReference = "reference"
	// StationCategoryDistantProxy identifies a distant proxy station whose green results cap at purple incomplete.
	StationCategoryDistantProxy = "distant_proxy"
	// StationCategoryDistantPin identifies a distant pinned station, which counts as a distant proxy unless it covers.
	StationCategoryDistantPin = "distant_pin"

	// SourceMetar indicates a METAR or SPECI wind observation.
	SourceMetar = "metar"
	// SourceMetarTempoOuter indicates a METAR TEMPO trend overlapping only the outer window.
	SourceMetarTempoOuter = "metar_tempo_outer"
	// SourceMetarBecmgTransition indicates a deteriorating METAR BECMG transition trend.
	SourceMetarBecmgTransition = "metar_becmg_transition"
	// SourceTafPrevailing indicates a prevailing TAF BASE, FM, or settled BECMG group.
	SourceTafPrevailing = "taf_prevailing"
	// SourceTafTempoCore indicates a TAF TEMPO group overlapping the core window.
	SourceTafTempoCore = "taf_tempo_core"
	// SourceTafTempoOuter indicates a TAF TEMPO group overlapping only the outer window.
	SourceTafTempoOuter = "taf_tempo_outer"
	// SourceTafProb indicates a TAF PROB30 or PROB40 group.
	SourceTafProb = "taf_prob"
	// SourceTafBecmgTransition indicates a deteriorating TAF BECMG transition segment.
	SourceTafBecmgTransition = "taf_becmg_transition"

	// RatingGreen indicates wind values meet personal and safety limits.
	RatingGreen = "green"
	// RatingAmber indicates wind values exceed personal limits or carry an outer/probability callout.
	RatingAmber = "amber"
	// RatingRed indicates wind values exceed a fixed aircraft or safety boundary.
	RatingRed = "red"
	// RatingPurple indicates either a gust judgement call or an incomplete input cap.
	RatingPurple = "purple"
	// RatingUnknown indicates wind could not be evaluated.
	RatingUnknown = "unknown"

	// SubTypeIncomplete marks a check degraded by missing, unverified, or distant-proxy data.
	SubTypeIncomplete = "incomplete"
	// SubTypeJudgement marks steady wind within limit with gusts beyond a limit.
	SubTypeJudgement = "judgement"

	// BasisAircraft identifies an aircraft operating limitation.
	BasisAircraft = "aircraft"
	// BasisSafety identifies a general safety limitation.
	BasisSafety = "safety"
	// BasisPersonal identifies a pilot personal minimum.
	BasisPersonal = "personal"

	// NoteIDEstimatedHeading is the awareness note identifier emitted for estimated runway headings.
	NoteIDEstimatedHeading = "estimated_runway_heading"

	// EstimatedHeadingUncertaintyDeg is the +-7 degree sweep half-width for estimated headings.
	EstimatedHeadingUncertaintyDeg = 7.0
	// RunwayTieToleranceKt is the 1.0 kt tolerance used by the runway tie-breaker.
	RunwayTieToleranceKt = 1.0

	fullCircleDeg      = 360.0
	rightAngleDeg      = 90.0
	straightAngleDeg   = 180.0
	threeQuarterDeg    = 270.0
	specialAngleStep   = 30.0
	halfFactor         = 0.5
	twoFactor          = 2.0
	trigEpsilon        = 1e-12
	degreesToRadians   = 3.14159265358979323846 / 180.0
	sqrtThreeOverTwo   = 0.86602540378443864676372317075294
	rankGreen          = 0
	rankIncomplete     = 1
	rankJudgement      = 2
	rankAmber          = 3
	rankJudgementRed   = 4
	rankAmberRed       = 5
	rankRed            = 6
	rankUnknown        = 7
	mergeGreen         = 0
	mergeIncomplete    = 1
	mergeJudgement     = 2
	mergeAmber         = 3
	mergeJudgementRed  = 4
	mergeAmberRed      = 5
	mergeRed           = 6
	mergeUnknown       = -1
	sideLeft           = "L"
	sideRight          = "R"
	sideNone           = ""
	notCheckedMissing  = "missing"
	notCheckedNotProv  = "not_provided"
	notCheckedDistant  = "missing"
	minSpecialCaseZero = 0
	specialCase30      = 1
	specialCase60      = 2
	specialCase90      = 3
	specialCase120     = 4
	specialCase150     = 5
	specialCase180     = 6
	specialCase210     = 7
	specialCase240     = 8
	specialCase270     = 9
	specialCase300     = 10
	specialCase330     = 11
	specialCaseMod     = 12
)
