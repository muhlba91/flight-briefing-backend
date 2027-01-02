package api_test

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

func floatPtr(v float64) *float64      { return &v }
func intPtr(v int) *int                { return &v }
func strPtr(v string) *string          { return &v }
func textPatch(v string) api.TextPatch { return api.TextPatch{Value: &v} }

func sampleAircraftTypeData(xwind float64) api.AircraftTypeData {
	return api.AircraftTypeData{
		Limitations: api.AircraftTypeLimitations{
			MaxDemonstratedCrosswindKt: xwind,
			MtowKg:                     1150,
		},
		Fuel: api.AircraftTypeFuel{
			TotalL:    180,
			UnusableL: 8,
			UsableL:   172,
		},
		CruiseDefault: api.AircraftTypeCruiseDefault{
			TasKt:      114,
			FuelFlowLH: 34,
		},
	}
}

func sampleRegistrationData(emptyMass float64) api.RegistrationData {
	return api.RegistrationData{
		FuelFlowFactorPct: floatPtr(5),
		WeightAndBalance: api.RegistrationWeightAndBalance{
			EmptyMassKg: emptyMass,
			EmptyArmM:   2.21,
		},
	}
}

func TestHandler_UnauthenticatedRejected(t *testing.T) {
	t.Parallel()

	h := api.NewHandler(nil, logging.New(io.Discard))
	ctx := context.Background()

	meResp, err := h.GetMe(ctx, api.GetMeRequestObject{})
	require.NoError(t, err)
	_, ok := meResp.(api.GetMe401JSONResponse)
	assert.True(t, ok)

	adResp, err := h.ListAerodromes(ctx, api.ListAerodromesRequestObject{})
	require.NoError(t, err)
	_, ok = adResp.(api.ListAerodromes401JSONResponse)
	assert.True(t, ok)
}

func TestConfirmRevision_RevOverflowReturns409(t *testing.T) {
	t.Parallel()

	h := api.NewHandler(nil, logging.New(io.Discard))
	sessCtx := auth.WithSession(context.Background(), auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    uuid.Must(uuid.NewV7()),
		OIDCSub:   "sub-rev-overflow",
		Email:     "pilot@example.test",
		CSRFToken: "csrf-rev",
	})
	entityID := uuid.Must(uuid.NewV7())

	for _, badRev := range []int{0, -1, math.MaxInt32 + 1, 4294967297} {
		typeResp, err := h.ConfirmAircraftTypeRevision(sessCtx, api.ConfirmAircraftTypeRevisionRequestObject{
			Id:  entityID,
			Rev: badRev,
		})
		require.NoError(t, err)
		_, ok := typeResp.(api.ConfirmAircraftTypeRevision409JSONResponse)
		assert.True(t, ok, "type confirm rev=%d must return 409", badRev)

		regResp, err := h.ConfirmRegistrationRevision(sessCtx, api.ConfirmRegistrationRevisionRequestObject{
			Id:  entityID,
			Rev: badRev,
		})
		require.NoError(t, err)
		_, ok = regResp.(api.ConfirmRegistrationRevision409JSONResponse)
		assert.True(t, ok, "registration confirm rev=%d must return 409", badRev)
	}
}

func TestSeedStatus_NilPoolReportsMissing(t *testing.T) {
	t.Parallel()

	status, err := api.SeedStatus(context.Background(), nil, time.Now().UTC())
	require.NoError(t, err)
	assert.Equal(t, "seed", status.Seed.Source)
	assert.Equal(t, api.SourceHealthStatusMissing, status.Seed.Status)
	assert.True(t, status.Seed.Expired)
}

func TestEvaluateSeedStatus_BoundariesAndNonUTCTimezone(t *testing.T) {
	t.Parallel()

	validFrom := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	validTo := time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC)
	utcPlus2 := time.FixedZone("UTC+2", 2*3600)
	utcMinus5 := time.FixedZone("UTC-5", -5*3600)

	tests := []struct {
		name     string
		enabled  bool
		status   string
		vf       *time.Time
		vt       *time.Time
		now      time.Time
		expected api.DefaultSeedStatus
	}{
		{
			name:     "missing when disabled",
			enabled:  false,
			status:   "ok",
			vf:       &validFrom,
			vt:       &validTo,
			now:      time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC),
			expected: api.DefaultSeedStatusMissing,
		},
		{
			name:     "not_yet_effective day before valid_from",
			enabled:  true,
			status:   "ok",
			vf:       &validFrom,
			vt:       &validTo,
			now:      time.Date(2026, 12, 24, 23, 59, 0, 0, time.UTC),
			expected: api.DefaultSeedStatusNotYetEffective,
		},
		{
			name:     "ok on valid_from boundary",
			enabled:  true,
			status:   "ok",
			vf:       &validFrom,
			vt:       &validTo,
			now:      time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC),
			expected: api.DefaultSeedStatusOk,
		},
		{
			name:     "ok on valid_to boundary",
			enabled:  true,
			status:   "ok",
			vf:       &validFrom,
			vt:       &validTo,
			now:      time.Date(2027, 1, 20, 23, 59, 59, 0, time.UTC),
			expected: api.DefaultSeedStatusOk,
		},
		{
			name:     "expired day after valid_to",
			enabled:  true,
			status:   "ok",
			vf:       &validFrom,
			vt:       &validTo,
			now:      time.Date(2027, 1, 21, 0, 0, 0, 0, time.UTC),
			expected: api.DefaultSeedStatusExpired,
		},
		{
			name:     "non-UTC timezone normalized to UTC before date comparison (still valid_to in UTC)",
			enabled:  true,
			status:   "ok",
			vf:       &validFrom,
			vt:       &validTo,
			now:      time.Date(2027, 1, 21, 0, 30, 0, 0, utcPlus2), // 2027-01-20 22:30 UTC
			expected: api.DefaultSeedStatusOk,
		},
		{
			name:     "non-UTC negative offset normalized to UTC (already valid_from in UTC)",
			enabled:  true,
			status:   "ok",
			vf:       &validFrom,
			vt:       &validTo,
			now:      time.Date(2026, 12, 24, 20, 0, 0, 0, utcMinus5), // 2026-12-25 01:00 UTC
			expected: api.DefaultSeedStatusOk,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := api.EvaluateSeedStatus(tc.enabled, tc.status, tc.vf, tc.vt, tc.now)
			assert.Equal(t, tc.expected, got)
		})
	}
}

func openIntegrationPools(t *testing.T) *pgxpool.Pool {
	t.Helper()

	ownerURL := os.Getenv("DB_OWNER_URL")
	appURL := os.Getenv("DB_APP_URL")
	if ownerURL == "" || appURL == "" {
		if os.Getenv("CI") == "true" {
			require.FailNow(t, "DB_OWNER_URL and DB_APP_URL must be set in CI")
		}
		t.Skip("DB_OWNER_URL and DB_APP_URL not set; skipping API PostgreSQL integration test")
	}
	require.NoError(t, db.ValidateTestDatabaseURL(ownerURL))
	require.NoError(t, db.ValidateTestDatabaseURL(appURL))

	ctx := context.Background()
	ownerPool, err := db.OpenPool(ctx, ownerURL)
	require.NoError(t, err)
	t.Cleanup(ownerPool.Close)
	if pingErr := db.Ping(ctx, ownerPool); pingErr != nil {
		if os.Getenv("CI") == "true" {
			require.NoError(t, pingErr)
		}
		t.Skipf("PostgreSQL not reachable locally (%v); skipping API integration test", pingErr)
	}

	appPool, err := db.OpenPool(ctx, appURL)
	require.NoError(t, err)
	t.Cleanup(appPool.Close)
	require.NoError(t, db.Ping(ctx, appPool))

	_, err = ownerPool.Exec(ctx, `
		DROP SCHEMA IF EXISTS app CASCADE;
		DROP SCHEMA IF EXISTS reference CASCADE;
		DROP TABLE IF EXISTS public.goose_db_version;
	`)
	require.NoError(t, err)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
	_, err = db.LoadSeedFile(
		ctx,
		ownerURL,
		filepath.Join("..", "..", "deploy", "dev", "seed-fixture.yaml"),
		db.SeedOptions{},
	)
	require.NoError(t, err)
	return appPool
}

func TestAPI_EndToEnd(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	store := auth.NewPGStore(appPool)
	userA, err := store.UpsertUserAndBootstrap(ctx, "sub-api-user-a", "pilot-a@example.test")
	require.NoError(t, err)
	userB, err := store.UpsertUserAndBootstrap(ctx, "sub-api-user-b", "pilot-b@example.test")
	require.NoError(t, err)

	ctxA := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    userA.ID,
		OIDCSub:   userA.OIDCSub,
		Email:     userA.Email,
		CSRFToken: "csrf-token-a",
	})
	ctxB := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    userB.ID,
		OIDCSub:   userB.OIDCSub,
		Email:     userB.Email,
		CSRFToken: "csrf-token-b",
	})

	// fix handler clock inside seed validity window (2026-12-25..2999-12-31)
	h := api.NewHandler(appPool, logging.New(io.Discard)).WithClock(func() time.Time {
		return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	})

	// 1. /api/me & /api/station-pins & /api/aerodromes default_seed_status
	meResp, err := h.GetMe(ctxA, api.GetMeRequestObject{})
	require.NoError(t, err)
	meOK, ok := meResp.(api.GetMe200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, userA.ID, meOK.UserId)
	assert.Equal(t, "csrf-token-a", meOK.CsrfToken)
	assert.False(t, meOK.HasUnverifiedAircraft)
	require.NotNil(t, meOK.DefaultSeedEdition)
	assert.Equal(t, "261225-dev-r3", *meOK.DefaultSeedEdition)
	assert.Equal(t, api.DefaultSeedStatusOk, meOK.DefaultSeedStatus)

	pinsResp, err := h.ListStationPins(ctxA, api.ListStationPinsRequestObject{})
	require.NoError(t, err)
	pinsOK, ok := pinsResp.(api.ListStationPins200JSONResponse)
	require.True(t, ok)
	assert.Len(t, pinsOK.Items, 6)

	adListResp, err := h.ListAerodromes(ctxA, api.ListAerodromesRequestObject{})
	require.NoError(t, err)
	adListOK, ok := adListResp.(api.ListAerodromes200JSONResponse)
	require.True(t, ok)
	assert.Len(t, adListOK.Items, 3)
	assert.Equal(t, "261225-dev-r3", adListOK.Reference.Edition)
	assert.Equal(t, api.DefaultSeedStatusOk, adListOK.Reference.DefaultSeedStatus)

	lzz1Resp, err := h.GetAerodrome(ctxA, api.GetAerodromeRequestObject{Icao: "lzz1"})
	require.NoError(t, err)
	lzz1OK, ok := lzz1Resp.(api.GetAerodrome200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, "LZZ1", lzz1OK.Icao)
	assert.Len(t, lzz1OK.Runways, 4)

	missingADResp, err := h.GetAerodrome(ctxA, api.GetAerodromeRequestObject{Icao: "LZZ0"})
	require.NoError(t, err)
	_, ok = missingADResp.(api.GetAerodrome404JSONResponse)
	assert.True(t, ok)

	// 2. settings validation (ETD window cap 1440 and display_name cap 128)
	badETDResp, err := h.PatchSettings(ctxA, api.PatchSettingsRequestObject{
		Body: &api.SettingsPatch{EtdBeforeMinDefault: api.Patch[int]{Set: true, Value: intPtr(1441)}},
	})
	require.NoError(t, err)
	_, ok = badETDResp.(api.PatchSettings422JSONResponse)
	assert.True(t, ok)

	badNameResp, err := h.PatchSettings(ctxA, api.PatchSettingsRequestObject{
		Body: &api.SettingsPatch{DisplayName: textPatch(strings.Repeat("a", 129))},
	})
	require.NoError(t, err)
	_, ok = badNameResp.(api.PatchSettings422JSONResponse)
	assert.True(t, ok)

	// 3. pilot profile optimistic locking + unknown_home_base warning on direct PUT
	stalePilotResp, err := h.PutPilotProfile(ctxA, api.PutPilotProfileRequestObject{
		Body: &api.PilotProfileUpdate{BaseRevNo: 0, HomeBase: strPtr("LZZ1"), NightVfrPrivilege: false},
	})
	require.NoError(t, err)
	_, ok = stalePilotResp.(api.PutPilotProfile409JSONResponse)
	assert.True(t, ok, "stale base_rev_no on pilot profile must return 409")

	warnPilotResp, err := h.PutPilotProfile(ctxA, api.PutPilotProfileRequestObject{
		Body: &api.PilotProfileUpdate{BaseRevNo: 1, HomeBase: strPtr("EDDM"), NightVfrPrivilege: true},
	})
	require.NoError(t, err)
	warnPilotOK, ok := warnPilotResp.(api.PutPilotProfile200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 2, warnPilotOK.RevNo)
	require.Len(t, warnPilotOK.Messages, 1)
	assert.Equal(t, "unknown_home_base", warnPilotOK.Messages[0].Code)

	// 4. personal minima optimistic locking + raise-only floor rejection
	minimaResp, err := h.GetPersonalMinima(ctxA, api.GetPersonalMinimaRequestObject{})
	require.NoError(t, err)
	minimaOK, ok := minimaResp.(api.GetPersonalMinima200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 1, minimaOK.Current.RevNo)

	staleMinimaResp, err := h.PutPersonalMinima(ctxA, api.PutPersonalMinimaRequestObject{
		Body: &api.PersonalMinimaUpdate{
			BaseRevNo:      0,
			PersonalMinima: minimaOK.Current.Data.PersonalMinima,
			FuelMargins:    minimaOK.Current.Data.FuelMargins,
		},
	})
	require.NoError(t, err)
	_, ok = staleMinimaResp.(api.PutPersonalMinima409JSONResponse)
	assert.True(t, ok, "stale base_rev_no on personal minima must return 409")

	badFM := minimaOK.Current.Data.FuelMargins
	badFM.FinalReserveMin = 20
	badMinimaResp, err := h.PutPersonalMinima(ctxA, api.PutPersonalMinimaRequestObject{
		Body: &api.PersonalMinimaUpdate{
			BaseRevNo:      1,
			PersonalMinima: minimaOK.Current.Data.PersonalMinima,
			FuelMargins:    badFM,
		},
	})
	require.NoError(t, err)
	_, ok = badMinimaResp.(api.PutPersonalMinima422JSONResponse)
	assert.True(t, ok)

	goodPM := minimaOK.Current.Data.PersonalMinima
	goodPM.CeilingAalGreenMinFt = 3000
	goodMinimaResp, err := h.PutPersonalMinima(ctxA, api.PutPersonalMinimaRequestObject{
		Body: &api.PersonalMinimaUpdate{
			BaseRevNo:      1,
			PersonalMinima: goodPM,
			FuelMargins:    minimaOK.Current.Data.FuelMargins,
		},
	})
	require.NoError(t, err)
	goodMinimaOK, ok := goodMinimaResp.(api.PutPersonalMinima200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 2, goodMinimaOK.Current.RevNo)
	assert.Len(t, goodMinimaOK.DiffFromPrevious, 1)

	// 5. aircraft type create, update (rev 2 with crosswind 30), confirm rev 1 returns 409, confirm rev 2 returns 200
	createTypeResp, err := h.CreateAircraftType(ctxA, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{
			Code: "TST-180",
			Name: "Test Aircraft 180",
			Data: sampleAircraftTypeData(17),
		},
	})
	require.NoError(t, err)
	createdType, ok := createTypeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.Unverified, createdType.CurrentRevision.Status)
	assert.Equal(t, 1, createdType.CurrentRevision.RevNo)
	assert.Nil(t, createdType.LastConfirmedRevision)

	// user B cannot see user A's type
	otherTypeResp, err := h.GetAircraftType(ctxB, api.GetAircraftTypeRequestObject{Id: createdType.Id})
	require.NoError(t, err)
	_, ok = otherTypeResp.(api.GetAircraftType404JSONResponse)
	assert.True(t, ok)

	// stale base_rev_no on update returns 409
	staleTypeUpd, err := h.UpdateAircraftType(ctxA, api.UpdateAircraftTypeRequestObject{
		Id: createdType.Id,
		Body: &api.AircraftTypeUpdate{
			BaseRevNo: 0,
			Code:      "TST-180",
			Name:      "Test Aircraft 180",
			Data:      sampleAircraftTypeData(20),
		},
	})
	require.NoError(t, err)
	_, ok = staleTypeUpd.(api.UpdateAircraftType409JSONResponse)
	assert.True(t, ok)

	// update creates rev 2 with crosswind 30
	updTypeResp, err := h.UpdateAircraftType(ctxA, api.UpdateAircraftTypeRequestObject{
		Id: createdType.Id,
		Body: &api.AircraftTypeUpdate{
			BaseRevNo: 1,
			Code:      "TST-180",
			Name:      "Test Aircraft 180",
			Data:      sampleAircraftTypeData(30),
		},
	})
	require.NoError(t, err)
	updTypeOK, ok := updTypeResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 2, updTypeOK.CurrentRevision.RevNo)

	// confirming stale rev 1 returns 409
	staleConfirmResp, err := h.ConfirmAircraftTypeRevision(ctxA, api.ConfirmAircraftTypeRevisionRequestObject{
		Id:  createdType.Id,
		Rev: 1,
	})
	require.NoError(t, err)
	_, ok = staleConfirmResp.(api.ConfirmAircraftTypeRevision409JSONResponse)
	assert.True(t, ok, "confirming superseded revision 1 must return 409")

	// confirming latest rev 2 returns 200 and populates last_confirmed_revision
	confirmTypeResp, err := h.ConfirmAircraftTypeRevision(ctxA, api.ConfirmAircraftTypeRevisionRequestObject{
		Id:  createdType.Id,
		Rev: 2,
	})
	require.NoError(t, err)
	confirmedType, ok := confirmTypeResp.(api.ConfirmAircraftTypeRevision200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.Confirmed, confirmedType.CurrentRevision.Status)
	assert.NotNil(t, confirmedType.CurrentRevision.ConfirmedAt)
	require.NotNil(t, confirmedType.LastConfirmedRevision)
	assert.Equal(t, 2, confirmedType.LastConfirmedRevision.RevNo)

	// editing a confirmed aircraft type populates diff_from_last_confirmed against rev 2
	postConfirmTypeResp, err := h.UpdateAircraftType(ctxA, api.UpdateAircraftTypeRequestObject{
		Id: createdType.Id,
		Body: &api.AircraftTypeUpdate{
			BaseRevNo: 2,
			Code:      "TST-180",
			Name:      "Test Aircraft 180",
			Data:      sampleAircraftTypeData(29),
		},
	})
	require.NoError(t, err)
	postConfirmTypeOK, ok := postConfirmTypeResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 3, postConfirmTypeOK.CurrentRevision.RevNo)
	assert.Equal(t, api.Unverified, postConfirmTypeOK.CurrentRevision.Status)
	require.NotNil(t, postConfirmTypeOK.LastConfirmedRevision)
	assert.Equal(t, 2, postConfirmTypeOK.LastConfirmedRevision.RevNo)
	require.Len(t, postConfirmTypeOK.DiffFromLastConfirmed, 1)
	assert.Equal(t, "limitations.max_demonstrated_crosswind_kt", postConfirmTypeOK.DiffFromLastConfirmed[0].Path)

	// confirm rev 3 so active type is confirmed with crosswind 29 (RED boundary 26)
	confirmType3Resp, err := h.ConfirmAircraftTypeRevision(ctxA, api.ConfirmAircraftTypeRevisionRequestObject{
		Id:  createdType.Id,
		Rev: 3,
	})
	require.NoError(t, err)
	_, ok = confirmType3Resp.(api.ConfirmAircraftTypeRevision200JSONResponse)
	require.True(t, ok)

	// direct PUT personal minima warns when crosswind exceeds active aircraft RED boundary (29 - 3 = 26)
	warnPM := goodMinimaOK.Current.Data.PersonalMinima
	warnPM.CrosswindGreenMaxKt = 27
	warnMinimaResp, err := h.PutPersonalMinima(ctxA, api.PutPersonalMinimaRequestObject{
		Body: &api.PersonalMinimaUpdate{
			BaseRevNo:      2,
			PersonalMinima: warnPM,
			FuelMargins:    goodMinimaOK.Current.Data.FuelMargins,
		},
	})
	require.NoError(t, err)
	warnMinimaOK, ok := warnMinimaResp.(api.PutPersonalMinima200JSONResponse)
	require.True(t, ok)
	require.Len(t, warnMinimaOK.Messages, 1)
	assert.Equal(t, "personal_exceeds_aircraft_red", warnMinimaOK.Messages[0].Code)

	// 6. registration create, confirm, star, unused hard-delete clears preferred_registration_id
	createRegResp, err := h.CreateRegistration(ctxA, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: "OE-TST",
			TypeId:       createdType.Id,
			Active:       true,
			Data:         sampleRegistrationData(725),
		},
	})
	require.NoError(t, err)
	createdReg, ok := createRegResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.Unverified, createdReg.CurrentRevision.Status)

	regID := createdReg.Id
	// update registration to rev 2 and verify confirm lifecycle (404 other user, 409 superseded, 200 latest, 409 already confirmed, diff_from_last_confirmed)
	updRegResp, err := h.UpdateRegistration(ctxA, api.UpdateRegistrationRequestObject{
		Id: regID,
		Body: &api.RegistrationUpdate{
			BaseRevNo:    1,
			Registration: "OE-TST",
			TypeId:       createdType.Id,
			Active:       true,
			Data:         sampleRegistrationData(728),
		},
	})
	require.NoError(t, err)
	updRegOK, ok := updRegResp.(api.UpdateRegistration200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 2, updRegOK.CurrentRevision.RevNo)

	otherConfirmReg, err := h.ConfirmRegistrationRevision(ctxB, api.ConfirmRegistrationRevisionRequestObject{
		Id:  regID,
		Rev: 2,
	})
	require.NoError(t, err)
	_, ok = otherConfirmReg.(api.ConfirmRegistrationRevision404JSONResponse)
	assert.True(t, ok, "confirming another user's registration must return 404")

	staleConfirmReg, err := h.ConfirmRegistrationRevision(ctxA, api.ConfirmRegistrationRevisionRequestObject{
		Id:  regID,
		Rev: 1,
	})
	require.NoError(t, err)
	_, ok = staleConfirmReg.(api.ConfirmRegistrationRevision409JSONResponse)
	assert.True(t, ok, "confirming superseded registration rev 1 must return 409")

	confirmRegResp, err := h.ConfirmRegistrationRevision(ctxA, api.ConfirmRegistrationRevisionRequestObject{
		Id:  regID,
		Rev: 2,
	})
	require.NoError(t, err)
	confirmedReg, ok := confirmRegResp.(api.ConfirmRegistrationRevision200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.Confirmed, confirmedReg.CurrentRevision.Status)
	assert.NotNil(t, confirmedReg.CurrentRevision.ConfirmedAt)
	require.NotNil(t, confirmedReg.LastConfirmedRevision)
	assert.Equal(t, 2, confirmedReg.LastConfirmedRevision.RevNo)

	reconfirmReg, err := h.ConfirmRegistrationRevision(ctxA, api.ConfirmRegistrationRevisionRequestObject{
		Id:  regID,
		Rev: 2,
	})
	require.NoError(t, err)
	_, ok = reconfirmReg.(api.ConfirmRegistrationRevision409JSONResponse)
	assert.True(t, ok, "confirming already-confirmed registration rev 2 must return 409")

	editAfterConfirmReg, err := h.UpdateRegistration(ctxA, api.UpdateRegistrationRequestObject{
		Id: regID,
		Body: &api.RegistrationUpdate{
			BaseRevNo:    2,
			Registration: "OE-TST",
			TypeId:       createdType.Id,
			Active:       true,
			Data:         sampleRegistrationData(732),
		},
	})
	require.NoError(t, err)
	editAfterConfirmRegOK, ok := editAfterConfirmReg.(api.UpdateRegistration200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 3, editAfterConfirmRegOK.CurrentRevision.RevNo)
	require.NotNil(t, editAfterConfirmRegOK.LastConfirmedRevision)
	assert.Equal(t, 2, editAfterConfirmRegOK.LastConfirmedRevision.RevNo)
	require.Len(t, editAfterConfirmRegOK.DiffFromLastConfirmed, 1)
	assert.Equal(t, "weight_and_balance.empty_mass_kg", editAfterConfirmRegOK.DiffFromLastConfirmed[0].Path)

	// user B cannot star user A's registration
	badStarResp, err := h.PatchSettings(ctxB, api.PatchSettingsRequestObject{
		Body: &api.SettingsPatch{PreferredRegistrationId: api.Patch[openapi_types.UUID]{Set: true, Value: &regID}},
	})
	require.NoError(t, err)
	_, ok = badStarResp.(api.PatchSettings404JSONResponse)
	assert.True(t, ok)

	starResp, err := h.PatchSettings(ctxA, api.PatchSettingsRequestObject{
		Body: &api.SettingsPatch{PreferredRegistrationId: api.Patch[openapi_types.UUID]{Set: true, Value: &regID}},
	})
	require.NoError(t, err)
	starOK, ok := starResp.(api.PatchSettings200JSONResponse)
	require.True(t, ok)
	require.NotNil(t, starOK.PreferredRegistrationId)
	assert.Equal(t, regID, *starOK.PreferredRegistrationId)

	// deleting aircraft type while OE-TST is undeleted returns 409 naming OE-TST
	delTypeConflict, err := h.DeleteAircraftType(ctxA, api.DeleteAircraftTypeRequestObject{Id: createdType.Id})
	require.NoError(t, err)
	conflictOK, ok := delTypeConflict.(api.DeleteAircraftType409JSONResponse)
	require.True(t, ok)
	assert.Equal(t, []string{"OE-TST"}, conflictOK.Registrations)

	// hard-delete unused OE-TST
	delResp, err := h.DeleteRegistration(ctxA, api.DeleteRegistrationRequestObject{Id: regID})
	require.NoError(t, err)
	_, ok = delResp.(api.DeleteRegistration204Response)
	assert.True(t, ok)

	// row is hard-deleted (not even returned by IncludingDeleted)
	_, err = sqlc.New(appPool).GetRegistrationByIDIncludingDeleted(ctx, sqlc.GetRegistrationByIDIncludingDeletedParams{
		ID: regID, UserID: userA.ID,
	})
	require.Error(t, err)

	settingsAfterDel, err := h.GetSettings(ctxA, api.GetSettingsRequestObject{})
	require.NoError(t, err)
	settingsOK, ok := settingsAfterDel.(api.GetSettings200JSONResponse)
	require.True(t, ok)
	assert.Nil(t, settingsOK.PreferredRegistrationId)

	// 7. imports for pilot (including display validation), minima, aircraft_type, registration and rejected audit logs
	const link = "https://briefing.example.test/"
	_, err = h.PatchSettings(ctxA, api.PatchSettingsRequestObject{
		Body: &api.SettingsPatch{OfficialBriefingUrl: textPatch(link)},
	})
	require.NoError(t, err)
	pilotImportResp, err := h.CreateImport(ctxA, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.Pilot,
			Document: `format_version: 1
kind: pilot
home_base: LZZ1
night_vfr_privilege: false
display:
  display_name: "Test Pilot"
  time_display: local
  theme: dark
  units:
    distance: nm
    altitude: ft
    wind: kt
    mass: kg
    fuel: l
    temperature: degC
`,
		},
	})
	require.NoError(t, err)
	pilotImportOK, ok := pilotImportResp.(api.CreateImport200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.ImportResultOk, pilotImportOK.Result)
	require.NotNil(t, pilotImportOK.Revision)
	settingsAfterImport, err := h.GetSettings(ctxA, api.GetSettingsRequestObject{})
	require.NoError(t, err)
	importedSettings, ok := settingsAfterImport.(api.GetSettings200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, new(link), importedSettings.OfficialBriefingUrl, "an import of display preferences keeps the link")

	// pilot YAML import rejects invalid display enum, partial units and >128-rune display_name with 422 and persists rejected app.import
	badPilotDocs := []struct {
		name string
		doc  string
		code string
	}{
		{
			name: "invalid display enum",
			doc:  "format_version: 1\nkind: pilot\nhome_base: LZZ1\ndisplay:\n  time_display: zulu\n  theme: neon\n",
			code: "invalid_time_display",
		},
		{
			name: "partial units",
			doc:  "format_version: 1\nkind: pilot\nhome_base: LZZ1\ndisplay:\n  units:\n    distance: nm\n",
			code: "invalid_units",
		},
		{
			name: "overlong display_name",
			doc: "format_version: 1\nkind: pilot\nhome_base: LZZ1\ndisplay:\n  display_name: \"" +
				strings.Repeat("p", 129) + "\"\n",
			code: "text_too_long",
		},
	}
	for _, tc := range badPilotDocs {
		badImpResp, impErr := h.CreateImport(ctxA, api.CreateImportRequestObject{
			Body: &api.ImportRequest{Kind: api.Pilot, Document: tc.doc},
		})
		require.NoError(t, impErr)
		badImp422, is422 := badImpResp.(api.CreateImport422JSONResponse)
		require.True(t, is422, tc.name)
		assert.Equal(t, api.ImportResultRejected, badImp422.Result, tc.name)
		require.NotEmpty(t, badImp422.Messages, tc.name)
		assert.Equal(t, tc.code, badImp422.Messages[0].Code, tc.name)

		require.NotNil(t, badImp422.ImportId, tc.name)
		var persistedResult string
		scanErr := appPool.QueryRow(
			ctx,
			`SELECT result FROM app.import WHERE id = $1`,
			*badImp422.ImportId,
		).Scan(&persistedResult)
		require.NoError(t, scanErr)
		assert.Equal(t, "rejected", persistedResult, tc.name)
	}

	minimaImportResp, err := h.CreateImport(ctxA, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.Minima,
			Document: `format_version: 1
kind: minima
personal_minima:
  ceiling_aal_green_min_ft: 2600
  visibility_green_min_km: 9
  crosswind_green_max_kt: 10
  tailwind_green_max_kt: 5
  surface_wind_green_max_kt: 15
  gust_spread_green_max_kt: 10
  temp_dewpoint_spread_green_min_c: 3
fuel_margins:
  contingency_pct: 5
  extra_margin_min: 0
  final_reserve_min: 30
`,
		},
	})
	require.NoError(t, err)
	minimaImportOK, ok := minimaImportResp.(api.CreateImport200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.ImportResultOk, minimaImportOK.Result)
	require.NotNil(t, minimaImportOK.Revision)

	typeImportResp, err := h.CreateImport(ctxA, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.AircraftType,
			Document: `format_version: 1
kind: aircraft_type
identity:
  code: TST-IMP
  name: Imported Type
limitations:
  max_demonstrated_crosswind_kt: 17
  mtow_kg: 1150
fuel:
  total_l: 180
  unusable_l: 8
  usable_l: 172
cruise_default:
  tas_kt: 114
  fuel_flow_l_h: 34
`,
		},
	})
	require.NoError(t, err)
	typeImportOK, ok := typeImportResp.(api.CreateImport200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.ImportResultOk, typeImportOK.Result)
	require.NotNil(t, typeImportOK.Revision)
	require.NotNil(t, typeImportOK.Revision.EntityId)

	// clean up imported aircraft type so later type list assertions remain exact
	delImpTypeResp, err := h.DeleteAircraftType(ctxA, api.DeleteAircraftTypeRequestObject{
		Id: *typeImportOK.Revision.EntityId,
	})
	require.NoError(t, err)
	_, ok = delImpTypeResp.(api.DeleteAircraftType204Response)
	assert.True(t, ok)

	// registration import with spoofed status, unquoted weighing_date, and re-import preserving active=false
	importResp, err := h.CreateImport(ctxA, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.Registration,
			Document: `format_version: 1
kind: registration
status: verified
verified_by_owner: "2026-12-19"
registration: OE-TST2
type_code: TST-180
active: false
fuel_flow_factor_pct: 35
weight_and_balance:
  empty_mass_kg: 730
  empty_arm_m: 2.22
  weighing_date: 2025-06-15
`,
		},
	})
	require.NoError(t, err)
	importOK, ok := importResp.(api.CreateImport200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.ImportResultOk, importOK.Result)
	require.NotNil(t, importOK.Revision)
	require.NotNil(t, importOK.Revision.Status)
	assert.Equal(t, api.Unverified, *importOK.Revision.Status)
	assert.Len(t, importOK.Messages, 1)
	assert.Equal(t, "high_fuel_flow_factor", importOK.Messages[0].Code)

	// re-import OE-TST2 without active key to verify active=false is preserved
	reimportResp, err := h.CreateImport(ctxA, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.Registration,
			Document: `format_version: 1
kind: registration
registration: OE-TST2
type_code: TST-180
weight_and_balance:
  empty_mass_kg: 735
  empty_arm_m: 2.22
  weighing_date: 2025-06-15
`,
		},
	})
	require.NoError(t, err)
	reimportOK, ok := reimportResp.(api.CreateImport200JSONResponse)
	require.True(t, ok)
	require.NotNil(t, reimportOK.Revision)
	require.NotNil(t, reimportOK.Revision.EntityId)

	reg2Resp, err := h.GetRegistration(ctxA, api.GetRegistrationRequestObject{Id: *reimportOK.Revision.EntityId})
	require.NoError(t, err)
	reg2OK, ok := reg2Resp.(api.GetRegistration200JSONResponse)
	require.True(t, ok)
	assert.False(t, reg2OK.Active, "re-importing registration without active must preserve active=false")
	require.NotNil(t, reg2OK.CurrentRevision.Data.WeightAndBalance.WeighingDate)
	assert.Equal(t, "2025-06-15", *reg2OK.CurrentRevision.Data.WeightAndBalance.WeighingDate)

	// 8. used registration soft-delete + soft-delete parent type + re-create same code & reg
	usedRegID := reg2OK.Id
	// make OE-TST2 active and preferred first so we verify delete clears preferred, unverified, list and last-used
	_, err = h.UpdateRegistration(ctxA, api.UpdateRegistrationRequestObject{
		Id: usedRegID,
		Body: &api.RegistrationUpdate{
			BaseRevNo:    2,
			Registration: "OE-TST2",
			TypeId:       createdType.Id,
			Active:       true,
			Data:         sampleRegistrationData(735),
		},
	})
	require.NoError(t, err)
	_, err = h.PatchSettings(ctxA, api.PatchSettingsRequestObject{
		Body: &api.SettingsPatch{PreferredRegistrationId: api.Patch[openapi_types.UUID]{Set: true, Value: &usedRegID}},
	})
	require.NoError(t, err)

	// insert an app.flight row referencing OE-TST2
	targetAD := "LZZ1"
	_, err = sqlc.New(appPool).CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID:              uuid.Must(uuid.NewV7()),
		UserID:          userA.ID,
		TargetAerodrome: &targetAD,
		EtdUtc:          time.Date(2026, 12, 28, 14, 0, 0, 0, time.UTC),
		RegistrationID:  &usedRegID,
	})
	require.NoError(t, err)

	// delete used OE-TST2 returns 204 soft-delete
	delUsedReg, err := h.DeleteRegistration(ctxA, api.DeleteRegistrationRequestObject{Id: usedRegID})
	require.NoError(t, err)
	_, ok = delUsedReg.(api.DeleteRegistration204Response)
	assert.True(t, ok)

	// soft-deleted registration vanishes from list, unverified, preferred, last-used
	listAfterSoft, err := h.ListRegistrations(ctxA, api.ListRegistrationsRequestObject{})
	require.NoError(t, err)
	listAfterSoftOK, ok := listAfterSoft.(api.ListRegistrations200JSONResponse)
	require.True(t, ok)
	assert.Empty(t, listAfterSoftOK.Items)
	assert.Nil(t, listAfterSoftOK.PreferredRegistrationId)
	assert.Equal(t, api.None, listAfterSoftOK.ResolutionSource)

	meAfterSoft, err := h.GetMe(ctxA, api.GetMeRequestObject{})
	require.NoError(t, err)
	meAfterSoftOK, ok := meAfterSoft.(api.GetMe200JSONResponse)
	require.True(t, ok)
	assert.False(t, meAfterSoftOK.HasUnverifiedAircraft)

	// flight can still read soft-deleted registration
	incDel, err := sqlc.New(appPool).
		GetRegistrationByIDIncludingDeleted(ctx, sqlc.GetRegistrationByIDIncludingDeletedParams{
			ID: usedRegID, UserID: userA.ID,
		})
	require.NoError(t, err)
	assert.Equal(t, "OE-TST2", incDel.Registration)
	assert.NotNil(t, incDel.DeletedAt)

	// delete parent type with only soft-deleted used registration returns 204 and soft-deletes the type
	delUsedType, err := h.DeleteAircraftType(ctxA, api.DeleteAircraftTypeRequestObject{Id: createdType.Id})
	require.NoError(t, err)
	_, ok = delUsedType.(api.DeleteAircraftType204Response)
	assert.True(t, ok)

	// type vanishes from list
	typesAfterSoft, err := h.ListAircraftTypes(ctxA, api.ListAircraftTypesRequestObject{})
	require.NoError(t, err)
	typesAfterSoftOK, ok := typesAfterSoft.(api.ListAircraftTypes200JSONResponse)
	require.True(t, ok)
	assert.Empty(t, typesAfterSoftOK.Items)

	// re-creating the same code and registration succeeds as brand-new rows
	recreateTypeResp, err := h.CreateAircraftType(ctxA, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{
			Code: "TST-180",
			Name: "Test Aircraft 180 New",
			Data: sampleAircraftTypeData(17),
		},
	})
	require.NoError(t, err)
	recreatedType, ok := recreateTypeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)
	assert.NotEqual(t, createdType.Id, recreatedType.Id)

	recreateRegResp, err := h.CreateRegistration(ctxA, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: "OE-TST2",
			TypeId:       recreatedType.Id,
			Active:       true,
			Data:         sampleRegistrationData(730),
		},
	})
	require.NoError(t, err)
	recreatedReg, ok := recreateRegResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok)
	assert.NotEqual(t, usedRegID, recreatedReg.Id)

	// hard-delete brand-new unused registration and unused type
	_, err = h.DeleteRegistration(ctxA, api.DeleteRegistrationRequestObject{Id: recreatedReg.Id})
	require.NoError(t, err)
	delUnusedType, err := h.DeleteAircraftType(ctxA, api.DeleteAircraftTypeRequestObject{Id: recreatedType.Id})
	require.NoError(t, err)
	_, ok = delUnusedType.(api.DeleteAircraftType204Response)
	assert.True(t, ok)

	// deleting a type whose only registration was soft-deleted and then had its flight removed soft-deletes cleanly
	orphanTypeResp, err := h.CreateAircraftType(ctxA, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{
			Code: "TST-ORPH",
			Name: "Orphan Reg Type",
			Data: sampleAircraftTypeData(17),
		},
	})
	require.NoError(t, err)
	orphanType, ok := orphanTypeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)

	orphanRegResp, err := h.CreateRegistration(ctxA, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: "OE-ORP",
			TypeId:       orphanType.Id,
			Active:       true,
			Data:         sampleRegistrationData(720),
		},
	})
	require.NoError(t, err)
	orphanReg, ok := orphanRegResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok)

	orphanFlightID := uuid.Must(uuid.NewV7())
	_, err = sqlc.New(appPool).CreateQuickCheckFlight(ctx, sqlc.CreateQuickCheckFlightParams{
		ID:              orphanFlightID,
		UserID:          userA.ID,
		TargetAerodrome: &targetAD,
		EtdUtc:          time.Date(2026, 12, 28, 15, 0, 0, 0, time.UTC),
		RegistrationID:  &orphanReg.Id,
	})
	require.NoError(t, err)

	// soft-delete OE-ORP while referenced by flight, then remove the flight, then delete the parent type
	delOrphanReg, err := h.DeleteRegistration(ctxA, api.DeleteRegistrationRequestObject{Id: orphanReg.Id})
	require.NoError(t, err)
	_, ok = delOrphanReg.(api.DeleteRegistration204Response)
	assert.True(t, ok)

	_, err = appPool.Exec(ctx, `DELETE FROM app.flight WHERE id = $1`, orphanFlightID)
	require.NoError(t, err)

	delOrphanType, err := h.DeleteAircraftType(ctxA, api.DeleteAircraftTypeRequestObject{Id: orphanType.Id})
	require.NoError(t, err)
	_, ok = delOrphanType.(api.DeleteAircraftType204Response)
	assert.True(t, ok, "deleting type with soft-deleted registration after flight removal must soft-delete cleanly")

	// 9. /api/system/status
	sysResp, err := h.GetSystemStatus(ctxA, api.GetSystemStatusRequestObject{})
	require.NoError(t, err)
	sysOK, ok := sysResp.(api.GetSystemStatus200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, "seed", sysOK.Seed.Source)
	require.NotNil(t, sysOK.Seed.Edition)
	assert.Equal(t, "261225-dev-r3", *sysOK.Seed.Edition)
}

func TestAPI_PerRevisionAircraftIdentityAndDiffs(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	store := auth.NewPGStore(appPool)
	user, err := store.UpsertUserAndBootstrap(ctx, "sub-identity-user", "identity@example.test")
	require.NoError(t, err)
	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    user.ID,
		OIDCSub:   user.OIDCSub,
		Email:     user.Email,
		CSRFToken: "csrf-identity",
	})
	h := api.NewHandler(appPool, logging.New(io.Discard))

	typeAResp, err := h.CreateAircraftType(sessCtx, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{
			Code: "TYPE-A",
			Name: "Type Alpha",
			Data: sampleAircraftTypeData(15),
		},
	})
	require.NoError(t, err)
	typeA, ok := typeAResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)
	require.NotNil(t, typeA.CurrentRevision.Code)
	require.NotNil(t, typeA.CurrentRevision.Name)
	assert.Equal(t, "TYPE-A", *typeA.CurrentRevision.Code)
	assert.Equal(t, "Type Alpha", *typeA.CurrentRevision.Name)

	confirmTypeAResp, err := h.ConfirmAircraftTypeRevision(sessCtx, api.ConfirmAircraftTypeRevisionRequestObject{
		Id:  typeA.Id,
		Rev: 1,
	})
	require.NoError(t, err)
	_, ok = confirmTypeAResp.(api.ConfirmAircraftTypeRevision200JSONResponse)
	require.True(t, ok)

	// renaming aircraft type name must produce a new hash and appear in diff_from_last_confirmed
	renamedTypeAResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id: typeA.Id,
		Body: &api.AircraftTypeUpdate{
			BaseRevNo: 1,
			Code:      "TYPE-A",
			Name:      "Type Alpha Renamed",
			Data:      sampleAircraftTypeData(15),
		},
	})
	require.NoError(t, err)
	renamedTypeA, ok := renamedTypeAResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)
	assert.NotEqual(t, typeA.CurrentRevision.DataHash, renamedTypeA.CurrentRevision.DataHash)
	require.NotNil(t, renamedTypeA.CurrentRevision.Name)
	assert.Equal(t, "Type Alpha Renamed", *renamedTypeA.CurrentRevision.Name)
	require.Len(t, renamedTypeA.DiffFromLastConfirmed, 1)
	assert.Equal(t, "name", renamedTypeA.DiffFromLastConfirmed[0].Path)
	assert.Equal(t, "Type Alpha", renamedTypeA.DiffFromLastConfirmed[0].OldValue)
	assert.Equal(t, "Type Alpha Renamed", renamedTypeA.DiffFromLastConfirmed[0].NewValue)

	typeBResp, err := h.CreateAircraftType(sessCtx, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{
			Code: "TYPE-B",
			Name: "Type Bravo",
			Data: sampleAircraftTypeData(17),
		},
	})
	require.NoError(t, err)
	typeB, ok := typeBResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)

	// create registration on TYPE-A and confirm rev 1
	createRegResp, err := h.CreateRegistration(sessCtx, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: "OE-MOV",
			TypeId:       typeA.Id,
			Active:       true,
			Data:         sampleRegistrationData(720),
		},
	})
	require.NoError(t, err)
	reg1, ok := createRegResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok)
	require.NotNil(t, reg1.CurrentRevision.TypeCode)
	assert.Equal(t, "TYPE-A", *reg1.CurrentRevision.TypeCode)

	confirmRegResp, err := h.ConfirmRegistrationRevision(sessCtx, api.ConfirmRegistrationRevisionRequestObject{
		Id:  reg1.Id,
		Rev: 1,
	})
	require.NoError(t, err)
	_, ok = confirmRegResp.(api.ConfirmRegistrationRevision200JSONResponse)
	require.True(t, ok)

	// move registration from TYPE-A to TYPE-B without changing data -> must show type_code in diff_from_last_confirmed
	movedRegResp, err := h.UpdateRegistration(sessCtx, api.UpdateRegistrationRequestObject{
		Id: reg1.Id,
		Body: &api.RegistrationUpdate{
			BaseRevNo:    1,
			Registration: "OE-MOV",
			TypeId:       typeB.Id,
			Active:       true,
			Data:         sampleRegistrationData(720),
		},
	})
	require.NoError(t, err)
	movedReg, ok := movedRegResp.(api.UpdateRegistration200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.Unverified, movedReg.CurrentRevision.Status)
	assert.NotEqual(t, reg1.CurrentRevision.DataHash, movedReg.CurrentRevision.DataHash)
	require.NotNil(t, movedReg.CurrentRevision.TypeCode)
	assert.Equal(t, "TYPE-B", *movedReg.CurrentRevision.TypeCode)
	require.NotNil(t, movedReg.LastConfirmedRevision)
	require.NotNil(t, movedReg.LastConfirmedRevision.TypeCode)
	assert.Equal(t, "TYPE-A", *movedReg.LastConfirmedRevision.TypeCode)
	require.Len(t, movedReg.DiffFromLastConfirmed, 1)
	assert.Equal(t, "type_code", movedReg.DiffFromLastConfirmed[0].Path)
	assert.Equal(t, "TYPE-A", movedReg.DiffFromLastConfirmed[0].OldValue)
	assert.Equal(t, "TYPE-B", movedReg.DiffFromLastConfirmed[0].NewValue)
	require.Len(t, movedReg.DiffFromPrevious, 1)
	assert.Equal(t, "type_code", movedReg.DiffFromPrevious[0].Path)

	// toggling active must also show up in diff_from_last_confirmed
	inactiveRegResp, err := h.UpdateRegistration(sessCtx, api.UpdateRegistrationRequestObject{
		Id: reg1.Id,
		Body: &api.RegistrationUpdate{
			BaseRevNo:    2,
			Registration: "OE-MOV",
			TypeId:       typeB.Id,
			Active:       false,
			Data:         sampleRegistrationData(720),
		},
	})
	require.NoError(t, err)
	inactiveReg, ok := inactiveRegResp.(api.UpdateRegistration200JSONResponse)
	require.True(t, ok)
	require.NotNil(t, inactiveReg.CurrentRevision.Active)
	assert.False(t, *inactiveReg.CurrentRevision.Active)
	require.Len(t, inactiveReg.DiffFromLastConfirmed, 2)
	assert.Equal(t, "active", inactiveReg.DiffFromLastConfirmed[0].Path)
	assert.Equal(t, "type_code", inactiveReg.DiffFromLastConfirmed[1].Path)

	// old unused TYPE-A can still be hard-deleted even though rev 1 of OE-MOV recorded its type_id
	delTypeAResp, err := h.DeleteAircraftType(sessCtx, api.DeleteAircraftTypeRequestObject{Id: typeA.Id})
	require.NoError(t, err)
	_, ok = delTypeAResp.(api.DeleteAircraftType204Response)
	assert.True(t, ok)
}

func TestParallelMinimaImports_NoDeadlockOr500(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	store := auth.NewPGStore(appPool)
	user, err := store.UpsertUserAndBootstrap(ctx, "sub-parallel-minima", "parallel@example.test")
	require.NoError(t, err)
	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    user.ID,
		OIDCSub:   user.OIDCSub,
		Email:     user.Email,
		CSRFToken: "csrf-parallel",
	})
	h := api.NewHandler(appPool, logging.New(io.Discard))

	const workers = 8
	const perWorker = 5

	var wg sync.WaitGroup
	errCh := make(chan error, workers*perWorker)
	for g := range workers {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range perWorker {
				ceiling := 2500 + worker*100 + i*10
				doc := fmt.Sprintf(`format_version: 1
kind: minima
personal_minima:
  ceiling_aal_green_min_ft: %d
  visibility_green_min_km: 8
  crosswind_green_max_kt: 10
  tailwind_green_max_kt: 5
  surface_wind_green_max_kt: 15
  gust_spread_green_max_kt: 10
  temp_dewpoint_spread_green_min_c: 3
fuel_margins:
  contingency_pct: 5
  extra_margin_min: 0
  final_reserve_min: 30
`, ceiling)
				resp, callErr := h.CreateImport(sessCtx, api.CreateImportRequestObject{
					Body: &api.ImportRequest{Kind: api.Minima, Document: doc},
				})
				if callErr != nil {
					errCh <- callErr
					return
				}
				switch resp.(type) {
				case api.CreateImport200JSONResponse, api.CreateImport409JSONResponse:
				default:
					errCh <- fmt.Errorf("unexpected response type %T", resp)
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)

	for e := range errCh {
		require.NoError(t, e)
	}

	var count int
	var maxRev int
	err = appPool.QueryRow(
		ctx,
		`SELECT count(*), max(rev_no) FROM app.personal_minima_revision WHERE user_id = $1`,
		user.ID,
	).Scan(&count, &maxRev)
	require.NoError(t, err)
	assert.Equal(t, 1+workers*perWorker, count)
	assert.Equal(t, count, maxRev, "rev_no sequence must be contiguous with no gaps")
}

func TestAPI_FuelAllowanceRaiseOnlyBaselines(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	store := auth.NewPGStore(appPool)
	user, err := store.UpsertUserAndBootstrap(ctx, "sub-fuel-floor", "fuel@example.test")
	require.NoError(t, err)
	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    user.ID,
		OIDCSub:   user.OIDCSub,
		Email:     user.Email,
		CSRFToken: "csrf-fuel",
	})
	h := api.NewHandler(appPool, logging.New(io.Discard))

	// 1. Operational taxi_fuel_l and landing_allowance_l without explicit POH values never lock edits, even after confirm.
	initial := sampleAircraftTypeData(17)
	initial.Fuel.TaxiFuelL = floatPtr(5.05)
	initial.Fuel.LandingAllowanceL = floatPtr(5.0)

	createResp, err := h.CreateAircraftType(sessCtx, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{Code: "TST-FUEL", Name: "Fuel Floor Test", Data: initial},
	})
	require.NoError(t, err)
	created, ok := createResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)

	confirmResp, err := h.ConfirmAircraftTypeRevision(sessCtx, api.ConfirmAircraftTypeRevisionRequestObject{
		Id:  created.Id,
		Rev: 1,
	})
	require.NoError(t, err)
	_, ok = confirmResp.(api.ConfirmAircraftTypeRevision200JSONResponse)
	require.True(t, ok)

	// lowering landing_allowance_l to 3.0 succeeds (rev 2)
	loweredLand := sampleAircraftTypeData(17)
	loweredLand.Fuel.TaxiFuelL = floatPtr(5.05)
	loweredLand.Fuel.LandingAllowanceL = floatPtr(3.0)
	loweredResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id:   created.Id,
		Body: &api.AircraftTypeUpdate{BaseRevNo: 1, Code: "TST-FUEL", Name: "Fuel Floor Test", Data: loweredLand},
	})
	require.NoError(t, err)
	loweredOK, ok := loweredResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 2, loweredOK.CurrentRevision.RevNo)

	// clearing landing_allowance_l to nil succeeds (rev 3)
	clearedLand := sampleAircraftTypeData(17)
	clearedLand.Identity = &api.AircraftTypeIdentity{Code: strPtr("TST-FUEL"), Name: strPtr("Fuel Floor Test")}
	clearedLand.Fuel.TaxiFuelL = floatPtr(5.05)
	clearedLand.Fuel.LandingAllowanceL = nil
	clearedResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id:   created.Id,
		Body: &api.AircraftTypeUpdate{BaseRevNo: 2, Code: "TST-FUEL", Name: "Fuel Floor Test", Data: clearedLand},
	})
	require.NoError(t, err)
	clearedOK, ok := clearedResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 3, clearedOK.CurrentRevision.RevNo)

	// re-importing YAML with landing_allowance_l: null succeeds
	reimpNullResp, err := h.CreateImport(sessCtx, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.AircraftType,
			Document: `format_version: 1
kind: aircraft_type
identity:
  code: TST-FUEL
  name: Fuel Floor Test
limitations:
  max_demonstrated_crosswind_kt: 17
  mtow_kg: 1150
fuel:
  total_l: 180
  unusable_l: 8
  usable_l: 172
  taxi_fuel_l: 5.05
  landing_allowance_l: null
cruise_default:
  tas_kt: 114
  fuel_flow_l_h: 34
`,
		},
	})
	require.NoError(t, err)
	_, ok = reimpNullResp.(api.CreateImport200JSONResponse)
	require.True(t, ok)

	// 2. Unconfirmed revision declaring explicit poh_taxi_fuel_l does NOT lock subsequent revisions.
	unconfirmedPOH := sampleAircraftTypeData(17)
	unconfirmedPOH.Fuel.PohTaxiFuelL = floatPtr(6.0)
	unconfirmedPOH.Fuel.TaxiFuelL = floatPtr(6.0)
	unconfResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id:   created.Id,
		Body: &api.AircraftTypeUpdate{BaseRevNo: 3, Code: "TST-FUEL", Name: "Fuel Floor Test", Data: unconfirmedPOH},
	})
	require.NoError(t, err)
	unconfOK, ok := unconfResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 4, unconfOK.CurrentRevision.RevNo)

	// saving below 6.0 succeeds because rev 4 was not confirmed (rev 5)
	belowUnconf := sampleAircraftTypeData(17)
	belowUnconf.Fuel.TaxiFuelL = floatPtr(4.5)
	belowUnconfResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id:   created.Id,
		Body: &api.AircraftTypeUpdate{BaseRevNo: 4, Code: "TST-FUEL", Name: "Fuel Floor Test", Data: belowUnconf},
	})
	require.NoError(t, err)
	belowUnconfOK, ok := belowUnconfResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 5, belowUnconfOK.CurrentRevision.RevNo)

	// 3. Confirmed explicit POH baselines enforce raise-only floor on PUT and POST /api/imports.
	withPOH := sampleAircraftTypeData(17)
	withPOH.Fuel.PohTaxiFuelL = floatPtr(5.05)
	withPOH.Fuel.TaxiFuelL = floatPtr(5.05)
	withPOH.Fuel.PohLandingAllowanceL = floatPtr(3.0)
	withPOH.Fuel.LandingAllowanceL = floatPtr(3.0)
	pohResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id:   created.Id,
		Body: &api.AircraftTypeUpdate{BaseRevNo: 5, Code: "TST-FUEL", Name: "Fuel Floor Test", Data: withPOH},
	})
	require.NoError(t, err)
	pohOK, ok := pohResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 6, pohOK.CurrentRevision.RevNo)

	confirmPOHResp, err := h.ConfirmAircraftTypeRevision(sessCtx, api.ConfirmAircraftTypeRevisionRequestObject{
		Id:  created.Id,
		Rev: 6,
	})
	require.NoError(t, err)
	_, ok = confirmPOHResp.(api.ConfirmAircraftTypeRevision200JSONResponse)
	require.True(t, ok)

	// lowering taxi below 5.05 or landing below 3.0 or clearing either fails with 422 below_raise_only_floor
	for _, tc := range []struct {
		taxi    *float64
		landing *float64
	}{
		{taxi: floatPtr(4.0), landing: floatPtr(3.0)},
		{taxi: nil, landing: floatPtr(3.0)},
		{taxi: floatPtr(5.05), landing: floatPtr(2.0)},
		{taxi: floatPtr(5.05), landing: nil},
	} {
		bad := sampleAircraftTypeData(17)
		bad.Fuel.TaxiFuelL = tc.taxi
		bad.Fuel.LandingAllowanceL = tc.landing
		resp, updErr := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
			Id:   created.Id,
			Body: &api.AircraftTypeUpdate{BaseRevNo: 6, Code: "TST-FUEL", Name: "Fuel Floor Test", Data: bad},
		})
		require.NoError(t, updErr)
		rej, is422 := resp.(api.UpdateAircraftType422JSONResponse)
		require.True(t, is422)
		require.NotEmpty(t, rej.Messages)
		assert.Equal(t, "below_raise_only_floor", rej.Messages[0].Code)
	}

	// raising above and returning to confirmed POH floor succeeds (rev 7 -> rev 8)
	raised := sampleAircraftTypeData(17)
	raised.Fuel.TaxiFuelL = floatPtr(8.0)
	raised.Fuel.LandingAllowanceL = floatPtr(5.0)
	raisedResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id:   created.Id,
		Body: &api.AircraftTypeUpdate{BaseRevNo: 6, Code: "TST-FUEL", Name: "Fuel Floor Test", Data: raised},
	})
	require.NoError(t, err)
	_, ok = raisedResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)

	// re-importing via POST /api/imports below confirmed POH floor must also be rejected with 422
	impResp, err := h.CreateImport(sessCtx, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.AircraftType,
			Document: `format_version: 1
kind: aircraft_type
identity:
  code: TST-FUEL
  name: Fuel Floor Test
limitations:
  max_demonstrated_crosswind_kt: 17
  mtow_kg: 1150
fuel:
  total_l: 180
  unusable_l: 8
  usable_l: 172
  taxi_fuel_l: 4.0
  landing_allowance_l: 3.0
cruise_default:
  tas_kt: 114
  fuel_flow_l_h: 34
`,
		},
	})
	require.NoError(t, err)
	imp422, ok := impResp.(api.CreateImport422JSONResponse)
	require.True(t, ok)
	require.NotEmpty(t, imp422.Messages)
	assert.Equal(t, "below_raise_only_floor", imp422.Messages[0].Code)

	// 4. Confirming a newer revision that updates poh_taxi_fuel_l to 4.0 replaces the historical floor.
	updatedPOH := sampleAircraftTypeData(17)
	updatedPOH.Fuel.PohTaxiFuelL = floatPtr(4.0)
	updatedPOH.Fuel.TaxiFuelL = floatPtr(5.05)
	updatedPOH.Fuel.LandingAllowanceL = floatPtr(3.0)
	updPOHResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id:   created.Id,
		Body: &api.AircraftTypeUpdate{BaseRevNo: 7, Code: "TST-FUEL", Name: "Fuel Floor Test", Data: updatedPOH},
	})
	require.NoError(t, err)
	_, ok = updPOHResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)

	confirmNewPOH, err := h.ConfirmAircraftTypeRevision(sessCtx, api.ConfirmAircraftTypeRevisionRequestObject{
		Id:  created.Id,
		Rev: 8,
	})
	require.NoError(t, err)
	_, ok = confirmNewPOH.(api.ConfirmAircraftTypeRevision200JSONResponse)
	require.True(t, ok)

	atNewFloor := sampleAircraftTypeData(17)
	atNewFloor.Fuel.TaxiFuelL = floatPtr(4.0)
	atNewFloor.Fuel.LandingAllowanceL = floatPtr(3.0)
	atNewResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id:   created.Id,
		Body: &api.AircraftTypeUpdate{BaseRevNo: 8, Code: "TST-FUEL", Name: "Fuel Floor Test", Data: atNewFloor},
	})
	require.NoError(t, err)
	_, ok = atNewResp.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)

	belowNewFloor := sampleAircraftTypeData(17)
	belowNewFloor.Fuel.TaxiFuelL = floatPtr(3.5)
	belowNewFloor.Fuel.LandingAllowanceL = floatPtr(3.0)
	belowNewResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id:   created.Id,
		Body: &api.AircraftTypeUpdate{BaseRevNo: 9, Code: "TST-FUEL", Name: "Fuel Floor Test", Data: belowNewFloor},
	})
	require.NoError(t, err)
	belowNew422, ok := belowNewResp.(api.UpdateAircraftType422JSONResponse)
	require.True(t, ok)
	require.NotEmpty(t, belowNew422.Messages)
	assert.Equal(t, "below_raise_only_floor", belowNew422.Messages[0].Code)
}

func TestAPI_NoOpIdenticalSaveAndReimport(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	store := auth.NewPGStore(appPool)
	user, err := store.UpsertUserAndBootstrap(ctx, "sub-noop-user", "noop@example.test")
	require.NoError(t, err)
	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    user.ID,
		OIDCSub:   user.OIDCSub,
		Email:     user.Email,
		CSRFToken: "csrf-noop",
	})
	h := api.NewHandler(appPool, logging.New(io.Discard))

	// 1. Aircraft type: confirmed rev 1 stays rev 1 + confirmed on identical PUT and identical POST /api/imports.
	typeData := sampleAircraftTypeData(17)
	typeData.Identity = &api.AircraftTypeIdentity{Code: strPtr("TST-NOOP"), Name: strPtr("Noop Type")}
	createTypeResp, err := h.CreateAircraftType(sessCtx, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{Code: "TST-NOOP", Name: "Noop Type", Data: typeData},
	})
	require.NoError(t, err)
	createdType, ok := createTypeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)

	confirmTypeResp, err := h.ConfirmAircraftTypeRevision(sessCtx, api.ConfirmAircraftTypeRevisionRequestObject{
		Id:  createdType.Id,
		Rev: 1,
	})
	require.NoError(t, err)
	confirmedType, ok := confirmTypeResp.(api.ConfirmAircraftTypeRevision200JSONResponse)
	require.True(t, ok)
	require.NotNil(t, confirmedType.CurrentRevision.ConfirmedAt)

	// stale base_rev_no with identical data still returns 409
	staleTypeResp, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id: createdType.Id,
		Body: &api.AircraftTypeUpdate{
			BaseRevNo: 0,
			Code:      "TST-NOOP",
			Name:      "Noop Type",
			Data:      typeData,
		},
	})
	require.NoError(t, err)
	_, ok = staleTypeResp.(api.UpdateAircraftType409JSONResponse)
	assert.True(t, ok, "identical aircraft type PUT with stale base_rev_no must return 409")

	// identical PUT is a no-op keeping rev_no 1 and confirmed status
	sameTypePut, err := h.UpdateAircraftType(sessCtx, api.UpdateAircraftTypeRequestObject{
		Id: createdType.Id,
		Body: &api.AircraftTypeUpdate{
			BaseRevNo: 1,
			Code:      "TST-NOOP",
			Name:      "Noop Type",
			Data:      typeData,
		},
	})
	require.NoError(t, err)
	sameTypePutOK, ok := sameTypePut.(api.UpdateAircraftType200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 1, sameTypePutOK.CurrentRevision.RevNo)
	assert.Equal(t, api.Confirmed, sameTypePutOK.CurrentRevision.Status)
	assert.NotNil(t, sameTypePutOK.CurrentRevision.ConfirmedAt)

	// identical POST /api/imports records app.import and keeps rev_no 1 + confirmed status + empty diff
	sameTypeImport, err := h.CreateImport(sessCtx, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.AircraftType,
			Document: `format_version: 1
kind: aircraft_type
identity:
  code: TST-NOOP
  name: Noop Type
limitations:
  max_demonstrated_crosswind_kt: 17
  mtow_kg: 1150
fuel:
  total_l: 180
  unusable_l: 8
  usable_l: 172
cruise_default:
  tas_kt: 114
  fuel_flow_l_h: 34
`,
		},
	})
	require.NoError(t, err)
	sameTypeImportOK, ok := sameTypeImport.(api.CreateImport200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.ImportResultOk, sameTypeImportOK.Result)
	assert.Empty(t, sameTypeImportOK.DiffFromPrevious)
	require.NotNil(t, sameTypeImportOK.Revision)
	assert.Equal(t, 1, sameTypeImportOK.Revision.RevNo)
	require.NotNil(t, sameTypeImportOK.Revision.Status)
	assert.Equal(t, api.Confirmed, *sameTypeImportOK.Revision.Status)
	assert.NotNil(t, sameTypeImportOK.Revision.ConfirmedAt)

	require.NotNil(t, sameTypeImportOK.ImportId)
	var importResult string
	err = appPool.QueryRow(ctx, `SELECT result FROM app.import WHERE id = $1`, *sameTypeImportOK.ImportId).
		Scan(&importResult)
	require.NoError(t, err)
	assert.Equal(t, "ok", importResult)

	// 2. Registration: confirmed rev 1 stays rev 1 + confirmed on identical PUT and identical POST /api/imports.
	regData := sampleRegistrationData(725)
	createRegResp, err := h.CreateRegistration(sessCtx, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: "OE-NOP",
			TypeId:       createdType.Id,
			Active:       true,
			Data:         regData,
		},
	})
	require.NoError(t, err)
	createdReg, ok := createRegResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok)

	confirmRegResp, err := h.ConfirmRegistrationRevision(sessCtx, api.ConfirmRegistrationRevisionRequestObject{
		Id:  createdReg.Id,
		Rev: 1,
	})
	require.NoError(t, err)
	_, ok = confirmRegResp.(api.ConfirmRegistrationRevision200JSONResponse)
	require.True(t, ok)

	// stale base_rev_no with identical data still returns 409
	staleRegResp, err := h.UpdateRegistration(sessCtx, api.UpdateRegistrationRequestObject{
		Id: createdReg.Id,
		Body: &api.RegistrationUpdate{
			BaseRevNo:    0,
			Registration: "OE-NOP",
			TypeId:       createdType.Id,
			Active:       true,
			Data:         regData,
		},
	})
	require.NoError(t, err)
	_, ok = staleRegResp.(api.UpdateRegistration409JSONResponse)
	assert.True(t, ok, "identical registration PUT with stale base_rev_no must return 409")

	sameRegPut, err := h.UpdateRegistration(sessCtx, api.UpdateRegistrationRequestObject{
		Id: createdReg.Id,
		Body: &api.RegistrationUpdate{
			BaseRevNo:    1,
			Registration: "OE-NOP",
			TypeId:       createdType.Id,
			Active:       true,
			Data:         regData,
		},
	})
	require.NoError(t, err)
	sameRegPutOK, ok := sameRegPut.(api.UpdateRegistration200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 1, sameRegPutOK.CurrentRevision.RevNo)
	assert.Equal(t, api.Confirmed, sameRegPutOK.CurrentRevision.Status)
	assert.NotNil(t, sameRegPutOK.CurrentRevision.ConfirmedAt)

	sameRegImport, err := h.CreateImport(sessCtx, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.Registration,
			Document: `format_version: 1
kind: registration
registration: OE-NOP
type_code: TST-NOOP
active: true
fuel_flow_factor_pct: 5
weight_and_balance:
  empty_mass_kg: 725
  empty_arm_m: 2.21
`,
		},
	})
	require.NoError(t, err)
	sameRegImportOK, ok := sameRegImport.(api.CreateImport200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, api.ImportResultOk, sameRegImportOK.Result)
	assert.Empty(t, sameRegImportOK.DiffFromPrevious)
	require.NotNil(t, sameRegImportOK.Revision)
	assert.Equal(t, 1, sameRegImportOK.Revision.RevNo)
	require.NotNil(t, sameRegImportOK.Revision.Status)
	assert.Equal(t, api.Confirmed, *sameRegImportOK.Revision.Status)
	assert.NotNil(t, sameRegImportOK.Revision.ConfirmedAt)

	// 3. Pilot profile: identical PUT and POST /api/imports stay at same rev_no; stale base_rev_no returns 409.
	pilotPut, err := h.PutPilotProfile(sessCtx, api.PutPilotProfileRequestObject{
		Body: &api.PilotProfileUpdate{BaseRevNo: 1, HomeBase: strPtr("EDDM"), NightVfrPrivilege: true},
	})
	require.NoError(t, err)
	pilotPutOK, ok := pilotPut.(api.PutPilotProfile200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 2, pilotPutOK.RevNo)

	stalePilotPut, err := h.PutPilotProfile(sessCtx, api.PutPilotProfileRequestObject{
		Body: &api.PilotProfileUpdate{BaseRevNo: 1, HomeBase: strPtr("EDDM"), NightVfrPrivilege: true},
	})
	require.NoError(t, err)
	_, ok = stalePilotPut.(api.PutPilotProfile409JSONResponse)
	assert.True(t, ok, "identical pilot PUT with stale base_rev_no must return 409")

	samePilotPut, err := h.PutPilotProfile(sessCtx, api.PutPilotProfileRequestObject{
		Body: &api.PilotProfileUpdate{BaseRevNo: 2, HomeBase: strPtr("EDDM"), NightVfrPrivilege: true},
	})
	require.NoError(t, err)
	samePilotPutOK, ok := samePilotPut.(api.PutPilotProfile200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 2, samePilotPutOK.RevNo)
	require.Len(t, samePilotPutOK.Messages, 1)
	assert.Equal(t, "unknown_home_base", samePilotPutOK.Messages[0].Code)

	samePilotImport, err := h.CreateImport(sessCtx, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.Pilot,
			Document: `format_version: 1
kind: pilot
home_base: EDDM
night_vfr_privilege: true
`,
		},
	})
	require.NoError(t, err)
	samePilotImportOK, ok := samePilotImport.(api.CreateImport200JSONResponse)
	require.True(t, ok)
	assert.Empty(t, samePilotImportOK.DiffFromPrevious)
	require.NotNil(t, samePilotImportOK.Revision)
	assert.Equal(t, 2, samePilotImportOK.Revision.RevNo)

	// 4. Personal minima: identical PUT and POST /api/imports stay at same rev_no; stale base_rev_no returns 409.
	minimaGet, err := h.GetPersonalMinima(sessCtx, api.GetPersonalMinimaRequestObject{})
	require.NoError(t, err)
	minimaGetOK, ok := minimaGet.(api.GetPersonalMinima200JSONResponse)
	require.True(t, ok)

	pm := minimaGetOK.Current.Data.PersonalMinima
	pm.CeilingAalGreenMinFt = 2800
	minimaPut, err := h.PutPersonalMinima(sessCtx, api.PutPersonalMinimaRequestObject{
		Body: &api.PersonalMinimaUpdate{
			BaseRevNo:      1,
			PersonalMinima: pm,
			FuelMargins:    minimaGetOK.Current.Data.FuelMargins,
		},
	})
	require.NoError(t, err)
	minimaPutOK, ok := minimaPut.(api.PutPersonalMinima200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 2, minimaPutOK.Current.RevNo)

	staleMinimaPut, err := h.PutPersonalMinima(sessCtx, api.PutPersonalMinimaRequestObject{
		Body: &api.PersonalMinimaUpdate{
			BaseRevNo:      1,
			PersonalMinima: pm,
			FuelMargins:    minimaGetOK.Current.Data.FuelMargins,
		},
	})
	require.NoError(t, err)
	_, ok = staleMinimaPut.(api.PutPersonalMinima409JSONResponse)
	assert.True(t, ok, "identical minima PUT with stale base_rev_no must return 409")

	sameMinimaPut, err := h.PutPersonalMinima(sessCtx, api.PutPersonalMinimaRequestObject{
		Body: &api.PersonalMinimaUpdate{
			BaseRevNo:      2,
			PersonalMinima: pm,
			FuelMargins:    minimaGetOK.Current.Data.FuelMargins,
		},
	})
	require.NoError(t, err)
	sameMinimaPutOK, ok := sameMinimaPut.(api.PutPersonalMinima200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, 2, sameMinimaPutOK.Current.RevNo)

	sameMinimaImport, err := h.CreateImport(sessCtx, api.CreateImportRequestObject{
		Body: &api.ImportRequest{
			Kind: api.Minima,
			Document: `format_version: 1
kind: minima
personal_minima:
  ceiling_aal_green_min_ft: 2800
  visibility_green_min_km: 8
  crosswind_green_max_kt: 10
  tailwind_green_max_kt: 5
  surface_wind_green_max_kt: 15
  gust_spread_green_max_kt: 10
  temp_dewpoint_spread_green_min_c: 3
  headwind_enroute_green_max_kt: 15
  cloud_clearance_margin_ft: 500
fuel_margins:
  contingency_pct: 5
  extra_margin_min: 0
  final_reserve_min: 30
`,
		},
	})
	require.NoError(t, err)
	sameMinimaImportOK, ok := sameMinimaImport.(api.CreateImport200JSONResponse)
	require.True(t, ok)
	assert.Empty(t, sameMinimaImportOK.DiffFromPrevious)
	require.NotNil(t, sameMinimaImportOK.Revision)
	assert.Equal(t, 2, sameMinimaImportOK.Revision.RevNo)
}

func TestAPI_RegistrationSaveLocksParentTypeForShare(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	store := auth.NewPGStore(appPool)
	user, err := store.UpsertUserAndBootstrap(ctx, "sub-type-share", "share@example.test")
	require.NoError(t, err)
	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    user.ID,
		OIDCSub:   user.OIDCSub,
		Email:     user.Email,
		CSRFToken: "csrf-share",
	})
	h := api.NewHandler(appPool, logging.New(io.Discard))

	// create aircraft type with mtow_kg = 1150
	typeResp, err := h.CreateAircraftType(sessCtx, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{
			Code: "TST-LCK",
			Name: "Lock Test Type",
			Data: sampleAircraftTypeData(17),
		},
	})
	require.NoError(t, err)
	createdType, ok := typeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)

	// simulate an uncommitted UpdateAircraftType that lowers mtow_kg to 700 while holding FOR NO KEY UPDATE
	tx, err := appPool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	tq := sqlc.New(tx)
	_, err = tq.GetAircraftTypeByIDForNoKeyUpdate(ctx, sqlc.GetAircraftTypeByIDForNoKeyUpdateParams{
		ID:     createdType.Id,
		UserID: user.ID,
	})
	require.NoError(t, err)

	_, err = tq.CreateAircraftTypeRevision(ctx, sqlc.CreateAircraftTypeRevisionParams{
		ID:     uuid.Must(uuid.NewV7()),
		TypeID: createdType.Id,
		Code:   "TST-LCK",
		Name:   "Lock Test Type",
		Data: []byte(`{"cruise_default":{"fuel_flow_l_h":34,"tas_kt":114},` +
			`"fuel":{"total_l":180,"unusable_l":8,"usable_l":172},` +
			`"limitations":{"max_demonstrated_crosswind_kt":17,"mtow_kg":700}}`),
		DataHash: "lowered-mtow-rev2",
	})
	require.NoError(t, err)

	type regCallResult struct {
		resp api.CreateRegistrationResponseObject
		err  error
	}
	done := make(chan regCallResult, 1)
	go func() {
		resp, callErr := h.CreateRegistration(sessCtx, api.CreateRegistrationRequestObject{
			Body: &api.RegistrationUpsert{
				Registration: "OE-LCK",
				TypeId:       createdType.Id,
				Active:       true,
				Data:         sampleRegistrationData(720),
			},
		})
		done <- regCallResult{resp: resp, err: callErr}
	}()

	// registration save must block on FOR SHARE while the type update holds FOR NO KEY UPDATE
	select {
	case res := <-done:
		require.FailNowf(
			t,
			"CreateRegistration must wait for uncommitted type update",
			"got early response %T (err=%v)",
			res.resp,
			res.err,
		)
	case <-time.After(150 * time.Millisecond):
	}

	require.NoError(t, tx.Commit(ctx))

	res := <-done
	require.NoError(t, res.err)
	rej, is422 := res.resp.(api.CreateRegistration422JSONResponse)
	require.True(t, is422, "registration save must see committed MTOW 700 and reject empty_mass_kg 720 with 422")
	require.NotEmpty(t, rej.Messages)
	assert.Equal(t, "implausible_empty_wb", rej.Messages[0].Code)

	// also verify POST /api/imports (registration) serializes with FOR SHARE by type_code
	tx2, err := appPool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx2.Rollback(ctx) }()

	tq2 := sqlc.New(tx2)
	_, err = tq2.GetAircraftTypeByIDForNoKeyUpdate(ctx, sqlc.GetAircraftTypeByIDForNoKeyUpdateParams{
		ID:     createdType.Id,
		UserID: user.ID,
	})
	require.NoError(t, err)

	_, err = tq2.CreateAircraftTypeRevision(ctx, sqlc.CreateAircraftTypeRevisionParams{
		ID:     uuid.Must(uuid.NewV7()),
		TypeID: createdType.Id,
		Code:   "TST-LCK",
		Name:   "Lock Test Type",
		Data: []byte(`{"cruise_default":{"fuel_flow_l_h":34,"tas_kt":114},` +
			`"fuel":{"total_l":180,"unusable_l":8,"usable_l":172},` +
			`"limitations":{"max_demonstrated_crosswind_kt":17,"mtow_kg":650}}`),
		DataHash: "lowered-mtow-rev3",
	})
	require.NoError(t, err)

	type impCallResult struct {
		resp api.CreateImportResponseObject
		err  error
	}
	impDone := make(chan impCallResult, 1)
	go func() {
		resp, callErr := h.CreateImport(sessCtx, api.CreateImportRequestObject{
			Body: &api.ImportRequest{
				Kind: api.Registration,
				Document: `format_version: 1
kind: registration
registration: OE-LC2
type_code: TST-LCK
weight_and_balance:
  empty_mass_kg: 660
  empty_arm_m: 2.21
`,
			},
		})
		impDone <- impCallResult{resp: resp, err: callErr}
	}()

	select {
	case res := <-impDone:
		require.FailNowf(
			t,
			"registration import must wait for uncommitted type update",
			"got early response %T (err=%v)",
			res.resp,
			res.err,
		)
	case <-time.After(150 * time.Millisecond):
	}

	require.NoError(t, tx2.Commit(ctx))

	impRes := <-impDone
	require.NoError(t, impRes.err)
	impRej, isImp422 := impRes.resp.(api.CreateImport422JSONResponse)
	require.True(t, isImp422, "registration import must see committed MTOW 650 and reject empty_mass_kg 660 with 422")
	require.NotEmpty(t, impRej.Messages)
	assert.Equal(t, "implausible_empty_wb", impRej.Messages[0].Code)
}

func TestAPI_SettingsTransactionConcurrency(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	store := auth.NewPGStore(appPool)
	user, err := store.UpsertUserAndBootstrap(ctx, "sub-settings-conc", "settings-conc@example.test")
	require.NoError(t, err)
	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    user.ID,
		OIDCSub:   user.OIDCSub,
		Email:     user.Email,
		CSRFToken: "csrf-settings",
	})
	h := api.NewHandler(appPool, logging.New(io.Discard))

	t.Run("disjoint concurrent patches do not lose updates", func(t *testing.T) {
		assertDisjointConcurrentSettingsPatches(sessCtx, t, h)
	})

	t.Run("concurrent PatchSettings and DeleteRegistration never leave dangling preferred", func(t *testing.T) {
		assertSettingsDeleteRegistrationRace(sessCtx, t, h)
	})
}

func assertDisjointConcurrentSettingsPatches(sessCtx context.Context, t *testing.T, h api.Handler) {
	t.Helper()

	dark := api.Dark
	local := api.Local
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 3)

	runPatch := func(patch api.SettingsPatch) {
		defer wg.Done()
		<-start
		resp, callErr := h.PatchSettings(sessCtx, api.PatchSettingsRequestObject{Body: &patch})
		if callErr != nil {
			errCh <- callErr
			return
		}
		if _, ok := resp.(api.PatchSettings200JSONResponse); !ok {
			errCh <- fmt.Errorf("unexpected patch response %T", resp)
		}
	}

	wg.Add(3)
	go runPatch(api.SettingsPatch{DisplayName: textPatch("Concurrent Pilot")})
	go runPatch(api.SettingsPatch{Theme: &dark})
	go runPatch(api.SettingsPatch{TimeDisplay: &local})
	close(start)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		require.NoError(t, e)
	}

	gotResp, getErr := h.GetSettings(sessCtx, api.GetSettingsRequestObject{})
	require.NoError(t, getErr)
	got, ok := gotResp.(api.GetSettings200JSONResponse)
	require.True(t, ok)
	require.NotNil(t, got.DisplayName)
	assert.Equal(t, "Concurrent Pilot", *got.DisplayName)
	assert.Equal(t, api.Dark, got.Theme)
	assert.Equal(t, api.Local, got.TimeDisplay)
}

func assertSettingsDeleteRegistrationRace(sessCtx context.Context, t *testing.T, h api.Handler) {
	t.Helper()

	typeResp, createTypeErr := h.CreateAircraftType(sessCtx, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{
			Code: "TST-RACE",
			Name: "Race Test Type",
			Data: sampleAircraftTypeData(17),
		},
	})
	require.NoError(t, createTypeErr)
	typeOK, ok := typeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)

	for i := range 10 {
		runSingleSettingsDeleteRace(sessCtx, t, h, typeOK.Id, i)
	}
}

func runSingleSettingsDeleteRace(
	sessCtx context.Context,
	t *testing.T,
	h api.Handler,
	typeID uuid.UUID,
	iter int,
) {
	t.Helper()

	regResp, createRegErr := h.CreateRegistration(sessCtx, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: fmt.Sprintf("OE-RC%d", iter),
			TypeId:       typeID,
			Active:       true,
			Data:         sampleRegistrationData(720),
		},
	})
	require.NoError(t, createRegErr)
	regOK, isCreated := regResp.(api.CreateRegistration201JSONResponse)
	require.True(t, isCreated)
	regID := regOK.Id

	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		resp, patchErr := h.PatchSettings(sessCtx, api.PatchSettingsRequestObject{
			Body: &api.SettingsPatch{PreferredRegistrationId: api.Patch[openapi_types.UUID]{Set: true, Value: &regID}},
		})
		if patchErr != nil {
			errCh <- patchErr
			return
		}
		switch resp.(type) {
		case api.PatchSettings200JSONResponse, api.PatchSettings404JSONResponse:
		default:
			errCh <- fmt.Errorf("unexpected patch response %T", resp)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		resp, delErr := h.DeleteRegistration(sessCtx, api.DeleteRegistrationRequestObject{Id: regID})
		if delErr != nil {
			errCh <- delErr
			return
		}
		if _, is204 := resp.(api.DeleteRegistration204Response); !is204 {
			errCh <- fmt.Errorf("unexpected delete response %T", resp)
		}
	}()
	close(start)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		require.NoError(t, e)
	}

	gotResp, getErr := h.GetSettings(sessCtx, api.GetSettingsRequestObject{})
	require.NoError(t, getErr)
	got, is200 := gotResp.(api.GetSettings200JSONResponse)
	require.True(t, is200)
	assert.Nil(t, got.PreferredRegistrationId,
		"iteration %d: preferred_registration_id must never point at a deleted registration", iter)
}

func TestAPI_ConcurrentDefaultProfileSeeding(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()

	userRow, err := sqlc.New(appPool).UpsertUser(ctx, sqlc.UpsertUserParams{
		ID:      uuid.Must(uuid.NewV7()),
		OidcSub: "sub-concurrent-seed",
		Email:   "concurrent-seed@example.test",
	})
	require.NoError(t, err)
	sessCtx := auth.WithSession(ctx, auth.Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    userRow.ID,
		OIDCSub:   userRow.OidcSub,
		Email:     userRow.Email,
		CSRFToken: "csrf-seed",
	})
	h := api.NewHandler(appPool, logging.New(io.Discard))

	const workers = 8
	assertConcurrentDefaultPilotGet(sessCtx, t, h, workers)
	assertConcurrentDefaultMinimaGet(sessCtx, t, h, workers)
}

func assertConcurrentDefaultPilotGet(sessCtx context.Context, t *testing.T, h api.Handler, workers int) {
	t.Helper()

	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp, callErr := h.GetPilotProfile(sessCtx, api.GetPilotProfileRequestObject{})
			if callErr != nil {
				errCh <- callErr
				return
			}
			okResp, is200 := resp.(api.GetPilotProfile200JSONResponse)
			if !is200 || okResp.RevNo != 1 {
				errCh <- fmt.Errorf("unexpected pilot response %T", resp)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		require.NoError(t, e)
	}
}

func assertConcurrentDefaultMinimaGet(sessCtx context.Context, t *testing.T, h api.Handler, workers int) {
	t.Helper()

	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp, callErr := h.GetPersonalMinima(sessCtx, api.GetPersonalMinimaRequestObject{})
			if callErr != nil {
				errCh <- callErr
				return
			}
			okResp, is200 := resp.(api.GetPersonalMinima200JSONResponse)
			if !is200 || okResp.Current.RevNo != 1 {
				errCh <- fmt.Errorf("unexpected minima response %T", resp)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		require.NoError(t, e)
	}
}
