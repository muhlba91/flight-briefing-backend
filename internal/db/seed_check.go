package db

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// SeedChangeAdded marks a record which only the file has.
	SeedChangeAdded = "added"
	// SeedChangeRemoved marks a record which only the current seed has.
	SeedChangeRemoved = "removed"
	// SeedChangeChanged marks a record whose fields differ.
	SeedChangeChanged = "changed"
)

// SeedValidity is the edition and the inclusive validity dates, in YYYY-MM-DD format, of a reference seed.
type SeedValidity struct {
	// Edition is the AIRAC edition identifier.
	Edition string
	// ValidFrom is the validity start date, empty if the database has none.
	ValidFrom string
	// ValidTo is the validity end date, empty if the database has none.
	ValidTo string
}

// SeedManifest is the state of the seed in the source manifest.
type SeedManifest struct {
	// Enabled is false if the seed is switched off.
	Enabled bool
	// Mode is how the source is updated.
	Mode string
	// Status is the outcome of the last update.
	Status string
	// Error is the message of a failed update, nil without one.
	Error *string
}

// SeedChange is one difference between the current reference seed and a file.
type SeedChange struct {
	// Kind is SeedChangeAdded, SeedChangeRemoved or SeedChangeChanged.
	Kind string
	// Record is the type and the natural key of the record.
	Record string
	// Fields are the names of the fields which differ in a changed record.
	Fields []string
}

// SeedCheck describes what a load of a reference seed file would change.
type SeedCheck struct {
	// File is the edition of the file.
	File SeedValidity
	// Current is the edition in use, nil if no seed is loaded.
	Current *SeedValidity
	// Changes are the differences of the aerodromes, runways, stations and default station pins.
	Changes []SeedChange
	// Manifest is the source manifest entry in use, nil if there is none.
	Manifest *SeedManifest
	// UsersWithoutPins is the number of users who have no station pins.
	UsersWithoutPins int
	// UserPins is the number of station pins a load adds for these users.
	UserPins int
}

// String returns the check as plain text lines.
func (c SeedCheck) String() string {
	var out strings.Builder
	current := SeedValidity{}
	if c.Current == nil {
		out.WriteString("no seed is loaded\n")
	} else {
		current = *c.Current
	}
	line := func(label string, file string, loaded string) {
		fmt.Fprintf(&out, "%s: %s", label, seedText(file))
		if c.Current != nil && loaded != file {
			fmt.Fprintf(&out, " (current: %s)", cmp.Or(seedText(loaded), "none"))
		}
		out.WriteString("\n")
	}
	line("edition", c.File.Edition, current.Edition)
	line("valid from", c.File.ValidFrom, current.ValidFrom)
	line("valid to", c.File.ValidTo, current.ValidTo)

	if len(c.Changes) == 0 {
		out.WriteString("no differences in records\n")
	}
	for _, change := range c.Changes {
		fmt.Fprintf(&out, "%s %s", change.Kind, change.Record)
		if len(change.Fields) > 0 {
			fmt.Fprintf(&out, ": %s", strings.Join(change.Fields, ", "))
		}
		out.WriteString("\n")
	}
	c.writeManifest(&out)
	if c.UserPins == 0 {
		out.WriteString("no user pins added\n")
	} else {
		fmt.Fprintf(&out, "added user pins: %d (users without pins: %d)\n", c.UserPins, c.UsersWithoutPins)
	}
	return out.String()
}

// writeManifest writes what a load changes in the source manifest, see upsertSeedManifest.
func (c SeedCheck) writeManifest(out *strings.Builder) {
	loaded := c.Manifest
	if loaded == nil {
		fmt.Fprintf(out, "added manifest: enabled true, mode %s, status %s\n", seedManifestMode, seedManifestStatus)
		return
	}
	var lines []string
	if !loaded.Enabled {
		lines = append(lines, "enabled: true (current: false)")
	}
	if loaded.Mode != seedManifestMode {
		lines = append(lines, fmt.Sprintf("mode: %s (current: %s)", seedManifestMode, seedText(loaded.Mode)))
	}
	if loaded.Status != seedManifestStatus {
		lines = append(lines, fmt.Sprintf("status: %s (current: %s)", seedManifestStatus, seedText(loaded.Status)))
	}
	if loaded.Error != nil {
		lines = append(lines, fmt.Sprintf("error: none (current: %s)", seedText(*loaded.Error)))
	}
	if len(lines) == 0 {
		out.WriteString("no manifest changes\n")
	}
	for _, line := range lines {
		fmt.Fprintf(out, "changed manifest %s\n", line)
	}
}

// seedText returns a value of the file or the database for the report. A value which could forge or hide lines of
// it is quoted, as is one which starts like a quoted value, so that different values never look the same.
func seedText(value string) string {
	unprintable := func(r rune) bool { return !unicode.IsPrint(r) }
	if strings.HasPrefix(value, `"`) || !utf8.ValidString(value) || strings.ContainsFunc(value, unprintable) {
		return strconv.Quote(value)
	}
	return value
}

// CheckSeedFile reads and validates a reference seed YAML file, opens an owner pool for databaseURL and reports what
// a load would change. It writes nothing and refuses what a load refuses.
// ctx: The context for reading the file and PostgreSQL.
// databaseURL: The PostgreSQL owner connection URL.
// filePath: The filesystem path to the reference seed YAML file.
// opts: Optional seed loading behavior.
func CheckSeedFile(ctx context.Context, databaseURL string, filePath string, opts SeedOptions) (SeedCheck, error) {
	raw, err := readSeedFile(filePath)
	if err != nil {
		return SeedCheck{}, err
	}

	doc, validFrom, validTo, err := parseAndValidateSeed(raw)
	if err != nil {
		return SeedCheck{}, err
	}

	pool, err := openSeedPool(ctx, databaseURL)
	if err != nil {
		return SeedCheck{}, err
	}
	defer pool.Close()

	return checkValidatedSeed(ctx, pool, doc, validFrom, validTo, opts)
}

// CheckSeedBytes parses and validates a reference seed YAML payload and reports what a load would change. It writes
// nothing and refuses what a load refuses.
// ctx: The context for the database transaction.
// pool: The PostgreSQL owner connection pool.
// rawYAML: The UTF-8 encoded reference seed YAML bytes.
// opts: Optional seed loading behavior.
func CheckSeedBytes(ctx context.Context, pool *pgxpool.Pool, rawYAML []byte, opts SeedOptions) (SeedCheck, error) {
	doc, validFrom, validTo, err := parseAndValidateSeed(rawYAML)
	if err != nil {
		return SeedCheck{}, err
	}
	return checkValidatedSeed(ctx, pool, doc, validFrom, validTo, opts)
}

func checkValidatedSeed(
	ctx context.Context,
	pool *pgxpool.Pool,
	doc *seedDocument,
	validFrom time.Time,
	validTo time.Time,
	opts SeedOptions,
) (SeedCheck, error) {
	if pool == nil {
		return SeedCheck{}, ErrNilPool
	}

	contentHash, err := canonicalSeedContentHash(doc, validFrom)
	if err != nil {
		return SeedCheck{}, err
	}

	check := SeedCheck{File: SeedValidity{
		Edition:   doc.AiracEdition,
		ValidFrom: validFrom.Format(time.DateOnly),
		ValidTo:   validTo.Format(time.DateOnly),
	}}
	// no advisory and no row lock: the transaction sees one state and never delays a load or a briefing
	err = WithReadTx(ctx, pool, func(txCtx context.Context, tx pgx.Tx) error {
		if orderErr := checkSeedEditionOrder(txCtx, tx, doc, validFrom, opts); orderErr != nil {
			return orderErr
		}
		if _, _, checkErr := checkExistingSeedVersion(txCtx, tx, doc, contentHash, false); checkErr != nil {
			return checkErr
		}

		current, loaded, readErr := readCurrentSeed(txCtx, tx)
		if readErr != nil {
			return readErr
		}
		check.Current = current
		if check.Manifest, readErr = readSeedManifest(txCtx, tx); readErr != nil {
			return readErr
		}
		if check.UsersWithoutPins, readErr = countUsersWithoutPins(txCtx, tx); readErr != nil {
			return readErr
		}
		// the backfill of a load gives each of them the pins of the file
		check.UserPins = check.UsersWithoutPins * len(doc.StationPins)

		var diffErr error
		check.Changes, diffErr = diffSeed(loaded, canonicalSeedPayload{
			Aerodromes:  canonicalSeedAerodromes(doc.Aerodromes),
			Runways:     canonicalSeedRunways(doc.Runways),
			Stations:    canonicalSeedStations(doc.Stations),
			StationPins: canonicalSeedStationPins(doc.StationPins),
		})
		return diffErr
	})
	if err != nil {
		return SeedCheck{}, err
	}
	return check, nil
}

func readSeedManifest(ctx context.Context, tx pgx.Tx) (*SeedManifest, error) {
	var m SeedManifest
	err := tx.QueryRow(
		ctx,
		`SELECT enabled, mode, status, error FROM reference.source_manifest WHERE source = $1`,
		seedSource,
	).Scan(&m.Enabled, &m.Mode, &m.Status, &m.Error)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no entry is not a failure
	}
	if err != nil {
		return nil, fmt.Errorf("failed to query seed source manifest: %w", err)
	}
	return &m, nil
}

// countUsersWithoutPins counts the users of backfillDefaultStationPins.
func countUsersWithoutPins(ctx context.Context, tx pgx.Tx) (int, error) {
	var users int
	err := tx.QueryRow(
		ctx,
		`SELECT count(*)
		 FROM app.app_user u
		 WHERE NOT EXISTS (SELECT 1 FROM app.station_pin sp WHERE sp.user_id = u.id)`,
	).Scan(&users)
	if err != nil {
		return 0, fmt.Errorf("failed to count users without station pins: %w", err)
	}
	return users, nil
}

// readCurrentSeed returns the seed in use in the canonical form of the loader, nil and empty if none is loaded.
func readCurrentSeed(ctx context.Context, tx pgx.Tx) (*SeedValidity, canonicalSeedPayload, error) {
	var versionID uuid.UUID
	var edition string
	var validFrom, validTo *time.Time
	err := tx.QueryRow(
		ctx,
		`SELECT rv.id, rv.edition, rv.valid_from, rv.valid_to
		 FROM reference.source_manifest m
		 JOIN reference.reference_version rv ON rv.id = m.current_version_id
		 WHERE m.source = $1`,
		seedSource,
	).Scan(&versionID, &edition, &validFrom, &validTo)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, canonicalSeedPayload{}, nil
	}
	if err != nil {
		return nil, canonicalSeedPayload{}, fmt.Errorf("failed to query current seed version: %w", err)
	}

	aerodromes, err := querySeedRecords(ctx, tx, versionID,
		`SELECT icao, name, country, ad_category, lat, lon, elevation_ft, mag_var_deg, mag_var_year,
			primary_freq_mhz, primary_ats_callsign, ats_remarks, fuel_grades, chart_ref, own_metar, own_taf
		 FROM reference.aerodrome
		 WHERE version_id = $1`,
		func(row pgx.CollectableRow) (seedAerodrome, error) {
			var a seedAerodrome
			scanErr := row.Scan(&a.ICAO, &a.Name, &a.Country, &a.AdCategory, &a.Lat, &a.Lon, &a.ElevationFt,
				&a.MagVarDeg, &a.MagVarYear, &a.PrimaryFreqMHz, &a.PrimaryATSCallsign, &a.ATSRemarks,
				&a.FuelGrades, &a.ChartRef, &a.OwnMETAR, &a.OwnTAF)
			return a, scanErr
		})
	if err != nil {
		return nil, canonicalSeedPayload{}, fmt.Errorf("failed to read current aerodromes: %w", err)
	}

	runways, err := querySeedRecords(ctx, tx, versionID,
		`SELECT a.icao, r.designator, r.status, r.usage, r.true_heading, r.heading_source, r.length_m, r.width_m,
			r.surface, r.displaced_threshold_m, r.threshold_elevation_ft, r.has_declared_distances,
			r.declared_distances_m, r.remarks
		 FROM reference.runway r
		 JOIN reference.aerodrome a ON a.id = r.aerodrome_id
		 WHERE a.version_id = $1`,
		func(row pgx.CollectableRow) (seedRunway, error) {
			var r seedRunway
			scanErr := row.Scan(&r.AerodromeICAO, &r.Designator, &r.Status, &r.Usage, &r.TrueHeading,
				&r.HeadingSource, &r.LengthM, &r.WidthM, &r.Surface, &r.DisplacedThresholdM,
				&r.ThresholdElevationFt, &r.HasDeclaredDistances, &r.DeclaredDistancesM, &r.Remarks)
			return r, scanErr
		})
	if err != nil {
		return nil, canonicalSeedPayload{}, fmt.Errorf("failed to read current runways: %w", err)
	}

	// hours are stored in their canonical form, which the YAML type cannot take back
	hours := map[string]map[string]any{}
	stations, err := querySeedRecords(ctx, tx, versionID,
		`SELECT icao, name, country, lat, lon, elevation_ft, reports, hours, taf_validity_h
		 FROM reference.station
		 WHERE version_id = $1`,
		func(row pgx.CollectableRow) (seedStation, error) {
			var s seedStation
			var h map[string]any
			scanErr := row.Scan(&s.ICAO, &s.Name, &s.Country, &s.Lat, &s.Lon, &s.ElevationFt, &s.Reports,
				&h, &s.TAFValidityH)
			hours[s.ICAO] = h
			return s, scanErr
		})
	if err != nil {
		return nil, canonicalSeedPayload{}, fmt.Errorf("failed to read current stations: %w", err)
	}

	pins, err := querySeedRecords(ctx, tx, versionID,
		`SELECT aerodrome_icao, station_icao, role, note
		 FROM reference.default_station_pin
		 WHERE version_id = $1`,
		func(row pgx.CollectableRow) (seedStationPin, error) {
			var p seedStationPin
			scanErr := row.Scan(&p.AerodromeICAO, &p.StationICAO, &p.Role, &p.Note)
			return p, scanErr
		})
	if err != nil {
		return nil, canonicalSeedPayload{}, fmt.Errorf("failed to read current default station pins: %w", err)
	}

	payload := canonicalSeedPayload{
		Aerodromes:  canonicalSeedAerodromes(aerodromes),
		Runways:     canonicalSeedRunways(runways),
		Stations:    canonicalSeedStations(stations),
		StationPins: canonicalSeedStationPins(pins),
	}
	for i := range payload.Stations {
		payload.Stations[i].Hours = hours[payload.Stations[i].ICAO]
	}
	return &SeedValidity{
		Edition:   edition,
		ValidFrom: seedDate(validFrom),
		ValidTo:   seedDate(validTo),
	}, payload, nil
}

// seedDate formats a nullable date column, empty without a value.
func seedDate(date *time.Time) string {
	if date == nil {
		return ""
	}
	return date.Format(time.DateOnly)
}

func querySeedRecords[T any](
	ctx context.Context,
	tx pgx.Tx,
	versionID uuid.UUID,
	query string,
	scan pgx.RowToFunc[T],
) ([]T, error) {
	rows, err := tx.Query(ctx, query, versionID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scan)
}

func diffSeed(current canonicalSeedPayload, file canonicalSeedPayload) ([]SeedChange, error) {
	aerodromes, err := diffSeedRecords(current.Aerodromes, file.Aerodromes, func(a canonicalSeedAerodrome) string {
		return "aerodrome " + a.ICAO
	})
	if err != nil {
		return nil, err
	}
	runways, err := diffSeedRecords(current.Runways, file.Runways, func(r canonicalSeedRunway) string {
		return "runway " + r.AerodromeICAO + " " + seedText(r.Designator) + " " + r.Usage
	})
	if err != nil {
		return nil, err
	}
	stations, err := diffSeedRecords(current.Stations, file.Stations, func(s canonicalSeedStation) string {
		return "station " + s.ICAO
	})
	if err != nil {
		return nil, err
	}
	pins, err := diffSeedRecords(current.StationPins, file.StationPins, func(p canonicalSeedStationPin) string {
		return "station pin " + p.AerodromeICAO + " " + p.StationICAO
	})
	if err != nil {
		return nil, err
	}
	return slices.Concat(aerodromes, runways, stations, pins), nil
}

// diffSeedRecords compares the records of one type by their natural key, ordered by it.
func diffSeedRecords[T any](current []T, file []T, key func(T) string) ([]SeedChange, error) {
	loaded, err := encodeSeedRecords(current, key)
	if err != nil {
		return nil, err
	}
	incoming, err := encodeSeedRecords(file, key)
	if err != nil {
		return nil, err
	}

	all := maps.Clone(loaded)
	maps.Copy(all, incoming)

	var changes []SeedChange
	for _, record := range slices.Sorted(maps.Keys(all)) {
		before, wasLoaded := loaded[record]
		after, inFile := incoming[record]
		switch {
		case !wasLoaded:
			changes = append(changes, SeedChange{Kind: SeedChangeAdded, Record: record})
		case !inFile:
			changes = append(changes, SeedChange{Kind: SeedChangeRemoved, Record: record})
		default:
			var fields []string
			// both come from the same type, so that they have the same field names
			for _, field := range slices.Sorted(maps.Keys(after)) {
				if !bytes.Equal(before[field], after[field]) {
					fields = append(fields, field)
				}
			}
			if len(fields) > 0 {
				changes = append(changes, SeedChange{Kind: SeedChangeChanged, Record: record, Fields: fields})
			}
		}
	}
	return changes, nil
}

func encodeSeedRecords[T any](records []T, key func(T) string) (map[string]map[string]json.RawMessage, error) {
	encoded := make(map[string]map[string]json.RawMessage, len(records))
	for _, record := range records {
		raw, err := json.Marshal(record)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal %q: %w", key(record), err)
		}
		var fields map[string]json.RawMessage
		if err = json.Unmarshal(raw, &fields); err != nil {
			return nil, fmt.Errorf("failed to unmarshal %q: %w", key(record), err)
		}
		encoded[key(record)] = fields
	}
	return encoded, nil
}
