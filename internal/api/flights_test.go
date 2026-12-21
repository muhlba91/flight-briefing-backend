package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

type stubWeatherFetcher struct {
	mu      sync.Mutex
	reports map[string]weather.FetchResult
	errs    map[string]error
	onFetch func()
}

func (f *stubWeatherFetcher) FetchBatch(
	_ context.Context,
	reqs []weather.FetchRequest,
	_ bool,
) ([]weather.FetchResult, []error) {
	f.mu.Lock()
	hook := f.onFetch
	f.onFetch = nil
	results := make([]weather.FetchResult, len(reqs))
	errs := make([]error, len(reqs))
	for i, req := range reqs {
		key := req.Kind + ":" + req.StationICAO
		if err, ok := f.errs[key]; ok {
			errs[i] = err
			continue
		}
		if res, ok := f.reports[key]; ok {
			results[i] = res
			continue
		}
		results[i] = weather.FetchResult{
			StationICAO: req.StationICAO,
			Kind:        req.Kind,
			Status:      weather.FetchStatusEmpty,
			FetchedAt:   time.Date(2026, time.December, 26, 9, 15, 0, 0, time.UTC),
		}
	}
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return results, errs
}

func (f *stubWeatherFetcher) setOnFetch(fn func()) {
	f.mu.Lock()
	f.onFetch = fn
	f.mu.Unlock()
}

func newSampleFlightFetcher(now time.Time) *stubWeatherFetcher {
	return &stubWeatherFetcher{
		reports: map[string]weather.FetchResult{
			"metar:LZZ1": {
				StationICAO: "LZZ1",
				Kind:        "metar",
				Status:      weather.FetchStatusOK,
				RawText:     "METAR LZZ1 260900Z 09006KT 9999 FEW045 04/M02 Q1022",
				FetchedAt:   now,
			},
			"taf:LZZ1": {
				StationICAO: "LZZ1",
				Kind:        "taf",
				Status:      weather.FetchStatusOK,
				RawText:     "TAF LZZ1 260800Z 2609/2618 09007KT 9999 SCT045",
				FetchedAt:   now,
			},
			"metar:LZZ8": {
				StationICAO: "LZZ8",
				Kind:        "metar",
				Status:      weather.FetchStatusOK,
				RawText:     "METAR LZZ8 260900Z 09006KT 9999 FEW045 04/M02 Q1022",
				FetchedAt:   now,
			},
			"taf:LZZ2": {
				StationICAO: "LZZ2",
				Kind:        "taf",
				Status:      weather.FetchStatusOK,
				RawText:     "TAF LZZ2 260500Z 2606/2712 09007KT CAVOK",
				FetchedAt:   now,
			},
		},
	}
}

func TestFlights_UnauthenticatedAndUnavailable(t *testing.T) {
	t.Parallel()

	h := api.NewHandler(nil, logging.New(io.Discard))
	ctx := context.Background()
	id := uuid.Must(uuid.NewV7())

	defResp, err := h.GetQuickCheckDefaults(ctx, api.GetQuickCheckDefaultsRequestObject{})
	require.NoError(t, err)
	_, ok := defResp.(api.GetQuickCheckDefaults401JSONResponse)
	assert.True(t, ok)

	listResp, err := h.ListFlights(ctx, api.ListFlightsRequestObject{})
	require.NoError(t, err)
	_, ok = listResp.(api.ListFlights401JSONResponse)
	assert.True(t, ok)

	createResp, err := h.CreateFlight(ctx, api.CreateFlightRequestObject{})
	require.NoError(t, err)
	_, ok = createResp.(api.CreateFlight401JSONResponse)
	assert.True(t, ok)

	getResp, err := h.GetFlight(ctx, api.GetFlightRequestObject{Id: id})
	require.NoError(t, err)
	_, ok = getResp.(api.GetFlight401JSONResponse)
	assert.True(t, ok)

	delResp, err := h.DeleteFlight(ctx, api.DeleteFlightRequestObject{Id: id})
	require.NoError(t, err)
	_, ok = delResp.(api.DeleteFlight401JSONResponse)
	assert.True(t, ok)

	refResp, err := h.RefreshFlight(ctx, api.RefreshFlightRequestObject{Id: id})
	require.NoError(t, err)
	_, ok = refResp.(api.RefreshFlight401JSONResponse)
	assert.True(t, ok)

	markResp, err := h.MarkFlightBriefed(ctx, api.MarkFlightBriefedRequestObject{Id: id})
	require.NoError(t, err)
	_, ok = markResp.(api.MarkFlightBriefed401JSONResponse)
	assert.True(t, ok)

	unmarkResp, err := h.UnmarkFlightBriefed(ctx, api.UnmarkFlightBriefedRequestObject{Id: id})
	require.NoError(t, err)
	_, ok = unmarkResp.(api.UnmarkFlightBriefed401JSONResponse)
	assert.True(t, ok)

	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    uuid.Must(uuid.NewV7()),
		OIDCSub:   "sub-flights-unavail",
		Email:     "pilot@example.test",
		CSRFToken: "csrf-token",
	})

	badCreate, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{Body: nil})
	require.NoError(t, err)
	_, ok = badCreate.(api.CreateFlight400JSONResponse)
	assert.True(t, ok)

	unavailDef, err := h.GetQuickCheckDefaults(sessCtx, api.GetQuickCheckDefaultsRequestObject{})
	require.NoError(t, err)
	def503, ok := unavailDef.(api.GetQuickCheckDefaultsdefaultJSONResponse)
	require.True(t, ok)
	assert.Equal(t, http.StatusServiceUnavailable, def503.StatusCode)
}

func TestFlights_EndToEnd(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	store := auth.NewPGStore(appPool)
	userA, err := store.UpsertUserAndBootstrap(ctx, "sub-flights-user-a", "flights-a@example.test")
	require.NoError(t, err)
	userB, err := store.UpsertUserAndBootstrap(ctx, "sub-flights-user-b", "flights-b@example.test")
	require.NoError(t, err)

	ctxA := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    userA.ID,
		OIDCSub:   userA.OIDCSub,
		Email:     userA.Email,
		CSRFToken: "csrf-flights-a",
	})
	ctxB := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    userB.ID,
		OIDCSub:   userB.OIDCSub,
		Email:     userB.Email,
		CSRFToken: "csrf-flights-b",
	})

	now := time.Date(2026, time.December, 26, 9, 15, 0, 0, time.UTC)
	etd := time.Date(2026, time.December, 26, 10, 0, 0, 0, time.UTC)

	fetcher := newSampleFlightFetcher(now)

	loadedRules, err := rules.Load()
	require.NoError(t, err)
	svc := briefing.NewService(appPool, loadedRules, fetcher, nil, "test-1.0", logging.New(io.Discard)).
		WithClock(func() time.Time { return now })
	h := api.NewHandler(appPool, logging.New(io.Discard)).
		WithClock(func() time.Time { return now }).
		WithBriefingService(svc)

	// create aircraft type and two registrations (one active, one inactive), then confirm active
	typeResp, err := h.CreateAircraftType(ctxA, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{
			Code: "PA-TST",
			Name: "Synthetic Trainer",
			Data: sampleAircraftTypeData(17),
		},
	})
	require.NoError(t, err)
	typeCreated, ok := typeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)

	_, err = h.ConfirmAircraftTypeRevision(ctxA, api.ConfirmAircraftTypeRevisionRequestObject{
		Id:  typeCreated.Id,
		Rev: 1,
	})
	require.NoError(t, err)

	regActiveResp, err := h.CreateRegistration(ctxA, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: "ZZ-TST1",
			TypeId:       typeCreated.Id,
			Active:       true,
			Data:         sampleRegistrationData(710),
		},
	})
	require.NoError(t, err)
	regActive, ok := regActiveResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok)

	_, err = h.ConfirmRegistrationRevision(ctxA, api.ConfirmRegistrationRevisionRequestObject{
		Id:  regActive.Id,
		Rev: 1,
	})
	require.NoError(t, err)

	regInactiveResp, err := h.CreateRegistration(ctxA, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: "ZZ-TST2",
			TypeId:       typeCreated.Id,
			Active:       false,
			Data:         sampleRegistrationData(720),
		},
	})
	require.NoError(t, err)
	regInactive, ok := regInactiveResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok)

	// star regActive in settings
	_, err = h.PatchSettings(ctxA, api.PatchSettingsRequestObject{
		Body: &api.SettingsPatch{PreferredRegistrationId: &regActive.Id},
	})
	require.NoError(t, err)

	// 1. defaults reflect preferred aircraft and default windows
	defResp, err := h.GetQuickCheckDefaults(ctxA, api.GetQuickCheckDefaultsRequestObject{})
	require.NoError(t, err)
	defOK, ok := defResp.(api.GetQuickCheckDefaults200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 15, defOK.EtdBeforeMin)
	assert.Equal(t, 60, defOK.EtdAfterMin)
	assert.Equal(t, api.Preferred, defOK.ResolutionSource)
	require.NotNil(t, defOK.ResolvedRegistrationId)
	assert.Equal(t, regActive.Id, *defOK.ResolvedRegistrationId)

	// 2. reject unknown aerodrome with 404, inactive registration with 422 and invalid ICAO with 422
	unkADResp, err := h.CreateFlight(ctxA, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{TargetAerodrome: "LZZ0", EtdUtc: etd},
	})
	require.NoError(t, err)
	_, ok = unkADResp.(api.CreateFlight404JSONResponse)
	assert.True(t, ok)

	inactiveResp, err := h.CreateFlight(ctxA, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{
			TargetAerodrome: "LZZ1",
			EtdUtc:          etd,
			RegistrationId:  &regInactive.Id,
		},
	})
	require.NoError(t, err)
	inactive422, ok := inactiveResp.(api.CreateFlight422JSONResponse)
	require.True(t, ok)
	require.NotEmpty(t, inactive422.Messages)
	assert.Equal(t, "inactive_registration", inactive422.Messages[0].Code)

	invalidICAOResp, err := h.CreateFlight(ctxA, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{TargetAerodrome: "BAD", EtdUtc: etd},
	})
	require.NoError(t, err)
	_, ok = invalidICAOResp.(api.CreateFlight422JSONResponse)
	assert.True(t, ok)

	// 3. create quick check with active registration
	createResp, err := h.CreateFlight(ctxA, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{
			TargetAerodrome: "LZZ1",
			EtdUtc:          etd,
			RegistrationId:  &regActive.Id,
		},
	})
	require.NoError(t, err)
	created, ok := createResp.(api.CreateFlight201JSONResponse)
	require.True(t, ok)
	require.NotNil(t, created.LatestSnapshot)
	assert.Equal(t, api.Green, created.LatestSnapshot.AutoDirection.Rating)

	// verify internal fields are omitted while missing_inputs and aerodrome name exist
	rawJSON, err := json.Marshal(created.LatestSnapshot)
	require.NoError(t, err)
	assert.NotContains(t, string(rawJSON), "version_no")
	assert.NotContains(t, string(rawJSON), "supersedes_id")
	assert.Contains(t, string(rawJSON), "missing_inputs")
	require.NotNil(t, created.LatestSnapshot.FlightParams)
	assert.Equal(t, "Alpha Airfield", (*created.LatestSnapshot.FlightParams)["target_aerodrome_name"])

	// verify seed reference carries ref_id, edition and hash
	foundSeedRef := false
	for _, ref := range created.LatestSnapshot.References {
		if ref.Kind == "reference" {
			foundSeedRef = true
			assert.NotNil(t, ref.RefId)
			require.NotNil(t, ref.Label)
			assert.Equal(t, "261225-dev", *ref.Label)
			require.NotNil(t, ref.Hash)
			assert.NotEmpty(t, *ref.Hash)
		}
	}
	assert.True(t, foundSeedRef)

	// 4. cross-user isolation: userB receives 404 across all flight endpoints
	assertCrossUserFlightIsolation(ctxB, t, h, created.Id, regActive.Id, etd)

	// 4b. GET /api/flights returns exact earliest_green_stale_at and has_exceeds_red
	listResp1, err := h.ListFlights(ctxA, api.ListFlightsRequestObject{})
	require.NoError(t, err)
	listOK1, ok := listResp1.(api.ListFlights200JSONResponse)
	require.True(t, ok)
	require.Len(t, listOK1.Items, 1)
	assert.False(t, listOK1.Items[0].HasExceedsRed)
	require.NotNil(t, listOK1.Items[0].EarliestGreenStaleAt)
	expectedGreenStale := time.Date(2026, time.December, 26, 10, 30, 0, 0, time.UTC)
	assert.Equal(t, expectedGreenStale, listOK1.Items[0].EarliestGreenStaleAt.UTC())

	// 5. mark flight briefed, update weather to gust exceeding red, refresh and check diff and list flags
	markResp, err := h.MarkFlightBriefed(ctxA, api.MarkFlightBriefedRequestObject{Id: created.Id})
	require.NoError(t, err)
	marked, ok := markResp.(api.MarkFlightBriefed200JSONResponse)
	require.True(t, ok)
	require.NotNil(t, marked.BriefedSnapshotId)
	assert.Equal(t, created.LatestSnapshot.Id, *marked.BriefedSnapshotId)

	fetcher.mu.Lock()
	fetcher.reports["metar:LZZ1"] = weather.FetchResult{
		StationICAO: "LZZ1",
		Kind:        "metar",
		Status:      weather.FetchStatusOK,
		RawText:     "METAR LZZ1 260910Z 18012G18KT 9999 FEW045 04/M02 Q1022",
		FetchedAt:   now,
	}
	fetcher.mu.Unlock()

	refResp, err := h.RefreshFlight(ctxA, api.RefreshFlightRequestObject{Id: created.Id})
	require.NoError(t, err)
	refreshed, ok := refResp.(api.RefreshFlight200JSONResponse)
	require.True(t, ok)
	require.NotNil(t, refreshed.LatestSnapshot)
	assert.NotEqual(t, created.LatestSnapshot.Id, refreshed.LatestSnapshot.Id)
	assert.Equal(t, api.Amber, refreshed.LatestSnapshot.AutoDirection.Rating)
	assert.NotEmpty(t, refreshed.ChangeSinceMark)

	// verify GET /api/flights now reports has_exceeds_red = true and exact earliest_green_stale_at
	listResp2, err := h.ListFlights(ctxA, api.ListFlightsRequestObject{})
	require.NoError(t, err)
	listOK2, ok := listResp2.(api.ListFlights200JSONResponse)
	require.True(t, ok)
	require.Len(t, listOK2.Items, 1)
	assert.True(t, listOK2.Items[0].HasExceedsRed)
	require.NotNil(t, listOK2.Items[0].EarliestGreenStaleAt)
	assert.Equal(t, expectedGreenStale, listOK2.Items[0].EarliestGreenStaleAt.UTC())

	// 6. soft-delete a flight-referenced registration and verify POST /api/flights returns 404
	flight2Resp, err := h.CreateFlight(ctxA, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{
			TargetAerodrome: "LZZ1",
			EtdUtc:          etd,
			RegistrationId:  &regActive.Id,
		},
	})
	require.NoError(t, err)
	flight2, ok := flight2Resp.(api.CreateFlight201JSONResponse)
	require.True(t, ok)

	delRegResp, err := h.DeleteRegistration(ctxA, api.DeleteRegistrationRequestObject{Id: regActive.Id})
	require.NoError(t, err)
	_, ok = delRegResp.(api.DeleteRegistration204Response)
	require.True(t, ok)

	softDelCreateResp, err := h.CreateFlight(ctxA, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{
			TargetAerodrome: "LZZ1",
			EtdUtc:          etd,
			RegistrationId:  &regActive.Id,
		},
	})
	require.NoError(t, err)
	_, ok = softDelCreateResp.(api.CreateFlight404JSONResponse)
	assert.True(t, ok)

	delFlight2Resp, err := h.DeleteFlight(ctxA, api.DeleteFlightRequestObject{Id: flight2.Id})
	require.NoError(t, err)
	_, ok = delFlight2Resp.(api.DeleteFlight204Response)
	require.True(t, ok)

	// 9. unmark briefed and delete flight cleanly (including all snapshots)
	unmarkResp, err := h.UnmarkFlightBriefed(ctxA, api.UnmarkFlightBriefedRequestObject{Id: created.Id})
	require.NoError(t, err)
	unmarked, ok := unmarkResp.(api.UnmarkFlightBriefed200JSONResponse)
	require.True(t, ok)
	assert.Nil(t, unmarked.BriefedSnapshotId)

	delResp, err := h.DeleteFlight(ctxA, api.DeleteFlightRequestObject{Id: created.Id})
	require.NoError(t, err)
	_, ok = delResp.(api.DeleteFlight204Response)
	assert.True(t, ok)

	afterDel, err := h.GetFlight(ctxA, api.GetFlightRequestObject{Id: created.Id})
	require.NoError(t, err)
	_, ok = afterDel.(api.GetFlight404JSONResponse)
	assert.True(t, ok)
}

func assertCrossUserFlightIsolation(
	foreignCtx context.Context,
	t *testing.T,
	h api.Handler,
	flightID uuid.UUID,
	foreignRegID uuid.UUID,
	etd time.Time,
) {
	t.Helper()

	foreignGet, err := h.GetFlight(foreignCtx, api.GetFlightRequestObject{Id: flightID})
	require.NoError(t, err)
	_, ok := foreignGet.(api.GetFlight404JSONResponse)
	assert.True(t, ok)

	foreignDel, err := h.DeleteFlight(foreignCtx, api.DeleteFlightRequestObject{Id: flightID})
	require.NoError(t, err)
	_, ok = foreignDel.(api.DeleteFlight404JSONResponse)
	assert.True(t, ok)

	foreignRefresh, err := h.RefreshFlight(foreignCtx, api.RefreshFlightRequestObject{Id: flightID})
	require.NoError(t, err)
	_, ok = foreignRefresh.(api.RefreshFlight404JSONResponse)
	assert.True(t, ok)

	foreignMark, err := h.MarkFlightBriefed(foreignCtx, api.MarkFlightBriefedRequestObject{Id: flightID})
	require.NoError(t, err)
	_, ok = foreignMark.(api.MarkFlightBriefed404JSONResponse)
	assert.True(t, ok)

	foreignUnmark, err := h.UnmarkFlightBriefed(foreignCtx, api.UnmarkFlightBriefedRequestObject{Id: flightID})
	require.NoError(t, err)
	_, ok = foreignUnmark.(api.UnmarkFlightBriefed404JSONResponse)
	assert.True(t, ok)

	foreignCreateWithReg, err := h.CreateFlight(foreignCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{
			TargetAerodrome: "LZZ1",
			EtdUtc:          etd,
			RegistrationId:  &foreignRegID,
		},
	})
	require.NoError(t, err)
	_, ok = foreignCreateWithReg.(api.CreateFlight404JSONResponse)
	assert.True(t, ok)
}

func TestFlights_ValidationAndConcurrencyConflicts(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	ownerPool, err := db.OpenPool(ctx, os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	t.Cleanup(ownerPool.Close)

	store := auth.NewPGStore(appPool)
	user, err := store.UpsertUserAndBootstrap(ctx, "sub-flights-conflict", "flights-conflict@example.test")
	require.NoError(t, err)

	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    user.ID,
		OIDCSub:   user.OIDCSub,
		Email:     user.Email,
		CSRFToken: "csrf-flights-conflict",
	})

	now := time.Date(2026, time.December, 26, 9, 15, 0, 0, time.UTC)
	etd := time.Date(2026, time.December, 26, 10, 0, 0, 0, time.UTC)

	fetcher := newSampleFlightFetcher(now)
	loadedRules, err := rules.Load()
	require.NoError(t, err)
	clockNow := now
	svc := briefing.NewService(appPool, loadedRules, fetcher, nil, "test-1.0", logging.New(io.Discard)).
		WithClock(func() time.Time { return clockNow })
	h := api.NewHandler(appPool, logging.New(io.Discard)).
		WithClock(func() time.Time { return clockNow }).
		WithBriefingService(svc)

	// 1. past departure window create returns 422 on etd_utc
	pastETD := now.Add(-2 * time.Hour)
	pastResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{TargetAerodrome: "LZZ1", EtdUtc: pastETD},
	})
	require.NoError(t, err)
	past422, ok := pastResp.(api.CreateFlight422JSONResponse)
	require.True(t, ok)
	require.NotEmpty(t, past422.Messages)
	require.NotNil(t, past422.Messages[0].Field)
	assert.Equal(t, "etd_utc", *past422.Messages[0].Field)
	assert.Contains(t, past422.Messages[0].Message, "departure window has already ended")

	// 2. out-of-range etd_utc 9999-12-31T23:59:59-12:00 returns 422 instead of 500
	extremeETD, err := time.Parse(time.RFC3339, "9999-12-31T23:59:59-12:00")
	require.NoError(t, err)
	extremeResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{TargetAerodrome: "LZZ1", EtdUtc: extremeETD},
	})
	require.NoError(t, err)
	extreme422, ok := extremeResp.(api.CreateFlight422JSONResponse)
	require.True(t, ok)
	require.NotEmpty(t, extreme422.Messages)
	require.NotNil(t, extreme422.Messages[0].Field)
	assert.Equal(t, "etd_utc", *extreme422.Messages[0].Field)

	// 3. NUL byte in title returns 422 on title
	nulTitle := "Bad\x00Title"
	nulResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{
			TargetAerodrome: "LZZ1",
			EtdUtc:          etd,
			Title:           &nulTitle,
		},
	})
	require.NoError(t, err)
	nul422, ok := nulResp.(api.CreateFlight422JSONResponse)
	require.True(t, ok)
	require.NotEmpty(t, nul422.Messages)
	require.NotNil(t, nul422.Messages[0].Field)
	assert.Equal(t, "title", *nul422.Messages[0].Field)

	// 4. concurrent uncited seed hash mutation before snapshot persistence returns 409 Conflict
	fixtureBytes, err := os.ReadFile(filepath.Join("..", "..", "deploy", "dev", "seed-fixture.yaml"))
	require.NoError(t, err)
	mutatedSeed := strings.Replace(string(fixtureBytes), "name: Alpha Airfield", "name: Alpha Modified", 1)
	require.NotEqual(t, string(fixtureBytes), mutatedSeed)

	fetcher.setOnFetch(func() {
		_, seedErr := db.LoadSeedBytes(ctx, ownerPool, []byte(mutatedSeed), db.SeedOptions{})
		require.NoError(t, seedErr)
	})
	seedConflictResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{TargetAerodrome: "LZZ1", EtdUtc: etd},
	})
	require.NoError(t, err)
	_, ok = seedConflictResp.(api.CreateFlight409JSONResponse)
	assert.True(t, ok)

	listAfterConflict, err := h.ListFlights(sessCtx, api.ListFlightsRequestObject{})
	require.NoError(t, err)
	listConflictOK, ok := listAfterConflict.(api.ListFlights200JSONResponse)
	require.True(t, ok)
	assert.Empty(t, listConflictOK.Items)

	// 5. create flight cleanly now that the seed edition is stable
	createResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{TargetAerodrome: "LZZ1", EtdUtc: etd},
	})
	require.NoError(t, err)
	created, ok := createResp.(api.CreateFlight201JSONResponse)
	require.True(t, ok)
	require.NotNil(t, created.LatestSnapshot)
	snap1ID := created.LatestSnapshot.Id

	// 6. concurrent shortened valid_to on cited edition returns 409 Conflict on create and refresh
	shortenedSeed := strings.Replace(mutatedSeed, `edition_valid_to: "2027-01-20"`, `edition_valid_to: "2027-01-10"`, 1)
	require.NotEqual(t, mutatedSeed, shortenedSeed)

	fetcher.setOnFetch(func() {
		_, seedErr := db.LoadSeedBytes(ctx, ownerPool, []byte(shortenedSeed), db.SeedOptions{})
		require.NoError(t, seedErr)
	})
	shortCreateResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{TargetAerodrome: "LZZ1", EtdUtc: etd},
	})
	require.NoError(t, err)
	_, ok = shortCreateResp.(api.CreateFlight409JSONResponse)
	assert.True(t, ok)

	shortenedAgain := strings.Replace(
		shortenedSeed,
		`edition_valid_to: "2027-01-10"`,
		`edition_valid_to: "2027-01-05"`,
		1,
	)
	fetcher.setOnFetch(func() {
		_, seedErr := db.LoadSeedBytes(ctx, ownerPool, []byte(shortenedAgain), db.SeedOptions{})
		require.NoError(t, seedErr)
	})
	shortRefreshResp, err := h.RefreshFlight(sessCtx, api.RefreshFlightRequestObject{Id: created.Id})
	require.NoError(t, err)
	_, ok = shortRefreshResp.(api.RefreshFlight409JSONResponse)
	assert.True(t, ok)

	// 7. concurrent new seed edition returns 409 Conflict on create and refresh
	newEdSeed := strings.Replace(shortenedAgain, `airac_edition: "261225-dev"`, `airac_edition: "261225-dev-r2"`, 1)
	fetcher.setOnFetch(func() {
		_, seedErr := db.LoadSeedBytes(ctx, ownerPool, []byte(newEdSeed), db.SeedOptions{})
		require.NoError(t, seedErr)
	})
	newEdCreateResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{TargetAerodrome: "LZZ1", EtdUtc: etd},
	})
	require.NoError(t, err)
	_, ok = newEdCreateResp.(api.CreateFlight409JSONResponse)
	assert.True(t, ok)

	newEdSeed3 := strings.Replace(newEdSeed, `airac_edition: "261225-dev-r2"`, `airac_edition: "261225-dev-r3"`, 1)
	fetcher.setOnFetch(func() {
		_, seedErr := db.LoadSeedBytes(ctx, ownerPool, []byte(newEdSeed3), db.SeedOptions{})
		require.NoError(t, seedErr)
	})
	newEdRefreshResp, err := h.RefreshFlight(sessCtx, api.RefreshFlightRequestObject{Id: created.Id})
	require.NoError(t, err)
	_, ok = newEdRefreshResp.(api.RefreshFlight409JSONResponse)
	assert.True(t, ok)

	// 8. concurrent flight parameter drift during POST /refresh returns 409 Conflict
	etdConcurrentRefresh := etd.Add(90 * time.Minute)
	fetcher.setOnFetch(func() {
		_, updErr := appPool.Exec(
			ctx,
			`UPDATE app.flight SET etd_utc = $1 WHERE id = $2`,
			etdConcurrentRefresh,
			created.Id,
		)
		require.NoError(t, updErr)
	})
	refreshConflictResp, err := h.RefreshFlight(sessCtx, api.RefreshFlightRequestObject{Id: created.Id})
	require.NoError(t, err)
	_, ok = refreshConflictResp.(api.RefreshFlight409JSONResponse)
	assert.True(t, ok)

	afterRefreshGet, err := h.GetFlight(sessCtx, api.GetFlightRequestObject{Id: created.Id})
	require.NoError(t, err)
	afterRefreshOK, ok := afterRefreshGet.(api.GetFlight200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, etdConcurrentRefresh, afterRefreshOK.EtdUtc.UTC())
	require.NotNil(t, afterRefreshOK.LatestSnapshot)
	assert.Equal(t, snap1ID, afterRefreshOK.LatestSnapshot.Id)

	// 9. past departure window refresh succeeds and caps green findings at purple incomplete
	clockNow = etdConcurrentRefresh.Add(2 * time.Hour)
	pastRefreshResp, err := h.RefreshFlight(sessCtx, api.RefreshFlightRequestObject{Id: created.Id})
	require.NoError(t, err)
	pastRefreshed, ok := pastRefreshResp.(api.RefreshFlight200JSONResponse)
	require.True(t, ok)
	require.NotNil(t, pastRefreshed.LatestSnapshot)
	assert.Equal(t, api.Purple, pastRefreshed.LatestSnapshot.AutoDirection.Rating)
	require.NotNil(t, pastRefreshed.LatestSnapshot.AutoDirection.SubType)
	assert.Equal(t, api.RatingSubTypeIncomplete, *pastRefreshed.LatestSnapshot.AutoDirection.SubType)
	foundEnded := false
	for _, nc := range pastRefreshed.LatestSnapshot.NotChecked {
		if nc.Reason == api.NotCheckedReasonStale && nc.Item == "departure window has already ended" {
			foundEnded = true
		}
	}
	assert.True(t, foundEnded)

	// 10. unknown station pin emits not_checked missing item and falls back to automatic stations
	clockNow = now
	_, err = appPool.Exec(ctx, `DELETE FROM app.station_pin WHERE user_id = $1 AND aerodrome_icao = 'LZZ1'`, user.ID)
	require.NoError(t, err)
	_, err = appPool.Exec(
		ctx,
		`INSERT INTO app.station_pin (id, user_id, aerodrome_icao, station_icao, role)
		 VALUES ($1, $2, 'LZZ1', 'LZZX', 'own')`,
		uuid.Must(uuid.NewV7()),
		user.ID,
	)
	require.NoError(t, err)

	pinResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{TargetAerodrome: "LZZ1", EtdUtc: etd},
	})
	require.NoError(t, err)
	pinCreated, ok := pinResp.(api.CreateFlight201JSONResponse)
	require.True(t, ok)
	require.NotNil(t, pinCreated.LatestSnapshot)
	assert.NotEmpty(t, pinCreated.LatestSnapshot.Inputs)
	foundMissingPin := false
	for _, nc := range pinCreated.LatestSnapshot.NotChecked {
		if nc.Reason == api.NotCheckedReasonMissing &&
			nc.Item == "pinned station LZZX not found in active reference seed" {
			foundMissingPin = true
		}
	}
	assert.True(t, foundMissingPin)
}

func TestFlights_DegradedSeedStatesAllowCreateAndRefresh(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	ownerPool, err := db.OpenPool(ctx, os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	t.Cleanup(ownerPool.Close)

	store := auth.NewPGStore(appPool)
	user, err := store.UpsertUserAndBootstrap(ctx, "sub-flights-seed-states", "flights-seed-states@example.test")
	require.NoError(t, err)

	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    user.ID,
		OIDCSub:   user.OIDCSub,
		Email:     user.Email,
		CSRFToken: "csrf-flights-seed-states",
	})

	now := time.Date(2026, time.December, 26, 9, 15, 0, 0, time.UTC)
	etd := time.Date(2026, time.December, 26, 10, 0, 0, 0, time.UTC)

	fetcher := newSampleFlightFetcher(now)
	loadedRules, err := rules.Load()
	require.NoError(t, err)
	svc := briefing.NewService(appPool, loadedRules, fetcher, nil, "test-1.0", logging.New(io.Discard)).
		WithClock(func() time.Time { return now })
	h := api.NewHandler(appPool, logging.New(io.Discard)).
		WithClock(func() time.Time { return now }).
		WithBriefingService(svc)

	// create and confirm aircraft so crosswind would otherwise rate green
	typeResp, err := h.CreateAircraftType(sessCtx, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{
			Code: "PA-SD1",
			Name: "Seed State Trainer",
			Data: sampleAircraftTypeData(17),
		},
	})
	require.NoError(t, err)
	typeCreated, ok := typeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)
	_, err = h.ConfirmAircraftTypeRevision(sessCtx, api.ConfirmAircraftTypeRevisionRequestObject{
		Id:  typeCreated.Id,
		Rev: 1,
	})
	require.NoError(t, err)

	regResp, err := h.CreateRegistration(sessCtx, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: "ZZ-SD01",
			TypeId:       typeCreated.Id,
			Active:       true,
			Data:         sampleRegistrationData(710),
		},
	})
	require.NoError(t, err)
	regCreated, ok := regResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok)
	_, err = h.ConfirmRegistrationRevision(sessCtx, api.ConfirmRegistrationRevisionRequestObject{
		Id:  regCreated.Id,
		Rev: 1,
	})
	require.NoError(t, err)

	assertDegradedSnapshot := func(t *testing.T, snap *api.BriefingSnapshotDetail, wantSubstr string) {
		t.Helper()
		require.NotNil(t, snap)
		assert.Equal(t, api.Purple, snap.AutoDirection.Rating)
		require.NotNil(t, snap.AutoDirection.SubType)
		assert.Equal(t, api.RatingSubTypeIncomplete, *snap.AutoDirection.SubType)

		foundSeedNC := false
		for _, nc := range snap.NotChecked {
			if strings.Contains(nc.Item, "Aerodrome and runway reference data") {
				foundSeedNC = true
				assert.Contains(t, strings.ToLower(nc.Item), wantSubstr)
			}
		}
		assert.True(t, foundSeedNC, "expected reference seed not_checked entry containing %q", wantSubstr)

		ratings := make(map[string]api.Rating, len(snap.Findings))
		for _, f := range snap.Findings {
			if f.CheckCode != nil && f.Rating != nil {
				ratings[*f.CheckCode] = *f.Rating
			}
		}
		assert.Equal(t, api.Purple, ratings[rules.CheckCrosswind])
		assert.Equal(t, api.Purple, ratings[rules.CheckTailwind])
		assert.Equal(t, api.Purple, ratings[rules.CheckDaylight])
		assert.Equal(t, api.Green, ratings[rules.CheckVisibility])
		assert.Equal(t, api.Green, ratings[rules.CheckSurfaceWind])
	}

	degradedStates := []struct {
		name       string
		enabled    bool
		status     string
		wantSubstr string
	}{
		{name: "enabled_false", enabled: false, status: "ok", wantSubstr: "disabled"},
		{name: "stale", enabled: true, status: "stale", wantSubstr: "stale"},
		{name: "failed", enabled: true, status: "failed", wantSubstr: "failed"},
		{name: "running", enabled: true, status: "running", wantSubstr: "running"},
		{name: "missing", enabled: true, status: "missing", wantSubstr: "unavailable"},
	}

	for _, tc := range degradedStates {
		t.Run(tc.name, func(t *testing.T) {
			_, updErr := ownerPool.Exec(
				ctx,
				`UPDATE reference.source_manifest SET enabled = $1, status = $2 WHERE source = 'seed'`,
				tc.enabled,
				tc.status,
			)
			require.NoError(t, updErr)

			createResp, createErr := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
				Body: &api.CreateFlightRequest{
					TargetAerodrome: "LZZ1",
					EtdUtc:          etd,
					RegistrationId:  &regCreated.Id,
				},
			})
			require.NoError(t, createErr)
			created, isCreated := createResp.(api.CreateFlight201JSONResponse)
			require.True(t, isCreated, "expected 201 for state %s, got %T", tc.name, createResp)
			assertDegradedSnapshot(t, created.LatestSnapshot, tc.wantSubstr)

			refResp, refErr := h.RefreshFlight(sessCtx, api.RefreshFlightRequestObject{Id: created.Id})
			require.NoError(t, refErr)
			refreshed, isRefreshed := refResp.(api.RefreshFlight200JSONResponse)
			require.True(t, isRefreshed, "expected 200 refresh for state %s, got %T", tc.name, refResp)
			assertDegradedSnapshot(t, refreshed.LatestSnapshot, tc.wantSubstr)
		})
	}

	// restore enabled=true, status=ok and verify genuine concurrent mutations still return 409
	_, err = ownerPool.Exec(
		ctx,
		`UPDATE reference.source_manifest SET enabled = true, status = 'ok' WHERE source = 'seed'`,
	)
	require.NoError(t, err)

	baseCreateResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{
			TargetAerodrome: "LZZ1",
			EtdUtc:          etd,
			RegistrationId:  &regCreated.Id,
		},
	})
	require.NoError(t, err)
	baseFlight, ok := baseCreateResp.(api.CreateFlight201JSONResponse)
	require.True(t, ok)

	// concurrent enabled flip mid-request returns 409 on create
	fetcher.setOnFetch(func() {
		_, updErr := ownerPool.Exec(
			ctx,
			`UPDATE reference.source_manifest SET enabled = false WHERE source = 'seed'`,
		)
		require.NoError(t, updErr)
	})
	flipCreateResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{
			TargetAerodrome: "LZZ1",
			EtdUtc:          etd,
			RegistrationId:  &regCreated.Id,
		},
	})
	require.NoError(t, err)
	_, ok = flipCreateResp.(api.CreateFlight409JSONResponse)
	assert.True(t, ok)

	// restore enabled=true, then flip status mid-refresh -> 409
	_, err = ownerPool.Exec(
		ctx,
		`UPDATE reference.source_manifest SET enabled = true, status = 'ok' WHERE source = 'seed'`,
	)
	require.NoError(t, err)

	fetcher.setOnFetch(func() {
		_, updErr := ownerPool.Exec(
			ctx,
			`UPDATE reference.source_manifest SET status = 'stale' WHERE source = 'seed'`,
		)
		require.NoError(t, updErr)
	})
	flipRefreshResp, err := h.RefreshFlight(sessCtx, api.RefreshFlightRequestObject{Id: baseFlight.Id})
	require.NoError(t, err)
	_, ok = flipRefreshResp.(api.RefreshFlight409JSONResponse)
	assert.True(t, ok)

	// restore ok, then mutate seed valid_to mid-refresh -> 409
	_, err = ownerPool.Exec(
		ctx,
		`UPDATE reference.source_manifest SET enabled = true, status = 'ok' WHERE source = 'seed'`,
	)
	require.NoError(t, err)

	fixtureBytes, err := os.ReadFile(filepath.Join("..", "..", "deploy", "dev", "seed-fixture.yaml"))
	require.NoError(t, err)
	shortenedSeed := strings.Replace(
		string(fixtureBytes),
		`edition_valid_to: "2027-01-20"`,
		`edition_valid_to: "2027-01-12"`,
		1,
	)
	require.NotEqual(t, string(fixtureBytes), shortenedSeed)

	fetcher.setOnFetch(func() {
		_, seedErr := db.LoadSeedBytes(ctx, ownerPool, []byte(shortenedSeed), db.SeedOptions{})
		require.NoError(t, seedErr)
	})
	validToRefreshResp, err := h.RefreshFlight(sessCtx, api.RefreshFlightRequestObject{Id: baseFlight.Id})
	require.NoError(t, err)
	_, ok = validToRefreshResp.(api.RefreshFlight409JSONResponse)
	assert.True(t, ok)
}

type slowTimeoutWeatherFetcher struct {
	blockDuration time.Duration
	now           time.Time
}

func (f *slowTimeoutWeatherFetcher) FetchBatch(
	ctx context.Context,
	reqs []weather.FetchRequest,
	_ bool,
) ([]weather.FetchResult, []error) {
	results := make([]weather.FetchResult, len(reqs))
	errs := make([]error, len(reqs))
	timer := time.NewTimer(f.blockDuration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		for i := range reqs {
			errs[i] = ctx.Err()
		}
	case <-timer.C:
		for i, req := range reqs {
			results[i] = weather.FetchResult{
				StationICAO: req.StationICAO,
				Kind:        req.Kind,
				Status:      weather.FetchStatusEmpty,
				FetchedAt:   f.now,
			}
		}
	}
	return results, errs
}

func TestFlights_FetchDeadlinePersistsWithout500(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	store := auth.NewPGStore(appPool)
	user, err := store.UpsertUserAndBootstrap(ctx, "sub-flights-fetch-deadline", "fetch-deadline@example.test")
	require.NoError(t, err)

	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    user.ID,
		OIDCSub:   user.OIDCSub,
		Email:     user.Email,
		CSRFToken: "csrf-fetch-deadline",
	})

	now := time.Date(2026, time.December, 26, 9, 15, 0, 0, time.UTC)
	etd := time.Date(2026, time.December, 26, 10, 0, 0, 0, time.UTC)

	loadedRules, err := rules.Load()
	require.NoError(t, err)

	slowFetcher := &slowTimeoutWeatherFetcher{
		blockDuration: 200 * time.Millisecond,
		now:           now,
	}
	svc := briefing.NewService(appPool, loadedRules, slowFetcher, nil, "test-1.0", logging.New(io.Discard)).
		WithClock(func() time.Time { return now }).
		WithFetchDeadline(50 * time.Millisecond)
	h := api.NewHandler(appPool, logging.New(io.Discard)).
		WithClock(func() time.Time { return now }).
		WithBriefingService(svc)

	start := time.Now()
	createResp, err := h.CreateFlight(sessCtx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{
			TargetAerodrome: "LZZ1",
			EtdUtc:          etd,
		},
	})
	elapsed := time.Since(start)
	require.NoError(t, err)
	assert.Less(t, elapsed, 180*time.Millisecond)
	require.NoError(t, sessCtx.Err())

	created, ok := createResp.(api.CreateFlight201JSONResponse)
	require.True(t, ok, "expected 201 response instead of 500 when weather fetch hits deadline")
	require.NotNil(t, created.LatestSnapshot)
	assert.NotEqual(t, api.Green, created.LatestSnapshot.AutoDirection.Rating)
	assert.Contains(
		t,
		[]api.Rating{api.Unknown, api.Purple},
		created.LatestSnapshot.AutoDirection.Rating,
	)

	foundCouldNotCheck := false
	for _, nc := range created.LatestSnapshot.NotChecked {
		if nc.Reason == api.NotCheckedReasonMissing && strings.Contains(nc.Item, "could not be checked") {
			foundCouldNotCheck = true
			break
		}
	}
	assert.True(t, foundCouldNotCheck, "expected not_checked entry stating source could not be checked")

	// refresh also completes persistence after fetch deadline without returning 500
	refreshResp, err := h.RefreshFlight(sessCtx, api.RefreshFlightRequestObject{Id: created.Id})
	require.NoError(t, err)
	refreshed, ok := refreshResp.(api.RefreshFlight200JSONResponse)
	require.True(t, ok, "expected 200 response on refresh when weather fetch hits deadline")
	require.NotNil(t, refreshed.LatestSnapshot)
	assert.NotEqual(t, api.Green, refreshed.LatestSnapshot.AutoDirection.Rating)
}
