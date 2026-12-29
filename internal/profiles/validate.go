package profiles

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

// HasErrors reports whether any message in msgs has severity "error".
// msgs: The slice of validation and plausibility messages to inspect.
func HasErrors(msgs []Message) bool {
	for _, m := range msgs {
		if m.Severity == SeverityError {
			return true
		}
	}
	return false
}

// IsHTTPSURL reports whether s is an https address with a host, without user info, spaces or control characters
// and of at most 2048 bytes.
// s: The address to check.
func IsHTTPSURL(s string) bool {
	if len(s) > maxURLBytes || !strings.HasPrefix(s, "https://") ||
		strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	parsed, err := url.Parse(s)
	return err == nil && parsed.User == nil && parsed.Hostname() != ""
}

// ValidatePilot validates a pilot profile payload and optionally warns on an unknown home base.
// data: The pilot profile fields to validate.
// knownAerodrome: Optional predicate returning true when an ICAO code exists in the active seed.
func ValidatePilot(data PilotData, knownAerodrome func(string) bool) []Message {
	msgs := make([]Message, 0)
	if data.HomeBase == nil {
		return msgs
	}
	trimmed := strings.TrimSpace(*data.HomeBase)
	if trimmed == "" {
		return msgs
	}
	if !IsValidICAO(trimmed) {
		msgs = append(msgs, errMsg("invalid_home_base", "home_base",
			"home_base must be a 4-character uppercase ICAO code"))
		return msgs
	}
	if knownAerodrome != nil && !knownAerodrome(trimmed) {
		msgs = append(msgs, warnMsg("unknown_home_base", "home_base",
			"home_base is not in the active reference seed"))
	}
	return msgs
}

// ValidatePersonalMinima validates personal minima against embedded RED boundaries and raise-only floors.
// data: The personal minima and fuel margin values to validate.
// activeTypeCrosswindLimits: Optional max demonstrated crosswind limits in knots of the user's aircraft types.
func ValidatePersonalMinima(data PersonalMinimaData, activeTypeCrosswindLimits []float64) []Message {
	return ValidatePersonalMinimaWithRules(data, activeTypeCrosswindLimits, rules.MustLoad())
}

// ValidatePersonalMinimaWithRules validates personal minima against loadedRules RED boundaries and raise-only floors.
// data: The personal minima and fuel margin values to validate.
// activeTypeCrosswindLimits: Optional max demonstrated crosswind limits in knots of the user's aircraft types.
// loadedRules: The validated briefing rules providing fixed RED boundaries; falls back to embedded rules if nil.
func ValidatePersonalMinimaWithRules(
	data PersonalMinimaData,
	activeTypeCrosswindLimits []float64,
	loadedRules *rules.Rules,
) []Message {
	if loadedRules == nil {
		loadedRules = rules.MustLoad()
	}
	fixed := loadedRules.Fixed
	msgs := make([]Message, 0)
	pm := data.PersonalMinima
	fm := data.FuelMargins

	msgs = append(msgs, validateWeatherMinima(pm, fixed)...)
	msgs = append(msgs, validateFuelMargins(fm)...)

	for _, limit := range activeTypeCrosswindLimits {
		if limit > 0 && float64(pm.CrosswindGreenMaxKt) >= limit-fixed.AircraftCrosswindRedMarginKt {
			msgs = append(msgs, warnMsg(
				"personal_exceeds_aircraft_red",
				"personal_minima.crosswind_green_max_kt",
				"personal crosswind limit reaches or exceeds an active aircraft crosswind RED boundary",
			))
			break
		}
	}
	return msgs
}

func validateWeatherMinima(pm PersonalMinimaThresholds, fixed rules.FixedLimits) []Message {
	msgs := make([]Message, 0)
	minVisibilityKm := float64(fixed.VisibilityLegalRedM) / metersPerKilometer
	maxTailwindKt := int(math.Round(fixed.TailwindSafetyRedKt))
	maxSurfaceWindKt := int(math.Round(fixed.SurfaceWindSafetyRedKt))
	maxGustSpreadKt := int(math.Round(fixed.GustSpreadSafetyRedKt))

	if pm.CeilingAALGreenMinFt < fixed.CeilingLegalRedFt {
		msgs = append(msgs, errMsg("below_red_boundary", "personal_minima.ceiling_aal_green_min_ft",
			fmt.Sprintf("ceiling_aal_green_min_ft must be at least %d ft", fixed.CeilingLegalRedFt)))
	}
	if !isFinite(pm.VisibilityGreenMinKm) || pm.VisibilityGreenMinKm < minVisibilityKm {
		msgs = append(msgs, errMsg("below_red_boundary", "personal_minima.visibility_green_min_km",
			fmt.Sprintf("visibility_green_min_km must be at least %.1f km", minVisibilityKm)))
	}
	if pm.CrosswindGreenMaxKt < 0 {
		msgs = append(msgs, errMsg(codeInvalidMinima, "personal_minima.crosswind_green_max_kt",
			"crosswind_green_max_kt must be non-negative"))
	}
	if pm.TailwindGreenMaxKt < 0 || pm.TailwindGreenMaxKt > maxTailwindKt {
		msgs = append(msgs, errMsg(codeExceedsRedBoundary, "personal_minima.tailwind_green_max_kt",
			fmt.Sprintf("tailwind_green_max_kt must be between 0 and %d kt", maxTailwindKt)))
	}
	if pm.SurfaceWindGreenMaxKt < 0 || pm.SurfaceWindGreenMaxKt > maxSurfaceWindKt {
		msgs = append(msgs, errMsg(codeExceedsRedBoundary, "personal_minima.surface_wind_green_max_kt",
			fmt.Sprintf("surface_wind_green_max_kt must be between 0 and %d kt", maxSurfaceWindKt)))
	}
	if pm.GustSpreadGreenMaxKt < 0 || pm.GustSpreadGreenMaxKt > maxGustSpreadKt {
		msgs = append(msgs, errMsg(codeExceedsRedBoundary, "personal_minima.gust_spread_green_max_kt",
			fmt.Sprintf("gust_spread_green_max_kt must be between 0 and %d kt", maxGustSpreadKt)))
	}
	if !isFinite(pm.TempDewpointSpreadGreenMinC) || pm.TempDewpointSpreadGreenMinC < 0 {
		msgs = append(msgs, errMsg(codeInvalidMinima, "personal_minima.temp_dewpoint_spread_green_min_c",
			"temp_dewpoint_spread_green_min_c must be non-negative"))
	}
	if pm.HeadwindEnrouteGreenMaxKt != nil &&
		(*pm.HeadwindEnrouteGreenMaxKt < 0 || *pm.HeadwindEnrouteGreenMaxKt > MaxHeadwindEnrouteGreenKt) {
		msgs = append(msgs, errMsg(codeExceedsRedBoundary, "personal_minima.headwind_enroute_green_max_kt",
			fmt.Sprintf("headwind_enroute_green_max_kt must be between 0 and %d kt", MaxHeadwindEnrouteGreenKt)))
	}
	if pm.CloudClearanceMarginFt != nil && *pm.CloudClearanceMarginFt < 0 {
		msgs = append(msgs, errMsg(codeInvalidMinima, "personal_minima.cloud_clearance_margin_ft",
			"cloud_clearance_margin_ft must be non-negative"))
	}
	return msgs
}

func validateFuelMargins(fm FuelMargins) []Message {
	msgs := make([]Message, 0)
	if !isFinite(fm.ContingencyPct) || fm.ContingencyPct < MinContingencyPct || fm.ContingencyPct > MaxContingencyPct {
		msgs = append(msgs, errMsg(codeBelowRaiseOnlyFloor, "fuel_margins.contingency_pct",
			fmt.Sprintf("contingency_pct must be between %.0f and %.0f", MinContingencyPct, MaxContingencyPct)))
	}
	if fm.ExtraMarginMin < 0 {
		msgs = append(msgs, errMsg(codeBelowRaiseOnlyFloor, "fuel_margins.extra_margin_min",
			"extra_margin_min must be non-negative"))
	}
	if fm.FinalReserveMin < MinFinalReserveMin {
		msgs = append(msgs, errMsg(codeBelowRaiseOnlyFloor, "fuel_margins.final_reserve_min",
			fmt.Sprintf("final_reserve_min must be at least %d min", MinFinalReserveMin)))
	}
	return msgs
}

// ValidateAircraftType validates an aircraft type's identity, limitations, fuel, speeds and cruise data.
// code: The aircraft type code.
// name: The human-readable aircraft type name.
// data: The typed aircraft type payload.
func ValidateAircraftType(code string, name string, data AircraftTypeData) []Message {
	return ValidateAircraftTypeWithBaselines(code, name, data, FuelAllowanceBaselines{})
}

// ValidateAircraftTypeWithBaselines validates an aircraft type including raise-only fuel baselines.
// code: The aircraft type code.
// name: The human-readable aircraft type name.
// data: The typed aircraft type payload.
// baselines: Historical raise-only POH fuel floors established by earlier revisions.
func ValidateAircraftTypeWithBaselines(
	code string,
	name string,
	data AircraftTypeData,
	baselines FuelAllowanceBaselines,
) []Message {
	msgs := make([]Message, 0)
	if !isValidCode(strings.TrimSpace(code)) {
		msgs = append(msgs, errMsg("invalid_aircraft_code", fieldCode,
			"code must be 1 to 32 uppercase letters, digits, hyphens and underscores, "+
				"starting with a letter or digit"))
	}
	if strings.TrimSpace(name) == "" {
		msgs = append(msgs, errMsg("invalid_aircraft_name", fieldName, "name is required"))
	}

	msgs = append(msgs, validateTypeIdentity(data.Identity)...)
	msgs = append(msgs, validateTypeLimitations(data.Limitations)...)
	msgs = append(msgs, validateTypeFuel(data.Fuel, data.Sources, baselines)...)
	msgs = append(msgs, validateTypeSpeeds(data.Limitations.VSpeeds)...)
	msgs = append(msgs, validateTypeCruise(data.CruiseDefault, data.CruiseProfiles)...)
	if hasNonFiniteAny(data.Sources) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "sources", "sources contains non-finite number"))
	}
	return msgs
}

// ExtractFuelAllowanceBaselines derives raise-only taxi and landing fuel baselines from
// confirmed revisions ordered from oldest to newest, using only explicit POH values and
// keeping the newest confirmed revision that declares each baseline.
// revs: Revisions of an aircraft type in ascending rev_no order.
func ExtractFuelAllowanceBaselines(revs []RevisionFuelRecord) FuelAllowanceBaselines {
	var taxiBaseline *float64
	var landingBaseline *float64

	for _, rev := range revs {
		if rev.Status != "confirmed" {
			continue
		}
		var data AircraftTypeData
		if err := json.Unmarshal(rev.Data, &data); err != nil {
			continue
		}
		srcTaxi, _ := extractSourceBaselineFloat(data.Sources, sourceKeyPOHTaxiFuelL, fieldSourcesPOHTaxiFuelL)
		if explicitTaxi := maxOptFloat(data.Fuel.POHTaxiFuelL, srcTaxi); explicitTaxi != nil {
			taxiBaseline = explicitTaxi
		}
		srcLanding, _ := extractSourceBaselineFloat(
			data.Sources,
			sourceKeyPOHLandingAllowanceL,
			fieldSourcesPOHLandingAllowanceL,
		)
		if explicitLanding := maxOptFloat(data.Fuel.POHLandingAllowanceL, srcLanding); explicitLanding != nil {
			landingBaseline = explicitLanding
		}
	}

	return FuelAllowanceBaselines{
		TaxiFuelL:         taxiBaseline,
		LandingAllowanceL: landingBaseline,
	}
}

func validateTypeIdentity(id *AircraftTypeIdentity) []Message {
	if id == nil {
		return nil
	}
	msgs := make([]Message, 0)
	if id.WTC != nil && !isValidWTC(strings.TrimSpace(*id.WTC)) {
		msgs = append(msgs, errMsg(codeInvalidWTC, "identity.wtc",
			"wtc must be one of L, M, H, or J"))
	}
	if id.ICAOTypeDesignator != nil && !isValidICAOTypeDesignator(strings.TrimSpace(*id.ICAOTypeDesignator)) {
		msgs = append(msgs, errMsg(codeInvalidICAOTypeDesignator, "identity.icao_type_designator",
			"icao_type_designator must be 2 to 4 uppercase characters starting with a letter"))
	}
	if hasNonFiniteAny(id.VariantCruiseVerified) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "identity.variant_cruise_verified",
			"variant_cruise_verified contains a non-finite number"))
	}
	if hasNonFiniteAny(id.POHRef) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "identity.poh_ref",
			"poh_ref contains a non-finite number"))
	}
	return msgs
}

func validateTypeLimitations(lim AircraftTypeLimitations) []Message {
	msgs := make([]Message, 0)
	xwind := lim.MaxDemonstratedCrosswindKt
	if !isFinite(xwind) || xwind <= 0 || xwind > MaxCrosswindLimitKt {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, fieldMaxDemoCrosswind,
			"max_demonstrated_crosswind_kt must be greater than 0 and at most 60 kt"))
	} else if xwind < MinUsualCrosswindKt || xwind > MaxUsualCrosswindKt {
		msgs = append(msgs, warnMsg("unusual_crosswind_limit", fieldMaxDemoCrosswind,
			"max demonstrated crosswind is outside the usual 5 to 30 kt SEP range"))
	}

	if !isFinite(lim.MTOWKg) || lim.MTOWKg <= 0 || lim.MTOWKg > MaxMTOWKg {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, fieldMTOWKg,
			"mtow_kg must be greater than 0 and at most 5700 kg"))
	}
	if lim.MaxRampKg != nil {
		if !isFinite(*lim.MaxRampKg) || *lim.MaxRampKg <= 0 || (isFinite(lim.MTOWKg) && *lim.MaxRampKg < lim.MTOWKg) {
			msgs = append(msgs, errMsg(codeInvalidAircraftBounds, fieldMaxRampKg,
				"max_ramp_kg must be at least mtow_kg"))
		}
	}
	msgs = append(msgs, checkOptPositiveFloat(lim.MaxLandingKg, "limitations.max_landing_kg")...)
	msgs = append(msgs, checkOptNonNegativeFloat(lim.MaxBaggageKg, "limitations.max_baggage_kg")...)
	msgs = append(msgs, checkOptNonNegativeFloat(lim.MTOWNativeLb, "limitations.mtow_native_lb")...)
	msgs = append(msgs, checkOptNonNegativeFloat(lim.MTOWNativeKg, "limitations.mtow_native_kg")...)
	msgs = append(msgs, checkOptNonNegativeFloat(lim.MaxRampNativeLb, "limitations.max_ramp_native_lb")...)
	msgs = append(msgs, checkOptNonNegativeFloat(lim.MaxBaggageNativeLb, "limitations.max_baggage_native_lb")...)
	msgs = append(msgs, checkOptPositiveInt(lim.ServiceCeilingFt, "limitations.service_ceiling_ft")...)
	msgs = append(msgs, checkOptPositiveInt(lim.AbsoluteCeilingFt, "limitations.absolute_ceiling_ft")...)
	msgs = append(msgs, checkOptPositiveInt(lim.MaxOperatingAltitudeFt, "limitations.max_operating_altitude_ft")...)
	return msgs
}

func validateTypeFuel(f AircraftTypeFuel, sources map[string]any, baselines FuelAllowanceBaselines) []Message {
	msgs := validateTypeFuelCapacity(f)
	if f.TaxiFuelL != nil && (!isFinite(*f.TaxiFuelL) || *f.TaxiFuelL < 0) {
		msgs = append(msgs, errMsg(codeBelowRaiseOnlyFloor, fieldTaxiFuelL, "taxi_fuel_l must be non-negative"))
	}
	if f.LandingAllowanceL != nil && (!isFinite(*f.LandingAllowanceL) || *f.LandingAllowanceL < 0) {
		msgs = append(msgs, errMsg(codeBelowRaiseOnlyFloor, fieldLandingAllowanceL,
			"landing_allowance_l must be non-negative"))
	}
	msgs = append(msgs, validateRaiseOnlyFuelAllowances(f, sources, baselines)...)
	if f.FuelDensityKgPerL != nil && (!isFinite(*f.FuelDensityKgPerL) || *f.FuelDensityKgPerL <= 0) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, fieldFuelDensity,
			"fuel_density_kg_per_l must be greater than 0"))
	}
	msgs = append(msgs, checkOptNonNegativeFloat(f.TotalNativeGal, "fuel.total_native_gal")...)
	msgs = append(msgs, checkOptNonNegativeFloat(f.TotalPerTankL, "fuel.total_per_tank_l")...)
	msgs = append(msgs, checkOptNonNegativeFloat(f.UnusableNativeGal, "fuel.unusable_native_gal")...)
	msgs = append(msgs, checkOptNonNegativeFloat(f.UnusablePerTankL, "fuel.unusable_per_tank_l")...)
	msgs = append(msgs, checkOptNonNegativeFloat(f.UsableNativeGal, "fuel.usable_native_gal")...)
	msgs = append(msgs, checkOptNonNegativeFloat(f.UsablePerTankL, "fuel.usable_per_tank_l")...)
	msgs = append(msgs, checkOptNonNegativeFloat(f.TaxiFuelNativeLb, "fuel.taxi_fuel_native_lb")...)
	if hasNonFiniteAny(f.AlternateFuel) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "fuel.alternate_fuel",
			"alternate_fuel contains a non-finite number"))
	}
	return msgs
}

func validateRaiseOnlyFuelAllowances(
	f AircraftTypeFuel,
	sources map[string]any,
	baselines FuelAllowanceBaselines,
) []Message {
	msgs := make([]Message, 0)
	pohTaxi, pohTaxiMsgs := validateOptionalBaselineFloat(f.POHTaxiFuelL, fieldPOHTaxiFuelL)
	pohLanding, pohLandingMsgs := validateOptionalBaselineFloat(f.POHLandingAllowanceL, fieldPOHLandingAllowanceL)
	srcTaxi, srcTaxiMsgs := extractSourceBaselineFloat(sources, sourceKeyPOHTaxiFuelL, fieldSourcesPOHTaxiFuelL)
	srcLanding, srcLandingMsgs := extractSourceBaselineFloat(
		sources,
		sourceKeyPOHLandingAllowanceL,
		fieldSourcesPOHLandingAllowanceL,
	)
	msgs = append(msgs, pohTaxiMsgs...)
	msgs = append(msgs, pohLandingMsgs...)
	msgs = append(msgs, srcTaxiMsgs...)
	msgs = append(msgs, srcLandingMsgs...)

	taxiFloor := maxOptFloat(baselines.TaxiFuelL, pohTaxi, srcTaxi)
	if taxiFloor != nil {
		msgs = append(msgs, checkFuelRaiseOnlyFloor(f.TaxiFuelL, *taxiFloor, fieldTaxiFuelL)...)
	}
	landingFloor := maxOptFloat(baselines.LandingAllowanceL, pohLanding, srcLanding)
	if landingFloor != nil {
		msgs = append(msgs, checkFuelRaiseOnlyFloor(f.LandingAllowanceL, *landingFloor, fieldLandingAllowanceL)...)
	}
	return msgs
}

func validateOptionalBaselineFloat(v *float64, field string) (*float64, []Message) {
	if v == nil {
		return nil, nil
	}
	if !isFinite(*v) || *v < 0 {
		return nil, []Message{errMsg(codeInvalidAircraftBounds, field, field+" must be non-negative")}
	}
	val := *v
	return &val, nil
}

func extractSourceBaselineFloat(sources map[string]any, key string, field string) (*float64, []Message) {
	if len(sources) == 0 {
		return nil, nil
	}
	raw, exists := sources[key]
	if !exists || raw == nil {
		return nil, nil
	}
	v, ok := extractFloatValue(raw)
	if !ok || v < 0 {
		return nil, []Message{errMsg(codeInvalidAircraftBounds, field, field+" must be a non-negative number")}
	}
	return &v, nil
}

func maxOptFloat(values ...*float64) *float64 {
	var best *float64
	for _, v := range values {
		if v == nil || !isFinite(*v) || *v < 0 {
			continue
		}
		if best == nil || *v > *best {
			val := *v
			best = &val
		}
	}
	return best
}

func checkFuelRaiseOnlyFloor(val *float64, floor float64, field string) []Message {
	if val == nil {
		return []Message{errMsg(codeBelowRaiseOnlyFloor, field,
			fmt.Sprintf("%s must be at least %.2f l", field, floor))}
	}
	if isFinite(*val) && *val >= 0 && *val < floor {
		return []Message{errMsg(codeBelowRaiseOnlyFloor, field,
			fmt.Sprintf("%s must be at least %.2f l", field, floor))}
	}
	return nil
}

func validateTypeFuelCapacity(f AircraftTypeFuel) []Message {
	msgs := make([]Message, 0)
	totalValid := isFinite(f.TotalL) && f.TotalL > 0
	usableValid := isFinite(f.UsableL) && f.UsableL > 0
	unusableValid := isFinite(f.UnusableL) && f.UnusableL >= 0

	if !totalValid {
		msgs = append(msgs, errMsg(codeInconsistentFuel, fieldFuelTotalL, "total_l must be greater than 0"))
	}
	if !usableValid {
		msgs = append(msgs, errMsg(codeInconsistentFuel, fieldFuelUsableL, "usable_l must be greater than 0"))
	}
	if !unusableValid {
		msgs = append(msgs, errMsg(codeInconsistentFuel, fieldFuelUnusableL, "unusable_l must be non-negative"))
	}
	if totalValid && usableValid && f.UsableL > f.TotalL {
		msgs = append(msgs, errMsg(codeInconsistentFuel, fieldFuelUsableL, "usable_l cannot exceed total_l"))
	}
	if totalValid && unusableValid && f.UnusableL > f.TotalL {
		msgs = append(msgs, errMsg(codeInconsistentFuel, fieldFuelUnusableL, "unusable_l cannot exceed total_l"))
	}
	if totalValid && usableValid && unusableValid && math.Abs((f.UsableL+f.UnusableL)-f.TotalL) > FuelToleranceL {
		msgs = append(msgs, errMsg(codeInconsistentFuel, fieldFuel,
			"usable_l plus unusable_l must equal total_l within 0.5 l"))
	}
	return msgs
}

func validateTypeSpeeds(vSpeeds map[string]any) []Message {
	if len(vSpeeds) == 0 {
		return nil
	}
	msgs := make([]Message, 0)
	if hasNonFiniteAny(vSpeeds) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "limitations.v_speeds",
			"v_speeds contains a non-finite number"))
	}

	speedKeys := []string{fieldVsoKIAS, fieldVs1KIAS, fieldVnoKIAS, fieldVneKIAS}
	vals := make(map[string]float64, len(speedKeys))
	for _, key := range speedKeys {
		raw, exists := vSpeeds[key]
		if !exists || raw == nil {
			continue
		}
		v, ok := extractFloatValue(raw)
		if !ok || v <= 0 {
			msgs = append(msgs, errMsg(codeInvalidAircraftBounds, fieldVSpeedsPrefix+key,
				key+" must be a positive number"))
			continue
		}
		vals[key] = v
	}
	vso, hasVso := vals[fieldVsoKIAS]
	vs1, hasVs1 := vals[fieldVs1KIAS]
	vno, hasVno := vals[fieldVnoKIAS]
	vne, hasVne := vals[fieldVneKIAS]
	if hasVso && hasVs1 && vso > vs1 {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, fieldVSpeedsPrefix+fieldVsoKIAS,
			"vso_kias must not exceed vs1_kias"))
	}
	if hasVno && hasVne && vno >= vne {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, fieldVSpeedsPrefix+fieldVnoKIAS,
			"vno_kias must be less than vne_kias"))
	}
	return msgs
}

// checkDefaultCruiseProfile warns about a default profile which is none of the tables, as no flight can take it.
func checkDefaultCruiseProfile(cd AircraftTypeCruiseDefault, cp *AircraftTypeCruiseProfiles) []Message {
	if cd.Profile == nil {
		return nil
	}
	if cp != nil {
		if _, ok := cp.Profiles[*cd.Profile]; ok {
			return nil
		}
	}
	return []Message{warnMsg("unknown_default_cruise_profile", "cruise_default.profile",
		fmt.Sprintf("cruise_profiles.profiles has no %q", *cd.Profile))}
}

func validateTypeCruise(cd AircraftTypeCruiseDefault, cp *AircraftTypeCruiseProfiles) []Message {
	msgs := make([]Message, 0)
	if !isFinite(cd.TASKt) || cd.TASKt <= 0 {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "cruise_default.tas_kt",
			"cruise_default.tas_kt must be greater than 0"))
	}
	if !isFinite(cd.FuelFlowLH) || cd.FuelFlowLH <= 0 {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "cruise_default.fuel_flow_l_h",
			"cruise_default.fuel_flow_l_h must be greater than 0"))
	}
	if cd.ReferencePressureAltFt != nil && !isFinite(*cd.ReferencePressureAltFt) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "cruise_default.reference_pressure_alt_ft",
			"reference_pressure_alt_ft must be finite"))
	}
	msgs = append(msgs, checkOptPositiveFloat(cd.FuelFlowGPH, "cruise_default.fuel_flow_gph")...)
	msgs = append(msgs, checkOptPositiveFloat(cd.RPM, "cruise_default.rpm")...)
	msgs = append(msgs, checkOptPositiveFloat(cd.MPInHg, "cruise_default.mp_in_hg")...)
	msgs = append(msgs, checkDefaultCruiseProfile(cd, cp)...)

	if cp == nil {
		return msgs
	}
	if hasNonFiniteAny(cp.Notes) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "cruise_profiles.notes",
			"cruise_profiles.notes contains a non-finite number"))
	}
	if hasNonFiniteAny(cp.WheelFairingsAdjustmentKt) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "cruise_profiles.wheel_fairings_adjustment_kt",
			"cruise_profiles.wheel_fairings_adjustment_kt contains a non-finite number"))
	}
	if hasNonFiniteAny(cp.NonISACorrection) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, "cruise_profiles.non_isa_correction",
			"cruise_profiles.non_isa_correction contains a non-finite number"))
	}
	if len(cp.Profiles) == 0 {
		return msgs
	}
	keys := make([]string, 0, len(cp.Profiles))
	for k := range cp.Profiles {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, key := range keys {
		msgs = append(msgs, validateCruiseProfile(key, cp.Profiles[key])...)
	}
	return msgs
}

func validateCruiseProfile(key string, prof AircraftCruiseProfile) []Message {
	msgs := make([]Message, 0)
	prefix := fieldCruiseProfPrefix + key
	if prof.Label == nil || strings.TrimSpace(*prof.Label) == "" {
		msgs = append(msgs, errMsg(codeMissingField, prefix+".label", "cruise profile label is required"))
	}
	msgs = append(msgs, checkOptPositiveFloat(prof.FuelFlowGPH, prefix+".fuel_flow_gph")...)
	msgs = append(msgs, checkOptPositiveFloat(prof.FuelFlowLH, prefix+".fuel_flow_l_h")...)
	msgs = append(msgs, checkOptPositiveFloat(prof.FuelFlowSkyDemonLH, prefix+".fuel_flow_skydemon_l_h")...)
	if hasNonFiniteAny(prof.PowerPct) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, prefix+".power_pct",
			"cruise profile power_pct contains a non-finite number"))
	}

	pointsField := prefix + fieldPointsSuffix
	if len(prof.Points) == 0 {
		return append(msgs, errMsg(codeInvalidAircraftBounds, pointsField,
			"cruise profile must contain at least one altitude point"))
	}
	validPoints := 0
	for _, pt := range prof.Points {
		pointMsgs, usable := validateCruisePoint(pointsField, pt)
		msgs = append(msgs, pointMsgs...)
		if usable {
			validPoints++
		}
	}
	if validPoints == 0 {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, pointsField,
			"cruise profile must have at least one point with positive tas_kt and fuel_flow_l_h"))
	}
	return msgs
}

// validateCruisePoint checks one altitude point of a cruise profile and reports whether it gives a speed and a fuel flow.
func validateCruisePoint(field string, pt map[string]any) ([]Message, bool) {
	if hasNonFiniteAny(pt) {
		return []Message{errMsg(codeInvalidAircraftBounds, field, "cruise point contains a non-finite number")}, false
	}
	var msgs []Message
	tas, hasTas, tasValid := inspectPointPositiveFloat(pt, "tas_kt")
	if hasTas && !tasValid {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, field, "cruise point tas_kt must be greater than 0"))
	}
	ff, hasFF, ffValid := inspectPointPositiveFloat(pt, "fuel_flow_l_h")
	if hasFF && !ffValid {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, field,
			"cruise point fuel_flow_l_h must be greater than 0"))
	}
	// a speed without an altitude would be left out of the arrival times without a message
	if altitude, ok := extractFloatValue(pt["pressure_alt_ft"]); hasTas &&
		(!ok || altitude < minPressureAltFt || altitude > maxPressureAltFt) {
		msgs = append(msgs, errMsg(codeInvalidAircraftBounds, field, fmt.Sprintf(
			"cruise point with tas_kt needs pressure_alt_ft from %d to %d", minPressureAltFt, maxPressureAltFt)))
	}
	return msgs, hasTas && tasValid && tas > 0 && hasFF && ffValid && ff > 0
}

func inspectPointPositiveFloat(pt map[string]any, key string) (float64, bool, bool) {
	raw, exists := pt[key]
	if !exists || raw == nil {
		return 0, false, false
	}
	v, ok := extractFloatValue(raw)
	return v, true, ok && v > 0
}

// ValidateRegistration validates a registration's identifier, fuel flow factor, empty W&B and weighing date.
// registration: The aircraft registration string (for example "OE-TST").
// data: The typed registration payload.
// typeMTOWKg: The parent aircraft type's MTOW in kg, or 0 if not set on the type.
// nowUTC: The current UTC timestamp used to validate weighing_date.
func ValidateRegistration(registration string, data RegistrationData, typeMTOWKg float64, nowUTC time.Time) []Message {
	msgs := make([]Message, 0)
	if !isValidRegistration(strings.TrimSpace(registration)) {
		msgs = append(msgs, errMsg("invalid_registration", KindRegistration,
			"registration must be 2 to 16 uppercase alphanumeric or hyphen characters"))
	}

	if data.FuelFlowFactorPct != nil {
		factor := *data.FuelFlowFactorPct
		if !isFinite(factor) || factor < 0 {
			msgs = append(msgs, errMsg(codeBelowRaiseOnlyFloor, fieldFuelFlowFactorPct,
				"fuel_flow_factor_pct must be non-negative"))
		} else if factor > HighFuelFlowFactorPct {
			msgs = append(msgs, warnMsg("high_fuel_flow_factor", fieldFuelFlowFactorPct,
				"fuel_flow_factor_pct exceeds 30%"))
		}
	}

	msgs = append(msgs, validateRegistrationWB(data.WeightAndBalance, typeMTOWKg, nowUTC)...)
	if hasNonFiniteAny(data.FPLFields) {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, "fpl_fields", "fpl_fields contains non-finite number"))
	}
	if hasNonFiniteAny(data.Sources) {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, "sources", "sources contains non-finite number"))
	}
	return msgs
}

func validateRegistrationWB(wb RegistrationWeightAndBalance, typeMTOWKg float64, nowUTC time.Time) []Message {
	msgs := make([]Message, 0)
	if !isFinite(wb.EmptyMassKg) || wb.EmptyMassKg <= 0 {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, fieldEmptyMassKg,
			"empty_mass_kg must be greater than 0"))
	} else if typeMTOWKg > 0 && wb.EmptyMassKg >= typeMTOWKg {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, fieldEmptyMassKg,
			"empty_mass_kg must be less than parent aircraft type mtow_kg"))
	}

	if !isFinite(wb.EmptyArmM) || wb.EmptyArmM <= 0 || wb.EmptyArmM > MaxEmptyArmM {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, fieldEmptyArmM,
			"empty_arm_m must be greater than 0 and at most 20.0 m"))
	} else if wb.EmptyArmM < MinUsualEmptyArmM || wb.EmptyArmM > MaxUsualEmptyArmM {
		msgs = append(msgs, warnMsg("unusual_empty_arm", fieldEmptyArmM,
			"empty_arm_m is outside the usual 0.2 to 5.0 m range"))
	}

	if wb.EmptyMomentKgM != nil && (!isFinite(*wb.EmptyMomentKgM) || *wb.EmptyMomentKgM < 0) {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, fieldEmptyMomentKgM,
			"empty_moment_kg_m must be non-negative"))
	}
	msgs = append(msgs, checkOptNonNegativeFloat(wb.EmptyMassLb, "weight_and_balance.empty_mass_lb")...)
	msgs = append(msgs, checkOptNonNegativeFloat(wb.EmptyArmIn, "weight_and_balance.empty_arm_in")...)
	msgs = append(msgs, checkOptNonNegativeFloat(wb.EmptyArmComputedM, "weight_and_balance.empty_arm_computed_m")...)
	msgs = append(msgs, checkOptNonNegativeFloat(wb.EmptyArmComputedIn, "weight_and_balance.empty_arm_computed_in")...)
	msgs = append(msgs, checkOptNonNegativeFloat(wb.EmptyMomentInLb, "weight_and_balance.empty_moment_in_lb")...)
	if hasNonFiniteAny(wb.WeighingDoc) {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, "weight_and_balance.weighing_doc",
			"weighing_doc contains a non-finite number"))
	}
	if hasNonFiniteAny(wb.WBExcelCrosscheck) {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, "weight_and_balance.wb_excel_crosscheck",
			"wb_excel_crosscheck contains a non-finite number"))
	}
	if hasNonFiniteAny(wb.SkyDemonCrosscheck) {
		msgs = append(msgs, errMsg(codeImplausibleEmptyWB, "weight_and_balance.skydemon_crosscheck",
			"skydemon_crosscheck contains a non-finite number"))
	}
	msgs = append(msgs, validateRegistrationWeighingDate(wb.WeighingDate, nowUTC)...)
	return msgs
}

func validateRegistrationWeighingDate(rawDate *string, nowUTC time.Time) []Message {
	if rawDate == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*rawDate)
	if trimmed == "" {
		return nil
	}
	parsed, err := time.Parse(weighDateLayout, trimmed)
	if err != nil {
		return []Message{errMsg("invalid_weighing_date", fieldWeighingDate,
			"weighing_date must use YYYY-MM-DD format")}
	}
	today := time.Date(nowUTC.UTC().Year(), nowUTC.UTC().Month(), nowUTC.UTC().Day(), 0, 0, 0, 0, time.UTC)
	if parsed.After(today) {
		return []Message{errMsg("future_weighing_date", fieldWeighingDate,
			"weighing_date cannot be in the future")}
	}
	if parsed.Before(today.AddDate(-OldWeighingYears, 0, 0)) {
		return []Message{warnMsg("old_weighing_date", fieldWeighingDate,
			"weighing_date is more than 10 years old")}
	}
	return nil
}

// ExtractCrosswindLimitFromJSON reads max_demonstrated_crosswind_kt from stored aircraft type revision JSON.
// raw: The JSON bytes of an aircraft type revision.
func ExtractCrosswindLimitFromJSON(raw []byte) (float64, bool) {
	var data AircraftTypeData
	if err := json.Unmarshal(raw, &data); err != nil {
		return 0, false
	}
	if !isFinite(data.Limitations.MaxDemonstratedCrosswindKt) || data.Limitations.MaxDemonstratedCrosswindKt <= 0 {
		return 0, false
	}
	return data.Limitations.MaxDemonstratedCrosswindKt, true
}

// ExtractMTOWFromJSON reads mtow_kg from stored aircraft type revision JSON.
// raw: The JSON bytes of an aircraft type revision.
func ExtractMTOWFromJSON(raw []byte) (float64, bool) {
	var data AircraftTypeData
	if err := json.Unmarshal(raw, &data); err != nil {
		return 0, false
	}
	if !isFinite(data.Limitations.MTOWKg) || data.Limitations.MTOWKg <= 0 {
		return 0, false
	}
	return data.Limitations.MTOWKg, true
}

// IsValidICAO reports whether s is a 4-character uppercase ASCII alphanumeric ICAO code.
// s: The candidate ICAO code.
func IsValidICAO(s string) bool {
	if len(s) != icaoLength {
		return false
	}
	for i := range len(s) {
		ch := s[i]
		if (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') {
			return false
		}
	}
	return true
}

func isValidWTC(s string) bool {
	switch s {
	case "L", "M", "H", "J":
		return true
	default:
		return false
	}
}

func isValidICAOTypeDesignator(s string) bool {
	if len(s) < minICAOTDLength || len(s) > maxICAOTDLength {
		return false
	}
	if s[0] < 'A' || s[0] > 'Z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		ch := s[i]
		if (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') {
			return false
		}
	}
	return true
}

func isValidCode(s string) bool {
	if len(s) == 0 || len(s) > maxCodeLength {
		return false
	}
	for i := range len(s) {
		ch := s[i]
		isAlphaNum := (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && ch != '-' && ch != '_' {
			return false
		}
	}
	return true
}

func isValidRegistration(s string) bool {
	if len(s) < minRegLength || len(s) > maxRegLength {
		return false
	}
	for i := range len(s) {
		ch := s[i]
		if (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') && ch != '-' {
			return false
		}
	}
	return true
}

func errMsg(code string, field string, text string) Message {
	f := field
	return Message{Severity: SeverityError, Code: code, Field: &f, Message: text}
}

func warnMsg(code string, field string, text string) Message {
	f := field
	return Message{Severity: SeverityWarning, Code: code, Field: &f, Message: text}
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func checkOptPositiveFloat(v *float64, field string) []Message {
	if v == nil {
		return nil
	}
	if !isFinite(*v) || *v <= 0 {
		return []Message{errMsg(codeInvalidAircraftBounds, field, field+" must be greater than 0")}
	}
	return nil
}

func checkOptNonNegativeFloat(v *float64, field string) []Message {
	if v == nil {
		return nil
	}
	if !isFinite(*v) || *v < 0 {
		return []Message{errMsg(codeInvalidAircraftBounds, field, field+" must be non-negative")}
	}
	return nil
}

func checkOptPositiveInt(v *int, field string) []Message {
	if v == nil {
		return nil
	}
	if *v <= 0 {
		return []Message{errMsg(codeInvalidAircraftBounds, field, field+" must be greater than 0")}
	}
	return nil
}

func extractFloatValue(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if !isFinite(n) {
			return 0, false
		}
		return n, true
	case float32:
		f := float64(n)
		if !isFinite(f) {
			return 0, false
		}
		return f, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

func hasNonFiniteAny(v any) bool {
	switch typed := v.(type) {
	case float64:
		return !isFinite(typed)
	case float32:
		return !isFinite(float64(typed))
	case map[string]any:
		for _, val := range typed {
			if hasNonFiniteAny(val) {
				return true
			}
		}
	case map[any]any:
		for _, val := range typed {
			if hasNonFiniteAny(val) {
				return true
			}
		}
	case []any:
		for _, val := range typed {
			if hasNonFiniteAny(val) {
				return true
			}
		}
	}
	return false
}
