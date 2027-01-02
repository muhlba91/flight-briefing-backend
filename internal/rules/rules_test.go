package rules_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

func TestLoad_EmbeddedLimits(t *testing.T) {
	t.Parallel()

	loaded, err := rules.Load()
	require.NoError(t, err)
	require.NotNil(t, loaded)

	assert.Equal(t, 1, loaded.SchemaVersion)
	assert.Equal(t, "1.4.0", loaded.Version)
	assert.Equal(t, "AT", loaded.Jurisdiction)
	assert.Len(t, loaded.SHA256, 64)

	assert.Equal(t, 15, loaded.Defaults.ETDBeforeMin)
	assert.Equal(t, 60, loaded.Defaults.ETDAfterMin)
	assert.InDelta(t, 25.0, loaded.ReferenceMaxDistanceNM(), 1e-9)
	assert.Equal(t, 1500, loaded.ReferenceMaxElevDiffFt())
	assert.InDelta(t, 3.0, loaded.AircraftCrosswindRedMarginKt(), 1e-9)
	assert.Equal(t, 30, loaded.DaylightSunsetMarginMin())
	assert.Equal(t, 90, loaded.MetarStaleAfterMin())
	assert.Equal(t, 50*time.Minute, loaded.TafPublicationDelay())
	assert.Equal(t, 30, loaded.ShortlyAfterWindowMin())

	assert.Equal(t, 1500, loaded.CeilingLegalRedFt())
	assert.Equal(t, 5000, loaded.VisibilityLegalRedM())
	assert.InDelta(t, 10.0, loaded.TailwindSafetyRedKt(), 1e-9)
	assert.InDelta(t, 25.0, loaded.SurfaceWindSafetyRedKt(), 1e-9)
	assert.InDelta(t, 15.0, loaded.GustSpreadSafetyRedKt(), 1e-9)

	assert.Equal(t, 2500, loaded.PersonalDefaults.CeilingGreenMinFt)
	assert.Equal(t, 8000, loaded.PersonalDefaults.VisibilityGreenMinM)
	assert.InDelta(t, 8.0, loaded.PersonalDefaults.VisibilityGreenMinKm, 1e-9)
	assert.InDelta(t, 10.0, loaded.PersonalDefaults.CrosswindGreenMaxKt, 1e-9)
	assert.InDelta(t, 5.0, loaded.PersonalDefaults.TailwindGreenMaxKt, 1e-9)
	assert.InDelta(t, 15.0, loaded.PersonalDefaults.SurfaceWindGreenMaxKt, 1e-9)
	assert.InDelta(t, 10.0, loaded.PersonalDefaults.GustSpreadGreenMaxKt, 1e-9)
	assert.InDelta(t, 3.0, loaded.PersonalDefaults.DewpointSpreadGreenMinC, 1e-9)

	assert.Len(t, loaded.Checks, 10)
	assert.Len(t, loaded.CheckOrder, 10)
	assert.Len(t, loaded.LaterFeatures, 19)

	ceiling, ok := loaded.Check(rules.CheckCeiling)
	require.True(t, ok)
	assert.Equal(t, rules.UnitFeet, ceiling.Unit)
	assert.Equal(t, rules.BasisLegal, ceiling.RedBasis)
	assert.Equal(t, rules.BasisSafety, ceiling.SecondaryRedBasis)
	require.NotNil(t, ceiling.GreenDefault)
	require.NotNil(t, ceiling.RedLimit)
	assert.InDelta(t, 2500.0, *ceiling.GreenDefault, 1e-9)
	assert.InDelta(t, 1500.0, *ceiling.RedLimit, 1e-9)

	laterLabels := make([]string, 0, len(loaded.LaterFeatures))
	for _, item := range loaded.LaterFeatures {
		assert.Equal(t, rules.LaterPhaseReason, item.Reason)
		assert.NotEmpty(t, item.Item)
		laterLabels = append(laterLabels, item.Item)
	}
	assert.Contains(t, laterLabels, "Planned altitude vs aircraft capability")
}

func TestParse_CustomThresholdsPropagateToTypedAccessors(t *testing.T) {
	t.Parallel()

	payload := validYAMLFixture()
	payload = strings.Replace(payload, "red_limit: 1500.0", "red_limit: 2000.0", 1)
	payload = strings.Replace(payload, "red_limit: 25.0", "red_limit: 20.0", 1)
	payload = strings.Replace(
		payload,
		"aircraft_crosswind_red_margin_kt: 3.0",
		"aircraft_crosswind_red_margin_kt: 5.0",
		1,
	)
	payload = strings.Replace(payload, "green_default: 30.0", "green_default: 45.0", 1)

	parsed, err := rules.Parse([]byte(payload))
	require.NoError(t, err)
	assert.Equal(t, 2000, parsed.CeilingLegalRedFt())
	assert.InDelta(t, 20.0, parsed.SurfaceWindSafetyRedKt(), 1e-9)
	assert.InDelta(t, 5.0, parsed.AircraftCrosswindRedMarginKt(), 1e-9)
	assert.Equal(t, 45, parsed.DaylightSunsetMarginMin())
}

func TestLimitsYAML_PinsLegalAircraftSafetyValuesToSpec(t *testing.T) {
	t.Parallel()

	loaded, err := rules.Load()
	require.NoError(t, err)

	// 03f §3.0 fixed legal, aircraft and safety boundaries
	assert.Equal(t, 1500, loaded.CeilingLegalRedFt())
	assert.Equal(t, 5000, loaded.VisibilityLegalRedM())
	assert.InDelta(t, 3.0, loaded.AircraftCrosswindRedMarginKt(), 1e-9)
	assert.InDelta(t, 10.0, loaded.TailwindSafetyRedKt(), 1e-9)
	assert.InDelta(t, 25.0, loaded.SurfaceWindSafetyRedKt(), 1e-9)
	assert.InDelta(t, 15.0, loaded.GustSpreadSafetyRedKt(), 1e-9)
	assert.Equal(t, 30, loaded.DaylightSunsetMarginMin())

	// 03f §3.3 / D-017 / D-024 fixed operational defaults
	assert.Equal(t, 15, loaded.Defaults.ETDBeforeMin)
	assert.Equal(t, 60, loaded.Defaults.ETDAfterMin)
	assert.Equal(t, 90, loaded.MetarStaleAfterMin())
	assert.Equal(t, 50*time.Minute, loaded.TafPublicationDelay())
	assert.InDelta(t, 25.0, loaded.ReferenceMaxDistanceNM(), 1e-9)
	assert.Equal(t, 1500, loaded.ReferenceMaxElevDiffFt())

	// 03f §3.0 red bases per check
	expectedBases := map[string][2]string{
		rules.CheckCeiling:        {rules.BasisLegal, rules.BasisSafety},
		rules.CheckVisibility:     {rules.BasisLegal, ""},
		rules.CheckCrosswind:      {rules.BasisAircraft, ""},
		rules.CheckTailwind:       {rules.BasisSafety, ""},
		rules.CheckSurfaceWind:    {rules.BasisSafety, ""},
		rules.CheckGustSpread:     {rules.BasisSafety, ""},
		rules.CheckDewpointSpread: {"", ""},
		rules.CheckThunderstorm:   {rules.BasisSafety, ""},
		rules.CheckFreezingPrecip: {rules.BasisAircraft, rules.BasisSafety},
		rules.CheckDaylight:       {rules.BasisLegal, ""},
	}
	for code, want := range expectedBases {
		c, ok := loaded.Check(code)
		require.True(t, ok, "missing check %s", code)
		assert.Equal(t, want[0], c.RedBasis, "check %s red_basis", code)
		assert.Equal(t, want[1], c.SecondaryRedBasis, "check %s secondary_red_basis", code)
	}
	daylightCheck, ok := loaded.Check(rules.CheckDaylight)
	require.True(t, ok)
	assert.Nil(t, daylightCheck.RedLimit)
}

func TestParse_RejectsInvalidDocuments(t *testing.T) {
	t.Parallel()

	validBase := validYAMLFixture()
	_, baseErr := rules.Parse([]byte(validBase))
	require.NoError(t, baseErr)

	cases := []struct {
		name    string
		payload string
		wantErr error
	}{
		{
			name:    "empty document",
			payload: "",
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "missing schema_version",
			payload: strings.Replace(validBase, "schema_version: 1\n", "", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "unsupported schema_version",
			payload: strings.Replace(validBase, "schema_version: 1", "schema_version: 2", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "missing jurisdiction",
			payload: strings.Replace(validBase, "jurisdiction: AT\n", "", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "lowercase jurisdiction rejected",
			payload: strings.Replace(validBase, "jurisdiction: AT", "jurisdiction: at", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "three-letter jurisdiction rejected",
			payload: strings.Replace(validBase, "jurisdiction: AT", "jurisdiction: AUT", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "digit in jurisdiction rejected",
			payload: strings.Replace(validBase, "jurisdiction: AT", "jurisdiction: A1", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "unknown top-level key",
			payload: validBase + "\nunknown_extra_key: 1\n",
			wantErr: rules.ErrInvalidRules,
		},
		{
			name: "removed reason_templates rejected as unknown field",
			payload: strings.Replace(
				validBase,
				"    red_basis: legal\n  - code: visibility",
				"    red_basis: legal\n    reason_templates:\n      red: \"unused\"\n  - code: visibility",
				1,
			),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name: "yaml alias reference rejected",
			payload: strings.Replace(
				strings.Replace(validBase, "etd_after_min: 60", "etd_after_min: &shared 60", 1),
				"metar_stale_after_min: 90",
				"metar_stale_after_min: *shared",
				1,
			),
			wantErr: rules.ErrYAMLAliasForbidden,
		},
		{
			name:    "non-semver version banana rejected",
			payload: strings.Replace(validBase, `version: "1.0.0"`, `version: banana`, 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "incomplete semver version rejected",
			payload: strings.Replace(validBase, `version: "1.0.0"`, `version: "1.0"`, 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "zero etd_before_min rejected",
			payload: strings.Replace(validBase, "etd_before_min: 15", "etd_before_min: 0", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "missing etd_before_min rejected",
			payload: strings.Replace(validBase, "  etd_before_min: 15\n", "", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "zero taf_publication_delay_min rejected",
			payload: strings.Replace(validBase, "taf_publication_delay_min: 50", "taf_publication_delay_min: 0", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "zero metar_stale_after_min rejected",
			payload: strings.Replace(validBase, "metar_stale_after_min: 90", "metar_stale_after_min: 0", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "zero shortly_after_window_min rejected",
			payload: strings.Replace(validBase, "shortly_after_window_min: 30", "shortly_after_window_min: 0", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "nonsensical visibility red_limit 0.001 rejected",
			payload: strings.Replace(validBase, "red_limit: 5.0", "red_limit: 0.001", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "nonsensical tailwind red_limit 100000 rejected",
			payload: strings.Replace(validBase, "red_limit: 10.0", "red_limit: 100000", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "nonsensical surface_wind red_limit 100000 rejected",
			payload: strings.Replace(validBase, "red_limit: 25.0", "red_limit: 100000", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "wrong unit on ceiling rejected",
			payload: strings.Replace(validBase, "unit: ft", "unit: kt", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "flipped direction on ceiling rejected",
			payload: strings.Replace(validBase, "direction: higher_is_better", "direction: lower_is_better", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name: "removed metar_fresh_max_min rejected as unknown field",
			payload: strings.Replace(
				validBase,
				"  metar_stale_after_min: 90\n",
				"  metar_fresh_max_min: 60\n  metar_stale_after_min: 90\n",
				1,
			),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "core ETA window wider than the ETA window rejected",
			payload: strings.Replace(validBase, "core_eta_window_min: 30", "core_eta_window_min: 61", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "missing ETA window rejected",
			payload: strings.Replace(validBase, "  eta_window_min: 60\n", "", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name: "removed daylight_sunset_margin_min rejected as unknown field",
			payload: strings.Replace(
				validBase,
				"  metar_stale_after_min: 90\n",
				"  daylight_sunset_margin_min: 30\n  metar_stale_after_min: 90\n",
				1,
			),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name: "unused red_limit on daylight rejected",
			payload: strings.Replace(
				validBase,
				"  - code: daylight\n    unit: min\n    direction: higher_is_better\n    green_default: 30.0\n",
				"  - code: daylight\n    unit: min\n    direction: higher_is_better\n    green_default: 30.0\n    red_limit: 0.0\n",
				1,
			),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "invalid utf8 rejected",
			payload: string([]byte{0xff, 0xfe, 0xfd}),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "inverted higher_is_better thresholds",
			payload: strings.Replace(validBase, "green_default: 2500.0", "green_default: 1200.0", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "inverted lower_is_better thresholds",
			payload: strings.Replace(validBase, "green_default: 5.0", "green_default: 12.0", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "missing required fixed red_limit on ceiling",
			payload: strings.Replace(validBase, "    red_limit: 1500.0\n", "", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "non-positive fixed red_limit on visibility",
			payload: strings.Replace(validBase, "red_limit: 5.0", "red_limit: 0.0", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "missing red basis on required check",
			payload: strings.Replace(validBase, "red_basis: legal", "red_basis: \"\"", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "invalid red basis value",
			payload: strings.Replace(validBase, "red_basis: aircraft", "red_basis: personal", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "unknown unit",
			payload: strings.Replace(validBase, "unit: km", "unit: nm", 1),
			wantErr: rules.ErrInvalidRules,
		},
		{
			name:    "duplicate key",
			payload: validBase + "\nversion: \"2.0.0\"\n",
			wantErr: rules.ErrInvalidRules,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parsed, err := rules.Parse([]byte(tc.payload))
			if tc.wantErr == nil {
				require.NoError(t, err)
				require.NotNil(t, parsed)
				return
			}
			require.Error(t, err)
			require.ErrorIs(t, err, tc.wantErr)
			assert.Nil(t, parsed)
		})
	}
}

func TestParse_MissingRequiredCheck(t *testing.T) {
	t.Parallel()

	withoutDaylight := strings.Split(validYAMLFixture(), "  - code: daylight")[0] +
		"\nlater_features:\n  - \"NOTAMs\"\n"
	_, err := rules.Parse([]byte(withoutDaylight))
	require.Error(t, err)
	assert.ErrorIs(t, err, rules.ErrInvalidRules)
}

func validYAMLFixture() string {
	return `---
schema_version: 1
version: "1.0.0"
jurisdiction: AT

defaults:
  etd_before_min: 15
  etd_after_min: 60
  eta_window_min: 60
  core_eta_window_min: 30
  reference_max_distance_nm: 25.0
  reference_max_elev_diff_ft: 1500
  aircraft_crosswind_red_margin_kt: 3.0
  metar_stale_after_min: 90
  taf_publication_delay_min: 50
  shortly_after_window_min: 30

checks:
  - code: ceiling
    unit: ft
    direction: higher_is_better
    green_default: 2500.0
    red_limit: 1500.0
    red_basis: legal
  - code: visibility
    unit: km
    direction: higher_is_better
    green_default: 8.0
    red_limit: 5.0
    red_basis: legal
  - code: crosswind
    unit: kt
    direction: lower_is_better
    green_default: 10.0
    red_basis: aircraft
  - code: tailwind
    unit: kt
    direction: lower_is_better
    green_default: 5.0
    red_limit: 10.0
    red_basis: safety
  - code: surface_wind
    unit: kt
    direction: lower_is_better
    green_default: 15.0
    red_limit: 25.0
    red_basis: safety
  - code: gust_spread
    unit: kt
    direction: lower_is_better
    green_default: 10.0
    red_limit: 15.0
    red_basis: safety
  - code: dewpoint_spread
    unit: C
    direction: higher_is_better
    green_default: 3.0
  - code: thunderstorm
    unit: categorical
    direction: categorical
    red_basis: safety
  - code: freezing_precip
    unit: categorical
    direction: categorical
    red_basis: aircraft
  - code: daylight
    unit: min
    direction: higher_is_better
    green_default: 30.0
    red_basis: legal

later_features:
  - "NOTAMs"
`
}
