package briefing

import (
	"cmp"
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// WeatherFetcher fetches single-station weather reports concurrently.
type WeatherFetcher interface {
	FetchBatch(ctx context.Context, reqs []weather.FetchRequest) ([]weather.FetchResult, []error)
}

// Direction summarizes a rating and optional sub-type.
type Direction struct {
	// Rating is green, amber, red, purple, or unknown.
	Rating string `json:"rating"`
	// SubType is incomplete, judgement, or nil.
	SubType *string `json:"sub_type,omitempty"`
}

// InputsStatusMissingItem describes one missing, unavailable, stale, or failed weather/reference input.
type InputsStatusMissingItem struct {
	// Subject is the aerodrome or station affected by the gap: its ICAO code, else its coordinates.
	Subject string `json:"subject"`
	// Source is the source kind (metar, taf, reference, or aircraft).
	Source string `json:"source"`
	// SubjectRole is what the aerodrome of Subject is to the flight, nil for a gap of the reference data.
	SubjectRole *string `json:"subject_role,omitempty"`
	// Status is missing, stale, not_yet_available, failed, or not_provided.
	Status string `json:"status"`
	// ExpectedAt is the expected availability timestamp in UTC when known.
	ExpectedAt *time.Time `json:"expected_at,omitempty"`
	// Substitute describes the fallback station used when one covered the gap.
	Substitute *string `json:"substitute,omitempty"`
}

// InputsStatus summarizes active data gaps and planned unchecked items.
type InputsStatus struct {
	// DegradedChecks counts active checks downgraded by missing, stale, unverified, or unknown-group inputs.
	DegradedChecks int `json:"degraded_checks"`
	// MissingInputs lists active input gaps for this briefing.
	MissingInputs []InputsStatusMissingItem `json:"missing_inputs"`
	// LaterPhaseCount counts planned features listed as later_phase in not_checked.
	LaterPhaseCount int `json:"later_phase_count"`
	// Summary is a concise single-line overview of input health and unchecked features.
	Summary string `json:"summary"`
}

// SnapshotInput records one fetched or expected weather input contributing to a briefing snapshot.
type SnapshotInput struct {
	// ID is the unique identifier of this snapshot input row.
	ID uuid.UUID `json:"id"`
	// Source is metar or taf.
	Source string `json:"source"`
	// Subject is the target aerodrome ICAO code.
	Subject string `json:"subject"`
	// SubjectRole is what the aerodrome is to the flight, or nil in snapshots older than the field.
	SubjectRole *string `json:"subject_role"`
	// StationICAO is the reporting weather station ICAO code.
	StationICAO *string `json:"station_icao,omitempty"`
	// StationCategory is own, reference, distant_proxy or distant_pin.
	StationCategory *string `json:"station_category,omitempty"`
	// Status is ok, missing, stale, not_yet_available, failed, or not_provided.
	Status string `json:"status"`
	// IssuedAt is the report issue timestamp in UTC when parsed.
	IssuedAt *time.Time `json:"issued_at,omitempty"`
	// ValidFrom is the report validity start in UTC for TAFs.
	ValidFrom *time.Time `json:"valid_from,omitempty"`
	// ValidTo is the report validity end (TAF) or staleness deadline (METAR) in UTC.
	ValidTo *time.Time `json:"valid_to,omitempty"`
	// FetchedAt is the UTC timestamp when the input was fetched or evaluated.
	FetchedAt time.Time `json:"fetched_at"`
	// ExpectedAt is the expected availability timestamp in UTC when not_yet_available.
	ExpectedAt *time.Time `json:"expected_at,omitempty"`
	// DistanceNM is the great-circle distance from target aerodrome to station in nautical miles.
	DistanceNM *float64 `json:"distance_nm,omitempty"`
	// BearingDeg is the initial bearing from target aerodrome to station in degrees (0..359).
	BearingDeg *int `json:"bearing_deg,omitempty"`
	// ElevDiffFt is station elevation minus aerodrome elevation in feet.
	ElevDiffFt *int `json:"elev_diff_ft,omitempty"`
	// Payload holds the verbatim raw METAR or TAF text when available.
	Payload *string `json:"payload,omitempty"`
	// SameTime holds the further report texts of the issue time of Payload, which a carried report is rated with.
	SameTime []string `json:"same_time,omitempty"`
	// CarriedOver is true for the report of an earlier briefing, used as the request for a newer one failed.
	CarriedOver bool `json:"carried_over,omitempty"`
	// replaced marks the TAF valid now beside a newer one during a run, it is not stored
	replaced bool
	// Held marks the report of an earlier briefing which is listed only as a held rating rests on it. It is no report
	// of this one.
	Held bool `json:"held,omitempty"`
}

// Finding represents one rated safety check or unrated awareness note for an aerodrome.
type Finding struct {
	// ID is the unique identifier of this finding row.
	ID uuid.UUID `json:"id"`
	// Kind is check or note.
	Kind string `json:"kind"`
	// CheckCode identifies the safety check when Kind is check.
	CheckCode *string `json:"check_code,omitempty"`
	// NoteID identifies the awareness note (for example estimated_runway_heading) when Kind is note.
	NoteID *string `json:"note_id,omitempty"`
	// Subject is the evaluated aerodrome ICAO code.
	Subject string `json:"subject"`
	// SubjectRole is quick_check, departure, destination, alternate, or nil in snapshots older than the field.
	SubjectRole *string `json:"subject_role"`
	// Rating is green, amber, red, purple, unknown, or nil for notes.
	Rating *string `json:"rating"`
	// SubType is incomplete, judgement, or nil.
	SubType *string `json:"sub_type,omitempty"`
	// Basis is legal, aircraft, safety, personal, or nil.
	Basis *string `json:"basis,omitempty"`
	// ExceedsRed is true when a gust meets or exceeds a fixed red boundary.
	ExceedsRed bool `json:"exceeds_red"`
	// Reason is a concise single-line explanation with source and limit context.
	Reason string `json:"reason"`
	// Values holds structured raw and display values consumed by detail and instrument views.
	Values map[string]any `json:"values,omitempty"`
	// StaleAt is the earliest staleness deadline among contributing inputs and seed data.
	StaleAt *time.Time `json:"stale_at,omitempty"`
	// InputIDs lists the SnapshotInput IDs that contributed to this finding.
	InputIDs []uuid.UUID `json:"input_ids"`
	// limitedBy names the group which limits a degraded check, for the input summary of the run which made it.
	limitedBy string
}

// NotCheckedItem records an unchecked runtime gap or planned feature.
type NotCheckedItem struct {
	// ID is the unique identifier of this not-checked row.
	ID uuid.UUID `json:"id"`
	// Item is the plain-language label of what was not checked.
	Item string `json:"item"`
	// Subject is the aerodrome of the item, its coordinates without a code, or nil for the whole flight.
	Subject *string `json:"subject"`
	// SubjectRole is what the aerodrome is to the flight, or nil with a nil Subject.
	SubjectRole *string `json:"subject_role"`
	// Reason is later_phase, missing, stale, unknown_group, not_yet_available, not_provided or not_rated.
	Reason string `json:"reason"`
	// ResolvesAt is the expected resolution timestamp in UTC when Reason is not_yet_available.
	ResolvesAt *time.Time `json:"resolves_at,omitempty"`
}

// SnapshotReference records a pinned reference seed, profile revision, or embedded rules hash.
type SnapshotReference struct {
	// ID is the unique identifier of this snapshot reference row.
	ID uuid.UUID `json:"id"`
	// Kind is reference, profile, or rules.
	Kind string `json:"kind"`
	// RefID is the referenced database UUID (seed version or profile revision), or nil for rules.
	RefID *uuid.UUID `json:"ref_id,omitempty"`
	// Label is the human-readable identifier (seed edition, profile key, or rules version).
	Label string `json:"label"`
	// Hash is the SHA-256 content hash of the referenced data.
	Hash string `json:"hash"`
	// Unverified is true when the referenced aircraft revision has not been confirmed.
	Unverified bool `json:"unverified"`
	// Edition is the seed edition identifier when Kind is reference.
	Edition *string `json:"edition,omitempty"`
	// ValidFrom is the inclusive validity start date when Kind is reference.
	ValidFrom *time.Time `json:"valid_from,omitempty"`
	// ValidTo is the inclusive validity end date when Kind is reference.
	ValidTo *time.Time `json:"valid_to,omitempty"`
	// AttributionName is the origin of the reference data as its edition names it now, or nil.
	AttributionName *string `json:"-"`
	// AttributionURL is the official page of that origin, or nil.
	AttributionURL *string `json:"-"`
}

// DataSource is one external source of the data which a briefing used.
type DataSource struct {
	// Kind is sources.KindWeather or sources.KindAerodromes.
	Kind string
	// Name names the source.
	Name string
	// URL is the official page of the source, or nil.
	URL *string
	// Products are metar and taf for the weather reports which were used, empty for other kinds.
	Products []string
	// FetchedAt is the oldest fetch time of the weather reports, or nil for other kinds.
	FetchedAt *time.Time
	// Edition is the cited edition of the reference data, or nil for other kinds.
	Edition *string
}

// SeedInfo supplies active reference seed metadata for evaluation and staleness checks.
type SeedInfo struct {
	// ID is the current reference_version UUID, or nil if no seed is loaded.
	ID *uuid.UUID
	// Enabled reports whether the seed source is enabled in source_manifest.
	Enabled bool
	// Status is the stored source_manifest status string (ok, missing, stale, etc.).
	Status string
	// Edition is the active AIRAC/seed edition identifier.
	Edition string
	// ValidFrom is the inclusive UTC validity start date.
	ValidFrom *time.Time
	// ValidTo is the inclusive UTC validity end date.
	ValidTo *time.Time
	// Hash is the SHA-256 hash of the active reference version.
	Hash string
}

// SeedSourceState captures the observed reference seed manifest snapshot used during evaluation
// so persist-time verification detects genuine concurrent changes without rejecting degraded states.
type SeedSourceState struct {
	// Exists reports whether the seed row existed in reference.source_manifest during evaluation.
	Exists bool
	// Enabled reports whether the seed source was enabled in reference.source_manifest.
	Enabled bool
	// Status is the stored source_manifest status string (ok, stale, failed, running, missing).
	Status string
	// CurrentVersionID is the referenced reference_version UUID, or nil when absent.
	CurrentVersionID *uuid.UUID
	// Hash is the SHA-256 content hash of the active reference version, or nil when absent.
	Hash *string
	// ValidTo is the inclusive UTC validity end date of the active reference version, or nil when absent.
	ValidTo *time.Time
}

// AircraftInput supplies resolved aircraft crosswind limits and revision provenance.
type AircraftInput struct {
	// RegistrationID is the app.registration UUID.
	RegistrationID uuid.UUID
	// Registration is the aircraft tail sign.
	Registration string
	// TypeCode is the aircraft type code.
	TypeCode string
	// TypeName is the aircraft type display name.
	TypeName string
	// TypeRevID is the active aircraft type revision UUID.
	TypeRevID uuid.UUID
	// TypeRevHash is the SHA-256 hash of the active aircraft type revision.
	TypeRevHash string
	// TypeUnverified is true when the active aircraft type revision status is unverified.
	TypeUnverified bool
	// RegRevID is the active registration revision UUID.
	RegRevID uuid.UUID
	// RegRevHash is the SHA-256 hash of the active registration revision.
	RegRevHash string
	// RegUnverified is true when the active registration revision status is unverified.
	RegUnverified bool
	// MaxDemoCrosswindKt is the POH maximum demonstrated crosswind component in knots.
	MaxDemoCrosswindKt float64
	// CruiseDefault is the default cruise speed and fuel flow of the type.
	CruiseDefault profiles.AircraftTypeCruiseDefault
	// CruiseProfiles holds the cruise tables of the type, or nil.
	CruiseProfiles *profiles.AircraftTypeCruiseProfiles
	// TypeID is the app.aircraft_type UUID.
	TypeID uuid.UUID
	// PreferredPerfOptions are the preferred cruise settings of the registration, or nil.
	PreferredPerfOptions *PerfOptions
}

// MinimaInput supplies the pilot's active personal minima revision and thresholds.
type MinimaInput struct {
	// RevID is the personal_minima_revision UUID, or nil when using defaults.
	RevID *uuid.UUID
	// Hash is the revision data hash when RevID is non-nil.
	Hash string
	// Data holds the personal minima weather thresholds.
	Data profiles.PersonalMinimaThresholds
}

// StationReportInput holds fetched and parsed METAR/TAF outcomes for one selected weather station.
type StationReportInput struct {
	// Selected holds the station metadata, distance, bearing, elevation delta, and category.
	Selected weather.SelectedStation
	// MetarFetched indicates whether a METAR fetch was attempted for this station.
	MetarFetched bool
	// MetarFetchedAt is the fetch timestamp in UTC.
	MetarFetchedAt time.Time
	// MetarFetchErr is non-nil when fetching the METAR failed.
	MetarFetchErr error
	// MetarRaw is the raw fetched METAR payload when status was ok.
	MetarRaw string
	// Metar is the parsed latest METAR when available and valid.
	Metar *weather.Metar
	// MetarParseErr is non-nil when parsing the fetched METAR failed.
	MetarParseErr error
	// TafFetched indicates whether a TAF fetch was attempted for this station.
	TafFetched bool
	// TafFetchedAt is the fetch timestamp in UTC.
	TafFetchedAt time.Time
	// TafFetchErr is non-nil when fetching the TAF failed.
	TafFetchErr error
	// TafRaw is the raw fetched TAF payload when status was ok.
	TafRaw string
	// Taf is the parsed TAF when available and valid.
	Taf *weather.Taf
	// TafParseErr is non-nil when parsing the fetched TAF failed.
	TafParseErr error
	// Replaced is the answer for the TAF valid now, asked for while Taf is not valid yet, else nil.
	Replaced *TafReport
	// MetarCarried and TafCarried are true for a report taken from the shown briefing after a failed request.
	MetarCarried, TafCarried bool
	// MetarCarriedPartly and TafCarriedPartly are true when that briefing listed a gap for the report, so that it may
	// hold more than the text which it kept.
	MetarCarriedPartly, TafCarriedPartly bool
}

// TafReport is the fetched and parsed answer of one TAF request.
type TafReport struct {
	// FetchedAt is the fetch timestamp in UTC.
	FetchedAt time.Time
	// FetchErr is non-nil when fetching the TAF failed.
	FetchErr error
	// Raw is the raw fetched TAF payload when status was ok.
	Raw string
	// Taf is the parsed TAF when available and valid.
	Taf *weather.Taf
	// ParseErr is non-nil when parsing the fetched TAF failed.
	ParseErr error
	// Carried is true for a report taken from the shown briefing after a failed request.
	Carried bool
}

// AerodromeEvalInput holds all deterministic evaluation inputs for one target aerodrome.
type AerodromeEvalInput struct {
	// Role is quick_check, departure, destination, or alternate.
	Role string
	// Aerodrome holds the target aerodrome coordinates, elevation, and reporting flags.
	Aerodrome weather.AerodromeRef
	// Runways lists all seed runways for the target aerodrome.
	Runways []crosswind.Runway
	// TargetTime is the ETD, ETA, or alternate ETA in UTC.
	TargetTime time.Time
	// WindowStart is the inclusive start of the evaluation window [W_start, W_end].
	WindowStart time.Time
	// WindowEnd is the exclusive/inclusive end of the evaluation window [W_start, W_end].
	WindowEnd time.Time
	// CoreStart is the start of the core window [C_start, C_end].
	CoreStart time.Time
	// CoreEnd is the end of the core window [C_start, C_end].
	CoreEnd time.Time
	// Name is the name of the aerodrome, or empty.
	Name string
	// OutOfSeed marks an aerodrome without data in the reference seed. Its ICAO holds the coordinates when it has
	// no code.
	OutOfSeed bool
	// NoArrivalTime marks an aerodrome which cannot be rated, as the aircraft gives no time of arrival.
	NoArrivalTime bool
	// SameAsDestination marks an alternate which is the destination and so is not rated again.
	SameAsDestination bool
	// MissingPinnedStations lists user-pinned station ICAOs not found in the active reference seed.
	MissingPinnedStations []string
	// StationsOverLimit lists the selected stations which were not fetched because of EvalInput.StationLimit.
	StationsOverLimit []weather.Station
	// Stations lists the resolved station set and fetched/parsed reports in priority order.
	Stations []StationReportInput
}

// AerodromeRating is one aerodrome of a route briefing with its times and rating.
type AerodromeRating struct {
	// Role is departure, destination, or alternate.
	Role string `json:"role"`
	// Subject is the aerodrome ICAO code, or its coordinates without a code.
	Subject string `json:"subject"`
	// Name is the name of the aerodrome, or nil.
	Name *string `json:"name"`
	// ReferenceData reports whether the aerodrome is in the reference data.
	ReferenceData bool `json:"reference_data"`
	// TimeUTC is the ETD or the arrival time, or nil without an arrival time.
	TimeUTC *time.Time `json:"time_utc"`
	// WindowStart is the start of the rated window, or nil without an arrival time.
	WindowStart *time.Time `json:"window_start"`
	// WindowEnd is the end of the rated window, or nil without an arrival time.
	WindowEnd *time.Time `json:"window_end"`
	// Rating is the direction of the aerodrome.
	Rating Direction `json:"rating"`
}

// DecidingAerodrome names the aerodrome which sets the overall rating.
type DecidingAerodrome struct {
	// Role is departure, destination, or alternate.
	Role string `json:"role"`
	// Subject is the aerodrome ICAO code, or its coordinates without a code.
	Subject string `json:"subject"`
}

// EvalInput supplies all pure deterministic inputs to Evaluate.
type EvalInput struct {
	// NowUTC is the injected evaluation timestamp in UTC.
	NowUTC time.Time
	// FlightKind is FlightKindQuickCheck or FlightKindRoute.
	FlightKind string
	// ETD is the planned departure timestamp in UTC.
	ETD time.Time
	// ETDBeforeMin is the departure/quick-check window lead minutes before ETD.
	ETDBeforeMin int
	// ETDAfterMin is the departure/quick-check window tail minutes after ETD.
	ETDAfterMin int
	// RefreshWindow is the time before ETD from which a briefing of the departure rests on the METAR, 2 h when zero.
	RefreshWindow time.Duration
	// Shown is the briefing which the flight shows, or nil. A failed request holds its ratings.
	Shown *SnapshotDetail
	// PastDepartureWindow marks an evaluation whose departure window has already ended.
	PastDepartureWindow bool
	// StationLimit is the number of stations a briefing uses at most, named in the items of StationsOverLimit.
	StationLimit int
	// TimeDisplay is utc or local.
	TimeDisplay string
	// Seed holds the active reference seed version metadata.
	Seed SeedInfo
	// Minima holds the pilot's active personal minima thresholds and revision metadata.
	Minima MinimaInput
	// Aircraft holds the selected aircraft limits and revision metadata, or nil when omitted.
	Aircraft *AircraftInput
	// Aerodromes lists the evaluated aerodromes in strict flight order.
	Aerodromes []AerodromeEvalInput
	// Rules holds the validated embedded limits configuration.
	Rules *rules.Rules
}

func (in EvalInput) refreshWindow() time.Duration {
	return cmp.Or(in.RefreshWindow, DefaultRefreshWindow)
}

// EvalResult holds the complete deterministic output of a briefing evaluation.
type EvalResult struct {
	// Overall is the overall snapshot direction.
	Overall Direction
	// AutoDirection is the aggregated direction of active automated checks.
	AutoDirection Direction
	// Aerodromes lists the aerodromes of a route in flight order, empty for a quick check.
	Aerodromes []AerodromeRating
	// Deciding names the aerodrome which sets the overall rating of a route, or nil.
	Deciding *DecidingAerodrome
	// InputsStatus summarizes input gaps and planned unchecked items.
	InputsStatus InputsStatus
	// OldestInputAt is the earliest fetched_at across successful weather inputs, or nil.
	OldestInputAt *time.Time
	// Computed holds immutable metadata computed during evaluation.
	Computed map[string]any
	// Inputs lists all recorded weather inputs for the snapshot.
	Inputs []SnapshotInput
	// Findings lists all rated checks and awareness notes in display priority order.
	Findings []Finding
	// NotChecked lists active gaps followed by planned unchecked features.
	NotChecked []NotCheckedItem
	// References lists pinned seed, profile, and rules references.
	References []SnapshotReference
}

// SnapshotDetail is the public representation of one immutable briefing snapshot.
type SnapshotDetail struct {
	// ID is the snapshot UUID.
	ID uuid.UUID
	// CreatedAt is the UTC creation timestamp.
	CreatedAt time.Time
	// Trigger is create, refresh, edit or scheduled.
	Trigger string
	// CheckedInTime is true when the snapshot was evaluated within the refresh window before the current departure
	// time, or later, and no report carried over by it was fetched before that window.
	CheckedInTime bool
	// Overall is the overall snapshot direction.
	Overall Direction
	// AutoDirection is the automated check direction.
	AutoDirection Direction
	// InputsStatus summarizes active gaps and planned unchecked items.
	InputsStatus InputsStatus
	// FlightParams stores the flight parameters active when the snapshot was computed.
	FlightParams map[string]any
	// Computed holds computed evaluation metadata.
	Computed map[string]any
	// OldestInputAt is the earliest successful weather fetch timestamp, or nil.
	OldestInputAt *time.Time
	// Inputs lists the snapshot's weather inputs.
	Inputs []SnapshotInput
	// Findings lists the snapshot's sorted checks and notes.
	Findings []Finding
	// Aerodromes lists the aerodromes of a route, empty for a quick check.
	Aerodromes []AerodromeRating
	// Deciding names the aerodrome which sets the overall rating of a route, or nil.
	Deciding *DecidingAerodrome
	// NotChecked lists the snapshot's unchecked items.
	NotChecked []NotCheckedItem
	// References lists the snapshot's pinned references.
	References []SnapshotReference
	// Sources lists the external sources of the data which the snapshot used.
	Sources []DataSource
}

// SnapshotChangeItem describes one change between the marked snapshot and the latest snapshot.
type SnapshotChangeItem struct {
	// Subject is the aerodrome ICAO or flight scope affected by the change.
	Subject string
	// SubjectRole is what the aerodrome is to the flight, or nil for the flight.
	SubjectRole *string
	// CheckCode is the check identifier when a check rating changed, or nil for flight params.
	CheckCode *string
	// Label is a human-readable description of what changed.
	Label string
	// From is the previous state or value.
	From string
	// To is the current state or value.
	To string
}

// RouteEnd is the departure or destination of a route flight.
type RouteEnd struct {
	// ICAO is the code of the aerodrome, or nil.
	ICAO *string
	// Name is the name, or nil.
	Name *string
	// Lat is the latitude.
	Lat float64
	// Lon is the longitude.
	Lon float64
}

// FlightSummary holds summary fields for listing flights.
type FlightSummary struct {
	// ID is the flight UUID.
	ID uuid.UUID
	// Title is the flight display title.
	Title *string
	// RouteID is the associated route UUID for route flights, or nil for quick checks.
	RouteID *uuid.UUID
	// TargetAerodrome is the target aerodrome ICAO for quick checks.
	TargetAerodrome *string
	// Departure is where a route flight starts, or nil for quick checks.
	Departure *RouteEnd
	// Destination is where a route flight ends, or nil for quick checks.
	Destination *RouteEnd
	// ETDUTC is the planned departure timestamp in UTC.
	ETDUTC time.Time
	// ETDBeforeMin is the per-flight window minutes before ETD, if overridden.
	ETDBeforeMin *int
	// ETDAfterMin is the per-flight window minutes after ETD, if overridden.
	ETDAfterMin *int
	// AlternateICAO is the optional alternate aerodrome ICAO code.
	AlternateICAO *string
	// RegistrationID is the selected aircraft registration UUID, or nil.
	RegistrationID *uuid.UUID
	// Registration is the tail sign label of the selected registration, if any.
	Registration *string
	// Keep marks a flight retained beyond automatic expiry.
	Keep bool
	// KeepUntil is the optional retention deadline in UTC.
	KeepUntil *time.Time
	// BriefedSnapshotID is the UUID of the snapshot marked as briefed, or nil.
	BriefedSnapshotID *uuid.UUID
	// BriefedAt is the UTC timestamp when the flight was marked as briefed, or nil.
	BriefedAt *time.Time
	// CreatedAt is the flight creation timestamp in UTC.
	CreatedAt time.Time
	// UpdatedAt is the last flight update timestamp in UTC.
	UpdatedAt time.Time
	// LatestSnapshotID is the UUID of the latest briefing snapshot, if any.
	LatestSnapshotID *uuid.UUID
	// LatestSnapshotCreatedAt is the creation timestamp of the latest snapshot, if any.
	LatestSnapshotCreatedAt *time.Time
	// Overall is the latest snapshot's overall direction, if any.
	Overall *Direction
	// AutoDirection is the latest snapshot's automated check direction, if any.
	AutoDirection *Direction
	// OldestInputAt is the latest snapshot's oldest successful weather fetch time, if any.
	OldestInputAt *time.Time
	// EarliestGreenStaleAt is the earliest staleness deadline among green check findings in the latest snapshot.
	EarliestGreenStaleAt *time.Time
	// EarliestStaleAt is the earliest staleness deadline among the weather checks of the latest snapshot, nil without
	// one.
	EarliestStaleAt *time.Time
	// CheckedInTime is true when the latest snapshot was evaluated within the refresh window before the current
	// departure time, or later, and no report carried over by it was fetched before that window.
	CheckedInTime bool
	// HasExceedsRed is true when any finding in the latest snapshot sets exceeds_red.
	HasExceedsRed bool
	// Job is the newest briefing job of the flight in any state, or nil.
	Job *Job
	// Sequence rises with every change of the flight's jobs and snapshots, 0 before the first one.
	Sequence int64
	// VersionFloor is the highest version number of the snapshots which a change has hidden, 0 without one.
	VersionFloor int
	// Refreshing is true while a flight with a snapshot has an active job.
	Refreshing bool
	// RefreshFailed is true while a flight with a snapshot waits for a success after a failed or expired job.
	RefreshFailed bool
	// RefreshFailure is the run behind RefreshFailed, nil without one.
	RefreshFailure *RefreshFailure
	// ChangedProfiles names the profiles and reference data changed since the latest snapshot, empty without a
	// change or snapshot.
	ChangedProfiles []string
}

// FlightDetail holds a flight together with its latest snapshot and change-since-mark diff.
type FlightDetail struct {
	// Route is the stored route with still air times of the current aircraft data, or nil for quick checks.
	Route *RoutePreview
	// Flight holds the flight metadata fields.
	Flight FlightSummary
	// LatestSnapshot holds the latest briefing snapshot, or nil if none exists.
	LatestSnapshot *SnapshotDetail
	// ChangeSinceMark lists differences between the marked snapshot and the latest snapshot.
	ChangeSinceMark []SnapshotChangeItem
	// Description is the free text of the pilot, or nil.
	Description *string
}

// UpdateFlightParams changes a flight. A nil field keeps its value; an empty text brings back the automatic title,
// removes the description or means no alternate.
type UpdateFlightParams struct {
	// Title is the new title.
	Title *string
	// Description is the new free text of the pilot.
	Description *string
	// ETDUTC is the new departure time.
	ETDUTC *time.Time
	// SetRegistration is true when the aircraft is given.
	SetRegistration bool
	// RegistrationID is the new aircraft, nil for none. It counts only with SetRegistration.
	RegistrationID *uuid.UUID
	// AlternateICAO is the code of the new alternate of a route flight.
	AlternateICAO *string
	// SetPerfOptions is true when the cruise settings are given.
	SetPerfOptions bool
	// PerfOptions are the new cruise settings of a route flight, nil for those of the aircraft. It counts only with
	// SetPerfOptions.
	PerfOptions *PerfOptions
}

// QuickCheckDefaults holds pre-filled values for the Quick Check creation form.
type QuickCheckDefaults struct {
	// ETDUTC is the suggested departure timestamp in UTC.
	ETDUTC time.Time
	// ETDBeforeMin is the effective default minutes before ETD.
	ETDBeforeMin int
	// ETDAfterMin is the effective default minutes after ETD.
	ETDAfterMin int
	// RecentAerodromes lists up to 5 recent target aerodrome ICAOs (or home base when empty).
	RecentAerodromes []string
	// HomeBase is the pilot's configured home base ICAO, if set.
	HomeBase *string
	// ResolvedRegistrationID is the pre-filled active aircraft registration UUID, if any.
	ResolvedRegistrationID *uuid.UUID
	// ResolutionSource is preferred, last_used, or none.
	ResolutionSource string
	// PreferredRegistrationID is the user's starred registration UUID, if set.
	PreferredRegistrationID *uuid.UUID
	// PreferredInactive is true when the starred registration is currently inactive.
	PreferredInactive bool
}

// CreateQuickCheckParams carries validated request parameters for creating a quick-check flight.
type CreateQuickCheckParams struct {
	// TargetAerodrome is the 4-letter ICAO code of the target aerodrome.
	TargetAerodrome string
	// ETDUTC is the planned departure timestamp in UTC.
	ETDUTC time.Time
	// ETDBeforeMin optionally overrides the default minutes before ETD.
	ETDBeforeMin *int
	// ETDAfterMin optionally overrides the default minutes after ETD.
	ETDAfterMin *int
	// RegistrationID optionally selects an active aircraft registration.
	RegistrationID *uuid.UUID
	// AlternateICAO must be nil or empty, as only a route has an alternate.
	AlternateICAO *string
	// LastPoint must be nil, as only a route has points.
	LastPoint *string
	// MissingAltitudeFt must be nil, as only a route has legs.
	MissingAltitudeFt *int
	// Title optionally overrides the default quick-check title.
	Title *string
	// Description is an optional free text of the pilot.
	Description *string
	// PerfOptions must be nil or an empty selection, with empty options and default, as only a route has cruise
	// settings.
	PerfOptions *PerfOptions
}
