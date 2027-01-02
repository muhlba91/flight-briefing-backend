package crosswind

import "time"

// Runway describes one runway end candidate from aerodrome reference data.
type Runway struct {
	// Designator is the runway end identifier (for example "13R" or "31L").
	Designator string
	// Status is "open" or "closed_permanently".
	Status string
	// Usage is "normal" or "glider_only".
	Usage string
	// TrueHeading is the runway true bearing in degrees [0, 360), nil if unavailable.
	TrueHeading *float64
	// HeadingSource is "published", "chart", or "estimated".
	HeadingSource string
	// LengthM is the runway length in meters.
	LengthM int
	// Surface is the runway surface material (for example "Asphalt", "Bitumen", "Concrete", "Grass").
	Surface string
	// HasDeclaredDistances reports whether official declared distances are published for this runway end.
	HasDeclaredDistances bool
}

// WindInput represents a single surface wind observation or forecast group to evaluate.
type WindInput struct {
	// StationICAO is the four-letter ICAO code of the reporting station.
	StationICAO string
	// StationCategory is "own", "reference", "distant_proxy" or "distant_pin".
	StationCategory string
	// Covers takes the cap for distant stations off: set for the forecast of a distant pin which counts as one
	// from nearby.
	Covers bool
	// SourceKind identifies whether the wind comes from a METAR or a specific TAF segment type.
	SourceKind string
	// Period names the TAF group of the wind and its hours, empty for the base forecast and for a METAR.
	Period string
	// IssuedAt is the report issue timestamp in UTC.
	IssuedAt time.Time
	// StaleAt is the staleness timestamp inherited from the underlying weather input.
	StaleAt *time.Time
	// IsCalm is true for calm wind (00000KT).
	IsCalm bool
	// IsVariable is true for variable-direction wind (VRB) or unknown direction (///).
	IsVariable bool
	// DirectionUnknown is true when wind direction was reported as slashes (///).
	DirectionUnknown bool
	// DirTrueDeg is the wind direction in degrees true when not calm or variable.
	DirTrueDeg *float64
	// VarFromDeg is the start of a clockwise variable direction arc (dddVddd), when present.
	VarFromDeg *float64
	// VarToDeg is the end of a clockwise variable direction arc (dddVddd), when present.
	VarToDeg *float64
	// ExtraVarRanges holds additional clockwise variable direction arcs [from, to] in degrees
	// when a report contains repeated dddVddd groups.
	ExtraVarRanges [][2]float64
	// SpeedKt is the sustained wind speed in knots, nil when missing (///// or //).
	SpeedKt *float64
	// GustKt is the gust wind speed in knots when reported.
	GustKt *float64
	// ConflictingReadings holds additional conflicting wind readings within the same report or forecast group.
	// Each runway is evaluated against the primary reading and every conflicting reading before picking a runway.
	ConflictingReadings []WindInput
}

// AircraftLimits supplies aircraft crosswind limitations and verification state.
type AircraftLimits struct {
	// MaxDemonstratedCrosswindKt is the POH maximum demonstrated crosswind component in knots.
	MaxDemonstratedCrosswindKt float64
	// Unverified marks an unverified aircraft profile revision.
	Unverified bool
}

// FixedLimits supplies fixed safety and aircraft margin boundaries from rules configuration.
type FixedLimits struct {
	// TailwindRedKt is the fixed safety red tailwind boundary in knots (must be > 0).
	TailwindRedKt float64
	// SurfaceWindRedKt is the fixed safety red surface wind upper bound in knots (must be > 0).
	SurfaceWindRedKt float64
	// GustSpreadRedKt is the fixed safety red gust spread upper bound in knots (must be > 0).
	GustSpreadRedKt float64
	// AircraftCrosswindRedMarginKt is subtracted from aircraft max demonstrated crosswind (must be > 0).
	AircraftCrosswindRedMarginKt float64
}

// PersonalMinima holds the pilot's personal green wind limits in knots.
type PersonalMinima struct {
	// CrosswindGreenMaxKt is the personal crosswind boundary in knots.
	CrosswindGreenMaxKt float64
	// TailwindGreenMaxKt is the personal tailwind boundary in knots.
	TailwindGreenMaxKt float64
	// SurfaceWindGreenMaxKt is the personal surface wind boundary in knots.
	SurfaceWindGreenMaxKt float64
	// GustSpreadGreenMaxKt is the personal gust spread boundary in knots.
	GustSpreadGreenMaxKt float64
}

// EvalInput holds all deterministic inputs required to evaluate runway winds for one aerodrome.
type EvalInput struct {
	// AerodromeICAO is the four-letter ICAO code of the target aerodrome.
	AerodromeICAO string
	// Runways is the full list of runway rows for the aerodrome (filtered internally).
	Runways []Runway
	// WindCases is the list of active wind inputs from METARs and TAF segments.
	WindCases []WindInput
	// Aircraft supplies aircraft crosswind limits, or nil when no registration is selected.
	Aircraft *AircraftLimits
	// Fixed supplies fixed safety and aircraft red boundaries sourced from rules (all must be > 0).
	Fixed FixedLimits
	// Personal holds personal wind minima thresholds sourced from rules and user profile.
	Personal PersonalMinima
}

// ComponentValues holds raw and conservatively rounded wind components for one runway end and wind input.
type ComponentValues struct {
	// SteadyUnknown is true when sustained wind speed was missing (// or /////) and only gust was reported.
	SteadyUnknown bool
	// SteadyCrosswindKt is the worst-case raw steady crosswind component in knots.
	SteadyCrosswindKt float64
	// GustCrosswindKt is the worst-case raw gust crosswind component in knots, or nil without gusts.
	GustCrosswindKt *float64
	// CrosswindSide is "L", "R", or empty when calm, variable, or zero.
	CrosswindSide string
	// SteadyHeadwindKt is the minimum raw steady headwind component in knots.
	SteadyHeadwindKt float64
	// SteadyTailwindKt is the worst-case raw steady tailwind component in knots.
	SteadyTailwindKt float64
	// GustTailwindKt is the worst-case raw gust tailwind component in knots, or nil without gusts.
	GustTailwindKt *float64
	// SurfaceWindKt is max(speed, gust) in knots.
	SurfaceWindKt float64
	// GustSpreadKt is max(0, gust-speed) in knots when both steady and gust speeds exist, else 0.
	GustSpreadKt float64
	// CrosswindDisplayKt is the conservatively rounded-up integer crosswind display value.
	CrosswindDisplayKt int
	// GustCrosswindDisplayKt is the conservatively rounded-up integer gust crosswind display value.
	GustCrosswindDisplayKt *int
	// TailwindDisplayKt is the conservatively rounded-up integer tailwind display value.
	TailwindDisplayKt int
	// GustTailwindDisplayKt is the conservatively rounded-up integer gust tailwind display value.
	GustTailwindDisplayKt *int
	// HeadwindDisplayKt is the conservatively rounded-down integer headwind display value.
	HeadwindDisplayKt int
}

// CheckResult holds the deterministic rating and metadata for one wind check.
type CheckResult struct {
	// Rating is green, amber, red, purple, or unknown.
	Rating string
	// SubType is "incomplete", "judgement", or empty.
	SubType string
	// Basis is "aircraft", "safety", "personal", or empty.
	Basis string
	// ExceedsRed is true when a gust meets or exceeds a fixed red boundary.
	ExceedsRed bool
	// ValueKt is the governing raw wind value in knots for this check.
	ValueKt float64
	// Reason is a concise single-line explanation of the rating.
	Reason string
	// StationICAO is the governing station ICAO code.
	StationICAO string
	// StationCategory is the governing station category.
	StationCategory string
	// SourceKind is the governing wind source kind.
	SourceKind string
	// Period is the WindInput.Period of the governing wind.
	Period string
}

// RunwayEvaluation summarizes the computed components and ratings for one eligible runway end.
type RunwayEvaluation struct {
	// Runway is the evaluated runway end metadata.
	Runway Runway
	// Components holds the raw and displayed wind components on this runway end.
	Components ComponentValues
	// Crosswind holds the crosswind check rating on this runway end.
	Crosswind CheckResult
	// Tailwind holds the tailwind check rating on this runway end.
	Tailwind CheckResult
}

// AwarenessNote represents an informational awareness note such as estimated_runway_heading.
type AwarenessNote struct {
	// NoteID is the stable note identifier (for example "estimated_runway_heading").
	NoteID string
	// Reason is the human-readable note text.
	Reason string
	// Designator is the runway designator associated with the note.
	Designator string
	// NominalHeadingDeg is the nominal estimated true heading in degrees.
	NominalHeadingDeg float64
	// BandDeg is the half-width angular uncertainty in degrees.
	BandDeg float64
}

// NotCheckedItem records a check or limit that could not be fully verified.
type NotCheckedItem struct {
	// Item is the plain-language label of the unchecked item.
	Item string
	// Reason is the machine-readable gap reason ("missing" or "not_provided").
	Reason string
}

// EvalResult holds the chosen runway, all four wind check results, notes, and gaps.
type EvalResult struct {
	// ChosenDesignator is the selected runway end designator, or empty when unavailable.
	ChosenDesignator string
	// HeadingTrueDeg is the selected runway true heading in degrees.
	HeadingTrueDeg float64
	// HeadingSource is the heading source of the selected runway.
	HeadingSource string
	// AssumedReason explains how the runway end was selected.
	AssumedReason string
	// Components holds the wind components for the governing crosswind case on the chosen runway.
	Components ComponentValues
	// GoverningWind holds the exact wind input that governed Crosswind and ChosenDesignator.
	GoverningWind *WindInput
	// GoverningTailwindDesignator is the chosen runway designator for the governing tailwind case.
	GoverningTailwindDesignator string
	// GoverningTailwindComponents holds the wind components for the governing tailwind case.
	GoverningTailwindComponents ComponentValues
	// GoverningSurfaceWindKt is the governing surface wind speed in knots matching SurfaceWind.
	GoverningSurfaceWindKt float64
	// GoverningGustSpreadKt is the governing gust spread in knots matching GustSpread.
	GoverningGustSpreadKt float64
	// RunwayEvaluations lists all eligible runway ends evaluated for the governing wind case.
	RunwayEvaluations []RunwayEvaluation
	// Crosswind holds the final merged crosswind check result.
	Crosswind CheckResult
	// Tailwind holds the final merged tailwind check result.
	Tailwind CheckResult
	// SurfaceWind holds the final merged surface wind check result.
	SurfaceWind CheckResult
	// GustSpread holds the final merged gust spread check result.
	GustSpread CheckResult
	// StaleAt is the earliest staleness timestamp among contributing wind inputs.
	StaleAt *time.Time
	// Notes holds informational awareness notes such as estimated_runway_heading.
	Notes []AwarenessNote
	// NotChecked lists missing or unprovided items discovered during evaluation.
	NotChecked []NotCheckedItem
}
