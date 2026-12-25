package api_test

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

func TestAPI_ConflictCodes(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()
	user, err := auth.NewPGStore(appPool).UpsertUserAndBootstrap(ctx, "sub-conflict-codes", "conflict@example.test")
	require.NoError(t, err)
	ctx = auth.WithSession(ctx, auth.Session{UserID: user.ID, OIDCSub: user.OIDCSub})
	h := api.NewHandler(appPool, logging.New(io.Discard))

	createType := func(code string) (api.CreateAircraftTypeResponseObject, error) {
		return h.CreateAircraftType(ctx, api.CreateAircraftTypeRequestObject{
			Body: &api.AircraftTypeUpsert{Code: code, Name: "Test", Data: sampleAircraftTypeData(20)},
		})
	}
	updateType := func(id uuid.UUID, code string, base int) (api.UpdateAircraftTypeResponseObject, error) {
		return h.UpdateAircraftType(ctx, api.UpdateAircraftTypeRequestObject{
			Id: id,
			Body: &api.AircraftTypeUpdate{
				BaseRevNo: base, Code: code, Name: "Test", Data: sampleAircraftTypeData(21),
			},
		})
	}
	resp, err := createType("TST-1")
	require.NoError(t, err)
	firstType, ok := resp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)
	resp, err = createType("TST-2")
	require.NoError(t, err)
	secondType, ok := resp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)

	createRegistration := func(name string) (api.CreateRegistrationResponseObject, error) {
		return h.CreateRegistration(ctx, api.CreateRegistrationRequestObject{Body: &api.RegistrationUpsert{
			Registration: name, TypeId: firstType.Id, Active: true, Data: sampleRegistrationData(725),
		}})
	}
	updateRegistration := func(id uuid.UUID, name string, base int) (api.UpdateRegistrationResponseObject, error) {
		return h.UpdateRegistration(ctx, api.UpdateRegistrationRequestObject{Id: id, Body: &api.RegistrationUpdate{
			BaseRevNo: base, Registration: name, TypeId: firstType.Id, Active: true, Data: sampleRegistrationData(726),
		}})
	}
	_, err = createRegistration("ZZ-TS1")
	require.NoError(t, err)
	regResp, err := createRegistration("ZZ-TS2")
	require.NoError(t, err)
	secondReg, ok := regResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok)

	for name, tc := range map[string]struct {
		send func() (any, error)
		want api.ErrorCode
	}{
		"create of a used type code": {
			func() (any, error) { return createType("TST-1") }, api.ErrorCodeDuplicateAircraftTypeCode,
		},
		"update to a used type code": {
			func() (any, error) { return updateType(secondType.Id, "TST-1", 1) }, api.ErrorCodeDuplicateAircraftTypeCode,
		},
		"update of an old type revision": {
			func() (any, error) { return updateType(secondType.Id, "TST-2", 0) }, api.ErrorCodeStaleRevision,
		},
		"create of a used registration": {
			func() (any, error) { return createRegistration("ZZ-TS1") }, api.ErrorCodeDuplicateRegistration,
		},
		"update to a used registration": {
			func() (any, error) { return updateRegistration(secondReg.Id, "ZZ-TS1", 1) }, api.ErrorCodeDuplicateRegistration,
		},
		"update of an old registration revision": {
			func() (any, error) { return updateRegistration(secondReg.Id, "ZZ-TS2", 0) }, api.ErrorCodeStaleRevision,
		},
		"pilot profile": {
			func() (any, error) {
				return h.PutPilotProfile(ctx, api.PutPilotProfileRequestObject{Body: &api.PilotProfileUpdate{BaseRevNo: 7}})
			}, api.ErrorCodeStaleRevision,
		},
		"personal minima": {
			func() (any, error) {
				return h.PutPersonalMinima(ctx,
					api.PutPersonalMinimaRequestObject{Body: &api.PersonalMinimaUpdate{
						BaseRevNo: 7,
						PersonalMinima: api.PersonalMinimaThresholds{
							CeilingAalGreenMinFt: 3000, VisibilityGreenMinKm: 8, CrosswindGreenMaxKt: 10,
							TailwindGreenMaxKt: 5, SurfaceWindGreenMaxKt: 15, GustSpreadGreenMaxKt: 10,
							TempDewpointSpreadGreenMinC: 3,
						},
						FuelMargins: api.FuelMargins{ContingencyPct: 5, FinalReserveMin: 30},
					}})
			}, api.ErrorCodeStaleRevision,
		},
		"confirmation of a type": {
			func() (any, error) {
				return h.ConfirmAircraftTypeRevision(ctx,
					api.ConfirmAircraftTypeRevisionRequestObject{Id: firstType.Id, Rev: 7})
			}, api.ErrorCodeRevisionNotConfirmable,
		},
		"confirmation of a registration": {
			func() (any, error) {
				return h.ConfirmRegistrationRevision(ctx,
					api.ConfirmRegistrationRevisionRequestObject{Id: secondReg.Id, Rev: 7})
			}, api.ErrorCodeRevisionNotConfirmable,
		},
		"delete of a used type": {
			func() (any, error) {
				return h.DeleteAircraftType(ctx, api.DeleteAircraftTypeRequestObject{Id: firstType.Id})
			}, api.ErrorCodeAircraftTypeInUse,
		},
	} {
		t.Run(name, func(t *testing.T) {
			answer, sendErr := tc.send()
			require.NoError(t, sendErr)
			encoded, encodeErr := json.Marshal(answer)
			require.NoError(t, encodeErr)
			var body api.Error
			require.NoError(t, json.Unmarshal(encoded, &body))
			assert.Equal(t, "Conflict", body.Message)
			require.NotNil(t, body.Code)
			assert.Equal(t, tc.want, *body.Code)
		})
	}
}

func TestConflictError(t *testing.T) {
	t.Parallel()

	taken, ok := api.ConflictError(&pgconn.PgError{Code: "23505", ConstraintName: "some_revision_key"})
	require.True(t, ok)
	assert.Equal(t, api.ErrorCodeStaleRevision, *taken.Code, "a concurrent save took the revision number")

	_, ok = api.ConflictError(&pgconn.PgError{Code: "23503"})
	assert.False(t, ok)
}
