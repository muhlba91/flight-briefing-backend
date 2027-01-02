package briefing

import (
	"time"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
)

const (
	// RatingGreen indicates values meet personal and fixed safety/legal/aircraft limits.
	RatingGreen = "green"
	// RatingAmber indicates values breach personal limits or carry an outer/probability callout.
	RatingAmber = "amber"
	// RatingRed indicates values breach a fixed legal, aircraft, or safety boundary.
	RatingRed = "red"
	// RatingPurple indicates a gust judgement call or an incomplete input cap.
	RatingPurple = "purple"
	// RatingUnknown indicates all critical inputs for a check were unavailable or failed.
	RatingUnknown = "unknown"

	// SubTypeIncomplete marks a check degraded by missing, expired, unverified, or unknown-group inputs.
	SubTypeIncomplete = "incomplete"
	// SubTypeJudgement marks steady wind within limit with gusts beyond a limit.
	SubTypeJudgement = "judgement"

	// BasisLegal identifies a legal VFR minimum.
	BasisLegal = "legal"
	// BasisAircraft identifies an aircraft operating limitation.
	BasisAircraft = "aircraft"
	// BasisSafety identifies a general flight safety boundary.
	BasisSafety = "safety"
	// BasisPersonal identifies a pilot personal minimum.
	BasisPersonal = "personal"

	// calloutAfterWindow marks a red condition forecast to start shortly after the departure window, which rates
	// amber.
	calloutAfterWindow = "after the window"

	// KindCheck identifies a rated briefing check finding.
	KindCheck = "check"
	// KindNote identifies an unrated informational awareness note.
	KindNote = "note"

	// NoteIDEstimatedHeading is the awareness note emitted for estimated runway headings.
	NoteIDEstimatedHeading = crosswind.NoteIDEstimatedHeading
	// NoteIDLatestReport is the awareness note with the red conditions and hazards of a METAR which does not count
	// for the rating.
	NoteIDLatestReport = "latest_report"
	// NoteIDAfterWindowHazard is the awareness note with the hazards without a rating which are forecast shortly after
	// the departure window.
	NoteIDAfterWindowHazard = "after_window_hazard"
	// NoteIDOtherStationReport is the awareness note with what the METAR of another station reports and no check
	// rates, and with its dangerous weather, which can rate or bar green.
	NoteIDOtherStationReport = "other_station_report"
	// NoteIDOtherStationForecast is NoteIDOtherStationReport for its TAF.
	NoteIDOtherStationForecast = "other_station_forecast"
	// NoteIDDistantForecast is the awareness note that the forecast is the one of a distant pinned station.
	NoteIDDistantForecast = "distant_forecast"
	// NoteIDOverdueForecast is the awareness note that the forecast after the one which is rated has not arrived.
	NoteIDOverdueForecast = "overdue_forecast"
	// NoteIDOffDayForecast is the awareness note that no forecast is expected before a named issue, as the station does
	// not issue on the days before.
	NoteIDOffDayForecast = "off_day_forecast"

	// TriggerCreate identifies the initial snapshot created with a flight.
	TriggerCreate = "create"
	// TriggerRefresh identifies a snapshot created by an explicit weather refresh.
	TriggerRefresh = "refresh"
	// TriggerEdit identifies a snapshot created after a change of the flight.
	TriggerEdit = "edit"

	// JobStateQueued marks a briefing job waiting for a worker.
	JobStateQueued = "queued"
	// JobStateRunning marks a briefing job claimed by a worker.
	JobStateRunning = "running"
	// JobStateSucceeded marks a briefing job which wrote its snapshot.
	JobStateSucceeded = "succeeded"
	// JobStateFailed marks a briefing job which gave up without a snapshot.
	JobStateFailed = "failed"
	// JobStateCanceled marks a briefing job canceled before it finished.
	JobStateCanceled = "canceled"
	// JobStateExpired marks a briefing job which did not finish within its maximum age.
	JobStateExpired = "expired"

	// CancelReasonUser marks a job which the pilot canceled.
	CancelReasonUser = "user"
	// CancelReasonSuperseded marks a job which a change of its flight canceled.
	CancelReasonSuperseded = "superseded"

	// JobErrorAerodromeNotFound marks a job whose aerodrome is not in the active reference seed.
	JobErrorAerodromeNotFound = "aerodrome_not_found"
	// JobErrorInputsChanged marks an attempt whose flight, stations or seed changed while it ran.
	JobErrorInputsChanged = "inputs_changed"
	// JobErrorInternal marks an attempt ended by any other error, such as a database error or a panic.
	JobErrorInternal = "internal_error"
	// JobErrorLeaseExpired marks an attempt whose worker stopped renewing its lease.
	JobErrorLeaseExpired = "lease_expired"
	// JobErrorWorkerShutdown marks an attempt released by a stopping worker.
	JobErrorWorkerShutdown = "worker_shutdown"
	// JobErrorWeatherUnavailable marks a refresh which brought nothing new because of a weather outage.
	JobErrorWeatherUnavailable = "weather_unavailable"

	// JobStageQueued is the stage of a job no worker runs.
	JobStageQueued = "queued"
	// JobStagePreparing is the stage of a run which loads its inputs and selects the stations.
	JobStagePreparing = "preparing"
	// JobStageFetching is the stage of a run which fetches the weather of its stations.
	JobStageFetching = "fetching"
	// JobStageEvaluating is the stage of a run which evaluates and writes the snapshot.
	JobStageEvaluating = "evaluating"

	// StationStatusPending marks a station whose reports are not fetched yet.
	StationStatusPending = "pending"
	// StationStatusDone marks a station whose issued reports were all fetched and read.
	StationStatusDone = "done"
	// StationStatusPartial marks a station with only one of its two reports.
	StationStatusPartial = "partial"
	// StationStatusNoReport marks a station for which the source answered, but has no report at the moment.
	StationStatusNoReport = "no_report"
	// StationStatusFailed marks a station without any report because a fetch failed or a report was unreadable.
	StationStatusFailed = "failed"

	// QueueRetryAfter is the wait a client is asked for when a queue of briefing jobs is full.
	QueueRetryAfter = 10 * time.Second

	// JobFinalizeTimeout bounds every transaction and maintenance statement of the worker. The final transaction
	// is the longest step without lease renewal.
	JobFinalizeTimeout = db.TxLimit

	// FlightKindQuickCheck identifies a single-aerodrome route-less briefing.
	FlightKindQuickCheck = "quick_check"
	// FlightKindRoute identifies a multi-aerodrome route briefing.
	FlightKindRoute = "route"

	// RoleQuickCheck identifies the single aerodrome of a quick check.
	RoleQuickCheck = "quick_check"
	// RoleDeparture identifies the departure aerodrome of a route flight.
	RoleDeparture = "departure"
	// RoleDestination identifies the destination aerodrome of a route flight.
	RoleDestination = "destination"
	// RoleAlternate identifies the alternate aerodrome of a route flight.
	RoleAlternate = "alternate"

	// InputStatusOK indicates a current weather report was fetched and parsed.
	InputStatusOK = "ok"
	// InputStatusMissing indicates no report was available for the station.
	InputStatusMissing = "missing"
	// InputStatusStale indicates the fetched report was already expired or too old.
	InputStatusStale = "stale"
	// InputStatusFailed indicates fetching or parsing the report failed.
	InputStatusFailed = "failed"
	// InputStatusNotYetAvailable indicates the station or forecast window has not opened yet.
	InputStatusNotYetAvailable = "not_yet_available"
	// InputStatusNotProvided indicates a check input is not provided by the active report type.
	InputStatusNotProvided = "not_provided"

	// ReasonLaterPhase marks a planned feature not included in the current release.
	ReasonLaterPhase = "later_phase"
	// ReasonMissing marks unavailable source data or an unverified aircraft limit.
	ReasonMissing = "missing"
	// ReasonStale marks expired reference data or stale weather observations.
	ReasonStale = "stale"
	// ReasonUnknownGroup marks an unrecognized token in a parsed METAR or TAF.
	ReasonUnknownGroup = "unknown_group"
	// ReasonNotYetAvailable marks a station outside opening hours or a forecast beyond current horizon.
	ReasonNotYetAvailable = "not_yet_available"
	// ReasonNotRated marks a reported hazard which no check rates.
	ReasonNotRated = "not_rated"
	// ReasonNotProvided marks an optional input omitted by the user or report format.
	ReasonNotProvided = "not_provided"

	// ReferenceKindReference identifies the active aeronautical reference seed edition.
	ReferenceKindReference = "reference"
	// ReferenceKindProfile identifies a pilot, minima, aircraft type, or registration revision.
	ReferenceKindProfile = "profile"
	// ReferenceKindRules identifies the embedded limits rules document.
	ReferenceKindRules = "rules"

	// ETDRulePlus30m sets the default ETD 30 min after now.
	ETDRulePlus30m = "plus_30m"
	// ETDRulePlus1h sets the default ETD 1 h after now.
	ETDRulePlus1h = "plus_1h"
	// ETDRulePlus2h sets the default ETD 2 h after now.
	ETDRulePlus2h = "plus_2h"

	// ChangedProfilePersonalMinima marks personal minima which differ from those of the latest snapshot.
	ChangedProfilePersonalMinima = "personal_minima"
	// ChangedProfileAircraft marks aircraft data which differs from that of the latest snapshot.
	ChangedProfileAircraft = "aircraft"
	// ChangedProfileReferenceData marks reference data other than that of the latest snapshot.
	ChangedProfileReferenceData = "reference_data"
	// ChangedProfileCruiseSettings marks a route briefing without recorded cruise settings or with other ones than
	// the flight has, or a setting of the flight which the aircraft type no longer has.
	ChangedProfileCruiseSettings = "cruise_settings"

	// ResolutionSourcePreferred indicates the user's preferred aircraft was selected.
	ResolutionSourcePreferred = "preferred"
	// ResolutionSourceLastUsed indicates the most recently used active aircraft was selected.
	ResolutionSourceLastUsed = "last_used"
	// ResolutionSourceNone indicates no active aircraft could be pre-filled.
	ResolutionSourceNone = "none"

	// LastPointAlternate says that the last point of the .gpx file is the alternate.
	LastPointAlternate = "alternate"
	// LastPointDestination says that it is the destination.
	LastPointDestination = "destination"

	// RouteAircraftRequested marks the aircraft which the request names.
	RouteAircraftRequested = "requested"
	// RouteAircraftFile marks the aircraft of the .flightplan file.
	RouteAircraftFile = "flightplan"

	// TASSourceProfile marks a speed of the cruise table.
	TASSourceProfile = "cruise_profile"
	// TASSourceClamped marks the speed of the lowest or highest point of the cruise table.
	TASSourceClamped = "cruise_profile_clamped"
	// TASSourceDefault marks the default cruise speed of the aircraft type.
	TASSourceDefault = "aircraft_cruise_default"

	// an aerodrome this close to a point is the aerodrome of the point.
	aerodromeMatchNM = 0.5
	// an alternate this close to the destination is the destination.
	sameAerodromeNM = 0.1
	// the warning of a setting which was replaced, as the type has lost it.
	lostCruiseSettingMessage = "the aircraft type no longer has a cruise setting of the flight, so its settings " +
		"are changed"
	// maxPerfOptions is the number of cruise settings a flight or an aircraft holds at most.
	maxPerfOptions = 3
	// profiles accept any speed above zero; the times of a much lower one do not fit into a time.Duration.
	minCruiseKt = 10

	// DefaultFetchDeadline is the maximum total time spent fetching weather reports for one briefing evaluation.
	DefaultFetchDeadline = 40 * time.Second
	// DefaultMaxStations is the number of weather stations one briefing uses at most.
	DefaultMaxStations = 20

	// DefaultRefreshWindow is the departure refresh window without one in the configuration.
	DefaultRefreshWindow = departurePhaseMaxLead
	// MaxRefreshWindow is the longest departure refresh window of the configuration.
	MaxRefreshWindow = metarEscalationMaxLead

	// CeilingStateMeasured indicates a numeric cloud ceiling or vertical visibility was resolved.
	CeilingStateMeasured = "measured"
	// CeilingStateNoCeiling indicates clear sky or no BKN/OVC/VV ceiling layer was reported.
	CeilingStateNoCeiling = "no_ceiling"
	// CeilingStateUnreadable indicates a ceiling or cloud group was partially or wholly unreadable.
	CeilingStateUnreadable = "unreadable"
	// CeilingStateUnavailable indicates no ceiling data was available for the evaluation window.
	CeilingStateUnavailable = "unavailable"

	sourceMetar               = "metar"
	sourceTaf                 = "taf"
	sourceReference           = "reference"
	pinRoleTaf                = "taf"
	sourceAircraft            = "aircraft"
	computedAerodromes        = "aerodromes"
	computedDeciding          = "deciding"
	fieldRegistrationID       = "registration_id"
	minRoutePoints            = 2
	itemBetweenAerodromes     = "Weather between the aerodromes"
	seedSourceName            = "seed"
	seedStatusRunning         = "running"
	reasonSeedOutsideValidity = "reference seed outside validity"
	itemSeedDataUnavailable   = "Aerodrome and runway reference data (unavailable)"
	deleteReasonFlight        = "flight_delete"
	statusUnverified          = "unverified"
	reasonWeatherSensorInop   = "present weather sensor inoperative (//)"
	reasonPastDepWindow       = "departure window has already ended"
	fieldTargetAerodrome      = "target_aerodrome"
	fieldETDUTC               = "etd_utc"
	fieldAlternateICAO        = "alternate_icao"
	fieldLastPoint            = "last_point"
	fieldMissingAltitude      = "missing_altitude_ft"
	fieldPerfOptions          = "perf_options"
	fieldETDBeforeMin         = "etd_before_min"
	fieldETDAfterMin          = "etd_after_min"
	minValidETDYear           = 1970
	maxValidETDYear           = 2100
	valCodeInvalidETDWin      = "invalid_etd_window"
	valKeyStationICAO         = "station_icao"
	valKeyRunwayEnds          = "runway_ends"
	valKeyIssuedAt            = "issued_at_utc"
	valKeyStationCategory     = "station_category"
	valKeyViaStation          = "via_station"
	valKeyNextForecastDue     = "next_forecast_due_utc"
	valKeyDepartureRefresh    = "departure_refresh_utc"
	// the closing sentence of a note, for clients which write their own.
	valKeyClosing           = "closing"
	valKeyDistanceNM        = "distance_nm"
	valKeyElevDiffFt        = "elev_diff_ft"
	valKeyConditions        = "conditions"
	valKeyCeilingState      = "ceiling_state"
	valKeyUnit              = "unit"
	valKeyRawValue          = "raw_value"
	valKeyDisplayValue      = "display_value"
	valKeyChosenDesignator  = "chosen_designator"
	valKeyHeadingTrueDeg    = "heading_true_deg"
	valKeyHeadingSource     = "heading_source"
	valKeySteadyTailwind    = "steady_tailwind_kt"
	valKeySteadyTWDisplay   = "steady_tailwind_display_kt"
	valKeyPersonalLimitKt   = "personal_limit_kt"
	valKeyRedLimitKt        = "red_limit_kt"
	cloudCoverBKN           = "BKN"
	cloudCoverOVC           = "OVC"
	cloudBaseDivisor        = 100
	departurePhaseMaxLead   = 2 * time.Hour
	metarEscalationMaxLead  = 3 * time.Hour
	dayOfFlightPhaseMaxLead = 12 * time.Hour
	defaultTafLeadHorizon   = 24 * time.Hour
	longTafValidity         = 12 * time.Hour
	shortTafCycle           = 3 * time.Hour
	longTafCycle            = 6 * time.Hour
	minETDRoundLead         = 15 * time.Minute
	maxFlightTitleLen       = 80
	maxFlightDescriptionLen = 500
	maxETDWindowMinutes     = 1440
	defaultFlightsListLimit = 50
	maxFlightsListLimit     = 200
	defaultJobsListLimit    = 50
	maxJobsListLimit        = 200
	metersPerKilometer      = 1000.0
	minutesPerHour          = 60
	reciprocalHalfCircle    = 180
	reciprocalModRunway     = 36
	reciprocalRunwayShift   = 18
	reciprocalDigitsMinLen  = 2
	endOfDayHour            = 23
	endOfDayMinute          = 59
	endOfDaySecond          = 59
	floatEps                = 1e-12
	estimatedHeadingBandDeg = 7
	sortPriorityRed         = 0
	sortPriorityAmberRed    = 1
	sortPriorityJudgeRed    = 2
	sortPriorityUnknown     = 3
	sortPriorityAmber       = 4
	sortPriorityJudge       = 5
	sortPriorityIncomplete  = 6
	sortPriorityGreen       = 7
	sortPriorityNote        = 8
	dirRankGreen            = 0
	dirRankIncomplete       = 1
	dirRankJudgement        = 2
	dirRankAmber            = 3
	dirRankJudgementRed     = 4
	dirRankAmberRed         = 5
	dirRankUnknown          = 6
	dirRankRed              = 7
	windRankUnknown         = -1
	windRankGreen           = 0
	windRankIncomplete      = 1
	windRankJudgement       = 2
	windRankAmber           = 3
	windRankJudgementRed    = 4
	windRankAmberRed        = 5
	windRankRed             = 6
)

// The words of the notes which also decide their closing sentence or are shared between them.
const (
	wordThunderstorm   = "Thunderstorm"
	wordFreezingPrecip = "Freezing precipitation"
)
