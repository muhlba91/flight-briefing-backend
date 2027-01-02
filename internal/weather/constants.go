package weather

import "time"

const (
	// ReportKindMetar identifies a routine METAR observation.
	ReportKindMetar = "METAR"
	// ReportKindSpeci identifies a special SPECI observation.
	ReportKindSpeci = "SPECI"
	// ReportKindTaf identifies a terminal aerodrome forecast.
	ReportKindTaf = "TAF"

	// CalloutRecentWeather marks a rating which rests on recent weather.
	CalloutRecentWeather = "recent weather"

	// FetchKindMetar identifies a METAR request kind for AWCClient.
	FetchKindMetar = "metar"
	// FetchKindTaf identifies a TAF request kind for AWCClient.
	FetchKindTaf = "taf"

	// WindUnitKT denotes knots.
	WindUnitKT = "KT"
	// WindUnitMPS denotes meters per second.
	WindUnitMPS = "MPS"
	// WindUnitKMH denotes kilometers per hour.
	WindUnitKMH = "KMH"

	// GroupKindBase identifies the initial prevailing forecast group in a TAF.
	GroupKindBase = "BASE"
	// GroupKindFM identifies a rapid change FROM group in a TAF.
	GroupKindFM = "FM"
	// GroupKindBECMG identifies a gradual becoming group in a TAF.
	GroupKindBECMG = "BECMG"
	// GroupKindBECMGTransition identifies the transition interval of a BECMG group.
	GroupKindBECMGTransition = "BECMG_TRANSITION"
	// GroupKindTEMPO identifies a temporary fluctuation group.
	GroupKindTEMPO = "TEMPO"
	// GroupKindPROB30 identifies a 30% probability group.
	GroupKindPROB30 = "PROB30"
	// GroupKindPROB40 identifies a 40% probability group.
	GroupKindPROB40 = "PROB40"
	// GroupKindPROB30TEMPO identifies a 30% probability temporary group.
	GroupKindPROB30TEMPO = "PROB30 TEMPO"
	// GroupKindPROB40TEMPO identifies a 40% probability temporary group.
	GroupKindPROB40TEMPO = "PROB40 TEMPO"

	// StationCategoryOwn marks the aerodrome's own weather station.
	StationCategoryOwn = "own"
	// StationCategoryReference marks a nearby reference weather station.
	StationCategoryReference = "reference"
	// StationCategoryDistantProxy marks a distant proxy weather station.
	StationCategoryDistantProxy = "distant_proxy"
	// StationCategoryDistantPin marks a pinned station outside the limits for a reference station.
	StationCategoryDistantPin = "distant_pin"

	// RatingGreen indicates values meet personal and legal/safety limits.
	RatingGreen = "green"
	// RatingAmber indicates values breach personal limits or trigger a transition/probability callout.
	RatingAmber = "amber"
	// RatingRed indicates values breach a fixed legal, aircraft, or safety limit.
	RatingRed = "red"
	// RatingPurple indicates incomplete data or judgement call.
	RatingPurple = "purple"
	// RatingUnknown indicates evaluation could not be completed.
	RatingUnknown = "unknown"

	// SubTypeIncomplete marks a check degraded by missing, unknown, or sensor-inoperative weather data.
	SubTypeIncomplete = "incomplete"

	// BasisLegal identifies a legal VFR minimum.
	BasisLegal = "legal"
	// BasisAircraft identifies an aircraft operating limit.
	BasisAircraft = "aircraft"
	// BasisSafety identifies a flight safety limit.
	BasisSafety = "safety"
	// BasisPersonal identifies a pilot personal minimum.
	BasisPersonal = "personal"

	// FetchStatusOK indicates a non-empty raw weather response was retrieved.
	FetchStatusOK FetchStatus = "ok"
	// FetchStatusEmpty indicates the upstream returned HTTP 204 or an empty HTTP 200 body.
	FetchStatusEmpty FetchStatus = "empty"

	// DefaultAWCBaseURL is the production NOAA Aviation Weather Center Data API root. Terms:
	// https://www.weather.gov/disclaimer and https://aviationweather.gov/data/api/.
	DefaultAWCBaseURL = "https://aviationweather.gov"
	// DefaultAWCTimeout is the per-request HTTP timeout for AWC requests.
	DefaultAWCTimeout = 10 * time.Second
	// DefaultMetarCacheMax is the longest a METAR is cached after its fetch.
	DefaultMetarCacheMax = 20 * time.Minute
	// DefaultMetarInterval is the report interval of a station without a known one.
	DefaultMetarInterval = 30 * time.Minute
	// DefaultTafTTL is the longest a TAF is cached after its fetch.
	DefaultTafTTL = 40 * time.Minute
	// DefaultCacheRecheck is the shortest a fetched answer is cached.
	DefaultCacheRecheck = time.Minute
	// DefaultRetryBackoff is the default wait duration before a retryable 5xx or network retry.
	DefaultRetryBackoff = 250 * time.Millisecond
	// DefaultMaxRetryAttempts is the total number of outbound HTTP attempts per AWC fetch (initial + retries).
	DefaultMaxRetryAttempts = 2
	// DefaultMaxConcurrency is the maximum number of concurrent outbound AWC requests.
	DefaultMaxConcurrency = 8
	// DefaultRequestsPerMinute is the rate of outbound AWC requests.
	DefaultRequestsPerMinute = 60
	// DefaultRequestBurst is the number of AWC requests which may be sent at once.
	DefaultRequestBurst = 40
	// MaxRequestWait is how long a fetch waits for its turn. It ends before the fetch deadline of a briefing, so that
	// the briefing learns why the report is missing.
	MaxRequestWait = 39 * time.Second
	// DefaultUserAgent is the HTTP User-Agent sent to NOAA AWC.
	DefaultUserAgent = "vfr-briefing/1.0"
	// MaxAWCResponseBytes is the hard response body read cap (512 KiB).
	MaxAWCResponseBytes = 512 << 10

	// TafIssueLayout is the form of a listed TAF issue time, HHMM in UTC.
	TafIssueLayout = "1504"
	// TafDaysMonFri limits a listed TAF issue time to Monday to Friday.
	TafDaysMonFri = "mon_fri"
	// MaxIssueLead is how far after the current time the issue time of a report may be, to allow for clock differences.
	MaxIssueLead = 10 * time.Minute
	// MaxTafValidityLead is how far after its issue time, or after the current time, the validity of a TAF may start.
	// Its dates name no month, so a later start cannot be told from a wrong or an old one.
	MaxTafValidityLead = 24 * time.Hour

	// defaultPause is the length of the pause after a status 429 without a usable Retry-After header.
	defaultPause = 5 * time.Second
	// minReportedExtension is how much later than last reported a pause must end to be logged and counted again, as
	// requests which were sent together and all get a status 429 are one event.
	minReportedExtension = time.Second

	defaultFailureCooldown = 5 * time.Second
	maxRetryAfter          = 60 * time.Second
	tafEndMargin           = time.Minute
	maxCacheEntries        = 512
	cacheEventMiss         = "miss"
	cacheEventHit          = "hit"
	cacheEventCooldown     = "cooldown"

	// Exact physical and aeronautical unit conversion constants.
	mpsToKnots          = 3600.0 / 1852.0
	kmhToKnots          = 1.0 / 1.852
	statuteMileToMeters = 1609.344
	inHgToHPa           = 33.8638866667
	inHgScale           = 100.0
	cloudBaseScaleFt    = 100
	visTenKmMeters      = 10000
	visClearObscMeters  = 5000
	maxTafValidityHours = 48
	earthRadiusNM       = 3440.065
	degToRad            = 3.14159265358979323846 / 180.0
	radToDeg            = 180.0 / 3.14159265358979323846
	fullCircleDeg       = 360.0
	halfCircleDeg       = 180.0
	bracketingMinSepDeg = 90.0
	maxAutoRefStations  = 3
	viennaTimeZone      = "Europe/Vienna"
	hoursH24            = "H24"
	hoursBCMT           = "BCMT"
	hoursSR             = "SR"
	hoursSS             = "SS"
	hoursECET           = "ECET"
	icaoLength          = 4
	minDay              = 1
	maxDay              = 31
	minHour             = 0
	maxHour             = 24
	maxMinute           = 59
	maxWindDirDeg       = 360
	httpServerErrMin    = 500
	httpClientErrMin    = 400
	httpClientErrMax    = 499
	rankUnknown         = -1
	rankGreen           = 0
	rankPurple          = 1
	rankAmber           = 2
	rankRed             = 3
	floatEps            = 1e-12
	twoFactor           = 2.0
	visFourDigits       = 4
	windDirDigits       = 3
	windMinSpeedDigits  = 2
	windMaxSpeedDigits  = 3
	validityPairLen     = 9
	validitySlashIdx    = 4
	validityToDayStart  = 5
	validityToDayEnd    = 7
	validityToHourEnd   = 9
	fmTokenLen          = 8
	fmDayStart          = 2
	fmDayEnd            = 4
	fmHourEnd           = 6
	fmMinEnd            = 8
	trendTimeLen        = 6
	altimeterLen        = 5
	cloudPrefixLen      = 3
	cloudHeightLen      = 3
	vvPrefixLen         = 2
	tempTokenMinLen     = 5
	txTnPrefixLen       = 2
	txTnTimeSuffixLen   = 5
	windShearTafMinLen  = 11
	windShearSlashIdx   = 5
	windShearWindStart  = 6
	rvrPrefixMinLen     = 6
	rvrMinSlashIdx      = 3
	runwayStateDigits   = 6
	minRunwayDesigLen   = 2
	maxRunwayDesigLen   = 3
	twoDigitsLen        = 2
	pairPartsCount      = 2
	wsTwoTokenLen       = 2
	smCompoundMaxDigits = 2
	recentWeatherMinLen = 4
	maxInputTokens      = 512

	modAuto                 = "AUTO"
	modCor                  = "COR"
	modAmd                  = "AMD"
	tokNil                  = "NIL"
	tokCnl                  = "CNL"
	tokCavok                = "CAVOK"
	tokNosig                = "NOSIG"
	tokNsw                  = "NSW"
	tokFiveSl               = "/////"
	tokFourSl               = "////"
	tokThreeSl              = "///"
	tokTwoSl                = "//"
	conflictPrefix          = "conflict:"
	outOfOrderPrefix        = "out_of_order:"
	outOfValidityPrefix     = "out_of_validity:"
	partialUnknownPrefix    = "partial_unknown:"
	malformedTrendPrefix    = "malformed_trend:"
	trendPrefixTL           = "TL"
	trendPrefixAT           = "AT"
	calloutBecmgTransition  = "BECMG in transition"
	calloutTempoOutsideCore = "TEMPO outside core window"
	metarTrendValidityH     = 2
	outOfValidityFMSpan     = 24 * time.Hour
	day                     = 24 * time.Hour
	// tafIssueHorizon is how far the next and the last listed issue are looked for, over days without one.
	tafIssueHorizon = 14 * day
	// tafEarlyIssue is how long before its listed time a TAF may be sent to count as that issue.
	tafEarlyIssue   = 30 * time.Minute
	metricLabelKind = "kind"
	convCB          = "CB"
	convTCU         = "TCU"
	coverVV         = "VV"
	coverBKN        = "BKN"
	coverOVC        = "OVC"
)

const (
	categoryRankOwn = iota
	categoryRankReference
	categoryRankDistantProxy
)
