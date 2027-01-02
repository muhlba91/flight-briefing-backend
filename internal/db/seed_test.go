package db_test

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

func TestCanonicalSeedHash_MatchesPinnedFixtureDigest(t *testing.T) {
	t.Parallel()

	// Pinned to the canonical SHA-256 digest of edition 261225-dev-r3 of deploy/dev/seed-fixture.yaml.
	const pinnedFixtureSHA256 = "e0e6b8be071ca62521b49c958122eb2c66f710280a28799521f135ae8c6bbab8"

	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)

	got, err := db.CanonicalSeedHash(fixtureBytes)
	require.NoError(t, err)
	assert.Equal(t, pinnedFixtureSHA256, got)
}

func TestCanonicalSeedHash_PreservesExplicitYAMLNullsInHours(t *testing.T) {
	t.Parallel()

	// Pinned to the canonical SHA-256 digest produced by commit 703f2ca for explicit YAML nulls inside hours.
	const pinnedNullHoursSHA256 = "f27fa9302fe27453c0e6725516af93b00622ad23cc4a4b44e8109d24e9e97add"

	withNulls := []byte(`source: seed
origin: seed
status: verified
airac_edition: "261225-null-hours"
edition_valid_from: "2026-12-25"
edition_valid_to: "2999-12-31"
aerodromes:
  - icao: LZZ1
    name: Alpha
    country: ZZ
    ad_category: SRY
    lat: 46.5
    lon: 10.5
    elevation_ft: 800
    mag_var_deg: 4.0
    own_metar: true
    own_taf: true
runways:
  - aerodrome_icao: LZZ1
    designator: "09"
    status: open
    usage: normal
    true_heading: 94.0
    heading_source: published
    length_m: 900
    width_m: 23
    surface: Asphalt
    has_declared_distances: false
stations:
  - icao: LZZ1
    name: Alpha
    country: ZZ
    lat: 46.5
    lon: 10.5
    elevation_ft: 800
    reports: [metar, taf]
    hours:
      metar:
        winter_utc: "07:00-17:00"
        summer_utc: null
        interval_min: null
      taf: null
  - icao: LZZ2
    name: Bravo
    country: ZZ
    lat: 46.8
    lon: 11.2
    elevation_ft: 640
    reports: [metar, taf]
    hours:
      metar: null
      taf:
        winter_utc: H24
        winter_periods_utc: null
station_pins:
  - aerodrome_icao: LZZ1
    station_icao: LZZ1
    role: own
`)

	got, err := db.CanonicalSeedHash(withNulls)
	require.NoError(t, err)
	assert.Equal(t, pinnedNullHoursSHA256, got)

	unknownNullKey := []byte(`source: seed
origin: seed
status: verified
airac_edition: "261225-null-hours"
edition_valid_from: "2026-12-25"
edition_valid_to: "2999-12-31"
aerodromes:
  - icao: LZZ1
    name: Alpha
    country: ZZ
    ad_category: SRY
    lat: 46.5
    lon: 10.5
    elevation_ft: 800
    mag_var_deg: 4.0
    own_metar: true
    own_taf: true
runways:
  - aerodrome_icao: LZZ1
    designator: "09"
    status: open
    usage: normal
    true_heading: 94.0
    heading_source: published
    length_m: 900
    width_m: 23
    surface: Asphalt
    has_declared_distances: false
stations:
  - icao: LZZ1
    name: Alpha
    country: ZZ
    lat: 46.5
    lon: 10.5
    elevation_ft: 800
    reports: [metar]
    hours:
      metar:
        winter_utc: "07:00-17:00"
        bogus_key: null
station_pins:
  - aerodrome_icao: LZZ1
    station_icao: LZZ1
    role: own
`)
	_, err = db.CanonicalSeedHash(unknownNullKey)
	require.ErrorIs(t, err, db.ErrInvalidSeedData)
}

func TestCanonicalSeedHash_AllowsEmptyHoursNote(t *testing.T) {
	t.Parallel()

	// Pinned to the canonical SHA-256 digest produced by commit 703f2ca for empty note strings in hours.
	const pinnedEmptyNoteSHA256 = "f6c5250cdea362043401fa4769a563c0a232c6e30cae208d128aa9760067c0b7"

	withEmptyNotes := []byte(`source: seed
origin: seed
status: verified
airac_edition: "261225-empty-note"
edition_valid_from: "2026-12-25"
edition_valid_to: "2999-12-31"
aerodromes:
  - icao: LZZ1
    name: Alpha
    country: ZZ
    ad_category: SRY
    lat: 46.5
    lon: 10.5
    elevation_ft: 800
    mag_var_deg: 4.0
    own_metar: true
    own_taf: true
runways:
  - aerodrome_icao: LZZ1
    designator: "09"
    status: open
    usage: normal
    true_heading: 94.0
    heading_source: published
    length_m: 900
    width_m: 23
    surface: Asphalt
    has_declared_distances: false
stations:
  - icao: LZZ1
    name: Alpha
    country: ZZ
    lat: 46.5
    lon: 10.5
    elevation_ft: 800
    reports: [metar, taf]
    hours:
      metar:
        winter_utc: "07:00-17:00"
        note: ""
      taf:
        winter_utc: H24
        note: ""
station_pins:
  - aerodrome_icao: LZZ1
    station_icao: LZZ1
    role: own
`)

	got, err := db.CanonicalSeedHash(withEmptyNotes)
	require.NoError(t, err)
	assert.Equal(t, pinnedEmptyNoteSHA256, got)
}

func TestLoadSeedBytes_HardenedValidation(t *testing.T) {
	t.Parallel()

	const (
		validHeader = "source: seed\norigin: seed\nstatus: verified\nairac_edition: \"261225-dev-r3\"\n" +
			"edition_valid_from: \"2026-12-25\"\nedition_valid_to: \"2999-12-31\"\n"
		validAD = "aerodromes:\n" +
			"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
			"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, own_metar: true, own_taf: true}\n"
		validADZeroVar = "aerodromes:\n" +
			"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
			"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 0.0, own_metar: false, own_taf: false}\n"
		validStation = "stations:\n" +
			"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, reports: [metar]}\n"
		validPin = "station_pins:\n" +
			"  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: own}\n"
	)

	validCases := []struct {
		name string
		doc  string
	}{
		{
			name: "opposite runways within 0.15 deg tolerance",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.00, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"27\", status: open, usage: normal, true_heading: 274.15, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "opposite runways wrap around 360 deg within tolerance",
			doc: validHeader + validADZeroVar + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"18\", status: open, usage: normal, true_heading: 180.05, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"36\", status: open, usage: normal, true_heading: 359.95, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "declared distances with positive tora and lda and null toda and asda",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true, declared_distances_m: {tora: 900, toda: null, asda: null, lda: 850}}\n" +
				validStation + validPin,
		},
		{
			name: "primary_ats_callsign with compound place name slash accepted",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: North/East Field, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, own_metar: true, own_taf: false, " +
				"primary_freq_mhz: \"122.105\", primary_ats_callsign: \"ALPHA/EAST RADIO\"}\n" +
				"runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "station hours with ECET, H24, and HH:MM-HH:MM schedules accepted",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"stations:\n" +
				"  - icao: LZZ1\n" +
				"    name: Alpha\n" +
				"    country: ZZ\n" +
				"    lat: 46.5\n" +
				"    lon: 10.5\n" +
				"    elevation_ft: 800\n" +
				"    reports: [metar, taf]\n" +
				"    hours:\n" +
				"      metar:\n" +
				"        winter_utc: \"08:00-ECET\"\n" +
				"        summer_utc: \"07:00-19:00\"\n" +
				"        interval_min: 60\n" +
				"      taf:\n" +
				"        winter_utc: \"H24\"\n" + validPin,
		},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := db.LoadSeedBytes(context.Background(), nil, []byte(tc.doc), db.SeedOptions{})
			require.ErrorIs(t, err, db.ErrNilPool)
		})
	}

	invalidCases := []struct {
		name string
		doc  string
	}{
		{
			name: "opposite runways bearing mismatch exceeds 0.15 deg",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.00, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"27\", status: open, usage: normal, true_heading: 274.20, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "opposite parallel L/R runways bearing mismatch exceeds 0.15 deg",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"13L\", status: open, usage: normal, true_heading: 134.00, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"31R\", status: open, usage: normal, true_heading: 313.80, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "declared distances zero tora rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true, declared_distances_m: {tora: 0, lda: 900}}\n" +
				validStation + validPin,
		},
		{
			name: "declared distances zero lda rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true, declared_distances_m: {tora: 900, lda: 0}}\n" +
				validStation + validPin,
		},
		{
			name: "declared distances missing tora rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true, declared_distances_m: {lda: 900}}\n" +
				validStation + validPin,
		},
		{
			name: "declared distances missing lda rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true, declared_distances_m: {tora: 900}}\n" +
				validStation + validPin,
		},
		{
			name: "declared distances zero toda rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true, declared_distances_m: {tora: 900, toda: 0, asda: 900, lda: 900}}\n" +
				validStation + validPin,
		},
		{
			name: "declared distances zero asda rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true, declared_distances_m: {tora: 900, toda: 900, asda: 0, lda: 900}}\n" +
				validStation + validPin,
		},
		{
			name: "primary_ats_callsign with frequency rejected",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, " +
				"primary_ats_callsign: \"ALPHA RADIO 122.700\"}\n" +
				"runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "primary_ats_callsign with spaced facility slash rejected",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, " +
				"primary_ats_callsign: \"ALPHA TOWER / GROUND\"}\n" +
				"runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "primary_ats_callsign with unspaced secondary facility slash rejected",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, own_metar: true, own_taf: false, " +
				"primary_ats_callsign: \"ALPHA TOWER/GROUND\"}\n" +
				"runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "aerodrome country zzz9 rejected",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: zzz9, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, own_metar: true, own_taf: false}\n" +
				"runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "station country lowercase rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: zz, lat: 46.5, lon: 10.5, elevation_ft: 800, reports: [metar]}\n" +
				validPin,
		},
		{
			name: "station reports bogus rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, reports: [bogus]}\n" +
				validPin,
		},
		{
			name: "station icao starting with a digit rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation +
				"  - {icao: 1ZZ1, name: Bravo, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, reports: [metar]}\n" +
				validPin,
		},
		{
			name: "station empty reports rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, reports: []}\n" +
				validPin,
		},
		{
			name: "aerodrome non-numeric primary_freq_mhz abc rejected",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, own_metar: true, own_taf: false, " +
				"primary_freq_mhz: \"abc\"}\n" +
				"runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "aerodrome out-of-band primary_freq_mhz rejected",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, own_metar: true, own_taf: false, " +
				"primary_freq_mhz: \"145.000\"}\n" +
				"runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "aerodrome omitted own_metar rejected",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, own_taf: false}\n" +
				"runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "aerodrome omitted own_taf rejected",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, own_metar: true}\n" +
				"runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "station hours winter_utc banana rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"stations:\n" +
				"  - icao: LZZ1\n" +
				"    name: Alpha\n" +
				"    country: ZZ\n" +
				"    lat: 46.5\n" +
				"    lon: 10.5\n" +
				"    elevation_ft: 800\n" +
				"    reports: [metar]\n" +
				"    hours:\n" +
				"      metar:\n" +
				"        winter_utc: banana\n" + validPin,
		},
		{
			name: "station hours unknown key rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"stations:\n" +
				"  - icao: LZZ1\n" +
				"    name: Alpha\n" +
				"    country: ZZ\n" +
				"    lat: 46.5\n" +
				"    lon: 10.5\n" +
				"    elevation_ft: 800\n" +
				"    reports: [metar]\n" +
				"    hours:\n" +
				"      bogus_section:\n" +
				"        winter_utc: H24\n" + validPin,
		},
		{
			name: "station hours metar unknown key rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"stations:\n" +
				"  - icao: LZZ1\n" +
				"    name: Alpha\n" +
				"    country: ZZ\n" +
				"    lat: 46.5\n" +
				"    lon: 10.5\n" +
				"    elevation_ft: 800\n" +
				"    reports: [metar]\n" +
				"    hours:\n" +
				"      metar:\n" +
				"        extra_unknown_key: 123\n" + validPin,
		},
		{
			name: "station hours metar non-positive interval_min rejected",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"stations:\n" +
				"  - icao: LZZ1\n" +
				"    name: Alpha\n" +
				"    country: ZZ\n" +
				"    lat: 46.5\n" +
				"    lon: 10.5\n" +
				"    elevation_ft: 800\n" +
				"    reports: [metar]\n" +
				"    hours:\n" +
				"      metar:\n" +
				"        winter_utc: H24\n" +
				"        interval_min: 0\n" + validPin,
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := db.LoadSeedBytes(context.Background(), nil, []byte(tc.doc), db.SeedOptions{})
			require.ErrorIs(t, err, db.ErrInvalidSeedData)
		})
	}
}

func TestCanonicalSeedHash_TafIssueTimes(t *testing.T) {
	t.Parallel()

	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)
	hash := func(taf string) string {
		got, hashErr := db.CanonicalSeedHash([]byte(tafHoursSeed(taf)))
		require.NoError(t, hashErr)
		return got
	}
	without := hash("{winter_utc: H24}")

	assert.Equal(t, without, hash("{winter_utc: H24, issue_utc: [], issue_summer_utc: []}"))
	assert.NotEqual(t, without, hash("{winter_utc: H24, issue_utc: [\"0815\"]}"))
	assert.NotEqual(t, without, hash("{winter_utc: H24, issue_summer_utc: [\"0715\"]}"))
	assert.Contains(t, string(fixtureBytes), "issue_utc")
}

func TestLoadSeedBytes_TafIssueTimes(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"issue_utc", "issue_summer_utc"} {
		for name, list := range map[string]string{
			"too short": `["815"]`, "with a colon": `["08:15"]`, "not a number": `["08x5"]`,
			"no such hour": `["2415"]`, "no such minute": `["0860"]`, "unsorted": `["1115", "0815"]`,
			"duplicate": `["0815", "0815"]`,
		} {
			t.Run(key+" "+name, func(t *testing.T) {
				t.Parallel()
				_, err := db.CanonicalSeedHash([]byte(tafHoursSeed("{" + key + ": " + list + "}")))
				require.ErrorIs(t, err, db.ErrInvalidSeedData)
			})
		}
	}
}

// tafHoursSeed is a small valid seed whose station has these TAF hours.
func tafHoursSeed(taf string) string {
	return `source: seed
origin: seed
status: verified
airac_edition: "261225-taf"
edition_valid_from: "2026-12-25"
edition_valid_to: "2999-12-31"
aerodromes:
  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, lat: 46.5, lon: 10.5, elevation_ft: 800,
     mag_var_deg: 4.0, own_metar: true, own_taf: true}
runways:
  - {aerodrome_icao: LZZ1, designator: "09", status: open, usage: normal, true_heading: 94.0,
     heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, has_declared_distances: false}
stations:
  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, reports: [metar, taf],
     taf_validity_h: 9, hours: {taf: ` + taf + `}}
station_pins:
  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: own}
`
}

func TestLoadSeed_EditionImmutability(t *testing.T) {
	ownerURL, appURL := requireTestDBURLs(t)
	ctx := context.Background()

	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))

	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)
	fixtureYAML := string(fixtureBytes)

	_, err = db.LoadSeedBytes(ctx, ownerPool, fixtureBytes, db.SeedOptions{})
	require.NoError(t, err)

	queries := sqlc.New(appPool)
	initialVersion, err := queries.GetCurrentSeedVersion(ctx)
	require.NoError(t, err)
	require.NotNil(t, initialVersion.CurrentVersionID)
	require.NotNil(t, initialVersion.Hash)
	initialVersionID := *initialVersion.CurrentVersionID
	initialHash := *initialVersion.Hash

	initialAerodromeIDs := querySeedAerodromeIDs(ctx, t, ownerPool, initialVersionID)
	initialRunwayIDs := querySeedRunwayIDs(ctx, t, ownerPool, initialVersionID)
	require.Len(t, initialAerodromeIDs, 3)
	require.Len(t, initialRunwayIDs, 8)

	citeCurrentSeed(ctx, t, appPool)

	// 1. re-running same edition with changed aeronautical data fails with ErrSeedEditionImmutable
	mutatedYAML := strings.Replace(fixtureYAML, "name: Alpha Airfield", "name: Alpha Modified", 1)
	_, err = db.LoadSeedBytes(ctx, ownerPool, []byte(mutatedYAML), db.SeedOptions{})
	require.ErrorIs(t, err, db.ErrSeedEditionImmutable)
	assert.Contains(t, err.Error(), "261225-dev-r3")
	assert.Contains(t, err.Error(), "261225-dev-r3-r2")

	// verify database was not mutated
	adAfterRefusal, err := queries.GetCurrentSeedAerodromeByICAO(ctx, "LZZ1")
	require.NoError(t, err)
	assert.Equal(t, "Alpha Airfield", adAfterRefusal.Name)

	// 1b. shifting edition_valid_from on a cited edition fails with ErrSeedEditionImmutable and leaves DB untouched
	shiftedFromYAML := strings.Replace(
		fixtureYAML,
		`edition_valid_from: "2026-12-25"`,
		`edition_valid_from: "2026-12-26"`,
		1,
	)
	_, err = db.LoadSeedBytes(ctx, ownerPool, []byte(shiftedFromYAML), db.SeedOptions{})
	require.ErrorIs(t, err, db.ErrSeedEditionImmutable)

	afterShiftedFrom, err := queries.GetSourceManifestWithVersion(ctx, "seed")
	require.NoError(t, err)
	require.NotNil(t, afterShiftedFrom.ValidFrom)
	assert.Equal(t, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC), afterShiftedFrom.ValidFrom.UTC())

	// 2. re-running same edition with reordered fuel_grades/reports and extended valid_to succeeds
	extendedYAML := strings.NewReplacer(
		`edition_valid_to: "2999-12-31"`,
		"edition_valid_to: \"3000-03-31\"\nedition_note: Extended validity window",
		"    fuel_grades:\n      - AVGAS 100LL\n      - JET A1",
		"    fuel_grades:\n      - JET A1\n      - AVGAS 100LL",
		"    reports:\n      - metar\n      - taf",
		"    reports:\n      - taf\n      - metar",
	).Replace(fixtureYAML)
	extSummary, err := db.LoadSeedBytes(ctx, ownerPool, []byte(extendedYAML), db.SeedOptions{})
	require.NoError(t, err)
	assert.Equal(t, "3000-03-31", extSummary.ValidTo)

	afterExtend, err := queries.GetSourceManifestWithVersion(ctx, "seed")
	require.NoError(t, err)
	require.NotNil(t, afterExtend.CurrentVersionID)
	require.NotNil(t, afterExtend.VersionHash)
	require.NotNil(t, afterExtend.Sha256)
	require.NotNil(t, afterExtend.ValidFrom)
	require.NotNil(t, afterExtend.ValidTo)
	assert.Equal(t, initialVersionID, *afterExtend.CurrentVersionID)
	assert.Equal(t, initialHash, *afterExtend.VersionHash)
	assert.Equal(t, initialHash, *afterExtend.Sha256)
	assert.Equal(t, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC), afterExtend.ValidFrom.UTC())
	assert.Equal(t, time.Date(3000, 3, 31, 0, 0, 0, 0, time.UTC), afterExtend.ValidTo.UTC())

	// aerodrome and runway UUIDs are preserved untouched
	assert.Equal(t, initialAerodromeIDs, querySeedAerodromeIDs(ctx, t, ownerPool, initialVersionID))
	assert.Equal(t, initialRunwayIDs, querySeedRunwayIDs(ctx, t, ownerPool, initialVersionID))

	// 3. loading a new edition (261225-dev-r4) with changed content succeeds while preserving old version
	newEditionYAML := strings.NewReplacer(
		`airac_edition: "261225-dev-r3"`, `airac_edition: "261225-dev-r4"`,
		"name: Alpha Airfield", "name: Alpha Revised",
	).Replace(fixtureYAML)
	newSummary, err := db.LoadSeedBytes(ctx, ownerPool, []byte(newEditionYAML), db.SeedOptions{})
	require.NoError(t, err)
	assert.Equal(t, "261225-dev-r4", newSummary.Edition)

	afterNewEdition, err := queries.GetCurrentSeedVersion(ctx)
	require.NoError(t, err)
	require.NotNil(t, afterNewEdition.CurrentVersionID)
	require.NotNil(t, afterNewEdition.Hash)
	assert.NotEqual(t, initialVersionID, *afterNewEdition.CurrentVersionID)
	assert.NotEqual(t, initialHash, *afterNewEdition.Hash)

	revisedAD, err := queries.GetCurrentSeedAerodromeByICAO(ctx, "LZZ1")
	require.NoError(t, err)
	assert.Equal(t, "Alpha Revised", revisedAD.Name)

	// old cited reference_version and its aerodrome/runway rows stay intact
	var oldHash string
	var oldADName string
	require.NoError(t, ownerPool.QueryRow(
		ctx,
		`SELECT rv.hash, a.name
		 FROM reference.reference_version rv
		 JOIN reference.aerodrome a ON a.version_id = rv.id
		 WHERE rv.id = $1 AND a.icao = 'LZZ1'`,
		initialVersionID,
	).Scan(&oldHash, &oldADName))
	assert.Equal(t, initialHash, oldHash)
	assert.Equal(t, "Alpha Airfield", oldADName)
}

// citeCurrentSeed adds a flight with a briefing snapshot which cites the seed in use.
func citeCurrentSeed(ctx context.Context, t *testing.T, appPool *pgxpool.Pool) {
	t.Helper()

	queries := sqlc.New(appPool)
	version, err := queries.GetCurrentSeedVersion(ctx)
	require.NoError(t, err)
	require.NotNil(t, version.Hash)

	userID := uuid.Must(uuid.NewV7())
	_, err = queries.UpsertUser(ctx, sqlc.UpsertUserParams{
		ID: userID, OidcSub: "sub-immutability-test", Email: "immutability@example.test",
	})
	require.NoError(t, err)

	target := "LZZ1"
	flightID := uuid.Must(uuid.NewV7())
	_, err = queries.CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID:              flightID,
		UserID:          userID,
		TargetAerodrome: &target,
		EtdUtc:          time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC),
	})
	require.NoError(t, err)

	snapID := uuid.Must(uuid.NewV7())
	_, err = queries.CreateBriefingSnapshot(ctx, sqlc.CreateBriefingSnapshotParams{
		ID:            snapID,
		FlightID:      flightID,
		VersionNo:     1,
		Trigger:       "create",
		Overall:       []byte(`{"rating":"green"}`),
		AutoDirection: []byte(`{"rating":"green"}`),
		InputsStatus:  []byte(`{}`),
		FlightParams:  []byte(`{}`),
		Computed:      []byte(`{}`),
		AppVersion:    "test",
	})
	require.NoError(t, err)

	_, err = queries.CreateSnapshotReference(ctx, sqlc.CreateSnapshotReferenceParams{
		ID:         uuid.Must(uuid.NewV7()),
		SnapshotID: snapID,
		Kind:       "reference",
		RefID:      version.CurrentVersionID,
		Label:      "seed 261225-dev-r3",
		Hash:       *version.Hash,
	})
	require.NoError(t, err)
}

func querySeedAerodromeIDs(ctx context.Context, t *testing.T, pool *pgxpool.Pool, versionID uuid.UUID) []uuid.UUID {
	t.Helper()

	rows, err := pool.Query(ctx, `SELECT id FROM reference.aerodrome WHERE version_id = $1 ORDER BY icao`, versionID)
	require.NoError(t, err)
	defer rows.Close()

	ids := []uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	return ids
}

func querySeedRunwayIDs(ctx context.Context, t *testing.T, pool *pgxpool.Pool, versionID uuid.UUID) []uuid.UUID {
	t.Helper()

	rows, err := pool.Query(
		ctx,
		`SELECT r.id
		 FROM reference.runway r
		 JOIN reference.aerodrome a ON a.id = r.aerodrome_id
		 WHERE a.version_id = $1
		 ORDER BY a.icao, r.designator, r.usage`,
		versionID,
	)
	require.NoError(t, err)
	defer rows.Close()

	ids := []uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	return ids
}

func TestLoadSeedBytes_OnlyVerifiedStatusLoads(t *testing.T) {
	t.Parallel()

	const body = `source: seed
airac_edition: "261225-status"
edition_valid_from: "2026-12-25"
edition_valid_to: "2999-12-31"
aerodromes:
  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, lat: 46.5, lon: 10.5, elevation_ft: 800,
     mag_var_deg: 4.0, own_metar: true, own_taf: false}
runways:
  - {aerodrome_icao: LZZ1, designator: "09", status: open, usage: normal, true_heading: 94.0,
     heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, has_declared_distances: false}
stations:
  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, reports: [metar]}
station_pins:
  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: own}
`

	for _, line := range []string{"status: verified\n", "status: \"verified\"\n"} {
		_, err := db.LoadSeedBytes(context.Background(), nil, []byte(line+body), db.SeedOptions{})
		require.ErrorIs(t, err, db.ErrNilPool, "%q must pass validation", line)
	}

	refused := map[string]string{
		"missing":       "",
		"empty":         "status:\n",
		"other text":    "status: draft\n",
		"other case":    "status: Verified\n",
		"padded":        "status: \"verified \"\n",
		"boolean true":  "status: true\n",
		"boolean false": "status: false\n",
		"number":        "status: 1\n",
		"sequence":      "status: [verified]\n",
		"mapping":       "status: {verified: true}\n",
	}
	for name, line := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := db.LoadSeedBytes(context.Background(), nil, []byte(line+body), db.SeedOptions{})
			require.ErrorIs(t, err, db.ErrInvalidSeedData)
		})
	}
}

func TestCanonicalSeedHash_TafIssueDays(t *testing.T) {
	t.Parallel()

	hash := func(entry string) string {
		got, err := db.CanonicalSeedHash([]byte(tafHoursSeed("{winter_utc: H24, issue_utc: [" + entry +
			"], issue_summer_utc: [\"0715\"]}")))
		require.NoError(t, err)
		return got
	}
	// the hash of this seed before an issue time could carry days
	const plain = "eed6236cb36cfb59f119896267e7b426be45ae7a5c7b11d7648a7ec099dbbf3a"

	assert.Equal(t, plain, hash(`"0815"`))
	assert.Equal(t, plain, hash(`{at: "0815"}`), "an object without further keys")
	assert.NotEqual(t, plain, hash(`{at: "0815", days: mon_fri}`))
}

func TestLoadSeedBytes_TafIssueDays(t *testing.T) {
	t.Parallel()

	for name, list := range map[string]string{
		"unknown days": `[{at: "0815", days: sat}]`, "unknown key": `[{at: "0815", day: mon_fri}]`,
		"no time":             `[{days: mon_fri}]`,
		"the same time twice": `["0815", {at: "0815", days: mon_fri}]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := db.CanonicalSeedHash([]byte(tafHoursSeed("{issue_utc: " + list + "}")))
			require.ErrorIs(t, err, db.ErrInvalidSeedData)
		})
	}
}

func TestCanonicalSeedHash_TafIssuePublicHolidays(t *testing.T) {
	t.Parallel()

	austrian := func(entry string) string {
		return strings.Replace(tafHoursSeed("{issue_utc: ["+entry+"]}"),
			"name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, reports",
			"name: Alpha, country: AT, lat: 46.5, lon: 10.5, elevation_ft: 800, reports", 1)
	}
	hash := func(seed string) string {
		got, err := db.CanonicalSeedHash([]byte(seed))
		require.NoError(t, err)
		return got
	}

	assert.Equal(t, hash(austrian(`"0815"`)), hash(austrian(`{at: "0815", public_holidays: true}`)))
	assert.NotEqual(t, hash(austrian(`"0815"`)), hash(austrian(`{at: "0815", public_holidays: false}`)))

	_, err := db.CanonicalSeedHash([]byte(tafHoursSeed(`{issue_utc: [{at: "0815", public_holidays: false}]}`)))
	require.ErrorIs(t, err, db.ErrInvalidSeedData)
	require.ErrorContains(t, err, `country "ZZ" has no holiday calendar`)
	_, err = db.CanonicalSeedHash([]byte(
		tafHoursSeed(`{issue_utc: ["0815"], issue_summer_utc: [{at: "0715", public_holidays: false}]}`)))
	require.ErrorIs(t, err, db.ErrInvalidSeedData, "in summer only")
	// a station of a country without a calendar may still name that it issues on holidays
	hash(tafHoursSeed(`{issue_utc: [{at: "0815", public_holidays: true}]}`))
}
