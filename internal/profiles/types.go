package profiles

import (
	"math"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

// Severity indicates whether a plausibility finding blocks saving or only warns.
type Severity string

const (
	// ETDRulePlus30m sets the default ETD 30 min after now.
	ETDRulePlus30m = "plus_30m"
	// ETDRulePlus1h sets the default ETD 1 h after now.
	ETDRulePlus1h = "plus_1h"
	// ETDRulePlus2h sets the default ETD 2 h after now.
	ETDRulePlus2h = "plus_2h"
)

// Message describes a single validation or plausibility finding.
type Message struct {
	// Severity is either "error" or "warning".
	Severity Severity `json:"severity"`
	// Code is a stable machine-readable identifier for the finding.
	Code string `json:"code"`
	// Field is the optional dotted path of the offending field.
	Field *string `json:"field,omitempty"`
	// Message is a human-readable explanation of the finding.
	Message string `json:"message"`
}

// DiffItem represents a single changed leaf field between two revisions.
type DiffItem struct {
	// Path is the dotted path to the changed field.
	Path string `json:"path"`
	// OldValue is the value in the previous revision, or nil if added.
	OldValue any `json:"old_value"`
	// NewValue is the value in the current revision, or nil if removed.
	NewValue any `json:"new_value"`
}

// PilotData holds the validated fields stored in a pilot profile revision.
type PilotData struct {
	// HomeBase is the optional four-character ICAO code of the pilot's home aerodrome.
	HomeBase *string `json:"home_base,omitempty" yaml:"home_base,omitempty"`
	// NightVFRPrivilege indicates whether the pilot holds a night VFR rating.
	NightVFRPrivilege bool `json:"night_vfr_privilege" yaml:"night_vfr_privilege"`
}

// DisplayUnits holds the preferred display unit identifiers imported from a pilot document.
type DisplayUnits struct {
	// Distance is the distance unit ("nm" or "km").
	Distance string `json:"distance" yaml:"distance"`
	// Altitude is the altitude unit ("ft" or "m").
	Altitude string `json:"altitude" yaml:"altitude"`
	// Wind is the wind speed unit ("kt", "kmh", or "mps").
	Wind string `json:"wind" yaml:"wind"`
	// Mass is the mass unit ("kg" or "lb").
	Mass string `json:"mass" yaml:"mass"`
	// Fuel is the fuel volume unit ("l" or "usgal").
	Fuel string `json:"fuel" yaml:"fuel"`
	// Temperature is the temperature unit ("degC" or "degF").
	Temperature string `json:"temperature" yaml:"temperature"`
}

// DisplayPreferences holds optional app settings supplied under display: in a pilot YAML import.
type DisplayPreferences struct {
	// DisplayName is the optional display name.
	DisplayName *string `json:"display_name,omitempty" yaml:"display_name,omitempty"`
	// TimeDisplay is the optional time display mode ("utc" or "local").
	TimeDisplay *string `json:"time_display,omitempty" yaml:"time_display,omitempty"`
	// Theme is the optional UI theme ("system", "light", or "dark").
	Theme *string `json:"theme,omitempty" yaml:"theme,omitempty"`
	// ETDDefaultRule is the optional default ETD rule identifier.
	ETDDefaultRule *string `json:"etd_default_rule,omitempty" yaml:"etd_default_rule,omitempty"`
	// Units is the optional set of display units.
	Units *DisplayUnits `json:"units,omitempty" yaml:"units,omitempty"`
}

// PersonalMinimaThresholds holds the weather thresholds of a personal minima revision.
type PersonalMinimaThresholds struct {
	// CeilingAALGreenMinFt is the minimum green ceiling in feet AAL.
	CeilingAALGreenMinFt int `json:"ceiling_aal_green_min_ft" yaml:"ceiling_aal_green_min_ft"`
	// VisibilityGreenMinKm is the minimum green visibility in kilometers.
	VisibilityGreenMinKm float64 `json:"visibility_green_min_km" yaml:"visibility_green_min_km"`
	// CrosswindGreenMaxKt is the maximum green crosswind in knots.
	CrosswindGreenMaxKt int `json:"crosswind_green_max_kt" yaml:"crosswind_green_max_kt"`
	// TailwindGreenMaxKt is the maximum green tailwind in knots.
	TailwindGreenMaxKt int `json:"tailwind_green_max_kt" yaml:"tailwind_green_max_kt"`
	// SurfaceWindGreenMaxKt is the maximum green surface wind in knots.
	SurfaceWindGreenMaxKt int `json:"surface_wind_green_max_kt" yaml:"surface_wind_green_max_kt"`
	// GustSpreadGreenMaxKt is the maximum green gust spread in knots.
	GustSpreadGreenMaxKt int `json:"gust_spread_green_max_kt" yaml:"gust_spread_green_max_kt"`
	// TempDewpointSpreadGreenMinC is the minimum green temperature-dewpoint spread in degrees Celsius.
	TempDewpointSpreadGreenMinC float64 `json:"temp_dewpoint_spread_green_min_c" yaml:"temp_dewpoint_spread_green_min_c"`
	// HeadwindEnrouteGreenMaxKt is the optional maximum green enroute headwind in knots.
	HeadwindEnrouteGreenMaxKt *int `json:"headwind_enroute_green_max_kt,omitempty" yaml:"headwind_enroute_green_max_kt,omitempty"`
	// CloudClearanceMarginFt is the optional extra cloud clearance margin in feet.
	CloudClearanceMarginFt *int `json:"cloud_clearance_margin_ft,omitempty" yaml:"cloud_clearance_margin_ft,omitempty"`
}

// FuelMargins holds the raise-only fuel margin settings of a personal minima revision.
type FuelMargins struct {
	// ContingencyPct is the contingency fuel percentage (floor 5).
	ContingencyPct float64 `json:"contingency_pct" yaml:"contingency_pct"`
	// ExtraMarginMin is the extra fuel margin in minutes (floor 0).
	ExtraMarginMin int `json:"extra_margin_min" yaml:"extra_margin_min"`
	// FinalReserveMin is the day-VFR final reserve in minutes (floor 30).
	FinalReserveMin int `json:"final_reserve_min" yaml:"final_reserve_min"`
}

// PersonalMinimaData holds the full data payload of a personal minima revision.
type PersonalMinimaData struct {
	// PersonalMinima holds the weather thresholds.
	PersonalMinima PersonalMinimaThresholds `json:"personal_minima" yaml:"personal_minima"`
	// FuelMargins holds the raise-only fuel margins.
	FuelMargins FuelMargins `json:"fuel_margins" yaml:"fuel_margins"`
}

// AircraftTypeIdentity holds optional type identification and POH reference fields.
type AircraftTypeIdentity struct {
	// Code is the short type identifier.
	Code *string `json:"code,omitempty" yaml:"code,omitempty"`
	// Name is the human-readable aircraft type name.
	Name *string `json:"name,omitempty" yaml:"name,omitempty"`
	// ICAOTypeDesignator is the four-character ICAO aircraft type designator.
	ICAOTypeDesignator *string `json:"icao_type_designator,omitempty" yaml:"icao_type_designator,omitempty"`
	// WTC is the ICAO wake turbulence category.
	WTC *string `json:"wtc,omitempty" yaml:"wtc,omitempty"`
	// EngineModel is the installed engine model name.
	EngineModel *string `json:"engine_model,omitempty" yaml:"engine_model,omitempty"`
	// PropellerModel is the installed propeller model name.
	PropellerModel *string `json:"propeller_model,omitempty" yaml:"propeller_model,omitempty"`
	// Carburetted reports whether the engine uses a carburetor.
	Carburetted *bool `json:"carburetted,omitempty" yaml:"carburetted,omitempty"`
	// FIKI reports whether the type is certified for flight into known icing.
	FIKI *bool `json:"fiki,omitempty" yaml:"fiki,omitempty"`
	// ICAOTypeNote records remarks about the ICAO type designator.
	ICAOTypeNote *string `json:"icao_type_note,omitempty" yaml:"icao_type_note,omitempty"`
	// CarburettedNote records remarks about the induction system.
	CarburettedNote *string `json:"carburetted_note,omitempty" yaml:"carburetted_note,omitempty"`
	// VariantsNote records remarks about type variants covered by this profile.
	VariantsNote *string `json:"variants_note,omitempty" yaml:"variants_note,omitempty"`
	// VariantCruiseVerified records variant cruise verification notes or flags.
	VariantCruiseVerified any `json:"variant_cruise_verified,omitempty" yaml:"variant_cruise_verified,omitempty"`
	// POHRef records references to the Pilot's Operating Handbook.
	POHRef any `json:"poh_ref,omitempty" yaml:"poh_ref,omitempty"`
}

// AircraftTypeLimitations holds operating limitations of an aircraft type.
type AircraftTypeLimitations struct {
	// MaxDemonstratedCrosswindKt is the maximum demonstrated crosswind component in knots.
	MaxDemonstratedCrosswindKt float64 `json:"max_demonstrated_crosswind_kt" yaml:"max_demonstrated_crosswind_kt"`
	// MTOWKg is the maximum takeoff weight in kilograms.
	MTOWKg float64 `json:"mtow_kg" yaml:"mtow_kg"`
	// MTOWNativeLb is the published maximum takeoff weight in pounds.
	MTOWNativeLb *float64 `json:"mtow_native_lb,omitempty" yaml:"mtow_native_lb,omitempty"`
	// MTOWNativeKg is the published maximum takeoff weight in kilograms.
	MTOWNativeKg *float64 `json:"mtow_native_kg,omitempty" yaml:"mtow_native_kg,omitempty"`
	// MaxRampKg is the maximum ramp weight in kilograms.
	MaxRampKg *float64 `json:"max_ramp_kg,omitempty" yaml:"max_ramp_kg,omitempty"`
	// MaxRampNativeLb is the published maximum ramp weight in pounds.
	MaxRampNativeLb *float64 `json:"max_ramp_native_lb,omitempty" yaml:"max_ramp_native_lb,omitempty"`
	// MaxLandingKg is the maximum landing weight in kilograms.
	MaxLandingKg *float64 `json:"max_landing_kg,omitempty" yaml:"max_landing_kg,omitempty"`
	// MaxBaggageKg is the maximum baggage weight in kilograms.
	MaxBaggageKg *float64 `json:"max_baggage_kg,omitempty" yaml:"max_baggage_kg,omitempty"`
	// MaxBaggageNativeLb is the published maximum baggage weight in pounds.
	MaxBaggageNativeLb *float64 `json:"max_baggage_native_lb,omitempty" yaml:"max_baggage_native_lb,omitempty"`
	// ServiceCeilingFt is the service ceiling in feet.
	ServiceCeilingFt *int `json:"service_ceiling_ft,omitempty" yaml:"service_ceiling_ft,omitempty"`
	// AbsoluteCeilingFt is the absolute ceiling in feet.
	AbsoluteCeilingFt *int `json:"absolute_ceiling_ft,omitempty" yaml:"absolute_ceiling_ft,omitempty"`
	// MaxOperatingAltitudeFt is the maximum operating altitude in feet.
	MaxOperatingAltitudeFt *int `json:"max_operating_altitude_ft,omitempty" yaml:"max_operating_altitude_ft,omitempty"`
	// MaxOperatingAltitudeNote records remarks about altitude limitations.
	MaxOperatingAltitudeNote *string `json:"max_operating_altitude_note,omitempty" yaml:"max_operating_altitude_note,omitempty"`
	// VSpeeds holds named reference airspeeds from the POH.
	VSpeeds map[string]any `json:"v_speeds,omitempty" yaml:"v_speeds,omitempty"`
}

// AircraftTypeFuel holds fuel capacities, grades and allowances of an aircraft type.
type AircraftTypeFuel struct {
	// TotalL is the total fuel tank capacity in liters.
	TotalL float64 `json:"total_l" yaml:"total_l"`
	// UnusableL is the unusable fuel quantity in liters.
	UnusableL float64 `json:"unusable_l" yaml:"unusable_l"`
	// UsableL is the usable fuel capacity in liters.
	UsableL float64 `json:"usable_l" yaml:"usable_l"`
	// TotalNativeGal is the published total fuel capacity in US gallons.
	TotalNativeGal *float64 `json:"total_native_gal,omitempty" yaml:"total_native_gal,omitempty"`
	// TotalPerTankL is the total capacity per tank in liters.
	TotalPerTankL *float64 `json:"total_per_tank_l,omitempty" yaml:"total_per_tank_l,omitempty"`
	// UnusableNativeGal is the published unusable fuel quantity in US gallons.
	UnusableNativeGal *float64 `json:"unusable_native_gal,omitempty" yaml:"unusable_native_gal,omitempty"`
	// UnusablePerTankL is the unusable fuel per tank in liters.
	UnusablePerTankL *float64 `json:"unusable_per_tank_l,omitempty" yaml:"unusable_per_tank_l,omitempty"`
	// UsableNativeGal is the published usable fuel capacity in US gallons.
	UsableNativeGal *float64 `json:"usable_native_gal,omitempty" yaml:"usable_native_gal,omitempty"`
	// UsablePerTankL is the usable fuel per tank in liters.
	UsablePerTankL *float64 `json:"usable_per_tank_l,omitempty" yaml:"usable_per_tank_l,omitempty"`
	// PrimaryFuel is the primary approved fuel grade.
	PrimaryFuel *string `json:"primary_fuel,omitempty" yaml:"primary_fuel,omitempty"`
	// PrimaryFuelNote records remarks about the primary fuel grade.
	PrimaryFuelNote *string `json:"primary_fuel_note,omitempty" yaml:"primary_fuel_note,omitempty"`
	// AlternateFuel lists or describes approved alternate fuel grades.
	AlternateFuel any `json:"alternate_fuel,omitempty" yaml:"alternate_fuel,omitempty"`
	// AlternateFuelNote records remarks about alternate fuel grades.
	AlternateFuelNote *string `json:"alternate_fuel_note,omitempty" yaml:"alternate_fuel_note,omitempty"`
	// FuelDensityKgPerL is the assumed fuel density in kilograms per liter.
	FuelDensityKgPerL *float64 `json:"fuel_density_kg_per_l,omitempty" yaml:"fuel_density_kg_per_l,omitempty"`
	// FuelDensityNote records remarks about fuel density assumptions.
	FuelDensityNote *string `json:"fuel_density_note,omitempty" yaml:"fuel_density_note,omitempty"`
	// TaxiFuelL is the default start, taxi and run-up fuel allowance in liters.
	TaxiFuelL *float64 `json:"taxi_fuel_l,omitempty" yaml:"taxi_fuel_l,omitempty"`
	// POHTaxiFuelL is the optional explicit raise-only POH baseline for taxi fuel in liters.
	POHTaxiFuelL *float64 `json:"poh_taxi_fuel_l,omitempty" yaml:"poh_taxi_fuel_l,omitempty"`
	// TaxiFuelNativeLb is the published taxi fuel allowance in pounds.
	TaxiFuelNativeLb *float64 `json:"taxi_fuel_native_lb,omitempty" yaml:"taxi_fuel_native_lb,omitempty"`
	// TaxiFuelNote records remarks about the taxi fuel allowance.
	TaxiFuelNote *string `json:"taxi_fuel_note,omitempty" yaml:"taxi_fuel_note,omitempty"`
	// LandingAllowanceL is the optional fuel allowance for approach and landing in liters.
	LandingAllowanceL *float64 `json:"landing_allowance_l,omitempty" yaml:"landing_allowance_l,omitempty"`
	// POHLandingAllowanceL is the optional explicit raise-only POH baseline for landing fuel in liters.
	POHLandingAllowanceL *float64 `json:"poh_landing_allowance_l,omitempty" yaml:"poh_landing_allowance_l,omitempty"`
	// LandingAllowanceNote records remarks about the landing fuel allowance.
	LandingAllowanceNote *string `json:"landing_allowance_note,omitempty" yaml:"landing_allowance_note,omitempty"`
}

// FuelAllowanceBaselines holds raise-only POH floor values in liters for taxi and landing fuel.
type FuelAllowanceBaselines struct {
	// TaxiFuelL is the minimum allowed taxi fuel allowance in liters, when set.
	TaxiFuelL *float64
	// LandingAllowanceL is the minimum allowed landing fuel allowance in liters, when set.
	LandingAllowanceL *float64
}

// RevisionFuelRecord holds the revision status and raw JSON payload needed to compute fuel baselines.
type RevisionFuelRecord struct {
	// Status is the revision status ("unverified" or "confirmed").
	Status string
	// Data is the stored revision JSON payload.
	Data []byte
}

// AircraftTypeCruiseDefault holds default cruise TAS and fuel flow values.
type AircraftTypeCruiseDefault struct {
	// TASKt is the default cruise true airspeed in knots.
	TASKt float64 `json:"tas_kt" yaml:"tas_kt"`
	// FuelFlowLH is the default cruise fuel flow in liters per hour.
	FuelFlowLH float64 `json:"fuel_flow_l_h" yaml:"fuel_flow_l_h"`
	// Profile is the optional name of the default cruise profile.
	Profile *string `json:"profile,omitempty" yaml:"profile,omitempty"`
	// ReferencePressureAltFt is the reference pressure altitude in feet for default cruise figures.
	ReferencePressureAltFt *float64 `json:"reference_pressure_alt_ft,omitempty" yaml:"reference_pressure_alt_ft,omitempty"`
	// WheelFairingsInstalled reports whether default figures assume wheel fairings installed.
	WheelFairingsInstalled *bool `json:"wheel_fairings_installed,omitempty" yaml:"wheel_fairings_installed,omitempty"`
	// TASNote records remarks about the default true airspeed figure.
	TASNote *string `json:"tas_note,omitempty" yaml:"tas_note,omitempty"`
	// FuelFlowGPH is the default cruise fuel flow in US gallons per hour.
	FuelFlowGPH *float64 `json:"fuel_flow_gph,omitempty" yaml:"fuel_flow_gph,omitempty"`
	// RPM is the reference engine speed in revolutions per minute.
	RPM *float64 `json:"rpm,omitempty" yaml:"rpm,omitempty"`
	// MPInHg is the reference manifold pressure in inches of mercury.
	MPInHg *float64 `json:"mp_in_hg,omitempty" yaml:"mp_in_hg,omitempty"`
}

// AircraftCruiseProfile holds a named cruise performance profile and its altitude points.
type AircraftCruiseProfile struct {
	// Label is the display label of the cruise profile.
	Label *string `json:"label,omitempty" yaml:"label,omitempty"`
	// PowerPct is the nominal power setting percentage or descriptor.
	PowerPct any `json:"power_pct,omitempty" yaml:"power_pct,omitempty"`
	// Mixture describes the mixture leaning procedure for this profile.
	Mixture *string `json:"mixture,omitempty" yaml:"mixture,omitempty"`
	// FuelFlowGPH is the profile fuel flow in US gallons per hour.
	FuelFlowGPH *float64 `json:"fuel_flow_gph,omitempty" yaml:"fuel_flow_gph,omitempty"`
	// FuelFlowLH is the profile fuel flow in liters per hour.
	FuelFlowLH *float64 `json:"fuel_flow_l_h,omitempty" yaml:"fuel_flow_l_h,omitempty"`
	// FuelFlowSkyDemonLH is the corresponding SkyDemon fuel flow in liters per hour.
	FuelFlowSkyDemonLH *float64 `json:"fuel_flow_skydemon_l_h,omitempty" yaml:"fuel_flow_skydemon_l_h,omitempty"`
	// Note records remarks about this cruise profile.
	Note *string `json:"note,omitempty" yaml:"note,omitempty"`
	// Points holds altitude-indexed cruise performance rows.
	Points []map[string]any `json:"points,omitempty" yaml:"points,omitempty"`
}

// AircraftTypeCruiseProfiles holds optional POH cruise tables and adjustments.
type AircraftTypeCruiseProfiles struct {
	// Notes holds general remarks about the cruise performance tables.
	Notes any `json:"notes,omitempty" yaml:"notes,omitempty"`
	// WheelFairingsAdjustmentKt holds the speed adjustment in knots for wheel fairings.
	WheelFairingsAdjustmentKt any `json:"wheel_fairings_adjustment_kt,omitempty" yaml:"wheel_fairings_adjustment_kt,omitempty"`
	// NonISACorrection holds non-standard temperature correction rules or notes.
	NonISACorrection any `json:"non_isa_correction,omitempty" yaml:"non_isa_correction,omitempty"`
	// Profiles maps cruise profile keys to their performance tables.
	Profiles map[string]AircraftCruiseProfile `json:"profiles,omitempty" yaml:"profiles,omitempty"`
}

// AircraftTypeData holds the canonical typed payload stored in an aircraft type revision.
type AircraftTypeData struct {
	// VerificationCaveat records an optional caveat shown while reviewing the type profile.
	VerificationCaveat *string `json:"verification_caveat,omitempty" yaml:"verification_caveat,omitempty"`
	// Identity holds optional type identification metadata.
	Identity *AircraftTypeIdentity `json:"identity,omitempty" yaml:"identity,omitempty"`
	// Limitations holds operating limitations for the aircraft type.
	Limitations AircraftTypeLimitations `json:"limitations" yaml:"limitations"`
	// Fuel holds fuel capacities, grades and allowances.
	Fuel AircraftTypeFuel `json:"fuel" yaml:"fuel"`
	// CruiseDefault holds default cruise airspeed and fuel flow values.
	CruiseDefault AircraftTypeCruiseDefault `json:"cruise_default" yaml:"cruise_default"`
	// CruiseProfiles holds optional POH cruise tables and adjustments.
	CruiseProfiles *AircraftTypeCruiseProfiles `json:"cruise_profiles,omitempty" yaml:"cruise_profiles,omitempty"`
	// Sources holds provenance metadata for the aircraft type figures.
	Sources map[string]any `json:"sources,omitempty" yaml:"sources,omitempty"`
}

// RegistrationWeightAndBalance holds empty weight and balance data of a registration.
type RegistrationWeightAndBalance struct {
	// EmptyMassKg is the basic empty mass in kilograms.
	EmptyMassKg float64 `json:"empty_mass_kg" yaml:"empty_mass_kg"`
	// EmptyArmM is the basic empty center-of-gravity arm in meters.
	EmptyArmM float64 `json:"empty_arm_m" yaml:"empty_arm_m"`
	// EmptyMassLb is the published basic empty mass in pounds.
	EmptyMassLb *float64 `json:"empty_mass_lb,omitempty" yaml:"empty_mass_lb,omitempty"`
	// EmptyArmIn is the published basic empty arm in inches.
	EmptyArmIn *float64 `json:"empty_arm_in,omitempty" yaml:"empty_arm_in,omitempty"`
	// EmptyArmComputedM is the cross-checked empty arm in meters.
	EmptyArmComputedM *float64 `json:"empty_arm_computed_m,omitempty" yaml:"empty_arm_computed_m,omitempty"`
	// EmptyArmComputedIn is the cross-checked empty arm in inches.
	EmptyArmComputedIn *float64 `json:"empty_arm_computed_in,omitempty" yaml:"empty_arm_computed_in,omitempty"`
	// EmptyMomentKgM is the basic empty moment in kilogram-meters.
	EmptyMomentKgM *float64 `json:"empty_moment_kg_m,omitempty" yaml:"empty_moment_kg_m,omitempty"`
	// EmptyMomentInLb is the published basic empty moment in inch-pounds.
	EmptyMomentInLb *float64 `json:"empty_moment_in_lb,omitempty" yaml:"empty_moment_in_lb,omitempty"`
	// WeighingDate is the ISO date (YYYY-MM-DD) of the latest weighing report.
	WeighingDate *string `json:"weighing_date,omitempty" yaml:"weighing_date,omitempty"`
	// WeighingReportInInput reports whether the weighing report is included in local source files.
	WeighingReportInInput *bool `json:"weighing_report_in_inputs,omitempty" yaml:"weighing_report_in_inputs,omitempty"`
	// WeighingDoc records metadata or notes referencing the weighing document.
	WeighingDoc any `json:"weighing_doc,omitempty" yaml:"weighing_doc,omitempty"`
	// WBExcelCrosscheck records optional spreadsheet weight-and-balance cross-check notes.
	WBExcelCrosscheck any `json:"wb_excel_crosscheck,omitempty" yaml:"wb_excel_crosscheck,omitempty"`
	// SkyDemonCrosscheck records optional SkyDemon weight-and-balance cross-check notes.
	SkyDemonCrosscheck any `json:"skydemon_crosscheck,omitempty" yaml:"skydemon_crosscheck,omitempty"`
}

// RegistrationData holds the canonical typed payload stored in a registration revision.
type RegistrationData struct {
	// VerificationCaveat records an optional caveat shown while reviewing the registration.
	VerificationCaveat *string `json:"verification_caveat,omitempty" yaml:"verification_caveat,omitempty"`
	// Variant names the specific airframe or avionics variant.
	Variant *string `json:"variant,omitempty" yaml:"variant,omitempty"`
	// SerialNumber is the manufacturer serial number of the airframe.
	SerialNumber *string `json:"serial_number,omitempty" yaml:"serial_number,omitempty"`
	// Operator names the club or operator managing the aircraft.
	Operator *string `json:"operator,omitempty" yaml:"operator,omitempty"`
	// FuelFlowFactorPct is the raise-only fuel flow factor percentage applied on top of type figures.
	FuelFlowFactorPct *float64 `json:"fuel_flow_factor_pct,omitempty" yaml:"fuel_flow_factor_pct,omitempty"`
	// TypePOHApplicabilityNote records remarks on how the type POH applies to this registration.
	TypePOHApplicabilityNote *string `json:"type_poh_applicability_note,omitempty" yaml:"type_poh_applicability_note,omitempty"`
	// WeightAndBalance holds empty weight and balance figures for the registration.
	WeightAndBalance RegistrationWeightAndBalance `json:"weight_and_balance" yaml:"weight_and_balance"`
	// FPLFields holds flight plan equipment and surveillance field values.
	FPLFields map[string]any `json:"fpl_fields,omitempty" yaml:"fpl_fields,omitempty"`
	// InstalledAvionicsNotes lists remarks about installed avionics and placards.
	InstalledAvionicsNotes []string `json:"installed_avionics_notes,omitempty" yaml:"installed_avionics_notes,omitempty"`
	// Sources holds provenance metadata for the registration figures.
	Sources map[string]any `json:"sources,omitempty" yaml:"sources,omitempty"`
}

// ParsedImport holds the normalized result of parsing an uploaded YAML or JSON profile document.
type ParsedImport struct {
	// FormatVersion is the parsed format version from the document.
	FormatVersion int
	// Kind is the profile kind ("pilot", "minima", "aircraft_type", or "registration").
	Kind string
	// Pilot is populated when Kind is "pilot".
	Pilot *PilotData
	// Display is populated when Kind is "pilot" and a display section was supplied.
	Display *DisplayPreferences
	// Minima is populated when Kind is "minima".
	Minima *PersonalMinimaData
	// AircraftTypeCode is populated when Kind is "aircraft_type".
	AircraftTypeCode string
	// AircraftTypeName is populated when Kind is "aircraft_type".
	AircraftTypeName string
	// AircraftType is populated when Kind is "aircraft_type".
	AircraftType *AircraftTypeData
	// Registration is populated when Kind is "registration".
	Registration string
	// RegistrationTypeCode is populated when Kind is "registration".
	RegistrationTypeCode string
	// RegistrationActive is populated when Kind is "registration"; nil when omitted in the document.
	RegistrationActive *bool
	// RegistrationData is populated when Kind is "registration".
	RegistrationData *RegistrationData
}

// DefaultPilotData returns the initial pilot profile payload seeded on first login.
func DefaultPilotData() PilotData {
	return PilotData{
		HomeBase:          nil,
		NightVFRPrivilege: false,
	}
}

// DefaultPersonalMinima returns the initial personal minima payload derived from embedded rules.
func DefaultPersonalMinima() PersonalMinimaData {
	return DefaultPersonalMinimaFromRules(rules.MustLoad())
}

// DefaultPersonalMinimaFromRules returns the initial personal minima payload derived from loadedRules.
// loadedRules: The validated briefing rules providing default personal minima; falls back to embedded rules if nil.
func DefaultPersonalMinimaFromRules(loadedRules *rules.Rules) PersonalMinimaData {
	if loadedRules == nil {
		loadedRules = rules.MustLoad()
	}
	pd := loadedRules.PersonalDefaults
	headwind := defaultHeadwindEnrouteGreenMaxKt
	clearance := defaultCloudClearanceMarginFt
	return PersonalMinimaData{
		PersonalMinima: PersonalMinimaThresholds{
			CeilingAALGreenMinFt:        pd.CeilingGreenMinFt,
			VisibilityGreenMinKm:        pd.VisibilityGreenMinKm,
			CrosswindGreenMaxKt:         int(math.Round(pd.CrosswindGreenMaxKt)),
			TailwindGreenMaxKt:          int(math.Round(pd.TailwindGreenMaxKt)),
			SurfaceWindGreenMaxKt:       int(math.Round(pd.SurfaceWindGreenMaxKt)),
			GustSpreadGreenMaxKt:        int(math.Round(pd.GustSpreadGreenMaxKt)),
			TempDewpointSpreadGreenMinC: pd.DewpointSpreadGreenMinC,
			HeadwindEnrouteGreenMaxKt:   &headwind,
			CloudClearanceMarginFt:      &clearance,
		},
		FuelMargins: FuelMargins{
			ContingencyPct:  MinContingencyPct,
			ExtraMarginMin:  defaultExtraMarginMin,
			FinalReserveMin: MinFinalReserveMin,
		},
	}
}
