package db_test

import (
	"context"
	"io"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

// setupSeedCheckTest returns pools of a migrated database without a seed, with a user whom a load would give pins.
func setupSeedCheckTest(ctx context.Context, t *testing.T) (*pgxpool.Pool, *pgxpool.Pool, string) {
	t.Helper()

	ownerURL, appURL := requireTestDBURLs(t)
	ownerPool := openReachablePool(ctx, t, ownerURL)
	appPool := openReachablePool(ctx, t, appURL)
	resetTestDatabase(ctx, t, ownerPool)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
	_, err := sqlc.New(appPool).UpsertUser(ctx, sqlc.UpsertUserParams{
		ID: uuid.Must(uuid.NewV7()), OidcSub: "sub-seed-check", Email: "check@example.test",
	})
	require.NoError(t, err)

	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)
	return ownerPool, appPool, string(fixtureBytes)
}

// replaceSeed replaces text of a seed document, each of which has to be in it.
func replaceSeed(t *testing.T, document string, oldNew ...string) string {
	t.Helper()

	for i := 0; i < len(oldNew); i += 2 {
		require.Contains(t, document, oldNew[i])
		document = strings.ReplaceAll(document, oldNew[i], oldNew[i+1])
	}
	return document
}

// writtenRows returns every row a load writes, with the transaction which wrote it.
func writtenRows(ctx context.Context, t *testing.T, ownerPool *pgxpool.Pool) []string {
	t.Helper()

	rows, err := ownerPool.Query(ctx, `
		SELECT 'version ' || t.xmin::text || t::text FROM reference.reference_version t
		UNION ALL SELECT 'manifest ' || t.xmin::text || t::text FROM reference.source_manifest t
		UNION ALL SELECT 'aerodrome ' || t.xmin::text || t::text FROM reference.aerodrome t
		UNION ALL SELECT 'runway ' || t.xmin::text || t::text FROM reference.runway t
		UNION ALL SELECT 'station ' || t.xmin::text || t::text FROM reference.station t
		UNION ALL SELECT 'default pin ' || t.xmin::text || t::text FROM reference.default_station_pin t
		UNION ALL SELECT 'user pin ' || t.xmin::text || t::text FROM app.station_pin t
		ORDER BY 1`)
	require.NoError(t, err)
	written, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return written
}

func TestCheckSeed_EmptyDatabase(t *testing.T) {
	ctx := context.Background()
	ownerPool, _, fixture := setupSeedCheckTest(ctx, t)

	check, err := db.CheckSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)

	assert.Nil(t, check.Current)
	require.Len(t, check.Changes, 21)
	assert.Nil(t, check.Manifest)
	assert.True(t, strings.HasSuffix(check.String(), "added manifest: enabled true, mode manual, status ok\n"+
		"added user pins: 6 (users without pins: 1)\n"), check.String())
	for _, change := range check.Changes {
		assert.Equal(t, db.SeedChangeAdded, change.Kind, change.Record)
	}
	assert.True(t, strings.HasPrefix(check.String(), "no seed is loaded\nedition: 261225-dev\n"+
		"valid from: 2026-12-25\nvalid to: 2999-12-31\nadded aerodrome LZZ1\n"), check.String())
	assert.Empty(t, writtenRows(ctx, t, ownerPool))
}

func TestCheckSeed_UnchangedFileHasNoDifference(t *testing.T) {
	ctx := context.Background()
	ownerPool, _, fixture := setupSeedCheckTest(ctx, t)

	// the fields and forms which the fixture does not have
	extended := replaceSeed(t, fixture,
		"        winter_utc: \"07:00-17:00\"\n        interval_min: 60\n",
		`        winter_utc: "07:00-17:00"
        summer_utc: null
        interval_min: 60
        note: ""
        aip_met_office_winter_utc: "07:00-17:00"
        aip_met_office_summer_utc: "06:00-18:00"
        observed_utc: "07:00-17:00"
      taf:
        winter_utc: H24
        summer_utc: "06:00-18:00"
        winter_periods_utc: ["0918", "0615"]
        validity_note: Synthetic validity
        note: Synthetic note
`,
		"    fuel_grades:\n      - AVGAS 100LL\n      - JET A1\n", "    fuel_grades: [JET A1, AVGAS 100LL]\n",
		"    fuel_grades:\n      - AVGAS 100LL\n", "    fuel_grades: []\n",
		"    mag_var_year: 2025\n", "",
		"    note: Regional 24h TAF", "    note: null",
	)

	for _, document := range []string{fixture, extended} {
		resetTestDatabase(ctx, t, ownerPool)
		ownerURL, _ := requireTestDBURLs(t)
		require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
		_, err := db.LoadSeedBytes(ctx, ownerPool, []byte(document), db.SeedOptions{})
		require.NoError(t, err)

		check, err := db.CheckSeedBytes(ctx, ownerPool, []byte(document), db.SeedOptions{})
		require.NoError(t, err)

		assert.Empty(t, check.Changes)
		require.NotNil(t, check.Current)
		assert.Equal(t, check.File, *check.Current)
		assert.Equal(t, "edition: 261225-dev\nvalid from: 2026-12-25\nvalid to: 2999-12-31\n"+
			"no differences in records\nno manifest changes\nno user pins added\n", check.String())
	}
}

func TestCheckSeed_ReportsDifferencesAndWritesNothing(t *testing.T) {
	ctx := context.Background()
	ownerPool, _, fixture := setupSeedCheckTest(ctx, t)
	_, err := db.LoadSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)
	// a load would give this user the default pins again
	_, err = ownerPool.Exec(ctx, `DELETE FROM app.station_pin`)
	require.NoError(t, err)
	before := writtenRows(ctx, t, ownerPool)

	// LZZ3 and the station LZZ8 get new keys, so that the old ones are removed
	changed := replaceSeed(t, fixture,
		"LZZ3", "LZZ4",
		"LZZ8", "LZZ7",
		"name: Alpha Airfield\n    country: ZZ\n    ad_category: SRY",
		"name: Alpha Field\n    country: ZZ\n    ad_category: PRI",
		"length_m: 2400\n    width_m: 45\n    surface: Asphalt\n    displaced_threshold_m: 100",
		"length_m: 2300\n    width_m: 45\n    surface: Asphalt\n    displaced_threshold_m: 100",
		"tora: 950\n      toda: 1010", "tora: 940\n      toda: 1010",
		"winter_utc: \"06:00-20:00\"", "winter_utc: \"06:00-19:00\"",
		"note: Own H24 METAR and 24h TAF", "note: Own reports",
	)
	check, err := db.CheckSeedBytes(ctx, ownerPool, []byte(changed), db.SeedOptions{})
	require.NoError(t, err)

	assert.Equal(t, `edition: 261225-dev
valid from: 2026-12-25
valid to: 2999-12-31
changed aerodrome LZZ1: ad_category, name
removed aerodrome LZZ3
added aerodrome LZZ4
changed runway LZZ1 09 normal: declared_distances_m
changed runway LZZ2 34 normal: length_m
removed runway LZZ3 04 normal
removed runway LZZ3 22 normal
added runway LZZ4 04 normal
added runway LZZ4 22 normal
added station LZZ7
removed station LZZ8
changed station LZZ9: hours
added station pin LZZ1 LZZ7
removed station pin LZZ1 LZZ8
changed station pin LZZ2 LZZ2: note
removed station pin LZZ3 LZZ2
removed station pin LZZ3 LZZ9
added station pin LZZ4 LZZ2
added station pin LZZ4 LZZ9
no manifest changes
added user pins: 6 (users without pins: 1)
`, check.String())
	assert.Equal(t, before, writtenRows(ctx, t, ownerPool))
}

func TestCheckSeed_ChangedEndDateOfACitedEditionWithoutLocks(t *testing.T) {
	ctx := context.Background()
	ownerPool, appPool, fixture := setupSeedCheckTest(ctx, t)
	_, err := db.LoadSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)
	citeCurrentSeed(ctx, t, appPool)
	before := writtenRows(ctx, t, ownerPool)

	// a load holds these locks, a check must not wait for them
	blocker, err := ownerPool.Begin(ctx)
	require.NoError(t, err)
	defer func() {
		_ = blocker.Rollback(ctx)
	}()
	_, err = blocker.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, db.SeedAdvisoryLockKey)
	require.NoError(t, err)
	_, err = blocker.Exec(ctx, `SELECT id FROM reference.reference_version FOR UPDATE`)
	require.NoError(t, err)

	shortened := replaceSeed(t, fixture, `edition_valid_to: "2999-12-31"`, `edition_valid_to: "2999-11-30"`)
	check, err := db.CheckSeedBytes(ctx, ownerPool, []byte(shortened), db.SeedOptions{})
	require.NoError(t, err)

	assert.Equal(t, "edition: 261225-dev\nvalid from: 2026-12-25\nvalid to: 2999-11-30 (current: 2999-12-31)\n"+
		"no differences in records\nno manifest changes\nadded user pins: 6 (users without pins: 1)\n", check.String())
	require.NoError(t, blocker.Rollback(ctx))
	assert.Equal(t, before, writtenRows(ctx, t, ownerPool))
}

func TestCheckSeed_RefusesWhatALoadRefuses(t *testing.T) {
	ctx := context.Background()
	ownerPool, appPool, fixture := setupSeedCheckTest(ctx, t)
	_, err := db.LoadSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)
	citeCurrentSeed(ctx, t, appPool)
	before := writtenRows(ctx, t, ownerPool)

	older := replaceSeed(t, fixture,
		`airac_edition: "261225-dev"`, `airac_edition: "261127-dev"`,
		`edition_valid_from: "2026-12-25"`, `edition_valid_from: "2026-11-27"`,
	)
	tests := []struct {
		name     string
		document string
		want     error
	}{
		{
			name:     "unverified",
			document: replaceSeed(t, fixture, "status: verified\n", "status: draft\n"),
			want:     db.ErrInvalidSeedData,
		},
		{name: "older edition", document: older, want: db.ErrOlderSeedEdition},
		{
			name:     "changed cited edition",
			document: replaceSeed(t, fixture, "name: Alpha Airfield", "name: Alpha Modified"),
			want:     db.ErrSeedEditionImmutable,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, loadErr := db.LoadSeedBytes(ctx, ownerPool, []byte(tc.document), db.SeedOptions{})
			require.ErrorIs(t, loadErr, tc.want)

			_, checkErr := db.CheckSeedBytes(ctx, ownerPool, []byte(tc.document), db.SeedOptions{})
			require.ErrorIs(t, checkErr, tc.want)
			assert.Equal(t, loadErr.Error(), checkErr.Error())
		})
	}

	allowed, err := db.CheckSeedBytes(ctx, ownerPool, []byte(older), db.SeedOptions{AllowOlder: true})
	require.NoError(t, err)
	assert.Empty(t, allowed.Changes)
	require.NotNil(t, allowed.Current)
	assert.Equal(t, "261225-dev", allowed.Current.Edition)
	assert.Equal(t, before, writtenRows(ctx, t, ownerPool))
}

func TestCheckSeed_Errors(t *testing.T) {
	t.Parallel()

	_, err := db.CheckSeedFile(context.Background(), "postgres://unused", " ", db.SeedOptions{})
	require.ErrorIs(t, err, db.ErrEmptySeedFile)

	_, err = db.CheckSeedFile(context.Background(), "", seedFixturePath(), db.SeedOptions{})
	require.ErrorIs(t, err, db.ErrEmptyDatabaseURL)

	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)
	_, err = db.CheckSeedBytes(context.Background(), nil, fixtureBytes, db.SeedOptions{})
	require.ErrorIs(t, err, db.ErrNilPool)
}

func TestCheckSeed_ReportsTheManifestAndUserPinsALoadChanges(t *testing.T) {
	ctx := context.Background()
	ownerPool, appPool, fixture := setupSeedCheckTest(ctx, t)
	_, err := db.LoadSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)
	for _, sub := range []string{"sub-second", "sub-third"} {
		_, err = sqlc.New(appPool).UpsertUser(ctx, sqlc.UpsertUserParams{
			ID: uuid.Must(uuid.NewV7()), OidcSub: sub, Email: sub + "@example.test",
		})
		require.NoError(t, err)
	}
	_, err = ownerPool.Exec(ctx, `UPDATE reference.source_manifest
		SET enabled = false, status = 'failed', mode = 'auto', error = E'broken\nno manifest changes'`)
	require.NoError(t, err)
	before := writtenRows(ctx, t, ownerPool)

	check, err := db.CheckSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)

	assert.Equal(t, `edition: 261225-dev
valid from: 2026-12-25
valid to: 2999-12-31
no differences in records
changed manifest enabled: true (current: false)
changed manifest mode: manual (current: auto)
changed manifest status: ok (current: failed)
changed manifest error: none (current: "broken\nno manifest changes")
added user pins: 12 (users without pins: 2)
`, check.String())
	assert.Equal(t, before, writtenRows(ctx, t, ownerPool))

	// the load does what the check said
	_, err = db.LoadSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)
	after, err := db.CheckSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)
	assert.Contains(t, after.String(), "no manifest changes\nno user pins added\n")
	var pins int
	require.NoError(t, ownerPool.QueryRow(ctx, `SELECT count(*) FROM app.station_pin`).Scan(&pins))
	assert.Equal(t, 6+12, pins)
}

// statementTracer records the statements of a pool.
type statementTracer struct {
	statements []string
}

func (s *statementTracer) TraceQueryStart(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TraceQueryStartData,
) context.Context {
	s.statements = append(s.statements, strings.ToLower(strings.TrimSpace(data.SQL)))
	return ctx
}

func (s *statementTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestCheckSeed_CurrentVersionWithoutValidityDates(t *testing.T) {
	ctx := context.Background()
	ownerPool, _, fixture := setupSeedCheckTest(ctx, t)
	_, err := db.LoadSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)
	_, err = ownerPool.Exec(ctx, `UPDATE reference.reference_version SET valid_from = NULL, valid_to = NULL`)
	require.NoError(t, err)

	check, err := db.CheckSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)

	require.NotNil(t, check.Current)
	assert.Empty(t, check.Current.ValidFrom)
	assert.Empty(t, check.Current.ValidTo)
	assert.Contains(t, check.String(), "valid from: 2026-12-25 (current: none)\nvalid to: 2999-12-31 (current: none)\n")
}

func TestCheckSeed_RunsInAReadOnlyTransaction(t *testing.T) {
	ctx := context.Background()
	ownerPool, _, fixture := setupSeedCheckTest(ctx, t)
	_, err := db.LoadSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)

	ownerURL, _ := requireTestDBURLs(t)
	config, err := pgxpool.ParseConfig(ownerURL)
	require.NoError(t, err)
	tracer := &statementTracer{}
	config.ConnConfig.Tracer = tracer
	traced, err := pgxpool.NewWithConfig(ctx, config)
	require.NoError(t, err)
	t.Cleanup(traced.Close)

	_, err = db.CheckSeedBytes(ctx, traced, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)

	require.Greater(t, len(tracer.statements), 2)
	assert.Equal(t, "begin isolation level repeatable read read only", tracer.statements[0])
	assert.Equal(t, "commit", tracer.statements[len(tracer.statements)-1])
	for _, statement := range tracer.statements[1 : len(tracer.statements)-1] {
		assert.True(t, strings.HasPrefix(statement, "select"), statement)
		assert.NotContains(t, statement, "for update")
		assert.NotContains(t, statement, "advisory")
	}
}

func TestCheckSeed_QuotesValuesWhichCouldForgeLines(t *testing.T) {
	ctx := context.Background()
	ownerPool, _, fixture := setupSeedCheckTest(ctx, t)
	forged := replaceSeed(t, fixture,
		`airac_edition: "261225-dev"`, `airac_edition: "261225\nno differences in records"`,
	)
	forged = strings.Replace(forged, "designator: \"09\"\n    status: open\n    usage: glider_only",
		"designator: \"09\\e[2K\"\n    status: open\n    usage: glider_only", 1)

	check, err := db.CheckSeedBytes(ctx, ownerPool, []byte(forged), db.SeedOptions{})
	require.NoError(t, err)

	report := check.String()
	assert.Contains(t, report, `edition: "261225\nno differences in records"`+"\n")
	assert.Contains(t, report, `added runway LZZ1 "09\x1b[2K" glider_only`+"\n")
	assert.NotContains(t, report, "\nno differences in records")
	assert.NotContains(t, report, "\x1b")
}

func TestCheckSeed_RefusesValuesWhichTheDatabaseDoesNotTake(t *testing.T) {
	t.Parallel()

	fixtureBytes, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)
	fixture := string(fixtureBytes)

	tests := map[string][2]string{
		"nul in a name":       {"name: Alpha Airfield", `name: "Alpha\0"`},
		"nul in the edition":  {`airac_edition: "261225-dev"`, `airac_edition: "261225\0"`},
		"nul in a fuel grade": {"- JET A1", `- "JET\0"`},
		"nul in hours":        {`winter_utc: "07:00-17:00"`, `note: "\0"`},
		"nul in a pin note":   {"note: Regional 24h TAF", `note: "\0"`},
		"elevation":           {"elevation_ft: 820", "elevation_ft: -2147483649"},
		"magnetic year":       {"mag_var_year: 2025", "mag_var_year: 2147483648"},
		"length":              {"length_m: 950", "length_m: 2147483648"},
		"width":               {"width_m: 23", "width_m: 2147483648"},
		"displaced threshold": {"displaced_threshold_m: 50", "displaced_threshold_m: 2147483648"},
		"threshold elevation": {"threshold_elevation_ft: 815", "threshold_elevation_ft: 2147483648"},
		"station elevation":   {"elevation_ft: 1280", "elevation_ft: 2147483648"},
		"taf validity":        {"taf_validity_h: 24", "taf_validity_h: 2147483648"},
		"long edition":        {`"261225-dev"`, `"261225-` + strings.Repeat("x", 64) + `"`},
		"long designator": {
			"designator: \"09\"\n    status: open\n    usage: glider_only",
			`designator: "` + strings.Repeat("9", 65) + "\"\n    status: open\n    usage: glider_only",
		},
		"tora": {"tora: 950", "tora: 2147483648"},
		"toda": {"toda: 1010", "toda: 2147483648"},
		"asda": {"asda: 950", "asda: 2147483648"},
		"lda":  {"lda: 900", "lda: 2147483648"},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.Contains(t, fixture, change[0])
			document := []byte(strings.Replace(fixture, change[0], change[1], 1))

			_, checkErr := db.CheckSeedBytes(context.Background(), nil, document, db.SeedOptions{})
			require.ErrorIs(t, checkErr, db.ErrInvalidSeedData)
			_, loadErr := db.LoadSeedBytes(context.Background(), nil, document, db.SeedOptions{})
			assert.Equal(t, checkErr.Error(), loadErr.Error())
		})
	}
}

func TestCanonicalSeedHash_RefusesBinaryValues(t *testing.T) {
	_, err := db.CanonicalSeedHash([]byte("source: !!binary /w==\n"))

	require.ErrorIs(t, err, db.ErrInvalidSeedData)
	assert.ErrorContains(t, err, "!!binary")
}

func TestCheckSeed_QuotesTheRecordInEncodingErrors(t *testing.T) {
	t.Parallel()

	err := db.EncodeSeedRecordsForTest(math.NaN(), "station LZZ9\n")
	require.ErrorContains(t, err, `failed to marshal "station LZZ9\n": `)

	err = db.EncodeSeedRecordsForTest(1, "station LZZ9\n")
	assert.ErrorContains(t, err, `failed to unmarshal "station LZZ9\n": `)
}
