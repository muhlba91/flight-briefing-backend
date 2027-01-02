package weather

import (
	"slices"
	"strings"
	"time"
)

// Wind holds normalized surface wind parameters and raw reported speed unit.
type Wind struct {
	// DirectionDeg is the wind direction in degrees true, or nil for calm, VRB, or unknown direction.
	DirectionDeg *int `json:"direction_deg,omitempty"`
	// IsVariable is true when wind direction is reported as VRB or unknown (///).
	IsVariable bool `json:"is_variable"`
	// DirectionUnknown is true when wind direction is reported as slashes (///).
	DirectionUnknown bool `json:"direction_unknown,omitempty"`
	// IsCalm is true when wind is reported as calm (00000KT).
	IsCalm bool `json:"is_calm"`
	// VarFromDeg is the clockwise start direction for dddVddd variable direction groups.
	VarFromDeg *int `json:"var_from_deg,omitempty"`
	// VarToDeg is the clockwise end direction for dddVddd variable direction groups.
	VarToDeg *int `json:"var_to_deg,omitempty"`
	// ExtraVarRanges holds additional dddVddd clockwise variable arcs when repeated variable-wind groups occur.
	ExtraVarRanges [][2]int `json:"extra_var_ranges,omitempty"`
	// SpeedKt is the sustained wind speed converted to knots, or nil when missing (///// or //).
	SpeedKt *float64 `json:"speed_kt,omitempty"`
	// SpeedUnknown is true when sustained wind speed is reported as slashes (// or /////).
	SpeedUnknown bool `json:"speed_unknown,omitempty"`
	// GustKt is the gust speed converted to knots when reported.
	GustKt *float64 `json:"gust_kt,omitempty"`
	// RawSpeed is the numeric wind speed in RawUnit.
	RawSpeed *float64 `json:"raw_speed,omitempty"`
	// RawGust is the numeric gust speed in RawUnit.
	RawGust *float64 `json:"raw_gust,omitempty"`
	// RawUnit is the original reported unit ("KT", "MPS", or "KMH").
	RawUnit string `json:"raw_unit,omitempty"`
	// ConflictingWinds stores each individual wind reading when contradictory repeated wind groups occur.
	ConflictingWinds []Wind `json:"conflicting_winds,omitempty"`
}

// Phenomenon represents one parsed present-weather token.
type Phenomenon struct {
	// Raw is the original present-weather token.
	Raw string `json:"raw"`
	// Intensity is "-", "+", "VC", or empty for moderate.
	Intensity string `json:"intensity,omitempty"`
	// Descriptors holds parsed ICAO descriptors (MI, PR, BC, DR, BL, SH, TS, FZ).
	Descriptors []string `json:"descriptors,omitempty"`
	// Precipitation holds parsed precipitation codes (DZ, RA, SN, SG, IC, PL, GR, GS, UP).
	Precipitation []string `json:"precipitation,omitempty"`
	// Obscuration holds parsed obscuration codes (BR, FG, FU, VA, DU, SA, HZ, PY).
	Obscuration []string `json:"obscuration,omitempty"`
	// Other holds parsed other phenomena codes (PO, SQ, FC, SS, DS).
	Other []string `json:"other,omitempty"`
}

// CloudLayer represents one parsed cloud or vertical visibility layer.
type CloudLayer struct {
	// Cover is FEW, SCT, BKN, OVC, VV, SKC, CLR, NSC, NCD, or ///.
	Cover string `json:"cover"`
	// BaseFtAGL is the cloud base or vertical visibility in feet AGL, or nil when /// or clear.
	BaseFtAGL *int `json:"base_ft_agl,omitempty"`
	// ConvectiveType is "CB", "TCU", or empty.
	ConvectiveType string `json:"convective_type,omitempty"`
}

// RVR holds a parsed runway visual range token (kept separate from prevailing visibility).
type RVR struct {
	// Raw is the verbatim RVR token.
	Raw string `json:"raw"`
	// Runway is the runway designator (for example "29" or "16L").
	Runway string `json:"runway"`
	// Value is the formatted range portion after the slash.
	Value string `json:"value"`
}

// Elements holds normalized meteorological conditions for a METAR observation or TAF group.
type Elements struct {
	// Wind is the parsed surface wind, or nil if absent/inherited.
	Wind *Wind `json:"wind,omitempty"`
	// VisibilityM is the prevailing visibility in meters (minimum across directional groups).
	VisibilityM *int `json:"visibility_m,omitempty"`
	// VisibilityUnknown is true when visibility is reported as ////.
	VisibilityUnknown bool `json:"visibility_unknown"`
	// UnreadableVisibility is the visibility group which could not be read, empty when none was given.
	UnreadableVisibility string `json:"unreadable_visibility,omitempty"`
	// Is10KmPlus is true when visibility is 9999, CAVOK, or P6SM+.
	Is10KmPlus bool `json:"is_10km_plus"`
	// CAVOK is true when CAVOK is reported without contradicting elements.
	CAVOK bool `json:"cavok"`
	// NSW is true when NSW (no significant weather) is reported.
	NSW bool `json:"nsw"`
	// WeatherUnknown is true when present weather is reported as "//" (inoperative AUTO sensor).
	WeatherUnknown bool `json:"weather_unknown"`
	// Weather holds all parsed present-weather tokens.
	Weather []Phenomenon `json:"weather,omitempty"`
	// HasTS is true when active thunderstorm (non-VC TS) is present.
	HasTS bool `json:"has_ts"`
	// HasVCTS is true when vicinity thunderstorm (VCTS) is present.
	HasVCTS bool `json:"has_vcts"`
	// HasFreezingPrecip is true when freezing precipitation (FZRA, FZDZ, FZUP) is present.
	HasFreezingPrecip bool `json:"has_fzra_fzdz"`
	// HasFG is true when fog (FG) is present.
	HasFG bool `json:"has_fg"`
	// HasBR is true when mist (BR) is present.
	HasBR bool `json:"has_br"`
	// Clouds holds all parsed cloud layers.
	Clouds []CloudLayer `json:"clouds,omitempty"`
	// VerticalVisibilityFt is the vertical visibility in feet AGL when VVnnn is reported.
	VerticalVisibilityFt *int `json:"vertical_visibility_ft,omitempty"`
	// CeilingFtAGL is the lowest BKN, OVC, or VV height in feet AGL.
	CeilingFtAGL *int `json:"ceiling_ft_agl,omitempty"`
	// CeilingUnknown is true when VV///, BKN///, OVC///, ///nnn, or missing sky slashes are reported.
	CeilingUnknown bool `json:"ceiling_unknown"`
	// UnreadableCeiling is the last cloud group which could not be read in full, empty when none was given.
	UnreadableCeiling string `json:"unreadable_ceiling,omitempty"`
	// HasCB is true when any cloud layer carries CB.
	HasCB bool `json:"has_cb"`
	// HasTCU is true when any cloud layer carries TCU.
	HasTCU bool `json:"has_tcu"`
	// WindShear holds parsed wind shear tokens.
	WindShear []string `json:"wind_shear,omitempty"`
	// ClearClouds records whether an explicit sky-clear token (SKC/CLR/NSC/NCD) was given.
	ClearClouds bool `json:"clear_clouds,omitempty"`
}

// MetarTrend holds a parsed METAR trend forecast (NOSIG, BECMG, or TEMPO).
type MetarTrend struct {
	// Kind is NOSIG, BECMG, or TEMPO.
	Kind string `json:"kind"`
	// TimeTokens holds FM, TL, or AT trend time qualifiers.
	TimeTokens []string `json:"time_tokens,omitempty"`
	// ValidFromUTC is the resolved start of the trend interval in UTC (zero for NOSIG).
	ValidFromUTC time.Time `json:"valid_from_utc,omitempty"`
	// ValidToUTC is the resolved end of the trend interval in UTC (zero for NOSIG).
	ValidToUTC time.Time `json:"valid_to_utc,omitempty"`
	// HasExplicitTL is true when a valid TLhhmm end qualifier was specified.
	HasExplicitTL bool `json:"has_explicit_tl,omitempty"`
	// Elements holds weather elements specified in the trend.
	Elements Elements `json:"elements"`
	// HasWind reports whether wind was explicitly set in this trend.
	HasWind bool `json:"has_wind,omitempty"`
	// HasVisibility reports whether visibility or CAVOK was explicitly set in this trend.
	HasVisibility bool `json:"has_visibility,omitempty"`
	// HasWeather reports whether weather phenomena, NSW, or CAVOK was explicitly set in this trend.
	HasWeather bool `json:"has_weather,omitempty"`
	// HasClouds reports whether clouds, sky clear, or CAVOK was explicitly set in this trend.
	HasClouds bool `json:"has_clouds,omitempty"`
}

// Metar holds a strictly parsed METAR or SPECI observation.
type Metar struct {
	// RawText is the original report text without trailing '='.
	RawText string `json:"raw_text"`
	// RawRemarks holds the RMK section verbatim, excluded from token coverage checks.
	RawRemarks string `json:"raw_remarks,omitempty"`
	// ReportKind is "METAR" or "SPECI".
	ReportKind string `json:"report_kind"`
	// StationICAO is the four-character reporting station ICAO code.
	StationICAO string `json:"station_icao"`
	// Modifiers holds report modifiers (AUTO, COR, AMD).
	Modifiers []string `json:"modifiers,omitempty"`
	// IsNil is true when the report contains NIL.
	IsNil bool `json:"is_nil"`
	// IsCanceled is true when the report contains CNL.
	IsCanceled bool `json:"is_canceled"`
	// IssuedAtUTC is the resolved UTC observation timestamp.
	IssuedAtUTC time.Time `json:"issued_at_utc"`
	// Elements holds the normalized meteorological elements.
	Elements Elements `json:"elements"`
	// RVR holds parsed runway visual range tokens.
	RVR []RVR `json:"rvr,omitempty"`
	// RunwayStates holds parsed runway state group tokens.
	RunwayStates []string `json:"runway_states,omitempty"`
	// RecentWeather holds parsed RE* recent weather tokens.
	RecentWeather []string `json:"recent_weather,omitempty"`
	// TempC is the air temperature in degrees Celsius, or nil when missing.
	TempC *float64 `json:"temp_c,omitempty"`
	// DewpointC is the dew-point temperature in degrees Celsius, or nil when missing.
	DewpointC *float64 `json:"dewpoint_c,omitempty"`
	// SpreadC is TempC - DewpointC when both are present.
	SpreadC *float64 `json:"spread_c,omitempty"`
	// QNHHPa is the altimeter setting normalized to hectopascals, or nil when Q//// / A////.
	QNHHPa *float64 `json:"qnh_hpa,omitempty"`
	// RawAltimeterUnit is "hPa" (Q) or "inHg" (A) when an altimeter group was parsed.
	RawAltimeterUnit string `json:"raw_altimeter_unit,omitempty"`
	// Trends holds parsed METAR trend forecasts.
	Trends []MetarTrend `json:"trends,omitempty"`
	// UnrecognizedTokens lists every pre-RMK token or conflict diagnostic that failed token coverage.
	UnrecognizedTokens []string `json:"unrecognized_tokens,omitempty"`
	// SkippedUnparseableLines lists non-empty lines that failed to parse in a multi-line payload.
	SkippedUnparseableLines []string `json:"skipped_unparseable_lines,omitempty"`
	// SkippedFutureLines lists lines of a multi-line payload issued more than MaxIssueLead in the future.
	SkippedFutureLines []string `json:"skipped_future_lines,omitempty"`
	// SameTime lists the other lines of a payload which have the issue time of this one, differ from it and
	// neither replace it nor are replaced by it, so that which of them holds is unknown.
	SameTime []*Metar `json:"same_time,omitempty"`
}

// TemperatureExtreme holds a parsed TAF TX (max) or TN (min) forecast temperature group.
type TemperatureExtreme struct {
	// Kind is "TX" or "TN".
	Kind string `json:"kind"`
	// TempC is the forecast temperature in degrees Celsius.
	TempC int `json:"temp_c"`
	// ValidAtUTC is the resolved UTC timestamp of the extreme.
	ValidAtUTC time.Time `json:"valid_at_utc"`
	// Raw is the verbatim token.
	Raw string `json:"raw"`
}

// TafGroup holds one parsed BASE, FM, BECMG, TEMPO, or PROB group inside a TAF.
type TafGroup struct {
	// Kind is BASE, FM, BECMG, TEMPO, PROB30, PROB40, PROB30 TEMPO, or PROB40 TEMPO.
	Kind string `json:"kind"`
	// RawHeader is the original change group header (for example "FM181500" or "TEMPO 1813/1818").
	RawHeader string `json:"raw_header,omitempty"`
	// ValidFromUTC is the start of the group validity interval in UTC.
	ValidFromUTC time.Time `json:"valid_from_utc"`
	// ValidToUTC is the end of the group validity interval in UTC (zero for FM until timeline resolution).
	ValidToUTC time.Time `json:"valid_to_utc"`
	// OutOfValidity is true when this change group falls outside the parent TAF validity window.
	OutOfValidity bool `json:"out_of_validity,omitempty"`
	// Elements holds the meteorological elements specified in this group.
	Elements Elements `json:"elements"`
	// HasWind reports whether wind was explicitly set in this group.
	HasWind bool `json:"has_wind,omitempty"`
	// HasVisibility reports whether visibility or CAVOK was explicitly set in this group.
	HasVisibility bool `json:"has_visibility,omitempty"`
	// HasWeather reports whether weather phenomena, NSW, or CAVOK was explicitly set in this group.
	HasWeather bool `json:"has_weather,omitempty"`
	// HasClouds reports whether clouds, sky clear, or CAVOK was explicitly set in this group.
	HasClouds bool `json:"has_clouds,omitempty"`
}

// Taf holds a strictly parsed Terminal Aerodrome Forecast.
type Taf struct {
	// RawText is the continuation-rejoined report text without trailing '='.
	RawText string `json:"raw_text"`
	// ReportKind is always "TAF".
	ReportKind string `json:"report_kind"`
	// StationICAO is the four-character reporting station ICAO code.
	StationICAO string `json:"station_icao"`
	// Modifiers holds report modifiers (AMD, COR).
	Modifiers []string `json:"modifiers,omitempty"`
	// IsNil is true when the TAF contains NIL.
	IsNil bool `json:"is_nil"`
	// IsCanceled is true when the TAF contains CNL.
	IsCanceled bool `json:"is_canceled"`
	// IssuedAtUTC is the resolved UTC issue timestamp.
	IssuedAtUTC time.Time `json:"issued_at_utc"`
	// ValidFromUTC is the start of the TAF validity window in UTC.
	ValidFromUTC time.Time `json:"valid_from_utc"`
	// ValidToUTC is the end of the TAF validity window in UTC.
	ValidToUTC time.Time `json:"valid_to_utc"`
	// Groups holds the BASE group followed by all change groups in report order.
	Groups []TafGroup `json:"groups,omitempty"`
	// Temperatures holds parsed TX and TN forecast temperature groups.
	Temperatures []TemperatureExtreme `json:"temperatures,omitempty"`
	// UnrecognizedTokens lists every token or diagnostic that failed strict TAF grammar coverage.
	UnrecognizedTokens []string `json:"unrecognized_tokens,omitempty"`
	// HasCorruptGroup is true when a malformed change group keyword or orphaned validity span occurred.
	HasCorruptGroup bool `json:"has_corrupt_group,omitempty"`
	// HasOutOfValidityGroup is true when any change group falls outside [ValidFromUTC, ValidToUTC].
	HasOutOfValidityGroup bool `json:"has_out_of_validity_group,omitempty"`
	// SkippedUnparseableLines lists the reports of a payload of several which failed to parse.
	SkippedUnparseableLines []string `json:"skipped_unparseable_lines,omitempty"`
	// SkippedFutureLines lists the other reports of a payload issued more than MaxIssueLead in the future.
	SkippedFutureLines []string `json:"skipped_future_lines,omitempty"`
	// SkippedUndatedLines lists the other reports of a payload without an issue time, which cannot be ordered.
	SkippedUndatedLines []string `json:"skipped_undated_lines,omitempty"`
	// SameTime lists the other reports of a payload which have the issue time of this one, or none as this one, differ
	// from it and neither replace it nor are replaced by it, so that which of them holds is unknown.
	SameTime []*Taf `json:"same_time,omitempty"`
	// CutShort is set when a newer TAF ends this one early, so that a BECMG in transition does not settle at its end.
	CutShort bool `json:"cut_short,omitempty"`
}

// DateProblem says why the validity dates of the TAF cannot be trusted at nowUTC, as words which follow "TAF", or
// is empty. Such a TAF never rates green and does not cover a flight window.
// nowUTC: Current UTC time.
func (t *Taf) DateProblem(nowUTC time.Time) string {
	switch {
	case t.IssuedAtUTC.IsZero():
		return "has no issue time, so its validity dates cannot be confirmed"
	case t.ValidFromUTC.Sub(t.IssuedAtUTC) > MaxTafValidityLead:
		return "validity starts more than 24 h after its issue time"
	case t.ValidFromUTC.Sub(nowUTC) > MaxTafValidityLead:
		return "validity starts more than 24 h from now"
	default:
		return ""
	}
}

// TafSegment represents one resolved interval on the prevailing TAF timeline.
type TafSegment struct {
	// Kind is BASE, FM, BECMG_TRANSITION, or BECMG.
	Kind string
	// StartUTC is the inclusive segment start timestamp in UTC.
	StartUTC time.Time
	// EndUTC is the exclusive segment end timestamp in UTC.
	EndUTC time.Time
	// OutOfValidity is true when the segment comes from a change group outside TAF validity.
	OutOfValidity bool
	// SettledOverlapsCore is true when a settled BECMG segment follows and overlaps the core window, or when a
	// BECMG_TRANSITION ends with the TAF and the core window goes on. Only the rating of a BECMG_TRANSITION reads it.
	SettledOverlapsCore bool
	// Before holds the state prior to a BECMG transition (populated for BECMG_TRANSITION).
	Before *Elements
	// Elements holds the prevailing (or post-BECMG settled) weather elements.
	Elements Elements
}

// TafThresholds configures explicit fixed red and personal green minima used when rating TAF checks.
type TafThresholds struct {
	// CeilingRedFt is the fixed legal/safety red ceiling threshold in feet AAL (must be > 0).
	CeilingRedFt int
	// VisibilityRedM is the fixed legal VFR red visibility threshold in meters (must be > 0).
	VisibilityRedM int
	// CeilingGreenMinFt is the personal green ceiling threshold in feet AAL (must be >= 0).
	CeilingGreenMinFt int
	// VisibilityGreenMinM is the personal green visibility threshold in meters (must be >= 0).
	VisibilityGreenMinM int
}

// TafEvalInput holds deterministic parameters for evaluating a TAF over a target window.
type TafEvalInput struct {
	// Taf is the parsed TAF to evaluate.
	Taf *Taf
	// TargetTimeUTC is the ETD or ETA timestamp in UTC.
	TargetTimeUTC time.Time
	// WindowStartUTC is the start of the full evaluation window [W_start, W_end].
	WindowStartUTC time.Time
	// WindowEndUTC is the end of the full evaluation window [W_start, W_end].
	WindowEndUTC time.Time
	// CoreStartUTC is the start of the core window [C_start, C_end].
	CoreStartUTC time.Time
	// CoreEndUTC is the end of the core window [C_start, C_end].
	CoreEndUTC time.Time
	// StationElevFt is the reporting station elevation in feet.
	StationElevFt int
	// FieldElevFt is the target aerodrome elevation in feet.
	FieldElevFt int
	// IsOwnStation is true when the TAF comes from the target aerodrome itself.
	IsOwnStation bool
	// Thresholds holds required fixed red and personal green minima sourced from rules and user profile.
	Thresholds TafThresholds
	// FullBecmg rates a BECMG in transition with its new values in full.
	FullBecmg bool
}

// CheckRating holds the evaluated rating, basis, callout, and values for one weather check.
type CheckRating struct {
	// Rating is green, amber, red, purple, or unknown.
	Rating string
	// SubType is SubTypeIncomplete or empty.
	SubType string
	// Basis is legal, aircraft, safety, personal, or empty.
	Basis string
	// Callout carries transition or probability annotations (for example "BECMG in transition").
	Callout string
	// SourceGroup is the TAF group kind that produced this rating.
	SourceGroup string
	// Period names the TAF group and its hours, empty for the base forecast and for a METAR.
	Period string
	// UnreadableGroup is the group which left the value unknown, empty when none was given.
	UnreadableGroup string
	// RawBaseAtStationFt stores the unadjusted station cloud base for ceiling checks.
	RawBaseAtStationFt *int
	// AdjustedCeilingFt stores the field-adjusted ceiling for ceiling checks.
	AdjustedCeilingFt *int
	// CeilingUnknown is true when cloud cover or height was unreadable or omitted in a prevailing group.
	CeilingUnknown bool
	// OutsideValidityCapped is true when a green check was capped to purple incomplete solely
	// because the evaluation window extended outside TAF validity or overlapped an out-of-validity group.
	OutsideValidityCapped bool
	// VisibilityM stores the governing visibility in meters for visibility checks.
	VisibilityM *int
}

// TafEvalResult holds the matched TAF segments, change groups, coverage flag, and check ratings.
type TafEvalResult struct {
	// OutsideValidity is true when [WindowStartUTC, WindowEndUTC] extends outside [Taf.ValidFromUTC, Taf.ValidToUTC].
	OutsideValidity bool
	// PrevailingSegments lists all prevailing timeline segments overlapping the evaluation window.
	PrevailingSegments []TafSegment
	// OverlappingChangeGroups lists all TEMPO and PROB groups overlapping the evaluation window.
	OverlappingChangeGroups []TafGroup
	// Ceiling holds the evaluated ceiling check rating.
	Ceiling CheckRating
	// Visibility holds the evaluated visibility check rating.
	Visibility CheckRating
	// Thunderstorm holds the evaluated thunderstorm check rating.
	Thunderstorm CheckRating
	// FreezingPrecip holds the evaluated freezing precipitation check rating.
	FreezingPrecip CheckRating
}

// MetarTrendWind represents one wind reading contributed by an overlapping METAR trend.
type MetarTrendWind struct {
	// TrendKind is TEMPO or BECMG.
	TrendKind string
	// InCore is true when the trend overlaps the core evaluation window (or is a settled BECMG).
	InCore bool
	// InTransition is true when a BECMG trend only overlaps during its transition before settling.
	InTransition bool
	// Wind is one individual surface wind reading from the trend.
	Wind Wind
}

// MetarEvalInput holds deterministic parameters for evaluating a METAR and its trends over a target window.
type MetarEvalInput struct {
	// Metar is the parsed METAR or SPECI observation to evaluate.
	Metar *Metar
	// WindowStartUTC is the start of the full evaluation window [W_start, W_end].
	WindowStartUTC time.Time
	// WindowEndUTC is the end of the full evaluation window [W_start, W_end].
	WindowEndUTC time.Time
	// CoreStartUTC is the start of the core window [C_start, C_end].
	CoreStartUTC time.Time
	// CoreEndUTC is the end of the core window [C_start, C_end].
	CoreEndUTC time.Time
	// StationElevFt is the reporting station elevation in feet.
	StationElevFt int
	// FieldElevFt is the target aerodrome elevation in feet.
	FieldElevFt int
	// IsOwnStation is true when the METAR comes from the target aerodrome itself.
	IsOwnStation bool
	// Thresholds holds required fixed red and personal green minima sourced from rules and user profile.
	Thresholds TafThresholds
	// TrendsAfterWindow rates only the trends, not the observation, and a BECMG with its new values in full.
	TrendsAfterWindow bool
}

// MetarEvalResult holds combined base-plus-trend check ratings and overlapping trend details.
type MetarEvalResult struct {
	// OverlappingTrends lists all TEMPO and BECMG trends overlapping the evaluation window.
	OverlappingTrends []MetarTrend
	// TrendWinds lists every individual wind reading from overlapping trends for crosswind evaluation.
	TrendWinds []MetarTrendWind
	// Ceiling holds the worst evaluated ceiling rating across base METAR and overlapping trends.
	Ceiling CheckRating
	// Visibility holds the worst evaluated visibility rating across base METAR and overlapping trends.
	Visibility CheckRating
	// Thunderstorm holds the worst evaluated thunderstorm rating across base METAR and overlapping trends.
	Thunderstorm CheckRating
	// FreezingPrecip holds the worst evaluated freezing precipitation rating across base METAR and overlapping trends.
	FreezingPrecip CheckRating
}

// AerodromeRef supplies target aerodrome coordinates and metadata for station selection.
type AerodromeRef struct {
	// ICAO is the four-character aerodrome ICAO code.
	ICAO string
	// Lat is the WGS-84 latitude in decimal degrees.
	Lat float64
	// Lon is the WGS-84 longitude in decimal degrees.
	Lon float64
	// ElevationFt is the aerodrome elevation in feet.
	ElevationFt int
	// OwnMetar indicates whether the aerodrome publishes its own METAR.
	OwnMetar bool
	// OwnTaf indicates whether the aerodrome publishes its own TAF.
	OwnTaf bool
}

// MetarHours describes a station's scheduled METAR reporting window.
type MetarHours struct {
	// WinterUTC is the CET schedule ("H24", "08:00-ECET", or "07:00-17:00").
	WinterUTC string `json:"winter_utc" yaml:"winter_utc"`
	// SummerUTC is the optional CEST schedule ("07:00-ECET", etc.); falls back to WinterUTC if empty.
	SummerUTC string `json:"summer_utc,omitempty" yaml:"summer_utc,omitempty"`
	// IntervalMin is the scheduled METAR publication interval in minutes.
	IntervalMin int `json:"interval_min" yaml:"interval_min"`
}

// TafHours lists the times a station issues its routine TAFs.
type TafHours struct {
	// IssueUTC are the issue times of the whole year, or of winter when there are summer times.
	IssueUTC []TafIssue `json:"issue_utc,omitempty" yaml:"issue_utc,omitempty"`
	// IssueSummerUTC are the optional CEST issue times.
	IssueSummerUTC []TafIssue `json:"issue_summer_utc,omitempty" yaml:"issue_summer_utc,omitempty"`
}

// StationHours wraps reporting schedules for a station.
type StationHours struct {
	// Metar holds the METAR operating schedule.
	Metar *MetarHours `json:"metar,omitempty" yaml:"metar,omitempty"`
	// Taf holds the TAF issue times.
	Taf *TafHours `json:"taf,omitempty" yaml:"taf,omitempty"`
}

// Station describes a weather reporting station from the reference catalog.
type Station struct {
	// ICAO is the four-character station ICAO code.
	ICAO string
	// Name is the station display name.
	Name string
	// Country is the ISO 3166-1 alpha-2 code, whose public holidays apply to the issue times.
	Country string
	// Lat is the WGS-84 latitude in decimal degrees.
	Lat float64
	// Lon is the WGS-84 longitude in decimal degrees.
	Lon float64
	// ElevationFt is the station elevation in feet.
	ElevationFt int
	// Reports lists supported report types ("metar", "taf").
	Reports []string
	// Hours holds scheduled reporting hours.
	Hours StationHours
	// TafValidityH is the nominal TAF validity length in hours, if any.
	TafValidityH *int
}

// SupportsReport reports whether the station issues a report kind.
// report: "metar" or "taf", in any case.
func (s Station) SupportsReport(report string) bool {
	return slices.ContainsFunc(s.Reports, func(r string) bool {
		return strings.EqualFold(strings.TrimSpace(r), report)
	})
}

// StationPin represents a user-configured station pin for a target aerodrome.
type StationPin struct {
	// AerodromeICAO is the target aerodrome ICAO code.
	AerodromeICAO string
	// StationICAO is the pinned weather station ICAO code.
	StationICAO string
	// Role is "own", "reference", or "taf".
	Role string
}

// SelectedStation represents a resolved station with distance, bearing, elevation difference, and category.
type SelectedStation struct {
	// Station is the resolved catalog station.
	Station Station
	// DistanceNM is the raw WGS-84 great-circle distance in nautical miles.
	DistanceNM float64
	// BearingDeg is the initial WGS-84 great-circle bearing from aerodrome to station (0..359).
	BearingDeg int
	// ElevDiffFt is station_elev_ft - aerodrome_elev_ft.
	ElevDiffFt int
	// Category is "own", "reference", "distant_proxy" or "distant_pin".
	Category string
	// PinRole is the pin role when resolved from user pins, empty for automatic fallback.
	PinRole string
}

// StationAvailability describes whether a station is currently inside its scheduled METAR hours.
type StationAvailability struct {
	// IsOpen is true when nowUTC falls within the station's active reporting window.
	IsOpen bool
	// NotYetAvailable is true when nowUTC is before today's scheduled opening time.
	NotYetAvailable bool
	// ExpectedAt is today's opening timestamp in UTC when NotYetAvailable is true.
	ExpectedAt *time.Time
	// ClosesAt is today's closing timestamp in UTC for scheduled non-H24 stations.
	ClosesAt *time.Time
}

// FetchStatus represents the outcome category of an upstream NOAA AWC fetch.
type FetchStatus string

// FetchResult holds the raw text and metadata returned by AWCClient.
type FetchResult struct {
	// StationICAO is the normalized uppercase station ICAO code.
	StationICAO string
	// Kind is "metar" or "taf".
	Kind string
	// Status is FetchStatusOK or FetchStatusEmpty.
	Status FetchStatus
	// RawText is the raw response payload (empty when Status == FetchStatusEmpty).
	RawText string
	// FetchedAt is the UTC timestamp when the payload was fetched from upstream.
	FetchedAt time.Time
	// CacheHit is true when served from the in-memory cache.
	CacheHit bool
}

// FetchRequest identifies a single station and report kind for batch fetching.
type FetchRequest struct {
	// StationICAO is the four-character station ICAO code.
	StationICAO string
	// Kind is "metar" or "taf".
	Kind string
	// MetarInterval is the METAR report interval of the station, defaults to the client's MetarDefaultInterval.
	MetarInterval time.Duration
	// ReplacedAt, for a TAF, asks for the one valid now instead of the newest, which starts at this time.
	ReplacedAt time.Time
	// TafHours lists the issue times of the station, which end the cache time of a TAF when the next one is due.
	TafHours *TafHours
	// TafValidityH is the nominal TAF validity length of the station in hours, if any.
	TafValidityH *int
	// Country is the country of the station, whose public holidays apply to TafHours.
	Country string
	// TafDelay is how long after its issue time a TAF is due.
	TafDelay time.Duration
}

// AllReadings returns every individual wind reading represented by w.
// When contradictory repeated wind groups occurred, it returns each individual reading so callers can
// evaluate surface wind, gust spread, crosswind, and tailwind per check and keep the worst result.
func (w *Wind) AllReadings() []Wind {
	if w == nil {
		return nil
	}
	if len(w.ConflictingWinds) > 0 {
		out := make([]Wind, len(w.ConflictingWinds))
		for i := range w.ConflictingWinds {
			out[i] = *cloneWindSingle(&w.ConflictingWinds[i])
		}
		return out
	}
	return []Wind{*cloneWindSingle(w)}
}

// CompositeReadings returns the conservative merged wind reading followed by every individual
// reading when contradictory wind groups occurred, or the single wind reading otherwise.
// Callers evaluating runway wind components should evaluate all returned readings together for
// each runway before selecting the best runway.
func (w *Wind) CompositeReadings() []Wind {
	if w == nil {
		return nil
	}
	if len(w.ConflictingWinds) == 0 {
		return []Wind{*cloneWindSingle(w)}
	}
	out := make([]Wind, 0, 1+len(w.ConflictingWinds))
	out = append(out, *cloneWindSingle(w))
	for i := range w.ConflictingWinds {
		out = append(out, *cloneWindSingle(&w.ConflictingWinds[i]))
	}
	return out
}

// AllVarRanges returns all reported clockwise dddVddd variable-direction arcs for w.
func (w *Wind) AllVarRanges() [][2]int {
	if w == nil {
		return nil
	}
	var out [][2]int
	if w.VarFromDeg != nil && w.VarToDeg != nil {
		out = append(out, [2]int{*w.VarFromDeg, *w.VarToDeg})
	}
	if len(w.ExtraVarRanges) > 0 {
		out = append(out, w.ExtraVarRanges...)
	}
	return out
}

// AllWinds returns all individual surface wind readings carried by e.
func (e Elements) AllWinds() []Wind {
	return e.Wind.AllReadings()
}
