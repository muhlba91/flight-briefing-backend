package weather_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

type mivekGoldenFile struct {
	MivekVersion string             `json:"mivek_version"`
	AnchorUTC    string             `json:"anchor_utc"`
	Metars       []mivekMetarGolden `json:"metars"`
	Tafs         []mivekTafGolden   `json:"tafs"`
}

type mivekWindGolden struct {
	Degrees      *int   `json:"degrees"`
	IsVRB        bool   `json:"is_vrb"`
	Speed        *int   `json:"speed"`
	Gust         *int   `json:"gust"`
	MinVariation *int   `json:"min_variation"`
	MaxVariation *int   `json:"max_variation"`
	Unit         string `json:"unit"`
}

type mivekVisGolden struct {
	DistanceRaw  *string `json:"distance_raw"`
	MinDistance  *int    `json:"min_distance"`
	MinDirection *string `json:"min_direction"`
}

type mivekCloudGolden struct {
	Cover    *string `json:"cover"`
	HeightFt *int    `json:"height_ft"`
	Type     *string `json:"type"`
}

type mivekWeatherGolden struct {
	Intensity  string   `json:"intensity"`
	Descriptor string   `json:"descriptor"`
	Phenomena  []string `json:"phenomena"`
}

type mivekWindShearGolden struct {
	HeightFt *int   `json:"height_ft"`
	Degrees  *int   `json:"degrees"`
	Speed    *int   `json:"speed"`
	Unit     string `json:"unit"`
}

type mivekTafTempGolden struct {
	TempC *int `json:"temp_c"`
	Day   *int `json:"day"`
	Hour  *int `json:"hour"`
}

type mivekMetarTrendGolden struct {
	Kind                 string               `json:"kind"`
	Times                []string             `json:"times"`
	Wind                 *mivekWindGolden     `json:"wind"`
	Visibility           *mivekVisGolden      `json:"visibility"`
	CAVOK                bool                 `json:"cavok"`
	Clouds               []mivekCloudGolden   `json:"clouds"`
	VerticalVisibilityFt *int                 `json:"vertical_visibility_ft"`
	WeatherCount         int                  `json:"weather_count"`
	Weather              []mivekWeatherGolden `json:"weather"`
}

type mivekMetarGolden struct {
	ID                   string                  `json:"id"`
	Raw                  string                  `json:"raw"`
	Error                *string                 `json:"error"`
	Station              string                  `json:"station"`
	Day                  *int                    `json:"day"`
	Hour                 *int                    `json:"hour"`
	Minute               *int                    `json:"minute"`
	Auto                 bool                    `json:"auto"`
	Nil                  bool                    `json:"nil"`
	Corrected            bool                    `json:"corrected"`
	Nosig                bool                    `json:"nosig"`
	CAVOK                bool                    `json:"cavok"`
	Wind                 *mivekWindGolden        `json:"wind"`
	Visibility           *mivekVisGolden         `json:"visibility"`
	Clouds               []mivekCloudGolden      `json:"clouds"`
	VerticalVisibilityFt *int                    `json:"vertical_visibility_ft"`
	WeatherCount         int                     `json:"weather_count"`
	Weather              []mivekWeatherGolden    `json:"weather"`
	WindShear            *mivekWindShearGolden   `json:"wind_shear"`
	TempC                *int                    `json:"temp_c"`
	DewpointC            *int                    `json:"dewpoint_c"`
	AltimeterHPa         *int                    `json:"altimeter_hpa"`
	RVRCount             int                     `json:"rvr_count"`
	Trends               []mivekMetarTrendGolden `json:"trends"`
}

type mivekTafValidityGolden struct {
	StartDay    *int `json:"start_day"`
	StartHour   *int `json:"start_hour"`
	StartMinute *int `json:"start_minute"`
	EndDay      *int `json:"end_day"`
	EndHour     *int `json:"end_hour"`
}

type mivekTafTrendGolden struct {
	Kind                 string                  `json:"kind"`
	Probability          *int                    `json:"probability"`
	Validity             *mivekTafValidityGolden `json:"validity"`
	Wind                 *mivekWindGolden        `json:"wind"`
	Visibility           *mivekVisGolden         `json:"visibility"`
	CAVOK                bool                    `json:"cavok"`
	Clouds               []mivekCloudGolden      `json:"clouds"`
	VerticalVisibilityFt *int                    `json:"vertical_visibility_ft"`
	WeatherCount         int                     `json:"weather_count"`
	Weather              []mivekWeatherGolden    `json:"weather"`
	WindShear            *mivekWindShearGolden   `json:"wind_shear"`
}

type mivekTafGolden struct {
	ID                   string                  `json:"id"`
	Raw                  string                  `json:"raw"`
	Error                *string                 `json:"error"`
	Station              string                  `json:"station"`
	Day                  *int                    `json:"day"`
	Hour                 *int                    `json:"hour"`
	Minute               *int                    `json:"minute"`
	Amendment            bool                    `json:"amendment"`
	Corrected            bool                    `json:"corrected"`
	Canceled             bool                    `json:"canceled"`
	Validity             *mivekTafValidityGolden `json:"validity"`
	CAVOK                bool                    `json:"cavok"`
	Wind                 *mivekWindGolden        `json:"wind"`
	Visibility           *mivekVisGolden         `json:"visibility"`
	Clouds               []mivekCloudGolden      `json:"clouds"`
	VerticalVisibilityFt *int                    `json:"vertical_visibility_ft"`
	WeatherCount         int                     `json:"weather_count"`
	Weather              []mivekWeatherGolden    `json:"weather"`
	WindShear            *mivekWindShearGolden   `json:"wind_shear"`
	MaxTemperature       *mivekTafTempGolden     `json:"max_temperature"`
	MinTemperature       *mivekTafTempGolden     `json:"min_temperature"`
	Trends               []mivekTafTrendGolden   `json:"trends"`
}

type metarDiffSpec struct {
	// fieldExclusions maps field names to the explicit reason Go intentionally diverges from mivek.
	// Every field NOT listed here is still compared against mivek!
	fieldExclusions map[string]string
	// expectUnrecognized is true when Go intentionally records diagnostics in UnrecognizedTokens.
	expectUnrecognized bool
	verifyExtra        func(t *testing.T, g mivekMetarGolden, got *weather.Metar)
}

type tafDiffSpec struct {
	fieldExclusions    map[string]string
	expectUnrecognized bool
	verifyExtra        func(t *testing.T, g mivekTafGolden, got *weather.Taf)
}

func TestMivekGolden_MetarComparison(t *testing.T) {
	t.Parallel()

	golden, anchor := loadMivekGolden(t)
	assert.Equal(t, "1.13.1", golden.MivekVersion)
	diffTable := documentedMetarDifferences()

	for _, entry := range golden.Metars {
		t.Run(entry.ID, func(t *testing.T) {
			t.Parallel()

			got, err := weather.ParseMetar(entry.Raw, anchor)
			require.NoError(t, err)

			spec, hasDiff := diffTable[entry.ID]
			if entry.Error != nil {
				require.True(t, hasDiff, "unexpected mivek error %q for fixture %s", *entry.Error, entry.ID)
				require.NotNil(t, spec.verifyExtra)
				spec.verifyExtra(t, entry, got)
				return
			}

			usedExclusions := make(map[string]bool)
			assertMetarMatchesMivek(t, entry, got, spec.fieldExclusions, usedExclusions)
			assertAllExclusionsUsed(t, spec.fieldExclusions, usedExclusions)

			if hasDiff && spec.verifyExtra != nil {
				spec.verifyExtra(t, entry, got)
			}
			if !hasDiff || !spec.expectUnrecognized {
				assert.Empty(t, got.UnrecognizedTokens)
			}
		})
	}
}

func TestMivekGolden_TafComparison(t *testing.T) {
	t.Parallel()

	golden, anchor := loadMivekGolden(t)
	diffTable := documentedTafDifferences()

	for _, entry := range golden.Tafs {
		t.Run(entry.ID, func(t *testing.T) {
			t.Parallel()

			got, err := weather.ParseTaf(entry.Raw, anchor)
			require.NoError(t, err)

			spec, hasDiff := diffTable[entry.ID]
			if entry.Error != nil {
				require.True(t, hasDiff, "unexpected mivek error %q for fixture %s", *entry.Error, entry.ID)
				require.NotNil(t, spec.verifyExtra)
				spec.verifyExtra(t, entry, got)
				return
			}

			usedExclusions := make(map[string]bool)
			assertTafMatchesMivek(t, entry, got, anchor, spec.fieldExclusions, usedExclusions)
			assertAllExclusionsUsed(t, spec.fieldExclusions, usedExclusions)

			if hasDiff && spec.verifyExtra != nil {
				spec.verifyExtra(t, entry, got)
			}
			if !hasDiff || !spec.expectUnrecognized {
				assert.Empty(t, got.UnrecognizedTokens)
			}
		})
	}
}

func loadMivekGolden(t *testing.T) (mivekGoldenFile, time.Time) {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", "mivek_golden.json"))
	require.NoError(t, err)

	var golden mivekGoldenFile
	require.NoError(t, json.Unmarshal(data, &golden))

	anchor, err := time.Parse(time.RFC3339, golden.AnchorUTC)
	require.NoError(t, err)
	return golden, anchor
}

func isFieldExcluded(exclusions map[string]string, used map[string]bool, field string) bool {
	if reason, ok := exclusions[field]; ok {
		if reason != "" {
			used[field] = true
			return true
		}
	}
	return false
}

func assertAllExclusionsUsed(t *testing.T, exclusions map[string]string, used map[string]bool) {
	t.Helper()
	for field, reason := range exclusions {
		assert.NotEmpty(t, reason, "exclusion %q must carry a non-empty reason", field)
		assert.True(t, used[field], "exclusion %q was never consulted", field)
	}
}

// documentedMetarDifferences enumerates every intentional per-field divergence between our strict
// fail-closed Go METAR parser and metar-taf-parser-mivek 1.13.1.
func documentedMetarDifferences() map[string]metarDiffSpec {
	return map[string]metarDiffSpec{
		"metar_diff_cor_prefix": {
			verifyExtra: func(t *testing.T, g mivekMetarGolden, got *weather.Metar) {
				require.NotNil(t, g.Error)
				assert.Contains(t, *g.Error, "ValueError")
				assert.Equal(t, "ZZAK", got.StationICAO)
				assert.Equal(t, 26, got.IssuedAtUTC.Day())
				assert.Equal(t, 9, got.IssuedAtUTC.Hour())
				assert.Equal(t, 0, got.IssuedAtUTC.Minute())
				assert.Contains(t, got.Modifiers, "COR")
				require.NotNil(t, got.Elements.Wind)
				require.NotNil(t, got.Elements.Wind.DirectionDeg)
				assert.Equal(t, 270, *got.Elements.Wind.DirectionDeg)
				require.NotNil(t, got.Elements.Wind.SpeedKt)
				assert.InDelta(t, 10.0, *got.Elements.Wind.SpeedKt, 1e-9)
				require.NotNil(t, got.Elements.VisibilityM)
				assert.Equal(t, 10000, *got.Elements.VisibilityM)
				require.Len(t, got.Elements.Clouds, 1)
				assert.Equal(t, "FEW", got.Elements.Clouds[0].Cover)
				require.NotNil(t, got.Elements.Clouds[0].BaseFtAGL)
				assert.Equal(t, 4000, *got.Elements.Clouds[0].BaseFtAGL)
				require.NotNil(t, got.TempC)
				assert.InDelta(t, 10.0, *got.TempC, 1e-9)
				require.NotNil(t, got.DewpointC)
				assert.InDelta(t, 5.0, *got.DewpointC, 1e-9)
				require.NotNil(t, got.QNHHPa)
				assert.InDelta(t, 1015.0, *got.QNHHPa, 1e-9)
				assert.Empty(t, got.UnrecognizedTokens)
			},
		},
		"metar_diff_unknown_token": {
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekMetarGolden, got *weather.Metar) {
				assert.Nil(t, g.Error)
				assert.Contains(t, got.UnrecognizedTokens, "XYZZY")
				assert.Equal(t, "RMK AO2", got.RawRemarks)
			},
		},
		"metar_diff_partial_wind_mild": {
			fieldExclusions: map[string]string{
				"wind": "mivek drops ///04KT to wind=None; Go preserves DirectionUnknown+SpeedKt=4",
			},
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekMetarGolden, got *weather.Metar) {
				assert.Nil(t, g.Wind)
				assert.Contains(t, got.UnrecognizedTokens, "partial_unknown:///04KT")
				require.NotNil(t, got.Elements.Wind)
				assert.True(t, got.Elements.Wind.DirectionUnknown)
				require.NotNil(t, got.Elements.Wind.SpeedKt)
				assert.InDelta(t, 4.0, *got.Elements.Wind.SpeedKt, 1e-9)
			},
		},
		"metar_diff_partial_wind_gust": {
			fieldExclusions: map[string]string{
				"wind": "mivek drops ///35G48KT to wind=None; Go preserves 35G48 kt hazard",
			},
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekMetarGolden, got *weather.Metar) {
				assert.Nil(t, g.Wind)
				assert.Contains(t, got.UnrecognizedTokens, "partial_unknown:///35G48KT")
				require.NotNil(t, got.Elements.Wind)
				assert.True(t, got.Elements.Wind.DirectionUnknown)
				require.NotNil(t, got.Elements.Wind.SpeedKt)
				require.NotNil(t, got.Elements.Wind.GustKt)
				assert.InDelta(t, 35.0, *got.Elements.Wind.SpeedKt, 1e-9)
				assert.InDelta(t, 48.0, *got.Elements.Wind.GustKt, 1e-9)
			},
		},
		"metar_diff_partial_speed_gust": {
			fieldExclusions: map[string]string{
				"wind": "mivek drops 240//G48KT to wind=None; Go preserves 48 kt gust hazard",
			},
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekMetarGolden, got *weather.Metar) {
				assert.Nil(t, g.Wind)
				assert.Contains(t, got.UnrecognizedTokens, "partial_unknown:240//G48KT")
				require.NotNil(t, got.Elements.Wind)
				assert.True(t, got.Elements.Wind.SpeedUnknown)
				assert.Nil(t, got.Elements.Wind.SpeedKt)
				require.NotNil(t, got.Elements.Wind.GustKt)
				assert.InDelta(t, 48.0, *got.Elements.Wind.GustKt, 1e-9)
			},
		},
		"metar_diff_partial_cloud_cb": {
			fieldExclusions: map[string]string{
				"clouds": "mivek drops ///025CB completely; Go preserves HasCB + CeilingUnknown",
			},
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekMetarGolden, got *weather.Metar) {
				assert.Empty(t, g.Clouds)
				assert.Contains(t, got.UnrecognizedTokens, "partial_unknown:///025CB")
				assert.True(t, got.Elements.HasCB)
				assert.True(t, got.Elements.CeilingUnknown)
			},
		},
		"metar_diff_repeated_var_wind": {
			fieldExclusions: map[string]string{
				"wind": "mivek overwrites 040V220 with 290V320; Go retains both arcs and flags conflict",
			},
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekMetarGolden, got *weather.Metar) {
				require.NotNil(t, g.Wind)
				require.NotNil(t, g.Wind.MinVariation)
				assert.Equal(t, 290, *g.Wind.MinVariation)
				assert.Contains(t, got.UnrecognizedTokens, "conflict:290V320")
				require.NotNil(t, got.Elements.Wind)
				assert.Equal(t, [][2]int{{40, 220}, {290, 320}}, got.Elements.Wind.AllVarRanges())
			},
		},
		"metar_diff_conflicting_wind": {
			fieldExclusions: map[string]string{
				"wind": "mivek overwrites 31006G24KT with 31022KT losing gust; Go retains both readings",
			},
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekMetarGolden, got *weather.Metar) {
				require.NotNil(t, g.Wind)
				assert.Nil(t, g.Wind.Gust)
				assert.Contains(t, got.UnrecognizedTokens, "conflict:31022KT")
				readings := got.Elements.AllWinds()
				require.Len(t, readings, 2)
				require.NotNil(t, readings[0].GustKt)
				assert.InDelta(t, 24.0, *readings[0].GustKt, 1e-9)
				require.NotNil(t, readings[1].SpeedKt)
				assert.InDelta(t, 22.0, *readings[1].SpeedKt, 1e-9)
			},
		},
		"metar_diff_cavok_conflict": {
			fieldExclusions: map[string]string{
				"cavok":      "mivek lets trailing CAVOK set cavok=true; Go rejects contradictory CAVOK",
				"visibility": "mivek lets trailing CAVOK overwrite 0300 vis; Go preserves 300 m",
			},
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekMetarGolden, got *weather.Metar) {
				assert.True(t, g.CAVOK)
				assert.False(t, got.Elements.CAVOK)
				assert.Contains(t, got.UnrecognizedTokens, "conflict:CAVOK")
				require.NotNil(t, got.Elements.VisibilityM)
				assert.Equal(t, 300, *got.Elements.VisibilityM)
				assert.True(t, got.Elements.HasFG)
				require.NotNil(t, got.Elements.CeilingFtAGL)
				assert.Equal(t, 100, *got.Elements.CeilingFtAGL)
			},
		},
	}
}

// documentedTafDifferences enumerates every intentional per-field divergence between our strict
// fail-closed Go TAF parser and metar-taf-parser-mivek 1.13.1.
func documentedTafDifferences() map[string]tafDiffSpec {
	return map[string]tafDiffSpec{
		"taf_diff_nil": {
			fieldExclusions: map[string]string{
				"groups": "mivek treats NIL TAF as non-nil empty base group; Go sets IsNil=true with no groups",
			},
			verifyExtra: func(t *testing.T, g mivekTafGolden, got *weather.Taf) {
				assert.Nil(t, g.Error)
				assert.False(t, g.Canceled)
				assert.True(t, got.IsNil)
				assert.Empty(t, got.Groups)
				assert.Empty(t, got.UnrecognizedTokens)
			},
		},
		"taf_diff_nil_no_validity": {
			verifyExtra: func(t *testing.T, g mivekTafGolden, got *weather.Taf) {
				require.NotNil(t, g.Error)
				assert.Equal(t, "ZZAJ", got.StationICAO)
				assert.Equal(t, 26, got.IssuedAtUTC.Day())
				assert.Equal(t, 8, got.IssuedAtUTC.Hour())
				assert.Equal(t, 0, got.IssuedAtUTC.Minute())
				assert.True(t, got.IsNil)
				assert.Empty(t, got.Groups)
				assert.Empty(t, got.UnrecognizedTokens)
			},
		},
		"taf_diff_corrupt_temp0": {
			fieldExclusions: map[string]string{
				"visibility": "mivek merges mistyped TEMP0 3000 into base; Go quarantines corrupt group and keeps 9999",
				"weather":    "mivek merges mistyped TEMP0 BR into base; Go quarantines corrupt group tokens",
			},
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekTafGolden, got *weather.Taf) {
				assert.Empty(t, g.Trends)
				assert.True(t, got.HasCorruptGroup)
				assert.Contains(t, got.UnrecognizedTokens, "TEMP0")
				require.Len(t, got.Groups, 1)
				require.NotNil(t, got.Groups[0].Elements.VisibilityM)
				assert.Equal(t, 10000, *got.Groups[0].Elements.VisibilityM)
			},
		},
		"taf_diff_out_of_validity_fm": {
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekTafGolden, got *weather.Taf) {
				require.Len(t, g.Trends, 1)
				assert.True(t, got.HasOutOfValidityGroup)
				assert.Contains(t, got.UnrecognizedTokens, "out_of_validity:FM260830")
				require.Len(t, got.Groups, 2)
				assert.True(t, got.Groups[1].Elements.HasTS)
				assert.True(t, got.Groups[1].Elements.HasCB)
			},
		},
		"taf_diff_out_of_validity_becmg": {
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekTafGolden, got *weather.Taf) {
				require.Len(t, g.Trends, 1)
				assert.True(t, got.HasOutOfValidityGroup)
				assert.Contains(t, got.UnrecognizedTokens, "out_of_validity:BECMG 2616/2620")
				require.Len(t, got.Groups, 2)
				assert.True(t, got.Groups[1].Elements.HasTS)
				assert.True(t, got.Groups[1].Elements.HasCB)
			},
		},
		"taf_diff_tempo_partial_wind": {
			fieldExclusions: map[string]string{
				"trend[0].wind": "mivek drops ///04KT inside TEMPO to wind=None; Go preserves DirectionUnknown+SpeedKt=4",
			},
			expectUnrecognized: true,
			verifyExtra: func(t *testing.T, g mivekTafGolden, got *weather.Taf) {
				require.Len(t, g.Trends, 1)
				assert.Nil(t, g.Trends[0].Wind)
				assert.Contains(t, got.UnrecognizedTokens, "partial_unknown:///04KT")
				require.Len(t, got.Groups, 2)
				require.NotNil(t, got.Groups[1].Elements.Wind)
				assert.True(t, got.Groups[1].Elements.Wind.DirectionUnknown)
				require.NotNil(t, got.Groups[1].Elements.Wind.SpeedKt)
				assert.InDelta(t, 4.0, *got.Groups[1].Elements.Wind.SpeedKt, 1e-9)
			},
		},
	}
}

func assertMetarMatchesMivek(
	t *testing.T,
	g mivekMetarGolden,
	got *weather.Metar,
	exclusions map[string]string,
	used map[string]bool,
) {
	t.Helper()

	assert.Equal(t, g.Station, got.StationICAO)
	if g.Day != nil {
		assert.Equal(t, *g.Day, got.IssuedAtUTC.Day())
	}
	if g.Hour != nil {
		assert.Equal(t, *g.Hour, got.IssuedAtUTC.Hour())
	}
	if g.Minute != nil {
		assert.Equal(t, *g.Minute, got.IssuedAtUTC.Minute())
	}
	assert.Equal(t, g.Auto, slices.Contains(got.Modifiers, "AUTO"))
	assert.Equal(t, g.Nil, got.IsNil)
	assert.Equal(t, g.Corrected, slices.Contains(got.Modifiers, "COR"))
	if !isFieldExcluded(exclusions, used, "cavok") {
		assert.Equal(t, g.CAVOK, got.Elements.CAVOK)
	}
	if !isFieldExcluded(exclusions, used, "wind") {
		assertWindMatchesMivek(t, g.Wind, got.Elements.Wind)
	}
	if !isFieldExcluded(exclusions, used, "visibility") {
		assertVisibilityMatchesMivek(t, g.Visibility, got.Elements)
	}
	if !isFieldExcluded(exclusions, used, "clouds") {
		assertCloudsMatchMivek(t, g.Clouds, got.Elements.Clouds)
	}
	if !isFieldExcluded(exclusions, used, "vertical_visibility_ft") {
		assertIntPtrEqual(t, g.VerticalVisibilityFt, got.Elements.VerticalVisibilityFt)
	}
	if !isFieldExcluded(exclusions, used, "weather") {
		assertWeatherMatchesMivek(t, g.WeatherCount, g.Weather, got.Elements.Weather)
	}
	if !isFieldExcluded(exclusions, used, "wind_shear") {
		assertWindShearMatchesMivek(t, g.WindShear, got.Elements.WindShear)
	}
	if !isFieldExcluded(exclusions, used, "temp_c") {
		assertFloatPtrIntEqual(t, g.TempC, got.TempC, 1e-9)
	}
	if !isFieldExcluded(exclusions, used, "dewpoint_c") {
		assertFloatPtrIntEqual(t, g.DewpointC, got.DewpointC, 1e-9)
	}
	if !isFieldExcluded(exclusions, used, "altimeter_hpa") {
		// mivek truncates inHg->hPa conversion to integer (A3012 -> 1019 vs exact 1019.98); allow 1 hPa for inHg.
		qnhTol := 1e-9
		if got.RawAltimeterUnit == "inHg" {
			qnhTol = 1.0
		}
		assertFloatPtrIntEqual(t, g.AltimeterHPa, got.QNHHPa, qnhTol)
	}
	assert.Len(t, got.RVR, g.RVRCount)

	assertMetarTrendsMatchMivek(t, g, got)
}

func assertMetarTrendsMatchMivek(t *testing.T, g mivekMetarGolden, got *weather.Metar) {
	t.Helper()
	// mivek reports NOSIG as a boolean flag rather than a Trends entry; filter NOSIG when comparing change trends.
	var changeTrends []weather.MetarTrend
	hasNosig := false
	for _, tr := range got.Trends {
		if tr.Kind == "NOSIG" {
			hasNosig = true
			continue
		}
		changeTrends = append(changeTrends, tr)
	}
	assert.Equal(t, g.Nosig, hasNosig)
	require.Len(t, changeTrends, len(g.Trends))
	for i, gt := range g.Trends {
		gotTr := changeTrends[i]
		assert.Equal(t, gt.Kind, gotTr.Kind)
		assert.Equal(t, gt.Times, gotTr.TimeTokens)
		assert.Equal(t, gt.CAVOK, gotTr.Elements.CAVOK)
		assertWindMatchesMivek(t, gt.Wind, gotTr.Elements.Wind)
		assertVisibilityMatchesMivek(t, gt.Visibility, gotTr.Elements)
		assertCloudsMatchMivek(t, gt.Clouds, gotTr.Elements.Clouds)
		assertIntPtrEqual(t, gt.VerticalVisibilityFt, gotTr.Elements.VerticalVisibilityFt)
		assertWeatherMatchesMivek(t, gt.WeatherCount, gt.Weather, gotTr.Elements.Weather)
	}
}

func assertTafMatchesMivek(
	t *testing.T,
	g mivekTafGolden,
	got *weather.Taf,
	anchor time.Time,
	exclusions map[string]string,
	used map[string]bool,
) {
	t.Helper()

	assert.Equal(t, g.Station, got.StationICAO)
	if g.Day != nil {
		assert.Equal(t, *g.Day, got.IssuedAtUTC.Day())
	}
	if g.Hour != nil {
		assert.Equal(t, *g.Hour, got.IssuedAtUTC.Hour())
	}
	if g.Minute != nil {
		assert.Equal(t, *g.Minute, got.IssuedAtUTC.Minute())
	}
	assert.Equal(t, g.Amendment, slices.Contains(got.Modifiers, "AMD"))
	assert.Equal(t, g.Corrected, slices.Contains(got.Modifiers, "COR"))
	assert.Equal(t, g.Canceled, got.IsCanceled)

	if g.Validity != nil && g.Validity.StartDay != nil && g.Validity.EndDay != nil {
		wantFrom, wantTo, err := weather.ResolveValidityPeriod(
			*g.Validity.StartDay, *g.Validity.StartHour, *g.Validity.EndDay, *g.Validity.EndHour, anchor,
		)
		require.NoError(t, err)
		assert.Equal(t, wantFrom, got.ValidFromUTC)
		assert.Equal(t, wantTo, got.ValidToUTC)
	}

	if g.Canceled || isFieldExcluded(exclusions, used, "groups") {
		assert.Empty(t, got.Groups)
		return
	}

	require.Len(t, got.Groups, 1+len(g.Trends))
	base := got.Groups[0].Elements
	if !isFieldExcluded(exclusions, used, "cavok") {
		assert.Equal(t, g.CAVOK, base.CAVOK)
	}
	if !isFieldExcluded(exclusions, used, "wind") {
		assertWindMatchesMivek(t, g.Wind, base.Wind)
	}
	if !isFieldExcluded(exclusions, used, "visibility") {
		assertVisibilityMatchesMivek(t, g.Visibility, base)
	}
	if !isFieldExcluded(exclusions, used, "clouds") {
		assertCloudsMatchMivek(t, g.Clouds, base.Clouds)
	}
	if !isFieldExcluded(exclusions, used, "vertical_visibility_ft") {
		assertIntPtrEqual(t, g.VerticalVisibilityFt, base.VerticalVisibilityFt)
	}
	if !isFieldExcluded(exclusions, used, "weather") {
		assertWeatherMatchesMivek(t, g.WeatherCount, g.Weather, base.Weather)
	}
	if !isFieldExcluded(exclusions, used, "wind_shear") {
		assertWindShearMatchesMivek(t, g.WindShear, base.WindShear)
	}
	assertTafTemperaturesMatchMivek(t, g.MaxTemperature, g.MinTemperature, got.Temperatures, got.ValidFromUTC)
	assertTafTrendsMatchMivek(t, g.Trends, got.Groups[1:], got.ValidFromUTC, exclusions, used)
}

func assertTafTrendsMatchMivek(
	t *testing.T,
	goldenTrends []mivekTafTrendGolden,
	gotGroups []weather.TafGroup,
	tafValidFrom time.Time,
	exclusions map[string]string,
	used map[string]bool,
) {
	t.Helper()
	require.Len(t, gotGroups, len(goldenTrends))
	for i, gt := range goldenTrends {
		assertTafTrendMatchesMivek(t, i, gt, gotGroups[i], tafValidFrom, exclusions, used)
	}
}

func assertTafTrendMatchesMivek(
	t *testing.T,
	idx int,
	gt mivekTafTrendGolden,
	gotG weather.TafGroup,
	tafValidFrom time.Time,
	exclusions map[string]string,
	used map[string]bool,
) {
	t.Helper()
	prefix := fmt.Sprintf("trend[%d].", idx)
	assert.Equal(t, gt.Kind, gotG.Kind)
	if gt.Probability != nil {
		assert.Contains(t, gotG.Kind, fmt.Sprintf("PROB%d", *gt.Probability))
	}
	assertTafGroupValidityMatchesMivek(t, gt.Kind, gt.Validity, gotG, tafValidFrom)
	if !isFieldExcluded(exclusions, used, prefix+"cavok") {
		assert.Equal(t, gt.CAVOK, gotG.Elements.CAVOK)
	}
	if !isFieldExcluded(exclusions, used, prefix+"wind") {
		assertWindMatchesMivek(t, gt.Wind, gotG.Elements.Wind)
	}
	if !isFieldExcluded(exclusions, used, prefix+"visibility") {
		assertVisibilityMatchesMivek(t, gt.Visibility, gotG.Elements)
	}
	if !isFieldExcluded(exclusions, used, prefix+"clouds") {
		assertCloudsMatchMivek(t, gt.Clouds, gotG.Elements.Clouds)
	}
	if !isFieldExcluded(exclusions, used, prefix+"vertical_visibility_ft") {
		assertIntPtrEqual(t, gt.VerticalVisibilityFt, gotG.Elements.VerticalVisibilityFt)
	}
	if !isFieldExcluded(exclusions, used, prefix+"weather") {
		assertWeatherMatchesMivek(t, gt.WeatherCount, gt.Weather, gotG.Elements.Weather)
	}
	if !isFieldExcluded(exclusions, used, prefix+"wind_shear") {
		assertWindShearMatchesMivek(t, gt.WindShear, gotG.Elements.WindShear)
	}
}

func assertTafGroupValidityMatchesMivek(
	t *testing.T,
	kind string,
	val *mivekTafValidityGolden,
	got weather.TafGroup,
	tafValidFrom time.Time,
) {
	t.Helper()
	require.NotNil(t, val, "expected mivek validity for group %s", kind)
	require.NotNil(t, val.StartDay)
	require.NotNil(t, val.StartHour)

	if kind == weather.GroupKindFM {
		minVal := 0
		if val.StartMinute != nil {
			minVal = *val.StartMinute
		}
		wantFrom, err := weather.ResolveDayHour(*val.StartDay, *val.StartHour, minVal, tafValidFrom)
		require.NoError(t, err)
		assert.Equal(t, wantFrom, got.ValidFromUTC)
		assert.True(t, got.ValidToUTC.IsZero())
		return
	}

	require.NotNil(t, val.EndDay)
	require.NotNil(t, val.EndHour)
	wantFrom, wantTo, err := weather.ResolveValidityPeriod(
		*val.StartDay, *val.StartHour, *val.EndDay, *val.EndHour, tafValidFrom,
	)
	require.NoError(t, err)
	assert.Equal(t, wantFrom, got.ValidFromUTC)
	assert.Equal(t, wantTo, got.ValidToUTC)
}

func assertTafTemperaturesMatchMivek(
	t *testing.T,
	maxTemp *mivekTafTempGolden,
	minTemp *mivekTafTempGolden,
	got []weather.TemperatureExtreme,
	tafValidFrom time.Time,
) {
	t.Helper()
	wantCount := 0
	if maxTemp != nil {
		wantCount++
	}
	if minTemp != nil {
		wantCount++
	}
	require.Len(t, got, wantCount)

	findKind := func(kind string) *weather.TemperatureExtreme {
		for i := range got {
			if got[i].Kind == kind {
				return &got[i]
			}
		}
		return nil
	}

	if maxTemp != nil {
		tx := findKind("TX")
		require.NotNil(t, tx)
		require.NotNil(t, maxTemp.TempC)
		require.NotNil(t, maxTemp.Day)
		require.NotNil(t, maxTemp.Hour)
		assert.Equal(t, *maxTemp.TempC, tx.TempC)
		wantAt, err := weather.ResolveDayHour(*maxTemp.Day, *maxTemp.Hour, 0, tafValidFrom)
		require.NoError(t, err)
		assert.Equal(t, wantAt, tx.ValidAtUTC)
	}
	if minTemp != nil {
		tn := findKind("TN")
		require.NotNil(t, tn)
		require.NotNil(t, minTemp.TempC)
		require.NotNil(t, minTemp.Day)
		require.NotNil(t, minTemp.Hour)
		assert.Equal(t, *minTemp.TempC, tn.TempC)
		wantAt, err := weather.ResolveDayHour(*minTemp.Day, *minTemp.Hour, 0, tafValidFrom)
		require.NoError(t, err)
		assert.Equal(t, wantAt, tn.ValidAtUTC)
	}
}

func assertWindShearMatchesMivek(t *testing.T, g *mivekWindShearGolden, got []string) {
	t.Helper()
	if g == nil {
		assert.Empty(t, got)
		return
	}
	require.NotNil(t, g.HeightFt)
	require.NotNil(t, g.Degrees)
	require.NotNil(t, g.Speed)
	wantTok := fmt.Sprintf("WS%03d/%03d%02d%s", *g.HeightFt/100, *g.Degrees, *g.Speed, g.Unit)
	assert.Contains(t, got, wantTok)
}

func assertWeatherMatchesMivek(
	t *testing.T,
	wantCount int,
	golden []mivekWeatherGolden,
	got []weather.Phenomenon,
) {
	t.Helper()
	require.Len(t, got, wantCount)
	require.Len(t, got, len(golden))
	for i, gw := range golden {
		assert.Equal(t, gw.Intensity, got[i].Intensity)
		if gw.Descriptor == "" {
			assert.Empty(t, got[i].Descriptors)
		} else {
			assert.Contains(t, got[i].Descriptors, gw.Descriptor)
		}
		gotCodes := make([]string, 0, len(got[i].Precipitation)+len(got[i].Obscuration)+len(got[i].Other))
		gotCodes = append(gotCodes, got[i].Precipitation...)
		gotCodes = append(gotCodes, got[i].Obscuration...)
		gotCodes = append(gotCodes, got[i].Other...)
		assert.Equal(t, gw.Phenomena, gotCodes)
	}
}

func assertWindMatchesMivek(t *testing.T, g *mivekWindGolden, got *weather.Wind) {
	t.Helper()

	if g == nil {
		// mivek yields nil for ///// missing wind; Go parser records DirectionUnknown+SpeedUnknown with nil SpeedKt.
		if got != nil {
			assert.True(t, got.DirectionUnknown && got.SpeedUnknown)
			assert.Nil(t, got.SpeedKt)
		}
		return
	}
	require.NotNil(t, got)
	assert.Equal(t, g.IsVRB, got.IsVariable)
	if g.Degrees != nil && *g.Degrees == 0 && g.Speed != nil && *g.Speed == 0 && g.Gust == nil {
		assert.True(t, got.IsCalm)
	} else {
		assertIntPtrEqual(t, g.Degrees, got.DirectionDeg)
	}
	assertFloatPtrIntEqual(t, g.Speed, got.SpeedKt, 1e-9)
	assertFloatPtrIntEqual(t, g.Gust, got.GustKt, 1e-9)
	assertIntPtrEqual(t, g.MinVariation, got.VarFromDeg)
	assertIntPtrEqual(t, g.MaxVariation, got.VarToDeg)
}

func assertVisibilityMatchesMivek(t *testing.T, g *mivekVisGolden, got weather.Elements) {
	t.Helper()

	if g == nil || g.DistanceRaw == nil {
		assert.Nil(t, got.VisibilityM)
		return
	}
	require.NotNil(t, got.VisibilityM)

	// Intentional normalization: mivek uses ">10000" string for 9999/CAVOK; Go parser uses numeric 10000 + Is10KmPlus.
	if strings.HasPrefix(*g.DistanceRaw, ">") {
		assert.Equal(t, 10000, *got.VisibilityM)
		assert.True(t, got.Is10KmPlus)
		return
	}
	wantMeters, err := strconv.Atoi(*g.DistanceRaw)
	require.NoError(t, err)
	if g.MinDistance != nil && *g.MinDistance < wantMeters {
		wantMeters = *g.MinDistance
	}
	assert.Equal(t, wantMeters, *got.VisibilityM)
}

func assertCloudsMatchMivek(t *testing.T, g []mivekCloudGolden, got []weather.CloudLayer) {
	t.Helper()

	// Filter VV layers from Go clouds since mivek stores vertical visibility separately.
	var nonVV []weather.CloudLayer
	for _, c := range got {
		if c.Cover != "VV" {
			nonVV = append(nonVV, c)
		}
	}
	require.Len(t, nonVV, len(g))
	for i, gc := range g {
		if gc.Cover != nil {
			assert.Equal(t, *gc.Cover, nonVV[i].Cover)
		}
		assertIntPtrEqual(t, gc.HeightFt, nonVV[i].BaseFtAGL)
		wantType := ""
		if gc.Type != nil {
			wantType = *gc.Type
		}
		assert.Equal(t, wantType, nonVV[i].ConvectiveType)
	}
}

func assertIntPtrEqual(t *testing.T, want, got *int) {
	t.Helper()
	if want == nil {
		assert.Nil(t, got)
		return
	}
	require.NotNil(t, got)
	assert.Equal(t, *want, *got)
}

func assertFloatPtrIntEqual(t *testing.T, want *int, got *float64, tol float64) {
	t.Helper()
	if want == nil {
		assert.Nil(t, got)
		return
	}
	require.NotNil(t, got)
	assert.InDelta(t, float64(*want), *got, tol)
}
