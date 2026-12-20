package profiles

const (
	// MaxImportBytes is the maximum allowed size of an imported YAML or JSON profile document (1 MiB).
	MaxImportBytes = 1 << 20
	// MaxStoredJSONBytes is the maximum allowed size of a canonicalized JSON revision payload (1 MiB).
	MaxStoredJSONBytes = 1 << 20

	// FormatVersion is the only supported profile import format version.
	FormatVersion = 1

	// SeverityError marks a blocking validation or plausibility failure.
	SeverityError Severity = "error"
	// SeverityWarning marks a non-blocking plausibility warning.
	SeverityWarning Severity = "warning"

	// KindPilot identifies a pilot profile document.
	KindPilot = "pilot"
	// KindMinima identifies a personal minima document.
	KindMinima = "minima"
	// KindAircraftType identifies an aircraft type document.
	KindAircraftType = "aircraft_type"
	// KindRegistration identifies an aircraft registration document.
	KindRegistration = "registration"

	// MinCeilingAALGreenFt is the fixed legal/safety RED ceiling boundary in feet AAL.
	MinCeilingAALGreenFt = 1500
	// MinVisibilityGreenKm is the fixed SERA.5001 RED visibility boundary in kilometers.
	MinVisibilityGreenKm = 5.0
	// MaxTailwindGreenKt is the fixed safety RED tailwind boundary in knots.
	MaxTailwindGreenKt = 10
	// MaxSurfaceWindGreenKt is the fixed safety RED surface wind boundary in knots.
	MaxSurfaceWindGreenKt = 25
	// MaxGustSpreadGreenKt is the fixed safety RED gust spread boundary in knots.
	MaxGustSpreadGreenKt = 15
	// MaxHeadwindEnrouteGreenKt is the fixed safety RED enroute headwind boundary in knots.
	MaxHeadwindEnrouteGreenKt = 25
	// AircraftCrosswindRedMarginKt is the margin subtracted from max demonstrated crosswind to obtain RED.
	AircraftCrosswindRedMarginKt = 3.0

	// MinContingencyPct is the raise-only floor for contingency fuel percentage.
	MinContingencyPct = 5.0
	// MaxContingencyPct is the upper plausibility bound for contingency fuel percentage.
	MaxContingencyPct = 100.0
	// MinFinalReserveMin is the raise-only floor for day-VFR final reserve fuel in minutes.
	MinFinalReserveMin = 30

	// MaxCrosswindLimitKt is the upper hard bound for max demonstrated crosswind in knots.
	MaxCrosswindLimitKt = 60.0
	// MaxMTOWKg is the upper hard bound for single-engine/light aircraft MTOW in kilograms.
	MaxMTOWKg = 5700.0
	// FuelToleranceL is the allowed arithmetic tolerance between usable+unusable and total fuel in liters.
	FuelToleranceL = 0.5
	// MinUsualCrosswindKt is the lower bound below which SEP crosswind limits trigger a plausibility warning.
	MinUsualCrosswindKt = 5.0
	// MaxUsualCrosswindKt is the upper bound above which SEP crosswind limits trigger a plausibility warning.
	MaxUsualCrosswindKt = 30.0
	// MaxEmptyArmM is the upper plausibility bound for empty CG arm in meters to detect mm/in unit mix-ups.
	MaxEmptyArmM = 20.0
	// MinUsualEmptyArmM is the lower usual bound for empty CG arm in meters.
	MinUsualEmptyArmM = 0.2
	// MaxUsualEmptyArmM is the upper usual bound for empty CG arm in meters.
	MaxUsualEmptyArmM = 5.0
	// HighFuelFlowFactorPct is the threshold above which fuel flow factor triggers a plausibility warning.
	HighFuelFlowFactorPct = 30.0
	// OldWeighingYears is the age in years beyond which a weighing report triggers a plausibility warning.
	OldWeighingYears = 10

	defaultCeilingAALGreenMinFt       = 2500
	defaultVisibilityGreenMinKm       = 8.0
	defaultCrosswindGreenMaxKt        = 10
	defaultTailwindGreenMaxKt         = 5
	defaultSurfaceWindGreenMaxKt      = 15
	defaultGustSpreadGreenMaxKt       = 10
	defaultTempDewpointSpreadGreenMin = 3.0
	defaultHeadwindEnrouteGreenMaxKt  = 15
	defaultCloudClearanceMarginFt     = 500
	defaultExtraMarginMin             = 0

	icaoLength      = 4
	minICAOTDLength = 2
	maxICAOTDLength = 4
	maxCodeLength   = 32
	minRegLength    = 2
	maxRegLength    = 16
	maxYAMLDepth    = 32
	maxYAMLNodes    = 20000
	weighDateLayout = "2006-01-02"

	codeInvalidYAML               = "invalid_yaml"
	codeYAMLAliasesForbidden      = "yaml_aliases_forbidden"
	codeYAMLTooComplex            = "yaml_too_complex"
	codeDocumentTooLarge          = "document_too_large"
	codeInvalidMinima             = "invalid_minima"
	codeMissingField              = "missing_required_field"
	codeExceedsRedBoundary        = "exceeds_red_boundary"
	codeBelowRaiseOnlyFloor       = "below_raise_only_floor"
	codeInvalidAircraftBounds     = "invalid_aircraft_bounds"
	codeInconsistentFuel          = "inconsistent_fuel_capacity"
	codeImplausibleEmptyWB        = "implausible_empty_wb"
	codeInvalidWTC                = "invalid_wtc"
	codeInvalidICAOTypeDesignator = "invalid_icao_type_designator"

	fieldDocument                    = "document"
	fieldKind                        = "kind"
	fieldCode                        = "code"
	fieldName                        = "name"
	fieldFuel                        = "fuel"
	fieldFuelTotalL                  = "fuel.total_l"
	fieldFuelUsableL                 = "fuel.usable_l"
	fieldFuelUnusableL               = "fuel.unusable_l"
	fieldTaxiFuelL                   = "fuel.taxi_fuel_l"
	fieldPOHTaxiFuelL                = "fuel.poh_taxi_fuel_l"
	fieldLandingAllowanceL           = "fuel.landing_allowance_l"
	fieldPOHLandingAllowanceL        = "fuel.poh_landing_allowance_l"
	fieldSourcesPOHTaxiFuelL         = "sources.poh_taxi_fuel_l"
	fieldSourcesPOHLandingAllowanceL = "sources.poh_landing_allowance_l"
	sourceKeyPOHTaxiFuelL            = "poh_taxi_fuel_l"
	sourceKeyPOHLandingAllowanceL    = "poh_landing_allowance_l"
	fieldFuelDensity                 = "fuel.fuel_density_kg_per_l"
	fieldMaxDemoCrosswind            = "limitations.max_demonstrated_crosswind_kt"
	fieldMTOWKg                      = "limitations.mtow_kg"
	fieldMaxRampKg                   = "limitations.max_ramp_kg"
	fieldEmptyMassKg                 = "weight_and_balance.empty_mass_kg"
	fieldEmptyArmM                   = "weight_and_balance.empty_arm_m"
	fieldEmptyMomentKgM              = "weight_and_balance.empty_moment_kg_m"
	fieldWeighingDate                = "weight_and_balance.weighing_date"
	fieldFuelFlowFactorPct           = "fuel_flow_factor_pct"
	fieldVsoKIAS                     = "vso_kias"
	fieldVs1KIAS                     = "vs1_kias"
	fieldVnoKIAS                     = "vno_kias"
	fieldVneKIAS                     = "vne_kias"
	fieldVSpeedsPrefix               = "limitations.v_speeds."
	fieldCruiseProfPrefix            = "cruise_profiles.profiles."
	fieldPointsSuffix                = ".points"
)
