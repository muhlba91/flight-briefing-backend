package db_test

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/migrations"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

func assertPGCode(t *testing.T, err error, expectedCode string) {
	t.Helper()
	require.Error(t, err)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr, "expected PostgreSQL error, got %v", err)
	assert.Equal(t, expectedCode, pgErr.Code, "unexpected SQLSTATE: %s (%s)", pgErr.Code, pgErr.Message)
}

func TestValidateTestDatabaseURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		rawURL  string
		wantErr error
	}{
		{name: "empty", rawURL: "", wantErr: db.ErrEmptyDatabaseURL},
		{
			name:    "non-test database rejected",
			rawURL:  "postgres://flight_briefing_owner@127.0.0.1:5432/flight_briefing?sslmode=disable",
			wantErr: db.ErrUnsafeTestDatabase,
		},
		{
			name:   "test database accepted",
			rawURL: "postgres://flight_briefing_owner@127.0.0.1:5432/flight_briefing_test?sslmode=disable",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := db.ValidateTestDatabaseURL(tc.rawURL)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func seedFixturePath() string {
	return filepath.Join("..", "..", "deploy", "dev", "seed-fixture.yaml")
}

func TestRequiredSchemaVersion(t *testing.T) {
	t.Parallel()

	version, err := db.RequiredSchemaVersion()
	require.NoError(t, err)
	assert.Equal(t, int64(14), version)
}

func TestLoadSeedFile_Errors(t *testing.T) {
	t.Parallel()

	t.Run("empty file path", func(t *testing.T) {
		t.Parallel()

		_, err := db.LoadSeedFile(context.Background(), "postgres://unused", "   ", db.SeedOptions{})
		require.ErrorIs(t, err, db.ErrEmptySeedFile)
	})

	t.Run("missing file", func(t *testing.T) {
		t.Parallel()

		missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
		_, err := db.LoadSeedFile(context.Background(), "postgres://unused", missing, db.SeedOptions{})
		require.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("directory passed as file", func(t *testing.T) {
		t.Parallel()

		_, err := db.LoadSeedFile(context.Background(), "postgres://unused", t.TempDir(), db.SeedOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "directory")
	})

	t.Run("oversized file on disk", func(t *testing.T) {
		t.Parallel()

		oversizedPath := filepath.Join(t.TempDir(), "huge-seed.yaml")
		require.NoError(t, os.WriteFile(oversizedPath, make([]byte, db.MaxSeedBytes+1), 0o600))
		_, err := db.LoadSeedFile(context.Background(), "postgres://unused", oversizedPath, db.SeedOptions{})
		require.ErrorIs(t, err, db.ErrSeedTooLarge)
	})

	t.Run("empty database url with valid seed file", func(t *testing.T) {
		t.Parallel()

		_, err := db.LoadSeedFile(context.Background(), "", seedFixturePath(), db.SeedOptions{})
		require.ErrorIs(t, err, db.ErrEmptyDatabaseURL)
	})
}

func TestLoadSeedBytes_Validation(t *testing.T) {
	t.Parallel()

	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)

	t.Run("synthetic fixture passes validation and requires pool", func(t *testing.T) {
		t.Parallel()

		_, loadErr := db.LoadSeedBytes(context.Background(), nil, fixtureBytes, db.SeedOptions{})
		require.ErrorIs(t, loadErr, db.ErrNilPool)
	})

	t.Run("empty document rejected", func(t *testing.T) {
		t.Parallel()

		_, loadErr := db.LoadSeedBytes(context.Background(), nil, nil, db.SeedOptions{})
		require.ErrorIs(t, loadErr, db.ErrInvalidSeedData)
	})

	t.Run("oversized document rejected", func(t *testing.T) {
		t.Parallel()

		oversized := []byte(strings.Repeat("a", db.MaxSeedBytes+1))
		_, loadErr := db.LoadSeedBytes(context.Background(), nil, oversized, db.SeedOptions{})
		require.ErrorIs(t, loadErr, db.ErrSeedTooLarge)
	})

	t.Run("yaml aliases rejected", func(t *testing.T) {
		t.Parallel()

		withAlias := `
source: seed
origin: seed
status: verified
airac_edition: "261225-dev-r2"
edition_valid_from: "2026-12-25"
edition_valid_to: "2999-12-31"
aerodromes:
  - &ad
    icao: LZZ1
    name: Alpha
    country: ZZ
    ad_category: SRY
    lat: 46.5
    lon: 10.5
    elevation_ft: 800
  - *ad
`
		_, loadErr := db.LoadSeedBytes(context.Background(), nil, []byte(withAlias), db.SeedOptions{})
		require.ErrorIs(t, loadErr, db.ErrSeedYAMLAliasForbidden)
	})

	const (
		validHeader = "source: seed\norigin: seed\nstatus: verified\nairac_edition: \"261225-dev-r2\"\n" +
			"edition_valid_from: \"2026-12-25\"\nedition_valid_to: \"2999-12-31\"\n"
		validAD = "aerodromes:\n" +
			"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
			"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0, own_metar: true, own_taf: false}\n"
		validRunway = "runways:\n" +
			"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
			"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
			"has_declared_distances: false}\n"
		validStation = "stations:\n" +
			"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, reports: [metar]}\n"
		validPin = "station_pins:\n" +
			"  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: own}\n"
	)

	t.Run("zero coordinates and elevation are accepted", func(t *testing.T) {
		t.Parallel()

		zeroDoc := validHeader +
			"aerodromes:\n" +
			"  - {icao: LZZ1, name: Zero Field, country: ZZ, ad_category: SRY, " +
			"lat: 0, lon: 0, elevation_ft: 0, mag_var_deg: 4.0, own_metar: false, own_taf: false}\n" +
			validRunway +
			"stations:\n" +
			"  - {icao: LZZ1, name: Zero Station, country: ZZ, lat: 0, lon: 0, elevation_ft: 0, reports: [metar]}\n" +
			validPin
		_, loadErr := db.LoadSeedBytes(context.Background(), nil, []byte(zeroDoc), db.SeedOptions{})
		require.ErrorIs(t, loadErr, db.ErrNilPool)
	})

	t.Run("known provenance fields are accepted", func(t *testing.T) {
		t.Parallel()

		withProvenance := `
source: seed
origin: seed
status: verified
verified_by_owner: "2026-12-19"
airac_edition: "261225-dev-r2"
edition_valid_from: "2026-12-25"
edition_valid_to: "2999-12-31"
edition_note: Synthetic provenance note
generated_at: "2026-12-19"
sources:
  - synthetic-source
aerodromes:
  - icao: LZZ1
    name: Alpha
    country: ZZ
    ad_category: SRY
    arp_dms: "46 30 00N 010 30 00E"
    lat: 46.5
    lon: 10.5
    elevation_ft: 800
    elevation_m: 244
    mag_var_deg: 4.0
    mag_var_year: 2025
    mag_var_annual_change_deg: 0.1
    ad2_effective_date: "24 DEC 2026"
    ad2_amdt: "AMDT 1"
    airac_edition: "261225-dev-r2"
    ad2_pages: 2
    own_metar: true
    own_taf: false
runways:
  - aerodrome_icao: LZZ1
    designator: "09"
    status: open
    usage: normal
    true_heading: 94.0
    heading_source: chart
    heading_uncertainty_deg: 7
    chart_mag_brg_deg: 90.0
    true_brg_published: null
    length_m: 900
    width_m: 23
    surface: Asphalt
    has_declared_distances: false
    threshold_elevation_m: 240
    ad2_12_effective_date: "24 DEC 2026"
stations:
  - icao: LZZ1
    name: Alpha
    country: ZZ
    lat: 46.5
    lon: 10.5
    elevation_ft: 800
    reports: [metar]
    status_notes: Synthetic station note
station_pins:
  - aerodrome_icao: LZZ1
    station_icao: LZZ1
    role: own
    d024_category: own
    proposed: false
    distance_nm: 0.0
    bearing_deg: null
    elev_diff_ft: 0
`
		_, loadErr := db.LoadSeedBytes(context.Background(), nil, []byte(withProvenance), db.SeedOptions{})
		require.ErrorIs(t, loadErr, db.ErrNilPool)
	})

	tests := []struct {
		name string
		doc  string
	}{
		{
			name: "wrong source",
			doc: "source: ingest\norigin: seed\nstatus: verified\nairac_edition: \"261225-dev-r2\"\n" +
				"edition_valid_from: \"2026-12-25\"\nedition_valid_to: \"2999-12-31\"\n" +
				validAD + validRunway + validStation + validPin,
		},
		{
			name: "empty edition",
			doc: "source: seed\norigin: seed\nstatus: verified\nairac_edition: \"  \"\n" +
				"edition_valid_from: \"2026-12-25\"\nedition_valid_to: \"2999-12-31\"\n" +
				validAD + validRunway + validStation + validPin,
		},
		{
			name: "valid_from after valid_to",
			doc: "source: seed\norigin: seed\nstatus: verified\nairac_edition: \"261225-dev-r2\"\n" +
				"edition_valid_from: \"3000-02-01\"\nedition_valid_to: \"2999-12-31\"\n" +
				validAD + validRunway + validStation + validPin,
		},
		{
			name: "unknown top-level key",
			doc:  validHeader + "unexpected_top_key: true\n" + validAD + validRunway + validStation + validPin,
		},
		{
			name: "no aerodromes",
			doc:  validHeader + "aerodromes: []\n" + validRunway + validStation + validPin,
		},
		{
			name: "empty runways",
			doc:  validHeader + validAD + "runways: []\n" + validStation + validPin,
		},
		{
			name: "truncated before stations",
			doc:  validHeader + validAD + validRunway,
		},
		{
			name: "empty stations",
			doc:  validHeader + validAD + validRunway + "stations: []\n" + validPin,
		},
		{
			name: "empty station_pins",
			doc:  validHeader + validAD + validRunway + validStation + "station_pins: []\n",
		},
		{
			name: "aerodrome misspelled own_metar",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, own_metra: true}\n" +
				validRunway + validStation + validPin,
		},
		{
			name: "aerodrome missing lat",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, lon: 10.5, elevation_ft: 800}\n" +
				validRunway + validStation + validPin,
		},
		{
			name: "aerodrome missing lon",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, lat: 46.5, elevation_ft: 800}\n" +
				validRunway + validStation + validPin,
		},
		{
			name: "aerodrome missing elevation_ft",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, lat: 46.5, lon: 10.5}\n" +
				validRunway + validStation + validPin,
		},
		{
			name: "aerodrome invalid icao lowercase",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: lzz1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800}\n" +
				validRunway + validStation + validPin,
		},
		{
			name: "aerodrome invalid category",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: CIV, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800}\n" +
				validRunway + validStation + validPin,
		},
		{
			name: "aerodrome nan lat",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: .nan, lon: 10.5, elevation_ft: 800}\n" +
				validRunway + validStation + validPin,
		},
		{
			name: "aerodrome inf lon",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: .inf, elevation_ft: 800}\n" +
				validRunway + validStation + validPin,
		},
		{
			name: "aerodrome out of range lat",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 95.0, lon: 10.5, elevation_ft: 800}\n" +
				validRunway + validStation + validPin,
		},
		{
			name: "aerodrome negative inf mag_var_deg",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: -.inf}\n" +
				validRunway + validStation + validPin,
		},
		{
			name: "station unknown key",
			doc: validHeader + validAD + validRunway + "stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, bad_key: 1}\n" +
				validPin,
		},
		{
			name: "station missing lat",
			doc: validHeader + validAD + validRunway + "stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lon: 10.5, elevation_ft: 800}\n" + validPin,
		},
		{
			name: "station missing lon",
			doc: validHeader + validAD + validRunway + "stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, elevation_ft: 800}\n" + validPin,
		},
		{
			name: "station missing elevation_ft",
			doc: validHeader + validAD + validRunway + "stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5}\n" + validPin,
		},
		{
			name: "station nan in hours",
			doc: validHeader + validAD + validRunway + "stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, " +
				"elevation_ft: 800, hours: {offset: .nan}}\n" + validPin,
		},
		{
			name: "station invalid icao",
			doc: validHeader + validAD + validRunway + "stations:\n" +
				"  - {icao: LZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800}\n" + validPin,
		},
		{
			name: "station out of range lon",
			doc: validHeader + validAD + validRunway + "stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: -181.0, elevation_ft: 800}\n" + validPin,
		},
		{
			name: "station non-positive taf_validity_h",
			doc: validHeader + validAD + validRunway + "stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, " +
				"elevation_ft: 800, taf_validity_h: 0}\n" +
				validPin,
		},
		{
			name: "runway misspelled displaced_threshold_m",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"displaced_treshold_m: 50, has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "runway references unknown aerodrome",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ9, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "runway heading out of bounds",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 120.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "runway nan true_heading",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: .nan, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "glider_only runway inf true_heading",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: GLD, status: open, usage: glider_only, true_heading: .inf, " +
				"surface: Grass, has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "glider_only runway invalid heading_source",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: GLD, status: open, usage: glider_only, " +
				"heading_source: guessed, surface: Grass, has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "glider_only runway empty surface",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: GLD, status: open, usage: glider_only, " +
				"surface: \" \", has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "runway invalid status enum",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: closed, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "runway invalid usage enum",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: glider, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "normal runway invalid designator 00",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"00\", status: open, usage: normal, true_heading: 4.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "normal runway invalid designator 37",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"37\", status: open, usage: normal, true_heading: 14.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "normal runway invalid designator suffix",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: 09LL, status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "runway negative length_m",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: -100, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "runway negative displaced_threshold_m",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, displaced_threshold_m: -5, " +
				"surface: Asphalt, has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "runway negative declared distance",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true, declared_distances_m: {tora: 900, lda: -1}}\n" +
				validStation + validPin,
		},
		{
			name: "duplicate runway composite key",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 950, width_m: 25, surface: Asphalt, " +
				"has_declared_distances: false}\n" + validStation + validPin,
		},
		{
			name: "inconsistent declared distances",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true}\n" + validStation + validPin,
		},
		{
			name: "station pin unknown key",
			doc: validHeader + validAD + validRunway + validStation +
				"station_pins:\n  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: own, extra_key: true}\n",
		},
		{
			name: "station pin references unknown station",
			doc: validHeader + validAD + validRunway + validStation +
				"station_pins:\n  - {aerodrome_icao: LZZ1, station_icao: LZZ8, role: reference}\n",
		},
		{
			name: "station pin invalid role",
			doc: validHeader + validAD + validRunway + validStation +
				"station_pins:\n  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: distant_proxy}\n",
		},
		{
			name: "duplicate station pin composite key",
			doc: validHeader + validAD + validRunway + validStation +
				"station_pins:\n" +
				"  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: own}\n" +
				"  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: taf}\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, loadErr := db.LoadSeedBytes(context.Background(), nil, []byte(tc.doc), db.SeedOptions{})
			require.ErrorIs(t, loadErr, db.ErrInvalidSeedData)
		})
	}
}

func TestSchemaMigration_FailsLoudWhenAppRoleMissing(t *testing.T) {
	t.Parallel()

	raw, err := fs.ReadFile(migrations.SQLFiles(), "0001_initial_schema.sql")
	require.NoError(t, err)
	sqlText := string(raw)
	assert.Contains(t, sqlText, "RAISE EXCEPTION 'role flight_briefing_app does not exist'")
	assert.NotContains(t, sqlText, "IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'flight_briefing_app')")
	assert.Contains(t, sqlText, "GRANT USAGE ON SCHEMA public TO flight_briefing_app;")
	assert.Contains(t, sqlText, "GRANT SELECT ON public.goose_db_version TO flight_briefing_app;")
}

func requireTestDBURLs(t *testing.T) (string, string) {
	t.Helper()

	ownerURL := os.Getenv("DB_OWNER_URL")
	appURL := os.Getenv("DB_APP_URL")
	isCI := os.Getenv("CI") == "true"

	if ownerURL == "" || appURL == "" {
		if isCI {
			require.FailNow(t, "DB_OWNER_URL and DB_APP_URL must be set in CI")
		}
		t.Skip("DB_OWNER_URL and DB_APP_URL are not set; skipping PostgreSQL integration test")
	}

	require.NoError(t, db.ValidateTestDatabaseURL(ownerURL), "refusing to run tests against non-_test DB_OWNER_URL")
	require.NoError(t, db.ValidateTestDatabaseURL(appURL), "refusing to run tests against non-_test DB_APP_URL")
	return ownerURL, appURL
}

const deleteSnapshotByID = `DELETE FROM app.briefing_snapshot WHERE id = $1`

type seedRows struct {
	AerodromeCount, RunwayCount, StationCount, DefaultPinCount int64
}

func countCurrentSeedRows(ctx context.Context, pool *pgxpool.Pool) (seedRows, error) {
	var c seedRows
	err := pool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM reference.aerodrome a WHERE a.version_id = m.current_version_id),
			(SELECT count(*) FROM reference.runway r JOIN reference.aerodrome a ON a.id = r.aerodrome_id
				WHERE a.version_id = m.current_version_id),
			(SELECT count(*) FROM reference.station s WHERE s.version_id = m.current_version_id),
			(SELECT count(*) FROM reference.default_station_pin d WHERE d.version_id = m.current_version_id)
		FROM reference.source_manifest m
		WHERE m.source = 'seed'`,
	).Scan(&c.AerodromeCount, &c.RunwayCount, &c.StationCount, &c.DefaultPinCount)
	return c, err
}

func openReachablePool(ctx context.Context, t *testing.T, rawURL string) *pgxpool.Pool {
	t.Helper()

	pool, err := db.OpenPool(ctx, rawURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	if err = db.Ping(ctx, pool); err != nil {
		if os.Getenv("CI") == "true" {
			require.NoError(t, err, "PostgreSQL must be reachable in CI")
		}
		t.Skipf("PostgreSQL is not reachable locally (%v); skipping integration test", err)
	}
	return pool
}

func resetTestDatabase(ctx context.Context, t *testing.T, ownerPool *pgxpool.Pool) {
	t.Helper()

	_, err := ownerPool.Exec(ctx, `
		DROP SCHEMA IF EXISTS app CASCADE;
		DROP SCHEMA IF EXISTS reference CASCADE;
		DROP TABLE IF EXISTS public.goose_db_version;
	`)
	require.NoError(t, err)
}

func TestMigrationsAndSeed_Idempotent(t *testing.T) {
	ownerURL, appURL := requireTestDBURLs(t)
	ctx := context.Background()

	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)

	logger := logging.New(io.Discard)
	require.NoError(t, db.Migrate(ctx, ownerURL, logger))
	require.NoError(t, db.Migrate(ctx, ownerURL, logger), "second migrate run must be idempotent")

	// verify missing-role guard raises P0001 in PostgreSQL when checked for a nonexistent role
	_, missingRoleErr := ownerPool.Exec(ctx, `
		DO $$
		BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'flight_briefing_nonexistent_role') THEN
				RAISE EXCEPTION 'role flight_briefing_app does not exist';
			END IF;
		END;
		$$;
	`)
	assertPGCode(t, missingRoleErr, "P0001")

	// a user without a loaded seed has no pins
	queries := sqlc.New(appPool)
	preSeedUserID := uuid.Must(uuid.NewV7())
	_, err := queries.UpsertUser(ctx, sqlc.UpsertUserParams{
		ID:      preSeedUserID,
		OidcSub: "sub-pre-seed-user",
		Email:   "preseed@example.test",
	})
	require.NoError(t, err)
	preSeedPins, err := queries.ListStationPins(ctx, sqlc.ListStationPinsParams{UserID: preSeedUserID})
	require.NoError(t, err)
	assert.Empty(t, preSeedPins)

	// load synthetic seed fixture
	summary, err := db.LoadSeedFile(ctx, ownerURL, seedFixturePath(), db.SeedOptions{})
	require.NoError(t, err)
	assert.Equal(t, db.SeedSummary{
		Edition:     "261225-dev-r2",
		ValidFrom:   "2026-12-25",
		ValidTo:     "2999-12-31",
		Aerodromes:  3,
		Runways:     8,
		Stations:    4,
		DefaultPins: 6,
	}, summary)

	counts, err := countCurrentSeedRows(ctx, appPool)
	require.NoError(t, err)
	assert.Equal(t, int64(3), counts.AerodromeCount)
	assert.Equal(t, int64(8), counts.RunwayCount)
	assert.Equal(t, int64(4), counts.StationCount)
	assert.Equal(t, int64(6), counts.DefaultPinCount)

	// the defaults reach the user without a copy
	livePins, err := queries.ListStationPins(ctx, sqlc.ListStationPinsParams{UserID: preSeedUserID})
	require.NoError(t, err)
	require.Len(t, livePins, 6)
	assert.Equal(t, uuid.Version(7), livePins[0].ID.Version())

	var declaredTrueCount, declaredFalseCount int64
	require.NoError(t, appPool.QueryRow(
		ctx,
		`SELECT
			count(*) FILTER (WHERE has_declared_distances = true),
			count(*) FILTER (WHERE has_declared_distances = false)
		 FROM reference.runway`,
	).Scan(&declaredTrueCount, &declaredFalseCount))
	assert.Equal(t, int64(4), declaredTrueCount)
	assert.Equal(t, int64(4), declaredFalseCount)

	manifest, err := queries.GetSourceManifestWithVersion(ctx, "seed")
	require.NoError(t, err)
	assert.True(t, manifest.Enabled)
	assert.Equal(t, "ok", manifest.Status)
	require.NotNil(t, manifest.Edition)
	assert.Equal(t, "261225-dev-r2", *manifest.Edition)
	require.NotNil(t, manifest.ValidFrom)
	require.NotNil(t, manifest.ValidTo)
	assert.Equal(t, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC), manifest.ValidFrom.UTC())
	assert.Equal(t, time.Date(2999, 12, 31, 0, 0, 0, 0, time.UTC), manifest.ValidTo.UTC())

	// re-running same edition with extended valid_to updates valid_to idempotently without duplicating rows
	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)
	extendedYAML := strings.Replace(
		string(fixtureBytes),
		`edition_valid_to: "2999-12-31"`,
		`edition_valid_to: "3000-02-28"`,
		1,
	)
	extSummary, err := db.LoadSeedBytes(ctx, ownerPool, []byte(extendedYAML), db.SeedOptions{})
	require.NoError(t, err)
	assert.Equal(t, "3000-02-28", extSummary.ValidTo)

	manifestExt, err := queries.GetSourceManifestWithVersion(ctx, "seed")
	require.NoError(t, err)
	assert.Equal(t, manifest.CurrentVersionID, manifestExt.CurrentVersionID)
	require.NotNil(t, manifestExt.ValidTo)
	assert.Equal(t, time.Date(3000, 2, 28, 0, 0, 0, 0, time.UTC), manifestExt.ValidTo.UTC())

	countsExt, err := countCurrentSeedRows(ctx, appPool)
	require.NoError(t, err)
	assert.Equal(t, counts, countsExt)

	var versionCount int64
	require.NoError(t, ownerPool.QueryRow(ctx, `SELECT count(*) FROM reference.reference_version`).Scan(&versionCount))
	assert.Equal(t, int64(1), versionCount)

	// loading a newer edition switches source_manifest.current_version_id while preserving the previous version
	nextEditionYAML := strings.NewReplacer(
		`airac_edition: "261225-dev-r2"`, `airac_edition: "270121-dev"`,
		`edition_valid_from: "2026-12-25"`, `edition_valid_from: "2027-01-21"`,
		`edition_valid_to: "2999-12-31"`, `edition_valid_to: "2027-02-17"`,
	).Replace(string(fixtureBytes))
	nextSummary, err := db.LoadSeedBytes(ctx, ownerPool, []byte(nextEditionYAML), db.SeedOptions{})
	require.NoError(t, err)
	assert.Equal(t, "270121-dev", nextSummary.Edition)

	manifestNext, err := queries.GetSourceManifestWithVersion(ctx, "seed")
	require.NoError(t, err)
	require.NotNil(t, manifestNext.Edition)
	assert.Equal(t, "270121-dev", *manifestNext.Edition)
	assert.NotEqual(t, manifest.CurrentVersionID, manifestNext.CurrentVersionID)

	require.NoError(t, ownerPool.QueryRow(ctx, `SELECT count(*) FROM reference.reference_version`).Scan(&versionCount))
	assert.Equal(t, int64(2), versionCount)

	// verify previous edition child rows remain intact after loading a newer edition
	var prevAD, prevRWY, prevSt, prevPin int64
	require.NoError(t, ownerPool.QueryRow(
		ctx,
		`SELECT
			(SELECT count(*) FROM reference.aerodrome WHERE version_id = $1),
			(SELECT count(*) FROM reference.runway r
			 JOIN reference.aerodrome a ON a.id = r.aerodrome_id
			 WHERE a.version_id = $1),
			(SELECT count(*) FROM reference.station WHERE version_id = $1),
			(SELECT count(*) FROM reference.default_station_pin WHERE version_id = $1)`,
		manifest.CurrentVersionID,
	).Scan(&prevAD, &prevRWY, &prevSt, &prevPin))
	assert.Equal(t, int64(3), prevAD)
	assert.Equal(t, int64(8), prevRWY)
	assert.Equal(t, int64(4), prevSt)
	assert.Equal(t, int64(6), prevPin)

	// same-edition reload updates aerodrome, runway, station and pin attributes and prunes removed rows
	updatedYAML := `
source: seed
origin: seed
status: verified
airac_edition: "270121-dev"
edition_valid_from: "2027-01-21"
edition_valid_to: "2027-02-17"
aerodromes:
  - icao: LZZ1
    name: Alpha Updated
    country: ZZ
    ad_category: PRI
    lat: 46.500000
    lon: 10.500000
    elevation_ft: 830
    mag_var_deg: 4.0
    own_metar: true
    own_taf: true
runways:
  - aerodrome_icao: LZZ1
    designator: "09"
    status: closed_permanently
    usage: normal
    true_heading: 94.0
    heading_source: chart
    length_m: 920
    width_m: 25
    surface: Concrete
    has_declared_distances: false
stations:
  - icao: LZZ1
    name: Alpha Weather Updated
    country: ZZ
    lat: 46.500000
    lon: 10.500000
    elevation_ft: 830
    reports: [metar]
    taf_validity_h: 12
station_pins:
  - aerodrome_icao: LZZ1
    station_icao: LZZ1
    role: reference
    note: Updated pin note
`
	updatedSummary, err := db.LoadSeedBytes(ctx, ownerPool, []byte(updatedYAML), db.SeedOptions{})
	require.NoError(t, err)
	assert.Equal(t, db.SeedSummary{
		Edition:     "270121-dev",
		ValidFrom:   "2027-01-21",
		ValidTo:     "2027-02-17",
		Aerodromes:  1,
		Runways:     1,
		Stations:    1,
		DefaultPins: 1,
	}, updatedSummary)

	countsUpdated, err := countCurrentSeedRows(ctx, appPool)
	require.NoError(t, err)
	assert.Equal(t, int64(1), countsUpdated.AerodromeCount)
	assert.Equal(t, int64(1), countsUpdated.RunwayCount)
	assert.Equal(t, int64(1), countsUpdated.StationCount)
	assert.Equal(t, int64(1), countsUpdated.DefaultPinCount)

	updatedAD, err := queries.GetCurrentSeedAerodromeByICAO(ctx, "LZZ1")
	require.NoError(t, err)
	assert.Equal(t, "Alpha Updated", updatedAD.Name)
	assert.Equal(t, "PRI", updatedAD.AdCategory)
	assert.Equal(t, int32(830), updatedAD.ElevationFt)

	updatedRunways, err := queries.ListRunwaysByAerodromeID(ctx, updatedAD.ID)
	require.NoError(t, err)
	require.Len(t, updatedRunways, 1)
	assert.Equal(t, "closed_permanently", updatedRunways[0].Status)
	assert.Equal(t, "Concrete", updatedRunways[0].Surface)
	require.NotNil(t, updatedRunways[0].LengthM)
	assert.Equal(t, int32(920), *updatedRunways[0].LengthM)

	var stName string
	var stTAF int32
	require.NoError(t, ownerPool.QueryRow(
		ctx,
		`SELECT name, taf_validity_h FROM reference.station WHERE version_id = $1 AND icao = 'LZZ1'`,
		manifestNext.CurrentVersionID,
	).Scan(&stName, &stTAF))
	assert.Equal(t, "Alpha Weather Updated", stName)
	assert.Equal(t, int32(12), stTAF)

	var pinRole, pinNote string
	require.NoError(t, ownerPool.QueryRow(
		ctx,
		`SELECT role, note FROM reference.default_station_pin
		 WHERE version_id = $1 AND aerodrome_icao = 'LZZ1' AND station_icao = 'LZZ1'`,
		manifestNext.CurrentVersionID,
	).Scan(&pinRole, &pinNote))
	assert.Equal(t, "reference", pinRole)
	assert.Equal(t, "Updated pin note", pinNote)

	// previous edition child rows remain untouched even after pruning the newer edition
	require.NoError(t, ownerPool.QueryRow(
		ctx,
		`SELECT count(*) FROM reference.aerodrome WHERE version_id = $1`,
		manifest.CurrentVersionID,
	).Scan(&prevAD))
	assert.Equal(t, int64(3), prevAD)
}

func TestStationPins_DefaultsAreReadLive(t *testing.T) {
	ownerURL, appURL := requireTestDBURLs(t)
	ctx := context.Background()

	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
	queries := sqlc.New(appPool)

	// both users exist before a seed is loaded
	users := make([]uuid.UUID, 0, 2)
	for _, sub := range []string{"sub-defaults", "sub-own-pin"} {
		id := uuid.Must(uuid.NewV7())
		_, err := queries.UpsertUser(ctx, sqlc.UpsertUserParams{ID: id, OidcSub: sub, Email: sub + "@example.test"})
		require.NoError(t, err)
		users = append(users, id)
	}
	defaults, own := users[0], users[1]
	_, err := appPool.Exec(ctx,
		`INSERT INTO app.station_pin (id, user_id, aerodrome_icao, station_icao, role, note)
		 VALUES ($1, $2, 'LZZ1', 'LZZ9', 'reference', 'own pin')`,
		uuid.Must(uuid.NewV7()), own)
	require.NoError(t, err)

	// pins lists the pins of a user as "aerodrome station role"
	pins := func(userID uuid.UUID) []string {
		rows, listErr := queries.ListStationPins(ctx, sqlc.ListStationPinsParams{UserID: userID})
		require.NoError(t, listErr)
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, fmt.Sprintf("%s %s %s", r.AerodromeIcao, r.StationIcao, r.Role))
		}
		return out
	}
	// stations lists the pinned stations of an aerodrome answer
	stations := func(userID uuid.UUID, aerodrome string) []string {
		rows, listErr := queries.ListPinnedStationsForAerodrome(ctx, sqlc.ListPinnedStationsForAerodromeParams{
			UserID: userID, AerodromeIcao: aerodrome,
		})
		require.NoError(t, listErr)
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.StationIcao)
		}
		return out
	}
	assert.Empty(t, pins(defaults))

	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)
	_, err = db.LoadSeedBytes(ctx, ownerPool, fixtureBytes, db.SeedOptions{})
	require.NoError(t, err)

	fixturePins := []string{
		"LZZ1 LZZ1 own", "LZZ1 LZZ8 reference", "LZZ1 LZZ2 taf", "LZZ2 LZZ2 own", "LZZ3 LZZ9 reference",
		"LZZ3 LZZ2 taf",
	}
	assert.Equal(t, fixturePins, pins(defaults))
	// an own pin replaces the defaults of its aerodrome only
	assert.Equal(t, append([]string{"LZZ1 LZZ9 reference"}, fixturePins[3:]...), pins(own))
	assert.Equal(t, []string{"LZZ1", "LZZ8", "LZZ2"}, stations(defaults, "LZZ1"))
	assert.Equal(t, []string{"LZZ9"}, stations(own, "LZZ1"))
	assert.Equal(t, []string{"LZZ9", "LZZ2"}, stations(own, "LZZ3"))

	// a new edition with another default reaches both users
	changed := replaceSeed(t, string(fixtureBytes),
		`airac_edition: "261225-dev-r2"`, `airac_edition: "261225-dev-r3"`,
		"aerodrome_icao: LZZ3\n    station_icao: LZZ9", "aerodrome_icao: LZZ3\n    station_icao: LZZ8",
	)
	_, err = db.LoadSeedBytes(ctx, ownerPool, []byte(changed), db.SeedOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"LZZ8", "LZZ2"}, stations(defaults, "LZZ3"))
	assert.Contains(t, pins(own), "LZZ3 LZZ8 reference")
	assert.NotContains(t, pins(own), "LZZ3 LZZ9 reference")

	// a disabled seed gives no defaults, own pins stay
	_, err = ownerPool.Exec(ctx, `UPDATE reference.source_manifest SET enabled = false`)
	require.NoError(t, err)
	assert.Empty(t, pins(defaults))
	assert.Empty(t, stations(defaults, "LZZ1"))
	assert.Equal(t, []string{"LZZ1 LZZ9 reference"}, pins(own))

	var stored int
	require.NoError(t, ownerPool.QueryRow(ctx, `SELECT count(*) FROM app.station_pin`).Scan(&stored))
	assert.Equal(t, 1, stored, "a load stores no pins for users")
}

func TestMigrate_DeletesCopiedStationPins(t *testing.T) {
	const beforePinsMigration = 8

	ownerURL, _ := requireTestDBURLs(t)
	ctx := context.Background()
	ownerPool := openReachablePool(ctx, t, ownerURL)
	resetTestDatabase(ctx, t, ownerPool)

	sqlDB := stdlib.OpenDBFromPool(ownerPool)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.SQLFiles(),
		goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)
	_, err = provider.UpTo(ctx, beforePinsMigration)
	require.NoError(t, err)

	_, err = ownerPool.Exec(ctx, `
		WITH u AS (
			INSERT INTO app.app_user (id, oidc_sub, email) VALUES (uuidv7(), 'sub-copied', 'copied@example.test')
			RETURNING id
		)
		INSERT INTO app.station_pin (id, user_id, aerodrome_icao, station_icao, role)
		SELECT uuidv7(), u.id, 'LZZ1', 'LZZ1', 'own' FROM u`)
	require.NoError(t, err)

	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))

	var stored int
	require.NoError(t, ownerPool.QueryRow(ctx, `SELECT count(*) FROM app.station_pin`).Scan(&stored))
	assert.Zero(t, stored)
}

func TestLoadSeed_RefusesOlderEditionUnlessAllowed(t *testing.T) {
	ownerURL, appURL := requireTestDBURLs(t)
	ctx := context.Background()

	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))

	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)
	newerYAML := strings.NewReplacer(
		`airac_edition: "261225-dev-r2"`, `airac_edition: "270121-dev"`,
		`edition_valid_from: "2026-12-25"`, `edition_valid_from: "2027-01-21"`,
		`edition_valid_to: "2999-12-31"`, `edition_valid_to: "2027-02-17"`,
	).Replace(string(fixtureBytes))

	_, err = db.LoadSeedBytes(ctx, ownerPool, []byte(newerYAML), db.SeedOptions{})
	require.NoError(t, err)

	// loading older edition without AllowOlder fails and preserves the active edition
	_, err = db.LoadSeedBytes(ctx, ownerPool, fixtureBytes, db.SeedOptions{AllowOlder: false})
	require.ErrorIs(t, err, db.ErrOlderSeedEdition)
	assert.Contains(t, err.Error(), "261225-dev-r2")
	assert.Contains(t, err.Error(), "270121-dev")
	assert.Contains(t, err.Error(), "2026-12-25")
	assert.Contains(t, err.Error(), "2027-01-21")

	queries := sqlc.New(appPool)
	manifest, err := queries.GetSourceManifestWithVersion(ctx, "seed")
	require.NoError(t, err)
	require.NotNil(t, manifest.Edition)
	assert.Equal(t, "270121-dev", *manifest.Edition)

	// loading older edition with AllowOlder succeeds and switches the active edition
	rollbackSummary, err := db.LoadSeedBytes(ctx, ownerPool, fixtureBytes, db.SeedOptions{AllowOlder: true})
	require.NoError(t, err)
	assert.Equal(t, "261225-dev-r2", rollbackSummary.Edition)

	manifestAfter, err := queries.GetSourceManifestWithVersion(ctx, "seed")
	require.NoError(t, err)
	require.NotNil(t, manifestAfter.Edition)
	assert.Equal(t, "261225-dev-r2", *manifestAfter.Edition)
}

func TestLoadSeed_RefusesReplacedEditionUnlessAllowed(t *testing.T) {
	ctx := context.Background()
	ownerPool, _, fixture := setupSeedCheckTest(ctx, t)

	edition := func(name string) []byte {
		return []byte(replaceSeed(t, fixture, `airac_edition: "261225-dev-r2"`, `airac_edition: "`+name+`"`))
	}
	steps := []struct {
		edition string
		refused bool
	}{
		{edition: "261225"},
		{edition: "261225"},
		{edition: "261225-r2"},
		{edition: "261225", refused: true},
		{edition: "261225-r2"},
		// revisions are compared as numbers
		{edition: "261225-r10"},
		{edition: "261225-r9", refused: true},
		{edition: "261225-r2", refused: true},
		// another name with the same start date is a new edition
		{edition: "261225-fix"},
		// loaded before and not the current one, whatever its revision
		{edition: "261225-r10", refused: true},
	}
	for i, step := range steps {
		document := edition(step.edition)
		_, checkErr := db.CheckSeedBytes(ctx, ownerPool, document, db.SeedOptions{})
		_, loadErr := db.LoadSeedBytes(ctx, ownerPool, document, db.SeedOptions{})
		if !step.refused {
			require.NoError(t, checkErr, "check of step %d, %s", i, step.edition)
			require.NoError(t, loadErr, "load of step %d, %s", i, step.edition)
			continue
		}
		require.ErrorIs(t, checkErr, db.ErrOlderSeedEdition, "check of step %d, %s", i, step.edition)
		require.ErrorIs(t, loadErr, db.ErrOlderSeedEdition, "load of step %d, %s", i, step.edition)
		assert.Contains(t, loadErr.Error(), "--allow-older")
	}
	// after a rollback the way forward is refused as loaded before, which is no rollback
	_, rollbackErr := db.LoadSeedBytes(ctx, ownerPool, edition("261225"), db.SeedOptions{AllowOlder: true})
	require.NoError(t, rollbackErr)
	_, forwardErr := db.LoadSeedBytes(ctx, ownerPool, edition("261225-r10"), db.SeedOptions{})
	require.ErrorIs(t, forwardErr, db.ErrOlderSeedEdition)
	assert.Contains(t, forwardErr.Error(), "was loaded before")
	assert.NotContains(t, forwardErr.Error(), "roll back")
}

func TestAppRole_GrantsTriggersDeleteGuardAndSoftDelete(t *testing.T) {
	ownerURL, appURL := requireTestDBURLs(t)
	ctx := context.Background()

	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
	_, err := db.LoadSeedFile(ctx, ownerURL, seedFixturePath(), db.SeedOptions{})
	require.NoError(t, err)

	// 1. app role cannot execute DDL in app or public schemas, nor write to reference.*
	_, err = appPool.Exec(ctx, `CREATE TABLE app.evil (id int)`)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `CREATE TABLE public.evil (id int)`)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `UPDATE reference.aerodrome SET name = 'tampered' WHERE icao = 'LZZ1'`)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `DELETE FROM reference.aerodrome WHERE icao = 'LZZ1'`)
	assertPGCode(t, err, "42501")

	// 2. seed user, settings, pins (using uuidv7()), revisions, aircraft, flight and all 5 snapshot tables
	queries := sqlc.New(appPool)
	userID := uuid.Must(uuid.NewV7())
	_, err = queries.UpsertUser(ctx, sqlc.UpsertUserParams{
		ID:      userID,
		OidcSub: "sub-db-test-1",
		Email:   "pilot@example.test",
	})
	require.NoError(t, err)

	_, err = queries.EnsureSettings(ctx, userID)
	require.NoError(t, err)

	// app role cannot delete from app_user or settings (blocks FK-cascade wipe into append-only history)
	_, err = appPool.Exec(ctx, `DELETE FROM app.app_user WHERE id = $1`, userID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `DELETE FROM app.settings WHERE user_id = $1`, userID)
	assertPGCode(t, err, "42501")

	// settings CHECK constraints reject out-of-range ETD windows
	_, err = appPool.Exec(ctx, `UPDATE app.settings SET etd_before_min_default = 1441 WHERE user_id = $1`, userID)
	assertPGCode(t, err, "23514")
	_, err = appPool.Exec(ctx, `UPDATE app.settings SET etd_after_min_default = -1 WHERE user_id = $1`, userID)
	assertPGCode(t, err, "23514")

	pins, err := queries.ListStationPins(ctx, sqlc.ListStationPinsParams{UserID: userID})
	require.NoError(t, err)
	assert.Len(t, pins, 6)

	// 3. verify restricted grants on user/session identity columns, append-only tables and aircraft revision tables
	_, err = appPool.Exec(ctx, `UPDATE app.app_user SET oidc_sub = 'hijacked-sub' WHERE id = $1`, userID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `UPDATE app.app_user SET id = $1 WHERE id = $1`, userID)
	assertPGCode(t, err, "42501")

	sessID := uuid.Must(uuid.NewV7())
	_, err = queries.CreateSession(ctx, sqlc.CreateSessionParams{
		ID:            sessID,
		UserID:        userID,
		TokenHash:     "session-hash-grant-test",
		CsrfToken:     "csrf-grant-test",
		ExpiresAt:     time.Now().UTC().Add(time.Hour),
		HardExpiresAt: time.Now().UTC().Add(2 * time.Hour),
	})
	require.NoError(t, err)
	_, err = appPool.Exec(
		ctx,
		`UPDATE app.session SET hard_expires_at = now() + interval '10 years' WHERE id = $1`,
		sessID,
	)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `UPDATE app.session SET token_hash = 'tampered' WHERE id = $1`, sessID)
	assertPGCode(t, err, "42501")

	importID := uuid.Must(uuid.NewV7())
	_, err = queries.CreateImport(ctx, sqlc.CreateImportParams{
		ID: importID, UserID: userID, Kind: "pilot", FormatVersion: 1,
		FileSha256: "abc", Result: "ok", Messages: []byte(`[]`),
	})
	require.NoError(t, err)
	_, err = appPool.Exec(ctx, `UPDATE app.import SET result = 'rejected' WHERE id = $1`, importID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `DELETE FROM app.import WHERE id = $1`, importID)
	assertPGCode(t, err, "42501")

	pilotRevID := uuid.Must(uuid.NewV7())
	_, err = queries.CreatePilotProfileRevision(ctx, sqlc.CreatePilotProfileRevisionParams{
		ID: pilotRevID, UserID: userID, Data: []byte(`{"night_vfr_privilege":false}`), DataHash: "h1",
	})
	require.NoError(t, err)
	_, err = appPool.Exec(ctx, `UPDATE app.pilot_profile_revision SET data_hash = 'x' WHERE id = $1`, pilotRevID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `DELETE FROM app.pilot_profile_revision WHERE id = $1`, pilotRevID)
	assertPGCode(t, err, "42501")

	minimaRevID := uuid.Must(uuid.NewV7())
	_, err = queries.CreatePersonalMinimaRevision(ctx, sqlc.CreatePersonalMinimaRevisionParams{
		ID: minimaRevID, UserID: userID, Data: []byte(`{}`), DataHash: "h2",
	})
	require.NoError(t, err)
	_, err = appPool.Exec(ctx, `UPDATE app.personal_minima_revision SET data_hash = 'x' WHERE id = $1`, minimaRevID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `DELETE FROM app.personal_minima_revision WHERE id = $1`, minimaRevID)
	assertPGCode(t, err, "42501")

	typeID := uuid.Must(uuid.NewV7())
	_, err = queries.CreateAircraftType(ctx, sqlc.CreateAircraftTypeParams{
		ID: typeID, UserID: userID, Code: "TST-1", Name: "Test One",
	})
	require.NoError(t, err)
	typeRevID := uuid.Must(uuid.NewV7())
	_, err = queries.CreateAircraftTypeRevision(ctx, sqlc.CreateAircraftTypeRevisionParams{
		ID: typeRevID, TypeID: typeID, Code: "TST-1", Name: "Test One", Data: []byte(`{}`), DataHash: "ht1",
	})
	require.NoError(t, err)
	_, err = appPool.Exec(
		ctx,
		`UPDATE app.aircraft_type_revision SET data = '{"tampered":true}' WHERE id = $1`,
		typeRevID,
	)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `UPDATE app.aircraft_type_revision SET code = 'HACK' WHERE id = $1`, typeRevID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `UPDATE app.aircraft_type_revision SET name = 'Hacked' WHERE id = $1`, typeRevID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `DELETE FROM app.aircraft_type_revision WHERE id = $1`, typeRevID)
	assertPGCode(t, err, "42501")

	regID := uuid.Must(uuid.NewV7())
	_, err = queries.CreateRegistration(ctx, sqlc.CreateRegistrationParams{
		ID: regID, UserID: userID, Registration: "OE-DB1", TypeID: typeID, Active: true,
	})
	require.NoError(t, err)
	regRevID := uuid.Must(uuid.NewV7())
	_, err = queries.CreateRegistrationRevision(ctx, sqlc.CreateRegistrationRevisionParams{
		ID:             regRevID,
		RegistrationID: regID,
		Registration:   "OE-DB1",
		TypeID:         typeID,
		TypeCode:       "TST-1",
		Active:         true,
		Data:           []byte(`{}`),
		DataHash:       "hr1",
	})
	require.NoError(t, err)
	_, err = appPool.Exec(
		ctx,
		`UPDATE app.registration_revision SET data = '{"tampered":true}' WHERE id = $1`,
		regRevID,
	)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `UPDATE app.registration_revision SET registration = 'OE-HCK' WHERE id = $1`, regRevID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `UPDATE app.registration_revision SET type_code = 'HACK' WHERE id = $1`, regRevID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `UPDATE app.registration_revision SET active = false WHERE id = $1`, regRevID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `DELETE FROM app.registration_revision WHERE id = $1`, regRevID)
	assertPGCode(t, err, "42501")

	// 4. flight referencing registration + all 5 snapshot tables
	flightID := uuid.Must(uuid.NewV7())
	target := "LZZ1"
	_, err = queries.CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID:              flightID,
		UserID:          userID,
		TargetAerodrome: &target,
		EtdUtc:          time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC),
		RegistrationID:  &regID,
	})
	require.NoError(t, err)

	snapshot1 := seedFullSnapshot(ctx, t, appPool, queries, flightID, 1)
	snapshot2 := seedFullSnapshot(ctx, t, appPool, queries, flightID, 2)

	// app role UPDATE on all 5 snapshot tables must fail with 42501 (insufficient_privilege)
	for name, stmt := range map[string]struct {
		query string
		id    uuid.UUID
	}{
		"briefing_snapshot":  {`UPDATE app.briefing_snapshot SET app_version = 'x' WHERE id = $1`, snapshot1.snapshotID},
		"snapshot_input":     {`UPDATE app.snapshot_input SET status = 'stale' WHERE id = $1`, snapshot1.inputID},
		"snapshot_reference": {`UPDATE app.snapshot_reference SET label = 'x' WHERE id = $1`, snapshot1.refID},
		"finding":            {`UPDATE app.finding SET rating = 'red' WHERE id = $1`, snapshot1.findingID},
		"not_checked_item":   {`UPDATE app.not_checked_item SET item = 'x' WHERE id = $1`, snapshot1.notCheckedID},
	} {
		_, appUpdErr := appPool.Exec(ctx, stmt.query, stmt.id)
		assertPGCode(t, appUpdErr, "42501")

		// owner role UPDATE must hit BEFORE UPDATE trigger and fail with P0001
		_, ownerUpdErr := ownerPool.Exec(ctx, stmt.query, stmt.id)
		assertPGCode(t, ownerUpdErr, "P0001")
		_ = name
	}

	// only the delete of a flight or route removes these rows, by cascade
	for _, stmt := range []string{
		`DELETE FROM app.snapshot_input`,
		`DELETE FROM app.snapshot_reference`,
		`DELETE FROM app.finding`,
		`DELETE FROM app.not_checked_item`,
		`UPDATE app.route_waypoint SET seq = 1`,
		`DELETE FROM app.route_waypoint`,
	} {
		_, appErr := appPool.Exec(ctx, stmt)
		assertPGCode(t, appErr, "42501")
	}

	// DELETE without app.delete_reason must fail with P0001
	_, err = appPool.Exec(ctx, `DELETE FROM app.briefing_snapshot WHERE id = $1`, snapshot1.snapshotID)
	assertPGCode(t, err, "P0001")

	// DELETE with SetDeleteReason("flight_delete") succeeds
	err = db.WithTx(ctx, appPool, func(txCtx context.Context, tx pgx.Tx) error {
		tq := sqlc.New(tx)
		if setErr := tq.SetDeleteReason(txCtx, "flight_delete"); setErr != nil {
			return setErr
		}
		tag, delErr := tx.Exec(txCtx, deleteSnapshotByID, snapshot1.snapshotID)
		if delErr != nil {
			return delErr
		}
		assert.Equal(t, int64(1), tag.RowsAffected())
		return nil
	})
	require.NoError(t, err)

	// DELETE with SetDeleteReason("retention") succeeds
	err = db.WithTx(ctx, appPool, func(txCtx context.Context, tx pgx.Tx) error {
		tq := sqlc.New(tx)
		if setErr := tq.SetDeleteReason(txCtx, "retention"); setErr != nil {
			return setErr
		}
		tag, delErr := tx.Exec(txCtx, deleteSnapshotByID, snapshot2.snapshotID)
		if delErr != nil {
			return delErr
		}
		assert.Equal(t, int64(1), tag.RowsAffected())
		return nil
	})
	require.NoError(t, err)

	// 5. soft-delete used registration & type; flight still reads it via GetRegistrationByIDIncludingDeleted;
	// partial unique index allows creating brand-new rows with the same code and registration
	affected, err := queries.SoftDeleteRegistration(ctx, sqlc.SoftDeleteRegistrationParams{ID: regID, UserID: userID})
	require.NoError(t, err)
	assert.Equal(t, int64(1), affected)

	affected, err = queries.SoftDeleteAircraftType(ctx, sqlc.SoftDeleteAircraftTypeParams{ID: typeID, UserID: userID})
	require.NoError(t, err)
	assert.Equal(t, int64(1), affected)

	_, err = queries.GetRegistrationByID(ctx, sqlc.GetRegistrationByIDParams{ID: regID, UserID: userID})
	require.ErrorIs(t, err, pgx.ErrNoRows)

	// soft-deleted registration must fail GetRegistrationByIDForKeyShare with pgx.ErrNoRows
	_, err = queries.GetRegistrationByIDForKeyShare(ctx, sqlc.GetRegistrationByIDForKeyShareParams{
		ID: regID, UserID: userID,
	})
	require.ErrorIs(t, err, pgx.ErrNoRows)

	incDeleted, err := queries.GetRegistrationByIDIncludingDeleted(ctx, sqlc.GetRegistrationByIDIncludingDeletedParams{
		ID: regID, UserID: userID,
	})
	require.NoError(t, err)
	assert.Equal(t, "OE-DB1", incDeleted.Registration)
	assert.NotNil(t, incDeleted.DeletedAt)
	assert.NotNil(t, incDeleted.TypeDeletedAt)

	// revisions of soft-deleted aircraft remain readable via IncludingDeleted queries
	delTypeRev, err := queries.GetLatestAircraftTypeRevisionIncludingDeleted(
		ctx,
		sqlc.GetLatestAircraftTypeRevisionIncludingDeletedParams{TypeID: typeID, UserID: userID},
	)
	require.NoError(t, err)
	assert.Equal(t, typeRevID, delTypeRev.ID)

	delRegRev, err := queries.GetLatestRegistrationRevisionIncludingDeleted(
		ctx,
		sqlc.GetLatestRegistrationRevisionIncludingDeletedParams{RegistrationID: regID, UserID: userID},
	)
	require.NoError(t, err)
	assert.Equal(t, regRevID, delRegRev.ID)

	newTypeID := uuid.Must(uuid.NewV7())
	_, err = queries.CreateAircraftType(ctx, sqlc.CreateAircraftTypeParams{
		ID: newTypeID, UserID: userID, Code: "TST-1", Name: "Test One Reborn",
	})
	require.NoError(t, err)
	newRegID := uuid.Must(uuid.NewV7())
	_, err = queries.CreateRegistration(ctx, sqlc.CreateRegistrationParams{
		ID: newRegID, UserID: userID, Registration: "OE-DB1", TypeID: newTypeID, Active: true,
	})
	require.NoError(t, err)
}

type seededSnapshotIDs struct {
	snapshotID   uuid.UUID
	inputID      uuid.UUID
	refID        uuid.UUID
	findingID    uuid.UUID
	notCheckedID uuid.UUID
}

func seedFullSnapshot(
	ctx context.Context,
	t *testing.T,
	appPool *pgxpool.Pool,
	queries *sqlc.Queries,
	flightID uuid.UUID,
	versionNo int32,
) seededSnapshotIDs {
	t.Helper()

	ids := seededSnapshotIDs{
		snapshotID:   uuid.Must(uuid.NewV7()),
		inputID:      uuid.Must(uuid.NewV7()),
		refID:        uuid.Must(uuid.NewV7()),
		findingID:    uuid.Must(uuid.NewV7()),
		notCheckedID: uuid.Must(uuid.NewV7()),
	}
	_, err := queries.CreateBriefingSnapshot(ctx, sqlc.CreateBriefingSnapshotParams{
		ID:            ids.snapshotID,
		FlightID:      flightID,
		VersionNo:     versionNo,
		Trigger:       "create",
		Overall:       []byte(`{"rating":"green"}`),
		AutoDirection: []byte(`{"rating":"green"}`),
		InputsStatus:  []byte(`{}`),
		FlightParams:  []byte(`{}`),
		Computed:      []byte(`{}`),
		AppVersion:    "test",
	})
	require.NoError(t, err)

	_, err = appPool.Exec(ctx, `
		INSERT INTO app.snapshot_input (id, snapshot_id, source, subject, fetched_at, status)
		VALUES ($1, $2, 'metar', 'LZZ1', now(), 'ok')`, ids.inputID, ids.snapshotID)
	require.NoError(t, err)

	_, err = appPool.Exec(ctx, `
		INSERT INTO app.snapshot_reference (id, snapshot_id, kind, label, hash)
		VALUES ($1, $2, 'reference', 'seed-261225-dev', 'abc')`, ids.refID, ids.snapshotID)
	require.NoError(t, err)

	checkCode := "ceiling"
	rating := "green"
	_, err = queries.CreateFinding(ctx, sqlc.CreateFindingParams{
		ID: ids.findingID, SnapshotID: ids.snapshotID, Kind: "check",
		CheckCode: &checkCode, Subject: "LZZ1", Rating: &rating,
		Reason: "ceiling above personal minima", Values: []byte(`{}`), InputIds: []uuid.UUID{},
	})
	require.NoError(t, err)

	_, err = appPool.Exec(ctx, `
		INSERT INTO app.not_checked_item (id, snapshot_id, item, reason)
		VALUES ($1, $2, 'notam', 'later_phase')`, ids.notCheckedID, ids.snapshotID)
	require.NoError(t, err)

	return ids
}

func TestCheckSchemaReady(t *testing.T) {
	ownerURL, appURL := requireTestDBURLs(t)
	ctx := context.Background()

	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)

	// before migrations run, goose_db_version does not exist so readiness fails
	require.Error(t, db.CheckSchemaReady(ctx, appPool))

	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))

	required, err := db.RequiredSchemaVersion()
	require.NoError(t, err)
	require.Positive(t, required)

	// equal schema version succeeds as flight_briefing_app
	require.NoError(t, db.CheckSchemaReady(ctx, appPool))

	// newer schema version is accepted (rolling upgrades)
	const futureVersion int64 = 9999
	_, err = ownerPool.Exec(
		ctx,
		`INSERT INTO public.goose_db_version (version_id, is_applied) VALUES ($1, true)`,
		futureVersion,
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = ownerPool.Exec(
			context.Background(),
			`DELETE FROM public.goose_db_version WHERE version_id = $1`,
			futureVersion,
		)
	})
	require.NoError(t, db.CheckSchemaReady(ctx, appPool))

	// removing future version and marking the latest required migration unapplied returns ErrSchemaNotReady
	_, err = ownerPool.Exec(
		ctx,
		`DELETE FROM public.goose_db_version WHERE version_id = $1`,
		futureVersion,
	)
	require.NoError(t, err)
	_, err = ownerPool.Exec(
		ctx,
		`UPDATE public.goose_db_version SET is_applied = false WHERE version_id = $1`,
		required,
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = ownerPool.Exec(
			context.Background(),
			`UPDATE public.goose_db_version SET is_applied = true WHERE version_id = $1`,
			required,
		)
	})
	require.ErrorIs(t, db.CheckSchemaReady(ctx, appPool), db.ErrSchemaNotReady)
}

func TestFindingNoteRatingAndFlightQueries(t *testing.T) {
	ownerURL, appURL := requireTestDBURLs(t)
	ctx := context.Background()

	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
	_, err := db.LoadSeedFile(ctx, ownerURL, seedFixturePath(), db.SeedOptions{})
	require.NoError(t, err)

	queries := sqlc.New(appPool)
	userID := uuid.Must(uuid.NewV7())
	otherUserID := uuid.Must(uuid.NewV7())
	_, err = queries.UpsertUser(ctx, sqlc.UpsertUserParams{
		ID: userID, OidcSub: "sub-flight-queries-1", Email: "pilot1@example.test",
	})
	require.NoError(t, err)
	_, err = queries.UpsertUser(ctx, sqlc.UpsertUserParams{
		ID: otherUserID, OidcSub: "sub-flight-queries-2", Email: "pilot2@example.test",
	})
	require.NoError(t, err)

	seedVersion, err := queries.GetCurrentSeedVersion(ctx)
	require.NoError(t, err)
	require.NotNil(t, seedVersion.CurrentVersionID)
	require.NotNil(t, seedVersion.Hash)
	assert.True(t, seedVersion.Enabled)
	assert.Equal(t, "ok", seedVersion.Status)

	counts, err := countCurrentSeedRows(ctx, appPool)
	require.NoError(t, err)
	assert.Equal(t, int64(4), counts.StationCount)

	const (
		validBeforeMin   int32 = 15
		validAfterMin    int32 = 60
		invalidBeforeMin int32 = -1
		invalidAfterMin  int32 = 1441
		flightsListLimit int32 = 10
	)

	// create flights and verify ETD window constraints
	etd := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	target1 := "LZZ1"
	target2 := "LZZ2"
	beforeMin := validBeforeMin
	afterMin := validAfterMin
	title := "Morning check"
	flight1, err := queries.CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID:              uuid.Must(uuid.NewV7()),
		UserID:          userID,
		Title:           &title,
		TargetAerodrome: &target1,
		EtdUtc:          etd,
		EtdBeforeMin:    &beforeMin,
		EtdAfterMin:     &afterMin,
	})
	require.NoError(t, err)

	badBefore := invalidBeforeMin
	_, err = queries.CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID:              uuid.Must(uuid.NewV7()),
		UserID:          userID,
		TargetAerodrome: &target1,
		EtdUtc:          etd,
		EtdBeforeMin:    &badBefore,
	})
	assertPGCode(t, err, "23514")

	badAfter := invalidAfterMin
	_, err = queries.CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID:              uuid.Must(uuid.NewV7()),
		UserID:          userID,
		TargetAerodrome: &target1,
		EtdUtc:          etd,
		EtdAfterMin:     &badAfter,
	})
	assertPGCode(t, err, "23514")

	flight2, err := queries.CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID:              uuid.Must(uuid.NewV7()),
		UserID:          userID,
		TargetAerodrome: &target2,
		EtdUtc:          etd.Add(2 * time.Hour),
	})
	require.NoError(t, err)

	// flight without snapshot lists cleanly with nil latest snapshot columns
	listed, err := queries.ListFlightsByUser(ctx, sqlc.ListFlightsByUserParams{
		UserID: userID, Limit: flightsListLimit,
	})
	require.NoError(t, err)
	require.Len(t, listed, 2)
	assert.Equal(t, flight2.ID, listed[0].ID)
	assert.Nil(t, listed[0].LatestSnapshotID)
	assert.Nil(t, listed[0].LatestSnapshotVersionNo)

	recent, err := queries.ListRecentFlightAerodromes(ctx, userID)
	require.NoError(t, err)
	assert.Equal(t, []string{"LZZ2", "LZZ1"}, recent)

	// next snapshot version starts at 1
	nextVer, err := queries.GetNextSnapshotVersionNo(ctx, sqlc.GetNextSnapshotVersionNoParams{
		FlightID: flight1.ID, UserID: userID,
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), nextVer)

	snap1, err := queries.CreateBriefingSnapshot(ctx, sqlc.CreateBriefingSnapshotParams{
		ID:            uuid.Must(uuid.NewV7()),
		FlightID:      flight1.ID,
		VersionNo:     nextVer,
		Trigger:       "create",
		Overall:       []byte(`{"rating":"green"}`),
		AutoDirection: []byte(`{"rating":"green"}`),
		InputsStatus:  []byte(`{}`),
		FlightParams:  []byte(`{}`),
		Computed:      []byte(`{}`),
		AppVersion:    "test",
	})
	require.NoError(t, err)

	nextVer2, err := queries.GetNextSnapshotVersionNo(ctx, sqlc.GetNextSnapshotVersionNoParams{
		FlightID: flight1.ID, UserID: userID,
	})
	require.NoError(t, err)
	assert.Equal(t, int32(2), nextVer2)

	// snapshot inputs, references, findings (check & note), not_checked_item
	inputRow, err := queries.CreateSnapshotInput(ctx, sqlc.CreateSnapshotInputParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap1.ID,
		Source: "metar", Subject: "LZZ1", FetchedAt: etd, Status: "ok",
	})
	require.NoError(t, err)

	_, err = queries.CreateSnapshotReference(ctx, sqlc.CreateSnapshotReferenceParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap1.ID,
		Kind: "reference", RefID: seedVersion.CurrentVersionID,
		Label: "seed 261225-dev-r2", Hash: *seedVersion.Hash,
	})
	require.NoError(t, err)

	// check finding with rating succeeds
	checkCode := "ceiling"
	green := "green"
	_, err = queries.CreateFinding(ctx, sqlc.CreateFindingParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap1.ID, Kind: "check",
		CheckCode: &checkCode, Subject: "LZZ1", Rating: &green,
		Reason: "ceiling ok", Values: []byte(`{}`), InputIds: []uuid.UUID{inputRow.ID},
	})
	require.NoError(t, err)

	// note finding with NULL rating succeeds
	noteID := "note-estimated-heading"
	_, err = queries.CreateFinding(ctx, sqlc.CreateFindingParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap1.ID, Kind: "note",
		NoteID: &noteID, Subject: "LZZ1", Rating: nil,
		Reason: "runway direction estimated", Values: []byte(`{}`), InputIds: []uuid.UUID{},
	})
	require.NoError(t, err)

	// note finding with non-null rating fails chk_finding_kind_rating
	_, err = queries.CreateFinding(ctx, sqlc.CreateFindingParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap1.ID, Kind: "note",
		NoteID: &noteID, Subject: "LZZ1", Rating: &green,
		Reason: "note cannot carry a rating", Values: []byte(`{}`), InputIds: []uuid.UUID{},
	})
	assertPGCode(t, err, "23514")

	// check finding with NULL rating fails chk_finding_kind_rating
	_, err = queries.CreateFinding(ctx, sqlc.CreateFindingParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap1.ID, Kind: "check",
		CheckCode: &checkCode, Subject: "LZZ1", Rating: nil,
		Reason: "check must carry a rating", Values: []byte(`{}`), InputIds: []uuid.UUID{},
	})
	assertPGCode(t, err, "23514")

	_, err = queries.CreateNotCheckedItem(ctx, sqlc.CreateNotCheckedItemParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap1.ID,
		Item: "notam", Reason: "later_phase",
	})
	require.NoError(t, err)

	// user-scoped reads succeed for owner and return empty/ErrNoRows for otherUserID
	latestSnap, err := queries.GetLatestSnapshotByFlightID(ctx, sqlc.GetLatestSnapshotByFlightIDParams{
		FlightID: flight1.ID, UserID: userID,
	})
	require.NoError(t, err)
	assert.Equal(t, snap1.ID, latestSnap.ID)

	byIDSnap, err := queries.GetSnapshotByID(ctx, sqlc.GetSnapshotByIDParams{ID: snap1.ID, UserID: userID})
	require.NoError(t, err)
	assert.Equal(t, snap1.ID, byIDSnap.ID)

	_, err = queries.GetSnapshotByID(ctx, sqlc.GetSnapshotByIDParams{ID: snap1.ID, UserID: otherUserID})
	require.ErrorIs(t, err, pgx.ErrNoRows)

	inputs, err := queries.ListSnapshotInputs(ctx, sqlc.ListSnapshotInputsParams{SnapshotID: snap1.ID, UserID: userID})
	require.NoError(t, err)
	assert.Len(t, inputs, 1)

	refs, err := queries.ListSnapshotReferences(
		ctx,
		sqlc.ListSnapshotReferencesParams{SnapshotID: snap1.ID, UserID: userID},
	)
	require.NoError(t, err)
	assert.Len(t, refs, 1)

	findings, err := queries.ListSnapshotFindings(
		ctx,
		sqlc.ListSnapshotFindingsParams{SnapshotID: snap1.ID, UserID: userID},
	)
	require.NoError(t, err)
	assert.Len(t, findings, 2)

	notChecked, err := queries.ListSnapshotNotCheckedItems(
		ctx,
		sqlc.ListSnapshotNotCheckedItemsParams{SnapshotID: snap1.ID, UserID: userID},
	)
	require.NoError(t, err)
	assert.Len(t, notChecked, 1)

	// verify partial index on app.flight(briefed_snapshot_id) exists
	var hasBriefedSnapshotIdx bool
	require.NoError(t, appPool.QueryRow(
		ctx,
		`SELECT EXISTS (
			SELECT 1
			FROM pg_indexes
			WHERE schemaname = 'app'
			  AND tablename = 'flight'
			  AND indexname = 'idx_flight_briefed_snapshot_id'
		)`,
	).Scan(&hasBriefedSnapshotIdx))
	assert.True(t, hasBriefedSnapshotIdx)

	// mark flight briefed
	marked, err := queries.MarkFlightBriefed(ctx, sqlc.MarkFlightBriefedParams{
		ID: flight1.ID, UserID: userID, BriefedSnapshotID: snap1.ID, BriefedAt: etd,
	})
	require.NoError(t, err)
	require.NotNil(t, marked.BriefedSnapshotID)
	assert.Equal(t, snap1.ID, *marked.BriefedSnapshotID)

	// deleting snapshots without SetDeleteReason still fails trigger
	_, err = queries.DeleteSnapshotsByFlightID(ctx, sqlc.DeleteSnapshotsByFlightIDParams{
		FlightID: flight1.ID, UserID: userID,
	})
	assertPGCode(t, err, "P0001")

	// flight delete transaction with SetDeleteReason("flight_delete") deletes snapshots + flight cleanly
	err = db.WithTx(ctx, appPool, func(txCtx context.Context, tx pgx.Tx) error {
		tq := sqlc.New(tx)
		if _, lockErr := tq.GetFlightByIDForUpdate(txCtx, sqlc.GetFlightByIDForUpdateParams{
			ID: flight1.ID, UserID: userID,
		}); lockErr != nil {
			return lockErr
		}
		if _, unmarkErr := tq.UnmarkFlightBriefed(txCtx, sqlc.UnmarkFlightBriefedParams{
			ID: flight1.ID, UserID: userID,
		}); unmarkErr != nil {
			return unmarkErr
		}
		if reasonErr := tq.SetDeleteReason(txCtx, "flight_delete"); reasonErr != nil {
			return reasonErr
		}
		deletedSnaps, delSnapErr := tq.DeleteSnapshotsByFlightID(txCtx, sqlc.DeleteSnapshotsByFlightIDParams{
			FlightID: flight1.ID, UserID: userID,
		})
		if delSnapErr != nil {
			return delSnapErr
		}
		assert.Equal(t, int64(1), deletedSnaps)
		deletedFlights, delFlightErr := tq.DeleteFlightByID(txCtx, sqlc.DeleteFlightByIDParams{
			ID: flight1.ID, UserID: userID,
		})
		if delFlightErr != nil {
			return delFlightErr
		}
		assert.Equal(t, int64(1), deletedFlights)
		return nil
	})
	require.NoError(t, err)

	_, err = queries.GetFlightByID(ctx, sqlc.GetFlightByIDParams{ID: flight1.ID, UserID: userID})
	require.ErrorIs(t, err, pgx.ErrNoRows)
}

func TestReferenceVersionPinnedQueriesAndFlightListSummary(t *testing.T) {
	ownerURL, appURL := requireTestDBURLs(t)
	ctx := context.Background()

	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
	_, err := db.LoadSeedFile(ctx, ownerURL, seedFixturePath(), db.SeedOptions{})
	require.NoError(t, err)

	queries := sqlc.New(appPool)
	seedVersion, err := queries.GetCurrentSeedVersion(ctx)
	require.NoError(t, err)
	require.NotNil(t, seedVersion.CurrentVersionID)
	require.NotNil(t, seedVersion.Hash)
	versionID := *seedVersion.CurrentVersionID

	// AcquireSeedAdvisoryLockShared executes cleanly under flight_briefing_app role
	err = db.WithTx(ctx, appPool, func(txCtx context.Context, tx pgx.Tx) error {
		return sqlc.New(tx).AcquireSeedAdvisoryLockShared(txCtx, db.SeedAdvisoryLockKey)
	})
	require.NoError(t, err)

	// GetCurrentSeedStateForVerification returns manifest status and active reference_version metadata
	seedState, err := queries.GetCurrentSeedStateForVerification(ctx)
	require.NoError(t, err)
	assert.True(t, seedState.Enabled)
	assert.Equal(t, "ok", seedState.Status)
	require.NotNil(t, seedState.CurrentVersionID)
	assert.Equal(t, versionID, *seedState.CurrentVersionID)
	require.NotNil(t, seedState.Edition)
	assert.Equal(t, "261225-dev-r2", *seedState.Edition)
	require.NotNil(t, seedState.Hash)
	assert.Equal(t, *seedVersion.Hash, *seedState.Hash)
	require.NotNil(t, seedState.ValidFrom)
	require.NotNil(t, seedState.ValidTo)
	assert.Equal(t, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC), seedState.ValidFrom.UTC())
	assert.Equal(t, time.Date(2999, 12, 31, 0, 0, 0, 0, time.UTC), seedState.ValidTo.UTC())

	unknownVersionID := uuid.Must(uuid.NewV7())

	// GetSeedAerodromeByVersionAndICAO pins strictly to version_id
	adRow, err := queries.GetSeedAerodromeByVersionAndICAO(ctx, sqlc.GetSeedAerodromeByVersionAndICAOParams{
		VersionID: versionID,
		Icao:      "LZZ1",
	})
	require.NoError(t, err)
	assert.Equal(t, versionID, adRow.VersionID)
	assert.Equal(t, "Alpha Airfield", adRow.Name)

	_, err = queries.GetSeedAerodromeByVersionAndICAO(ctx, sqlc.GetSeedAerodromeByVersionAndICAOParams{
		VersionID: unknownVersionID,
		Icao:      "LZZ1",
	})
	require.ErrorIs(t, err, pgx.ErrNoRows)

	// ListSeedStationsByVersion returns all stations for version_id ordered by ICAO and empty for unknown version
	stations, err := queries.ListSeedStationsByVersion(ctx, versionID)
	require.NoError(t, err)
	const expectedStationCount = 4
	require.Len(t, stations, expectedStationCount)
	assert.Equal(t, "LZZ1", stations[0].Icao)
	assert.Equal(t, "LZZ9", stations[expectedStationCount-1].Icao)

	emptyStations, err := queries.ListSeedStationsByVersion(ctx, unknownVersionID)
	require.NoError(t, err)
	assert.Empty(t, emptyStations)

	// ListFlightsByUser returns exact earliest_green_stale_at and has_exceeds_red
	userID := uuid.Must(uuid.NewV7())
	_, err = queries.UpsertUser(ctx, sqlc.UpsertUserParams{
		ID: userID, OidcSub: "sub-list-summary-test", Email: "summary@example.test",
	})
	require.NoError(t, err)

	etd := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	target1 := "LZZ1"
	target2 := "LZZ2"
	flightWithFindings, err := queries.CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID: uuid.Must(uuid.NewV7()), UserID: userID, TargetAerodrome: &target1, EtdUtc: etd,
	})
	require.NoError(t, err)

	flightWithoutSnapshot, err := queries.CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID: uuid.Must(uuid.NewV7()), UserID: userID, TargetAerodrome: &target2, EtdUtc: etd.Add(time.Hour),
	})
	require.NoError(t, err)

	snap, err := queries.CreateBriefingSnapshot(ctx, sqlc.CreateBriefingSnapshotParams{
		ID:            uuid.Must(uuid.NewV7()),
		FlightID:      flightWithFindings.ID,
		VersionNo:     1,
		Trigger:       "create",
		Overall:       []byte(`{"rating":"amber"}`),
		AutoDirection: []byte(`{"rating":"amber"}`),
		InputsStatus:  []byte(`{}`),
		FlightParams:  []byte(`{}`),
		Computed:      []byte(`{}`),
		AppVersion:    "test",
	})
	require.NoError(t, err)

	const (
		noteOffsetMin        = 5
		amberOffsetMin       = 10
		greenEarlierOffsetMn = 30
		greenLaterOffsetMin  = 90
		listLimit            = int32(10)
	)
	noteStale := etd.Add(noteOffsetMin * time.Minute)
	amberStale := etd.Add(amberOffsetMin * time.Minute)
	greenEarlierStale := etd.Add(greenEarlierOffsetMn * time.Minute)
	greenLaterStale := etd.Add(greenLaterOffsetMin * time.Minute)

	greenRating := "green"
	amberRating := "amber"
	ceilCode := "ceiling"
	visCode := "visibility"
	windCode := "crosswind"
	noteID := "note-stale-ignored"

	_, err = queries.CreateFinding(ctx, sqlc.CreateFindingParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap.ID, Kind: "check",
		CheckCode: &ceilCode, Subject: "LZZ1", Rating: &greenRating,
		Reason: "ceiling ok", Values: []byte(`{}`), StaleAt: &greenLaterStale, InputIds: []uuid.UUID{},
	})
	require.NoError(t, err)

	_, err = queries.CreateFinding(ctx, sqlc.CreateFindingParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap.ID, Kind: "check",
		CheckCode: &visCode, Subject: "LZZ1", Rating: &greenRating,
		Reason: "visibility ok", Values: []byte(`{}`), StaleAt: &greenEarlierStale, InputIds: []uuid.UUID{},
	})
	require.NoError(t, err)

	_, err = queries.CreateFinding(ctx, sqlc.CreateFindingParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap.ID, Kind: "check",
		CheckCode: &windCode, Subject: "LZZ1", Rating: &amberRating,
		Reason: "crosswind exceeds red", Values: []byte(`{}`), ExceedsRed: true,
		StaleAt: &amberStale, InputIds: []uuid.UUID{},
	})
	require.NoError(t, err)

	_, err = queries.CreateFinding(ctx, sqlc.CreateFindingParams{
		ID: uuid.Must(uuid.NewV7()), SnapshotID: snap.ID, Kind: "note",
		NoteID: &noteID, Subject: "LZZ1", Rating: nil,
		Reason: "note with earlier stale_at ignored", Values: []byte(`{}`),
		StaleAt: &noteStale, InputIds: []uuid.UUID{},
	})
	require.NoError(t, err)

	listed, err := queries.ListFlightsByUser(ctx, sqlc.ListFlightsByUserParams{
		UserID: userID, Limit: listLimit,
	})
	require.NoError(t, err)
	const expectedFlightCount = 2
	require.Len(t, listed, expectedFlightCount)

	// flightWithoutSnapshot is ordered first (later ETD) and has nil earliest_green_stale_at and false has_exceeds_red
	assert.Equal(t, flightWithoutSnapshot.ID, listed[0].ID)
	assert.Nil(t, listed[0].EarliestGreenStaleAt)
	assert.False(t, listed[0].HasExceedsRed)

	// flightWithFindings returns minimum green check stale_at (ignoring earlier amber/note) and true has_exceeds_red
	assert.Equal(t, flightWithFindings.ID, listed[1].ID)
	require.NotNil(t, listed[1].EarliestGreenStaleAt)
	assert.Equal(t, greenEarlierStale, listed[1].EarliestGreenStaleAt.UTC())
	assert.True(t, listed[1].HasExceedsRed)
}

const (
	testLeaseSeconds     = 90.0
	testMaxAgeSeconds    = 360.0
	testRetentionSeconds = 3600.0
	testMaxAttempts      = 3
	testErrorCode        = briefing.JobErrorInternal
)

type jobTestEnv struct {
	ownerPool *pgxpool.Pool
	appPool   *pgxpool.Pool
	queries   *sqlc.Queries
	userID    uuid.UUID
}

func setupJobTest(ctx context.Context, t *testing.T) jobTestEnv {
	t.Helper()

	ownerURL, appURL := requireTestDBURLs(t)
	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))

	env := jobTestEnv{
		ownerPool: ownerPool,
		appPool:   appPool,
		queries:   sqlc.New(appPool),
		userID:    uuid.Must(uuid.NewV7()),
	}
	_, err := env.queries.UpsertUser(ctx, sqlc.UpsertUserParams{
		ID: env.userID, OidcSub: "sub-job-test", Email: "jobs@example.test",
	})
	require.NoError(t, err)
	return env
}

func (e jobTestEnv) createFlight(ctx context.Context, t *testing.T) uuid.UUID {
	t.Helper()

	target := "LZZ1"
	flight, err := e.queries.CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID: uuid.Must(uuid.NewV7()), UserID: e.userID, TargetAerodrome: &target, EtdUtc: time.Now().UTC(),
	})
	require.NoError(t, err)
	return flight.ID
}

func (e jobTestEnv) enqueue(ctx context.Context, t *testing.T, maxAgeSeconds float64) sqlc.AppBriefingJob {
	t.Helper()

	job, err := e.queries.EnqueueBriefingJob(ctx, sqlc.EnqueueBriefingJobParams{
		ID: uuid.Must(uuid.NewV7()), FlightID: e.createFlight(ctx, t), UserID: e.userID,
		Trigger: "create", MaxAgeSeconds: maxAgeSeconds,
	})
	require.NoError(t, err)
	return job
}

func claimParams(worker string, leaseSeconds float64) sqlc.ClaimNextBriefingJobParams {
	return sqlc.ClaimNextBriefingJobParams{
		ClaimedBy: worker, LeaseSeconds: leaseSeconds, MaxAttempts: testMaxAttempts,
	}
}

func sweepParams() sqlc.SweepStaleBriefingJobParams {
	return sqlc.SweepStaleBriefingJobParams{
		MaxAttempts: testMaxAttempts, ErrorCode: testErrorCode, RetentionSeconds: testRetentionSeconds,
	}
}

func TestBriefingJob_ConstraintsCascadeAndGrants(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)
	job := env.enqueue(ctx, t, testMaxAgeSeconds)

	_, err := env.queries.EnqueueBriefingJob(ctx, sqlc.EnqueueBriefingJobParams{
		ID: uuid.Must(uuid.NewV7()), FlightID: job.FlightID, UserID: env.userID,
		Trigger: "refresh", MaxAgeSeconds: testMaxAgeSeconds,
	})
	require.ErrorIs(t, err, pgx.ErrNoRows, "second active job of a flight must not be inserted")

	_, err = env.queries.EnqueueBriefingJob(ctx, sqlc.EnqueueBriefingJobParams{
		ID: uuid.Must(uuid.NewV7()), FlightID: env.createFlight(ctx, t), UserID: uuid.Must(uuid.NewV7()),
		Trigger: "create", MaxAgeSeconds: testMaxAgeSeconds,
	})
	require.ErrorIs(t, err, pgx.ErrNoRows, "flight of another user must not get a job")

	active, err := env.queries.GetActiveBriefingJobByFlightID(ctx, sqlc.GetActiveBriefingJobByFlightIDParams{
		FlightID: job.FlightID, UserID: env.userID,
	})
	require.NoError(t, err)
	assert.Equal(t, job.ID, active.ID)
	_, err = env.appPool.Exec(ctx, `
		INSERT INTO app.briefing_job (id, flight_id, user_id, trigger, state, expires_at)
		VALUES ($1, $2, $3, 'refresh', 'queued', now())`,
		uuid.Must(uuid.NewV7()), job.FlightID, env.userID)
	assertPGCode(t, err, "23505")

	for _, column := range []string{"user_id = user_id", "expires_at = now()"} {
		_, err = env.appPool.Exec(ctx, `UPDATE app.briefing_job SET `+column+` WHERE id = $1`, job.ID)
		assertPGCode(t, err, "42501")
	}
	for _, code := range []string{
		briefing.JobErrorAerodromeNotFound,
		briefing.JobErrorInputsChanged,
		briefing.JobErrorInternal,
		briefing.JobErrorLeaseExpired,
		briefing.JobErrorWorkerShutdown,
	} {
		_, err = env.appPool.Exec(ctx, `
			UPDATE app.briefing_job SET state = 'failed', error_code = $2, finished_at = now(), retain_until = now()
			WHERE id = $1`, job.ID, code)
		require.NoError(t, err, code)
	}
	_, err = env.appPool.Exec(ctx, `
		UPDATE app.briefing_job SET state = 'queued', error_code = NULL, finished_at = NULL, retain_until = NULL
		WHERE id = $1`, job.ID)
	require.NoError(t, err)

	invalid := map[string]string{
		"running without lease":  `state = 'running'`,
		"queued with lease":      `claimed_by = 'w', lease_until = now()`,
		"terminal not finished":  `state = 'succeeded'`,
		"queued with finish":     `finished_at = now()`,
		"reason without cancel":  `cancel_reason = 'user'`,
		"unknown state":          `state = 'paused'`,
		"unknown error code":     `state = 'failed', error_code = 'other', finished_at = now(), retain_until = now()`,
		"unsupported trigger":    `trigger = 'scheduled'`,
		"negative attempt count": `attempt = -1`,
	}
	for name, set := range invalid {
		t.Run(name, func(t *testing.T) {
			// as the owner, so that the constraint answers and not a missing grant
			_, execErr := env.ownerPool.Exec(ctx, `UPDATE app.briefing_job SET `+set+` WHERE id = $1`, job.ID)
			assertPGCode(t, execErr, "23514")
		})
	}

	_, err = env.queries.RaiseFlightBriefingSequence(ctx, job.FlightID)
	require.ErrorIs(t, err, pgx.ErrNoRows, "raise must not insert")
	for _, want := range []int64{1, 2} {
		seq, upsertErr := env.queries.UpsertFlightBriefingSequence(ctx, job.FlightID)
		require.NoError(t, upsertErr)
		assert.Equal(t, want, seq)
	}
	seq, err := env.queries.RaiseFlightBriefingSequence(ctx, job.FlightID)
	require.NoError(t, err)
	assert.Equal(t, int64(3), seq)

	_, err = env.appPool.Exec(ctx, `DELETE FROM app.flight_briefing_sequence WHERE flight_id = $1`, job.FlightID)
	assertPGCode(t, err, "42501")

	rows, err := env.queries.DeleteFlightByID(ctx, sqlc.DeleteFlightByIDParams{ID: job.FlightID, UserID: env.userID})
	require.NoError(t, err)
	assert.Equal(t, int64(1), rows)

	var left int
	require.NoError(t, env.appPool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM app.briefing_job) + (SELECT count(*) FROM app.flight_briefing_sequence)`,
	).Scan(&left))
	assert.Zero(t, left)
}

func TestBriefingJob_ClaimOrderAndSkipLocked(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)

	expired := env.enqueue(ctx, t, -1)
	first := env.enqueue(ctx, t, testMaxAgeSeconds)
	second := env.enqueue(ctx, t, testMaxAgeSeconds)
	exhausted := env.enqueue(ctx, t, testMaxAgeSeconds)
	_, err := env.appPool.Exec(ctx, `UPDATE app.briefing_job SET attempt = $2 WHERE id = $1`,
		exhausted.ID, testMaxAttempts)
	require.NoError(t, err)

	stats, err := env.queries.GetBriefingQueueStats(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(4), stats.QueuedCount)
	assert.Positive(t, stats.OldestAgeSeconds)

	txA, err := env.appPool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = txA.Rollback(ctx) }()
	txB, err := env.appPool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = txB.Rollback(ctx) }()

	claimedA, err := env.queries.WithTx(txA).ClaimNextBriefingJob(ctx, claimParams("a", testLeaseSeconds))
	require.NoError(t, err)
	assert.Equal(t, first.ID, claimedA.ID)
	claimedB, err := env.queries.WithTx(txB).ClaimNextBriefingJob(ctx, claimParams("b", testLeaseSeconds))
	require.NoError(t, err)
	assert.Equal(t, second.ID, claimedB.ID)
	require.NoError(t, txA.Commit(ctx))
	require.NoError(t, txB.Commit(ctx))

	assert.Equal(t, "running", claimedA.State)
	assert.Equal(t, int32(1), claimedA.Attempt)
	require.NotNil(t, claimedA.StartedAt)
	require.NotNil(t, claimedA.LeaseUntil)
	assert.InDelta(t, testLeaseSeconds, claimedA.LeaseUntil.Sub(*claimedA.StartedAt).Seconds(), 1)
	assert.InDelta(t, testMaxAgeSeconds, first.ExpiresAt.Sub(first.EnqueuedAt).Seconds(), 0.001)

	_, err = env.queries.ClaimNextBriefingJob(ctx, claimParams("c", testLeaseSeconds))
	require.ErrorIs(t, err, pgx.ErrNoRows, "expired and exhausted jobs must stay unclaimed")

	swept, err := env.queries.SweepStaleBriefingJob(ctx, sweepParams())
	require.NoError(t, err)
	assert.Equal(t, expired.ID, swept.ID)
	assert.Equal(t, "expired", swept.State)
	assert.Nil(t, swept.ErrorCode)
	require.NotNil(t, swept.FinishedAt)
	require.NotNil(t, swept.RetainUntil)
}

func TestBriefingJob_FencingReleaseAndSweep(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)
	env.enqueue(ctx, t, testMaxAgeSeconds)

	job, err := env.queries.ClaimNextBriefingJob(ctx, claimParams("a", testLeaseSeconds))
	require.NoError(t, err)

	for _, stale := range []struct {
		worker  string
		attempt int32
	}{{worker: "b", attempt: job.Attempt}, {worker: "a", attempt: job.Attempt + 1}} {
		rows, renewErr := env.queries.RenewBriefingJobLease(ctx, sqlc.RenewBriefingJobLeaseParams{
			ID: job.ID, ClaimedBy: stale.worker, Attempt: stale.attempt, LeaseSeconds: testLeaseSeconds,
		})
		require.NoError(t, renewErr)
		assert.Zero(t, rows)
		rows, finishErr := env.queries.FinishBriefingJobSucceeded(ctx, sqlc.FinishBriefingJobSucceededParams{
			ID: job.ID, ClaimedBy: stale.worker, Attempt: stale.attempt, RetentionSeconds: testRetentionSeconds,
		})
		require.NoError(t, finishErr)
		assert.Zero(t, rows)
		rows, failErr := env.queries.FailBriefingJob(ctx, sqlc.FailBriefingJobParams{
			ID: job.ID, ClaimedBy: stale.worker, Attempt: stale.attempt,
			ErrorCode: testErrorCode, RetentionSeconds: testRetentionSeconds,
		})
		require.NoError(t, failErr)
		assert.Zero(t, rows)
		_, requeueErr := env.queries.RequeueBriefingJob(ctx, sqlc.RequeueBriefingJobParams{
			ID: job.ID, ClaimedBy: stale.worker, Attempt: stale.attempt, RetentionSeconds: testRetentionSeconds,
		})
		require.ErrorIs(t, requeueErr, pgx.ErrNoRows)
	}

	rows, err := env.queries.RenewBriefingJobLease(ctx, sqlc.RenewBriefingJobLeaseParams{
		ID: job.ID, ClaimedBy: "a", Attempt: job.Attempt, LeaseSeconds: 2 * testLeaseSeconds,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), rows)
	state, err := env.queries.RequeueBriefingJob(ctx, sqlc.RequeueBriefingJobParams{
		ID: job.ID, ClaimedBy: "a", Attempt: job.Attempt, RetentionSeconds: testRetentionSeconds,
	})
	require.NoError(t, err)
	assert.Equal(t, "queued", state)

	release := sqlc.ReleaseBriefingJobsByWorkerParams{
		ClaimedBy: "a", MaxAttempts: testMaxAttempts,
		ErrorCode: testErrorCode, RetentionSeconds: testRetentionSeconds,
	}
	_, err = env.queries.ClaimNextBriefingJob(ctx, claimParams("a", testLeaseSeconds))
	require.NoError(t, err)
	released, err := env.queries.ReleaseBriefingJobsByWorker(ctx, release)
	require.NoError(t, err)
	require.Len(t, released, 1)
	assert.Equal(t, "queued", released[0].State)
	assert.Nil(t, released[0].FinishedAt)

	last, err := env.queries.ClaimNextBriefingJob(ctx, claimParams("a", testLeaseSeconds))
	require.NoError(t, err)
	rows, err = env.queries.SetBriefingJobProgress(ctx, sqlc.SetBriefingJobProgressParams{
		ID: last.ID, ClaimedBy: "a", Attempt: last.Attempt, Progress: []byte(`{"stage": "fetching"}`),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), rows)
	released, err = env.queries.ReleaseBriefingJobsByWorker(ctx, release)
	require.NoError(t, err)
	require.Len(t, released, 1)
	assert.Equal(t, "failed", released[0].State, "no attempts left")
	require.NotNil(t, released[0].ErrorCode)
	assert.Equal(t, testErrorCode, *released[0].ErrorCode)
	assert.JSONEq(t, `{"stage": "fetching"}`, string(released[0].Progress), "an ended job keeps its progress")

	env.enqueue(ctx, t, testMaxAgeSeconds)
	for attempt := 1; attempt <= testMaxAttempts; attempt++ {
		_, err = env.queries.ClaimNextBriefingJob(ctx, claimParams("a", -1))
		require.NoError(t, err)
		swept, sweepErr := env.queries.SweepStaleBriefingJob(ctx, sweepParams())
		require.NoError(t, sweepErr)
		if attempt < testMaxAttempts {
			assert.Equal(t, "queued", swept.State)
			continue
		}
		assert.Equal(t, "failed", swept.State)
	}
	_, err = env.queries.SweepStaleBriefingJob(ctx, sweepParams())
	require.ErrorIs(t, err, pgx.ErrNoRows)
}

func TestBriefingJob_FinishCancelAndRetention(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)

	env.enqueue(ctx, t, testMaxAgeSeconds)
	job, err := env.queries.ClaimNextBriefingJob(ctx, claimParams("a", testLeaseSeconds))
	require.NoError(t, err)

	finish := sqlc.FinishBriefingJobSucceededParams{
		ID: job.ID, ClaimedBy: "a", Attempt: job.Attempt, RetentionSeconds: testRetentionSeconds,
	}
	_, err = env.ownerPool.Exec(ctx, `UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, job.ID)
	require.NoError(t, err)
	rows, err := env.queries.FinishBriefingJobSucceeded(ctx, finish)
	require.NoError(t, err)
	assert.Zero(t, rows, "expired job must not finish")

	_, err = env.ownerPool.Exec(ctx, `UPDATE app.briefing_job SET expires_at = now() + interval '1 hour' WHERE id = $1`,
		job.ID)
	require.NoError(t, err)
	rows, err = env.queries.FinishBriefingJobSucceeded(ctx, finish)
	require.NoError(t, err)
	assert.Equal(t, int64(1), rows)

	snapshot := seedFullSnapshot(ctx, t, env.appPool, env.queries, job.FlightID, 1)
	rows, err = env.queries.SetBriefingJobSnapshot(ctx, sqlc.SetBriefingJobSnapshotParams{
		ID: job.ID, SnapshotID: snapshot.snapshotID,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), rows)

	require.NoError(t, db.WithTx(ctx, env.appPool, func(txCtx context.Context, tx pgx.Tx) error {
		q := env.queries.WithTx(tx)
		if reasonErr := q.SetDeleteReason(txCtx, "retention"); reasonErr != nil {
			return reasonErr
		}
		_, deleteErr := tx.Exec(txCtx, deleteSnapshotByID, snapshot.snapshotID)
		return deleteErr
	}))
	var state string
	var snapshotID *uuid.UUID
	read := `SELECT state, snapshot_id FROM app.briefing_job WHERE id = $1`
	require.NoError(t, env.appPool.QueryRow(ctx, read, job.ID).Scan(&state, &snapshotID))
	assert.Equal(t, "succeeded", state)
	assert.Nil(t, snapshotID)

	queued := env.enqueue(ctx, t, testMaxAgeSeconds)
	cancel := sqlc.CancelBriefingJobParams{
		ID: &queued.ID, FlightID: job.FlightID, UserID: env.userID, RetentionSeconds: -1, CancelReason: "user",
	}
	_, err = env.queries.CancelBriefingJob(ctx, cancel)
	require.ErrorIs(t, err, pgx.ErrNoRows, "job of another flight")
	cancel.FlightID = queued.FlightID
	canceled, err := env.queries.CancelBriefingJob(ctx, cancel)
	require.NoError(t, err)
	assert.Equal(t, "canceled", canceled.State)
	require.NotNil(t, canceled.CancelReason)
	assert.Equal(t, "user", *canceled.CancelReason)
	_, err = env.queries.CancelBriefingJob(ctx, cancel)
	require.ErrorIs(t, err, pgx.ErrNoRows)

	// only the canceled job is past retain_until
	rows, err = env.queries.DeleteRetiredBriefingJobs(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(1), rows)
	require.NoError(t, env.appPool.QueryRow(ctx, read, job.ID).Scan(&state, &snapshotID))
}

func TestBriefingJob_RetentionKeepsTheLastResult(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)
	flightID := env.createFlight(ctx, t)

	// add writes an ended job whose retention time passes after the given number of hours
	add := func(trigger, state string, enqueuedAt time.Time, retainHours int) uuid.UUID {
		t.Helper()
		id := uuid.Must(uuid.NewV7())
		_, err := env.ownerPool.Exec(ctx, `
			INSERT INTO app.briefing_job
				(id, flight_id, user_id, trigger, state, error_code, cancel_reason, enqueued_at, finished_at, expires_at, retain_until)
			VALUES ($1, $2, $3, $8, $4, CASE WHEN $4 = 'failed' THEN $5 END,
				CASE WHEN $4 = 'canceled' THEN 'user' END, $6, $6, $6,
				statement_timestamp() + make_interval(hours => $7))`,
			id, flightID, env.userID, state, testErrorCode, enqueuedAt, retainHours, trigger)
		require.NoError(t, err)
		return id
	}
	remaining := func() []uuid.UUID {
		t.Helper()
		_, err := env.queries.DeleteRetiredBriefingJobs(ctx, 10)
		require.NoError(t, err)
		rows, err := env.appPool.Query(ctx, `SELECT id FROM app.briefing_job ORDER BY enqueued_at`)
		require.NoError(t, err)
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		require.NoError(t, err)
		return ids
	}

	start := time.Now().Add(-4 * time.Hour)
	failed := add("refresh", "failed", start, 1)
	succeeded := add("refresh", "succeeded", start.Add(time.Hour), -1)
	assert.Equal(t, []uuid.UUID{failed, succeeded}, remaining(), "the failed job would become the last result")

	_, err := env.ownerPool.Exec(ctx,
		`UPDATE app.briefing_job SET retain_until = statement_timestamp() WHERE id = $1`, failed)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{succeeded}, remaining())
	assert.Empty(t, remaining())

	first := add("create", "failed", start, -1)
	assert.Equal(t, []uuid.UUID{first}, remaining(), "nothing else tells that the first run failed")
	change := add("edit", "canceled", start.Add(time.Hour), -1)
	assert.Equal(t, []uuid.UUID{change}, remaining(), "the failed job would become the newest one again")
	assert.Empty(t, remaining())
}

func TestBriefingJobMigration_DownAndUp(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)

	sqlDB := stdlib.OpenDBFromPool(env.ownerPool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.SQLFiles(),
		goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)

	tables := func() int {
		var count int
		require.NoError(t, env.ownerPool.QueryRow(ctx, `
			SELECT count(*) FROM pg_tables
			WHERE schemaname = 'app' AND tablename IN ('briefing_job', 'flight_briefing_sequence')`,
		).Scan(&count))
		return count
	}

	indexes := func() []string {
		rows, queryErr := env.ownerPool.Query(ctx, `
			SELECT indexname::text FROM pg_indexes
			WHERE schemaname = 'app' AND indexname = ANY($1)
			UNION ALL
			SELECT conname::text FROM pg_constraint WHERE conname = 'chk_briefing_job_error_code'
			ORDER BY 1`,
			[]string{
				"idx_briefing_job_user", "idx_briefing_job_user_enqueued", "idx_briefing_job_flight",
				"idx_briefing_job_flight_enqueued", "idx_flight_user_etd",
			})
		require.NoError(t, queryErr)
		names, collectErr := pgx.CollectRows(rows, pgx.RowTo[string])
		require.NoError(t, collectErr)
		return names
	}
	before := []string{"idx_briefing_job_flight", "idx_briefing_job_user"}
	after := []string{
		"chk_briefing_job_error_code", "idx_briefing_job_flight_enqueued", "idx_briefing_job_user_enqueued",
		"idx_flight_user_etd",
	}
	assert.Equal(t, after, indexes())

	_, err = provider.DownTo(ctx, 3)
	require.NoError(t, err)
	assert.Equal(t, before, indexes())
	_, err = provider.DownTo(ctx, 2)
	require.NoError(t, err)
	assert.Zero(t, tables())
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, tables())
	assert.Equal(t, after, indexes())
}

func TestBriefingJob_ErrorCodeOnlyOnFailedJobs(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)
	flightID := env.createFlight(ctx, t)

	insert := func(state string, errorCode *string) error {
		_, err := env.appPool.Exec(ctx, `
			INSERT INTO app.briefing_job
				(id, flight_id, user_id, trigger, state, error_code, finished_at, expires_at, retain_until)
			VALUES ($1, $2, $3, 'refresh', $4, $5, now(), now(), now())`,
			uuid.Must(uuid.NewV7()), flightID, env.userID, state, errorCode)
		return err
	}
	code := testErrorCode
	assertPGCode(t, insert("failed", nil), "23514")
	for _, state := range []string{"succeeded", "expired"} {
		assertPGCode(t, insert(state, &code), "23514")
		require.NoError(t, insert(state, nil))
	}
	require.NoError(t, insert("failed", &code))
}

func TestFlightNamesMigration_DownAndUpOnExistingData(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)

	sqlDB := stdlib.OpenDBFromPool(env.ownerPool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.SQLFiles(),
		goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)
	_, err = provider.DownTo(ctx, 4)
	require.NoError(t, err)
	_, err = env.appPool.Exec(ctx, `DELETE FROM app.session`)
	assertPGCode(t, err, "42501")

	flightID, snapshotID, findingID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	longName := strings.Repeat("n", 128)
	_, err = env.ownerPool.Exec(ctx, `
		INSERT INTO app.flight (id, user_id, title, target_aerodrome, etd_utc) VALUES ($1, $2, $3, 'LZZ1', now())`,
		flightID, env.userID, longName)
	require.NoError(t, err)
	_, err = env.ownerPool.Exec(ctx, `
		INSERT INTO app.briefing_snapshot (
			id, flight_id, version_no, trigger, app_version, overall, auto_direction
		) VALUES ($1, $2, 1, 'create', 'test', '{}', '{}')`, snapshotID, flightID)
	require.NoError(t, err)
	_, err = env.ownerPool.Exec(ctx, `
		INSERT INTO app.finding (id, snapshot_id, kind, check_code, subject, rating, reason)
		VALUES ($1, $2, 'check', 'ceiling', 'LZZ1', 'green', 'ok')`, findingID, snapshotID)
	require.NoError(t, err)

	_, err = provider.Up(ctx)
	require.NoError(t, err)

	findings, err := env.queries.ListSnapshotFindings(ctx, sqlc.ListSnapshotFindingsParams{
		SnapshotID: snapshotID, UserID: env.userID,
	})
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Nil(t, findings[0].SubjectRole)
	flight, err := env.queries.GetFlightByID(ctx, sqlc.GetFlightByIDParams{ID: flightID, UserID: env.userID})
	require.NoError(t, err)
	assert.Nil(t, flight.Description)
	assert.Equal(t, longName, *flight.Title)
	for _, description := range []string{"", strings.Repeat("n", 501)} {
		_, err = env.appPool.Exec(ctx, `UPDATE app.flight SET description = $1`, description)
		assertPGCode(t, err, "23514")
	}
	_, err = env.ownerPool.Exec(ctx, `
		INSERT INTO app.finding (id, snapshot_id, kind, check_code, subject, rating, reason, subject_role)
		VALUES (uuidv7(), $1, 'check', 'ceiling', 'LZZ1', 'green', 'ok', 'target')`, snapshotID)
	assertPGCode(t, err, "23514")
	_, err = env.appPool.Exec(ctx, `DELETE FROM app.session`)
	require.NoError(t, err)
}

func TestRouteFlightsMigration_DownAndUpOnExistingData(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)

	sqlDB := stdlib.OpenDBFromPool(env.ownerPool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.SQLFiles(),
		goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)
	_, err = provider.DownTo(ctx, 5)
	require.NoError(t, err)

	flightID, snapshotID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	_, err = env.ownerPool.Exec(ctx, `
		INSERT INTO app.flight (id, user_id, target_aerodrome, etd_utc) VALUES ($1, $2, 'LZZ1', now())`,
		flightID, env.userID)
	require.NoError(t, err)
	_, err = env.ownerPool.Exec(ctx, `
		INSERT INTO app.briefing_snapshot (
			id, flight_id, version_no, trigger, app_version, overall, auto_direction
		) VALUES ($1, $2, 1, 'create', 'test', '{}', '{}')`, snapshotID, flightID)
	require.NoError(t, err)
	_, err = env.ownerPool.Exec(ctx, `
		INSERT INTO app.snapshot_input (id, snapshot_id, source, subject, fetched_at, status)
		VALUES (uuidv7(), $1, 'metar', 'LZZ1', now(), 'ok')`, snapshotID)
	require.NoError(t, err)
	_, err = env.ownerPool.Exec(ctx, `
		INSERT INTO app.not_checked_item (id, snapshot_id, item, reason)
		VALUES (uuidv7(), $1, 'item', 'missing')`, snapshotID)
	require.NoError(t, err)

	for range 2 {
		_, err = provider.Up(ctx)
		require.NoError(t, err)

		flight, getErr := env.queries.GetFlightByID(ctx, sqlc.GetFlightByIDParams{ID: flightID, UserID: env.userID})
		require.NoError(t, getErr)
		assert.Nil(t, flight.AlternateLat)
		assert.Nil(t, flight.VersionFloor)
		inputs, listErr := env.queries.ListSnapshotInputs(ctx,
			sqlc.ListSnapshotInputsParams{SnapshotID: snapshotID, UserID: env.userID})
		require.NoError(t, listErr)
		require.Len(t, inputs, 1)
		assert.Nil(t, inputs[0].SubjectRole)
		items, listErr := env.queries.ListSnapshotNotCheckedItems(ctx,
			sqlc.ListSnapshotNotCheckedItemsParams{SnapshotID: snapshotID, UserID: env.userID})
		require.NoError(t, listErr)
		require.Len(t, items, 1)
		assert.Nil(t, items[0].Subject)
		assert.Nil(t, items[0].SubjectRole)

		// a position of an alternate needs both values, in range, and a route
		for _, set := range []string{
			"alternate_lat = 46", "alternate_lat = 91, alternate_lon = 10", "alternate_lat = 46, alternate_lon = 181",
			"alternate_lat = 46, alternate_lon = 10", "alternate_icao = 'LZZ2'", "version_floor = 0",
		} {
			_, err = env.appPool.Exec(ctx, `UPDATE app.flight SET `+set)
			assertPGCode(t, err, "23514")
		}
		_, err = env.appPool.Exec(ctx, `
			INSERT INTO app.not_checked_item (id, snapshot_id, item, reason, subject_role)
			VALUES (uuidv7(), $1, 'item', 'missing', 'target')`, snapshotID)
		assertPGCode(t, err, "23514")
		for _, pair := range []string{"'LZZ1', NULL", "NULL, 'departure'"} {
			_, err = env.appPool.Exec(ctx, `
				INSERT INTO app.not_checked_item (id, snapshot_id, item, reason, subject, subject_role)
				VALUES (uuidv7(), $1, 'item', 'missing', `+pair+`)`, snapshotID)
			assertPGCode(t, err, "23514")
		}
		_, err = env.appPool.Exec(ctx, `
			INSERT INTO app.snapshot_input (id, snapshot_id, source, subject, fetched_at, status, subject_role)
			VALUES (uuidv7(), $1, 'metar', 'LZZ1', now(), 'ok', 'target')`, snapshotID)
		assertPGCode(t, err, "23514")

		_, err = provider.DownTo(ctx, 5)
		require.NoError(t, err)
	}
}

func TestUnratedHazardsMigration_DownAndUpOnExistingData(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)

	sqlDB := stdlib.OpenDBFromPool(env.ownerPool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.SQLFiles(),
		goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)

	flightID, snapshotID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	_, err = env.ownerPool.Exec(ctx, `
		INSERT INTO app.flight (id, user_id, target_aerodrome, etd_utc) VALUES ($1, $2, 'LZZ1', now())`,
		flightID, env.userID)
	require.NoError(t, err)
	_, err = env.ownerPool.Exec(ctx, `
		INSERT INTO app.briefing_snapshot (
			id, flight_id, version_no, trigger, app_version, overall, auto_direction
		) VALUES ($1, $2, 1, 'create', 'test', '{}', '{}')`, snapshotID, flightID)
	require.NoError(t, err)
	insert := func(reason string) error {
		_, execErr := env.appPool.Exec(ctx, `
			INSERT INTO app.not_checked_item (id, snapshot_id, item, reason)
			VALUES (uuidv7(), $1, 'item', $2)`, snapshotID, reason)
		return execErr
	}

	for range 2 {
		require.NoError(t, insert("not_rated"))
		require.NoError(t, insert("missing"))
		assertPGCode(t, insert("other"), "23514")

		// a stored briefing with the newer reason does not block the way back
		_, err = provider.DownTo(ctx, 6)
		require.NoError(t, err)
		assertPGCode(t, insert("not_rated"), "23514")
		_, err = provider.Up(ctx)
		require.NoError(t, err)
	}
}

func TestWeatherOutageMigration_GoesDownWithItsFailedJobs(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)
	flightID := env.createFlight(ctx, t)
	_, err := env.appPool.Exec(ctx, `
		INSERT INTO app.briefing_job
			(id, flight_id, user_id, trigger, state, error_code, finished_at, expires_at, retain_until)
		SELECT uuidv7(), id, user_id, 'refresh', 'failed', 'weather_unavailable', now(), now(), now()
		FROM app.flight WHERE id = $1`, flightID)
	require.NoError(t, err)

	sqlDB := stdlib.OpenDBFromPool(env.ownerPool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.SQLFiles(),
		goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)
	_, err = provider.DownTo(ctx, 9)
	require.NoError(t, err)
	var code string
	require.NoError(t, env.appPool.QueryRow(ctx, `SELECT error_code FROM app.briefing_job`).Scan(&code))
	assert.Equal(t, "internal_error", code)
	_, err = env.appPool.Exec(ctx, `DELETE FROM app.route_waypoint`)
	require.NoError(t, err)
	_, err = provider.Up(ctx)
	require.NoError(t, err)
}

func TestOfficialBriefingLink_ConstraintRefusesDirectWrites(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)
	require.NoError(t, env.queries.EnsureSettingsIfMissing(ctx, env.userID))
	write := func(link string) error {
		_, err := env.appPool.Exec(ctx,
			`UPDATE app.settings SET official_briefing_url = $2 WHERE user_id = $1`, env.userID, link)
		return err
	}
	// two bytes per letter, so the limit counts bytes
	longest := "https://" + strings.Repeat("ä", 1020)

	require.NoError(t, write(longest))
	for _, link := range []string{
		"", "http://briefing.example.test/", "HTTPS://briefing.example.test/", longest + "a",
	} {
		assertPGCode(t, write(link), "23514")
	}
}

func TestFindingValuesMigration_RefusesUnusableNewFindings(t *testing.T) {
	ctx := context.Background()
	env := setupJobTest(ctx, t)
	flightID, snapshotID := env.createFlight(ctx, t), uuid.Must(uuid.NewV7())
	_, err := env.ownerPool.Exec(ctx, `
		INSERT INTO app.briefing_snapshot (
			id, flight_id, version_no, trigger, app_version, overall, auto_direction
		) VALUES ($1, $2, 1, 'create', 'test', '{}', '{}')`, snapshotID, flightID)
	require.NoError(t, err)

	insert := func(kind string, rating, subType *string, excess bool) error {
		_, insertErr := env.appPool.Exec(ctx, `
			INSERT INTO app.finding
				(id, snapshot_id, kind, check_code, note_id, subject, rating, sub_type, exceeds_red, reason)
			VALUES (uuidv7(), $1, $2, 'ceiling', 'note', 'LZZ1', $3, $4, $5, 'reason')`,
			snapshotID, kind, rating, subType, excess)
		return insertErr
	}

	sqlDB := stdlib.OpenDBFromPool(env.ownerPool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.SQLFiles(),
		goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)
	_, err = provider.DownTo(ctx, 7)
	require.NoError(t, err)
	require.NoError(t, insert("check", new("green"), new("judgement"), true))
	_, err = provider.Up(ctx)
	require.NoError(t, err, "stored findings stay unchecked")

	subTypes := []*string{nil, new("incomplete"), new("judgement")}
	allowed := map[string]bool{
		"note// false": true,
	}
	for _, rating := range []string{"green", "red", "unknown"} {
		allowed["check/"+rating+"/ false"] = true
	}
	for _, combination := range []string{
		"check/amber/ false", "check/amber/ true", "check/amber/incomplete false", "check/amber/incomplete true",
		"check/purple/incomplete false", "check/purple/judgement false", "check/purple/judgement true",
	} {
		allowed[combination] = true
	}
	text := func(value *string) string {
		if value == nil {
			return ""
		}
		return *value
	}
	ratings := []*string{nil, new("green"), new("amber"), new("red"), new("purple"), new("unknown")}
	for _, rating := range ratings {
		kind := "check"
		if rating == nil {
			kind = "note"
		}
		for _, subType := range subTypes {
			for _, excess := range []bool{false, true} {
				name := fmt.Sprintf("%s/%s/%s %t", kind, text(rating), text(subType), excess)
				insertErr := insert(kind, rating, subType, excess)
				if allowed[name] {
					require.NoError(t, insertErr, name)
					continue
				}
				var pgErr *pgconn.PgError
				if assert.ErrorAs(t, insertErr, &pgErr, name) {
					assert.Equal(t, "23514", pgErr.Code, name)
				}
			}
		}
	}
}
