package profiles

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"
)

const (
	yamlBinaryTag      = "!!binary"
	codeInvalidNULByte = "invalid_nul_byte"
	codeInvalidUTF8    = "invalid_utf8"
	codeYAMLBinary     = "yaml_binary_forbidden"
	msgInvalidNULByte  = "document must not contain NUL bytes"
	msgInvalidUTF8     = "document must be valid UTF-8"
)

var (
	errYAMLAliasForbidden  = errors.New("yaml aliases are forbidden")
	errYAMLBinaryForbidden = errors.New("yaml binary tags are forbidden")
	errYAMLTooComplex      = errors.New("yaml document exceeds structural limits")
	errYAMLNULByte         = errors.New("yaml document must not contain NUL bytes")
	errYAMLInvalidUTF8     = errors.New("yaml document must be valid UTF-8")
)

type importEnvelope struct {
	FormatVersion int    `yaml:"format_version"`
	Kind          string `yaml:"kind"`
}

type pilotImportDoc struct {
	FormatVersion     int                 `yaml:"format_version"`
	Kind              string              `yaml:"kind"`
	Status            *string             `yaml:"status"`
	VerifiedByOwner   any                 `yaml:"verified_by_owner"`
	ConfirmedAt       any                 `yaml:"confirmed_at"`
	HomeBase          *string             `yaml:"home_base"`
	NightVFRPrivilege *bool               `yaml:"night_vfr_privilege"`
	Display           *DisplayPreferences `yaml:"display"`
}

type minimaThresholdsImport struct {
	CeilingAALGreenMinFt        *int     `yaml:"ceiling_aal_green_min_ft"`
	VisibilityGreenMinKm        *float64 `yaml:"visibility_green_min_km"`
	CrosswindGreenMaxKt         *int     `yaml:"crosswind_green_max_kt"`
	TailwindGreenMaxKt          *int     `yaml:"tailwind_green_max_kt"`
	SurfaceWindGreenMaxKt       *int     `yaml:"surface_wind_green_max_kt"`
	GustSpreadGreenMaxKt        *int     `yaml:"gust_spread_green_max_kt"`
	TempDewpointSpreadGreenMinC *float64 `yaml:"temp_dewpoint_spread_green_min_c"`
	HeadwindEnrouteGreenMaxKt   *int     `yaml:"headwind_enroute_green_max_kt"`
	CloudClearanceMarginFt      *int     `yaml:"cloud_clearance_margin_ft"`
}

type fuelMarginsImport struct {
	ContingencyPct  *float64 `yaml:"contingency_pct"`
	ExtraMarginMin  *int     `yaml:"extra_margin_min"`
	FinalReserveMin *int     `yaml:"final_reserve_min"`
}

type minimaImportDoc struct {
	FormatVersion   int                     `yaml:"format_version"`
	Kind            string                  `yaml:"kind"`
	Status          *string                 `yaml:"status"`
	VerifiedByOwner any                     `yaml:"verified_by_owner"`
	ConfirmedAt     any                     `yaml:"confirmed_at"`
	PersonalMinima  *minimaThresholdsImport `yaml:"personal_minima"`
	FuelMargins     *fuelMarginsImport      `yaml:"fuel_margins"`
}

type aircraftTypeLimitationsImport struct {
	MaxDemonstratedCrosswindKt *float64       `yaml:"max_demonstrated_crosswind_kt"`
	MTOWKg                     *float64       `yaml:"mtow_kg"`
	MTOWNativeLb               *float64       `yaml:"mtow_native_lb"`
	MTOWNativeKg               *float64       `yaml:"mtow_native_kg"`
	MaxRampKg                  *float64       `yaml:"max_ramp_kg"`
	MaxRampNativeLb            *float64       `yaml:"max_ramp_native_lb"`
	MaxLandingKg               *float64       `yaml:"max_landing_kg"`
	MaxBaggageKg               *float64       `yaml:"max_baggage_kg"`
	MaxBaggageNativeLb         *float64       `yaml:"max_baggage_native_lb"`
	ServiceCeilingFt           *int           `yaml:"service_ceiling_ft"`
	AbsoluteCeilingFt          *int           `yaml:"absolute_ceiling_ft"`
	MaxOperatingAltitudeFt     *int           `yaml:"max_operating_altitude_ft"`
	MaxOperatingAltitudeNote   *string        `yaml:"max_operating_altitude_note"`
	VSpeeds                    map[string]any `yaml:"v_speeds"`
}

type aircraftTypeFuelImport struct {
	TotalL               *float64 `yaml:"total_l"`
	UnusableL            *float64 `yaml:"unusable_l"`
	UsableL              *float64 `yaml:"usable_l"`
	TotalNativeGal       *float64 `yaml:"total_native_gal"`
	TotalPerTankL        *float64 `yaml:"total_per_tank_l"`
	UnusableNativeGal    *float64 `yaml:"unusable_native_gal"`
	UnusablePerTankL     *float64 `yaml:"unusable_per_tank_l"`
	UsableNativeGal      *float64 `yaml:"usable_native_gal"`
	UsablePerTankL       *float64 `yaml:"usable_per_tank_l"`
	PrimaryFuel          *string  `yaml:"primary_fuel"`
	PrimaryFuelNote      *string  `yaml:"primary_fuel_note"`
	AlternateFuel        any      `yaml:"alternate_fuel"`
	AlternateFuelNote    *string  `yaml:"alternate_fuel_note"`
	FuelDensityKgPerL    *float64 `yaml:"fuel_density_kg_per_l"`
	FuelDensityNote      *string  `yaml:"fuel_density_note"`
	TaxiFuelL            *float64 `yaml:"taxi_fuel_l"`
	POHTaxiFuelL         *float64 `yaml:"poh_taxi_fuel_l"`
	TaxiFuelNativeLb     *float64 `yaml:"taxi_fuel_native_lb"`
	TaxiFuelNote         *string  `yaml:"taxi_fuel_note"`
	LandingAllowanceL    *float64 `yaml:"landing_allowance_l"`
	POHLandingAllowanceL *float64 `yaml:"poh_landing_allowance_l"`
	LandingAllowanceNote *string  `yaml:"landing_allowance_note"`
}

type aircraftTypeCruiseDefaultImport struct {
	TASKt                  *float64 `yaml:"tas_kt"`
	FuelFlowLH             *float64 `yaml:"fuel_flow_l_h"`
	Profile                *string  `yaml:"profile"`
	ReferencePressureAltFt *float64 `yaml:"reference_pressure_alt_ft"`
	WheelFairingsInstalled *bool    `yaml:"wheel_fairings_installed"`
	TASNote                *string  `yaml:"tas_note"`
	FuelFlowGPH            *float64 `yaml:"fuel_flow_gph"`
	RPM                    *float64 `yaml:"rpm"`
	MPInHg                 *float64 `yaml:"mp_in_hg"`
}

type aircraftTypeImportDoc struct {
	FormatVersion      int                              `yaml:"format_version"`
	Kind               string                           `yaml:"kind"`
	Status             *string                          `yaml:"status"`
	VerifiedByOwner    any                              `yaml:"verified_by_owner"`
	ConfirmedAt        any                              `yaml:"confirmed_at"`
	VerificationCaveat *string                          `yaml:"verification_caveat"`
	Identity           *AircraftTypeIdentity            `yaml:"identity"`
	Limitations        *aircraftTypeLimitationsImport   `yaml:"limitations"`
	Fuel               *aircraftTypeFuelImport          `yaml:"fuel"`
	CruiseDefault      *aircraftTypeCruiseDefaultImport `yaml:"cruise_default"`
	CruiseProfiles     *AircraftTypeCruiseProfiles      `yaml:"cruise_profiles"`
	Sources            map[string]any                   `yaml:"sources"`
}

type registrationWBImport struct {
	EmptyMassKg           *float64 `yaml:"empty_mass_kg"`
	EmptyArmM             *float64 `yaml:"empty_arm_m"`
	EmptyMassLb           *float64 `yaml:"empty_mass_lb"`
	EmptyArmIn            *float64 `yaml:"empty_arm_in"`
	EmptyArmComputedM     *float64 `yaml:"empty_arm_computed_m"`
	EmptyArmComputedIn    *float64 `yaml:"empty_arm_computed_in"`
	EmptyMomentKgM        *float64 `yaml:"empty_moment_kg_m"`
	EmptyMomentInLb       *float64 `yaml:"empty_moment_in_lb"`
	WeighingDate          *string  `yaml:"weighing_date"`
	WeighingReportInInput *bool    `yaml:"weighing_report_in_inputs"`
	WeighingDoc           any      `yaml:"weighing_doc"`
	WBExcelCrosscheck     any      `yaml:"wb_excel_crosscheck"`
	SkyDemonCrosscheck    any      `yaml:"skydemon_crosscheck"`
}

type registrationImportDoc struct {
	FormatVersion            int                   `yaml:"format_version"`
	Kind                     string                `yaml:"kind"`
	Status                   *string               `yaml:"status"`
	VerifiedByOwner          any                   `yaml:"verified_by_owner"`
	ConfirmedAt              any                   `yaml:"confirmed_at"`
	Registration             *string               `yaml:"registration"`
	TypeCode                 *string               `yaml:"type_code"`
	Active                   *bool                 `yaml:"active"`
	VerificationCaveat       *string               `yaml:"verification_caveat"`
	Variant                  *string               `yaml:"variant"`
	SerialNumber             *string               `yaml:"serial_number"`
	Operator                 *string               `yaml:"operator"`
	FuelFlowFactorPct        *float64              `yaml:"fuel_flow_factor_pct"`
	TypePOHApplicabilityNote *string               `yaml:"type_poh_applicability_note"`
	WeightAndBalance         *registrationWBImport `yaml:"weight_and_balance"`
	FPLFields                map[string]any        `yaml:"fpl_fields"`
	InstalledAvionicsNotes   []string              `yaml:"installed_avionics_notes"`
	Sources                  map[string]any        `yaml:"sources"`
}

// ParseImportDocument parses and performs strict structural validation on an untrusted YAML or JSON document.
// expectedKind: The expected profile kind ("pilot", "minima", "aircraft_type", or "registration").
// raw: The raw UTF-8 YAML or JSON document text.
func ParseImportDocument(expectedKind string, raw string) (*ParsedImport, []Message) {
	if len(raw) == 0 {
		return nil, []Message{errMsg("empty_document", fieldDocument, "document must not be empty")}
	}
	if len(raw) > MaxImportBytes {
		return nil, []Message{errMsg("payload_too_large", fieldDocument,
			fmt.Sprintf("document exceeds maximum size of %d bytes", MaxImportBytes))}
	}
	if !utf8.ValidString(raw) {
		return nil, []Message{errMsg(codeInvalidUTF8, fieldDocument, msgInvalidUTF8)}
	}

	root, err := parseSafeYAMLNode([]byte(raw))
	if err != nil {
		return nil, classifySafeYAMLNodeError(err)
	}

	var env importEnvelope
	if err = loadYAMLNode(root, &env, false); err != nil {
		return nil, []Message{errMsg(codeInvalidYAML, fieldDocument, "document is not valid YAML or JSON")}
	}
	if env.FormatVersion != FormatVersion {
		return nil, []Message{errMsg("unsupported_format_version", "format_version",
			fmt.Sprintf("format_version must be %d", FormatVersion))}
	}
	if env.Kind != expectedKind {
		return nil, []Message{errMsg("kind_mismatch", fieldKind,
			fmt.Sprintf("document kind %q does not match requested kind %q", env.Kind, expectedKind))}
	}

	parsed, msgs := parseImportByKind(expectedKind, root, env.FormatVersion)
	if parsed != nil {
		if strErr := validateNoNULOrInvalidUTF8(parsed); strErr != nil {
			return nil, classifySafeYAMLNodeError(strErr)
		}
	}
	return parsed, msgs
}

func classifySafeYAMLNodeError(err error) []Message {
	switch {
	case errors.Is(err, errYAMLAliasForbidden):
		return []Message{errMsg(codeYAMLAliasesForbidden, fieldDocument, "YAML aliases are not allowed")}
	case errors.Is(err, errYAMLBinaryForbidden):
		return []Message{errMsg(codeYAMLBinary, fieldDocument, "YAML binary tags are not allowed")}
	case errors.Is(err, errYAMLTooComplex):
		return []Message{
			errMsg(codeYAMLTooComplex, fieldDocument, "YAML document exceeds nesting depth or node count limits"),
		}
	case errors.Is(err, errYAMLNULByte):
		return []Message{errMsg(codeInvalidNULByte, fieldDocument, msgInvalidNULByte)}
	case errors.Is(err, errYAMLInvalidUTF8):
		return []Message{errMsg(codeInvalidUTF8, fieldDocument, msgInvalidUTF8)}
	default:
		return []Message{errMsg(codeInvalidYAML, fieldDocument, "document is not valid YAML or JSON")}
	}
}

func parseImportByKind(expectedKind string, root *yaml.Node, formatVersion int) (*ParsedImport, []Message) {
	switch expectedKind {
	case KindPilot:
		return parsePilotImport(root, formatVersion)
	case KindMinima:
		return parseMinimaImport(root, formatVersion)
	case KindAircraftType:
		return parseAircraftTypeImport(root, formatVersion)
	case KindRegistration:
		return parseRegistrationImport(root, formatVersion)
	default:
		return nil, []Message{errMsg("unknown_kind", fieldKind, "unsupported import kind")}
	}
}

func parseSafeYAMLNode(raw []byte) (*yaml.Node, error) {
	var root yaml.Node
	var depthExceeded, aliasSeen bool
	limits := loaderlimits.New(
		loaderlimits.DepthFunc(func(depth int, _ *yaml.DepthContext) error {
			if depth > maxYAMLDepth {
				depthExceeded = true
				return errYAMLTooComplex
			}
			return nil
		}),
		loaderlimits.AliasFunc(func(aliasCount, _ int) error {
			if aliasCount > 0 {
				aliasSeen = true
				return errYAMLAliasForbidden
			}
			return nil
		}),
	)
	if err := yaml.Load(raw, &root, yaml.WithUniqueKeys(), yaml.WithPlugin(limits)); err != nil {
		if aliasSeen {
			return nil, errYAMLAliasForbidden
		}
		if depthExceeded {
			return nil, errYAMLTooComplex
		}
		return nil, fmt.Errorf("failed to parse yaml node tree: %w", err)
	}
	count := 0
	if err := inspectYAMLNode(&root, 0, &count); err != nil {
		return nil, err
	}
	return &root, nil
}

func inspectYAMLNode(node *yaml.Node, depth int, count *int) error {
	if node == nil {
		return nil
	}
	*count++
	if *count > maxYAMLNodes {
		return errYAMLTooComplex
	}
	if depth > maxYAMLDepth {
		return errYAMLTooComplex
	}
	if node.Kind == yaml.AliasNode {
		return errYAMLAliasForbidden
	}
	if node.Tag == yamlBinaryTag || node.ShortTag() == yamlBinaryTag {
		return errYAMLBinaryForbidden
	}
	if strings.IndexByte(node.Value, 0) >= 0 {
		return errYAMLNULByte
	}
	if !utf8.ValidString(node.Value) {
		return errYAMLInvalidUTF8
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

func loadYAMLNode(root *yaml.Node, dst any, knownFields bool) error {
	opts := []yaml.Option{
		yaml.WithUniqueKeys(),
	}
	if knownFields {
		opts = append(opts, yaml.WithKnownFields())
	}
	if err := root.Load(dst, opts...); err != nil {
		return fmt.Errorf("failed to decode yaml node tree: %w", err)
	}
	return nil
}

func parsePilotImport(root *yaml.Node, formatVersion int) (*ParsedImport, []Message) {
	var doc pilotImportDoc
	if err := loadYAMLNode(root, &doc, true); err != nil {
		return nil, []Message{
			errMsg(codeInvalidYAML, fieldDocument, "pilot document contains invalid or unknown fields"),
		}
	}
	var homeBase *string
	if doc.HomeBase != nil {
		normalized := strings.ToUpper(strings.TrimSpace(*doc.HomeBase))
		if normalized != "" {
			homeBase = &normalized
		}
	}
	nightVFR := false
	if doc.NightVFRPrivilege != nil {
		nightVFR = *doc.NightVFRPrivilege
	}
	pilot := PilotData{
		HomeBase:          homeBase,
		NightVFRPrivilege: nightVFR,
	}
	return &ParsedImport{
		FormatVersion: formatVersion,
		Kind:          KindPilot,
		Pilot:         &pilot,
		Display:       doc.Display,
	}, nil
}

func parseMinimaImport(root *yaml.Node, formatVersion int) (*ParsedImport, []Message) {
	var doc minimaImportDoc
	if err := loadYAMLNode(root, &doc, true); err != nil {
		return nil, []Message{
			errMsg(codeInvalidYAML, fieldDocument, "minima document contains invalid or unknown fields"),
		}
	}
	msgs := make([]Message, 0)
	if doc.PersonalMinima == nil {
		msgs = append(msgs, errMsg(codeMissingField, "personal_minima", "personal_minima section is required"))
	}
	if doc.FuelMargins == nil {
		msgs = append(msgs, errMsg(codeMissingField, "fuel_margins", "fuel_margins section is required"))
	}
	if len(msgs) > 0 {
		return nil, msgs
	}

	pm, pmMsgs := convertMinimaThresholds(doc.PersonalMinima)
	fm, fmMsgs := convertFuelMargins(doc.FuelMargins)
	msgs = append(msgs, pmMsgs...)
	msgs = append(msgs, fmMsgs...)
	if len(msgs) > 0 {
		return nil, msgs
	}

	minima := PersonalMinimaData{PersonalMinima: pm, FuelMargins: fm}
	return &ParsedImport{
		FormatVersion: formatVersion,
		Kind:          KindMinima,
		Minima:        &minima,
	}, nil
}

func convertMinimaThresholds(in *minimaThresholdsImport) (PersonalMinimaThresholds, []Message) {
	msgs := make([]Message, 0)
	requireInt := func(v *int, field string) int {
		if v == nil {
			msgs = append(msgs, errMsg(codeMissingField, field, field+" is required"))
			return 0
		}
		return *v
	}
	requireFloat := func(v *float64, field string) float64 {
		if v == nil {
			msgs = append(msgs, errMsg(codeMissingField, field, field+" is required"))
			return 0
		}
		return *v
	}

	out := PersonalMinimaThresholds{
		CeilingAALGreenMinFt:  requireInt(in.CeilingAALGreenMinFt, "personal_minima.ceiling_aal_green_min_ft"),
		VisibilityGreenMinKm:  requireFloat(in.VisibilityGreenMinKm, "personal_minima.visibility_green_min_km"),
		CrosswindGreenMaxKt:   requireInt(in.CrosswindGreenMaxKt, "personal_minima.crosswind_green_max_kt"),
		TailwindGreenMaxKt:    requireInt(in.TailwindGreenMaxKt, "personal_minima.tailwind_green_max_kt"),
		SurfaceWindGreenMaxKt: requireInt(in.SurfaceWindGreenMaxKt, "personal_minima.surface_wind_green_max_kt"),
		GustSpreadGreenMaxKt:  requireInt(in.GustSpreadGreenMaxKt, "personal_minima.gust_spread_green_max_kt"),
		TempDewpointSpreadGreenMinC: requireFloat(
			in.TempDewpointSpreadGreenMinC,
			"personal_minima.temp_dewpoint_spread_green_min_c",
		),
		HeadwindEnrouteGreenMaxKt: in.HeadwindEnrouteGreenMaxKt,
		CloudClearanceMarginFt:    in.CloudClearanceMarginFt,
	}
	return out, msgs
}

func convertFuelMargins(in *fuelMarginsImport) (FuelMargins, []Message) {
	msgs := make([]Message, 0)
	var out FuelMargins
	if in.ContingencyPct == nil {
		msgs = append(
			msgs,
			errMsg(codeMissingField, "fuel_margins.contingency_pct", "fuel_margins.contingency_pct is required"),
		)
	} else {
		out.ContingencyPct = *in.ContingencyPct
	}
	if in.ExtraMarginMin == nil {
		msgs = append(
			msgs,
			errMsg(codeMissingField, "fuel_margins.extra_margin_min", "fuel_margins.extra_margin_min is required"),
		)
	} else {
		out.ExtraMarginMin = *in.ExtraMarginMin
	}
	if in.FinalReserveMin == nil {
		msgs = append(
			msgs,
			errMsg(codeMissingField, "fuel_margins.final_reserve_min", "fuel_margins.final_reserve_min is required"),
		)
	} else {
		out.FinalReserveMin = *in.FinalReserveMin
	}
	return out, msgs
}

func parseAircraftTypeImport(root *yaml.Node, formatVersion int) (*ParsedImport, []Message) {
	var doc aircraftTypeImportDoc
	if err := loadYAMLNode(root, &doc, true); err != nil {
		return nil, []Message{errMsg(codeInvalidYAML, fieldDocument,
			"aircraft_type document contains invalid or unknown fields")}
	}

	var code, name string
	if doc.Identity != nil {
		if doc.Identity.Code != nil {
			code = strings.ToUpper(strings.TrimSpace(*doc.Identity.Code))
		}
		if doc.Identity.Name != nil {
			name = strings.TrimSpace(*doc.Identity.Name)
		}
	}

	data, msgs := buildAircraftTypeData(&doc)
	if len(msgs) > 0 {
		return nil, msgs
	}
	return &ParsedImport{
		FormatVersion:    formatVersion,
		Kind:             KindAircraftType,
		AircraftTypeCode: code,
		AircraftTypeName: name,
		AircraftType:     &data,
	}, nil
}

func buildAircraftTypeData(doc *aircraftTypeImportDoc) (AircraftTypeData, []Message) {
	msgs := make([]Message, 0)
	lim, limMsgs := convertAircraftLimitations(doc.Limitations)
	fuel, fuelMsgs := convertAircraftFuel(doc.Fuel)
	cd, cdMsgs := convertAircraftCruiseDefault(doc.CruiseDefault)
	msgs = append(msgs, limMsgs...)
	msgs = append(msgs, fuelMsgs...)
	msgs = append(msgs, cdMsgs...)
	cruiseProfiles, cpMsgs := normalizeCruiseProfiles(doc.CruiseProfiles)
	msgs = append(msgs, cpMsgs...)
	sources, sourcesBad := normalizeAnyMap(doc.Sources)
	if sourcesBad {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "sources", "sources contains a non-finite number"))
	}
	if doc.Identity != nil {
		var nonFinite bool
		if doc.Identity.VariantCruiseVerified, nonFinite = normalizeYAMLValue(
			doc.Identity.VariantCruiseVerified,
		); nonFinite {
			msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "identity.variant_cruise_verified",
				"variant_cruise_verified contains a non-finite number"))
		}
		if doc.Identity.POHRef, nonFinite = normalizeYAMLValue(doc.Identity.POHRef); nonFinite {
			msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "identity.poh_ref",
				"poh_ref contains a non-finite number"))
		}
	}
	if len(msgs) > 0 {
		return AircraftTypeData{}, msgs
	}

	data := AircraftTypeData{
		VerificationCaveat: doc.VerificationCaveat,
		Identity:           doc.Identity,
		Limitations:        lim,
		Fuel:               fuel,
		CruiseDefault:      cd,
		CruiseProfiles:     cruiseProfiles,
		Sources:            sources,
	}
	return data, nil
}

func convertAircraftLimitations(in *aircraftTypeLimitationsImport) (AircraftTypeLimitations, []Message) {
	if in == nil {
		return AircraftTypeLimitations{}, []Message{
			errMsg(codeMissingField, "limitations", "limitations section is required"),
		}
	}
	msgs := make([]Message, 0)
	var xwind, mtow float64
	if in.MaxDemonstratedCrosswindKt == nil {
		msgs = append(msgs, errMsg(codeMissingField, fieldMaxDemoCrosswind,
			"limitations.max_demonstrated_crosswind_kt is required"))
	} else {
		xwind = *in.MaxDemonstratedCrosswindKt
	}
	if in.MTOWKg == nil {
		msgs = append(msgs, errMsg(codeMissingField, fieldMTOWKg, "limitations.mtow_kg is required"))
	} else {
		mtow = *in.MTOWKg
	}
	vSpeeds, vSpeedsBad := normalizeAnyMap(in.VSpeeds)
	if vSpeedsBad {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "limitations.v_speeds",
			"v_speeds contains a non-finite number"))
	}
	return AircraftTypeLimitations{
		MaxDemonstratedCrosswindKt: xwind,
		MTOWKg:                     mtow,
		MTOWNativeLb:               in.MTOWNativeLb,
		MTOWNativeKg:               in.MTOWNativeKg,
		MaxRampKg:                  in.MaxRampKg,
		MaxRampNativeLb:            in.MaxRampNativeLb,
		MaxLandingKg:               in.MaxLandingKg,
		MaxBaggageKg:               in.MaxBaggageKg,
		MaxBaggageNativeLb:         in.MaxBaggageNativeLb,
		ServiceCeilingFt:           in.ServiceCeilingFt,
		AbsoluteCeilingFt:          in.AbsoluteCeilingFt,
		MaxOperatingAltitudeFt:     in.MaxOperatingAltitudeFt,
		MaxOperatingAltitudeNote:   in.MaxOperatingAltitudeNote,
		VSpeeds:                    vSpeeds,
	}, msgs
}

func convertAircraftFuel(in *aircraftTypeFuelImport) (AircraftTypeFuel, []Message) {
	if in == nil {
		return AircraftTypeFuel{}, []Message{
			errMsg(codeMissingField, fieldFuel, "fuel section is required"),
		}
	}
	msgs := make([]Message, 0)
	var total, unusable, usable float64
	if in.TotalL == nil {
		msgs = append(msgs, errMsg(codeMissingField, fieldFuelTotalL, "fuel.total_l is required"))
	} else {
		total = *in.TotalL
	}
	if in.UnusableL == nil {
		msgs = append(msgs, errMsg(codeMissingField, fieldFuelUnusableL, "fuel.unusable_l is required"))
	} else {
		unusable = *in.UnusableL
	}
	if in.UsableL == nil {
		msgs = append(msgs, errMsg(codeMissingField, fieldFuelUsableL, "fuel.usable_l is required"))
	} else {
		usable = *in.UsableL
	}
	altFuel, altFuelBad := normalizeYAMLValue(in.AlternateFuel)
	if altFuelBad {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "fuel.alternate_fuel",
			"alternate_fuel contains a non-finite number"))
	}
	return AircraftTypeFuel{
		TotalL:               total,
		UnusableL:            unusable,
		UsableL:              usable,
		TotalNativeGal:       in.TotalNativeGal,
		TotalPerTankL:        in.TotalPerTankL,
		UnusableNativeGal:    in.UnusableNativeGal,
		UnusablePerTankL:     in.UnusablePerTankL,
		UsableNativeGal:      in.UsableNativeGal,
		UsablePerTankL:       in.UsablePerTankL,
		PrimaryFuel:          in.PrimaryFuel,
		PrimaryFuelNote:      in.PrimaryFuelNote,
		AlternateFuel:        altFuel,
		AlternateFuelNote:    in.AlternateFuelNote,
		FuelDensityKgPerL:    in.FuelDensityKgPerL,
		FuelDensityNote:      in.FuelDensityNote,
		TaxiFuelL:            in.TaxiFuelL,
		POHTaxiFuelL:         in.POHTaxiFuelL,
		TaxiFuelNativeLb:     in.TaxiFuelNativeLb,
		TaxiFuelNote:         in.TaxiFuelNote,
		LandingAllowanceL:    in.LandingAllowanceL,
		POHLandingAllowanceL: in.POHLandingAllowanceL,
		LandingAllowanceNote: in.LandingAllowanceNote,
	}, msgs
}

func convertAircraftCruiseDefault(in *aircraftTypeCruiseDefaultImport) (AircraftTypeCruiseDefault, []Message) {
	if in == nil {
		return AircraftTypeCruiseDefault{}, []Message{
			errMsg(codeMissingField, "cruise_default", "cruise_default section is required"),
		}
	}
	msgs := make([]Message, 0)
	var tas, ff float64
	if in.TASKt == nil {
		msgs = append(msgs, errMsg(codeMissingField, "cruise_default.tas_kt", "cruise_default.tas_kt is required"))
	} else {
		tas = *in.TASKt
	}
	if in.FuelFlowLH == nil {
		msgs = append(msgs, errMsg(codeMissingField, "cruise_default.fuel_flow_l_h",
			"cruise_default.fuel_flow_l_h is required"))
	} else {
		ff = *in.FuelFlowLH
	}
	return AircraftTypeCruiseDefault{
		TASKt:                  tas,
		FuelFlowLH:             ff,
		Profile:                in.Profile,
		ReferencePressureAltFt: in.ReferencePressureAltFt,
		WheelFairingsInstalled: in.WheelFairingsInstalled,
		TASNote:                in.TASNote,
		FuelFlowGPH:            in.FuelFlowGPH,
		RPM:                    in.RPM,
		MPInHg:                 in.MPInHg,
	}, msgs
}

func parseRegistrationImport(root *yaml.Node, formatVersion int) (*ParsedImport, []Message) {
	var doc registrationImportDoc
	if err := loadYAMLNode(root, &doc, true); err != nil {
		return nil, []Message{errMsg(codeInvalidYAML, fieldDocument,
			"registration document contains invalid or unknown fields")}
	}

	var reg, typeCode string
	if doc.Registration != nil {
		reg = strings.ToUpper(strings.TrimSpace(*doc.Registration))
	}
	if doc.TypeCode != nil {
		typeCode = strings.ToUpper(strings.TrimSpace(*doc.TypeCode))
	}

	wb, msgs := convertRegistrationWB(doc.WeightAndBalance)
	fplFields, fplBad := normalizeAnyMap(doc.FPLFields)
	if fplBad {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, "fpl_fields", "fpl_fields contains a non-finite number"))
	}
	sources, sourcesBad := normalizeAnyMap(doc.Sources)
	if sourcesBad {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, "sources", "sources contains a non-finite number"))
	}
	if len(msgs) > 0 {
		return nil, msgs
	}

	data := RegistrationData{
		VerificationCaveat:       doc.VerificationCaveat,
		Variant:                  doc.Variant,
		SerialNumber:             doc.SerialNumber,
		Operator:                 doc.Operator,
		FuelFlowFactorPct:        doc.FuelFlowFactorPct,
		TypePOHApplicabilityNote: doc.TypePOHApplicabilityNote,
		WeightAndBalance:         wb,
		FPLFields:                fplFields,
		InstalledAvionicsNotes:   doc.InstalledAvionicsNotes,
		Sources:                  sources,
	}
	return &ParsedImport{
		FormatVersion:        formatVersion,
		Kind:                 KindRegistration,
		Registration:         reg,
		RegistrationTypeCode: typeCode,
		RegistrationActive:   doc.Active,
		RegistrationData:     &data,
	}, nil
}

func convertRegistrationWB(in *registrationWBImport) (RegistrationWeightAndBalance, []Message) {
	if in == nil {
		return RegistrationWeightAndBalance{}, []Message{
			errMsg(codeMissingField, "weight_and_balance", "weight_and_balance section is required"),
		}
	}
	msgs := make([]Message, 0)
	var emptyMass, emptyArm float64
	if in.EmptyMassKg == nil {
		msgs = append(msgs, errMsg(codeMissingField, fieldEmptyMassKg,
			"weight_and_balance.empty_mass_kg is required"))
	} else {
		emptyMass = *in.EmptyMassKg
	}
	if in.EmptyArmM == nil {
		msgs = append(msgs, errMsg(codeMissingField, fieldEmptyArmM,
			"weight_and_balance.empty_arm_m is required"))
	} else {
		emptyArm = *in.EmptyArmM
	}

	weighingDoc, weighingDocBad := normalizeYAMLValue(in.WeighingDoc)
	if weighingDocBad {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, "weight_and_balance.weighing_doc",
			"weighing_doc contains a non-finite number"))
	}
	wbExcel, wbExcelBad := normalizeYAMLValue(in.WBExcelCrosscheck)
	if wbExcelBad {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, "weight_and_balance.wb_excel_crosscheck",
			"wb_excel_crosscheck contains a non-finite number"))
	}
	skyDemon, skyDemonBad := normalizeYAMLValue(in.SkyDemonCrosscheck)
	if skyDemonBad {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, "weight_and_balance.skydemon_crosscheck",
			"skydemon_crosscheck contains a non-finite number"))
	}

	return RegistrationWeightAndBalance{
		EmptyMassKg:           emptyMass,
		EmptyArmM:             emptyArm,
		EmptyMassLb:           in.EmptyMassLb,
		EmptyArmIn:            in.EmptyArmIn,
		EmptyArmComputedM:     in.EmptyArmComputedM,
		EmptyArmComputedIn:    in.EmptyArmComputedIn,
		EmptyMomentKgM:        in.EmptyMomentKgM,
		EmptyMomentInLb:       in.EmptyMomentInLb,
		WeighingDate:          normalizeDateString(in.WeighingDate),
		WeighingReportInInput: in.WeighingReportInInput,
		WeighingDoc:           weighingDoc,
		WBExcelCrosscheck:     wbExcel,
		SkyDemonCrosscheck:    skyDemon,
	}, msgs
}

func normalizeDateString(raw *string) *string {
	if raw == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		formatted := t.UTC().Format(weighDateLayout)
		return &formatted
	}
	return &trimmed
}

func normalizeCruiseProfiles(cp *AircraftTypeCruiseProfiles) (*AircraftTypeCruiseProfiles, []Message) {
	if cp == nil {
		return nil, nil
	}
	msgs := make([]Message, 0)
	notes, notesBad := normalizeYAMLValue(cp.Notes)
	if notesBad {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "cruise_profiles.notes",
			"cruise_profiles.notes contains a non-finite number"))
	}
	fairings, fairingsBad := normalizeYAMLValue(cp.WheelFairingsAdjustmentKt)
	if fairingsBad {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "cruise_profiles.wheel_fairings_adjustment_kt",
			"cruise_profiles.wheel_fairings_adjustment_kt contains a non-finite number"))
	}
	nonISA, nonISABad := normalizeYAMLValue(cp.NonISACorrection)
	if nonISABad {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "cruise_profiles.non_isa_correction",
			"cruise_profiles.non_isa_correction contains a non-finite number"))
	}
	out := &AircraftTypeCruiseProfiles{
		Notes:                     notes,
		WheelFairingsAdjustmentKt: fairings,
		NonISACorrection:          nonISA,
	}
	if cp.Profiles != nil {
		out.Profiles = make(map[string]AircraftCruiseProfile, len(cp.Profiles))
		for k, p := range cp.Profiles {
			normProf, profMsgs := normalizeCruiseProfile(k, p)
			msgs = append(msgs, profMsgs...)
			out.Profiles[k] = normProf
		}
	}
	return out, msgs
}

func normalizeCruiseProfile(key string, p AircraftCruiseProfile) (AircraftCruiseProfile, []Message) {
	msgs := make([]Message, 0)
	prefix := fieldCruiseProfPrefix + key
	var nonFinite bool
	if p.PowerPct, nonFinite = normalizeYAMLValue(p.PowerPct); nonFinite {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, prefix+".power_pct",
			"cruise profile power_pct contains a non-finite number"))
	}
	if p.Points != nil {
		pts := make([]map[string]any, len(p.Points))
		for i, pt := range p.Points {
			normPt, ptBad := normalizeAnyMap(pt)
			if ptBad {
				msgs = append(msgs, errMsg(codeInvalidAircraftBounds, prefix+fieldPointsSuffix,
					"cruise point contains a non-finite number"))
			}
			pts[i] = normPt
		}
		p.Points = pts
	}
	return p, msgs
}

func normalizeAnyMap(m map[string]any) (map[string]any, bool) {
	if m == nil {
		return nil, false
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		norm, nonFinite := normalizeYAMLValue(v)
		if nonFinite {
			return nil, true
		}
		out[k] = norm
	}
	return out, false
}

func normalizeYAMLValue(v any) (any, bool) {
	switch typed := v.(type) {
	case float64:
		if !isFinite(typed) {
			return nil, true
		}
		return typed, false
	case float32:
		if !isFinite(float64(typed)) {
			return nil, true
		}
		return typed, false
	case time.Time:
		return typed.UTC().Format(weighDateLayout), false
	case map[string]any:
		return normalizeAnyMap(typed)
	case map[any]any:
		return normalizeAnyAnyMap(typed)
	case []any:
		return normalizeAnySlice(typed)
	default:
		return v, false
	}
}

func normalizeAnyAnyMap(m map[any]any) (map[string]any, bool) {
	out := make(map[string]any, len(m))
	for k, val := range m {
		norm, nonFinite := normalizeYAMLValue(val)
		if nonFinite {
			return nil, true
		}
		out[fmt.Sprint(k)] = norm
	}
	return out, false
}

func normalizeAnySlice(s []any) ([]any, bool) {
	out := make([]any, len(s))
	for i, val := range s {
		norm, nonFinite := normalizeYAMLValue(val)
		if nonFinite {
			return nil, true
		}
		out[i] = norm
	}
	return out, false
}

func validateNoNULOrInvalidUTF8(v any) error {
	if v == nil {
		return nil
	}
	return validateReflectValue(reflect.ValueOf(v))
}

func validateReflectValue(val reflect.Value) error {
	if !val.IsValid() {
		return nil
	}
	kind := val.Kind()
	if kind == reflect.String {
		return validateStringContent(val.String())
	}
	if kind == reflect.Pointer || kind == reflect.Interface {
		if val.IsNil() {
			return nil
		}
		return validateReflectValue(val.Elem())
	}
	if kind == reflect.Slice {
		return validateReflectSlice(val)
	}
	if kind == reflect.Array {
		return validateReflectSeq(val)
	}
	if kind == reflect.Map {
		return validateReflectMap(val)
	}
	if kind == reflect.Struct {
		return validateReflectStruct(val)
	}
	return nil
}

func validateStringContent(s string) error {
	if strings.IndexByte(s, 0) >= 0 {
		return errYAMLNULByte
	}
	if !utf8.ValidString(s) {
		return errYAMLInvalidUTF8
	}
	return nil
}

func validateReflectSlice(val reflect.Value) error {
	if val.IsNil() {
		return nil
	}
	if val.Type().Elem().Kind() == reflect.Uint8 {
		raw := val.Bytes()
		if bytes.IndexByte(raw, 0) >= 0 {
			return errYAMLNULByte
		}
		if !utf8.Valid(raw) {
			return errYAMLInvalidUTF8
		}
		return nil
	}
	return validateReflectSeq(val)
}

func validateReflectSeq(val reflect.Value) error {
	for i := range val.Len() {
		if err := validateReflectValue(val.Index(i)); err != nil {
			return err
		}
	}
	return nil
}

func validateReflectMap(val reflect.Value) error {
	if val.IsNil() {
		return nil
	}
	iter := val.MapRange()
	for iter.Next() {
		if err := validateReflectValue(iter.Key()); err != nil {
			return err
		}
		if err := validateReflectValue(iter.Value()); err != nil {
			return err
		}
	}
	return nil
}

func validateReflectStruct(val reflect.Value) error {
	for i := range val.NumField() {
		if err := validateReflectValue(val.Field(i)); err != nil {
			return err
		}
	}
	return nil
}
