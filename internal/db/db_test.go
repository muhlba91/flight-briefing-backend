package db_test

import (
	"context"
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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	assert.Equal(t, int64(1), version)
}

func TestLoadSeedFile_Errors(t *testing.T) {
	t.Parallel()

	t.Run("empty file path", func(t *testing.T) {
		t.Parallel()

		_, err := db.LoadSeedFile(context.Background(), "postgres://unused", "   ")
		require.ErrorIs(t, err, db.ErrEmptySeedFile)
	})

	t.Run("missing file", func(t *testing.T) {
		t.Parallel()

		missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
		_, err := db.LoadSeedFile(context.Background(), "postgres://unused", missing)
		require.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("directory passed as file", func(t *testing.T) {
		t.Parallel()

		_, err := db.LoadSeedFile(context.Background(), "postgres://unused", t.TempDir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "directory")
	})

	t.Run("oversized file on disk", func(t *testing.T) {
		t.Parallel()

		oversizedPath := filepath.Join(t.TempDir(), "huge-seed.yaml")
		require.NoError(t, os.WriteFile(oversizedPath, make([]byte, db.MaxSeedBytes+1), 0o600))
		_, err := db.LoadSeedFile(context.Background(), "postgres://unused", oversizedPath)
		require.ErrorIs(t, err, db.ErrSeedTooLarge)
	})

	t.Run("empty database url with valid seed file", func(t *testing.T) {
		t.Parallel()

		_, err := db.LoadSeedFile(context.Background(), "", seedFixturePath())
		require.ErrorIs(t, err, db.ErrEmptyDatabaseURL)
	})
}

func TestLoadSeedBytes_Validation(t *testing.T) {
	t.Parallel()

	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)

	t.Run("synthetic fixture passes validation and requires pool", func(t *testing.T) {
		t.Parallel()

		_, loadErr := db.LoadSeedBytes(context.Background(), nil, fixtureBytes)
		require.ErrorIs(t, loadErr, db.ErrNilPool)
	})

	t.Run("empty document rejected", func(t *testing.T) {
		t.Parallel()

		_, loadErr := db.LoadSeedBytes(context.Background(), nil, nil)
		require.ErrorIs(t, loadErr, db.ErrInvalidSeedData)
	})

	t.Run("oversized document rejected", func(t *testing.T) {
		t.Parallel()

		oversized := []byte(strings.Repeat("a", db.MaxSeedBytes+1))
		_, loadErr := db.LoadSeedBytes(context.Background(), nil, oversized)
		require.ErrorIs(t, loadErr, db.ErrSeedTooLarge)
	})

	t.Run("yaml aliases rejected", func(t *testing.T) {
		t.Parallel()

		withAlias := `
source: seed
origin: seed
airac_edition: "261225-dev"
edition_valid_from: "2026-12-25"
edition_valid_to: "2027-01-20"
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
		_, loadErr := db.LoadSeedBytes(context.Background(), nil, []byte(withAlias))
		require.ErrorIs(t, loadErr, db.ErrSeedYAMLAliasForbidden)
	})

	const (
		validHeader = "source: seed\norigin: seed\nairac_edition: \"261225-dev\"\n" +
			"edition_valid_from: \"2026-12-25\"\nedition_valid_to: \"2027-01-20\"\n"
		validAD = "aerodromes:\n" +
			"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
			"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: 4.0}\n"
		validStation = "stations:\n" +
			"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, reports: [metar]}\n"
	)

	tests := []struct {
		name string
		doc  string
	}{
		{
			name: "wrong source",
			doc: "source: ingest\norigin: seed\nairac_edition: \"261225-dev\"\n" +
				"edition_valid_from: \"2026-12-25\"\nedition_valid_to: \"2027-01-20\"\n" + validAD,
		},
		{
			name: "empty edition",
			doc: "source: seed\norigin: seed\nairac_edition: \"  \"\n" +
				"edition_valid_from: \"2026-12-25\"\nedition_valid_to: \"2027-01-20\"\n" + validAD,
		},
		{
			name: "valid_from after valid_to",
			doc: "source: seed\norigin: seed\nairac_edition: \"261225-dev\"\n" +
				"edition_valid_from: \"2027-02-01\"\nedition_valid_to: \"2027-01-20\"\n" + validAD,
		},
		{
			name: "no aerodromes",
			doc:  validHeader + "aerodromes: []\n",
		},
		{
			name: "aerodrome invalid icao lowercase",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: lzz1, name: Alpha, country: ZZ, ad_category: SRY, lat: 46.5, lon: 10.5, elevation_ft: 800}\n",
		},
		{
			name: "aerodrome invalid category",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: CIV, lat: 46.5, lon: 10.5, elevation_ft: 800}\n",
		},
		{
			name: "aerodrome nan lat",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, lat: .nan, lon: 10.5, elevation_ft: 800}\n",
		},
		{
			name: "aerodrome inf lon",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, lat: 46.5, lon: .inf, elevation_ft: 800}\n",
		},
		{
			name: "aerodrome out of range lat",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, lat: 95.0, lon: 10.5, elevation_ft: 800}\n",
		},
		{
			name: "aerodrome negative inf mag_var_deg",
			doc: validHeader + "aerodromes:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, ad_category: SRY, " +
				"lat: 46.5, lon: 10.5, elevation_ft: 800, mag_var_deg: -.inf}\n",
		},
		{
			name: "station nan in hours",
			doc: validHeader + validAD + "stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, " +
				"elevation_ft: 800, hours: {offset: .nan}}\n",
		},
		{
			name: "station invalid icao",
			doc: validHeader + validAD + "stations:\n" +
				"  - {icao: LZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800}\n",
		},
		{
			name: "station out of range lon",
			doc: validHeader + validAD + "stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: -181.0, elevation_ft: 800}\n",
		},
		{
			name: "station non-positive taf_validity_h",
			doc: validHeader + validAD + "stations:\n" +
				"  - {icao: LZZ1, name: Alpha, country: ZZ, lat: 46.5, lon: 10.5, elevation_ft: 800, taf_validity_h: 0}\n",
		},
		{
			name: "runway references unknown aerodrome",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ9, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n",
		},
		{
			name: "runway heading out of bounds",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 120.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n",
		},
		{
			name: "runway nan true_heading",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: .nan, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n",
		},
		{
			name: "glider_only runway inf true_heading",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: GLD, status: open, usage: glider_only, true_heading: .inf, " +
				"surface: Grass, has_declared_distances: false}\n",
		},
		{
			name: "glider_only runway invalid heading_source",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: GLD, status: open, usage: glider_only, " +
				"heading_source: guessed, surface: Grass, has_declared_distances: false}\n",
		},
		{
			name: "glider_only runway empty surface",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: GLD, status: open, usage: glider_only, " +
				"surface: \" \", has_declared_distances: false}\n",
		},
		{
			name: "runway invalid status enum",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: closed, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n",
		},
		{
			name: "runway invalid usage enum",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: glider, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n",
		},
		{
			name: "normal runway invalid designator 00",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"00\", status: open, usage: normal, true_heading: 4.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n",
		},
		{
			name: "normal runway invalid designator 37",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"37\", status: open, usage: normal, true_heading: 14.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n",
		},
		{
			name: "normal runway invalid designator suffix",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: 09LL, status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n",
		},
		{
			name: "runway negative length_m",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: -100, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n",
		},
		{
			name: "runway negative displaced_threshold_m",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, displaced_threshold_m: -5, " +
				"surface: Asphalt, has_declared_distances: false}\n",
		},
		{
			name: "runway negative declared distance",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true, declared_distances_m: {tora: 900, lda: -1}}\n",
		},
		{
			name: "duplicate runway composite key",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: false}\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 950, width_m: 25, surface: Asphalt, " +
				"has_declared_distances: false}\n",
		},
		{
			name: "inconsistent declared distances",
			doc: validHeader + validAD + "runways:\n" +
				"  - {aerodrome_icao: LZZ1, designator: \"09\", status: open, usage: normal, true_heading: 94.0, " +
				"heading_source: published, length_m: 900, width_m: 23, surface: Asphalt, " +
				"has_declared_distances: true}\n",
		},
		{
			name: "station pin references unknown station",
			doc: validHeader + validAD + "stations: []\n" +
				"station_pins:\n  - {aerodrome_icao: LZZ1, station_icao: LZZ8, role: reference}\n",
		},
		{
			name: "station pin invalid role",
			doc: validHeader + validAD + validStation +
				"station_pins:\n  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: distant_proxy}\n",
		},
		{
			name: "duplicate station pin composite key",
			doc: validHeader + validAD + validStation +
				"station_pins:\n" +
				"  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: own}\n" +
				"  - {aerodrome_icao: LZZ1, station_icao: LZZ1, role: taf}\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, loadErr := db.LoadSeedBytes(context.Background(), nil, []byte(tc.doc))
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

	// verify CopyDefaultStationPinsForUser succeeds with 0 rows when no seed is loaded
	queries := sqlc.New(appPool)
	preSeedUserID := uuid.Must(uuid.NewV7())
	_, err := queries.UpsertUser(ctx, sqlc.UpsertUserParams{
		ID:      preSeedUserID,
		OidcSub: "sub-pre-seed-user",
		Email:   "preseed@example.test",
	})
	require.NoError(t, err)
	require.NoError(t, queries.CopyDefaultStationPinsForUser(ctx, preSeedUserID))
	preSeedPins, err := queries.ListStationPins(ctx, sqlc.ListStationPinsParams{UserID: preSeedUserID})
	require.NoError(t, err)
	assert.Empty(t, preSeedPins)

	// load synthetic seed fixture
	summary, err := db.LoadSeedFile(ctx, ownerURL, seedFixturePath())
	require.NoError(t, err)
	assert.Equal(t, db.SeedSummary{
		Edition:     "261225-dev",
		ValidFrom:   "2026-12-25",
		ValidTo:     "2027-01-20",
		Aerodromes:  3,
		Runways:     8,
		Stations:    4,
		DefaultPins: 6,
	}, summary)

	counts, err := queries.CountCurrentSeedRows(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(3), counts.AerodromeCount)
	assert.Equal(t, int64(8), counts.RunwayCount)
	assert.Equal(t, int64(4), counts.StationCount)
	assert.Equal(t, int64(6), counts.DefaultPinCount)

	var appPinCount int64
	require.NoError(t, appPool.QueryRow(ctx, `SELECT count(*) FROM app.station_pin`).Scan(&appPinCount))
	assert.Zero(t, appPinCount, "seed loader must not insert rows into app.station_pin")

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
	assert.Equal(t, "261225-dev", *manifest.Edition)
	require.NotNil(t, manifest.ValidFrom)
	require.NotNil(t, manifest.ValidTo)
	assert.Equal(t, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC), manifest.ValidFrom.UTC())
	assert.Equal(t, time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC), manifest.ValidTo.UTC())

	// re-running same edition with extended valid_to updates valid_to idempotently without duplicating rows
	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)
	extendedYAML := strings.Replace(
		string(fixtureBytes),
		`edition_valid_to: "2027-01-20"`,
		`edition_valid_to: "2027-02-28"`,
		1,
	)
	extSummary, err := db.LoadSeedBytes(ctx, ownerPool, []byte(extendedYAML))
	require.NoError(t, err)
	assert.Equal(t, "2027-02-28", extSummary.ValidTo)

	manifestExt, err := queries.GetSourceManifestWithVersion(ctx, "seed")
	require.NoError(t, err)
	assert.Equal(t, manifest.CurrentVersionID, manifestExt.CurrentVersionID)
	require.NotNil(t, manifestExt.ValidTo)
	assert.Equal(t, time.Date(2027, 2, 28, 0, 0, 0, 0, time.UTC), manifestExt.ValidTo.UTC())

	countsExt, err := queries.CountCurrentSeedRows(ctx)
	require.NoError(t, err)
	assert.Equal(t, counts, countsExt)

	var versionCount int64
	require.NoError(t, ownerPool.QueryRow(ctx, `SELECT count(*) FROM reference.reference_version`).Scan(&versionCount))
	assert.Equal(t, int64(1), versionCount)

	// loading a newer edition switches source_manifest.current_version_id while preserving the previous version
	nextEditionYAML := strings.NewReplacer(
		`airac_edition: "261225-dev"`, `airac_edition: "270121-dev"`,
		`edition_valid_from: "2026-12-25"`, `edition_valid_from: "2027-01-21"`,
		`edition_valid_to: "2027-01-20"`, `edition_valid_to: "2027-02-17"`,
	).Replace(string(fixtureBytes))
	nextSummary, err := db.LoadSeedBytes(ctx, ownerPool, []byte(nextEditionYAML))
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

	// same-edition reload updates aerodrome, runway, station and pin attributes, then prunes removed rows (down to 0)
	updatedYAML := `
source: seed
origin: seed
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
	updatedSummary, err := db.LoadSeedBytes(ctx, ownerPool, []byte(updatedYAML))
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

	countsUpdated, err := queries.CountCurrentSeedRows(ctx)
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

	// prune stations and default pins down to 0 on same-edition reload
	emptyChildYAML := `
source: seed
origin: seed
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
runways: []
stations: []
station_pins: []
`
	emptySummary, err := db.LoadSeedBytes(ctx, ownerPool, []byte(emptyChildYAML))
	require.NoError(t, err)
	assert.Equal(t, 0, emptySummary.Runways)
	assert.Equal(t, 0, emptySummary.Stations)
	assert.Equal(t, 0, emptySummary.DefaultPins)

	countsPruned, err := queries.CountCurrentSeedRows(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), countsPruned.AerodromeCount)
	assert.Equal(t, int64(0), countsPruned.RunwayCount)
	assert.Equal(t, int64(0), countsPruned.StationCount)
	assert.Equal(t, int64(0), countsPruned.DefaultPinCount)

	// previous edition child rows remain untouched even after pruning the newer edition
	require.NoError(t, ownerPool.QueryRow(
		ctx,
		`SELECT count(*) FROM reference.aerodrome WHERE version_id = $1`,
		manifest.CurrentVersionID,
	).Scan(&prevAD))
	assert.Equal(t, int64(3), prevAD)
}

func TestAppRole_GrantsTriggersDeleteGuardAndSoftDelete(t *testing.T) {
	ownerURL, appURL := requireTestDBURLs(t)
	ctx := context.Background()

	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
	_, err := db.LoadSeedFile(ctx, ownerURL, seedFixturePath())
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

	// app role cannot delete from app_user, settings or session (blocks FK-cascade wipe into append-only history)
	_, err = appPool.Exec(ctx, `DELETE FROM app.app_user WHERE id = $1`, userID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `DELETE FROM app.settings WHERE user_id = $1`, userID)
	assertPGCode(t, err, "42501")
	_, err = appPool.Exec(ctx, `DELETE FROM app.session WHERE user_id = $1`, userID)
	assertPGCode(t, err, "42501")

	// settings CHECK constraints reject out-of-range ETD windows
	_, err = appPool.Exec(ctx, `UPDATE app.settings SET etd_before_min_default = 1441 WHERE user_id = $1`, userID)
	assertPGCode(t, err, "23514")
	_, err = appPool.Exec(ctx, `UPDATE app.settings SET etd_after_min_default = -1 WHERE user_id = $1`, userID)
	assertPGCode(t, err, "23514")

	require.NoError(t, queries.CopyDefaultStationPinsForUser(ctx, userID))
	pins, err := queries.ListStationPins(ctx, sqlc.ListStationPinsParams{UserID: userID})
	require.NoError(t, err)
	assert.Len(t, pins, 6)
	assert.Equal(t, uuid.Version(7), pins[0].ID.Version(), "CopyDefaultStationPinsForUser must generate UUIDv7")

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

	// DELETE without app.delete_reason must fail with P0001
	_, err = appPool.Exec(ctx, `DELETE FROM app.briefing_snapshot WHERE id = $1`, snapshot1.snapshotID)
	assertPGCode(t, err, "P0001")

	// DELETE with SetDeleteReason("flight_delete") succeeds
	err = db.WithTx(ctx, appPool, func(txCtx context.Context, tx pgx.Tx) error {
		tq := sqlc.New(tx)
		if setErr := tq.SetDeleteReason(txCtx, "flight_delete"); setErr != nil {
			return setErr
		}
		affected, delErr := tq.DeleteBriefingSnapshotByID(txCtx, sqlc.DeleteBriefingSnapshotByIDParams{
			ID: snapshot1.snapshotID, UserID: userID,
		})
		if delErr != nil {
			return delErr
		}
		assert.Equal(t, int64(1), affected)
		return nil
	})
	require.NoError(t, err)

	// DELETE with SetDeleteReason("retention") succeeds
	err = db.WithTx(ctx, appPool, func(txCtx context.Context, tx pgx.Tx) error {
		tq := sqlc.New(tx)
		if setErr := tq.SetDeleteReason(txCtx, "retention"); setErr != nil {
			return setErr
		}
		affected, delErr := tq.DeleteBriefingSnapshotByID(txCtx, sqlc.DeleteBriefingSnapshotByIDParams{
			ID: snapshot2.snapshotID, UserID: userID,
		})
		if delErr != nil {
			return delErr
		}
		assert.Equal(t, int64(1), affected)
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

	incDeleted, err := queries.GetRegistrationByIDIncludingDeleted(ctx, sqlc.GetRegistrationByIDIncludingDeletedParams{
		ID: regID, UserID: userID,
	})
	require.NoError(t, err)
	assert.Equal(t, "OE-DB1", incDeleted.Registration)
	assert.NotNil(t, incDeleted.DeletedAt)
	assert.NotNil(t, incDeleted.TypeDeletedAt)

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
	_, err = queries.CreateFinding(ctx, sqlc.CreateFindingParams{
		ID: ids.findingID, SnapshotID: ids.snapshotID, Kind: "check",
		CheckCode: &checkCode, Subject: "LZZ1", Rating: "green",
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
