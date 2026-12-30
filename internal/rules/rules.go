package rules

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"
)

// Defaults holds global window, station matching, and freshness defaults from limits.yaml.
type Defaults struct {
	// ETDBeforeMin is the default minutes before ETD for departure and quick-check windows.
	ETDBeforeMin int `yaml:"etd_before_min"`
	// ETDAfterMin is the default minutes after ETD for departure and quick-check windows.
	ETDAfterMin int `yaml:"etd_after_min"`
	// ETAWindowMin is the minutes either side of an arrival time checked at destination and alternate.
	ETAWindowMin int `yaml:"eta_window_min"`
	// CoreETAWindowMin is the minutes either side of an arrival time which form the core window.
	CoreETAWindowMin int `yaml:"core_eta_window_min"`
	// ReferenceMaxDistanceNM is the maximum great-circle distance in nautical miles for reference stations.
	ReferenceMaxDistanceNM float64 `yaml:"reference_max_distance_nm"`
	// ReferenceMaxElevDiffFt is the maximum absolute elevation difference in feet for reference stations.
	ReferenceMaxElevDiffFt int `yaml:"reference_max_elev_diff_ft"`
	// AircraftCrosswindRedMarginKt is the margin in knots subtracted from aircraft max demonstrated crosswind.
	AircraftCrosswindRedMarginKt float64 `yaml:"aircraft_crosswind_red_margin_kt"`
	// MetarStaleAfterMin is the age in minutes after which a METAR is considered stale.
	MetarStaleAfterMin int `yaml:"metar_stale_after_min"`
	// TafPublicationDelayMin is the time in minutes after a listed TAF issue time by which that forecast is due.
	TafPublicationDelayMin int `yaml:"taf_publication_delay_min"`
	// ShortlyAfterWindowMin is the number of minutes after a departure window in which a forecast red condition
	// still counts.
	ShortlyAfterWindowMin int `yaml:"shortly_after_window_min"`
}

// FixedLimits holds all fixed legal, aircraft, and safety red boundaries derived from limits.yaml.
type FixedLimits struct {
	// CeilingLegalRedFt is the legal/safety red ceiling threshold in feet AAL.
	CeilingLegalRedFt int
	// VisibilityLegalRedM is the legal VFR red visibility threshold in meters.
	VisibilityLegalRedM int
	// TailwindSafetyRedKt is the safety red tailwind threshold in knots.
	TailwindSafetyRedKt float64
	// SurfaceWindSafetyRedKt is the safety red surface wind threshold in knots.
	SurfaceWindSafetyRedKt float64
	// GustSpreadSafetyRedKt is the safety red gust spread threshold in knots.
	GustSpreadSafetyRedKt float64
	// AircraftCrosswindRedMarginKt is subtracted from aircraft max demonstrated crosswind.
	AircraftCrosswindRedMarginKt float64
	// DaylightSunsetMarginMin is the minimum sunset margin in minutes for a green daylight rating.
	DaylightSunsetMarginMin int
}

// DefaultPersonalLimits holds the default personal green thresholds derived from limits.yaml.
type DefaultPersonalLimits struct {
	// CeilingGreenMinFt is the default personal ceiling green threshold in feet AAL.
	CeilingGreenMinFt int
	// VisibilityGreenMinM is the default personal visibility green threshold in meters.
	VisibilityGreenMinM int
	// VisibilityGreenMinKm is the default personal visibility green threshold in kilometers.
	VisibilityGreenMinKm float64
	// CrosswindGreenMaxKt is the default personal crosswind green threshold in knots.
	CrosswindGreenMaxKt float64
	// TailwindGreenMaxKt is the default personal tailwind green threshold in knots.
	TailwindGreenMaxKt float64
	// SurfaceWindGreenMaxKt is the default personal surface wind green threshold in knots.
	SurfaceWindGreenMaxKt float64
	// GustSpreadGreenMaxKt is the default personal gust spread green threshold in knots.
	GustSpreadGreenMaxKt float64
	// DewpointSpreadGreenMinC is the default personal dewpoint spread green threshold in Celsius.
	DewpointSpreadGreenMinC float64
}

// CheckRule defines the unit, thresholds, and severity basis for one rated safety check.
type CheckRule struct {
	// Code is the stable machine identifier of the check.
	Code string `yaml:"code"`
	// Unit is the measurement unit or "categorical".
	Unit string `yaml:"unit"`
	// Direction defines threshold monotonicity ("higher_is_better", "lower_is_better", or "categorical").
	Direction string `yaml:"direction"`
	// GreenDefault is the default personal green boundary for numeric checks.
	GreenDefault *float64 `yaml:"green_default"`
	// RedLimit is the fixed red boundary when the check has a static numeric red threshold.
	RedLimit *float64 `yaml:"red_limit"`
	// RedBasis is the primary red basis ("legal", "aircraft", or "safety"), empty when no red tier exists.
	RedBasis string `yaml:"red_basis"`
	// SecondaryRedBasis is an optional secondary red basis ("legal", "aircraft", or "safety").
	SecondaryRedBasis string `yaml:"secondary_red_basis"`
}

// NotCheckedItem represents a canonical planned check listed as unbuilt in briefings.
type NotCheckedItem struct {
	// Item is the plain-language label of the unchecked feature.
	Item string
	// Reason is the machine-readable reason ("later_phase").
	Reason string
}

// Rules holds the validated embedded limits configuration and its content digest.
type Rules struct {
	// SchemaVersion is the schema version integer from limits.yaml (must be 1).
	SchemaVersion int
	// Version is the semantic version string from limits.yaml.
	Version string
	// Jurisdiction is the two-letter uppercase ISO jurisdiction code from limits.yaml.
	Jurisdiction string
	// SHA256 is the lowercase hex SHA-256 digest of the raw limits.yaml bytes.
	SHA256 string
	// Defaults holds the validated global default parameters.
	Defaults Defaults
	// Fixed holds all validated fixed legal, aircraft, and safety red boundaries.
	Fixed FixedLimits
	// PersonalDefaults holds all validated default personal minima boundaries.
	PersonalDefaults DefaultPersonalLimits
	// Checks maps each check code to its validated CheckRule definition.
	Checks map[string]CheckRule
	// CheckOrder preserves the declared order of checks from limits.yaml.
	CheckOrder []string
	// LaterFeatures lists the canonical planned features not evaluated yet.
	LaterFeatures []NotCheckedItem
}

type rawRulesDocument struct {
	SchemaVersion int         `yaml:"schema_version"`
	Version       string      `yaml:"version"`
	Jurisdiction  string      `yaml:"jurisdiction"`
	Defaults      Defaults    `yaml:"defaults"`
	Checks        []CheckRule `yaml:"checks"`
	LaterFeatures []string    `yaml:"later_features"`
}

type checkExpectation struct {
	unit             string
	direction        string
	requiresRedLimit bool
	forbidsRedLimit  bool
	requiresRedBasis bool
	forbidsRedBasis  bool
}

// Load reads, strictly decodes, and validates the embedded limits.yaml configuration.
func Load() (*Rules, error) {
	raw, err := embeddedFiles.ReadFile(limitsFileName)
	if err != nil {
		return nil, fmt.Errorf("failed to read embedded %s: %w", limitsFileName, err)
	}
	return Parse(raw)
}

// MustLoad loads the embedded limits.yaml configuration and panics if validation fails.
func MustLoad() *Rules {
	loaded, err := Load()
	if err != nil {
		panic(fmt.Sprintf("failed to load embedded rules: %v", err))
	}
	return loaded
}

// Parse strictly decodes and validates a raw limits.yaml byte payload.
// raw: The UTF-8 encoded YAML configuration bytes.
func Parse(raw []byte) (*Rules, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: document is empty", ErrInvalidRules)
	}
	if len(raw) > maxRulesYAMLSize {
		return nil, fmt.Errorf("%w: document exceeds %d bytes", ErrInvalidRules, maxRulesYAMLSize)
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("%w: document must be valid UTF-8", ErrInvalidRules)
	}

	root, err := parseSafeYAMLNode(raw)
	if err != nil {
		return nil, err
	}

	var doc rawRulesDocument
	if err = root.Load(&doc, yaml.WithUniqueKeys(), yaml.WithKnownFields()); err != nil {
		return nil, fmt.Errorf("%w: failed to decode yaml: %w", ErrInvalidRules, err)
	}

	return validateDocument(&doc, raw)
}

// Check returns the CheckRule for code and reports whether it exists.
// code: The check code identifier to look up.
func (r *Rules) Check(code string) (CheckRule, bool) {
	if r == nil {
		return CheckRule{}, false
	}
	rule, ok := r.Checks[code]
	return rule, ok
}

// CeilingLegalRedFt returns the fixed legal/safety ceiling red threshold in feet AAL.
func (r *Rules) CeilingLegalRedFt() int {
	return r.Fixed.CeilingLegalRedFt
}

// VisibilityLegalRedM returns the fixed legal VFR visibility red threshold in meters.
func (r *Rules) VisibilityLegalRedM() int {
	return r.Fixed.VisibilityLegalRedM
}

// TailwindSafetyRedKt returns the fixed safety tailwind red threshold in knots.
func (r *Rules) TailwindSafetyRedKt() float64 {
	return r.Fixed.TailwindSafetyRedKt
}

// SurfaceWindSafetyRedKt returns the fixed safety surface wind red threshold in knots.
func (r *Rules) SurfaceWindSafetyRedKt() float64 {
	return r.Fixed.SurfaceWindSafetyRedKt
}

// GustSpreadSafetyRedKt returns the fixed safety gust spread red threshold in knots.
func (r *Rules) GustSpreadSafetyRedKt() float64 {
	return r.Fixed.GustSpreadSafetyRedKt
}

// AircraftCrosswindRedMarginKt returns the margin subtracted from aircraft max demonstrated crosswind.
func (r *Rules) AircraftCrosswindRedMarginKt() float64 {
	return r.Fixed.AircraftCrosswindRedMarginKt
}

// DaylightSunsetMarginMin returns the minimum sunset margin in minutes for a green daylight rating.
func (r *Rules) DaylightSunsetMarginMin() int {
	return r.Fixed.DaylightSunsetMarginMin
}

// TafPublicationDelay returns the time after a listed TAF issue time by which that forecast is due.
func (r *Rules) TafPublicationDelay() time.Duration {
	return time.Duration(r.Defaults.TafPublicationDelayMin) * time.Minute
}

// MetarStaleAfterMin returns the age in minutes after which a METAR is considered stale.
func (r *Rules) MetarStaleAfterMin() int {
	return r.Defaults.MetarStaleAfterMin
}

// ShortlyAfterWindowMin returns the minutes after a departure window in which a forecast red condition counts.
func (r *Rules) ShortlyAfterWindowMin() int {
	return r.Defaults.ShortlyAfterWindowMin
}

// ReferenceMaxDistanceNM returns the maximum great-circle distance in NM for reference stations.
func (r *Rules) ReferenceMaxDistanceNM() float64 {
	return r.Defaults.ReferenceMaxDistanceNM
}

// ReferenceMaxElevDiffFt returns the maximum absolute elevation difference in feet for reference stations.
func (r *Rules) ReferenceMaxElevDiffFt() int {
	return r.Defaults.ReferenceMaxElevDiffFt
}

func parseSafeYAMLNode(raw []byte) (*yaml.Node, error) {
	var root yaml.Node
	var depthExceeded, aliasSeen bool
	limits := loaderlimits.New(
		loaderlimits.DepthFunc(func(depth int, _ *yaml.DepthContext) error {
			if depth > maxYAMLDepth {
				depthExceeded = true
				return ErrYAMLTooComplex
			}
			return nil
		}),
		loaderlimits.AliasFunc(func(aliasCount, _ int) error {
			if aliasCount > 0 {
				aliasSeen = true
				return ErrYAMLAliasForbidden
			}
			return nil
		}),
	)

	if err := yaml.Load(raw, &root, yaml.WithUniqueKeys(), yaml.WithPlugin(limits)); err != nil {
		if aliasSeen {
			return nil, ErrYAMLAliasForbidden
		}
		if depthExceeded {
			return nil, fmt.Errorf("%w: %w", ErrInvalidRules, ErrYAMLTooComplex)
		}
		return nil, fmt.Errorf("%w: failed to parse yaml: %w", ErrInvalidRules, err)
	}

	nodeCount := 0
	if err := inspectYAMLNode(&root, 0, &nodeCount); err != nil {
		return nil, err
	}
	return &root, nil
}

func inspectYAMLNode(node *yaml.Node, depth int, count *int) error {
	if node == nil {
		return nil
	}
	*count++
	if *count > maxYAMLNodes || depth > maxYAMLDepth {
		return fmt.Errorf("%w: %w", ErrInvalidRules, ErrYAMLTooComplex)
	}
	if node.Kind == yaml.AliasNode {
		return ErrYAMLAliasForbidden
	}
	nextDepth := depth
	if node.Kind != yaml.DocumentNode {
		nextDepth = depth + 1
	}
	for _, child := range node.Content {
		if err := inspectYAMLNode(child, nextDepth, count); err != nil {
			return err
		}
	}
	return nil
}

func validateDocument(doc *rawRulesDocument, raw []byte) (*Rules, error) {
	if doc.SchemaVersion != expectedSchemaVersion {
		return nil, fmt.Errorf("%w: schema_version must be %d", ErrInvalidRules, expectedSchemaVersion)
	}
	version := strings.TrimSpace(doc.Version)
	if !isStrictSemVer(version) {
		return nil, fmt.Errorf("%w: version %q must be strict semver (major.minor.patch)", ErrInvalidRules, doc.Version)
	}
	jurisdiction := strings.TrimSpace(doc.Jurisdiction)
	if !isValidJurisdiction(jurisdiction) {
		return nil, fmt.Errorf("%w: jurisdiction %q must be a two-letter uppercase ISO code",
			ErrInvalidRules, doc.Jurisdiction)
	}
	if err := validateDefaults(doc.Defaults); err != nil {
		return nil, err
	}
	checks, order, err := validateChecks(doc.Checks)
	if err != nil {
		return nil, err
	}
	fixed, personal, err := extractTypedLimits(doc.Defaults, checks)
	if err != nil {
		return nil, err
	}
	later, err := validateLaterFeatures(doc.LaterFeatures)
	if err != nil {
		return nil, err
	}

	sum := sha256.Sum256(raw)
	return &Rules{
		SchemaVersion:    doc.SchemaVersion,
		Version:          version,
		Jurisdiction:     jurisdiction,
		SHA256:           hex.EncodeToString(sum[:]),
		Defaults:         doc.Defaults,
		Fixed:            fixed,
		PersonalDefaults: personal,
		Checks:           checks,
		CheckOrder:       order,
		LaterFeatures:    later,
	}, nil
}

func isStrictSemVer(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) != semVerPartCount {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 {
			return false
		}
		for i := range len(part) {
			if part[i] < '0' || part[i] > '9' {
				return false
			}
		}
	}
	return true
}

func isValidJurisdiction(code string) bool {
	if len(code) != jurisdictionCodeLen {
		return false
	}
	return code[0] >= 'A' && code[0] <= 'Z' && code[1] >= 'A' && code[1] <= 'Z'
}

func validateDefaults(d Defaults) error {
	if d.ETDBeforeMin <= 0 || d.ETDBeforeMin > maxWindowMin || d.ETDAfterMin <= 0 || d.ETDAfterMin > maxWindowMin {
		return fmt.Errorf("%w: invalid ETD window defaults", ErrInvalidRules)
	}
	if d.CoreETAWindowMin <= 0 || d.CoreETAWindowMin > d.ETAWindowMin || d.ETAWindowMin > maxWindowMin {
		return fmt.Errorf("%w: invalid ETA window defaults", ErrInvalidRules)
	}
	if !isFiniteInRange(d.ReferenceMaxDistanceNM, 0, maxRefDistanceNM) ||
		d.ReferenceMaxElevDiffFt <= 0 || d.ReferenceMaxElevDiffFt > maxRefElevDiffFt {
		return fmt.Errorf("%w: reference station thresholds out of range", ErrInvalidRules)
	}
	if !isFiniteInRange(d.AircraftCrosswindRedMarginKt, 0, maxCrosswindMarginK) {
		return fmt.Errorf("%w: aircraft_crosswind_red_margin_kt out of range", ErrInvalidRules)
	}
	if d.MetarStaleAfterMin <= 0 || d.MetarStaleAfterMin > maxMetarStaleMin {
		return fmt.Errorf("%w: metar_stale_after_min out of range", ErrInvalidRules)
	}
	if d.TafPublicationDelayMin <= 0 || d.TafPublicationDelayMin > maxPublicationDelayMin {
		return fmt.Errorf("%w: taf_publication_delay_min out of range", ErrInvalidRules)
	}
	if d.ShortlyAfterWindowMin <= 0 || d.ShortlyAfterWindowMin > maxShortlyAfterMin {
		return fmt.Errorf("%w: shortly_after_window_min out of range", ErrInvalidRules)
	}
	return nil
}

func validateChecks(list []CheckRule) (map[string]CheckRule, []string, error) {
	required := requiredCheckCodes()
	checks := make(map[string]CheckRule, len(list))
	order := make([]string, 0, len(list))

	for _, c := range list {
		if err := validateSingleCheck(c); err != nil {
			return nil, nil, err
		}
		if _, dup := checks[c.Code]; dup {
			return nil, nil, fmt.Errorf("%w: duplicate check code %q", ErrInvalidRules, c.Code)
		}
		checks[c.Code] = c
		order = append(order, c.Code)
	}

	for _, code := range required {
		if _, ok := checks[code]; !ok {
			return nil, nil, fmt.Errorf("%w: missing required check %q", ErrInvalidRules, code)
		}
	}
	if len(checks) != len(required) {
		return nil, nil, fmt.Errorf("%w: unexpected check count %d, expected %d",
			ErrInvalidRules, len(checks), len(required))
	}
	return checks, order, nil
}

func expectedCheckSpec(code string) (checkExpectation, bool) {
	switch code {
	case CheckCeiling:
		return checkExpectation{
			unit:             UnitFeet,
			direction:        DirectionHigherIsBetter,
			requiresRedLimit: true,
			requiresRedBasis: true,
		}, true
	case CheckVisibility:
		return checkExpectation{
			unit:             UnitKilometers,
			direction:        DirectionHigherIsBetter,
			requiresRedLimit: true,
			requiresRedBasis: true,
		}, true
	case CheckCrosswind:
		return checkExpectation{
			unit:             UnitKnots,
			direction:        DirectionLowerIsBetter,
			forbidsRedLimit:  true,
			requiresRedBasis: true,
		}, true
	case CheckTailwind, CheckSurfaceWind, CheckGustSpread:
		return checkExpectation{
			unit:             UnitKnots,
			direction:        DirectionLowerIsBetter,
			requiresRedLimit: true,
			requiresRedBasis: true,
		}, true
	case CheckDewpointSpread:
		return checkExpectation{
			unit:            UnitCelsius,
			direction:       DirectionHigherIsBetter,
			forbidsRedLimit: true,
			forbidsRedBasis: true,
		}, true
	case CheckThunderstorm, CheckFreezingPrecip:
		return checkExpectation{
			unit:             UnitCategorical,
			direction:        DirectionCategorical,
			forbidsRedLimit:  true,
			requiresRedBasis: true,
		}, true
	case CheckDaylight:
		return checkExpectation{
			unit:             UnitMinutes,
			direction:        DirectionHigherIsBetter,
			forbidsRedLimit:  true,
			requiresRedBasis: true,
		}, true
	default:
		return checkExpectation{}, false
	}
}

func validateSingleCheck(c CheckRule) error {
	spec, ok := expectedCheckSpec(c.Code)
	if !ok {
		return fmt.Errorf("%w: unknown check code %q", ErrInvalidRules, c.Code)
	}
	if c.Unit != spec.unit {
		return fmt.Errorf("%w: check %q must use unit %q, got %q", ErrInvalidRules, c.Code, spec.unit, c.Unit)
	}
	if c.Direction != spec.direction {
		return fmt.Errorf("%w: check %q must use direction %q, got %q",
			ErrInvalidRules, c.Code, spec.direction, c.Direction)
	}
	if spec.requiresRedLimit && c.RedLimit == nil {
		return fmt.Errorf("%w: check %q requires red_limit", ErrInvalidRules, c.Code)
	}
	if spec.forbidsRedLimit && c.RedLimit != nil {
		return fmt.Errorf("%w: check %q must not define red_limit", ErrInvalidRules, c.Code)
	}
	if err := validateCheckThresholds(c); err != nil {
		return err
	}
	return validateCheckBasis(c, spec)
}

func validateCheckThresholds(c CheckRule) error {
	if c.GreenDefault != nil && !isThresholdWithinUnitBounds(c.Unit, *c.GreenDefault) {
		return fmt.Errorf("%w: check %q green_default %v out of bounds for unit %q",
			ErrInvalidRules, c.Code, *c.GreenDefault, c.Unit)
	}
	if c.RedLimit != nil && !isThresholdWithinUnitBounds(c.Unit, *c.RedLimit) {
		return fmt.Errorf("%w: check %q red_limit %v out of bounds for unit %q",
			ErrInvalidRules, c.Code, *c.RedLimit, c.Unit)
	}

	switch c.Direction {
	case DirectionCategorical:
		return validateCategoricalCheck(c)
	case DirectionHigherIsBetter, DirectionLowerIsBetter:
		return validateNumericThresholds(c)
	default:
		return fmt.Errorf("%w: check %q has unknown direction %q", ErrInvalidRules, c.Code, c.Direction)
	}
}

func isThresholdWithinUnitBounds(unit string, v float64) bool {
	if !isFinite(v) {
		return false
	}
	switch unit {
	case UnitFeet:
		return v >= minCeilingFt && v <= maxCeilingFt
	case UnitKilometers:
		return v >= minVisibilityKm && v <= maxVisibilityKm
	case UnitKnots:
		return v >= minWindKt && v <= maxWindKt
	case UnitCelsius:
		return v >= minDewpointSpreadC && v <= maxDewpointSpreadC
	case UnitMinutes:
		return v >= minDaylightMarginM && v <= maxDaylightMarginM
	default:
		return false
	}
}

func validateCategoricalCheck(c CheckRule) error {
	if c.Unit != UnitCategorical {
		return fmt.Errorf("%w: categorical check %q must use unit %q",
			ErrInvalidRules, c.Code, UnitCategorical)
	}
	if c.GreenDefault != nil || c.RedLimit != nil {
		return fmt.Errorf("%w: categorical check %q must not define numeric thresholds",
			ErrInvalidRules, c.Code)
	}
	return nil
}

func validateNumericThresholds(c CheckRule) error {
	if c.GreenDefault == nil {
		return fmt.Errorf("%w: check %q requires green_default", ErrInvalidRules, c.Code)
	}
	if c.RedLimit == nil {
		return nil
	}
	if c.Direction == DirectionHigherIsBetter && *c.GreenDefault <= *c.RedLimit {
		return fmt.Errorf("%w: check %q must satisfy green_default > red_limit", ErrInvalidRules, c.Code)
	}
	if c.Direction == DirectionLowerIsBetter && *c.GreenDefault >= *c.RedLimit {
		return fmt.Errorf("%w: check %q must satisfy green_default < red_limit", ErrInvalidRules, c.Code)
	}
	return nil
}

func validateCheckBasis(c CheckRule, spec checkExpectation) error {
	if spec.requiresRedBasis && !isValidRedBasis(c.RedBasis) {
		return fmt.Errorf("%w: check %q has invalid red_basis %q", ErrInvalidRules, c.Code, c.RedBasis)
	}
	if spec.forbidsRedBasis && c.RedBasis != "" {
		return fmt.Errorf("%w: check %q must not define red_basis", ErrInvalidRules, c.Code)
	}
	if c.SecondaryRedBasis != "" && !isValidRedBasis(c.SecondaryRedBasis) {
		return fmt.Errorf("%w: check %q has invalid secondary_red_basis %q",
			ErrInvalidRules, c.Code, c.SecondaryRedBasis)
	}
	return nil
}

func extractTypedLimits(defaults Defaults, checks map[string]CheckRule) (FixedLimits, DefaultPersonalLimits, error) {
	ceilingRed, err := requirePositiveRedLimit(checks, CheckCeiling)
	if err != nil {
		return FixedLimits{}, DefaultPersonalLimits{}, err
	}
	visRedKm, err := requirePositiveRedLimit(checks, CheckVisibility)
	if err != nil {
		return FixedLimits{}, DefaultPersonalLimits{}, err
	}
	tailwindRed, err := requirePositiveRedLimit(checks, CheckTailwind)
	if err != nil {
		return FixedLimits{}, DefaultPersonalLimits{}, err
	}
	surfaceWindRed, err := requirePositiveRedLimit(checks, CheckSurfaceWind)
	if err != nil {
		return FixedLimits{}, DefaultPersonalLimits{}, err
	}
	gustSpreadRed, err := requirePositiveRedLimit(checks, CheckGustSpread)
	if err != nil {
		return FixedLimits{}, DefaultPersonalLimits{}, err
	}

	daylightRule := checks[CheckDaylight]
	if daylightRule.GreenDefault == nil || !isFinitePositive(*daylightRule.GreenDefault) {
		return FixedLimits{}, DefaultPersonalLimits{}, fmt.Errorf(
			"%w: check %q requires a positive green_default", ErrInvalidRules, CheckDaylight,
		)
	}

	fixed := FixedLimits{
		CeilingLegalRedFt:            int(math.Round(ceilingRed)),
		VisibilityLegalRedM:          int(math.Round(visRedKm * metersPerKilometer)),
		TailwindSafetyRedKt:          tailwindRed,
		SurfaceWindSafetyRedKt:       surfaceWindRed,
		GustSpreadSafetyRedKt:        gustSpreadRed,
		AircraftCrosswindRedMarginKt: defaults.AircraftCrosswindRedMarginKt,
		DaylightSunsetMarginMin:      int(math.Round(*daylightRule.GreenDefault)),
	}
	if fixed.CeilingLegalRedFt <= 0 || fixed.VisibilityLegalRedM <= 0 || fixed.DaylightSunsetMarginMin <= 0 {
		return FixedLimits{}, DefaultPersonalLimits{}, fmt.Errorf(
			"%w: fixed ceiling, visibility, and daylight limits must be positive", ErrInvalidRules,
		)
	}

	visGreenKm := *checks[CheckVisibility].GreenDefault
	personal := DefaultPersonalLimits{
		CeilingGreenMinFt:       int(math.Round(*checks[CheckCeiling].GreenDefault)),
		VisibilityGreenMinM:     int(math.Round(visGreenKm * metersPerKilometer)),
		VisibilityGreenMinKm:    visGreenKm,
		CrosswindGreenMaxKt:     *checks[CheckCrosswind].GreenDefault,
		TailwindGreenMaxKt:      *checks[CheckTailwind].GreenDefault,
		SurfaceWindGreenMaxKt:   *checks[CheckSurfaceWind].GreenDefault,
		GustSpreadGreenMaxKt:    *checks[CheckGustSpread].GreenDefault,
		DewpointSpreadGreenMinC: *checks[CheckDewpointSpread].GreenDefault,
	}
	return fixed, personal, nil
}

func requirePositiveRedLimit(checks map[string]CheckRule, code string) (float64, error) {
	rule, ok := checks[code]
	if !ok || rule.RedLimit == nil || !isFinitePositive(*rule.RedLimit) {
		return 0, fmt.Errorf("%w: check %q requires a positive red_limit", ErrInvalidRules, code)
	}
	return *rule.RedLimit, nil
}

func validateLaterFeatures(items []string) ([]NotCheckedItem, error) {
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: later_features must be non-empty", ErrInvalidRules)
	}
	seen := make(map[string]struct{}, len(items))
	result := make([]NotCheckedItem, 0, len(items))
	for _, rawItem := range items {
		trimmed := strings.TrimSpace(rawItem)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: later_features contains blank entry", ErrInvalidRules)
		}
		if _, dup := seen[trimmed]; dup {
			return nil, fmt.Errorf("%w: duplicate later_features entry %q", ErrInvalidRules, trimmed)
		}
		seen[trimmed] = struct{}{}
		result = append(result, NotCheckedItem{
			Item:   trimmed,
			Reason: LaterPhaseReason,
		})
	}
	return result, nil
}

func requiredCheckCodes() []string {
	return []string{
		CheckCeiling,
		CheckVisibility,
		CheckCrosswind,
		CheckTailwind,
		CheckSurfaceWind,
		CheckGustSpread,
		CheckDewpointSpread,
		CheckThunderstorm,
		CheckFreezingPrecip,
		CheckDaylight,
	}
}

func isValidRedBasis(basis string) bool {
	switch basis {
	case BasisLegal, BasisAircraft, BasisSafety:
		return true
	default:
		return false
	}
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func isFinitePositive(v float64) bool {
	return isFinite(v) && v > 0
}

func isFiniteInRange(v float64, minExclusive float64, maxInclusive float64) bool {
	return isFinite(v) && v > minExclusive && v <= maxInclusive
}
