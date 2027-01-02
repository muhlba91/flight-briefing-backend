package profiles_test

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

func floatPtr(v float64) *float64 { return &v }
func strPtr(v string) *string     { return &v }

func validAircraftTypeData() profiles.AircraftTypeData {
	return profiles.AircraftTypeData{
		Limitations: profiles.AircraftTypeLimitations{
			MaxDemonstratedCrosswindKt: 17,
			MTOWKg:                     1150,
			VSpeeds: map[string]any{
				"vso_kias": 49,
				"vs1_kias": 55,
				"vno_kias": 125,
				"vne_kias": 154,
			},
		},
		Fuel: profiles.AircraftTypeFuel{
			TotalL:            180,
			UnusableL:         8,
			UsableL:           172,
			TaxiFuelL:         floatPtr(5),
			FuelDensityKgPerL: floatPtr(0.72),
		},
		CruiseDefault: profiles.AircraftTypeCruiseDefault{
			TASKt:      114,
			FuelFlowLH: 34,
		},
	}
}

func TestValidatePersonalMinima(t *testing.T) {
	t.Parallel()

	t.Run("defaults pass cleanly", func(t *testing.T) {
		t.Parallel()

		msgs := profiles.ValidatePersonalMinima(profiles.DefaultPersonalMinima(), []float64{17})
		assert.Empty(t, msgs)
		assert.False(t, profiles.HasErrors(msgs))
	})

	t.Run("raise-only and fixed RED violations rejected", func(t *testing.T) {
		t.Parallel()

		data := profiles.DefaultPersonalMinima()
		data.PersonalMinima.CeilingAALGreenMinFt = 1200
		data.PersonalMinima.VisibilityGreenMinKm = 4.0
		data.PersonalMinima.TailwindGreenMaxKt = 12
		data.FuelMargins.ContingencyPct = 3
		data.FuelMargins.ExtraMarginMin = -5
		data.FuelMargins.FinalReserveMin = 20

		msgs := profiles.ValidatePersonalMinima(data, nil)
		assert.True(t, profiles.HasErrors(msgs))
		assert.Len(t, msgs, 6)
	})

	t.Run("NaN and Inf rejected", func(t *testing.T) {
		t.Parallel()

		data := profiles.DefaultPersonalMinima()
		data.PersonalMinima.VisibilityGreenMinKm = math.NaN()
		data.PersonalMinima.TempDewpointSpreadGreenMinC = math.Inf(1)
		data.FuelMargins.ContingencyPct = math.NaN()

		msgs := profiles.ValidatePersonalMinima(data, nil)
		assert.True(t, profiles.HasErrors(msgs))
		assert.Len(t, msgs, 3)
	})

	t.Run("crosswind exceeding aircraft RED warns", func(t *testing.T) {
		t.Parallel()

		data := profiles.DefaultPersonalMinima()
		data.PersonalMinima.CrosswindGreenMaxKt = 14

		msgs := profiles.ValidatePersonalMinima(data, []float64{17})
		assert.False(t, profiles.HasErrors(msgs))
		require.Len(t, msgs, 1)
		assert.Equal(t, profiles.SeverityWarning, msgs[0].Severity)
		assert.Equal(t, "personal_exceeds_aircraft_red", msgs[0].Code)
	})

	t.Run("defaults and RED bounds follow injected rules", func(t *testing.T) {
		t.Parallel()

		custom := rules.MustLoad()
		custom.PersonalDefaults.CeilingGreenMinFt = 3000
		custom.PersonalDefaults.VisibilityGreenMinKm = 10.0
		custom.PersonalDefaults.CrosswindGreenMaxKt = 8.0
		custom.PersonalDefaults.TailwindGreenMaxKt = 4.0
		custom.PersonalDefaults.SurfaceWindGreenMaxKt = 12.0
		custom.PersonalDefaults.GustSpreadGreenMaxKt = 7.0
		custom.PersonalDefaults.DewpointSpreadGreenMinC = 4.0
		custom.Fixed.CeilingLegalRedFt = 2000
		custom.Fixed.VisibilityLegalRedM = 6000
		custom.Fixed.TailwindSafetyRedKt = 8.0
		custom.Fixed.SurfaceWindSafetyRedKt = 20.0
		custom.Fixed.GustSpreadSafetyRedKt = 12.0
		custom.Fixed.AircraftCrosswindRedMarginKt = 5.0

		seeded := profiles.DefaultPersonalMinimaFromRules(custom)
		assert.Equal(t, 3000, seeded.PersonalMinima.CeilingAALGreenMinFt)
		assert.InDelta(t, 10.0, seeded.PersonalMinima.VisibilityGreenMinKm, 1e-9)
		assert.Equal(t, 8, seeded.PersonalMinima.CrosswindGreenMaxKt)
		assert.Equal(t, 4, seeded.PersonalMinima.TailwindGreenMaxKt)
		assert.Equal(t, 12, seeded.PersonalMinima.SurfaceWindGreenMaxKt)
		assert.Equal(t, 7, seeded.PersonalMinima.GustSpreadGreenMaxKt)
		assert.InDelta(t, 4.0, seeded.PersonalMinima.TempDewpointSpreadGreenMinC, 1e-9)

		// valid under default limits.yaml, but breaches custom stricter RED bounds and custom crosswind margin
		data := profiles.DefaultPersonalMinima()
		data.PersonalMinima.CeilingAALGreenMinFt = 1800
		data.PersonalMinima.VisibilityGreenMinKm = 5.5
		data.PersonalMinima.TailwindGreenMaxKt = 9
		data.PersonalMinima.SurfaceWindGreenMaxKt = 22
		data.PersonalMinima.GustSpreadGreenMaxKt = 13
		data.PersonalMinima.CrosswindGreenMaxKt = 12 // 17 - 5 == 12 triggers custom aircraft warning

		msgs := profiles.ValidatePersonalMinimaWithRules(data, []float64{17}, custom)
		assert.True(t, profiles.HasErrors(msgs))
		assert.Len(t, msgs, 6)
	})
}

func TestValidateAircraftType(t *testing.T) {
	t.Parallel()

	t.Run("valid canonical payload", func(t *testing.T) {
		t.Parallel()

		msgs := profiles.ValidateAircraftType("TST-180", "Test 180", validAircraftTypeData())
		assert.Empty(t, msgs)
	})

	t.Run("invalid code names what is allowed", func(t *testing.T) {
		t.Parallel()

		msgs := profiles.ValidateAircraftType("_TST", "Test 180", validAircraftTypeData())
		require.Len(t, msgs, 1)
		assert.Equal(t, "invalid_aircraft_code", msgs[0].Code)
		assert.Equal(t, "code must be 1 to 32 uppercase letters, digits, hyphens and underscores, "+
			"starting with a letter or digit", msgs[0].Message)
	})

	t.Run("inconsistent fuel capacity rejected", func(t *testing.T) {
		t.Parallel()

		data := validAircraftTypeData()
		data.Fuel.TotalL = 180
		data.Fuel.UsableL = 175
		data.Fuel.UnusableL = 10

		msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)
		assert.True(t, profiles.HasErrors(msgs))
		assert.Equal(t, "inconsistent_fuel_capacity", msgs[0].Code)
	})

	t.Run("invalid speeds and out-of-range limits rejected", func(t *testing.T) {
		t.Parallel()

		data := validAircraftTypeData()
		data.Limitations.MaxDemonstratedCrosswindKt = 99
		data.Limitations.MTOWKg = 6000
		data.Limitations.VSpeeds = map[string]any{
			"vso_kias": 60,
			"vs1_kias": 50,
			"vno_kias": 150,
			"vne_kias": 150,
		}

		msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)
		assert.True(t, profiles.HasErrors(msgs))
		assert.Len(t, msgs, 4)
	})

	t.Run("NaN and non-numeric v_speeds rejected", func(t *testing.T) {
		t.Parallel()

		data := validAircraftTypeData()
		data.CruiseDefault.TASKt = math.NaN()
		data.Limitations.VSpeeds = map[string]any{
			"vne_kias": "fast",
		}

		msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)
		assert.True(t, profiles.HasErrors(msgs))
		assert.Len(t, msgs, 2)
	})

	t.Run("NaN in any fields on aircraft type rejected", func(t *testing.T) {
		t.Parallel()

		data := validAircraftTypeData()
		data.Identity = &profiles.AircraftTypeIdentity{
			POHRef:                map[string]any{"revision": math.NaN()},
			VariantCruiseVerified: math.Inf(1),
		}
		data.Fuel.AlternateFuel = []any{math.NaN()}
		data.CruiseProfiles = &profiles.AircraftTypeCruiseProfiles{
			Notes:                     math.NaN(),
			WheelFairingsAdjustmentKt: math.Inf(-1),
			NonISACorrection:          map[string]any{"delta": math.NaN()},
			Profiles: map[string]profiles.AircraftCruiseProfile{
				"p75": {
					Label:    strPtr("75%"),
					PowerPct: math.NaN(),
					Points:   []map[string]any{{"pressure_alt_ft": 2000, "tas_kt": 110, "fuel_flow_l_h": 34}},
				},
			},
		}

		msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)
		assert.True(t, profiles.HasErrors(msgs))
		assert.Len(t, msgs, 7)
	})

	t.Run("cruise point with a speed requires a usable altitude", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name  string
			point map[string]any
			valid bool
		}{
			{name: "lowest", point: map[string]any{"pressure_alt_ft": -2000, "tas_kt": 110}, valid: true},
			{name: "highest", point: map[string]any{"pressure_alt_ft": 60000.0, "tas_kt": 110}, valid: true},
			{name: "no speed", point: map[string]any{"fuel_flow_l_h": 34}, valid: true},
			{name: "empty speed", point: map[string]any{"tas_kt": nil}, valid: true},
			{name: "missing", point: map[string]any{"tas_kt": 110}},
			{name: "empty", point: map[string]any{"pressure_alt_ft": nil, "tas_kt": 110}},
			{name: "text", point: map[string]any{"pressure_alt_ft": "4000", "tas_kt": 110}},
			{name: "not finite", point: map[string]any{"pressure_alt_ft": math.Inf(1), "tas_kt": 110}},
			{name: "too low", point: map[string]any{"pressure_alt_ft": -2001, "tas_kt": 110}},
			{name: "too high", point: map[string]any{"pressure_alt_ft": 60001, "tas_kt": 110}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				data := validAircraftTypeData()
				data.CruiseProfiles = &profiles.AircraftTypeCruiseProfiles{
					Profiles: map[string]profiles.AircraftCruiseProfile{
						"p65": {
							Label: strPtr("65%"),
							Points: []map[string]any{
								{"pressure_alt_ft": 2000, "tas_kt": 110, "fuel_flow_l_h": 34},
								tc.point,
							},
						},
					},
				}

				msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)

				assert.Equal(t, !tc.valid, profiles.HasErrors(msgs), "%v", msgs)
			})
		}
	})

	t.Run("cruise profile requires non-blank label", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name  string
			label *string
		}{
			{name: "nil label", label: nil},
			{name: "blank label", label: strPtr("   ")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				data := validAircraftTypeData()
				data.CruiseProfiles = &profiles.AircraftTypeCruiseProfiles{
					Profiles: map[string]profiles.AircraftCruiseProfile{
						"p65": {
							Label:  tc.label,
							Points: []map[string]any{{"pressure_alt_ft": 2000, "tas_kt": 110, "fuel_flow_l_h": 34}},
						},
					},
				}

				msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)
				require.True(t, profiles.HasErrors(msgs))
				require.NotNil(t, msgs[0].Field)
				assert.Equal(t, "cruise_profiles.profiles.p65.label", *msgs[0].Field)
			})
		}
	})

	t.Run("wtc validation", func(t *testing.T) {
		t.Parallel()

		for _, valid := range []string{"L", "M", "H", "J"} {
			data := validAircraftTypeData()
			data.Identity = &profiles.AircraftTypeIdentity{WTC: strPtr(valid)}
			msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)
			assert.Empty(t, msgs, "wtc %q should be valid", valid)
		}

		for _, invalid := range []string{"", "X", "light", "l"} {
			data := validAircraftTypeData()
			data.Identity = &profiles.AircraftTypeIdentity{WTC: strPtr(invalid)}
			msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)
			require.True(t, profiles.HasErrors(msgs), "wtc %q should be rejected", invalid)
			require.NotNil(t, msgs[0].Field)
			assert.Equal(t, "identity.wtc", *msgs[0].Field)
		}
	})

	t.Run("icao_type_designator validation", func(t *testing.T) {
		t.Parallel()

		for _, valid := range []string{"P28A", "A210", "C172", "F2"} {
			data := validAircraftTypeData()
			data.Identity = &profiles.AircraftTypeIdentity{ICAOTypeDesignator: strPtr(valid)}
			msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)
			assert.Empty(t, msgs, "icao_type_designator %q should be valid", valid)
		}

		for _, invalid := range []string{"", "p28a", "1234", "TOOLONG", "A", "P-28"} {
			data := validAircraftTypeData()
			data.Identity = &profiles.AircraftTypeIdentity{ICAOTypeDesignator: strPtr(invalid)}
			msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)
			require.True(t, profiles.HasErrors(msgs), "icao_type_designator %q should be rejected", invalid)
			require.NotNil(t, msgs[0].Field)
			assert.Equal(t, "identity.icao_type_designator", *msgs[0].Field)
		}
	})

	t.Run("explicit POH fuel baselines in sources enforce raise-only floors", func(t *testing.T) {
		t.Parallel()

		data := validAircraftTypeData()
		data.Fuel.TaxiFuelL = floatPtr(4.0)
		data.Fuel.LandingAllowanceL = nil
		data.Sources = map[string]any{
			"poh_taxi_fuel_l":         5.05,
			"poh_landing_allowance_l": 2.5,
		}

		msgs := profiles.ValidateAircraftType("TST-180", "Test 180", data)
		require.True(t, profiles.HasErrors(msgs))
		assert.Len(t, msgs, 2)
		assert.Equal(t, "below_raise_only_floor", msgs[0].Code)
		assert.Equal(t, "below_raise_only_floor", msgs[1].Code)
	})
}

func TestValidateRegistration(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	t.Run("arm in mm rejected", func(t *testing.T) {
		t.Parallel()

		data := profiles.RegistrationData{
			FuelFlowFactorPct: floatPtr(0),
			WeightAndBalance: profiles.RegistrationWeightAndBalance{
				EmptyMassKg: 725,
				EmptyArmM:   2210,
			},
		}

		msgs := profiles.ValidateRegistration("OE-TST", data, 1150.0, now)
		assert.True(t, profiles.HasErrors(msgs))
		assert.Equal(t, "implausible_empty_wb", msgs[0].Code)
	})

	t.Run("negative fuel flow factor rejected", func(t *testing.T) {
		t.Parallel()

		data := profiles.RegistrationData{
			FuelFlowFactorPct: floatPtr(-5),
			WeightAndBalance: profiles.RegistrationWeightAndBalance{
				EmptyMassKg: 725,
				EmptyArmM:   2.2,
			},
		}

		msgs := profiles.ValidateRegistration("OE-TST", data, 1150.0, now)
		assert.True(t, profiles.HasErrors(msgs))
		assert.Equal(t, "below_raise_only_floor", msgs[0].Code)
	})

	t.Run("high fuel flow factor and old weighing date warn only", func(t *testing.T) {
		t.Parallel()

		data := profiles.RegistrationData{
			FuelFlowFactorPct: floatPtr(35),
			WeightAndBalance: profiles.RegistrationWeightAndBalance{
				EmptyMassKg:  730,
				EmptyArmM:    2.22,
				WeighingDate: strPtr("2014-01-10"),
			},
		}

		msgs := profiles.ValidateRegistration("OE-TST", data, 1150.0, now)
		assert.False(t, profiles.HasErrors(msgs))
		assert.Len(t, msgs, 2)
		assert.Equal(t, "high_fuel_flow_factor", msgs[0].Code)
		assert.Equal(t, "old_weighing_date", msgs[1].Code)
	})

	t.Run("NaN in any fields on registration rejected", func(t *testing.T) {
		t.Parallel()

		data := profiles.RegistrationData{
			WeightAndBalance: profiles.RegistrationWeightAndBalance{
				EmptyMassKg:        725,
				EmptyArmM:          2.2,
				WeighingDoc:        map[string]any{"page": math.NaN()},
				WBExcelCrosscheck:  math.Inf(1),
				SkyDemonCrosscheck: []any{math.Inf(-1)},
			},
		}

		msgs := profiles.ValidateRegistration("OE-TST", data, 1150.0, now)
		assert.True(t, profiles.HasErrors(msgs))
		assert.Len(t, msgs, 3)
	})
}

func TestParseImportDocument_StrictValidation(t *testing.T) {
	t.Parallel()

	t.Run("spoofed status and verified_by_owner stripped", func(t *testing.T) {
		t.Parallel()

		raw := `
format_version: 1
kind: aircraft_type
status: verified
verified_by_owner: "2026-12-19"
confirmed_at: "2026-12-19T00:00:00Z"
identity:
  code: TST-180
  name: Test Aircraft 180
limitations:
  max_demonstrated_crosswind_kt: 17
  mtow_kg: 1150
fuel:
  total_l: 180
  unusable_l: 8
  usable_l: 172
cruise_default:
  tas_kt: 114
  fuel_flow_l_h: 34
`
		parsed, msgs := profiles.ParseImportDocument(profiles.KindAircraftType, raw)
		assert.Empty(t, msgs)
		require.NotNil(t, parsed)
		require.NotNil(t, parsed.AircraftType)
		assert.Equal(t, "TST-180", parsed.AircraftTypeCode)
		assert.Equal(t, "Test Aircraft 180", parsed.AircraftTypeName)
		assert.InDelta(t, 17.0, parsed.AircraftType.Limitations.MaxDemonstratedCrosswindKt, 1e-9)
	})

	t.Run("aircraft type with only crosswind 99 rejected", func(t *testing.T) {
		t.Parallel()

		raw := `
format_version: 1
kind: aircraft_type
identity:
  code: TST-99
  name: Partial Type
limitations:
  max_demonstrated_crosswind_kt: 99
`
		parsed, msgs := profiles.ParseImportDocument(profiles.KindAircraftType, raw)
		assert.Nil(t, parsed)
		assert.True(t, profiles.HasErrors(msgs))
	})

	t.Run("flat root aliases rejected on aircraft type", func(t *testing.T) {
		t.Parallel()

		raw := `
format_version: 1
kind: aircraft_type
max_demo_crosswind_kt: 15
mtow_kg: 1150
`
		parsed, msgs := profiles.ParseImportDocument(profiles.KindAircraftType, raw)
		assert.Nil(t, parsed)
		assert.True(t, profiles.HasErrors(msgs))
	})

	t.Run("minima missing temp_dewpoint_spread_green_min_c rejected", func(t *testing.T) {
		t.Parallel()

		raw := `
format_version: 1
kind: minima
personal_minima:
  ceiling_aal_green_min_ft: 2500
  visibility_green_min_km: 8
  crosswind_green_max_kt: 10
  tailwind_green_max_kt: 5
  surface_wind_green_max_kt: 15
  gust_spread_green_max_kt: 10
fuel_margins:
  contingency_pct: 5
  extra_margin_min: 0
  final_reserve_min: 30
`
		parsed, msgs := profiles.ParseImportDocument(profiles.KindMinima, raw)
		assert.Nil(t, parsed)
		require.True(t, profiles.HasErrors(msgs))
		assert.Equal(t, "missing_required_field", msgs[0].Code)
		require.NotNil(t, msgs[0].Field)
		assert.Equal(t, "personal_minima.temp_dewpoint_spread_green_min_c", *msgs[0].Field)
	})

	t.Run("minima with unknown key rejected", func(t *testing.T) {
		t.Parallel()

		raw := `
format_version: 1
kind: minima
unexpected_key: true
personal_minima:
  ceiling_aal_green_min_ft: 2500
  visibility_green_min_km: 8
  crosswind_green_max_kt: 10
  tailwind_green_max_kt: 5
  surface_wind_green_max_kt: 15
  gust_spread_green_max_kt: 10
  temp_dewpoint_spread_green_min_c: 3
fuel_margins:
  contingency_pct: 5
  extra_margin_min: 0
  final_reserve_min: 30
`
		parsed, msgs := profiles.ParseImportDocument(profiles.KindMinima, raw)
		assert.Nil(t, parsed)
		assert.True(t, profiles.HasErrors(msgs))
	})

	t.Run("registration active string false rejected", func(t *testing.T) {
		t.Parallel()

		raw := `
format_version: 1
kind: registration
registration: OE-TST
type_code: TST-180
active: "false"
weight_and_balance:
  empty_mass_kg: 725
  empty_arm_m: 2.2
`
		parsed, msgs := profiles.ParseImportDocument(profiles.KindRegistration, raw)
		assert.Nil(t, parsed)
		assert.True(t, profiles.HasErrors(msgs))
	})

	t.Run(
		"registration omitting active leaves RegistrationActive nil and normalizes unquoted date",
		func(t *testing.T) {
			t.Parallel()

			raw := `
format_version: 1
kind: registration
registration: OE-TST
type_code: TST-180
weight_and_balance:
  empty_mass_kg: 725
  empty_arm_m: 2.2
  weighing_date: 2025-06-15
`
			parsed, msgs := profiles.ParseImportDocument(profiles.KindRegistration, raw)
			assert.Empty(t, msgs)
			require.NotNil(t, parsed)
			assert.Nil(t, parsed.RegistrationActive)
			require.NotNil(t, parsed.RegistrationData)
			require.NotNil(t, parsed.RegistrationData.WeightAndBalance.WeighingDate)
			assert.Equal(t, "2025-06-15", *parsed.RegistrationData.WeightAndBalance.WeighingDate)
		},
	)

	t.Run("aircraft type with .nan in identity.poh_ref rejected", func(t *testing.T) {
		t.Parallel()

		raw := `
format_version: 1
kind: aircraft_type
identity:
  code: TST-180
  name: Test Aircraft 180
  poh_ref:
    edition: .nan
limitations:
  max_demonstrated_crosswind_kt: 17
  mtow_kg: 1150
fuel:
  total_l: 180
  unusable_l: 8
  usable_l: 172
cruise_default:
  tas_kt: 114
  fuel_flow_l_h: 34
`
		parsed, msgs := profiles.ParseImportDocument(profiles.KindAircraftType, raw)
		assert.Nil(t, parsed)
		require.True(t, profiles.HasErrors(msgs))
		require.NotNil(t, msgs[0].Field)
		assert.Equal(t, "identity.poh_ref", *msgs[0].Field)
	})

	t.Run("aircraft type with unquoted date in identity.poh_ref normalized to YYYY-MM-DD", func(t *testing.T) {
		t.Parallel()

		raw := `
format_version: 1
kind: aircraft_type
identity:
  code: TST-180
  name: Test Aircraft 180
  poh_ref:
    published: 2025-06-15
limitations:
  max_demonstrated_crosswind_kt: 17
  mtow_kg: 1150
fuel:
  total_l: 180
  unusable_l: 8
  usable_l: 172
cruise_default:
  tas_kt: 114
  fuel_flow_l_h: 34
`
		parsed, msgs := profiles.ParseImportDocument(profiles.KindAircraftType, raw)
		assert.Empty(t, msgs)
		require.NotNil(t, parsed)
		require.NotNil(t, parsed.AircraftType)
		require.NotNil(t, parsed.AircraftType.Identity)
		pohMap, ok := parsed.AircraftType.Identity.POHRef.(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "2025-06-15", pohMap["published"])
		_, _, err := profiles.CanonicalJSON(*parsed.AircraftType)
		require.NoError(t, err)
	})

	t.Run("registration with .nan in weighing_doc rejected", func(t *testing.T) {
		t.Parallel()

		raw := `
format_version: 1
kind: registration
registration: OE-TST
type_code: TST-180
weight_and_balance:
  empty_mass_kg: 725
  empty_arm_m: 2.2
  weighing_doc: .nan
`
		parsed, msgs := profiles.ParseImportDocument(profiles.KindRegistration, raw)
		assert.Nil(t, parsed)
		require.True(t, profiles.HasErrors(msgs))
		require.NotNil(t, msgs[0].Field)
		assert.Equal(t, "weight_and_balance.weighing_doc", *msgs[0].Field)
	})
}

func TestParseImportDocument_SizeAndYAMLLimits(t *testing.T) {
	t.Parallel()

	t.Run("document just under 1 MiB passes size check", func(t *testing.T) {
		t.Parallel()

		prefix := "format_version: 1\nkind: pilot\nhome_base: LZZ1\nnight_vfr_privilege: false\n# "
		padLen := profiles.MaxImportBytes - len(prefix) - 16
		doc := prefix + strings.Repeat("x", padLen) + "\n"
		require.Less(t, len(doc), profiles.MaxImportBytes)

		parsed, msgs := profiles.ParseImportDocument(profiles.KindPilot, doc)
		assert.Empty(t, msgs)
		require.NotNil(t, parsed)
		require.NotNil(t, parsed.Pilot)
		require.NotNil(t, parsed.Pilot.HomeBase)
		assert.Equal(t, "LZZ1", *parsed.Pilot.HomeBase)
	})

	t.Run("document over 1 MiB rejected", func(t *testing.T) {
		t.Parallel()

		oversized := strings.Repeat("a", profiles.MaxImportBytes+1)
		parsed, msgs := profiles.ParseImportDocument(profiles.KindPilot, oversized)
		assert.Nil(t, parsed)
		require.Len(t, msgs, 1)
		assert.Equal(t, "payload_too_large", msgs[0].Code)
	})

	t.Run("YAML alias bomb rejected", func(t *testing.T) {
		t.Parallel()

		bomb := `format_version: 1
kind: aircraft_type
identity:
  code: TST-180
  name: Test Aircraft 180
limitations:
  max_demonstrated_crosswind_kt: 17
  mtow_kg: 1150
fuel:
  total_l: 180
  unusable_l: 8
  usable_l: 172
cruise_default:
  tas_kt: 114
  fuel_flow_l_h: 34
sources:
  a: &a ["x","x","x","x","x","x","x","x","x","x"]
  b: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a]
  c: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b]
  d: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c]
  e: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d,*d]
`
		parsed, msgs := profiles.ParseImportDocument(profiles.KindAircraftType, bomb)
		assert.Nil(t, parsed)
		require.True(t, profiles.HasErrors(msgs))
		assert.Equal(t, "yaml_aliases_forbidden", msgs[0].Code)
	})

	t.Run("oversized canonical JSON rejected", func(t *testing.T) {
		t.Parallel()

		oversized := map[string]any{
			"blob": strings.Repeat("a", (1<<20)+64),
		}
		_, _, err := profiles.CanonicalJSON(oversized)
		require.ErrorIs(t, err, profiles.ErrDocumentTooLarge)
	})

	t.Run("excessive YAML node count rejected as yaml_too_complex", func(t *testing.T) {
		t.Parallel()

		var b strings.Builder
		b.WriteString("format_version: 1\nkind: aircraft_type\nsources:\n  items: [")
		for i := range 20050 {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('1')
		}
		b.WriteString("]\n")

		parsed, msgs := profiles.ParseImportDocument(profiles.KindAircraftType, b.String())
		assert.Nil(t, parsed)
		require.True(t, profiles.HasErrors(msgs))
		assert.Equal(t, "yaml_too_complex", msgs[0].Code)
	})

	t.Run("deeply nested YAML rejected", func(t *testing.T) {
		t.Parallel()

		var b strings.Builder
		b.WriteString("format_version: 1\nkind: aircraft_type\nsources:\n")
		for i := range 200 {
			b.WriteString(strings.Repeat(" ", (i+1)*2))
			b.WriteString("k:\n")
		}
		b.WriteString(strings.Repeat(" ", 402))
		b.WriteString("leaf: 1\n")

		parsed, msgs := profiles.ParseImportDocument(profiles.KindAircraftType, b.String())
		assert.Nil(t, parsed)
		require.True(t, profiles.HasErrors(msgs))
		assert.Equal(t, "yaml_too_complex", msgs[0].Code)
	})
}

func TestDiffJSON(t *testing.T) {
	t.Parallel()

	prev := profiles.DefaultPersonalMinima()
	next := profiles.DefaultPersonalMinima()
	next.PersonalMinima.CeilingAALGreenMinFt = 3000
	next.FuelMargins.ContingencyPct = 10
	next.FuelMargins.FinalReserveMin = 45

	prevRaw, prevHash, err := profiles.CanonicalJSON(prev)
	require.NoError(t, err)
	nextRaw, nextHash, err := profiles.CanonicalJSON(next)
	require.NoError(t, err)
	assert.NotEqual(t, prevHash, nextHash)

	diffs, err := profiles.DiffJSON(prevRaw, nextRaw)
	require.NoError(t, err)
	require.Len(t, diffs, 3)
	assert.Equal(t, "fuel_margins.contingency_pct", diffs[0].Path)
	assert.Equal(t, "fuel_margins.final_reserve_min", diffs[1].Path)
	assert.Equal(t, "personal_minima.ceiling_aal_green_min_ft", diffs[2].Path)
}

func TestAircraftSnapshotHashAndDiffIncludesIdentity(t *testing.T) {
	t.Parallel()

	t.Run("aircraft type identity changes update hash and diff", func(t *testing.T) {
		t.Parallel()

		dataRaw, _, err := profiles.CanonicalJSON(validAircraftTypeData())
		require.NoError(t, err)

		snap1, hash1, err := profiles.AircraftTypeSnapshotJSON("TYPE-A", "Type Alpha", dataRaw)
		require.NoError(t, err)
		snap2, hash2, err := profiles.AircraftTypeSnapshotJSON("TYPE-B", "Type Bravo", dataRaw)
		require.NoError(t, err)
		assert.NotEqual(t, hash1, hash2)

		diffs, err := profiles.DiffJSON(snap1, snap2)
		require.NoError(t, err)
		require.Len(t, diffs, 2)
		assert.Equal(t, "code", diffs[0].Path)
		assert.Equal(t, "TYPE-A", diffs[0].OldValue)
		assert.Equal(t, "TYPE-B", diffs[0].NewValue)
		assert.Equal(t, "name", diffs[1].Path)
		assert.Equal(t, "Type Alpha", diffs[1].OldValue)
		assert.Equal(t, "Type Bravo", diffs[1].NewValue)
	})

	t.Run("registration identity changes update hash and diff", func(t *testing.T) {
		t.Parallel()

		regData := profiles.RegistrationData{
			WeightAndBalance: profiles.RegistrationWeightAndBalance{
				EmptyMassKg: 725,
				EmptyArmM:   2.2,
			},
		}
		dataRaw, _, err := profiles.CanonicalJSON(regData)
		require.NoError(t, err)

		snap1, hash1, err := profiles.RegistrationSnapshotJSON("OE-TST", "TYPE-A", true, dataRaw)
		require.NoError(t, err)
		snap2, hash2, err := profiles.RegistrationSnapshotJSON("OE-TST", "TYPE-B", false, dataRaw)
		require.NoError(t, err)
		assert.NotEqual(t, hash1, hash2)

		diffs, err := profiles.DiffJSON(snap1, snap2)
		require.NoError(t, err)
		require.Len(t, diffs, 2)
		assert.Equal(t, "active", diffs[0].Path)
		assert.Equal(t, true, diffs[0].OldValue)
		assert.Equal(t, false, diffs[0].NewValue)
		assert.Equal(t, "type_code", diffs[1].Path)
		assert.Equal(t, "TYPE-A", diffs[1].OldValue)
		assert.Equal(t, "TYPE-B", diffs[1].NewValue)
	})
}

func TestFuelAllowanceBaselines(t *testing.T) {
	t.Parallel()

	mkRaw := func(taxi, landing, pohTaxi, pohLanding *float64, sources map[string]any) []byte {
		d := validAircraftTypeData()
		d.Fuel.TaxiFuelL = taxi
		d.Fuel.LandingAllowanceL = landing
		d.Fuel.POHTaxiFuelL = pohTaxi
		d.Fuel.POHLandingAllowanceL = pohLanding
		d.Sources = sources
		raw, _, err := profiles.CanonicalJSON(d)
		require.NoError(t, err)
		return raw
	}

	t.Run("operational fuel values without explicit POH never lock subsequent edits", func(t *testing.T) {
		t.Parallel()

		baselines := profiles.ExtractFuelAllowanceBaselines([]profiles.RevisionFuelRecord{
			{Status: "unverified", Data: mkRaw(floatPtr(5.05), floatPtr(5.0), nil, nil, nil)},
			{Status: "confirmed", Data: mkRaw(floatPtr(5.05), floatPtr(5.0), nil, nil, nil)},
		})
		assert.Nil(t, baselines.TaxiFuelL)
		assert.Nil(t, baselines.LandingAllowanceL)

		lowered := validAircraftTypeData()
		lowered.Fuel.TaxiFuelL = floatPtr(3.5)
		lowered.Fuel.LandingAllowanceL = floatPtr(3.0)
		assert.Empty(t, profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", lowered, baselines))

		cleared := validAircraftTypeData()
		cleared.Fuel.TaxiFuelL = floatPtr(5.05)
		cleared.Fuel.LandingAllowanceL = nil
		assert.Empty(t, profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", cleared, baselines))
	})

	t.Run("unconfirmed revision with explicit POH does not lock subsequent revisions", func(t *testing.T) {
		t.Parallel()

		baselines := profiles.ExtractFuelAllowanceBaselines([]profiles.RevisionFuelRecord{
			{Status: "unverified", Data: mkRaw(floatPtr(6.0), floatPtr(4.0), floatPtr(6.0), floatPtr(4.0), nil)},
		})
		assert.Nil(t, baselines.TaxiFuelL)
		assert.Nil(t, baselines.LandingAllowanceL)

		lower := validAircraftTypeData()
		lower.Fuel.TaxiFuelL = floatPtr(4.0)
		lower.Fuel.LandingAllowanceL = nil
		assert.Empty(t, profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", lower, baselines))
	})

	t.Run("uses newest confirmed revision that declares an explicit POH baseline", func(t *testing.T) {
		t.Parallel()

		baselines := profiles.ExtractFuelAllowanceBaselines([]profiles.RevisionFuelRecord{
			{Status: "confirmed", Data: mkRaw(floatPtr(5.0), floatPtr(3.0), floatPtr(5.0), floatPtr(3.0), nil)},
			{Status: "confirmed", Data: mkRaw(floatPtr(4.0), floatPtr(4.0), floatPtr(4.0), nil, nil)},
			{Status: "confirmed", Data: mkRaw(floatPtr(7.0), floatPtr(6.0), nil, nil, nil)},
			{Status: "unverified", Data: mkRaw(floatPtr(9.0), floatPtr(8.0), floatPtr(9.0), floatPtr(8.0), nil)},
		})
		require.NotNil(t, baselines.TaxiFuelL)
		assert.InDelta(t, 4.0, *baselines.TaxiFuelL, 1e-9)
		require.NotNil(t, baselines.LandingAllowanceL)
		assert.InDelta(t, 3.0, *baselines.LandingAllowanceL, 1e-9)

		atNewFloor := validAircraftTypeData()
		atNewFloor.Fuel.TaxiFuelL = floatPtr(4.0)
		atNewFloor.Fuel.LandingAllowanceL = floatPtr(3.0)
		assert.Empty(t, profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", atNewFloor, baselines))

		belowNewFloor := validAircraftTypeData()
		belowNewFloor.Fuel.TaxiFuelL = floatPtr(3.5)
		belowNewFloor.Fuel.LandingAllowanceL = floatPtr(2.5)
		msgs := profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", belowNewFloor, baselines)
		require.Len(t, msgs, 2)
		assert.Equal(t, "below_raise_only_floor", msgs[0].Code)
		assert.Equal(t, "below_raise_only_floor", msgs[1].Code)
	})

	t.Run("explicit fuel POH fields reject non-finite or negative and enforce max floor", func(t *testing.T) {
		t.Parallel()

		data := validAircraftTypeData()
		data.Fuel.POHTaxiFuelL = floatPtr(6.0)
		data.Fuel.TaxiFuelL = floatPtr(5.5)
		data.Fuel.POHLandingAllowanceL = floatPtr(-1.0)
		data.Sources = map[string]any{"poh_taxi_fuel_l": math.NaN()}

		msgs := profiles.ValidateAircraftTypeWithBaselines(
			"TST-180",
			"Test 180",
			data,
			profiles.FuelAllowanceBaselines{TaxiFuelL: floatPtr(5.0)},
		)
		require.True(t, profiles.HasErrors(msgs))
		codes := make([]string, 0, len(msgs))
		for _, m := range msgs {
			codes = append(codes, m.Code)
		}
		assert.Contains(t, codes, "below_raise_only_floor")
		assert.Contains(t, codes, "invalid_aircraft_bounds")
	})

	t.Run(
		"confirmed explicit POH landing floor rejects lowering or clearing while allowing equal or higher",
		func(t *testing.T) {
			t.Parallel()

			baselines := profiles.ExtractFuelAllowanceBaselines([]profiles.RevisionFuelRecord{
				{Status: "confirmed", Data: mkRaw(floatPtr(5.05), floatPtr(3.0), floatPtr(5.05), floatPtr(3.0), nil)},
			})
			require.NotNil(t, baselines.TaxiFuelL)
			require.NotNil(t, baselines.LandingAllowanceL)
			assert.InDelta(t, 5.05, *baselines.TaxiFuelL, 1e-9)
			assert.InDelta(t, 3.0, *baselines.LandingAllowanceL, 1e-9)

			raised := validAircraftTypeData()
			raised.Fuel.TaxiFuelL = floatPtr(8.0)
			raised.Fuel.LandingAllowanceL = floatPtr(5.0)
			assert.Empty(t, profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", raised, baselines))

			atFloor := validAircraftTypeData()
			atFloor.Fuel.TaxiFuelL = floatPtr(5.05)
			atFloor.Fuel.LandingAllowanceL = floatPtr(3.0)
			assert.Empty(t, profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", atFloor, baselines))

			below := validAircraftTypeData()
			below.Fuel.TaxiFuelL = floatPtr(4.0)
			below.Fuel.LandingAllowanceL = floatPtr(2.0)
			belowMsgs := profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", below, baselines)
			require.Len(t, belowMsgs, 2)
			assert.Equal(t, "below_raise_only_floor", belowMsgs[0].Code)
			assert.Equal(t, "below_raise_only_floor", belowMsgs[1].Code)

			cleared := validAircraftTypeData()
			cleared.Fuel.TaxiFuelL = nil
			cleared.Fuel.LandingAllowanceL = nil
			clearedMsgs := profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", cleared, baselines)
			require.Len(t, clearedMsgs, 2)
			assert.Equal(t, "below_raise_only_floor", clearedMsgs[0].Code)
			assert.Equal(t, "below_raise_only_floor", clearedMsgs[1].Code)
		},
	)

	t.Run(
		"explicit POH baseline in fuel and sources on raised rev 1 allows returning to POH floor",
		func(t *testing.T) {
			t.Parallel()

			rev1JSON := mkRaw(
				floatPtr(6.0),
				floatPtr(5.0),
				floatPtr(4.0),
				nil,
				map[string]any{"poh_landing_allowance_l": 2.5},
			)

			baselines := profiles.ExtractFuelAllowanceBaselines([]profiles.RevisionFuelRecord{
				{Status: "confirmed", Data: rev1JSON},
			})
			require.NotNil(t, baselines.TaxiFuelL)
			require.NotNil(t, baselines.LandingAllowanceL)
			assert.InDelta(t, 4.0, *baselines.TaxiFuelL, 1e-9)
			assert.InDelta(t, 2.5, *baselines.LandingAllowanceL, 1e-9)

			atPOH := validAircraftTypeData()
			atPOH.Fuel.POHTaxiFuelL = floatPtr(4.0)
			atPOH.Fuel.TaxiFuelL = floatPtr(4.0)
			atPOH.Fuel.LandingAllowanceL = floatPtr(2.5)
			assert.Empty(t, profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", atPOH, baselines))

			belowPOH := validAircraftTypeData()
			belowPOH.Fuel.TaxiFuelL = floatPtr(3.5)
			belowPOH.Fuel.LandingAllowanceL = floatPtr(2.0)
			msgs := profiles.ValidateAircraftTypeWithBaselines("TST-180", "Test 180", belowPOH, baselines)
			require.Len(t, msgs, 2)
			assert.Equal(t, "below_raise_only_floor", msgs[0].Code)
			assert.Equal(t, "below_raise_only_floor", msgs[1].Code)
		})
}

func FuzzParseImport(f *testing.F) {
	f.Add(profiles.KindPilot, "format_version: 1\nkind: pilot\nhome_base: LZZ1\nnight_vfr_privilege: true\n")
	f.Add(profiles.KindMinima, strings.Join([]string{
		`{"format_version":1,"kind":"minima","personal_minima":{"ceiling_aal_green_min_ft":2500,`,
		`"visibility_green_min_km":8,"crosswind_green_max_kt":10,"tailwind_green_max_kt":5,`,
		`"surface_wind_green_max_kt":15,"gust_spread_green_max_kt":10,"temp_dewpoint_spread_green_min_c":3},`,
		`"fuel_margins":{"contingency_pct":5,"extra_margin_min":0,"final_reserve_min":30}}`,
	}, ""))
	f.Add(profiles.KindAircraftType, strings.Join([]string{
		"format_version: 1\nkind: aircraft_type\nidentity:\n  code: TST-180\n  name: Test\n",
		"limitations:\n  max_demonstrated_crosswind_kt: 15\n  mtow_kg: 1150\n",
		"fuel:\n  total_l: 180\n  unusable_l: 8\n  usable_l: 172\n",
		"cruise_default:\n  tas_kt: 114\n  fuel_flow_l_h: 34\n",
	}, ""))
	f.Add(profiles.KindRegistration, strings.Join([]string{
		"format_version: 1\nkind: registration\nregistration: OE-TST\n",
		"type_code: TST-180\nfuel_flow_factor_pct: 5\n",
		"weight_and_balance:\n  empty_mass_kg: 725\n  empty_arm_m: 2.2\n",
	}, ""))
	f.Add("unknown", ":::not-yaml:::\x00\xff")
	f.Add(profiles.KindPilot, "")

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, kind string, doc string) {
		parsed, msgs := profiles.ParseImportDocument(kind, doc)
		if parsed == nil {
			require.True(t, profiles.HasErrors(msgs), "a rejected document says why")
			return
		}
		if profiles.HasErrors(msgs) {
			return
		}
		require.Equal(t, kind, parsed.Kind)
		switch parsed.Kind {
		case profiles.KindPilot:
			require.NotNil(t, parsed.Pilot)
			requireStorable(t, *parsed.Pilot, profiles.ValidatePilot(*parsed.Pilot, nil))
		case profiles.KindMinima:
			require.NotNil(t, parsed.Minima)
			requireStorable(t, *parsed.Minima, profiles.ValidatePersonalMinima(*parsed.Minima, nil))
		case profiles.KindAircraftType:
			require.NotNil(t, parsed.AircraftType)
			requireStorable(t, *parsed.AircraftType, profiles.ValidateAircraftType(
				parsed.AircraftTypeCode,
				parsed.AircraftTypeName,
				*parsed.AircraftType,
			))
		case profiles.KindRegistration:
			require.NotNil(t, parsed.RegistrationData)
			requireStorable(t, *parsed.RegistrationData,
				profiles.ValidateRegistration(parsed.Registration, *parsed.RegistrationData, 1150, now))
		default:
			t.Fatalf("unknown kind %q accepted", parsed.Kind)
		}
	})
}

// requireStorable requires that data which passes validation can be stored and read back.
func requireStorable[T any](t *testing.T, data T, msgs []profiles.Message) {
	t.Helper()

	if profiles.HasErrors(msgs) {
		return
	}
	stored, _, err := profiles.CanonicalJSON(data)
	if errors.Is(err, profiles.ErrDocumentTooLarge) {
		return
	}
	require.NoError(t, err)
	var read T
	require.NoError(t, json.Unmarshal(stored, &read))
}

func TestParseImportDocument_RejectsYAMLEscapedNUL(t *testing.T) {
	t.Parallel()

	for _, esc := range []string{`"\x00"`, `"\0"`} {
		doc := "format_version: 1\nkind: pilot\nhome_base: " + esc + "\nnight_vfr_privilege: true\n"
		parsed, msgs := profiles.ParseImportDocument(profiles.KindPilot, doc)
		assert.Nil(t, parsed)
		require.NotEmpty(t, msgs)
		assert.Equal(t, "invalid_nul_byte", msgs[0].Code)
	}
}

func TestParseImportDocument_RejectsYAMLBinaryTag(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		kind string
		doc  string
	}{
		{
			name: "pilot !!binary NUL byte",
			kind: profiles.KindPilot,
			doc:  "format_version: 1\nkind: pilot\nhome_base: !!binary \"AA==\"\nnight_vfr_privilege: true\n",
		},
		{
			name: "pilot !!binary invalid UTF-8",
			kind: profiles.KindPilot,
			doc:  "format_version: 1\nkind: pilot\nhome_base: !!binary \"/w==\"\nnight_vfr_privilege: true\n",
		},
		{
			name: "pilot full URI binary tag NUL byte",
			kind: profiles.KindPilot,
			doc:  "format_version: 1\nkind: pilot\nhome_base: !<tag:yaml.org,2002:binary> \"AA==\"\nnight_vfr_privilege: true\n",
		},
		{
			name: "aircraft_type !!binary NUL byte in identity name",
			kind: profiles.KindAircraftType,
			doc: strings.Join([]string{
				"format_version: 1\nkind: aircraft_type\nidentity:\n  code: TST-180\n  name: !!binary \"AA==\"\n",
				"limitations:\n  max_demonstrated_crosswind_kt: 15\n  mtow_kg: 1150\n",
				"fuel:\n  total_l: 180\n  unusable_l: 8\n  usable_l: 172\n",
				"cruise_default:\n  tas_kt: 114\n  fuel_flow_l_h: 34\n",
			}, ""),
		},
		{
			name: "aircraft_type !!binary invalid UTF-8 in sources",
			kind: profiles.KindAircraftType,
			doc: strings.Join([]string{
				"format_version: 1\nkind: aircraft_type\nidentity:\n  code: TST-180\n  name: Test\n",
				"limitations:\n  max_demonstrated_crosswind_kt: 15\n  mtow_kg: 1150\n",
				"fuel:\n  total_l: 180\n  unusable_l: 8\n  usable_l: 172\n",
				"cruise_default:\n  tas_kt: 114\n  fuel_flow_l_h: 34\n",
				"sources:\n  note: !!binary \"/w==\"\n",
			}, ""),
		},
		{
			name: "registration !!binary NUL byte in operator",
			kind: profiles.KindRegistration,
			doc: strings.Join([]string{
				"format_version: 1\nkind: registration\nregistration: OE-TST\n",
				"type_code: TST-180\noperator: !!binary \"AA==\"\n",
				"weight_and_balance:\n  empty_mass_kg: 725\n  empty_arm_m: 2.2\n",
			}, ""),
		},
		{
			name: "minima !!binary invalid UTF-8 in status",
			kind: profiles.KindMinima,
			doc: strings.Join([]string{
				"format_version: 1\nkind: minima\nstatus: !!binary \"/w==\"\n",
				"personal_minima:\n  ceiling_aal_green_min_ft: 2500\n  visibility_green_min_km: 8\n",
				"  crosswind_green_max_kt: 10\n  tailwind_green_max_kt: 5\n  surface_wind_green_max_kt: 15\n",
				"  gust_spread_green_max_kt: 10\n  temp_dewpoint_spread_green_min_c: 3\n",
				"fuel_margins:\n  contingency_pct: 5\n  extra_margin_min: 0\n  final_reserve_min: 30\n",
			}, ""),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			parsed, msgs := profiles.ParseImportDocument(tc.kind, tc.doc)
			assert.Nil(t, parsed)
			require.NotEmpty(t, msgs)
			assert.True(t, profiles.HasErrors(msgs))
			assert.Equal(t, "yaml_binary_forbidden", msgs[0].Code)
		})
	}
}

func TestValidateAircraftType_DefaultCruiseProfileWithoutTable(t *testing.T) {
	t.Parallel()

	missing := "75_performance"
	data := profiles.AircraftTypeData{CruiseDefault: profiles.AircraftTypeCruiseDefault{Profile: &missing}}

	msgs := profiles.ValidateAircraftType("ZZT", "Route trainer", data)

	codes := []string{}
	for _, m := range msgs {
		if m.Severity == profiles.SeverityWarning {
			codes = append(codes, m.Code)
		}
	}
	assert.Contains(t, codes, "unknown_default_cruise_profile")
}
