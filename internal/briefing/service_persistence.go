package briefing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

type loadedEvalInputs struct {
	nowUTC          time.Time
	etdUTC          time.Time
	effectiveBefore int
	effectiveAfter  int
	refreshWindow   time.Duration
	timeDisplay     string
	seed            SeedInfo
	seedState       SeedSourceState
	minima          MinimaInput
	aircraft        *AircraftInput
	// route is nil for a quick check.
	route      *RoutePreview
	aerodromes []loadedAerodrome
	// shown is the briefing which the flight shows, nil without one.
	shown *SnapshotDetail
}

type loadedAerodrome struct {
	role                  string
	ref                   weather.AerodromeRef
	name                  string
	runways               []crosswind.Runway
	selectedStations      []weather.SelectedStation
	missingPinnedStations []string
	stationsOverLimit     []weather.Station
	// target is the ETD or the arrival time, nil without an arrival time.
	target            *time.Time
	outOfSeed         bool
	sameAsDestination bool
}

// stations returns the stations of all aerodromes, each one once.
func (in loadedEvalInputs) stations() []weather.SelectedStation {
	var out []weather.SelectedStation
	seen := make(map[string]bool)
	for _, ad := range in.aerodromes {
		for _, sel := range ad.selectedStations {
			if !seen[sel.Station.ICAO] {
				seen[sel.Station.ICAO] = true
				out = append(out, sel)
			}
		}
	}
	return out
}

type evaluatedFlight struct {
	evalRes      EvalResult
	flightParams map[string]any
	seedState    SeedSourceState
}

type seedAerodromeBundle struct {
	seedInfo  SeedInfo
	seedState SeedSourceState
	aerodrome sqlc.GetSeedAerodromeByVersionAndICAORow
	runways   []sqlc.ReferenceRunway
	stations  []sqlc.ReferenceStation
}

type storedInputPayload struct {
	StationICAO string   `json:"station_icao,omitempty"`
	RawText     string   `json:"raw_text,omitempty"`
	SameTime    []string `json:"same_time,omitempty"`
	CarriedOver bool     `json:"carried_over,omitempty"`
	Held        bool     `json:"held,omitempty"`
}

type loadedRegRow struct {
	id      uuid.UUID
	regCode string
	typeID  uuid.UUID
	typCode string
	typName string
}

type parsedWeatherReport[T any] struct {
	fetchedAt time.Time
	rawText   string
	parsed    *T
	fetchErr  error
	parseErr  error
}

func (s *Service) evaluateLoaded(
	inputs loadedEvalInputs,
	stationReports []StationReportInput,
) (evaluatedFlight, error) {
	in := buildEvalInput(inputs, stationReports, s.rules, s.maxStations)
	in.Shown = inputs.shown
	evalRes, err := Evaluate(in)
	if err != nil {
		return evaluatedFlight{}, fmt.Errorf("failed to evaluate the flight: %w", err)
	}

	var targetICAO, targetName string
	if inputs.route == nil {
		targetICAO, targetName = inputs.aerodromes[0].ref.ICAO, inputs.aerodromes[0].name
	}
	flightParams := buildFlightParamsMap(
		targetICAO,
		targetName,
		inputs.etdUTC,
		inputs.effectiveBefore,
		inputs.effectiveAfter,
		inputs.aircraft,
	)
	// also without any, so that a briefing which records none is known as an older one
	if inputs.route != nil {
		flightParams[fieldPerfOptions] = inputs.route.PerfOptions
	}
	return evaluatedFlight{
		evalRes:      evalRes,
		flightParams: flightParams,
		seedState:    inputs.seedState,
	}, nil
}

func lockFlightForUpdate(ctx context.Context, q *sqlc.Queries, userID, flightID uuid.UUID) (sqlc.AppFlight, error) {
	row, err := q.GetFlightByIDForUpdate(ctx, sqlc.GetFlightByIDForUpdateParams{
		ID:     flightID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return sqlc.AppFlight{}, ErrFlightNotFound
		}
		return sqlc.AppFlight{}, fmt.Errorf("failed to lock flight: %w", err)
	}
	return row, nil
}

func flightBriefingInputsEqual(a, b sqlc.AppFlight) bool {
	return a.EtdUtc.UTC().Equal(b.EtdUtc.UTC()) &&
		int32PtrEqual(a.EtdBeforeMin, b.EtdBeforeMin) &&
		int32PtrEqual(a.EtdAfterMin, b.EtdAfterMin) &&
		uuidPtrEqual(a.RegistrationID, b.RegistrationID) &&
		strPtrEqual(a.TargetAerodrome, b.TargetAerodrome) &&
		uuidPtrEqual(a.RouteID, b.RouteID) &&
		strPtrEqual(a.AlternateIcao, b.AlternateIcao) &&
		samePerfOptions(a.PerfOptions, b.PerfOptions) &&
		float64PtrEqual(a.AlternateLat, b.AlternateLat) &&
		float64PtrEqual(a.AlternateLon, b.AlternateLon)
}

func int32PtrEqual(a, b *int32) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func float64PtrEqual(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func uuidPtrEqual(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func strPtrEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// verifyFlightSnapshot accepts a snapshot of the flight which is newer than its version floor.
func verifyFlightSnapshot(ctx context.Context, q *sqlc.Queries, flight sqlc.AppFlight, snapshotID uuid.UUID) error {
	snap, err := q.GetSnapshotByID(ctx, sqlc.GetSnapshotByIDParams{ID: snapshotID, UserID: flight.UserID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSnapshotNotFound
		}
		return fmt.Errorf("failed to verify snapshot: %w", err)
	}
	if snap.FlightID != flight.ID || (flight.VersionFloor != nil && snap.VersionNo <= *flight.VersionFloor) {
		return ErrSnapshotNotFound
	}
	return nil
}

func resolveCachedRegistrationLabel(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	regID *uuid.UUID,
	cache map[uuid.UUID]string,
) (string, error) {
	if regID == nil {
		return "", nil
	}
	if label, ok := cache[*regID]; ok {
		return label, nil
	}
	label, err := loadRegistrationLabel(ctx, q, userID, *regID)
	if err != nil {
		return "", err
	}
	cache[*regID] = label
	return label, nil
}

func optionalText(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

func mapListedFlightSummary(r sqlc.ListFlightsByUserRow, regLabel *string) FlightSummary {
	job := joinedJob(r)
	departure, destination := listedRouteEnds(r)
	failure := refreshFailure(r.LatestSnapshotID, r.LastRunState, r.LastRunErrorCode, r.LastRunFinishedAt)
	return FlightSummary{
		Departure:               departure,
		Destination:             destination,
		ID:                      r.ID,
		Title:                   r.Title,
		RouteID:                 r.RouteID,
		TargetAerodrome:         r.TargetAerodrome,
		ETDUTC:                  r.EtdUtc.UTC(),
		ETDBeforeMin:            db.ToIntPtr(r.EtdBeforeMin),
		ETDAfterMin:             db.ToIntPtr(r.EtdAfterMin),
		AlternateICAO:           r.AlternateIcao,
		RegistrationID:          r.RegistrationID,
		Registration:            regLabel,
		Keep:                    r.Keep,
		KeepUntil:               r.KeepUntil,
		BriefedSnapshotID:       r.BriefedSnapshotID,
		BriefedAt:               r.BriefedAt,
		CreatedAt:               r.CreatedAt.UTC(),
		UpdatedAt:               r.UpdatedAt.UTC(),
		LatestSnapshotID:        r.LatestSnapshotID,
		LatestSnapshotCreatedAt: r.LatestSnapshotCreatedAt,
		OldestInputAt:           r.LatestSnapshotOldestInputAt,
		Overall:                 unmarshalDirection(r.LatestSnapshotOverall),
		AutoDirection:           unmarshalDirection(r.LatestSnapshotAutoDirection),
		EarliestGreenStaleAt:    r.EarliestGreenStaleAt,
		EarliestStaleAt:         r.EarliestStaleAt,
		HasExceedsRed:           r.HasExceedsRed,
		Sequence:                r.Sequence,
		VersionFloor:            int(r.VersionFloor),
		Job:                     job,
		Refreshing:              isRefreshing(r.LatestSnapshotID, job),
		RefreshFailed:           failure != nil,
		RefreshFailure:          failure,
		ChangedProfiles: changedProfiles(
			r.MinimaChanged, r.AircraftChanged, r.ReferenceDataChanged, r.CruiseSettingsChanged),
	}
}

// changedProfiles is never nil, so that the answer carries an empty list.
func changedProfiles(minima, aircraft, referenceData, cruiseSettings bool) []string {
	changed := []string{}
	if minima {
		changed = append(changed, ChangedProfilePersonalMinima)
	}
	if aircraft {
		changed = append(changed, ChangedProfileAircraft)
	}
	if referenceData {
		changed = append(changed, ChangedProfileReferenceData)
	}
	if cruiseSettings {
		changed = append(changed, ChangedProfileCruiseSettings)
	}
	return changed
}

func unmarshalDirection(raw []byte) *Direction {
	if len(raw) == 0 {
		return nil
	}
	var dir Direction
	if err := json.Unmarshal(raw, &dir); err != nil {
		return nil
	}
	return &dir
}

// loadEvaluationInputs reads with q and loadBundle, so that a caller inside a transaction stays on its connection.
func (s *Service) loadEvaluationInputs(
	ctx context.Context,
	q *sqlc.Queries,
	loadBundle func(context.Context, string) (seedAerodromeBundle, error),
	userID uuid.UUID,
	aerodromeICAO string,
	etdUTC time.Time,
	etdBeforeMin *int,
	etdAfterMin *int,
	registrationID *uuid.UUID,
	allowDeletedAircraft bool,
	rejectPastWindow bool,
) (loadedEvalInputs, error) {
	inputs, err := s.loadTimeInputs(ctx, q, userID, etdUTC, etdBeforeMin, etdAfterMin, rejectPastWindow)
	if err != nil {
		return loadedEvalInputs{}, err
	}

	bundle, err := loadBundle(ctx, aerodromeICAO)
	if err != nil {
		return loadedEvalInputs{}, err
	}
	inputs.seed, inputs.seedState = bundle.seedInfo, bundle.seedState

	if err = s.loadProfileInputs(ctx, q, userID, registrationID, allowDeletedAircraft, &inputs); err != nil {
		return loadedEvalInputs{}, err
	}

	ad, err := s.loadAerodromeInput(ctx, q, userID, bundle)
	if err != nil {
		return loadedEvalInputs{}, err
	}
	ad.role, ad.target = RoleQuickCheck, &inputs.etdUTC
	inputs.aerodromes = []loadedAerodrome{ad}
	s.limitStations(inputs.aerodromes)
	return inputs, nil
}

func (s *Service) loadTimeInputs(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	etdUTC time.Time,
	etdBeforeMin *int,
	etdAfterMin *int,
	rejectPastWindow bool,
) (loadedEvalInputs, error) {
	nowUTC := s.nowUTC()

	settingsRow, err := db.LoadSettingsOrEnsure(ctx, q, userID)
	if err != nil {
		return loadedEvalInputs{}, err
	}
	effBefore, effAfter := resolveEffectiveWindow(s.rules.Defaults, settingsRow, etdBeforeMin, etdAfterMin)
	if rejectPastWindow && etdUTC.UTC().Add(time.Duration(effAfter)*time.Minute).Before(nowUTC) {
		f := fieldETDUTC
		return loadedEvalInputs{}, &ValidationError{Messages: []profiles.Message{{
			Severity: profiles.SeverityError,
			Code:     "departure_window_ended",
			Field:    &f,
			Message:  reasonPastDepWindow,
		}}}
	}
	return loadedEvalInputs{
		nowUTC:          nowUTC,
		etdUTC:          etdUTC.UTC(),
		effectiveBefore: effBefore,
		effectiveAfter:  effAfter,
		refreshWindow:   s.refreshWindow,
		timeDisplay:     settingsRow.TimeDisplay,
	}, nil
}

func (s *Service) loadProfileInputs(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	registrationID *uuid.UUID,
	allowDeletedAircraft bool,
	inputs *loadedEvalInputs,
) error {
	var err error
	if registrationID != nil {
		inputs.aircraft, err = loadAircraftInput(ctx, q, userID, *registrationID, allowDeletedAircraft)
		if err != nil {
			return err
		}
	}
	inputs.minima, err = loadMinimaInput(ctx, q, userID, s.rules)
	return err
}

// loadAerodromeInput selects the stations of an aerodrome of the reference data, before the station limit.
func (s *Service) loadAerodromeInput(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	bundle seedAerodromeBundle,
) (loadedAerodrome, error) {
	adRow := bundle.aerodrome
	pinRows, err := q.ListStationPins(ctx, sqlc.ListStationPinsParams{
		UserID:        userID,
		AerodromeIcao: &adRow.Icao,
	})
	if err != nil {
		return loadedAerodrome{}, fmt.Errorf("failed to list station pins: %w", err)
	}

	adRef := weather.AerodromeRef{
		ICAO:        adRow.Icao,
		Lat:         adRow.Lat,
		Lon:         adRow.Lon,
		ElevationFt: int(adRow.ElevationFt),
		OwnMetar:    adRow.OwnMetar,
		OwnTaf:      adRow.OwnTaf,
	}
	seedStations := mapSeedStations(ctx, s.logger, bundle.stations)
	validPins, missingPins := partitionStationPins(adRef.ICAO, mapStationPins(pinRows), seedStations)
	return loadedAerodrome{
		ref:     adRef,
		name:    adRow.Name,
		runways: mapSeedRunways(bundle.runways),
		selectedStations: weather.SelectStations(
			adRef,
			validPins,
			seedStations,
			s.rules.ReferenceMaxDistanceNM(),
			s.rules.ReferenceMaxElevDiffFt(),
		),
		missingPinnedStations: missingPins,
	}, nil
}

// limitStations applies the station limit over all aerodromes of a briefing, in flight order.
func (s *Service) limitStations(aerodromes []loadedAerodrome) {
	selections := make([][]weather.SelectedStation, len(aerodromes))
	for i, ad := range aerodromes {
		selections[i] = ad.selectedStations
	}
	kept, left := weather.LimitStations(selections, s.maxStations)
	for i := range aerodromes {
		aerodromes[i].selectedStations = kept[i]
		for _, sel := range left[i] {
			aerodromes[i].stationsOverLimit = append(aerodromes[i].stationsOverLimit, sel.Station)
		}
	}
}

func partitionStationPins(
	aerodromeICAO string,
	pins []weather.StationPin,
	stations []weather.Station,
) ([]weather.StationPin, []string) {
	known := make(map[string]struct{}, len(stations))
	for _, st := range stations {
		known[strings.ToUpper(strings.TrimSpace(st.ICAO))] = struct{}{}
	}

	valid := make([]weather.StationPin, 0, len(pins))
	missing := make([]string, 0)
	seenMissing := make(map[string]struct{})
	for _, p := range pins {
		if !strings.EqualFold(strings.TrimSpace(p.AerodromeICAO), aerodromeICAO) {
			continue
		}
		stICAO := strings.ToUpper(strings.TrimSpace(p.StationICAO))
		if _, ok := known[stICAO]; ok {
			valid = append(valid, p)
			continue
		}
		if _, dup := seenMissing[stICAO]; !dup {
			seenMissing[stICAO] = struct{}{}
			missing = append(missing, stICAO)
		}
	}
	return valid, missing
}

func (s *Service) loadSeedAerodromeBundleTx(
	ctx context.Context,
	aerodromeICAO string,
) (seedAerodromeBundle, error) {
	var bundle seedAerodromeBundle
	err := db.WithReadTx(ctx, s.pool, func(txCtx context.Context, tx pgx.Tx) error {
		var loadErr error
		bundle, loadErr = loadSeedAerodromeBundle(txCtx, sqlc.New(tx), aerodromeICAO)
		return loadErr
	})
	if err != nil {
		return seedAerodromeBundle{}, err
	}
	return bundle, nil
}

func loadSeedAerodromeBundle(
	ctx context.Context,
	q *sqlc.Queries,
	aerodromeICAO string,
) (seedAerodromeBundle, error) {
	var bundle seedAerodromeBundle
	var err error
	bundle.seedInfo, bundle.seedState, err = loadSeedInfo(ctx, q)
	if err != nil {
		return seedAerodromeBundle{}, err
	}
	if bundle.seedInfo.ID == nil {
		return seedAerodromeBundle{}, ErrNoReferenceData
	}

	bundle.aerodrome, err = q.GetSeedAerodromeByVersionAndICAO(
		ctx,
		sqlc.GetSeedAerodromeByVersionAndICAOParams{
			VersionID: *bundle.seedInfo.ID,
			Icao:      aerodromeICAO,
		},
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return seedAerodromeBundle{}, ErrAerodromeNotFound
		}
		return seedAerodromeBundle{}, fmt.Errorf("failed to load aerodrome %q: %w", aerodromeICAO, err)
	}

	bundle.runways, err = q.ListRunwaysByAerodromeID(ctx, bundle.aerodrome.ID)
	if err != nil {
		return seedAerodromeBundle{}, fmt.Errorf("failed to list runways: %w", err)
	}

	bundle.stations, err = q.ListSeedStationsByVersion(ctx, *bundle.seedInfo.ID)
	if err != nil {
		return seedAerodromeBundle{}, fmt.Errorf("failed to list seed stations: %w", err)
	}
	return bundle, nil
}

func resolveEffectiveWindow(
	defaults rules.Defaults,
	settingsRow sqlc.AppSetting,
	etdBeforeMin *int,
	etdAfterMin *int,
) (int, int) {
	effBefore := defaults.ETDBeforeMin
	if settingsRow.EtdBeforeMinDefault != nil {
		effBefore = int(*settingsRow.EtdBeforeMinDefault)
	}
	if etdBeforeMin != nil {
		effBefore = *etdBeforeMin
	}

	effAfter := defaults.ETDAfterMin
	if settingsRow.EtdAfterMinDefault != nil {
		effAfter = int(*settingsRow.EtdAfterMinDefault)
	}
	if etdAfterMin != nil {
		effAfter = *etdAfterMin
	}
	return effBefore, effAfter
}

func (s *Service) fetchAndParseStations(
	ctx context.Context,
	selected []weather.SelectedStation,
	windowStarts map[string]time.Time,
	nowUTC time.Time,
) []StationReportInput {
	reports := make([]StationReportInput, len(selected))
	for i, sel := range selected {
		reports[i] = StationReportInput{Selected: sel}
	}

	type reqTarget struct {
		stationIdx int
		kind       string
	}
	reqs := make([]weather.FetchRequest, 0, len(selected))
	targets := make([]reqTarget, 0, len(selected))

	for i, sel := range selected {
		if sel.Station.SupportsReport(sourceMetar) {
			reqs = append(reqs, weather.FetchRequest{
				StationICAO:   sel.Station.ICAO,
				Kind:          weather.FetchKindMetar,
				MetarInterval: metarInterval(sel.Station),
			})
			targets = append(targets, reqTarget{stationIdx: i, kind: sourceMetar})
		}
		if sel.Station.SupportsReport(sourceTaf) {
			reqs = append(reqs, weather.FetchRequest{
				StationICAO: sel.Station.ICAO, Kind: weather.FetchKindTaf,
				TafHours: sel.Station.Hours.Taf, TafValidityH: sel.Station.TafValidityH,
				TafDelay: s.rules.TafPublicationDelay(), Country: sel.Station.Country,
			})
			targets = append(targets, reqTarget{stationIdx: i, kind: sourceTaf})
		}
	}

	if len(reqs) == 0 || s.weather == nil {
		return reports
	}

	fetchCtx, cancelFetch := context.WithTimeout(ctx, s.effectiveFetchDeadline())
	defer cancelFetch()

	results, errs := s.weather.FetchBatch(fetchCtx, reqs)
	for i, target := range targets {
		res := results[i]
		fetchErr := errs[i]
		rep := &reports[target.stationIdx]

		if target.kind == sourceMetar {
			s.applyMetarFetchResult(ctx, rep, res, fetchErr, nowUTC)
		} else {
			s.applyTafFetchResult(ctx, rep, res, fetchErr, nowUTC)
		}
	}
	s.fetchReplacedTafs(ctx, fetchCtx, reports, windowStarts, nowUTC)
	return reports
}

// fetchReplacedTafs asks for the TAF valid now of each station whose newest one starts after now and after the
// earliest window which uses the station. The window itself is never sent.
func (s *Service) fetchReplacedTafs(
	ctx, fetchCtx context.Context,
	reports []StationReportInput,
	windowStarts map[string]time.Time,
	nowUTC time.Time,
) {
	var reqs []weather.FetchRequest
	var targets []int
	for i, rep := range reports {
		taf := rep.Taf
		start, used := windowStarts[rep.Selected.Station.ICAO]
		if !used || taf == nil || taf.IsNil || taf.IsCanceled {
			continue
		}
		if taf.ValidFromUTC.After(nowUTC) && taf.ValidFromUTC.After(start) {
			reqs = append(reqs, weather.FetchRequest{
				StationICAO: rep.Selected.Station.ICAO, Kind: weather.FetchKindTaf, ReplacedAt: taf.ValidFromUTC,
			})
			targets = append(targets, i)
		}
	}
	if len(reqs) == 0 {
		return
	}
	results, errs := s.weather.FetchBatch(fetchCtx, reqs)
	for i, target := range targets {
		reports[target].Replaced = s.readReplacedTaf(ctx, reqs[i].StationICAO, results[i], errs[i], nowUTC)
	}
}

// windowStarts gives the earliest window start of the aerodromes which use each station.
func (s *Service) windowStarts(in loadedEvalInputs) map[string]time.Time {
	out := map[string]time.Time{}
	for _, ad := range buildEvalInput(in, nil, s.rules, s.maxStations).Aerodromes {
		if ad.WindowStart.IsZero() {
			continue
		}
		for _, station := range ad.Stations {
			icao := station.Selected.Station.ICAO
			if start, ok := out[icao]; !ok || ad.WindowStart.Before(start) {
				out[icao] = ad.WindowStart
			}
		}
	}
	return out
}

// metarInterval is zero for a station without a schedule, which selects the default of the weather client.
func metarInterval(station weather.Station) time.Duration {
	if station.Hours.Metar == nil {
		return 0
	}
	return time.Duration(station.Hours.Metar.IntervalMin) * time.Minute
}

func applyWeatherFetch[T any](
	ctx context.Context,
	s *Service,
	stationICAO string,
	kind string,
	res weather.FetchResult,
	fetchErr error,
	nowUTC time.Time,
	parseFn func(string, time.Time) (*T, error),
	inspectFn func(*T) (string, int),
) parsedWeatherReport[T] {
	fetchedAt := res.FetchedAt
	if fetchedAt.IsZero() {
		fetchedAt = nowUTC
	}
	out := parsedWeatherReport[T]{fetchedAt: fetchedAt}
	if fetchErr != nil {
		out.fetchErr = fetchErr
		s.logger.WarnContext(ctx, kind+" fetch failed",
			slog.String(logging.KeyStation, stationICAO),
			slog.Any(logging.KeyError, fetchErr),
		)
		return out
	}
	if res.Status != weather.FetchStatusOK || strings.TrimSpace(res.RawText) == "" {
		return out
	}
	out.rawText = res.RawText
	parsed, parseErr := parseFn(res.RawText, nowUTC)
	if parseErr != nil {
		out.parseErr = parseErr
		s.logger.WarnContext(ctx, kind+" parse failed",
			slog.String(logging.KeyStation, stationICAO),
			slog.Any(logging.KeyError, parseErr),
		)
		return out
	}
	out.parsed = parsed
	reportKind, unknownCount := inspectFn(parsed)
	if s.weatherMetrics != nil && unknownCount > 0 {
		s.weatherMetrics.RecordUnknownTokens(reportKind, unknownCount)
	}
	return out
}

func (s *Service) applyMetarFetchResult(
	ctx context.Context,
	rep *StationReportInput,
	res weather.FetchResult,
	fetchErr error,
	nowUTC time.Time,
) {
	outcome := applyWeatherFetch(
		ctx,
		s,
		rep.Selected.Station.ICAO,
		sourceMetar,
		res,
		fetchErr,
		nowUTC,
		weather.SelectLatestMetar,
		func(m *weather.Metar) (string, int) {
			return m.ReportKind, len(m.UnrecognizedTokens) + len(m.SkippedUnparseableLines)
		},
	)
	rep.MetarFetched = true
	rep.MetarFetchedAt = outcome.fetchedAt
	rep.MetarFetchErr = outcome.fetchErr
	rep.MetarRaw = outcome.rawText
	rep.MetarParseErr = outcome.parseErr
	rep.Metar = outcome.parsed
}

func (s *Service) applyTafFetchResult(
	ctx context.Context,
	rep *StationReportInput,
	res weather.FetchResult,
	fetchErr error,
	nowUTC time.Time,
) {
	outcome := applyWeatherFetch(
		ctx,
		s,
		rep.Selected.Station.ICAO,
		sourceTaf,
		res,
		fetchErr,
		nowUTC,
		weather.SelectLatestTaf,
		func(t *weather.Taf) (string, int) {
			return t.ReportKind, len(t.UnrecognizedTokens) + len(t.SkippedUnparseableLines)
		},
	)
	rep.TafFetched = true
	rep.TafFetchedAt = outcome.fetchedAt
	rep.TafFetchErr = outcome.fetchErr
	rep.TafRaw = outcome.rawText
	rep.TafParseErr = outcome.parseErr
	rep.Taf = outcome.parsed
}

func buildEvalInput(
	in loadedEvalInputs,
	reports []StationReportInput,
	loadedRules *rules.Rules,
	stationLimit int,
) EvalInput {
	byStation := make(map[string]StationReportInput, len(reports))
	for _, report := range reports {
		byStation[report.Selected.Station.ICAO] = report
	}
	wStart := in.etdUTC.Add(-time.Duration(in.effectiveBefore) * time.Minute)
	wEnd := in.etdUTC.Add(time.Duration(in.effectiveAfter) * time.Minute)

	out := EvalInput{
		NowUTC:              in.nowUTC,
		FlightKind:          FlightKindQuickCheck,
		ETD:                 in.etdUTC,
		ETDBeforeMin:        in.effectiveBefore,
		ETDAfterMin:         in.effectiveAfter,
		RefreshWindow:       in.refreshWindow,
		PastDepartureWindow: wEnd.Before(in.nowUTC),
		TimeDisplay:         in.timeDisplay,
		Seed:                in.seed,
		Minima:              in.minima,
		Aircraft:            in.aircraft,
		StationLimit:        stationLimit,
		Rules:               loadedRules,
	}
	if in.route != nil {
		out.FlightKind = FlightKindRoute
	}
	for _, ad := range in.aerodromes {
		input := AerodromeEvalInput{
			Role:                  ad.role,
			Aerodrome:             ad.ref,
			Name:                  ad.name,
			Runways:               ad.runways,
			MissingPinnedStations: ad.missingPinnedStations,
			StationsOverLimit:     ad.stationsOverLimit,
			OutOfSeed:             ad.outOfSeed,
			NoArrivalTime:         ad.target == nil,
			SameAsDestination:     ad.sameAsDestination,
		}
		if ad.target != nil {
			window, core := time.Duration(loadedRules.Defaults.ETAWindowMin)*time.Minute,
				time.Duration(loadedRules.Defaults.CoreETAWindowMin)*time.Minute
			input.TargetTime = ad.target.UTC()
			input.WindowStart, input.WindowEnd = input.TargetTime.Add(-window), input.TargetTime.Add(window)
			input.CoreStart, input.CoreEnd = input.TargetTime.Add(-core), input.TargetTime.Add(core)
		}
		if ad.role == RoleQuickCheck || ad.role == RoleDeparture {
			input.WindowStart, input.WindowEnd = wStart, wEnd
			input.CoreStart, input.CoreEnd = wStart, wEnd
		}
		// the fetched report is shared, category and distance belong to the aerodrome
		for _, sel := range ad.selectedStations {
			report := byStation[sel.Station.ICAO]
			report.Selected = sel
			input.Stations = append(input.Stations, report)
		}
		out.Aerodromes = append(out.Aerodromes, input)
	}
	return out
}

func appendNextSnapshotTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	flightID uuid.UUID,
	trigger string,
	appVersion string,
	flightParams map[string]any,
	evalRes EvalResult,
	seedState SeedSourceState,
) (uuid.UUID, int64, error) {
	nextVer, err := q.GetNextSnapshotVersionNo(ctx, sqlc.GetNextSnapshotVersionNoParams{
		FlightID: flightID,
		UserID:   userID,
	})
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("failed to compute next snapshot version: %w", err)
	}

	var supersedesID *uuid.UUID
	prev, prevErr := q.GetLatestSnapshotByFlightID(ctx, sqlc.GetLatestSnapshotByFlightIDParams{
		FlightID: flightID,
		UserID:   userID,
	})
	if prevErr == nil {
		id := prev.ID
		supersedesID = &id
	} else if !errors.Is(prevErr, pgx.ErrNoRows) {
		return uuid.Nil, 0, fmt.Errorf("failed to load previous snapshot: %w", prevErr)
	}

	snap, sequence, err := persistSnapshotTx(
		ctx,
		q,
		mustUUIDv7(),
		flightID,
		nextVer,
		supersedesID,
		trigger,
		appVersion,
		flightParams,
		evalRes,
		seedState,
	)
	return snap.ID, sequence, err
}

func persistSnapshotTx(
	ctx context.Context,
	q *sqlc.Queries,
	snapshotID uuid.UUID,
	flightID uuid.UUID,
	versionNo int32,
	supersedesID *uuid.UUID,
	trigger string,
	appVersion string,
	flightParams map[string]any,
	evalRes EvalResult,
	seedState SeedSourceState,
) (sqlc.AppBriefingSnapshot, int64, error) {
	// lock order: the sequence row comes before the shared seed advisory lock
	sequence, err := q.UpsertFlightBriefingSequence(ctx, flightID)
	if err != nil {
		return sqlc.AppBriefingSnapshot{}, 0, fmt.Errorf("failed to raise briefing sequence: %w", err)
	}
	if err = verifySeedStateForSnapshotTx(ctx, q, seedState); err != nil {
		return sqlc.AppBriefingSnapshot{}, 0, err
	}
	overallBytes, err := json.Marshal(evalRes.Overall)
	if err != nil {
		return sqlc.AppBriefingSnapshot{}, 0, fmt.Errorf("failed to marshal overall direction: %w", err)
	}
	autoDirBytes, err := json.Marshal(evalRes.AutoDirection)
	if err != nil {
		return sqlc.AppBriefingSnapshot{}, 0, fmt.Errorf("failed to marshal auto direction: %w", err)
	}
	inputsStatusBytes, err := json.Marshal(evalRes.InputsStatus)
	if err != nil {
		return sqlc.AppBriefingSnapshot{}, 0, fmt.Errorf("failed to marshal inputs status: %w", err)
	}
	flightParamsBytes, err := json.Marshal(flightParams)
	if err != nil {
		return sqlc.AppBriefingSnapshot{}, 0, fmt.Errorf("failed to marshal flight params: %w", err)
	}
	computedBytes, err := json.Marshal(evalRes.Computed)
	if err != nil {
		return sqlc.AppBriefingSnapshot{}, 0, fmt.Errorf("failed to marshal computed metadata: %w", err)
	}

	snapRow, err := q.CreateBriefingSnapshot(ctx, sqlc.CreateBriefingSnapshotParams{
		ID:            snapshotID,
		FlightID:      flightID,
		VersionNo:     versionNo,
		SupersedesID:  supersedesID,
		Trigger:       trigger,
		Overall:       overallBytes,
		AutoDirection: autoDirBytes,
		InputsStatus:  inputsStatusBytes,
		FlightParams:  flightParamsBytes,
		Computed:      computedBytes,
		AppVersion:    appVersion,
		OldestInputAt: evalRes.OldestInputAt,
	})
	if err != nil {
		return sqlc.AppBriefingSnapshot{}, 0, fmt.Errorf("failed to create briefing snapshot: %w", err)
	}

	if err = persistSnapshotChildrenTx(ctx, q, snapshotID, evalRes); err != nil {
		return sqlc.AppBriefingSnapshot{}, 0, err
	}
	return snapRow, sequence, nil
}

func verifySeedStateForSnapshotTx(
	ctx context.Context,
	q *sqlc.Queries,
	evaluated SeedSourceState,
) error {
	if err := q.AcquireSeedAdvisoryLockShared(ctx, db.SeedAdvisoryLockKey); err != nil {
		return fmt.Errorf("failed to acquire shared seed advisory lock: %w", err)
	}
	row, err := q.GetCurrentSeedStateForVerification(ctx)
	var current SeedSourceState
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("failed to verify active reference seed state: %w", err)
		}
		current = SeedSourceState{Exists: false}
	} else {
		current = SeedSourceState{
			Exists:           true,
			Enabled:          row.Enabled,
			Status:           row.Status,
			CurrentVersionID: row.CurrentVersionID,
			Hash:             row.Hash,
			ValidTo:          row.ValidTo,
		}
	}
	if !seedStatesEqual(evaluated, current) {
		return fmt.Errorf("%w: reference seed state changed concurrently", ErrConflict)
	}
	return nil
}

func seedStatesEqual(a, b SeedSourceState) bool {
	if a.Exists != b.Exists {
		return false
	}
	if !a.Exists {
		return true
	}
	return a.Enabled == b.Enabled &&
		a.Status == b.Status &&
		uuidPtrEqual(a.CurrentVersionID, b.CurrentVersionID) &&
		strPtrEqual(a.Hash, b.Hash) &&
		equalDatePtr(a.ValidTo, b.ValidTo)
}

func equalDatePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return truncateToUTCDate(*a).Equal(truncateToUTCDate(*b))
}

func persistSnapshotChildrenTx(
	ctx context.Context,
	q *sqlc.Queries,
	snapshotID uuid.UUID,
	evalRes EvalResult,
) error {
	if err := persistSnapshotInputsTx(ctx, q, snapshotID, evalRes.Inputs); err != nil {
		return err
	}
	if err := persistSnapshotReferencesTx(ctx, q, snapshotID, evalRes.References); err != nil {
		return err
	}
	if err := persistSnapshotFindingsTx(ctx, q, snapshotID, evalRes.Findings); err != nil {
		return err
	}
	return persistSnapshotNotCheckedTx(ctx, q, snapshotID, evalRes.NotChecked)
}

func persistSnapshotInputsTx(
	ctx context.Context,
	q *sqlc.Queries,
	snapshotID uuid.UUID,
	inputs []SnapshotInput,
) error {
	for _, inp := range inputs {
		payloadBytes, err := encodeInputPayload(inp)
		if err != nil {
			return err
		}
		if _, err = q.CreateSnapshotInput(ctx, sqlc.CreateSnapshotInputParams{
			ID:              inp.ID,
			SnapshotID:      snapshotID,
			Source:          inp.Source,
			Subject:         inp.Subject,
			IssuedAt:        inp.IssuedAt,
			ValidFrom:       inp.ValidFrom,
			ValidTo:         inp.ValidTo,
			FetchedAt:       inp.FetchedAt.UTC(),
			Status:          inp.Status,
			ExpectedAt:      inp.ExpectedAt,
			Payload:         payloadBytes,
			DistanceNm:      inp.DistanceNM,
			BearingDeg:      db.ToInt32Ptr(inp.BearingDeg),
			ElevDiffFt:      db.ToInt32Ptr(inp.ElevDiffFt),
			StationCategory: inp.StationCategory,
			SubjectRole:     inp.SubjectRole,
		}); err != nil {
			return fmt.Errorf("failed to persist snapshot input: %w", err)
		}
	}
	return nil
}

func persistSnapshotReferencesTx(
	ctx context.Context,
	q *sqlc.Queries,
	snapshotID uuid.UUID,
	refs []SnapshotReference,
) error {
	for _, ref := range refs {
		if _, err := q.CreateSnapshotReference(ctx, sqlc.CreateSnapshotReferenceParams{
			ID:         ref.ID,
			SnapshotID: snapshotID,
			Kind:       ref.Kind,
			RefID:      ref.RefID,
			Label:      ref.Label,
			Hash:       ref.Hash,
			Unverified: ref.Unverified,
		}); err != nil {
			return fmt.Errorf("failed to persist snapshot reference: %w", err)
		}
	}
	return nil
}

func persistSnapshotFindingsTx(
	ctx context.Context,
	q *sqlc.Queries,
	snapshotID uuid.UUID,
	findings []Finding,
) error {
	for _, f := range findings {
		valsBytes, err := json.Marshal(f.Values)
		if err != nil {
			return fmt.Errorf("failed to marshal finding values: %w", err)
		}
		if len(valsBytes) == 0 || string(valsBytes) == "null" {
			valsBytes = []byte("{}")
		}
		inputIDs := f.InputIDs
		if inputIDs == nil {
			inputIDs = []uuid.UUID{}
		}
		if _, err = q.CreateFinding(ctx, sqlc.CreateFindingParams{
			ID:          f.ID,
			SnapshotID:  snapshotID,
			Kind:        f.Kind,
			CheckCode:   f.CheckCode,
			NoteID:      f.NoteID,
			Subject:     f.Subject,
			Rating:      f.Rating,
			SubType:     f.SubType,
			Basis:       f.Basis,
			Reason:      f.Reason,
			Values:      valsBytes,
			ExceedsRed:  f.ExceedsRed,
			StaleAt:     f.StaleAt,
			InputIds:    inputIDs,
			SubjectRole: f.SubjectRole,
		}); err != nil {
			return fmt.Errorf("failed to persist finding: %w", err)
		}
	}
	return nil
}

func persistSnapshotNotCheckedTx(
	ctx context.Context,
	q *sqlc.Queries,
	snapshotID uuid.UUID,
	items []NotCheckedItem,
) error {
	for _, nc := range items {
		if _, err := q.CreateNotCheckedItem(ctx, sqlc.CreateNotCheckedItemParams{
			ID:          nc.ID,
			SnapshotID:  snapshotID,
			Item:        nc.Item,
			Reason:      nc.Reason,
			ResolvesAt:  nc.ResolvesAt,
			Subject:     nc.Subject,
			SubjectRole: nc.SubjectRole,
		}); err != nil {
			return fmt.Errorf("failed to persist not-checked item: %w", err)
		}
	}
	return nil
}

func (s *Service) loadFlightDetailTx(ctx context.Context, userID, flightID uuid.UUID) (FlightDetail, error) {
	var detail FlightDetail
	// one view of the data: an old snapshot with a newer sequence would pass as the current briefing
	err := db.WithReadTx(ctx, s.pool, func(txCtx context.Context, tx pgx.Tx) error {
		tq := sqlc.New(tx)
		flight, getErr := tq.GetFlightByID(txCtx, sqlc.GetFlightByIDParams{ID: flightID, UserID: userID})
		if getErr != nil {
			if errors.Is(getErr, pgx.ErrNoRows) {
				return ErrFlightNotFound
			}
			return fmt.Errorf("failed to get flight: %w", getErr)
		}
		var loadErr error
		detail, loadErr = loadFlightDetailInTx(txCtx, tq, userID, flight, s.refreshWindow)
		return loadErr
	})
	if err != nil {
		return FlightDetail{}, err
	}
	return detail, nil
}

func loadFlightDetailInTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	flight sqlc.AppFlight,
	refreshWindow time.Duration,
) (FlightDetail, error) {
	var regLabel *string
	if flight.RegistrationID != nil {
		loaded, err := loadRegistrationLabel(ctx, q, userID, *flight.RegistrationID)
		if err != nil {
			return FlightDetail{}, err
		}
		regLabel = optionalText(loaded)
	}

	var latestSnap *SnapshotDetail
	latestRow, err := q.GetLatestSnapshotByFlightID(ctx, sqlc.GetLatestSnapshotByFlightIDParams{
		FlightID: flight.ID,
		UserID:   userID,
	})
	if err == nil {
		loaded, loadErr := loadSnapshotDetail(ctx, q, userID, latestRow)
		if loadErr != nil {
			return FlightDetail{}, loadErr
		}
		loaded.CheckedInTime = checkedInTime(
			loaded.Computed,
			oldestCarried(loaded.Inputs),
			flight.EtdUtc,
			refreshWindow,
		)
		latestSnap = &loaded
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return FlightDetail{}, fmt.Errorf("failed to load latest snapshot: %w", err)
	}

	changes, err := loadChangeSinceMarkTx(ctx, q, userID, flight.BriefedSnapshotID, latestSnap)
	if err != nil {
		return FlightDetail{}, err
	}

	summary := mapFlightSummary(flight, regLabel, latestSnap)
	status, err := loadStatus(ctx, q, userID, flight.ID)
	if err != nil {
		return FlightDetail{}, err
	}
	summary.Sequence = status.Sequence
	summary.VersionFloor = status.VersionFloor
	summary.Job = status.Job
	summary.Refreshing = status.Refreshing
	summary.RefreshFailed = status.RefreshFailed
	summary.RefreshFailure = status.RefreshFailure

	rows, err := q.ListFlightsByUser(ctx, sqlc.ListFlightsByUserParams{UserID: userID, FlightID: &flight.ID, Limit: 1})
	if err != nil {
		return FlightDetail{}, fmt.Errorf("failed to load changed profiles: %w", err)
	}
	if len(rows) != 1 {
		return FlightDetail{}, ErrFlightNotFound
	}
	summary.ChangedProfiles = changedProfiles(
		rows[0].MinimaChanged, rows[0].AircraftChanged, rows[0].ReferenceDataChanged, rows[0].CruiseSettingsChanged)
	summary.Departure, summary.Destination = listedRouteEnds(rows[0])

	var route *RoutePreview
	if flight.RouteID != nil {
		loaded, loadErr := loadDetailRoute(ctx, q, userID, flight)
		if loadErr != nil {
			return FlightDetail{}, loadErr
		}
		route = &loaded
	}

	return FlightDetail{
		Route:           route,
		Flight:          summary,
		LatestSnapshot:  latestSnap,
		ChangeSinceMark: changes,
		Description:     flight.Description,
	}, nil
}

func loadChangeSinceMarkTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	briefedSnapshotID *uuid.UUID,
	latestSnap *SnapshotDetail,
) ([]SnapshotChangeItem, error) {
	if latestSnap == nil || briefedSnapshotID == nil || *briefedSnapshotID == latestSnap.ID {
		return []SnapshotChangeItem{}, nil
	}

	markedRow, err := q.GetSnapshotByID(ctx, sqlc.GetSnapshotByIDParams{
		ID:     *briefedSnapshotID,
		UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return []SnapshotChangeItem{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load marked snapshot: %w", err)
	}

	markedSnap, err := loadSnapshotDetail(ctx, q, userID, markedRow)
	if err != nil {
		return nil, fmt.Errorf("failed to load marked snapshot details: %w", err)
	}
	return ComputeChangeSinceMark(markedSnap, *latestSnap), nil
}

func loadSnapshotDetail(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	row sqlc.AppBriefingSnapshot,
) (SnapshotDetail, error) {
	var overall Direction
	if err := json.Unmarshal(row.Overall, &overall); err != nil {
		return SnapshotDetail{}, fmt.Errorf("failed to decode snapshot overall direction: %w", err)
	}
	var autoDir Direction
	if err := json.Unmarshal(row.AutoDirection, &autoDir); err != nil {
		return SnapshotDetail{}, fmt.Errorf("failed to decode snapshot auto direction: %w", err)
	}
	var inputsStatus InputsStatus
	if len(row.InputsStatus) > 0 {
		if err := json.Unmarshal(row.InputsStatus, &inputsStatus); err != nil {
			return SnapshotDetail{}, fmt.Errorf("failed to decode snapshot inputs status: %w", err)
		}
	}
	if inputsStatus.MissingInputs == nil {
		inputsStatus.MissingInputs = []InputsStatusMissingItem{}
	}

	var flightParams map[string]any
	if len(row.FlightParams) > 0 {
		_ = json.Unmarshal(row.FlightParams, &flightParams)
	}
	var computed map[string]any
	if len(row.Computed) > 0 {
		_ = json.Unmarshal(row.Computed, &computed)
	}

	aerodromes, deciding, err := takeRouteRatings(row.Computed, computed)
	if err != nil {
		return SnapshotDetail{}, err
	}

	inputRows, err := q.ListSnapshotInputs(ctx, sqlc.ListSnapshotInputsParams{SnapshotID: row.ID, UserID: userID})
	if err != nil {
		return SnapshotDetail{}, fmt.Errorf("failed to list snapshot inputs: %w", err)
	}
	refRows, err := q.ListSnapshotReferences(ctx, sqlc.ListSnapshotReferencesParams{SnapshotID: row.ID, UserID: userID})
	if err != nil {
		return SnapshotDetail{}, fmt.Errorf("failed to list snapshot references: %w", err)
	}
	findingRows, err := q.ListSnapshotFindings(ctx, sqlc.ListSnapshotFindingsParams{SnapshotID: row.ID, UserID: userID})
	if err != nil {
		return SnapshotDetail{}, fmt.Errorf("failed to list snapshot findings: %w", err)
	}
	ncRows, err := q.ListSnapshotNotCheckedItems(ctx, sqlc.ListSnapshotNotCheckedItemsParams{
		SnapshotID: row.ID,
		UserID:     userID,
	})
	if err != nil {
		return SnapshotDetail{}, fmt.Errorf("failed to list snapshot not-checked items: %w", err)
	}

	inputs := mapDBSnapshotInputs(inputRows)
	refs := mapDBSnapshotReferences(refRows, computed)
	findings := mapDBFindings(findingRows)
	SortFindings(findings)
	notChecked := mapDBNotCheckedItems(ncRows)

	return SnapshotDetail{
		ID:            row.ID,
		CreatedAt:     row.CreatedAt.UTC(),
		Trigger:       row.Trigger,
		Overall:       overall,
		AutoDirection: autoDir,
		InputsStatus:  inputsStatus,
		FlightParams:  flightParams,
		Computed:      computed,
		OldestInputAt: row.OldestInputAt,
		Inputs:        inputs,
		Findings:      findings,
		NotChecked:    notChecked,
		References:    refs,
		Aerodromes:    aerodromes,
		Deciding:      deciding,
		Sources:       snapshotSources(inputs, refs, aerodromes),
	}, nil
}

// takeRouteRatings reads the aerodromes of a route snapshot and removes them from computed, as the answer has
// fields of its own for them.
func takeRouteRatings(raw []byte, computed map[string]any) ([]AerodromeRating, *DecidingAerodrome, error) {
	var ratings struct {
		Aerodromes []AerodromeRating  `json:"aerodromes"`
		Deciding   *DecidingAerodrome `json:"deciding"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &ratings); err != nil {
			return nil, nil, fmt.Errorf("failed to decode snapshot aerodromes: %w", err)
		}
	}
	delete(computed, computedAerodromes)
	delete(computed, computedDeciding)
	return ratings.Aerodromes, ratings.Deciding, nil
}

func lockActiveRegistrationForFlight(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	regID uuid.UUID,
) error {
	reg, err := q.GetRegistrationByIDForKeyShare(ctx, sqlc.GetRegistrationByIDForKeyShareParams{
		ID:     regID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRegistrationNotFound
		}
		return fmt.Errorf("failed to lock registration: %w", err)
	}
	if !reg.Active {
		return ErrInactiveRegistration
	}
	return nil
}

func loadAircraftInput(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	registrationID uuid.UUID,
	allowDeleted bool,
) (*AircraftInput, error) {
	reg, err := loadRegistrationRow(ctx, q, userID, registrationID, allowDeleted)
	if err != nil {
		return nil, err
	}

	typeRev, err := q.GetLatestAircraftTypeRevisionIncludingDeleted(
		ctx,
		sqlc.GetLatestAircraftTypeRevisionIncludingDeletedParams{
			TypeID: reg.typeID,
			UserID: userID,
		},
	)
	if err != nil {
		return nil, aircraftRevisionError("aircraft type", err)
	}

	regRev, err := q.GetLatestRegistrationRevisionIncludingDeleted(
		ctx,
		sqlc.GetLatestRegistrationRevisionIncludingDeletedParams{
			RegistrationID: reg.id,
			UserID:         userID,
		},
	)
	if err != nil {
		return nil, aircraftRevisionError("registration", err)
	}

	var typeData profiles.AircraftTypeData
	if err = json.Unmarshal(typeRev.Data, &typeData); err != nil {
		return nil, fmt.Errorf("failed to decode aircraft type revision data: %w", err)
	}

	var regData profiles.RegistrationData
	if err = json.Unmarshal(regRev.Data, &regData); err != nil {
		return nil, fmt.Errorf("failed to decode registration revision data: %w", err)
	}
	rawPreferred, err := q.GetRegistrationPerfOptions(ctx, sqlc.GetRegistrationPerfOptionsParams{
		ID: reg.id, UserID: userID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to load the preferred cruise settings: %w", err)
	}
	preferred, err := DecodePerfOptions(rawPreferred)
	if err != nil {
		return nil, err
	}
	return &AircraftInput{
		TypeID:               reg.typeID,
		PreferredPerfOptions: preferred,
		RegistrationID:       reg.id,
		Registration:         reg.regCode,
		TypeCode:             reg.typCode,
		TypeName:             reg.typName,
		TypeRevID:            typeRev.ID,
		TypeRevHash:          typeRev.DataHash,
		TypeUnverified:       typeRev.Status == statusUnverified,
		RegRevID:             regRev.ID,
		RegRevHash:           regRev.DataHash,
		RegUnverified:        regRev.Status == statusUnverified,
		MaxDemoCrosswindKt:   typeData.Limitations.MaxDemonstratedCrosswindKt,
		CruiseDefault:        typeData.CruiseDefault,
		CruiseProfiles:       typeData.CruiseProfiles,
	}, nil
}

func loadRegistrationRow(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	registrationID uuid.UUID,
	allowDeleted bool,
) (loadedRegRow, error) {
	if allowDeleted {
		row, err := q.GetRegistrationByIDIncludingDeleted(ctx, sqlc.GetRegistrationByIDIncludingDeletedParams{
			ID:     registrationID,
			UserID: userID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return loadedRegRow{}, ErrRegistrationNotFound
			}
			return loadedRegRow{}, fmt.Errorf("failed to load registration: %w", err)
		}
		return loadedRegRow{
			id:      row.ID,
			regCode: row.Registration,
			typeID:  row.TypeID,
			typCode: row.TypeCode,
			typName: row.TypeName,
		}, nil
	}

	row, err := q.GetRegistrationByID(ctx, sqlc.GetRegistrationByIDParams{
		ID:     registrationID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return loadedRegRow{}, ErrRegistrationNotFound
		}
		return loadedRegRow{}, fmt.Errorf("failed to load registration: %w", err)
	}
	if !row.Active {
		return loadedRegRow{}, ErrInactiveRegistration
	}
	return loadedRegRow{
		id:      row.ID,
		regCode: row.Registration,
		typeID:  row.TypeID,
		typCode: row.TypeCode,
		typName: row.TypeName,
	}, nil
}

// aircraftRevisionError returns the error of a revision which could not be read. An aircraft is saved together with
// its first revision, so one without a revision was deleted after its registration was read.
func aircraftRevisionError(kind string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRegistrationNotFound
	}
	return fmt.Errorf("failed to load %s revision: %w", kind, err)
}

func loadMinimaInput(ctx context.Context, q *sqlc.Queries, userID uuid.UUID, r *rules.Rules) (MinimaInput, error) {
	revs, err := q.GetLatestPersonalMinimaRevisions(ctx, userID)
	if err != nil {
		return MinimaInput{}, fmt.Errorf("failed to load personal minima: %w", err)
	}
	if len(revs) == 0 {
		return MinimaInput{Data: defaultPersonalMinimaFromRules(r)}, nil
	}
	var data profiles.PersonalMinimaData
	if err = json.Unmarshal(revs[0].Data, &data); err != nil {
		return MinimaInput{}, fmt.Errorf("failed to decode personal minima: %w", err)
	}
	revID := revs[0].ID
	return MinimaInput{
		RevID: &revID,
		Hash:  revs[0].DataHash,
		Data:  data.PersonalMinima,
	}, nil
}

func defaultPersonalMinimaFromRules(r *rules.Rules) profiles.PersonalMinimaThresholds {
	pd := r.PersonalDefaults
	return profiles.PersonalMinimaThresholds{
		CeilingAALGreenMinFt:        pd.CeilingGreenMinFt,
		VisibilityGreenMinKm:        pd.VisibilityGreenMinKm,
		CrosswindGreenMaxKt:         int(math.Round(pd.CrosswindGreenMaxKt)),
		TailwindGreenMaxKt:          int(math.Round(pd.TailwindGreenMaxKt)),
		SurfaceWindGreenMaxKt:       int(math.Round(pd.SurfaceWindGreenMaxKt)),
		GustSpreadGreenMaxKt:        int(math.Round(pd.GustSpreadGreenMaxKt)),
		TempDewpointSpreadGreenMinC: pd.DewpointSpreadGreenMinC,
	}
}

func loadSeedInfo(ctx context.Context, q *sqlc.Queries) (SeedInfo, SeedSourceState, error) {
	row, err := q.GetCurrentSeedVersion(ctx)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SeedInfo{Enabled: false, Status: InputStatusMissing}, SeedSourceState{Exists: false}, nil
		}
		return SeedInfo{}, SeedSourceState{}, fmt.Errorf("failed to load active seed version: %w", err)
	}
	info := SeedInfo{
		ID:        row.CurrentVersionID,
		Enabled:   row.Enabled,
		Status:    row.Status,
		ValidFrom: row.ValidFrom,
		ValidTo:   row.ValidTo,
	}
	if row.Edition != nil {
		info.Edition = *row.Edition
	}
	if row.Hash != nil {
		info.Hash = *row.Hash
	}
	state := SeedSourceState{
		Exists:           true,
		Enabled:          row.Enabled,
		Status:           row.Status,
		CurrentVersionID: row.CurrentVersionID,
		Hash:             row.Hash,
		ValidTo:          row.ValidTo,
	}
	return info, state, nil
}

func loadPilotHomeBase(ctx context.Context, q *sqlc.Queries, userID uuid.UUID) (string, bool, error) {
	row, err := q.GetLatestPilotProfileRevision(ctx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("failed to load pilot profile: %w", err)
	}
	var data profiles.PilotData
	if err = json.Unmarshal(row.Data, &data); err != nil {
		return "", false, fmt.Errorf("failed to decode pilot profile: %w", err)
	}
	if data.HomeBase == nil {
		return "", false, nil
	}
	return *data.HomeBase, true, nil
}

func loadRegistrationLabel(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	regID uuid.UUID,
) (string, error) {
	row, err := q.GetRegistrationByIDIncludingDeleted(ctx, sqlc.GetRegistrationByIDIncludingDeletedParams{
		ID:     regID,
		UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to load registration label: %w", err)
	}
	return row.Registration, nil
}

// ResolvePreferredAircraft returns the registration to suggest, where it comes from and whether the preferred one is
// inactive or deleted.
// preferredID: Registration of the settings; may be nil.
// regs: Registrations of the user.
// lastUsed: Registration of the last flight; may be nil.
func ResolvePreferredAircraft(
	preferredID *uuid.UUID,
	regs []sqlc.ListRegistrationsRow,
	lastUsed *uuid.UUID,
) (*uuid.UUID, string, bool) {
	if preferredID != nil {
		for _, r := range regs {
			if r.ID == *preferredID && r.Active {
				id := r.ID
				return &id, ResolutionSourcePreferred, false
			}
		}
		if lastUsed != nil {
			id := *lastUsed
			return &id, ResolutionSourceLastUsed, true
		}
		return nil, ResolutionSourceNone, true
	}
	if lastUsed != nil {
		id := *lastUsed
		return &id, ResolutionSourceLastUsed, false
	}
	return nil, ResolutionSourceNone, false
}

func resolveDefaultETD(nowUTC time.Time, rule *string) time.Time {
	const (
		etdOffsetShort = 30 * time.Minute
		etdOffsetLong  = 2 * time.Hour
	)
	now := nowUTC.UTC()
	if rule != nil {
		switch *rule {
		case ETDRulePlus30m:
			return now.Add(etdOffsetShort).Truncate(time.Minute)
		case ETDRulePlus1h:
			return now.Add(time.Hour).Truncate(time.Minute)
		case ETDRulePlus2h:
			return now.Add(etdOffsetLong).Truncate(time.Minute)
		}
	}
	base := now.Add(minETDRoundLead)
	truncated := base.Truncate(time.Hour)
	if base.After(truncated) {
		return truncated.Add(time.Hour)
	}
	return truncated
}

func appendETDWindowValidation(msgs []profiles.Message, field string, val *int) []profiles.Message {
	if val == nil || (*val >= 0 && *val <= maxETDWindowMinutes) {
		return msgs
	}
	f := field
	return append(msgs, profiles.Message{
		Severity: profiles.SeverityError,
		Code:     valCodeInvalidETDWin,
		Field:    &f,
		Message:  fmt.Sprintf("%s must be between 0 and %d", field, maxETDWindowMinutes),
	})
}

func validateCreateQuickCheckParams(params CreateQuickCheckParams) (CreateQuickCheckParams, error) {
	msgs := make([]profiles.Message, 0)
	if strings.ContainsRune(params.TargetAerodrome, '\x00') {
		f := fieldTargetAerodrome
		msgs = append(msgs, profiles.Message{
			Severity: profiles.SeverityError,
			Code:     "invalid_characters",
			Field:    &f,
			Message:  "target_aerodrome must not contain NUL characters",
		})
	}
	icao := strings.ToUpper(strings.TrimSpace(params.TargetAerodrome))
	switch {
	case params.TargetAerodrome == "":
		msgs = append(msgs, invalidText(fieldTargetAerodrome, "required",
			"give target_aerodrome or the route files")...)
	case !strings.ContainsRune(params.TargetAerodrome, '\x00') && !profiles.IsValidICAO(icao):
		msgs = append(msgs, invalidText(fieldTargetAerodrome, "invalid_aerodrome_icao",
			"target_aerodrome must be a 4-character alphanumeric ICAO code")...)
	}
	if params.AlternateICAO != nil && *params.AlternateICAO != "" {
		msgs = append(msgs, alternateWithoutRoute()...)
	}
	if SelectedPerfOptions(params.PerfOptions) != nil {
		msgs = append(msgs, perfOptionsWithoutRoute()...)
	}
	if params.LastPoint != nil {
		msgs = append(msgs, invalidText(fieldLastPoint, "last_point_without_route",
			"only a route has a last point, remove last_point")...)
	}
	if params.MissingAltitudeFt != nil {
		msgs = append(msgs, invalidText(fieldMissingAltitude, "altitude_without_route",
			"only a route has altitudes, remove missing_altitude_ft")...)
	}
	msgs = appendETDValidation(msgs, params.ETDUTC)
	msgs = appendETDWindowValidation(msgs, fieldETDBeforeMin, params.ETDBeforeMin)
	msgs = appendETDWindowValidation(msgs, fieldETDAfterMin, params.ETDAfterMin)
	custom, description, textMsgs := validateNewTexts(params.Title, params.Description)
	msgs = append(msgs, textMsgs...)
	title := quickCheckTitle(icao)
	if custom != nil {
		title = *custom
	}
	if len(msgs) > 0 {
		return CreateQuickCheckParams{}, &ValidationError{Messages: msgs}
	}
	out := params
	out.TargetAerodrome = icao
	out.Title = &title
	out.Description = description
	return out, nil
}

// validateNewTexts returns the title and the description of a new flight, each nil when it is empty.
func validateNewTexts(title, description *string) (*string, *string, []profiles.Message) {
	var custom, text *string
	var msgs []profiles.Message
	if title != nil {
		value, titleMsgs := validateFlightTitle(*title)
		msgs = append(msgs, titleMsgs...)
		custom = optionalText(value)
	}
	if description != nil {
		value, descriptionMsgs := validateFlightDescription(*description)
		msgs = append(msgs, descriptionMsgs...)
		text = value
	}
	return custom, text, msgs
}

func appendETDValidation(msgs []profiles.Message, etd time.Time) []profiles.Message {
	if etd.IsZero() {
		f := fieldETDUTC
		return append(msgs, profiles.Message{
			Severity: profiles.SeverityError,
			Code:     "required",
			Field:    &f,
			Message:  "etd_utc is required",
		})
	}
	return appendETDRangeValidation(msgs, etd)
}

func appendETDRangeValidation(msgs []profiles.Message, etd time.Time) []profiles.Message {
	minETD := time.Date(minValidETDYear, time.January, 1, 0, 0, 0, 0, time.UTC)
	maxETD := time.Date(maxValidETDYear, time.January, 1, 0, 0, 0, 0, time.UTC)
	etdUTC := etd.UTC()
	if etdUTC.Before(minETD) || etdUTC.After(maxETD) {
		f := fieldETDUTC
		return append(msgs, profiles.Message{
			Severity: profiles.SeverityError,
			Code:     "etd_out_of_range",
			Field:    &f,
			Message:  "etd_utc must be between 1970-01-01T00:00:00Z and 2100-01-01T00:00:00Z",
		})
	}
	return msgs
}

func quickCheckTitle(icao string) string {
	return "Quick check: " + icao
}

// titleOrAutomatic returns the title to store: the given one, for an empty one the automatic one of the
// route or the aerodrome, else nil.
func titleOrAutomatic(title, routeName string, targetAerodrome *string) *string {
	if title == "" {
		title = routeName
	}
	if title == "" && targetAerodrome != nil {
		title = quickCheckTitle(*targetAerodrome)
	}
	return optionalText(title)
}

// validateFlightTitle returns the trimmed title, which is empty when the automatic one applies.
func validateFlightTitle(raw string) (string, []profiles.Message) {
	// direction controls would reorder the text next to the title
	isForbidden := func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Bidi_Control, r)
	}
	if strings.ContainsFunc(raw, isForbidden) {
		return "", invalidText("title", "invalid_characters",
			"name must not contain line breaks, control characters or text direction characters")
	}
	title := strings.TrimSpace(raw)
	if !strings.ContainsFunc(title, isVisible) {
		return "", nil
	}
	if utf8.RuneCountInString(title) > maxFlightTitleLen {
		return "", invalidText("title", "text_too_long",
			fmt.Sprintf("name must be at most %d characters", maxFlightTitleLen))
	}
	return title, nil
}

// validateFlightDescription returns the trimmed description with line feeds as line breaks, or nil when it is empty.
func validateFlightDescription(raw string) (*string, []profiles.Message) {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return nil, invalidText("description", "invalid_characters",
			"description must not contain control characters")
	}
	text = strings.TrimSpace(text)
	if !strings.ContainsFunc(text, isVisible) {
		return nil, nil
	}
	if utf8.RuneCountInString(text) > maxFlightDescriptionLen {
		return nil, invalidText("description", "text_too_long",
			fmt.Sprintf("description must be at most %d characters", maxFlightDescriptionLen))
	}
	return &text, nil
}

// isVisible reports whether a character leaves a mark: some letters and symbols are blank.
func isVisible(r rune) bool {
	const blankBraille = '\u2800'
	return unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S) && r != blankBraille &&
		!unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r)
}

func invalidText(field, code, message string) []profiles.Message {
	return []profiles.Message{{Severity: profiles.SeverityError, Code: code, Field: &field, Message: message}}
}

func noAircraft() []profiles.Message {
	return invalidText(fieldRegistrationID, "no_aircraft",
		"choose an aircraft, a route needs one for its arrival times")
}

func noCruiseSpeed() []profiles.Message {
	return invalidText(fieldRegistrationID, "no_cruise_speed",
		"the aircraft has no usable cruise speed, so the route has no arrival time; add a cruise speed to the "+
			"aircraft or choose another one")
}

func alternateWithoutRoute() []profiles.Message {
	return invalidText(fieldAlternateICAO, "alternate_without_route",
		"only a route can have an alternate, remove alternate_icao")
}

func perfOptionsWithoutRoute() []profiles.Message {
	return invalidText(fieldPerfOptions, "perf_options_without_route",
		"only a route can have cruise settings, remove perf_options")
}

func mapSeedRunways(rows []sqlc.ReferenceRunway) []crosswind.Runway {
	out := make([]crosswind.Runway, 0, len(rows))
	for _, r := range rows {
		hs := ""
		if r.HeadingSource != nil {
			hs = *r.HeadingSource
		}
		lengthM := 0
		if r.LengthM != nil {
			lengthM = int(*r.LengthM)
		}
		out = append(out, crosswind.Runway{
			Designator:           r.Designator,
			Status:               r.Status,
			Usage:                r.Usage,
			TrueHeading:          r.TrueHeading,
			HeadingSource:        hs,
			LengthM:              lengthM,
			Surface:              r.Surface,
			HasDeclaredDistances: r.HasDeclaredDistances,
		})
	}
	return out
}

func mapSeedStations(ctx context.Context, logger *slog.Logger, rows []sqlc.ReferenceStation) []weather.Station {
	out := make([]weather.Station, 0, len(rows))
	for _, r := range rows {
		var hours weather.StationHours
		if len(r.Hours) > 0 {
			// what could be read stays
			if err := json.Unmarshal(r.Hours, &hours); err != nil {
				logger.ErrorContext(ctx, "failed to read station hours",
					slog.String(logging.KeyStation, r.Icao), slog.Any(logging.KeyError, err))
			}
		}
		out = append(out, weather.Station{
			ICAO:         r.Icao,
			Name:         r.Name,
			Country:      r.Country,
			Lat:          r.Lat,
			Lon:          r.Lon,
			ElevationFt:  int(r.ElevationFt),
			Reports:      r.Reports,
			Hours:        hours,
			TafValidityH: db.ToIntPtr(r.TafValidityH),
		})
	}
	return out
}

func mapStationPins(rows []sqlc.AppEffectiveStationPin) []weather.StationPin {
	out := make([]weather.StationPin, 0, len(rows))
	for _, r := range rows {
		out = append(out, weather.StationPin{
			AerodromeICAO: r.AerodromeIcao,
			StationICAO:   r.StationIcao,
			Role:          r.Role,
		})
	}
	return out
}

func buildFlightParamsMap(
	targetICAO string,
	targetName string,
	etdUTC time.Time,
	beforeMin int,
	afterMin int,
	aircraft *AircraftInput,
) map[string]any {
	params := map[string]any{
		fieldETDUTC:       etdUTC.UTC().Format(time.RFC3339),
		fieldETDBeforeMin: beforeMin,
		fieldETDAfterMin:  afterMin,
	}
	if targetICAO != "" {
		params[fieldTargetAerodrome] = targetICAO
	}
	if targetName != "" {
		params["target_aerodrome_name"] = targetName
	}
	if aircraft != nil {
		params["registration_id"] = aircraft.RegistrationID.String()
		params["registration"] = aircraft.Registration
		params["aircraft_type"] = aircraft.TypeCode
	}
	return params
}

func mapFlightSummary(
	row sqlc.AppFlight,
	regLabel *string,
	latest *SnapshotDetail,
) FlightSummary {
	summary := FlightSummary{
		ID:                row.ID,
		Title:             row.Title,
		RouteID:           row.RouteID,
		TargetAerodrome:   row.TargetAerodrome,
		ETDUTC:            row.EtdUtc.UTC(),
		ETDBeforeMin:      db.ToIntPtr(row.EtdBeforeMin),
		ETDAfterMin:       db.ToIntPtr(row.EtdAfterMin),
		AlternateICAO:     row.AlternateIcao,
		RegistrationID:    row.RegistrationID,
		Registration:      regLabel,
		Keep:              row.Keep,
		KeepUntil:         row.KeepUntil,
		BriefedSnapshotID: row.BriefedSnapshotID,
		BriefedAt:         row.BriefedAt,
		CreatedAt:         row.CreatedAt.UTC(),
		UpdatedAt:         row.UpdatedAt.UTC(),
	}
	if latest != nil {
		id := latest.ID
		created := latest.CreatedAt
		ov := latest.Overall
		ad := latest.AutoDirection
		summary.LatestSnapshotID = &id
		summary.LatestSnapshotCreatedAt = &created
		summary.Overall = &ov
		summary.AutoDirection = &ad
		summary.OldestInputAt = latest.OldestInputAt
		summary.CheckedInTime = latest.CheckedInTime

		var earliestGreen, earliestWeather *time.Time
		hasExceedsRed := false
		for _, f := range latest.Findings {
			if f.ExceedsRed {
				hasExceedsRed = true
			}
			if f.Kind == KindCheck && f.Rating != nil && *f.Rating == RatingGreen && f.StaleAt != nil {
				earliestGreen = minTimePtr(earliestGreen, f.StaleAt)
			}
			if hasWeatherDeadline(f) {
				earliestWeather = minTimePtr(earliestWeather, f.StaleAt)
			}
		}
		summary.EarliestGreenStaleAt = earliestGreen
		summary.EarliestStaleAt = earliestWeather
		summary.HasExceedsRed = hasExceedsRed
	}
	return summary
}

// hasWeatherDeadline reports whether a finding is a weather check whose rating can run out: daylight is no weather
// check, and an unknown one rates nothing. The flight list query filters the same way.
func hasWeatherDeadline(f Finding) bool {
	return f.Kind == KindCheck && f.Rating != nil && *f.Rating != RatingUnknown &&
		f.CheckCode != nil && *f.CheckCode != rules.CheckDaylight
}

// oldestCarried is the earliest fetch time of the carried reports of the inputs, nil without one.
func oldestCarried(inputs []SnapshotInput) *time.Time {
	var oldest *time.Time
	for _, input := range inputs {
		if input.CarriedOver {
			oldest = minTimePtr(oldest, &input.FetchedAt)
		}
	}
	return oldest
}

// checkedInTime reports whether a briefing with these computed values was evaluated within the refresh window before
// the departure, or later, and no report which it carried over was fetched before that. A briefing without an
// evaluation time was not.
func checkedInTime(computed map[string]any, carriedAt *time.Time, etd time.Time, refreshWindow time.Duration) bool {
	text, _ := computed["evaluated_at"].(string)
	evaluatedAt, err := time.Parse(time.RFC3339, text)
	start := etd.Add(-refreshWindow)
	return err == nil && !evaluatedAt.Before(start) && (carriedAt == nil || !carriedAt.Before(start))
}

func encodeInputPayload(input SnapshotInput) ([]byte, error) {
	p := storedInputPayload{SameTime: input.SameTime, CarriedOver: input.CarriedOver, Held: input.Held}
	if input.StationICAO != nil {
		p.StationICAO = *input.StationICAO
	}
	if input.Payload != nil {
		p.RawText = *input.Payload
	}
	if p.StationICAO == "" && p.RawText == "" {
		return nil, nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal snapshot input payload: %w", err)
	}
	return b, nil
}

func decodeInputPayload(raw []byte) storedInputPayload {
	var p storedInputPayload
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil {
		return storedInputPayload{}
	}
	return p
}

func mapDBSnapshotInputs(rows []sqlc.AppSnapshotInput) []SnapshotInput {
	out := make([]SnapshotInput, 0, len(rows))
	for _, r := range rows {
		payload := decodeInputPayload(r.Payload)
		out = append(out, SnapshotInput{
			ID:              r.ID,
			Source:          r.Source,
			Subject:         r.Subject,
			StationICAO:     optionalText(payload.StationICAO),
			StationCategory: r.StationCategory,
			Status:          r.Status,
			IssuedAt:        r.IssuedAt,
			ValidFrom:       r.ValidFrom,
			ValidTo:         r.ValidTo,
			FetchedAt:       r.FetchedAt.UTC(),
			ExpectedAt:      r.ExpectedAt,
			DistanceNM:      r.DistanceNm,
			BearingDeg:      db.ToIntPtr(r.BearingDeg),
			ElevDiffFt:      db.ToIntPtr(r.ElevDiffFt),
			Payload:         optionalText(payload.RawText),
			SameTime:        payload.SameTime,
			CarriedOver:     payload.CarriedOver,
			Held:            payload.Held,
			SubjectRole:     r.SubjectRole,
		})
	}
	return out
}

func mapDBSnapshotReferences(rows []sqlc.ListSnapshotReferencesRow, computed map[string]any) []SnapshotReference {
	out := make([]SnapshotReference, 0, len(rows))
	for _, r := range rows {
		ref := SnapshotReference{
			ID:         r.ID,
			Kind:       r.Kind,
			RefID:      r.RefID,
			Label:      r.Label,
			Hash:       r.Hash,
			Unverified: r.Unverified,

			AttributionName: r.AttributionName,
			AttributionURL:  r.AttributionUrl,
		}
		if r.Kind == ReferenceKindReference {
			enrichReferenceSeedMeta(&ref, computed)
		}
		out = append(out, ref)
	}
	return out
}

func enrichReferenceSeedMeta(ref *SnapshotReference, computed map[string]any) {
	edition := ref.Label
	if ed, ok := computed["seed_edition"].(string); ok && ed != "" {
		edition = ed
	}
	ref.Edition = &edition
	ref.ValidFrom = parseComputedDate(computed, "seed_valid_from")
	ref.ValidTo = parseComputedDate(computed, "seed_valid_to")
}

func parseComputedDate(computed map[string]any, key string) *time.Time {
	raw, ok := computed[key].(string)
	if !ok {
		return nil
	}
	parsed, err := time.Parse(time.DateOnly, raw)
	if err != nil {
		return nil
	}
	return &parsed
}

func mapDBFindings(rows []sqlc.AppFinding) []Finding {
	out := make([]Finding, 0, len(rows))
	for _, r := range rows {
		var vals map[string]any
		if len(r.Values) > 0 {
			_ = json.Unmarshal(r.Values, &vals)
		}
		inputIDs := r.InputIds
		if inputIDs == nil {
			inputIDs = []uuid.UUID{}
		}
		out = append(out, Finding{
			ID:          r.ID,
			Kind:        r.Kind,
			CheckCode:   r.CheckCode,
			NoteID:      r.NoteID,
			Subject:     r.Subject,
			SubjectRole: r.SubjectRole,
			Rating:      r.Rating,
			SubType:     r.SubType,
			Basis:       r.Basis,
			ExceedsRed:  r.ExceedsRed,
			Reason:      r.Reason,
			Values:      vals,
			StaleAt:     r.StaleAt,
			InputIDs:    inputIDs,
		})
	}
	return out
}

func mapDBNotCheckedItems(rows []sqlc.AppNotCheckedItem) []NotCheckedItem {
	out := make([]NotCheckedItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, NotCheckedItem{
			ID:          r.ID,
			Item:        r.Item,
			Subject:     r.Subject,
			SubjectRole: r.SubjectRole,
			Reason:      r.Reason,
			ResolvesAt:  r.ResolvesAt,
		})
	}
	return out
}

// readReplacedTaf reads the answer for the TAF which a newer one is about to replace.
func (s *Service) readReplacedTaf(
	ctx context.Context,
	icao string,
	res weather.FetchResult,
	fetchErr error,
	nowUTC time.Time,
) *TafReport {
	rep := StationReportInput{Selected: weather.SelectedStation{Station: weather.Station{ICAO: icao}}}
	s.applyTafFetchResult(ctx, &rep, res, fetchErr, nowUTC)
	return &TafReport{
		FetchedAt: rep.TafFetchedAt, FetchErr: rep.TafFetchErr, Raw: rep.TafRaw, Taf: rep.Taf,
		ParseErr: rep.TafParseErr,
	}
}
