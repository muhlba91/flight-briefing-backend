package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"
)

const (
	// MaxSeedBytes is the maximum permitted size of a reference seed YAML file (4 MiB).
	MaxSeedBytes = 4 << 20

	seedSource             = "seed"
	seedAdvisoryLockKey    = int64(0x6662736565640001)
	maxSeedYAMLDepth       = 32
	maxSeedYAMLNodes       = 100000
	defaultMagVarDeg       = 5.0
	designatorHeadingScale = 10.0
	minLatDeg              = -90.0
	maxLatDeg              = 90.0
	minLonDeg              = -180.0
	maxLonDeg              = 180.0
	minHeadingDeg          = 0.0
	fullCircleDeg          = 360.0
	halfCircleDeg          = 180.0
	maxHeadingDeltaDeg     = 7.0
	maxEstimatedEpsilonDeg = 0.01
	icaoLength             = 4
	minRunwayDesigLen      = 2
	maxRunwayDesigLen      = 3
	minRunwayNumber        = 1
	maxRunwayNumber        = 36
	decimalBase            = 10
	runwayUsageNormal      = "normal"
	runwayUsageGliderOnly  = "glider_only"
	headingSourceEstimated = "estimated"
)

// SeedOptions configures optional behavior when loading a reference seed.
type SeedOptions struct {
	// AllowOlder permits loading a seed whose valid-from date is earlier than the current edition.
	AllowOlder bool
}

// SeedSummary describes the result of loading a reference seed document.
type SeedSummary struct {
	// Edition is the AIRAC edition identifier of the loaded seed.
	Edition string
	// ValidFrom is the inclusive validity start date in YYYY-MM-DD format.
	ValidFrom string
	// ValidTo is the inclusive validity end date in YYYY-MM-DD format.
	ValidTo string
	// Aerodromes is the number of aerodromes loaded.
	Aerodromes int
	// Runways is the number of runways loaded.
	Runways int
	// Stations is the number of weather stations loaded.
	Stations int
	// DefaultPins is the number of default station pins loaded.
	DefaultPins int
}

type seedDocument struct {
	Source           string           `yaml:"source"`
	Origin           string           `yaml:"origin"`
	Status           any              `yaml:"status"`
	VerifiedByOwner  any              `yaml:"verified_by_owner"`
	AiracEdition     string           `yaml:"airac_edition"`
	EditionValidFrom string           `yaml:"edition_valid_from"`
	EditionValidTo   string           `yaml:"edition_valid_to"`
	EditionNote      any              `yaml:"edition_note"`
	GeneratedAt      any              `yaml:"generated_at"`
	Sources          any              `yaml:"sources"`
	Aerodromes       []seedAerodrome  `yaml:"aerodromes"`
	Runways          []seedRunway     `yaml:"runways"`
	Stations         []seedStation    `yaml:"stations"`
	StationPins      []seedStationPin `yaml:"station_pins"`
}

type seedAerodrome struct {
	ICAO                  string   `yaml:"icao"`
	Name                  string   `yaml:"name"`
	Country               string   `yaml:"country"`
	AdCategory            string   `yaml:"ad_category"`
	ARPDMS                any      `yaml:"arp_dms"`
	Lat                   *float64 `yaml:"lat"`
	Lon                   *float64 `yaml:"lon"`
	ElevationFt           *int     `yaml:"elevation_ft"`
	ElevationM            any      `yaml:"elevation_m"`
	MagVarDeg             *float64 `yaml:"mag_var_deg"`
	MagVarYear            *int     `yaml:"mag_var_year"`
	MagVarAnnualChangeDeg any      `yaml:"mag_var_annual_change_deg"`
	AD2EffectiveDate      any      `yaml:"ad2_effective_date"`
	AD2Amdt               any      `yaml:"ad2_amdt"`
	AiracEdition          any      `yaml:"airac_edition"`
	PrimaryFreqMHz        *string  `yaml:"primary_freq_mhz"`
	PrimaryATSCallsign    *string  `yaml:"primary_ats_callsign"`
	ATSRemarks            *string  `yaml:"ats_remarks"`
	AD2Pages              any      `yaml:"ad2_pages"`
	FuelGrades            []string `yaml:"fuel_grades"`
	ChartRef              *string  `yaml:"chart_ref"`
	OwnMETAR              bool     `yaml:"own_metar"`
	OwnTAF                bool     `yaml:"own_taf"`
}

type seedDeclaredDistances struct {
	TORA *int `json:"tora" yaml:"tora"`
	TODA *int `json:"toda" yaml:"toda"`
	ASDA *int `json:"asda" yaml:"asda"`
	LDA  *int `json:"lda"  yaml:"lda"`
}

type seedRunway struct {
	AerodromeICAO         string                 `yaml:"aerodrome_icao"`
	Designator            string                 `yaml:"designator"`
	Status                string                 `yaml:"status"`
	Usage                 string                 `yaml:"usage"`
	TrueHeading           *float64               `yaml:"true_heading"`
	HeadingSource         *string                `yaml:"heading_source"`
	HeadingUncertaintyDeg any                    `yaml:"heading_uncertainty_deg"`
	ChartMagBrgDeg        any                    `yaml:"chart_mag_brg_deg"`
	TrueBrgPublished      any                    `yaml:"true_brg_published"`
	LengthM               *int                   `yaml:"length_m"`
	WidthM                *int                   `yaml:"width_m"`
	Surface               string                 `yaml:"surface"`
	DisplacedThresholdM   *int                   `yaml:"displaced_threshold_m"`
	HasDeclaredDistances  bool                   `yaml:"has_declared_distances"`
	DeclaredDistancesM    *seedDeclaredDistances `yaml:"declared_distances_m"`
	ThresholdElevationFt  *int                   `yaml:"threshold_elevation_ft"`
	ThresholdElevationM   any                    `yaml:"threshold_elevation_m"`
	AD212EffectiveDate    any                    `yaml:"ad2_12_effective_date"`
	Remarks               *string                `yaml:"remarks"`
}

type seedStation struct {
	ICAO         string         `yaml:"icao"`
	Name         string         `yaml:"name"`
	Country      string         `yaml:"country"`
	Lat          *float64       `yaml:"lat"`
	Lon          *float64       `yaml:"lon"`
	ElevationFt  *int           `yaml:"elevation_ft"`
	Reports      []string       `yaml:"reports"`
	Hours        map[string]any `yaml:"hours"`
	TAFValidityH *int           `yaml:"taf_validity_h"`
	StatusNotes  any            `yaml:"status_notes"`
}

type seedStationPin struct {
	AerodromeICAO string  `yaml:"aerodrome_icao"`
	StationICAO   string  `yaml:"station_icao"`
	Role          string  `yaml:"role"`
	D024Category  any     `yaml:"d024_category"`
	Proposed      any     `yaml:"proposed"`
	DistanceNM    any     `yaml:"distance_nm"`
	BearingDeg    any     `yaml:"bearing_deg"`
	ElevDiffFt    any     `yaml:"elev_diff_ft"`
	Note          *string `yaml:"note"`
}

type seedRunwayKey struct {
	aerodromeICAO string
	designator    string
	usage         string
}

type seedStationPinKey struct {
	aerodromeICAO string
	stationICAO   string
}

// LoadSeedFile reads and validates a reference seed YAML file, opens an owner pool for databaseURL and loads the seed
// atomically.
// ctx: The context for reading the file and writing to PostgreSQL.
// databaseURL: The PostgreSQL owner connection URL.
// filePath: The filesystem path to the reference seed YAML file.
// opts: Optional seed loading behavior.
func LoadSeedFile(ctx context.Context, databaseURL string, filePath string, opts SeedOptions) (SeedSummary, error) {
	cleaned := strings.TrimSpace(filePath)
	if cleaned == "" {
		return SeedSummary{}, ErrEmptySeedFile
	}

	raw, err := readSeedFileBounded(filepath.Clean(cleaned))
	if err != nil {
		return SeedSummary{}, err
	}

	doc, validFrom, validTo, err := parseAndValidateSeed(raw)
	if err != nil {
		return SeedSummary{}, err
	}

	pool, err := OpenPool(ctx, databaseURL)
	if err != nil {
		return SeedSummary{}, err
	}
	defer pool.Close()

	if err = Ping(ctx, pool); err != nil {
		return SeedSummary{}, err
	}
	return loadValidatedSeed(ctx, pool, raw, doc, validFrom, validTo, opts)
}

// LoadSeedBytes parses, validates and atomically loads a reference seed YAML payload into PostgreSQL.
// ctx: The context for the database transaction.
// pool: The PostgreSQL owner connection pool.
// rawYAML: The UTF-8 encoded reference seed YAML bytes.
// opts: Optional seed loading behavior.
func LoadSeedBytes(ctx context.Context, pool *pgxpool.Pool, rawYAML []byte, opts SeedOptions) (SeedSummary, error) {
	doc, validFrom, validTo, err := parseAndValidateSeed(rawYAML)
	if err != nil {
		return SeedSummary{}, err
	}
	return loadValidatedSeed(ctx, pool, rawYAML, doc, validFrom, validTo, opts)
}

func loadValidatedSeed(
	ctx context.Context,
	pool *pgxpool.Pool,
	rawYAML []byte,
	doc *seedDocument,
	validFrom time.Time,
	validTo time.Time,
	opts SeedOptions,
) (SeedSummary, error) {
	if pool == nil {
		return SeedSummary{}, ErrNilPool
	}

	sum := sha256.Sum256(rawYAML)
	hash := hex.EncodeToString(sum[:])

	err := WithTx(ctx, pool, func(txCtx context.Context, tx pgx.Tx) error {
		if _, lockErr := tx.Exec(txCtx, `SELECT pg_advisory_xact_lock($1)`, seedAdvisoryLockKey); lockErr != nil {
			return fmt.Errorf("failed to acquire seed advisory lock: %w", lockErr)
		}
		if orderErr := checkSeedEditionOrder(txCtx, tx, doc, validFrom, opts); orderErr != nil {
			return orderErr
		}

		versionID, txErr := upsertSeedVersion(txCtx, tx, doc, validFrom, validTo, hash)
		if txErr != nil {
			return txErr
		}
		aerodromeIDs, keptAerodromeIDs, txErr := upsertSeedAerodromes(txCtx, tx, versionID, doc.Aerodromes)
		if txErr != nil {
			return txErr
		}
		if txErr = upsertSeedRunways(txCtx, tx, aerodromeIDs, keptAerodromeIDs, doc.Runways); txErr != nil {
			return txErr
		}
		if txErr = upsertSeedStations(txCtx, tx, versionID, doc.Stations); txErr != nil {
			return txErr
		}
		if txErr = upsertSeedDefaultPins(txCtx, tx, versionID, doc.StationPins); txErr != nil {
			return txErr
		}
		if txErr = upsertSeedManifest(txCtx, tx, versionID, doc.AiracEdition, hash); txErr != nil {
			return txErr
		}
		return backfillDefaultStationPins(txCtx, tx)
	})
	if err != nil {
		return SeedSummary{}, err
	}

	return SeedSummary{
		Edition:     doc.AiracEdition,
		ValidFrom:   validFrom.Format(time.DateOnly),
		ValidTo:     validTo.Format(time.DateOnly),
		Aerodromes:  len(doc.Aerodromes),
		Runways:     len(doc.Runways),
		Stations:    len(doc.Stations),
		DefaultPins: len(doc.StationPins),
	}, nil
}

func readSeedFileBounded(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open seed file %q: %w", path, err)
	}
	defer func() {
		_ = file.Close()
	}()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("failed to stat seed file %q: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: %q", errSeedPathIsDir, path)
	}

	raw, err := io.ReadAll(io.LimitReader(file, MaxSeedBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read seed file %q: %w", path, err)
	}
	if len(raw) > MaxSeedBytes {
		return nil, fmt.Errorf("%w: exceeds %d bytes", ErrSeedTooLarge, MaxSeedBytes)
	}
	return raw, nil
}

func parseAndValidateSeed(rawYAML []byte) (*seedDocument, time.Time, time.Time, error) {
	if len(rawYAML) == 0 {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("%w: document is empty", ErrInvalidSeedData)
	}
	if len(rawYAML) > MaxSeedBytes {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("%w: exceeds %d bytes", ErrSeedTooLarge, MaxSeedBytes)
	}
	if !utf8.Valid(rawYAML) {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("%w: document must be valid UTF-8", ErrInvalidSeedData)
	}

	root, err := parseSafeSeedYAMLNode(rawYAML)
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}

	var doc seedDocument
	if err = root.Load(&doc, yaml.WithUniqueKeys(), yaml.WithKnownFields()); err != nil {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("%w: failed to decode seed yaml: %w", ErrInvalidSeedData, err)
	}

	validFrom, validTo, err := validateSeedDocument(&doc)
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	return &doc, validFrom, validTo, nil
}

func parseSafeSeedYAMLNode(raw []byte) (*yaml.Node, error) {
	var root yaml.Node
	var depthExceeded, aliasSeen bool
	limits := loaderlimits.New(
		loaderlimits.DepthFunc(func(depth int, _ *yaml.DepthContext) error {
			if depth > maxSeedYAMLDepth {
				depthExceeded = true
				return errSeedYAMLTooComplex
			}
			return nil
		}),
		loaderlimits.AliasFunc(func(aliasCount, _ int) error {
			if aliasCount > 0 {
				aliasSeen = true
				return ErrSeedYAMLAliasForbidden
			}
			return nil
		}),
	)
	if err := yaml.Load(raw, &root, yaml.WithUniqueKeys(), yaml.WithPlugin(limits)); err != nil {
		if aliasSeen {
			return nil, ErrSeedYAMLAliasForbidden
		}
		if depthExceeded {
			return nil, fmt.Errorf("%w: %w", ErrInvalidSeedData, errSeedYAMLTooComplex)
		}
		return nil, fmt.Errorf("%w: failed to parse seed yaml: %w", ErrInvalidSeedData, err)
	}
	count := 0
	if err := inspectSeedYAMLNode(&root, 0, &count); err != nil {
		return nil, err
	}
	return &root, nil
}

func inspectSeedYAMLNode(node *yaml.Node, depth int, count *int) error {
	if node == nil {
		return nil
	}
	*count++
	if *count > maxSeedYAMLNodes || depth > maxSeedYAMLDepth {
		return fmt.Errorf("%w: %w", ErrInvalidSeedData, errSeedYAMLTooComplex)
	}
	if node.Kind == yaml.AliasNode {
		return ErrSeedYAMLAliasForbidden
	}
	nextDepth := depth
	if node.Kind != yaml.DocumentNode {
		nextDepth = depth + 1
	}
	for _, child := range node.Content {
		if err := inspectSeedYAMLNode(child, nextDepth, count); err != nil {
			return err
		}
	}
	return nil
}

func validateSeedDocument(doc *seedDocument) (time.Time, time.Time, error) {
	validFrom, validTo, err := validateSeedHeader(doc)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if len(doc.Aerodromes) == 0 {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: at least one aerodrome is required", ErrInvalidSeedData)
	}
	if len(doc.Runways) == 0 {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: at least one runway is required", ErrInvalidSeedData)
	}
	if len(doc.Stations) == 0 {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: at least one station is required", ErrInvalidSeedData)
	}
	if len(doc.StationPins) == 0 {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: at least one station pin is required", ErrInvalidSeedData)
	}

	magVars, err := indexSeedAerodromes(doc.Aerodromes)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	stations, err := indexSeedStations(doc.Stations)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if err = validateSeedRunways(doc.Runways, magVars); err != nil {
		return time.Time{}, time.Time{}, err
	}
	if err = validateSeedStationPins(doc.StationPins, magVars, stations); err != nil {
		return time.Time{}, time.Time{}, err
	}
	return validFrom, validTo, nil
}

func validateSeedHeader(doc *seedDocument) (time.Time, time.Time, error) {
	if doc.Source != seedSource {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: unexpected source %q", ErrInvalidSeedData, doc.Source)
	}
	if strings.TrimSpace(doc.Origin) == "" {
		doc.Origin = seedSource
	}
	if doc.Origin != seedSource {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: unexpected origin %q", ErrInvalidSeedData, doc.Origin)
	}
	doc.AiracEdition = strings.TrimSpace(doc.AiracEdition)
	if doc.AiracEdition == "" {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: airac_edition must not be empty", ErrInvalidSeedData)
	}

	validFrom, err := time.Parse(time.DateOnly, doc.EditionValidFrom)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf(
			"%w: failed to parse edition_valid_from %q: %w",
			ErrInvalidSeedData,
			doc.EditionValidFrom,
			err,
		)
	}
	validTo, err := time.Parse(time.DateOnly, doc.EditionValidTo)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf(
			"%w: failed to parse edition_valid_to %q: %w",
			ErrInvalidSeedData,
			doc.EditionValidTo,
			err,
		)
	}
	if validFrom.After(validTo) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: edition_valid_from after edition_valid_to", ErrInvalidSeedData)
	}
	return validFrom, validTo, nil
}

func indexSeedAerodromes(aerodromes []seedAerodrome) (map[string]float64, error) {
	magVars := make(map[string]float64, len(aerodromes))
	for _, ad := range aerodromes {
		if err := validateSeedAerodrome(ad); err != nil {
			return nil, err
		}
		if _, dup := magVars[ad.ICAO]; dup {
			return nil, fmt.Errorf("%w: duplicate aerodrome %q", ErrInvalidSeedData, ad.ICAO)
		}
		magVar := defaultMagVarDeg
		if ad.MagVarDeg != nil {
			magVar = *ad.MagVarDeg
		}
		magVars[ad.ICAO] = magVar
	}
	return magVars, nil
}

func validateSeedAerodrome(ad seedAerodrome) error {
	if !isValidICAO(ad.ICAO) {
		return fmt.Errorf("%w: invalid aerodrome icao %q", ErrInvalidSeedData, ad.ICAO)
	}
	if strings.TrimSpace(ad.Name) == "" {
		return fmt.Errorf("%w: empty name on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
	}
	if strings.TrimSpace(ad.Country) == "" {
		return fmt.Errorf("%w: empty country on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
	}
	if !isValidAdCategory(ad.AdCategory) {
		return fmt.Errorf("%w: invalid ad_category %q on aerodrome %q", ErrInvalidSeedData, ad.AdCategory, ad.ICAO)
	}
	if ad.Lat == nil || !isFiniteInRange(*ad.Lat, minLatDeg, maxLatDeg) {
		return fmt.Errorf("%w: invalid or missing lat on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
	}
	if ad.Lon == nil || !isFiniteInRange(*ad.Lon, minLonDeg, maxLonDeg) {
		return fmt.Errorf("%w: invalid or missing lon on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
	}
	if ad.ElevationFt == nil {
		return fmt.Errorf("%w: missing elevation_ft on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
	}
	if ad.MagVarDeg != nil && !isFiniteInRange(*ad.MagVarDeg, minLonDeg, maxLonDeg) {
		return fmt.Errorf("%w: invalid mag_var_deg on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
	}
	return nil
}

func indexSeedStations(stations []seedStation) (map[string]struct{}, error) {
	index := make(map[string]struct{}, len(stations))
	for _, st := range stations {
		if err := validateSeedStation(st); err != nil {
			return nil, err
		}
		if _, dup := index[st.ICAO]; dup {
			return nil, fmt.Errorf("%w: duplicate station %q", ErrInvalidSeedData, st.ICAO)
		}
		index[st.ICAO] = struct{}{}
	}
	return index, nil
}

func validateSeedStation(st seedStation) error {
	if !isValidICAO(st.ICAO) {
		return fmt.Errorf("%w: invalid station icao %q", ErrInvalidSeedData, st.ICAO)
	}
	if strings.TrimSpace(st.Name) == "" {
		return fmt.Errorf("%w: empty name on station %q", ErrInvalidSeedData, st.ICAO)
	}
	if strings.TrimSpace(st.Country) == "" {
		return fmt.Errorf("%w: empty country on station %q", ErrInvalidSeedData, st.ICAO)
	}
	if st.Lat == nil || !isFiniteInRange(*st.Lat, minLatDeg, maxLatDeg) {
		return fmt.Errorf("%w: invalid or missing lat on station %q", ErrInvalidSeedData, st.ICAO)
	}
	if st.Lon == nil || !isFiniteInRange(*st.Lon, minLonDeg, maxLonDeg) {
		return fmt.Errorf("%w: invalid or missing lon on station %q", ErrInvalidSeedData, st.ICAO)
	}
	if st.ElevationFt == nil {
		return fmt.Errorf("%w: missing elevation_ft on station %q", ErrInvalidSeedData, st.ICAO)
	}
	if st.TAFValidityH != nil && *st.TAFValidityH <= 0 {
		return fmt.Errorf("%w: invalid taf_validity_h on station %q", ErrInvalidSeedData, st.ICAO)
	}
	if st.Hours != nil {
		if _, err := json.Marshal(st.Hours); err != nil {
			return fmt.Errorf("%w: invalid hours on station %q: %w", ErrInvalidSeedData, st.ICAO, err)
		}
	}
	return nil
}

func validateSeedRunways(runways []seedRunway, magVars map[string]float64) error {
	seen := make(map[seedRunwayKey]struct{}, len(runways))
	for _, rwy := range runways {
		if err := validateSeedRunway(rwy, magVars); err != nil {
			return err
		}
		key := seedRunwayKey{
			aerodromeICAO: rwy.AerodromeICAO,
			designator:    rwy.Designator,
			usage:         rwy.Usage,
		}
		if _, dup := seen[key]; dup {
			return fmt.Errorf(
				"%w: duplicate runway %q %q (%s)",
				ErrInvalidSeedData,
				rwy.AerodromeICAO,
				rwy.Designator,
				rwy.Usage,
			)
		}
		seen[key] = struct{}{}
	}
	return nil
}

func validateSeedRunway(rwy seedRunway, magVars map[string]float64) error {
	magVar, ok := magVars[rwy.AerodromeICAO]
	if !ok {
		return fmt.Errorf("%w: %w: %q", ErrInvalidSeedData, errMissingAerodromeICAO, rwy.AerodromeICAO)
	}
	if strings.TrimSpace(rwy.Designator) == "" {
		return fmt.Errorf("%w: empty designator on runway for %q", ErrInvalidSeedData, rwy.AerodromeICAO)
	}
	if strings.TrimSpace(rwy.Surface) == "" {
		return fmt.Errorf("%w: empty surface on runway %q %q", ErrInvalidSeedData, rwy.AerodromeICAO, rwy.Designator)
	}
	if !isValidRunwayStatus(rwy.Status) {
		return fmt.Errorf(
			"%w: invalid status %q on runway %q %q",
			ErrInvalidSeedData,
			rwy.Status,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	if !isValidRunwayUsage(rwy.Usage) {
		return fmt.Errorf(
			"%w: invalid usage %q on runway %q %q",
			ErrInvalidSeedData,
			rwy.Usage,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	if err := validateRunwayOptionalFields(rwy); err != nil {
		return err
	}
	if rwy.Usage == runwayUsageGliderOnly {
		return nil
	}
	if rwy.TrueHeading == nil || rwy.HeadingSource == nil || rwy.LengthM == nil || rwy.WidthM == nil {
		return fmt.Errorf(
			"%w: missing required fields on normal runway %q %q",
			ErrInvalidSeedData,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	desigNum, validDesig := parseNormalRunwayDesignator(rwy.Designator)
	if !validDesig {
		return fmt.Errorf(
			"%w: invalid normal runway designator %q on %q",
			ErrInvalidSeedData,
			rwy.Designator,
			rwy.AerodromeICAO,
		)
	}
	return validateRunwayHeading(rwy, desigNum, magVar)
}

func validateRunwayOptionalFields(rwy seedRunway) error {
	if rwy.TrueHeading != nil && !isFiniteInRange(*rwy.TrueHeading, minHeadingDeg, fullCircleDeg) {
		return fmt.Errorf(
			"%w: invalid true_heading on runway %q %q",
			ErrInvalidSeedData,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	if rwy.HeadingSource != nil && !isValidHeadingSource(*rwy.HeadingSource) {
		return fmt.Errorf(
			"%w: invalid heading_source %q on runway %q %q",
			ErrInvalidSeedData,
			*rwy.HeadingSource,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	if rwy.LengthM != nil && *rwy.LengthM <= 0 {
		return fmt.Errorf(
			"%w: invalid length_m on runway %q %q",
			ErrInvalidSeedData,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	if rwy.WidthM != nil && *rwy.WidthM <= 0 {
		return fmt.Errorf(
			"%w: invalid width_m on runway %q %q",
			ErrInvalidSeedData,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	if rwy.DisplacedThresholdM != nil && *rwy.DisplacedThresholdM < 0 {
		return fmt.Errorf(
			"%w: invalid displaced_threshold_m on runway %q %q",
			ErrInvalidSeedData,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	return validateDeclaredDistances(rwy)
}

func validateDeclaredDistances(rwy seedRunway) error {
	if rwy.HasDeclaredDistances != (rwy.DeclaredDistancesM != nil) {
		return fmt.Errorf(
			"%w: inconsistent declared distances on %q %q",
			ErrInvalidSeedData,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	if rwy.DeclaredDistancesM == nil {
		return nil
	}
	d := rwy.DeclaredDistancesM
	for _, val := range []*int{d.TORA, d.TODA, d.ASDA, d.LDA} {
		if val != nil && *val < 0 {
			return fmt.Errorf(
				"%w: negative declared distance on %q %q",
				ErrInvalidSeedData,
				rwy.AerodromeICAO,
				rwy.Designator,
			)
		}
	}
	return nil
}

func validateRunwayHeading(rwy seedRunway, desigNum int, magVar float64) error {
	if rwy.TrueHeading == nil || rwy.HeadingSource == nil ||
		!isFiniteInRange(*rwy.TrueHeading, minHeadingDeg, fullCircleDeg) ||
		!isFiniteInRange(magVar, minLonDeg, maxLonDeg) {
		return fmt.Errorf(
			"%w: non-finite heading or mag_var on %q %q",
			ErrInvalidSeedData,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	rawExpected := float64(desigNum)*designatorHeadingScale + magVar
	expected := math.Mod(math.Mod(rawExpected, fullCircleDeg)+fullCircleDeg, fullCircleDeg)
	if *rwy.HeadingSource == headingSourceEstimated {
		if wrappedAngleDiff(*rwy.TrueHeading, expected) > maxEstimatedEpsilonDeg {
			return fmt.Errorf(
				"%w: estimated heading %.2f on %q %q does not match %.2f",
				ErrInvalidSeedData,
				*rwy.TrueHeading,
				rwy.AerodromeICAO,
				rwy.Designator,
				expected,
			)
		}
		return nil
	}
	if wrappedAngleDiff(*rwy.TrueHeading, expected) > maxHeadingDeltaDeg {
		return fmt.Errorf(
			"%w: heading %.2f on %q %q diverges from expected %.2f",
			ErrInvalidSeedData,
			*rwy.TrueHeading,
			rwy.AerodromeICAO,
			rwy.Designator,
			expected,
		)
	}
	return nil
}

func validateSeedStationPins(
	pins []seedStationPin,
	aerodromes map[string]float64,
	stations map[string]struct{},
) error {
	seen := make(map[seedStationPinKey]struct{}, len(pins))
	for _, pin := range pins {
		if _, ok := aerodromes[pin.AerodromeICAO]; !ok {
			return fmt.Errorf(
				"%w: station pin references unknown aerodrome %q",
				ErrInvalidSeedData,
				pin.AerodromeICAO,
			)
		}
		if _, ok := stations[pin.StationICAO]; !ok {
			return fmt.Errorf(
				"%w: station pin references unknown station %q",
				ErrInvalidSeedData,
				pin.StationICAO,
			)
		}
		if !isValidStationPinRole(pin.Role) {
			return fmt.Errorf(
				"%w: invalid station pin role %q for %q to %q",
				ErrInvalidSeedData,
				pin.Role,
				pin.AerodromeICAO,
				pin.StationICAO,
			)
		}
		key := seedStationPinKey{aerodromeICAO: pin.AerodromeICAO, stationICAO: pin.StationICAO}
		if _, dup := seen[key]; dup {
			return fmt.Errorf(
				"%w: duplicate station pin %q to %q",
				ErrInvalidSeedData,
				pin.AerodromeICAO,
				pin.StationICAO,
			)
		}
		seen[key] = struct{}{}
	}
	return nil
}

func isValidICAO(icao string) bool {
	if len(icao) != icaoLength {
		return false
	}
	for i := range icaoLength {
		c := icao[i]
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if !isUpper && !isDigit {
			return false
		}
	}
	return true
}

func parseNormalRunwayDesignator(designator string) (int, bool) {
	if len(designator) < minRunwayDesigLen || len(designator) > maxRunwayDesigLen {
		return 0, false
	}
	if len(designator) == maxRunwayDesigLen {
		suffix := designator[minRunwayDesigLen]
		if suffix != 'L' && suffix != 'C' && suffix != 'R' {
			return 0, false
		}
	}
	d0, d1 := designator[0], designator[1]
	if d0 < '0' || d0 > '9' || d1 < '0' || d1 > '9' {
		return 0, false
	}
	num := int(d0-'0')*decimalBase + int(d1-'0')
	if num < minRunwayNumber || num > maxRunwayNumber {
		return 0, false
	}
	return num, true
}

func isFiniteInRange(v float64, minVal float64, maxVal float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= minVal && v <= maxVal
}

func isValidAdCategory(cat string) bool {
	return cat == "PRI" || cat == "SRY" || cat == "MIL"
}

func isValidRunwayStatus(status string) bool {
	return status == "open" || status == "closed_permanently"
}

func isValidRunwayUsage(usage string) bool {
	return usage == runwayUsageNormal || usage == runwayUsageGliderOnly
}

func isValidHeadingSource(src string) bool {
	return src == "published" || src == "chart" || src == headingSourceEstimated
}

func isValidStationPinRole(role string) bool {
	return role == "own" || role == "reference" || role == "taf"
}

func wrappedAngleDiff(a float64, b float64) float64 {
	diff := math.Mod(math.Abs(a-b), fullCircleDeg)
	if diff > halfCircleDeg {
		return fullCircleDeg - diff
	}
	return diff
}

func newSeedUUIDv7() (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to generate uuid v7: %w", err)
	}
	return id, nil
}

func upsertSeedVersion(
	ctx context.Context,
	tx pgx.Tx,
	doc *seedDocument,
	validFrom time.Time,
	validTo time.Time,
	hash string,
) (uuid.UUID, error) {
	id, err := newSeedUUIDv7()
	if err != nil {
		return uuid.Nil, err
	}
	var versionID uuid.UUID
	err = tx.QueryRow(
		ctx,
		`INSERT INTO reference.reference_version (id, source, edition, origin, valid_from, valid_to, hash)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT (source, edition) DO UPDATE
		 SET origin = EXCLUDED.origin,
		     valid_from = EXCLUDED.valid_from,
		     valid_to = EXCLUDED.valid_to,
		     hash = EXCLUDED.hash,
		     fetched_at = now()
		 RETURNING id`,
		id,
		doc.Source,
		doc.AiracEdition,
		doc.Origin,
		validFrom,
		validTo,
		hash,
	).Scan(&versionID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to upsert seed reference version: %w", err)
	}
	return versionID, nil
}

func upsertSeedManifest(ctx context.Context, tx pgx.Tx, versionID uuid.UUID, edition string, hash string) error {
	_, err := tx.Exec(
		ctx,
		`INSERT INTO reference.source_manifest (
			source, enabled, mode, status, current_version_id, edition, last_checked_at, last_ok_at, sha256, error
		 ) VALUES ($1, true, 'manual', 'ok', $2, $3, now(), now(), $4, NULL)
		 ON CONFLICT (source) DO UPDATE
		 SET enabled = EXCLUDED.enabled,
		     mode = EXCLUDED.mode,
		     status = EXCLUDED.status,
		     current_version_id = EXCLUDED.current_version_id,
		     edition = EXCLUDED.edition,
		     last_checked_at = EXCLUDED.last_checked_at,
		     last_ok_at = EXCLUDED.last_ok_at,
		     sha256 = EXCLUDED.sha256,
		     error = NULL`,
		seedSource,
		versionID,
		edition,
		hash,
	)
	if err != nil {
		return fmt.Errorf("failed to upsert seed source manifest: %w", err)
	}
	return nil
}

func upsertSeedAerodromes(
	ctx context.Context,
	tx pgx.Tx,
	versionID uuid.UUID,
	aerodromes []seedAerodrome,
) (map[string]uuid.UUID, []uuid.UUID, error) {
	ids := make(map[string]uuid.UUID, len(aerodromes))
	keptIDs := make([]uuid.UUID, 0, len(aerodromes))
	for _, ad := range aerodromes {
		id, err := newSeedUUIDv7()
		if err != nil {
			return nil, nil, err
		}
		var fuelGrades any
		if ad.FuelGrades != nil {
			encoded, mErr := json.Marshal(ad.FuelGrades)
			if mErr != nil {
				return nil, nil, fmt.Errorf("failed to marshal fuel grades for %q: %w", ad.ICAO, mErr)
			}
			fuelGrades = encoded
		}
		var storedID uuid.UUID
		err = tx.QueryRow(
			ctx,
			`INSERT INTO reference.aerodrome (
				id, version_id, icao, name, country, ad_category, lat, lon, elevation_ft,
				mag_var_deg, mag_var_year, primary_freq_mhz, primary_ats_callsign,
				ats_remarks, fuel_grades, chart_ref, own_metar, own_taf
			 ) VALUES (
				$1, $2, $3, $4, $5, $6, $7, $8, $9,
				$10, $11, $12, $13,
				$14, $15, $16, $17, $18
			 )
			 ON CONFLICT (version_id, icao) DO UPDATE
			 SET name = EXCLUDED.name,
			     country = EXCLUDED.country,
			     ad_category = EXCLUDED.ad_category,
			     lat = EXCLUDED.lat,
			     lon = EXCLUDED.lon,
			     elevation_ft = EXCLUDED.elevation_ft,
			     mag_var_deg = EXCLUDED.mag_var_deg,
			     mag_var_year = EXCLUDED.mag_var_year,
			     primary_freq_mhz = EXCLUDED.primary_freq_mhz,
			     primary_ats_callsign = EXCLUDED.primary_ats_callsign,
			     ats_remarks = EXCLUDED.ats_remarks,
			     fuel_grades = EXCLUDED.fuel_grades,
			     chart_ref = EXCLUDED.chart_ref,
			     own_metar = EXCLUDED.own_metar,
			     own_taf = EXCLUDED.own_taf
			 RETURNING id`,
			id, versionID, ad.ICAO, ad.Name, ad.Country, ad.AdCategory, *ad.Lat, *ad.Lon, *ad.ElevationFt,
			ad.MagVarDeg, ad.MagVarYear, ad.PrimaryFreqMHz, ad.PrimaryATSCallsign,
			ad.ATSRemarks, fuelGrades, ad.ChartRef, ad.OwnMETAR, ad.OwnTAF,
		).Scan(&storedID)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to upsert aerodrome %q: %w", ad.ICAO, err)
		}
		ids[ad.ICAO] = storedID
		keptIDs = append(keptIDs, storedID)
	}
	if _, err := tx.Exec(
		ctx,
		`DELETE FROM reference.aerodrome WHERE version_id = $1 AND NOT (id = ANY($2::uuid[]))`,
		versionID,
		keptIDs,
	); err != nil {
		return nil, nil, fmt.Errorf("failed to prune stale aerodromes: %w", err)
	}
	return ids, keptIDs, nil
}

func upsertSeedRunways(
	ctx context.Context,
	tx pgx.Tx,
	aerodromeIDs map[string]uuid.UUID,
	keptAerodromeIDs []uuid.UUID,
	runways []seedRunway,
) error {
	keptRunwayIDs := make([]uuid.UUID, 0, len(runways))
	for _, rwy := range runways {
		aerodromeID, ok := aerodromeIDs[rwy.AerodromeICAO]
		if !ok {
			return fmt.Errorf("%w: %q", errMissingAerodromeICAO, rwy.AerodromeICAO)
		}
		id, err := newSeedUUIDv7()
		if err != nil {
			return err
		}
		var declared any
		if rwy.DeclaredDistancesM != nil {
			encoded, mErr := json.Marshal(rwy.DeclaredDistancesM)
			if mErr != nil {
				return fmt.Errorf(
					"failed to marshal declared distances for %q %q: %w",
					rwy.AerodromeICAO,
					rwy.Designator,
					mErr,
				)
			}
			declared = encoded
		}
		var storedID uuid.UUID
		err = tx.QueryRow(
			ctx,
			`INSERT INTO reference.runway (
				id, aerodrome_id, designator, status, usage, true_heading, heading_source,
				length_m, width_m, surface, displaced_threshold_m, threshold_elevation_ft,
				has_declared_distances, declared_distances_m, remarks
			 ) VALUES (
				$1, $2, $3, $4, $5, $6, $7,
				$8, $9, $10, $11, $12,
				$13, $14, $15
			 )
			 ON CONFLICT (aerodrome_id, designator, usage) DO UPDATE
			 SET status = EXCLUDED.status,
			     true_heading = EXCLUDED.true_heading,
			     heading_source = EXCLUDED.heading_source,
			     length_m = EXCLUDED.length_m,
			     width_m = EXCLUDED.width_m,
			     surface = EXCLUDED.surface,
			     displaced_threshold_m = EXCLUDED.displaced_threshold_m,
			     threshold_elevation_ft = EXCLUDED.threshold_elevation_ft,
			     has_declared_distances = EXCLUDED.has_declared_distances,
			     declared_distances_m = EXCLUDED.declared_distances_m,
			     remarks = EXCLUDED.remarks
			 RETURNING id`,
			id, aerodromeID, rwy.Designator, rwy.Status, rwy.Usage, rwy.TrueHeading, rwy.HeadingSource,
			rwy.LengthM, rwy.WidthM, rwy.Surface, rwy.DisplacedThresholdM, rwy.ThresholdElevationFt,
			rwy.HasDeclaredDistances, declared, rwy.Remarks,
		).Scan(&storedID)
		if err != nil {
			return fmt.Errorf("failed to upsert runway %q %q: %w", rwy.AerodromeICAO, rwy.Designator, err)
		}
		keptRunwayIDs = append(keptRunwayIDs, storedID)
	}
	if _, err := tx.Exec(
		ctx,
		`DELETE FROM reference.runway WHERE aerodrome_id = ANY($1::uuid[]) AND NOT (id = ANY($2::uuid[]))`,
		keptAerodromeIDs,
		keptRunwayIDs,
	); err != nil {
		return fmt.Errorf("failed to prune stale runways: %w", err)
	}
	return nil
}

func upsertSeedStations(ctx context.Context, tx pgx.Tx, versionID uuid.UUID, stations []seedStation) error {
	keptIDs := make([]uuid.UUID, 0, len(stations))
	for _, st := range stations {
		id, err := newSeedUUIDv7()
		if err != nil {
			return err
		}
		reports := st.Reports
		if reports == nil {
			reports = []string{}
		}
		hoursMap := st.Hours
		if hoursMap == nil {
			hoursMap = map[string]any{}
		}
		hoursJSON, err := json.Marshal(hoursMap)
		if err != nil {
			return fmt.Errorf("failed to marshal hours for station %q: %w", st.ICAO, err)
		}
		var storedID uuid.UUID
		err = tx.QueryRow(
			ctx,
			`INSERT INTO reference.station (
				id, version_id, icao, name, country, lat, lon, elevation_ft,
				reports, hours, taf_validity_h
			 ) VALUES (
				$1, $2, $3, $4, $5, $6, $7, $8,
				$9, $10::jsonb, $11
			 )
			 ON CONFLICT (version_id, icao) DO UPDATE
			 SET name = EXCLUDED.name,
			     country = EXCLUDED.country,
			     lat = EXCLUDED.lat,
			     lon = EXCLUDED.lon,
			     elevation_ft = EXCLUDED.elevation_ft,
			     reports = EXCLUDED.reports,
			     hours = EXCLUDED.hours,
			     taf_validity_h = EXCLUDED.taf_validity_h
			 RETURNING id`,
			id, versionID, st.ICAO, st.Name, st.Country, *st.Lat, *st.Lon, *st.ElevationFt,
			reports, hoursJSON, st.TAFValidityH,
		).Scan(&storedID)
		if err != nil {
			return fmt.Errorf("failed to upsert station %q: %w", st.ICAO, err)
		}
		keptIDs = append(keptIDs, storedID)
	}
	if _, err := tx.Exec(
		ctx,
		`DELETE FROM reference.station WHERE version_id = $1 AND NOT (id = ANY($2::uuid[]))`,
		versionID,
		keptIDs,
	); err != nil {
		return fmt.Errorf("failed to prune stale stations: %w", err)
	}
	return nil
}

func upsertSeedDefaultPins(ctx context.Context, tx pgx.Tx, versionID uuid.UUID, pins []seedStationPin) error {
	keptIDs := make([]uuid.UUID, 0, len(pins))
	for _, pin := range pins {
		id, err := newSeedUUIDv7()
		if err != nil {
			return err
		}
		var storedID uuid.UUID
		err = tx.QueryRow(
			ctx,
			`INSERT INTO reference.default_station_pin (
				id, version_id, aerodrome_icao, station_icao, role, note
			 ) VALUES ($1, $2, $3, $4, $5, $6)
			 ON CONFLICT (version_id, aerodrome_icao, station_icao) DO UPDATE
			 SET role = EXCLUDED.role,
			     note = EXCLUDED.note
			 RETURNING id`,
			id, versionID, pin.AerodromeICAO, pin.StationICAO, pin.Role, pin.Note,
		).Scan(&storedID)
		if err != nil {
			return fmt.Errorf(
				"failed to upsert default station pin %q to %q: %w",
				pin.AerodromeICAO,
				pin.StationICAO,
				err,
			)
		}
		keptIDs = append(keptIDs, storedID)
	}
	if _, err := tx.Exec(
		ctx,
		`DELETE FROM reference.default_station_pin WHERE version_id = $1 AND NOT (id = ANY($2::uuid[]))`,
		versionID,
		keptIDs,
	); err != nil {
		return fmt.Errorf("failed to prune stale default station pins: %w", err)
	}
	return nil
}

func checkSeedEditionOrder(
	ctx context.Context,
	tx pgx.Tx,
	doc *seedDocument,
	validFrom time.Time,
	opts SeedOptions,
) error {
	if opts.AllowOlder {
		return nil
	}
	var currentEdition string
	var currentValidFrom *time.Time
	err := tx.QueryRow(
		ctx,
		`SELECT rv.edition, rv.valid_from
		 FROM reference.source_manifest m
		 JOIN reference.reference_version rv ON rv.id = m.current_version_id
		 WHERE m.source = $1`,
		seedSource,
	).Scan(&currentEdition, &currentValidFrom)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to query current seed edition: %w", err)
	}
	if currentValidFrom == nil {
		return nil
	}
	currentDate := time.Date(
		currentValidFrom.Year(),
		currentValidFrom.Month(),
		currentValidFrom.Day(),
		0, 0, 0, 0,
		time.UTC,
	)
	if validFrom.Before(currentDate) {
		return fmt.Errorf(
			"%w: incoming %q (%s) is earlier than current %q (%s); pass --allow-older to roll back",
			ErrOlderSeedEdition,
			doc.AiracEdition,
			validFrom.Format(time.DateOnly),
			currentEdition,
			currentDate.Format(time.DateOnly),
		)
	}
	return nil
}

func backfillDefaultStationPins(ctx context.Context, tx pgx.Tx) error {
	// once pin editing exists, this would restore defaults for a user who deleted all pins; revisit it then
	_, err := tx.Exec(
		ctx,
		`INSERT INTO app.station_pin (id, user_id, aerodrome_icao, station_icao, role, note)
		 SELECT uuidv7(), u.id, d.aerodrome_icao, d.station_icao, d.role, d.note
		 FROM app.app_user u
		 JOIN reference.source_manifest m ON m.source = $1
		 JOIN reference.default_station_pin d ON d.version_id = m.current_version_id
		 WHERE NOT EXISTS (
			SELECT 1 FROM app.station_pin sp WHERE sp.user_id = u.id
		 )
		 ON CONFLICT (user_id, aerodrome_icao, station_icao) DO NOTHING`,
		seedSource,
	)
	if err != nil {
		return fmt.Errorf("failed to backfill default station pins: %w", err)
	}
	return nil
}
