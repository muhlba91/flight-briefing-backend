package api_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

const (
	firstXwind  = 17
	secondXwind = 18
	firstMass   = 710
	secondMass  = 720
)

type profilesEnv struct {
	appPool   *pgxpool.Pool
	ownerPool *pgxpool.Pool
	h         api.Handler
	svc       *briefing.Service
	etd       time.Time
}

type pilot struct {
	ctx    context.Context
	userID uuid.UUID
}

type aircraft struct {
	typeID uuid.UUID
	regID  uuid.UUID
	code   string
	reg    string
}

// newProfilesEnv builds a handler without a worker, so that queued jobs stay queued until withWorker.
func newProfilesEnv(t *testing.T) profilesEnv {
	t.Helper()

	appPool := openIntegrationPools(t)
	ownerPool, err := db.OpenPool(context.Background(), os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	t.Cleanup(ownerPool.Close)

	now := time.Date(2026, time.December, 26, 9, 15, 0, 0, time.UTC)
	loadedRules, err := rules.Load()
	require.NoError(t, err)
	svc := briefing.NewService(appPool, loadedRules, newSampleFlightFetcher(now), nil, "test-1.0", logging.New(io.Discard)).
		WithClock(func() time.Time { return now })
	return profilesEnv{
		appPool:   appPool,
		ownerPool: ownerPool,
		h:         api.NewHandler(appPool, logging.New(io.Discard)).WithClock(func() time.Time { return now }),
		svc:       svc,
		etd:       time.Date(2026, time.December, 26, 10, 0, 0, 0, time.UTC),
	}
}

func (e profilesEnv) pilot(t *testing.T, name string) pilot {
	t.Helper()

	user, err := auth.NewPGStore(e.appPool).
		UpsertUserAndBootstrap(context.Background(), "sub-changed-"+name, name+"@example.test")
	require.NoError(t, err)
	return pilot{
		ctx: auth.WithSession(context.Background(), auth.Session{
			ID:        uuid.Must(uuid.NewV7()),
			UserID:    user.ID,
			OIDCSub:   user.OIDCSub,
			Email:     user.Email,
			CSRFToken: "csrf-changed-" + name,
		}),
		userID: user.ID,
	}
}

// aircraft creates a type and a registration whose first revisions are unverified.
func (e profilesEnv) aircraft(t *testing.T, p pilot, code, reg string) aircraft {
	t.Helper()

	typeResp, err := e.h.CreateAircraftType(p.ctx, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{Code: code, Name: "Trainer", Data: sampleAircraftTypeData(firstXwind)},
	})
	require.NoError(t, err)
	created, ok := typeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok, "unexpected type response %T", typeResp)

	regResp, err := e.h.CreateRegistration(p.ctx, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: reg, TypeId: created.Id, Active: true, Data: sampleRegistrationData(firstMass),
		},
	})
	require.NoError(t, err)
	registered, ok := regResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok, "unexpected registration response %T", regResp)
	return aircraft{typeID: created.Id, regID: registered.Id, code: code, reg: reg}
}

func (e profilesEnv) saveType(t *testing.T, p pilot, a aircraft, xwind float64) {
	t.Helper()

	got, err := e.h.GetAircraftType(p.ctx, api.GetAircraftTypeRequestObject{Id: a.typeID})
	require.NoError(t, err)
	current, ok := got.(api.GetAircraftType200JSONResponse)
	require.True(t, ok, "unexpected type response %T", got)

	resp, err := e.h.UpdateAircraftType(p.ctx, api.UpdateAircraftTypeRequestObject{
		Id: a.typeID,
		Body: &api.AircraftTypeUpdate{
			BaseRevNo: current.CurrentRevision.RevNo,
			Code:      a.code,
			Name:      "Trainer",
			Data:      sampleAircraftTypeData(xwind),
		},
	})
	require.NoError(t, err)
	require.IsType(t, api.UpdateAircraftType200JSONResponse{}, resp)
}

func (e profilesEnv) saveRegistration(t *testing.T, p pilot, a aircraft, mass float64) {
	t.Helper()

	resp, err := e.h.UpdateRegistration(p.ctx, api.UpdateRegistrationRequestObject{
		Id: a.regID,
		Body: &api.RegistrationUpdate{
			BaseRevNo:    e.registration(t, p, a).CurrentRevision.RevNo,
			Registration: a.reg,
			TypeId:       a.typeID,
			Active:       true,
			Data:         sampleRegistrationData(mass),
		},
	})
	require.NoError(t, err)
	require.IsType(t, api.UpdateRegistration200JSONResponse{}, resp)
}

func (e profilesEnv) registration(t *testing.T, p pilot, a aircraft) api.RegistrationDetail {
	t.Helper()

	resp, err := e.h.GetRegistration(p.ctx, api.GetRegistrationRequestObject{Id: a.regID})
	require.NoError(t, err)
	got, ok := resp.(api.GetRegistration200JSONResponse)
	require.True(t, ok, "unexpected registration response %T", resp)
	return api.RegistrationDetail(got)
}

func (e profilesEnv) confirmType(t *testing.T, p pilot, a aircraft) {
	t.Helper()

	got, err := e.h.GetAircraftType(p.ctx, api.GetAircraftTypeRequestObject{Id: a.typeID})
	require.NoError(t, err)
	current, ok := got.(api.GetAircraftType200JSONResponse)
	require.True(t, ok, "unexpected type response %T", got)

	resp, err := e.h.ConfirmAircraftTypeRevision(p.ctx, api.ConfirmAircraftTypeRevisionRequestObject{
		Id: a.typeID, Rev: current.CurrentRevision.RevNo,
	})
	require.NoError(t, err)
	require.IsType(t, api.ConfirmAircraftTypeRevision200JSONResponse{}, resp)
}

func (e profilesEnv) confirmRegistration(t *testing.T, p pilot, a aircraft) {
	t.Helper()

	resp, err := e.h.ConfirmRegistrationRevision(p.ctx, api.ConfirmRegistrationRevisionRequestObject{
		Id: a.regID, Rev: e.registration(t, p, a).CurrentRevision.RevNo,
	})
	require.NoError(t, err)
	require.IsType(t, api.ConfirmRegistrationRevision200JSONResponse{}, resp)
}

func (e profilesEnv) deleteRegistration(t *testing.T, p pilot, a aircraft) {
	t.Helper()

	resp, err := e.h.DeleteRegistration(p.ctx, api.DeleteRegistrationRequestObject{Id: a.regID})
	require.NoError(t, err)
	require.IsType(t, api.DeleteRegistration204Response{}, resp)
}

func (e profilesEnv) deleteType(t *testing.T, p pilot, a aircraft) {
	t.Helper()

	resp, err := e.h.DeleteAircraftType(p.ctx, api.DeleteAircraftTypeRequestObject{Id: a.typeID})
	require.NoError(t, err)
	require.IsType(t, api.DeleteAircraftType204Response{}, resp)
}

func (e profilesEnv) minima(t *testing.T, p pilot) api.PersonalMinimaRevision {
	t.Helper()

	resp, err := e.h.GetPersonalMinima(p.ctx, api.GetPersonalMinimaRequestObject{})
	require.NoError(t, err)
	got, ok := resp.(api.GetPersonalMinima200JSONResponse)
	require.True(t, ok, "unexpected minima response %T", resp)
	return got.Current
}

func (e profilesEnv) saveMinima(t *testing.T, p pilot, baseRevNo int, data api.PersonalMinimaData) {
	t.Helper()

	resp, err := e.h.PutPersonalMinima(p.ctx, api.PutPersonalMinimaRequestObject{
		Body: &api.PersonalMinimaUpdate{
			BaseRevNo: baseRevNo, FuelMargins: data.FuelMargins, PersonalMinima: data.PersonalMinima,
		},
	})
	require.NoError(t, err)
	require.IsType(t, api.PutPersonalMinima200JSONResponse{}, resp)
}

func (e profilesEnv) flight(t *testing.T, p pilot, registrationID *uuid.UUID) uuid.UUID {
	t.Helper()

	return createFlight(p.ctx, t, e.h, api.CreateFlightRequest{
		TargetAerodrome: "LZZ1", EtdUtc: e.etd, RegistrationId: registrationID,
	}).Id
}

func (e profilesEnv) listed(t *testing.T, p pilot, flightID uuid.UUID) api.FlightSummary {
	t.Helper()

	resp, err := e.h.ListFlights(p.ctx, api.ListFlightsRequestObject{})
	require.NoError(t, err)
	list, ok := resp.(api.ListFlights200JSONResponse)
	require.True(t, ok, "unexpected list response %T", resp)
	for _, item := range list.Items {
		if item.Id == flightID {
			return item
		}
	}
	require.FailNow(t, "flight is not listed")
	return api.FlightSummary{}
}

// requireChanged compares list and detail, and requires an empty list instead of null.
func (e profilesEnv) requireChanged(t *testing.T, p pilot, flightID uuid.UUID, want ...api.ChangedProfile) {
	t.Helper()

	expected := append([]api.ChangedProfile{}, want...)
	assert.Equal(t, expected, getFlight(p.ctx, t, e.h, flightID).ChangedProfiles, "detail")
	assert.Equal(t, expected, e.listed(t, p, flightID).ChangedProfiles, "list")
}

func (e profilesEnv) withWorker(t *testing.T) profilesEnv {
	t.Helper()

	e.h = withJobs(t, e.h, e.svc)
	return e
}

func TestFlights_ChangedProfilesMinima(t *testing.T) {
	e := newProfilesEnv(t).withWorker(t)
	owner := e.pilot(t, "minima")
	other := e.pilot(t, "minima-other")

	flightID := e.flight(t, owner, nil)
	briefed := getFlight(owner.ctx, t, e.h, flightID)
	e.requireChanged(t, owner, flightID)

	original := e.minima(t, owner)
	e.saveMinima(t, owner, original.RevNo, original.Data)
	e.requireChanged(t, owner, flightID)

	othersMinima := e.minima(t, other)
	othersMinima.Data.PersonalMinima.VisibilityGreenMinKm++
	e.saveMinima(t, other, othersMinima.RevNo, othersMinima.Data)
	e.requireChanged(t, owner, flightID)

	changed := original.Data
	changed.PersonalMinima.VisibilityGreenMinKm++
	e.saveMinima(t, owner, original.RevNo, changed)
	e.requireChanged(t, owner, flightID, api.ChangedProfilePersonalMinima)

	after := getFlight(owner.ctx, t, e.h, flightID)
	assert.Equal(t, briefed.LatestSnapshot, after.LatestSnapshot)
	assert.Equal(t, briefed.BriefingSequence, after.BriefingSequence)
	assert.Equal(t, briefed.BriefingJob.Id, after.BriefingJob.Id)

	markResp, err := e.h.MarkFlightBriefed(owner.ctx, api.MarkFlightBriefedRequestObject{Id: flightID})
	require.NoError(t, err)
	marked, ok := markResp.(api.MarkFlightBriefed200JSONResponse)
	require.True(t, ok, "unexpected mark response %T", markResp)
	assert.Equal(t, []api.ChangedProfile{api.ChangedProfilePersonalMinima}, marked.ChangedProfiles)
	unmarkResp, err := e.h.UnmarkFlightBriefed(owner.ctx, api.UnmarkFlightBriefedRequestObject{Id: flightID})
	require.NoError(t, err)
	unmarked, ok := unmarkResp.(api.UnmarkFlightBriefed200JSONResponse)
	require.True(t, ok, "unexpected unmark response %T", unmarkResp)
	assert.Equal(t, []api.ChangedProfile{api.ChangedProfilePersonalMinima}, unmarked.ChangedProfiles)

	e.saveMinima(t, owner, e.minima(t, owner).RevNo, original.Data)
	e.requireChanged(t, owner, flightID)

	e.saveMinima(t, owner, e.minima(t, owner).RevNo, changed)
	queued := queueRefresh(owner.ctx, t, e.h, flightID)
	assert.Equal(t, []api.ChangedProfile{api.ChangedProfilePersonalMinima}, queued.Flight.ChangedProfiles)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(owner.ctx, t, e.h, flightID).State)
	e.requireChanged(t, owner, flightID)
}

func TestFlights_ChangedProfilesMinimaAfterDefaults(t *testing.T) {
	e := newProfilesEnv(t).withWorker(t)
	p := e.pilot(t, "defaults")
	defaults := e.minima(t, p).Data
	_, err := e.ownerPool.Exec(p.ctx, "DELETE FROM app.personal_minima_revision WHERE user_id = $1", p.userID)
	require.NoError(t, err)

	flightID := e.flight(t, p, nil)
	e.requireChanged(t, p, flightID)

	// the values of the defaults are saved, the snapshot still names no revision
	e.saveMinima(t, p, 0, defaults)
	e.requireChanged(t, p, flightID, api.ChangedProfilePersonalMinima)

	refreshFlight(p.ctx, t, e.h, flightID)
	e.requireChanged(t, p, flightID)
}

func TestFlights_ChangedProfilesAircraft(t *testing.T) {
	e := newProfilesEnv(t).withWorker(t)
	p := e.pilot(t, "aircraft")
	other := e.pilot(t, "aircraft-other")
	a := e.aircraft(t, p, "PA-CH1", "ZZ-CH01")
	theirs := e.aircraft(t, other, "PA-CH1", "ZZ-CH01")
	flightID := e.flight(t, p, &a.regID)
	e.requireChanged(t, p, flightID)

	e.saveType(t, other, theirs, secondXwind)
	e.saveRegistration(t, other, theirs, secondMass)
	e.confirmType(t, other, theirs)
	e.requireChanged(t, p, flightID)

	// both stay unverified, so only the content differs
	e.saveType(t, p, a, secondXwind)
	e.requireChanged(t, p, flightID, api.ChangedProfileAircraft)
	e.saveType(t, p, a, firstXwind)
	e.requireChanged(t, p, flightID)
	e.saveRegistration(t, p, a, secondMass)
	e.requireChanged(t, p, flightID, api.ChangedProfileAircraft)
	e.saveRegistration(t, p, a, firstMass)
	e.requireChanged(t, p, flightID)

	// confirmed
	e.confirmType(t, p, a)
	e.requireChanged(t, p, flightID, api.ChangedProfileAircraft)
	refreshFlight(p.ctx, t, e.h, flightID)
	e.requireChanged(t, p, flightID)
	e.confirmRegistration(t, p, a)
	e.requireChanged(t, p, flightID, api.ChangedProfileAircraft)
	refreshFlight(p.ctx, t, e.h, flightID)
	e.requireChanged(t, p, flightID)

	// a save of identical values keeps the confirmation
	e.saveType(t, p, a, firstXwind)
	e.saveRegistration(t, p, a, firstMass)
	e.requireChanged(t, p, flightID)

	// unverified again, edited and edited back
	e.saveType(t, p, a, secondXwind)
	e.saveType(t, p, a, firstXwind)
	e.requireChanged(t, p, flightID, api.ChangedProfileAircraft)
	e.confirmType(t, p, a)
	e.requireChanged(t, p, flightID)
	e.saveRegistration(t, p, a, secondMass)
	e.saveRegistration(t, p, a, firstMass)
	e.requireChanged(t, p, flightID, api.ChangedProfileAircraft)
	e.confirmRegistration(t, p, a)
	e.requireChanged(t, p, flightID)

	// both entries, in their fixed order
	minima := e.minima(t, p)
	minima.Data.PersonalMinima.VisibilityGreenMinKm++
	e.saveType(t, p, a, secondXwind)
	e.saveMinima(t, p, minima.RevNo, minima.Data)
	e.requireChanged(t, p, flightID, api.ChangedProfilePersonalMinima, api.ChangedProfileAircraft)
	refreshFlight(p.ctx, t, e.h, flightID)
	e.requireChanged(t, p, flightID)
}

func TestFlights_ChangedProfilesDeletedAndForeignAircraft(t *testing.T) {
	e := newProfilesEnv(t).withWorker(t)
	p := e.pilot(t, "deleted")

	kept := e.aircraft(t, p, "PA-DL1", "ZZ-DL01")
	edited := e.aircraft(t, p, "PA-DL2", "ZZ-DL02")
	keptID := e.flight(t, p, &kept.regID)
	editedID := e.flight(t, p, &edited.regID)
	plainID := e.flight(t, p, nil)

	e.saveType(t, p, edited, secondXwind)
	for _, a := range []aircraft{kept, edited} {
		e.deleteRegistration(t, p, a)
	}
	e.requireChanged(t, p, keptID)
	e.requireChanged(t, p, editedID, api.ChangedProfileAircraft)
	for _, a := range []aircraft{kept, edited} {
		e.deleteType(t, p, a)
	}
	e.requireChanged(t, p, keptID)
	e.requireChanged(t, p, editedID, api.ChangedProfileAircraft)
	e.requireChanged(t, p, plainID)

	// no API moves a flight to another aircraft yet, so the rows are changed directly
	used := e.aircraft(t, p, "PA-DL3", "ZZ-DL03")
	another := e.aircraft(t, p, "PA-DL4", "ZZ-DL04")
	movedID := e.flight(t, p, &used.regID)
	for _, move := range []struct {
		flightID uuid.UUID
		regID    uuid.UUID
	}{{movedID, another.regID}, {plainID, used.regID}} {
		_, err := e.ownerPool.Exec(p.ctx, "UPDATE app.flight SET registration_id = $2 WHERE id = $1",
			move.flightID, move.regID)
		require.NoError(t, err)
		e.requireChanged(t, p, move.flightID, api.ChangedProfileAircraft)
	}

	// a snapshot with an aircraft never reports it for a flight without a registration
	_, err := e.ownerPool.Exec(p.ctx, "UPDATE app.flight SET registration_id = NULL WHERE id = $1", movedID)
	require.NoError(t, err)
	e.requireChanged(t, p, movedID)
}

func TestFlights_ChangedProfilesWithoutSnapshot(t *testing.T) {
	e := newProfilesEnv(t)
	p := e.pilot(t, "queued")
	// no worker runs, so the job stays queued
	e.h = e.h.WithBriefingService(e.svc).WithJobWorker(briefing.NewJobWorker(e.svc, runJobConfig(), nil))
	a := e.aircraft(t, p, "PA-NS1", "ZZ-NS01")

	queued := queueCreate(p.ctx, t, e.h, api.CreateFlightRequest{
		TargetAerodrome: "LZZ1", EtdUtc: e.etd, RegistrationId: &a.regID,
	})
	assert.Equal(t, []api.ChangedProfile{}, queued.ChangedProfiles)

	minima := e.minima(t, p)
	minima.Data.PersonalMinima.VisibilityGreenMinKm++
	e.saveMinima(t, p, minima.RevNo, minima.Data)
	e.saveType(t, p, a, secondXwind)
	e.requireChanged(t, p, queued.Id)
}

func TestFlights_ChangedProfilesReferenceData(t *testing.T) {
	e := newProfilesEnv(t).withWorker(t)
	p := e.pilot(t, "reference")
	flightID := e.flight(t, p, nil)
	e.requireChanged(t, p, flightID)

	exec := func(sql string) {
		_, err := e.ownerPool.Exec(p.ctx, sql)
		require.NoError(t, err)
	}
	load := func(oldNew ...string) { loadFixture(t, e.ownerPool, oldNew...) }

	// the hash leaves out the end date: only an earlier end than the one the snapshot used counts
	const end = `edition_valid_to: "2999-12-31"`
	load(end, `edition_valid_to: "3000-01-31"`)
	e.requireChanged(t, p, flightID)
	load(end, `edition_valid_to: "2999-11-30"`)
	e.requireChanged(t, p, flightID, api.ChangedProfileReferenceData)
	load(end, end)
	e.requireChanged(t, p, flightID)

	exec(`ALTER TABLE app.briefing_snapshot DISABLE TRIGGER USER;
		UPDATE app.briefing_snapshot SET computed = computed - 'seed_valid_to';
		ALTER TABLE app.briefing_snapshot ENABLE TRIGGER USER`)
	e.requireChanged(t, p, flightID, api.ChangedProfileReferenceData)
	refreshFlight(p.ctx, t, e.h, flightID)
	e.requireChanged(t, p, flightID)

	exec(`UPDATE reference.source_manifest SET enabled = false`)
	e.requireChanged(t, p, flightID, api.ChangedProfileReferenceData)
	exec(`UPDATE reference.source_manifest SET enabled = true`)
	e.requireChanged(t, p, flightID)

	// a missing citation counts as changed
	exec(`SET LOCAL app.delete_reason = 'retention'; DELETE FROM app.snapshot_reference WHERE kind = 'reference'`)
	e.requireChanged(t, p, flightID, api.ChangedProfileReferenceData)
	refreshFlight(p.ctx, t, e.h, flightID)
	e.requireChanged(t, p, flightID)

	exec(`UPDATE reference.reference_version SET hash = 'other'`)
	e.requireChanged(t, p, flightID, api.ChangedProfileReferenceData)
	refreshFlight(p.ctx, t, e.h, flightID)
	e.requireChanged(t, p, flightID)

	load(`airac_edition: "261225-dev-r2"`, `airac_edition: "261225-dev-r3"`)
	e.requireChanged(t, p, flightID, api.ChangedProfileReferenceData)

	minima := e.minima(t, p)
	minima.Data.PersonalMinima.VisibilityGreenMinKm++
	e.saveMinima(t, p, minima.RevNo, minima.Data)
	e.requireChanged(t, p, flightID, api.ChangedProfilePersonalMinima, api.ChangedProfileReferenceData)
	refreshFlight(p.ctx, t, e.h, flightID)
	e.requireChanged(t, p, flightID)
}

func TestFlights_ChangedProfilesReferenceDataOfARoute(t *testing.T) {
	e := newJobsEnv(t, nil)
	ownerPool, err := db.OpenPool(e.ctx, os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	t.Cleanup(ownerPool.Close)
	send := e.signIn(e.ctx, t, "route-reference")
	regID := e.routeAircraft(t, "ZZR", "ZZ-REF1", true, true)
	e.run(t)

	flightID := createRoute(t, send, routeRequest(regID, nil)).Id
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flightID).State)
	assert.Empty(t, sentFlight(t, send, flightID).ChangedProfiles)

	loadFixture(t, ownerPool, `airac_edition: "261225-dev-r2"`, `airac_edition: "261225-dev-r3"`)
	assert.Equal(
		t,
		[]api.ChangedProfile{api.ChangedProfileReferenceData},
		sentFlight(t, send, flightID).ChangedProfiles,
	)
}

// loadFixture loads the seed fixture with the given replacements, each of which must match.
func loadFixture(t *testing.T, ownerPool *pgxpool.Pool, oldNew ...string) {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "dev", "seed-fixture.yaml"))
	require.NoError(t, err)
	for i := 0; i < len(oldNew); i += 2 {
		require.Contains(t, string(raw), oldNew[i])
	}
	_, err = db.LoadSeedBytes(context.Background(), ownerPool,
		[]byte(strings.NewReplacer(oldNew...).Replace(string(raw))), db.SeedOptions{})
	require.NoError(t, err)
}
