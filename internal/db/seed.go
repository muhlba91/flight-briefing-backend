package db

import (
	"bytes"
	"cmp"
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
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"

	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	// MaxSeedBytes is the maximum permitted size of a reference seed YAML file (4 MiB).
	MaxSeedBytes = 4 << 20
	// SeedAdvisoryLockKey is the transaction-scoped PostgreSQL advisory lock key
	// acquired exclusively by seed loads and shared by briefing snapshot persistence.
	SeedAdvisoryLockKey int64 = 0x6662736565640001

	seedSource         = "seed"
	seedStatusVerified = "verified"
	seedManifestMode   = "manual"
	seedManifestStatus = "ok"
	maxSeedYAMLDepth   = 32
	// the edition and the runway designator are part of a unique index, which refuses long values only on insert.
	maxSeedKeyBytes           = 64
	maxSeedAttributionName    = 128
	maxSeedYAMLNodes          = 100000
	defaultMagVarDeg          = 5.0
	designatorHeadingScale    = 10.0
	minLatDeg                 = -90.0
	maxLatDeg                 = 90.0
	minLonDeg                 = -180.0
	maxLonDeg                 = 180.0
	minHeadingDeg             = 0.0
	fullCircleDeg             = 360.0
	halfCircleDeg             = 180.0
	maxHeadingDeltaDeg        = 7.0
	maxEstimatedEpsilonDeg    = 0.01
	maxOppositeHeadingDiffDeg = 0.15
	headingFloatEpsilon       = 1e-9
	countryCodeLen            = 2
	minRunwayDesigLen         = 2
	maxRunwayDesigLen         = 3
	minRunwayNumber           = 1
	maxRunwayNumber           = 36
	halfRunwayCircle          = 18
	decimalBase               = 10
	freqWholeDigits           = 3
	minFreqFracDigits         = 2
	maxFreqFracDigits         = 3
	minVHFFreqMHz             = 118.0
	maxVHFFreqMHz             = 136.995
	freqPatternLen            = freqWholeDigits + 2
	schedulePairParts         = 2
	yamlMappingPairStep       = 2
	clockPointLen             = 5
	clockColonIdx             = 2
	maxClockHour              = 24
	maxClockMinute            = 59
	maxIntervalMin            = 1440
	tafPeriodLen              = 4
	runwayUsageNormal         = "normal"
	runwayUsageGliderOnly     = "glider_only"
	headingSourceEstimated    = "estimated"
)

// SeedOptions configures optional behavior when loading a reference seed.
type SeedOptions struct {
	// AllowOlder permits loading a seed which is older than the current edition or which it replaced.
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
	Source           string `yaml:"source"`
	Origin           string `yaml:"origin"`
	Status           string `yaml:"status"`
	VerifiedByOwner  any    `yaml:"verified_by_owner"`
	AiracEdition     string `yaml:"airac_edition"`
	EditionValidFrom string `yaml:"edition_valid_from"`
	EditionValidTo   string `yaml:"edition_valid_to"`
	EditionNote      any    `yaml:"edition_note"`
	GeneratedAt      any    `yaml:"generated_at"`
	Sources          any    `yaml:"sources"`

	// Attribution names the origin of the reference file, which the operator prepares; its url is the official page
	// with the terms. It stays out of the content hash, so that it can change on a cited edition.
	Attribution *seedAttribution `yaml:"attribution"`
	Aerodromes  []seedAerodrome  `yaml:"aerodromes"`
	Runways     []seedRunway     `yaml:"runways"`
	Stations    []seedStation    `yaml:"stations"`
	StationPins []seedStationPin `yaml:"station_pins"`
}

type seedAttribution struct {
	Name string `yaml:"name"`
	URL  string `yaml:"url"`
}

// attributionColumns returns the name and url columns of the attribution, both nil without one.
func (d *seedDocument) attributionColumns() (*string, *string) {
	if d.Attribution == nil {
		return nil, nil
	}
	return &d.Attribution.Name, &d.Attribution.URL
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
	OwnMETAR              *bool    `yaml:"own_metar"`
	OwnTAF                *bool    `yaml:"own_taf"`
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

type seedMetarHours struct {
	WinterUTC             *string         `json:"winter_utc,omitempty"                yaml:"winter_utc"`
	SummerUTC             *string         `json:"summer_utc,omitempty"                yaml:"summer_utc"`
	IntervalMin           *int            `json:"interval_min,omitempty"              yaml:"interval_min"`
	Note                  *string         `json:"note,omitempty"                      yaml:"note"`
	AIPMetOfficeWinterUTC *string         `json:"aip_met_office_winter_utc,omitempty" yaml:"aip_met_office_winter_utc"`
	AIPMetOfficeSummerUTC *string         `json:"aip_met_office_summer_utc,omitempty" yaml:"aip_met_office_summer_utc"`
	ObservedUTC           *string         `json:"observed_utc,omitempty"              yaml:"observed_utc"`
	explicitNullKeys      map[string]bool `json:"-"                                   yaml:"-"`
}

type seedTAFHours struct {
	WinterUTC        *string            `json:"winter_utc,omitempty"         yaml:"winter_utc"`
	SummerUTC        *string            `json:"summer_utc,omitempty"         yaml:"summer_utc"`
	WinterPeriodsUTC []string           `json:"winter_periods_utc,omitempty" yaml:"winter_periods_utc"`
	IssueUTC         []weather.TafIssue `json:"issue_utc,omitempty"          yaml:"issue_utc"`
	IssueSummerUTC   []weather.TafIssue `json:"issue_summer_utc,omitempty"   yaml:"issue_summer_utc"`
	ValidityNote     *string            `json:"validity_note,omitempty"      yaml:"validity_note"`
	Note             *string            `json:"note,omitempty"               yaml:"note"`
	explicitNullKeys map[string]bool    `json:"-"                            yaml:"-"`
}

type seedStationHours struct {
	Metar            *seedMetarHours `json:"metar,omitempty" yaml:"metar"`
	TAF              *seedTAFHours   `json:"taf,omitempty"   yaml:"taf"`
	explicitNullKeys map[string]bool `json:"-"               yaml:"-"`
}

type seedStation struct {
	ICAO         string            `yaml:"icao"`
	Name         string            `yaml:"name"`
	Country      string            `yaml:"country"`
	Lat          *float64          `yaml:"lat"`
	Lon          *float64          `yaml:"lon"`
	ElevationFt  *int              `yaml:"elevation_ft"`
	Reports      []string          `yaml:"reports"`
	Hours        *seedStationHours `yaml:"hours"`
	TAFValidityH *int              `yaml:"taf_validity_h"`
	StatusNotes  any               `yaml:"status_notes"`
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

type canonicalSeedPayload struct {
	Source           string                    `json:"source"`
	Origin           string                    `json:"origin"`
	AiracEdition     string                    `json:"airac_edition"`
	EditionValidFrom string                    `json:"edition_valid_from"`
	Aerodromes       []canonicalSeedAerodrome  `json:"aerodromes"`
	Runways          []canonicalSeedRunway     `json:"runways"`
	Stations         []canonicalSeedStation    `json:"stations"`
	StationPins      []canonicalSeedStationPin `json:"station_pins"`
}

type canonicalSeedAerodrome struct {
	ICAO               string   `json:"icao"`
	Name               string   `json:"name"`
	Country            string   `json:"country"`
	AdCategory         string   `json:"ad_category"`
	Lat                float64  `json:"lat"`
	Lon                float64  `json:"lon"`
	ElevationFt        int      `json:"elevation_ft"`
	MagVarDeg          *float64 `json:"mag_var_deg"`
	MagVarYear         *int     `json:"mag_var_year"`
	PrimaryFreqMHz     *string  `json:"primary_freq_mhz"`
	PrimaryATSCallsign *string  `json:"primary_ats_callsign"`
	ATSRemarks         *string  `json:"ats_remarks"`
	FuelGrades         []string `json:"fuel_grades"`
	ChartRef           *string  `json:"chart_ref"`
	OwnMETAR           bool     `json:"own_metar"`
	OwnTAF             bool     `json:"own_taf"`
}

type canonicalSeedRunway struct {
	AerodromeICAO        string                 `json:"aerodrome_icao"`
	Designator           string                 `json:"designator"`
	Status               string                 `json:"status"`
	Usage                string                 `json:"usage"`
	TrueHeading          *float64               `json:"true_heading"`
	HeadingSource        *string                `json:"heading_source"`
	LengthM              *int                   `json:"length_m"`
	WidthM               *int                   `json:"width_m"`
	Surface              string                 `json:"surface"`
	DisplacedThresholdM  *int                   `json:"displaced_threshold_m"`
	ThresholdElevationFt *int                   `json:"threshold_elevation_ft"`
	HasDeclaredDistances bool                   `json:"has_declared_distances"`
	DeclaredDistancesM   *seedDeclaredDistances `json:"declared_distances_m"`
	Remarks              *string                `json:"remarks"`
}

type canonicalSeedStation struct {
	ICAO         string         `json:"icao"`
	Name         string         `json:"name"`
	Country      string         `json:"country"`
	Lat          float64        `json:"lat"`
	Lon          float64        `json:"lon"`
	ElevationFt  int            `json:"elevation_ft"`
	Reports      []string       `json:"reports"`
	Hours        map[string]any `json:"hours"`
	TAFValidityH *int           `json:"taf_validity_h"`
}

type canonicalSeedStationPin struct {
	AerodromeICAO string  `json:"aerodrome_icao"`
	StationICAO   string  `json:"station_icao"`
	Role          string  `json:"role"`
	Note          *string `json:"note"`
}

// LoadSeedFile reads and validates a reference seed YAML file, opens an owner pool for databaseURL and loads the seed
// atomically.
// ctx: The context for reading the file and writing to PostgreSQL.
// databaseURL: The PostgreSQL owner connection URL.
// filePath: The filesystem path to the reference seed YAML file.
// opts: Optional seed loading behavior.
func LoadSeedFile(ctx context.Context, databaseURL string, filePath string, opts SeedOptions) (SeedSummary, error) {
	raw, err := readSeedFile(filePath)
	if err != nil {
		return SeedSummary{}, err
	}

	doc, validFrom, validTo, err := parseAndValidateSeed(raw)
	if err != nil {
		return SeedSummary{}, err
	}

	pool, err := openSeedPool(ctx, databaseURL)
	if err != nil {
		return SeedSummary{}, err
	}
	defer pool.Close()

	return loadValidatedSeed(ctx, pool, doc, validFrom, validTo, opts)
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
	return loadValidatedSeed(ctx, pool, doc, validFrom, validTo, opts)
}

// CanonicalSeedHash parses and validates a reference seed YAML payload and returns its canonical SHA-256 hex digest.
// rawYAML: The UTF-8 encoded reference seed YAML bytes.
func CanonicalSeedHash(rawYAML []byte) (string, error) {
	doc, validFrom, _, err := parseAndValidateSeed(rawYAML)
	if err != nil {
		return "", err
	}
	return canonicalSeedContentHash(doc, validFrom)
}

func loadValidatedSeed(
	ctx context.Context,
	pool *pgxpool.Pool,
	doc *seedDocument,
	validFrom time.Time,
	validTo time.Time,
	opts SeedOptions,
) (SeedSummary, error) {
	if pool == nil {
		return SeedSummary{}, ErrNilPool
	}

	contentHash, err := canonicalSeedContentHash(doc, validFrom)
	if err != nil {
		return SeedSummary{}, err
	}

	err = WithTx(ctx, pool, func(txCtx context.Context, tx pgx.Tx) error {
		if _, lockErr := tx.Exec(txCtx, `SELECT pg_advisory_xact_lock($1)`, SeedAdvisoryLockKey); lockErr != nil {
			return fmt.Errorf("failed to acquire seed advisory lock: %w", lockErr)
		}
		if orderErr := checkSeedEditionOrder(txCtx, tx, doc, validFrom, opts); orderErr != nil {
			return orderErr
		}

		existingID, citedSameHash, checkErr := checkExistingSeedVersion(txCtx, tx, doc, contentHash, true)
		if checkErr != nil {
			return checkErr
		}
		if citedSameHash {
			if updErr := updateCitedSeedVersion(txCtx, tx, existingID, doc, validTo); updErr != nil {
				return updErr
			}
			return upsertSeedManifest(txCtx, tx, existingID, doc.AiracEdition, contentHash)
		}

		return upsertFullSeedVersion(txCtx, tx, doc, validFrom, validTo, contentHash)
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

func upsertFullSeedVersion(
	ctx context.Context,
	tx pgx.Tx,
	doc *seedDocument,
	validFrom time.Time,
	validTo time.Time,
	contentHash string,
) error {
	versionID, err := upsertSeedVersion(ctx, tx, doc, validFrom, validTo, contentHash)
	if err != nil {
		return err
	}
	aerodromeIDs, keptAerodromeIDs, err := upsertSeedAerodromes(ctx, tx, versionID, doc.Aerodromes)
	if err != nil {
		return err
	}
	if err = upsertSeedRunways(ctx, tx, aerodromeIDs, keptAerodromeIDs, doc.Runways); err != nil {
		return err
	}
	if err = upsertSeedStations(ctx, tx, versionID, doc.Stations); err != nil {
		return err
	}
	if err = upsertSeedDefaultPins(ctx, tx, versionID, doc.StationPins); err != nil {
		return err
	}
	return upsertSeedManifest(ctx, tx, versionID, doc.AiracEdition, contentHash)
}

func canonicalSeedContentHash(doc *seedDocument, validFrom time.Time) (string, error) {
	encoded, err := json.Marshal(canonicalSeed(doc, validFrom))
	if err != nil {
		return "", fmt.Errorf("failed to marshal canonical seed payload: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func canonicalSeed(doc *seedDocument, validFrom time.Time) canonicalSeedPayload {
	return canonicalSeedPayload{
		Source:           doc.Source,
		Origin:           doc.Origin,
		AiracEdition:     doc.AiracEdition,
		EditionValidFrom: validFrom.Format(time.DateOnly),
		Aerodromes:       canonicalSeedAerodromes(doc.Aerodromes),
		Runways:          canonicalSeedRunways(doc.Runways),
		Stations:         canonicalSeedStations(doc.Stations),
		StationPins:      canonicalSeedStationPins(doc.StationPins),
	}
}

func canonicalSeedAerodromes(src []seedAerodrome) []canonicalSeedAerodrome {
	aerodromes := make([]canonicalSeedAerodrome, 0, len(src))
	for _, ad := range src {
		var fuelGrades []string
		if ad.FuelGrades != nil {
			fuelGrades = slices.Clone(ad.FuelGrades)
			slices.Sort(fuelGrades)
		}
		aerodromes = append(aerodromes, canonicalSeedAerodrome{
			ICAO:               ad.ICAO,
			Name:               ad.Name,
			Country:            ad.Country,
			AdCategory:         ad.AdCategory,
			Lat:                normalizeZero(*ad.Lat),
			Lon:                normalizeZero(*ad.Lon),
			ElevationFt:        *ad.ElevationFt,
			MagVarDeg:          normalizeZeroPtr(ad.MagVarDeg),
			MagVarYear:         ad.MagVarYear,
			PrimaryFreqMHz:     ad.PrimaryFreqMHz,
			PrimaryATSCallsign: ad.PrimaryATSCallsign,
			ATSRemarks:         ad.ATSRemarks,
			FuelGrades:         fuelGrades,
			ChartRef:           ad.ChartRef,
			OwnMETAR:           *ad.OwnMETAR,
			OwnTAF:             *ad.OwnTAF,
		})
	}
	slices.SortFunc(aerodromes, func(a, b canonicalSeedAerodrome) int {
		return cmp.Compare(a.ICAO, b.ICAO)
	})
	return aerodromes
}

func canonicalSeedRunways(src []seedRunway) []canonicalSeedRunway {
	runways := make([]canonicalSeedRunway, 0, len(src))
	for _, rwy := range src {
		runways = append(runways, canonicalSeedRunway{
			AerodromeICAO:        rwy.AerodromeICAO,
			Designator:           rwy.Designator,
			Status:               rwy.Status,
			Usage:                rwy.Usage,
			TrueHeading:          normalizeZeroPtr(rwy.TrueHeading),
			HeadingSource:        rwy.HeadingSource,
			LengthM:              rwy.LengthM,
			WidthM:               rwy.WidthM,
			Surface:              rwy.Surface,
			DisplacedThresholdM:  rwy.DisplacedThresholdM,
			ThresholdElevationFt: rwy.ThresholdElevationFt,
			HasDeclaredDistances: rwy.HasDeclaredDistances,
			DeclaredDistancesM:   rwy.DeclaredDistancesM,
			Remarks:              rwy.Remarks,
		})
	}
	slices.SortFunc(runways, func(a, b canonicalSeedRunway) int {
		return cmp.Or(
			cmp.Compare(a.AerodromeICAO, b.AerodromeICAO),
			cmp.Compare(a.Designator, b.Designator),
			cmp.Compare(a.Usage, b.Usage),
		)
	})
	return runways
}

func canonicalSeedStations(src []seedStation) []canonicalSeedStation {
	stations := make([]canonicalSeedStation, 0, len(src))
	for _, st := range src {
		reports := []string{}
		if len(st.Reports) > 0 {
			reports = slices.Clone(st.Reports)
			slices.Sort(reports)
		}
		stations = append(stations, canonicalSeedStation{
			ICAO:         st.ICAO,
			Name:         st.Name,
			Country:      st.Country,
			Lat:          normalizeZero(*st.Lat),
			Lon:          normalizeZero(*st.Lon),
			ElevationFt:  *st.ElevationFt,
			Reports:      reports,
			Hours:        canonicalSeedStationHours(st.Hours),
			TAFValidityH: st.TAFValidityH,
		})
	}
	slices.SortFunc(stations, func(a, b canonicalSeedStation) int {
		return cmp.Compare(a.ICAO, b.ICAO)
	})
	return stations
}

func (h *seedStationHours) UnmarshalYAML(node *yaml.Node) error {
	type alias seedStationHours
	var decoded alias
	if err := node.Load(&decoded, yaml.WithUniqueKeys(), yaml.WithKnownFields()); err != nil {
		return err
	}
	*h = seedStationHours(decoded)
	h.explicitNullKeys = collectExplicitNullKeys(node)
	return nil
}

func (m *seedMetarHours) UnmarshalYAML(node *yaml.Node) error {
	type alias seedMetarHours
	var decoded alias
	if err := node.Load(&decoded, yaml.WithUniqueKeys(), yaml.WithKnownFields()); err != nil {
		return err
	}
	*m = seedMetarHours(decoded)
	m.explicitNullKeys = collectExplicitNullKeys(node)
	return nil
}

func (t *seedTAFHours) UnmarshalYAML(node *yaml.Node) error {
	type alias seedTAFHours
	var decoded alias
	if err := node.Load(&decoded, yaml.WithUniqueKeys(), yaml.WithKnownFields()); err != nil {
		return err
	}
	*t = seedTAFHours(decoded)
	t.explicitNullKeys = collectExplicitNullKeys(node)
	return nil
}

func collectExplicitNullKeys(node *yaml.Node) map[string]bool {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	var nulls map[string]bool
	for i := 0; i+1 < len(node.Content); i += yamlMappingPairStep {
		keyNode := node.Content[i]
		valNode := node.Content[i+1]
		if valNode.Kind == yaml.ScalarNode && valNode.ShortTag() == "!!null" {
			if nulls == nil {
				nulls = make(map[string]bool)
			}
			nulls[keyNode.Value] = true
		}
	}
	return nulls
}

func applyExplicitNullKeys(out map[string]any, nulls map[string]bool) {
	for k := range nulls {
		if _, exists := out[k]; !exists {
			out[k] = nil
		}
	}
}

func canonicalSeedStationHours(src *seedStationHours) map[string]any {
	out := map[string]any{}
	if src == nil {
		return out
	}
	if src.Metar != nil {
		out["metar"] = canonicalSeedMetarHours(src.Metar)
	}
	if src.TAF != nil {
		out["taf"] = canonicalSeedTAFHours(src.TAF)
	}
	applyExplicitNullKeys(out, src.explicitNullKeys)
	return out
}

func canonicalSeedMetarHours(m *seedMetarHours) map[string]any {
	out := map[string]any{}
	if m.WinterUTC != nil {
		out["winter_utc"] = *m.WinterUTC
	}
	if m.SummerUTC != nil {
		out["summer_utc"] = *m.SummerUTC
	}
	if m.IntervalMin != nil {
		out["interval_min"] = *m.IntervalMin
	}
	if m.Note != nil {
		out["note"] = *m.Note
	}
	if m.AIPMetOfficeWinterUTC != nil {
		out["aip_met_office_winter_utc"] = *m.AIPMetOfficeWinterUTC
	}
	if m.AIPMetOfficeSummerUTC != nil {
		out["aip_met_office_summer_utc"] = *m.AIPMetOfficeSummerUTC
	}
	if m.ObservedUTC != nil {
		out["observed_utc"] = *m.ObservedUTC
	}
	applyExplicitNullKeys(out, m.explicitNullKeys)
	return out
}

func canonicalSeedTAFHours(t *seedTAFHours) map[string]any {
	out := map[string]any{}
	if t.WinterUTC != nil {
		out["winter_utc"] = *t.WinterUTC
	}
	if t.SummerUTC != nil {
		out["summer_utc"] = *t.SummerUTC
	}
	if t.WinterPeriodsUTC != nil {
		out["winter_periods_utc"] = t.WinterPeriodsUTC
	}
	if len(t.IssueUTC) > 0 {
		out["issue_utc"] = t.IssueUTC
	}
	if len(t.IssueSummerUTC) > 0 {
		out["issue_summer_utc"] = t.IssueSummerUTC
	}
	if t.ValidityNote != nil {
		out["validity_note"] = *t.ValidityNote
	}
	if t.Note != nil {
		out["note"] = *t.Note
	}
	applyExplicitNullKeys(out, t.explicitNullKeys)
	return out
}

func canonicalSeedStationPins(src []seedStationPin) []canonicalSeedStationPin {
	pins := make([]canonicalSeedStationPin, 0, len(src))
	for _, pin := range src {
		pins = append(pins, canonicalSeedStationPin{
			AerodromeICAO: pin.AerodromeICAO,
			StationICAO:   pin.StationICAO,
			Role:          pin.Role,
			Note:          pin.Note,
		})
	}
	slices.SortFunc(pins, func(a, b canonicalSeedStationPin) int {
		return cmp.Or(
			cmp.Compare(a.AerodromeICAO, b.AerodromeICAO),
			cmp.Compare(a.StationICAO, b.StationICAO),
		)
	})
	return pins
}

func normalizeZero(v float64) float64 {
	if v == 0 {
		return 0
	}
	return v
}

func normalizeZeroPtr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	n := normalizeZero(*v)
	return &n
}

func readSeedFile(filePath string) ([]byte, error) {
	cleaned := strings.TrimSpace(filePath)
	if cleaned == "" {
		return nil, ErrEmptySeedFile
	}
	return readSeedFileBounded(filepath.Clean(cleaned))
}

func openSeedPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	pool, err := OpenPool(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	if err = Ping(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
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
	if err = validateSeedStorable(&doc, validFrom); err != nil {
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
	// binary values may decode to bytes which the database refuses only on insert
	if node.ShortTag() == "!!binary" {
		return fmt.Errorf("%w: !!binary values are not allowed", ErrInvalidSeedData)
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

// validateSeedAttribution checks both fields of an attribution. It also refuses NUL, as the attribution is not part
// of the canonical content which validateSeedStorable reads.
func validateSeedAttribution(attribution *seedAttribution) error {
	if attribution == nil {
		return nil
	}
	attribution.Name = strings.TrimSpace(attribution.Name)
	name := attribution.Name
	if name == "" || utf8.RuneCountInString(name) > maxSeedAttributionName ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("%w: attribution name must have 1 to %d characters without control characters",
			ErrInvalidSeedData, maxSeedAttributionName)
	}
	if !profiles.IsHTTPSURL(attribution.URL) {
		return fmt.Errorf("%w: attribution url must be an https address", ErrInvalidSeedData)
	}
	return nil
}

func validateSeedDocument(doc *seedDocument) (time.Time, time.Time, error) {
	validFrom, validTo, err := validateSeedHeader(doc)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if err = validateSeedAttribution(doc.Attribution); err != nil {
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

// validateSeedStorable refuses the values which PostgreSQL would only refuse on insert: integers outside the
// columns and NUL in texts.
func validateSeedStorable(doc *seedDocument, validFrom time.Time) error {
	for _, ad := range doc.Aerodromes {
		if !fitsInt32(ad.ElevationFt, ad.MagVarYear) {
			return fmt.Errorf("%w: integer outside the 32-bit range on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
		}
	}
	for _, rwy := range doc.Runways {
		if !fitsInt32(runwayIntegers(rwy)...) {
			return fmt.Errorf(
				"%w: integer outside the 32-bit range on runway %q %q",
				ErrInvalidSeedData,
				rwy.AerodromeICAO,
				rwy.Designator,
			)
		}
	}
	for _, st := range doc.Stations {
		if !fitsInt32(st.ElevationFt, st.TAFValidityH) {
			return fmt.Errorf("%w: integer outside the 32-bit range on station %q", ErrInvalidSeedData, st.ICAO)
		}
	}

	// the canonical content holds every text which a load stores
	encoded, err := json.Marshal(canonicalSeed(doc, validFrom))
	if err != nil {
		return fmt.Errorf("failed to marshal canonical seed payload: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	for {
		token, tokenErr := decoder.Token()
		if errors.Is(tokenErr, io.EOF) {
			return nil
		}
		if tokenErr != nil {
			return fmt.Errorf("failed to read canonical seed payload: %w", tokenErr)
		}
		if text, ok := token.(string); ok && strings.ContainsRune(text, 0) {
			return fmt.Errorf("%w: NUL character in %q", ErrInvalidSeedData, text)
		}
	}
}

// runwayIntegers returns the integers of a runway, the declared distances included.
func runwayIntegers(rwy seedRunway) []*int {
	values := []*int{rwy.LengthM, rwy.WidthM, rwy.DisplacedThresholdM, rwy.ThresholdElevationFt}
	if d := rwy.DeclaredDistancesM; d != nil {
		values = append(values, d.TORA, d.TODA, d.ASDA, d.LDA)
	}
	return values
}

func fitsInt32(values ...*int) bool {
	for _, v := range values {
		if v != nil && (*v < math.MinInt32 || *v > math.MaxInt32) {
			return false
		}
	}
	return true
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
	if doc.Status != seedStatusVerified {
		return time.Time{}, time.Time{}, fmt.Errorf(
			"%w: status is %q, only %q loads",
			ErrInvalidSeedData,
			doc.Status,
			seedStatusVerified,
		)
	}
	doc.AiracEdition = strings.TrimSpace(doc.AiracEdition)
	if doc.AiracEdition == "" {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: airac_edition must not be empty", ErrInvalidSeedData)
	}
	if len(doc.AiracEdition) > maxSeedKeyBytes {
		return time.Time{}, time.Time{}, fmt.Errorf(
			"%w: airac_edition is longer than %d bytes", ErrInvalidSeedData, maxSeedKeyBytes)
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
	if !profiles.IsValidICAO(ad.ICAO) {
		return fmt.Errorf("%w: invalid aerodrome icao %q", ErrInvalidSeedData, ad.ICAO)
	}
	if strings.TrimSpace(ad.Name) == "" {
		return fmt.Errorf("%w: empty name on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
	}
	if !isValidCountryCode(ad.Country) {
		return fmt.Errorf("%w: invalid country %q on aerodrome %q", ErrInvalidSeedData, ad.Country, ad.ICAO)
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
	if ad.OwnMETAR == nil {
		return fmt.Errorf("%w: missing own_metar on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
	}
	if ad.OwnTAF == nil {
		return fmt.Errorf("%w: missing own_taf on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
	}
	if ad.MagVarDeg != nil && !isFiniteInRange(*ad.MagVarDeg, minLonDeg, maxLonDeg) {
		return fmt.Errorf("%w: invalid mag_var_deg on aerodrome %q", ErrInvalidSeedData, ad.ICAO)
	}
	if ad.PrimaryFreqMHz != nil && !isValidVHFFreqMHz(*ad.PrimaryFreqMHz) {
		return fmt.Errorf(
			"%w: invalid primary_freq_mhz %q on aerodrome %q",
			ErrInvalidSeedData,
			*ad.PrimaryFreqMHz,
			ad.ICAO,
		)
	}
	if ad.PrimaryATSCallsign != nil {
		trimmed := strings.TrimSpace(*ad.PrimaryATSCallsign)
		if trimmed != "" && !isValidATSCallsign(trimmed) {
			return fmt.Errorf(
				"%w: invalid primary_ats_callsign %q on aerodrome %q",
				ErrInvalidSeedData,
				*ad.PrimaryATSCallsign,
				ad.ICAO,
			)
		}
	}
	return nil
}

func isValidATSCallsign(callsign string) bool {
	if strings.Contains(callsign, ";") ||
		strings.Contains(strings.ToLower(callsign), "mhz") ||
		containsFrequencyPattern(callsign) ||
		hasSecondaryFacilitySlash(callsign) {
		return false
	}
	return true
}

func containsFrequencyPattern(s string) bool {
	if len(s) < freqPatternLen {
		return false
	}
	for i := 0; i+freqPatternLen <= len(s); i++ {
		allDigits := true
		for j := range freqWholeDigits {
			if !isASCIIDigit(s[i+j]) {
				allDigits = false
				break
			}
		}
		if allDigits && s[i+freqWholeDigits] == '.' && isASCIIDigit(s[i+freqWholeDigits+1]) {
			return true
		}
	}
	return false
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func hasSecondaryFacilitySlash(s string) bool {
	if !strings.Contains(s, "/") {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") ||
		strings.Contains(s, " /") || strings.Contains(s, "/ ") {
		return true
	}
	for tok := range strings.FieldsSeq(s) {
		if !strings.Contains(tok, "/") {
			continue
		}
		for part := range strings.SplitSeq(tok, "/") {
			if part == "" || isATSFacilityToken(strings.ToUpper(part)) {
				return true
			}
		}
	}
	return false
}

func isATSFacilityToken(tok string) bool {
	switch tok {
	case "TOWER", "TWR", "RADIO", "INFO", "INFORMATION", "GROUND", "GND",
		"APPROACH", "APP", "RADAR", "ATIS", "AFIS", "FIS", "DELIVERY",
		"DIRECTOR", "CONTROL", "TRAFFIC", "TFI", "OPR", "ARR", "DEP":
		return true
	default:
		return false
	}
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
	// the weather client fetches only codes which start with a letter
	if !profiles.IsValidICAO(st.ICAO) || st.ICAO[0] < 'A' {
		return fmt.Errorf("%w: invalid station icao %q", ErrInvalidSeedData, st.ICAO)
	}
	if strings.TrimSpace(st.Name) == "" {
		return fmt.Errorf("%w: empty name on station %q", ErrInvalidSeedData, st.ICAO)
	}
	if !isValidCountryCode(st.Country) {
		return fmt.Errorf("%w: invalid country %q on station %q", ErrInvalidSeedData, st.Country, st.ICAO)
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
	if err := validateStationReports(st.ICAO, st.Reports); err != nil {
		return err
	}
	if st.TAFValidityH != nil && *st.TAFValidityH <= 0 {
		return fmt.Errorf("%w: invalid taf_validity_h on station %q", ErrInvalidSeedData, st.ICAO)
	}
	if err := validateStationHours(st.ICAO, st.Hours); err != nil {
		return err
	}
	return validateStationHolidays(st)
}

// validateStationHolidays refuses an issue time which skips public holidays of a country without a calendar.
func validateStationHolidays(st seedStation) error {
	if st.Hours == nil || st.Hours.TAF == nil || weather.HasHolidayCalendar(st.Country) {
		return nil
	}
	issues := slices.Concat(st.Hours.TAF.IssueUTC, st.Hours.TAF.IssueSummerUTC)
	if slices.ContainsFunc(issues, weather.TafIssue.SkipsPublicHolidays) {
		return fmt.Errorf("%w: hours.taf on station %q skips public holidays, but country %q has no holiday calendar",
			ErrInvalidSeedData, st.ICAO, st.Country)
	}
	return nil
}

func validateStationReports(icao string, reports []string) error {
	if len(reports) == 0 {
		return fmt.Errorf("%w: station %q requires at least one report type", ErrInvalidSeedData, icao)
	}
	seen := make(map[string]struct{}, len(reports))
	for _, rep := range reports {
		if !isValidStationReport(rep) {
			return fmt.Errorf("%w: invalid report type %q on station %q", ErrInvalidSeedData, rep, icao)
		}
		if _, dup := seen[rep]; dup {
			return fmt.Errorf("%w: duplicate report type %q on station %q", ErrInvalidSeedData, rep, icao)
		}
		seen[rep] = struct{}{}
	}
	return nil
}

func validateStationHours(icao string, hours *seedStationHours) error {
	if hours == nil {
		return nil
	}
	if hours.Metar != nil {
		if err := validateMetarHours(icao, hours.Metar); err != nil {
			return err
		}
	}
	if hours.TAF != nil {
		if err := validateTAFHours(icao, hours.TAF); err != nil {
			return err
		}
	}
	return nil
}

func validateMetarHours(icao string, m *seedMetarHours) error {
	if m.WinterUTC != nil && !isValidScheduleWindow(*m.WinterUTC) {
		return fmt.Errorf("%w: invalid hours.metar.winter_utc %q on station %q", ErrInvalidSeedData, *m.WinterUTC, icao)
	}
	if m.SummerUTC != nil && !isValidScheduleWindow(*m.SummerUTC) {
		return fmt.Errorf("%w: invalid hours.metar.summer_utc %q on station %q", ErrInvalidSeedData, *m.SummerUTC, icao)
	}
	if m.IntervalMin != nil && (*m.IntervalMin <= 0 || *m.IntervalMin > maxIntervalMin) {
		return fmt.Errorf("%w: invalid hours.metar.interval_min on station %q", ErrInvalidSeedData, icao)
	}
	for _, opt := range []*string{m.AIPMetOfficeWinterUTC, m.AIPMetOfficeSummerUTC, m.ObservedUTC} {
		if opt != nil && strings.TrimSpace(*opt) == "" {
			return fmt.Errorf("%w: empty string in hours.metar on station %q", ErrInvalidSeedData, icao)
		}
	}
	return nil
}

func validateTAFHours(icao string, t *seedTAFHours) error {
	if t.WinterUTC != nil && !isValidScheduleWindow(*t.WinterUTC) {
		return fmt.Errorf("%w: invalid hours.taf.winter_utc %q on station %q", ErrInvalidSeedData, *t.WinterUTC, icao)
	}
	if t.SummerUTC != nil && !isValidScheduleWindow(*t.SummerUTC) {
		return fmt.Errorf("%w: invalid hours.taf.summer_utc %q on station %q", ErrInvalidSeedData, *t.SummerUTC, icao)
	}
	for _, p := range t.WinterPeriodsUTC {
		if !isFourDigits(p) {
			return fmt.Errorf("%w: invalid hours.taf.winter_periods_utc entry %q on station %q",
				ErrInvalidSeedData, p, icao)
		}
	}
	for key, issues := range map[string][]weather.TafIssue{"issue_utc": t.IssueUTC, "issue_summer_utc": t.IssueSummerUTC} {
		if !areIssueTimes(issues) {
			return fmt.Errorf("%w: hours.taf.%s on station %q needs unique, ascending HHMM times, with days %q or none",
				ErrInvalidSeedData, key, icao, weather.TafDaysMonFri)
		}
	}
	if t.ValidityNote != nil && strings.TrimSpace(*t.ValidityNote) == "" {
		return fmt.Errorf("%w: empty string in hours.taf on station %q", ErrInvalidSeedData, icao)
	}
	return nil
}

func isValidCountryCode(code string) bool {
	if len(code) != countryCodeLen {
		return false
	}
	return code[0] >= 'A' && code[0] <= 'Z' && code[1] >= 'A' && code[1] <= 'Z'
}

func isValidVHFFreqMHz(freq string) bool {
	parts := strings.Split(freq, ".")
	if len(parts) != schedulePairParts {
		return false
	}
	whole, frac := parts[0], parts[1]
	if len(whole) != freqWholeDigits || len(frac) < minFreqFracDigits || len(frac) > maxFreqFracDigits {
		return false
	}
	if !allASCIIDigits(whole) || !allASCIIDigits(frac) {
		return false
	}
	val, err := strconv.ParseFloat(freq, 64)
	return err == nil && isFiniteInRange(val, minVHFFreqMHz, maxVHFFreqMHz)
}

func isValidStationReport(report string) bool {
	return report == "metar" || report == "taf" || report == "speci"
}

func isValidScheduleWindow(schedule string) bool {
	trimmed := strings.TrimSpace(schedule)
	if trimmed == "H24" || trimmed == "PPR" {
		return true
	}
	parts := strings.Split(trimmed, "-")
	if len(parts) != schedulePairParts {
		return false
	}
	return isValidSchedulePoint(strings.TrimSpace(parts[0])) && isValidSchedulePoint(strings.TrimSpace(parts[1]))
}

func isValidSchedulePoint(point string) bool {
	switch point {
	case "BCMT", "SR", "SS", "ECET":
		return true
	}
	if len(point) != clockPointLen || point[clockColonIdx] != ':' {
		return false
	}
	hh, mm := point[:clockColonIdx], point[clockColonIdx+1:]
	if !allASCIIDigits(hh) || !allASCIIDigits(mm) {
		return false
	}
	hour, err1 := strconv.Atoi(hh)
	minute, err2 := strconv.Atoi(mm)
	if err1 != nil || err2 != nil || hour < 0 || hour > maxClockHour || minute < 0 || minute > maxClockMinute {
		return false
	}
	return hour != maxClockHour || minute == 0
}

func allASCIIDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := range len(s) {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	return true
}

// areIssueTimes reports whether every entry has a clock time of the form HHMM, each later than the one before, and
// known days.
func areIssueTimes(issues []weather.TafIssue) bool {
	for i, issue := range issues {
		if _, err := time.Parse(weather.TafIssueLayout, issue.At); err != nil || !isFourDigits(issue.At) {
			return false
		}
		if issue.Days != "" && issue.Days != weather.TafDaysMonFri {
			return false
		}
		if i > 0 && issue.At <= issues[i-1].At {
			return false
		}
	}
	return true
}

func isFourDigits(s string) bool {
	return len(s) == tafPeriodLen && allASCIIDigits(s)
}

func validateSeedRunways(runways []seedRunway, magVars map[string]float64) error {
	seen := make(map[seedRunwayKey]struct{}, len(runways))
	normalHeadings := make(map[seedRunwayKey]float64, len(runways))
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
		if rwy.Usage == runwayUsageNormal && rwy.TrueHeading != nil {
			normalHeadings[key] = *rwy.TrueHeading
		}
	}
	return validateOppositeRunwayBearings(runways, normalHeadings)
}

func validateOppositeRunwayBearings(runways []seedRunway, normalHeadings map[seedRunwayKey]float64) error {
	for _, rwy := range runways {
		if rwy.Usage != runwayUsageNormal || rwy.TrueHeading == nil {
			continue
		}
		oppDesig, ok := oppositeRunwayDesignator(rwy.Designator)
		if !ok {
			continue
		}
		oppKey := seedRunwayKey{
			aerodromeICAO: rwy.AerodromeICAO,
			designator:    oppDesig,
			usage:         runwayUsageNormal,
		}
		oppHeading, exists := normalHeadings[oppKey]
		if !exists {
			continue
		}
		modDiff := math.Mod(math.Mod(*rwy.TrueHeading-oppHeading, fullCircleDeg)+fullCircleDeg, fullCircleDeg)
		if math.Abs(modDiff-halfCircleDeg) > maxOppositeHeadingDiffDeg+headingFloatEpsilon {
			return fmt.Errorf(
				"%w: opposite runways %q %q (%.2f) and %q (%.2f) headings diverge from 180 deg by more than %.2f deg",
				ErrInvalidSeedData,
				rwy.AerodromeICAO,
				rwy.Designator,
				*rwy.TrueHeading,
				oppDesig,
				oppHeading,
				maxOppositeHeadingDiffDeg,
			)
		}
	}
	return nil
}

func oppositeRunwayDesignator(designator string) (string, bool) {
	num, ok := parseNormalRunwayDesignator(designator)
	if !ok {
		return "", false
	}
	oppNum := ((num + halfRunwayCircle - 1) % maxRunwayNumber) + 1
	suffix := ""
	if len(designator) == maxRunwayDesigLen {
		switch designator[minRunwayDesigLen] {
		case 'L':
			suffix = "R"
		case 'R':
			suffix = "L"
		case 'C':
			suffix = "C"
		default:
			return "", false
		}
	}
	return fmt.Sprintf("%02d%s", oppNum, suffix), true
}

func validateSeedRunway(rwy seedRunway, magVars map[string]float64) error {
	magVar, ok := magVars[rwy.AerodromeICAO]
	if !ok {
		return fmt.Errorf("%w: %w: %q", ErrInvalidSeedData, errMissingAerodromeICAO, rwy.AerodromeICAO)
	}
	if strings.TrimSpace(rwy.Designator) == "" {
		return fmt.Errorf("%w: empty designator on runway for %q", ErrInvalidSeedData, rwy.AerodromeICAO)
	}
	if len(rwy.Designator) > maxSeedKeyBytes {
		return fmt.Errorf("%w: designator longer than %d bytes on runway for %q",
			ErrInvalidSeedData, maxSeedKeyBytes, rwy.AerodromeICAO)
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
	if d.TORA == nil || *d.TORA <= 0 {
		return fmt.Errorf(
			"%w: missing or non-positive tora on %q %q",
			ErrInvalidSeedData,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	if d.LDA == nil || *d.LDA <= 0 {
		return fmt.Errorf(
			"%w: missing or non-positive lda on %q %q",
			ErrInvalidSeedData,
			rwy.AerodromeICAO,
			rwy.Designator,
		)
	}
	for _, val := range []*int{d.TODA, d.ASDA} {
		if val != nil && *val <= 0 {
			return fmt.Errorf(
				"%w: non-positive declared distance on %q %q",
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

func checkExistingSeedVersion(
	ctx context.Context,
	tx pgx.Tx,
	doc *seedDocument,
	contentHash string,
	lockRow bool,
) (uuid.UUID, bool, error) {
	query := `SELECT id, hash
		 FROM reference.reference_version
		 WHERE source = $1 AND edition = $2`
	if lockRow {
		query += " FOR UPDATE"
	}
	var existingID uuid.UUID
	var existingHash string
	err := tx.QueryRow(
		ctx,
		query,
		doc.Source,
		doc.AiracEdition,
	).Scan(&existingID, &existingHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("failed to query existing seed version: %w", err)
	}

	var cited bool
	err = tx.QueryRow(
		ctx,
		`SELECT EXISTS (
			SELECT 1
			FROM app.snapshot_reference sr
			JOIN app.briefing_snapshot bs ON bs.id = sr.snapshot_id
			WHERE sr.kind = 'reference' AND sr.ref_id = $1
		)`,
		existingID,
	).Scan(&cited)
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("failed to check snapshot citations for seed version: %w", err)
	}
	if !cited {
		return uuid.Nil, false, nil
	}
	if existingHash != contentHash {
		return uuid.Nil, false, fmt.Errorf(
			"%w: edition %q is cited by briefings; publish a new edition such as %q",
			ErrSeedEditionImmutable,
			doc.AiracEdition,
			doc.AiracEdition+"-r2",
		)
	}
	return existingID, true, nil
}

// updateCitedSeedVersion sets what may change on a cited edition: its end date and its attribution.
func updateCitedSeedVersion(
	ctx context.Context,
	tx pgx.Tx,
	versionID uuid.UUID,
	doc *seedDocument,
	validTo time.Time,
) error {
	name, url := doc.attributionColumns()
	if _, err := tx.Exec(
		ctx,
		`UPDATE reference.reference_version
		 SET valid_to = $2,
		     attribution_name = $3,
		     attribution_url = $4,
		     fetched_at = now()
		 WHERE id = $1`,
		versionID,
		validTo,
		name,
		url,
	); err != nil {
		return fmt.Errorf("failed to update the cited seed version: %w", err)
	}
	return nil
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
	attributionName, attributionURL := doc.attributionColumns()
	err = tx.QueryRow(
		ctx,
		`INSERT INTO reference.reference_version (
			id, source, edition, origin, valid_from, valid_to, hash, attribution_name, attribution_url
		 ) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (source, edition) DO UPDATE
		 SET origin = EXCLUDED.origin,
		     valid_from = EXCLUDED.valid_from,
		     valid_to = EXCLUDED.valid_to,
		     hash = EXCLUDED.hash,
		     attribution_name = EXCLUDED.attribution_name,
		     attribution_url = EXCLUDED.attribution_url,
		     fetched_at = now()
		 RETURNING id`,
		id,
		doc.Source,
		doc.AiracEdition,
		doc.Origin,
		validFrom,
		validTo,
		hash,
		attributionName,
		attributionURL,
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
		 ) VALUES ($1, true, $5, $6, $2, $3, now(), now(), $4, NULL)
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
		seedManifestMode,
		seedManifestStatus,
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
			ad.ATSRemarks, fuelGrades, ad.ChartRef, *ad.OwnMETAR, *ad.OwnTAF,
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
		hoursJSON, err := json.Marshal(canonicalSeedStationHours(st.Hours))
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

// checkSeedEditionOrder refuses an edition which is older than the current one: by its start date, or for the same
// start date as a lower revision or an edition which was loaded before. The current edition passes, so that only the
// immutability of cited editions decides about changes to it.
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
	if !validFrom.Equal(currentDate) || doc.AiracEdition == currentEdition {
		return nil
	}

	base, revision := seedRevision(doc.AiracEdition)
	if currentBase, currentRevision := seedRevision(currentEdition); base == currentBase && revision < currentRevision {
		return fmt.Errorf(
			"%w: incoming %q is a lower revision than current %q; pass --allow-older to roll back",
			ErrOlderSeedEdition,
			doc.AiracEdition,
			currentEdition,
		)
	}
	var loaded bool
	if err = tx.QueryRow(
		ctx,
		`SELECT EXISTS (SELECT 1 FROM reference.reference_version WHERE source = $1 AND edition = $2)`,
		doc.Source,
		doc.AiracEdition,
	).Scan(&loaded); err != nil {
		return fmt.Errorf("failed to query loaded seed edition: %w", err)
	}
	if loaded {
		return fmt.Errorf(
			"%w: incoming %q was loaded before and is not the current %q; pass --allow-older to load it anyway",
			ErrOlderSeedEdition,
			doc.AiracEdition,
			currentEdition,
		)
	}
	return nil
}

// seedRevision splits an edition into its base name and the number after a final "-r", 1 without one.
func seedRevision(edition string) (string, int) {
	if i := strings.LastIndex(edition, "-r"); i >= 0 {
		if revision, err := strconv.ParseUint(edition[i+len("-r"):], 10, 31); err == nil {
			return edition[:i], int(revision)
		}
	}
	return edition, 1
}
