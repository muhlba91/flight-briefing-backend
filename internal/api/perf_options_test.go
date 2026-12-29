package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// perfAircraftData is routeAircraftData with a second table of 90 kt and one without a usable speed.
func perfAircraftData() api.AircraftTypeData {
	data := routeAircraftData()
	for key, tas := range map[string]float64{"55_economy": 90, "MCP": 9} {
		points := []map[string]any{{"pressure_alt_ft": 2000.0, "tas_kt": tas, "fuel_flow_l_h": 30}}
		(*data.CruiseProfiles.Profiles)[key] = api.AircraftCruiseProfile{Label: strPtr(key), Points: &points}
	}
	return data
}

func perf(def string, options ...string) *api.PerfOptions {
	if len(options) == 0 {
		options = []string{def}
	}
	return &api.PerfOptions{Default: def, Options: options}
}

func setPreferred(t *testing.T, send sender, regID uuid.UUID, settings *api.PerfOptions) api.RegistrationDetail {
	t.Helper()

	w := send(http.MethodPut, "/api/aircraft/registrations/"+regID.String()+"/perf-options",
		routeBody(t, map[string]any{"perf_options": settings}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var detail api.RegistrationDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	return detail
}

func flightWarnings(flight api.FlightDetail) []api.RouteWarningCode {
	codes := []api.RouteWarningCode{}
	for _, w := range flight.Route.Warnings {
		codes = append(codes, w.Code)
	}
	return codes
}

func firstSpeed(flight api.FlightDetail) float64 { return *flight.Route.Legs[0].TasKt }

func TestRegistrationPerfOptions(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "preferred")
	stranger := e.signIn(e.foreign, t, "preferred-stranger")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	path := "/api/aircraft/registrations/" + regID.String() + "/perf-options"

	saved := setPreferred(t, send, regID, perf("65_performance", "65_performance", "55_economy"))

	assert.Equal(t, perf("65_performance", "55_economy", "65_performance"), saved.PreferredPerfOptions)
	assert.Equal(t, 1, saved.CurrentRevision.RevNo)
	assert.Equal(t, api.RevisionStatus("confirmed"), saved.CurrentRevision.Status)

	for name, body := range map[string]string{
		"unknown key":         `{"perf_options": {"options": ["65 % performance"], "default": "65 % performance"}}`,
		"default not chosen":  `{"perf_options": {"options": ["MCP"], "default": "55_economy"}}`,
		"none":                `{"perf_options": {"options": [], "default": "MCP"}}`,
		"twice":               `{"perf_options": {"options": ["MCP", "MCP"], "default": "MCP"}}`,
		"more than the three": `{"perf_options": {"options": ["a", "b", "c", "d"], "default": "a"}}`,
	} {
		assert.Equal(t, http.StatusUnprocessableEntity, send(http.MethodPut, path, body).Code, name)
	}
	assert.Equal(t, http.StatusNotFound, stranger(http.MethodPut, path, `{"perf_options": null}`).Code)

	assert.Equal(t, http.StatusUnprocessableEntity, send(http.MethodPut, path, `{}`).Code)
	kept, err := e.h.GetRegistration(e.ctx, api.GetRegistrationRequestObject{Id: regID})
	require.NoError(t, err)
	require.IsType(t, api.GetRegistration200JSONResponse{}, kept)
	assert.NotNil(t, kept.(api.GetRegistration200JSONResponse).PreferredPerfOptions)

	assert.Nil(t, setPreferred(t, send, regID, nil).PreferredPerfOptions)
}

func TestRouteFlights_PerfOptionsOfANewFlight(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "resolution")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())

	byType := createRoute(t, send, routeRequest(regID, nil))
	assert.Equal(t, perf("65_performance"), byType.Route.PerfOptions)
	assert.InDelta(t, 105, firstSpeed(byType), 1e-9)
	assert.Empty(t, flightWarnings(byType))

	setPreferred(t, send, regID, perf("55_economy"))
	preferred := createRoute(t, send, routeRequest(regID, nil))
	assert.Equal(t, perf("55_economy"), preferred.Route.PerfOptions)
	assert.InDelta(t, 90, firstSpeed(preferred), 1e-9)

	chosen := createRoute(t, send, routeRequest(regID, map[string]any{"perf_options": perf("MCP")}))
	assert.Equal(t, perf("MCP"), chosen.Route.PerfOptions)
	assert.InDelta(t, 114, firstSpeed(chosen), 1e-9)
	assert.Equal(t, api.RouteTASSourceAircraftCruiseDefault, *chosen.Route.Legs[0].TasSource)
	assert.Contains(t, flightWarnings(chosen), api.RouteWarningCodeCruiseProfileFallback)

	// the flight has its own copy
	assert.Equal(t, perf("65_performance"), sentFlight(t, send, byType.Id).Route.PerfOptions)

	preview := previewRoute(t, send, map[string]any{"flightplan_xml": routePlan(routeTime)})
	assert.Equal(t, perf("55_economy"), preview.PerfOptions)
	preview = previewRoute(t, send, map[string]any{
		"flightplan_xml": routePlan(routeTime), "perf_options": perf("65_performance"),
	})
	assert.Equal(t, perf("65_performance"), preview.PerfOptions)
	assert.InDelta(t, 105, *preview.Legs[0].TasKt, 1e-9)

	rows := e.storedRows(t)
	for _, body := range []map[string]any{
		routeRequest(regID, map[string]any{"perf_options": perf("45")}),
		{
			"target_aerodrome": "LZZ1", "etd_utc": "2026-12-26T10:00:00Z", "registration_id": regID,
			"perf_options": perf("MCP"),
		},
	} {
		w := send(http.MethodPost, "/api/flights", routeBody(t, body))
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	}
	assert.Equal(t, rows, e.storedRows(t))
}

func TestRouteFlights_PreferredSettingWhichTheTypeLost(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "lost")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	setPreferred(t, send, regID, perf("55_economy"))
	e.exec(t, `UPDATE app.registration SET preferred_perf_options =
		'{"options": ["45", "55_economy"], "default": "45"}' WHERE id = $1`, regID)

	preview := previewRoute(t, send, map[string]any{"flightplan_xml": routePlan("")})

	assert.Equal(t, perf("65_performance"), preview.PerfOptions)
	assert.Contains(t, warningCodes(preview), api.RouteWarningCodeCruiseSettingUnavailable)
}

func TestUpdateFlight_PerfOptions(t *testing.T) {
	e := newJobsEnv(t, nil)
	startJobs(t, e.worker)
	send := e.signIn(e.ctx, t, "settings")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	sameType := e.secondRegistration(t, regID, "ZZ-TST2")
	other := perfAircraftData()
	other.CruiseDefault.Profile = strPtr("55_economy")
	otherType := e.createAircraft(t, "ZZU", "ZZ-TST3", true, true, other)

	flight := createRoute(t, send, routeRequest(regID, nil))
	path := flightPath(flight.Id)
	e.finishRun(t, flight.Id)
	patch := func(body map[string]any) api.FlightDetail {
		t.Helper()
		return decodeFlight(t, send(http.MethodPatch, path, routeBody(t, body)))
	}

	same := patch(map[string]any{"perf_options": perf("65_performance")})
	assert.NotNil(t, same.LatestSnapshot)
	assert.Equal(t, map[string]any{"options": []any{"65_performance"}, "default": "65_performance"},
		(*same.LatestSnapshot.FlightParams)["perf_options"])

	changed := patch(map[string]any{"perf_options": perf("55_economy")})
	assert.Nil(t, changed.LatestSnapshot)
	assert.InDelta(t, 90, firstSpeed(changed), 1e-9)
	e.finishRun(t, flight.Id)

	kept := patch(map[string]any{"registration_id": sameType})
	assert.Equal(t, perf("55_economy"), kept.Route.PerfOptions)
	assert.NotContains(t, flightWarnings(kept), api.RouteWarningCodeCruiseSettingsReplaced)
	e.finishRun(t, flight.Id)

	reset := patch(map[string]any{"perf_options": nil})
	assert.Equal(t, perf("65_performance"), reset.Route.PerfOptions)
	assert.Nil(t, reset.LatestSnapshot)
	e.finishRun(t, flight.Id)

	sameDefault := e.createAircraft(t, "ZZV", "ZZ-TST4", true, true, perfAircraftData())
	identical := patch(map[string]any{"registration_id": sameDefault})
	assert.Equal(t, perf("65_performance"), identical.Route.PerfOptions)
	// another type, also with a setting of the same name
	assert.Contains(t, flightWarnings(identical), api.RouteWarningCodeCruiseSettingsReplaced)
	e.finishRun(t, flight.Id)

	won := patch(map[string]any{"registration_id": otherType, "perf_options": perf("MCP")})
	assert.Equal(t, perf("MCP"), won.Route.PerfOptions)
	assert.NotContains(t, flightWarnings(won), api.RouteWarningCodeCruiseSettingsReplaced)
	e.finishRun(t, flight.Id)

	back := patch(map[string]any{"registration_id": regID})
	assert.Equal(t, perf("65_performance"), back.Route.PerfOptions)
	assert.Contains(t, flightWarnings(back), api.RouteWarningCodeCruiseSettingsReplaced)
	e.finishRun(t, flight.Id)

	before := e.stored(t, flight.Id)
	w := send(http.MethodPatch, path, routeBody(t, map[string]any{"perf_options": perf("45")}))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Equal(t, before, e.stored(t, flight.Id))
}

// secondRegistration adds an aircraft of the type of another one.
func (e jobsEnv) secondRegistration(t *testing.T, regID uuid.UUID, registration string) uuid.UUID {
	t.Helper()

	got, err := e.h.GetRegistration(e.ctx, api.GetRegistrationRequestObject{Id: regID})
	require.NoError(t, err)
	first, ok := got.(api.GetRegistration200JSONResponse)
	require.True(t, ok, "unexpected registration response %T", got)
	resp, err := e.h.CreateRegistration(e.ctx, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: registration, TypeId: first.TypeId, Active: true, Data: first.CurrentRevision.Data,
		},
	})
	require.NoError(t, err)
	created, ok := resp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok, "unexpected registration response %T", resp)
	return created.Id
}

func TestRouteFlights_ChangedCruiseSettings(t *testing.T) {
	e := newJobsEnv(t, func(c *briefing.JobConfig) { c.RefreshCooldown = time.Nanosecond })
	owner, err := db.OpenPool(context.Background(), os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	t.Cleanup(owner.Close)
	send := e.signIn(e.ctx, t, "record")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	flight := createRoute(t, send, routeRequest(regID, map[string]any{
		"perf_options": perf("65_performance", "65_performance", "55_economy"),
	}))
	e.run(t)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	changes := func() []api.ChangedProfile {
		t.Helper()
		detail := sentFlight(t, send, flight.Id)
		assert.Equal(t, detail.ChangedProfiles, listed(t, send, flight.Id).ChangedProfiles)
		return detail.ChangedProfiles
	}
	refresh := func() api.BriefingJob {
		t.Helper()
		w := send(http.MethodPost, flightPath(flight.Id)+"/refresh", "")
		require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
		return awaitRun(e.ctx, t, e.h, flight.Id)
	}
	assert.Empty(t, changes())

	// a new preference moves no flight
	setPreferred(t, send, regID, perf("MCP"))
	assert.Empty(t, changes())

	// a briefing from before the settings records none, so an outage does not keep it
	// snapshots are immutable, so the trigger is off for this one statement
	_, err = owner.Exec(context.Background(), `ALTER TABLE app.briefing_snapshot DISABLE TRIGGER USER;
		UPDATE app.briefing_snapshot SET flight_params = flight_params - 'perf_options'
		WHERE flight_id = '`+flight.Id.String()+`';
		ALTER TABLE app.briefing_snapshot ENABLE TRIGGER USER`)
	require.NoError(t, err)
	assert.Equal(t, []api.ChangedProfile{api.ChangedProfileCruiseSettings}, changes())
	e.fetcher.mu.Lock()
	e.fetcher.errs = map[string]error{"metar:LZZ2": weather.ErrUpstreamUnreachable}
	e.fetcher.mu.Unlock()
	assert.Equal(t, api.BriefingJobStateSucceeded, refresh().State)
	assert.Empty(t, changes())
	assert.Equal(t, api.BriefingJobStateFailed, refresh().State)

	// a flight of an earlier version shows the default speed until a refresh, which takes the preferred settings
	e.exec(t, `UPDATE app.flight SET perf_options = NULL WHERE id = $1`, flight.Id)
	e.exec(t, `UPDATE app.route SET plan_meta = plan_meta || '{"cruise_setting": "65_performance"}'`)
	setPreferred(t, send, regID, perf("55_economy"))
	old := sentFlight(t, send, flight.Id)
	assert.Nil(t, old.Route.PerfOptions)
	assert.InDelta(t, 114, firstSpeed(old), 1e-9)
	assert.Contains(t, flightWarnings(old), api.RouteWarningCodeCruiseProfileFallback)
	// also when its briefing records none, as one of a job which was queued before the upgrade
	e.exec(t, `UPDATE app.flight SET perf_options = 'null' WHERE id = $1`, flight.Id)
	assert.Equal(t, api.BriefingJobStateSucceeded, refresh().State)
	assert.Empty(t, changes())
	e.exec(t, `UPDATE app.flight SET perf_options = NULL WHERE id = $1`, flight.Id)
	assert.Equal(t, []api.ChangedProfile{api.ChangedProfileCruiseSettings}, changes())
	assert.Equal(t, api.BriefingJobStateSucceeded, refresh().State)
	assert.Equal(t, perf("55_economy"), sentFlight(t, send, flight.Id).Route.PerfOptions)
	assert.Empty(t, changes())

	e.fetcher.mu.Lock()
	e.fetcher.errs = nil
	e.fetcher.mu.Unlock()

	// the flight has a setting which its type does not have: the preferred one until a refresh, which keeps it
	e.exec(t, `UPDATE app.flight SET perf_options = '{"options": ["45"], "default": "45"}' WHERE id = $1`, flight.Id)
	lost := sentFlight(t, send, flight.Id)
	assert.Equal(t, perf("55_economy"), lost.Route.PerfOptions)
	assert.Contains(t, flightWarnings(lost), api.RouteWarningCodeCruiseSettingUnavailable)
	assert.Equal(t, []api.ChangedProfile{api.ChangedProfileCruiseSettings}, changes())

	w := send(http.MethodPost, flightPath(flight.Id)+"/refresh", "")
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var accepted api.BriefingRunAccepted
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &accepted))
	assert.Contains(t, flightWarnings(accepted.Flight), api.RouteWarningCodeCruiseSettingsReplaced)
	// a replaced setting is a change of the flight
	assert.Nil(t, accepted.Flight.LatestSnapshot)
	assert.Positive(t, accepted.Flight.VersionFloor)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	assert.Empty(t, changes())
	assert.NotContains(t, flightWarnings(sentFlight(t, send, flight.Id)), api.RouteWarningCodeCruiseSettingUnavailable)

	// a lost setting which is not the default one is left out
	e.exec(t, `UPDATE app.flight SET perf_options =
		'{"options": ["45", "65_performance"], "default": "65_performance"}' WHERE id = $1`, flight.Id)
	assert.Equal(t, []api.ChangedProfile{api.ChangedProfileCruiseSettings}, changes())
	assert.Equal(t, perf("65_performance"), sentFlight(t, send, flight.Id).Route.PerfOptions)
	assert.Equal(t, api.BriefingJobStateSucceeded, refresh().State)
	assert.Empty(t, changes())
}

func TestRouteFlights_WithoutDefaultProfile(t *testing.T) {
	e := newJobsEnv(t, func(c *briefing.JobConfig) { c.RefreshCooldown = time.Nanosecond })
	send := e.signIn(e.ctx, t, "no-default")
	data := perfAircraftData()
	data.CruiseDefault.Profile = nil
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, data)
	flight := createRoute(t, send, routeRequest(regID, nil))
	assert.Nil(t, flight.Route.PerfOptions)
	assert.InDelta(t, 114, firstSpeed(flight), 1e-9)
	assert.Contains(t, flightWarnings(flight), api.RouteWarningCodeCruiseProfileFallback)

	// a later preference moves no flight, also not on a refresh
	setPreferred(t, send, regID, perf("55_economy"))
	e.run(t)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	require.Equal(t, http.StatusAccepted, send(http.MethodPost, flightPath(flight.Id)+"/refresh", "").Code)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	assert.Nil(t, sentFlight(t, send, flight.Id).Route.PerfOptions)
}

func TestRouteFlights_EmptyCruiseSelection(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "empty")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	empty := map[string]any{"options": []string{}, "default": ""}

	flight := createRoute(t, send, routeRequest(regID, map[string]any{"perf_options": empty}))
	assert.Equal(t, perf("65_performance"), flight.Route.PerfOptions)

	preview := previewRoute(t, send, map[string]any{"flightplan_xml": routePlan(""), "perf_options": empty})
	assert.Equal(t, perf("65_performance"), preview.PerfOptions)

	patched := decodeFlight(t, send(http.MethodPatch, flightPath(flight.Id),
		routeBody(t, map[string]any{"perf_options": empty})))
	assert.Equal(t, perf("65_performance"), patched.Route.PerfOptions)

	setPreferred(t, send, regID, perf("MCP"))
	assert.Nil(t, setPreferred(t, send, regID, &api.PerfOptions{Options: []string{}}).PreferredPerfOptions)

	w := send(http.MethodPost, "/api/flights", routeBody(t, map[string]any{
		"target_aerodrome": "LZZ1", "etd_utc": "2026-12-26T10:00:00Z", "perf_options": empty,
	}))
	assert.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
}

func TestAircraftTypeChange_RemovesPreferredSettings(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "removed")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	got, err := e.h.GetRegistration(e.ctx, api.GetRegistrationRequestObject{Id: regID})
	require.NoError(t, err)
	registration, ok := got.(api.GetRegistration200JSONResponse)
	require.True(t, ok, "unexpected registration response %T", got)
	preferred := func() *api.PerfOptions {
		t.Helper()
		w := send(http.MethodGet, "/api/aircraft/registrations/"+regID.String(), "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var detail api.RegistrationDetail
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
		return detail.PreferredPerfOptions
	}
	save := func(revNo int, data api.AircraftTypeData) []api.PlausibilityMessage {
		t.Helper()
		resp, saveErr := e.h.UpdateAircraftType(e.ctx, api.UpdateAircraftTypeRequestObject{
			Id:   registration.TypeId,
			Body: &api.AircraftTypeUpdate{BaseRevNo: revNo, Code: "ZZT", Name: "Route trainer", Data: data},
		})
		require.NoError(t, saveErr)
		saved, savedOK := resp.(api.UpdateAircraftType200JSONResponse)
		require.True(t, savedOK, "unexpected type response %T", resp)
		return saved.Messages
	}
	removed := func(messages []api.PlausibilityMessage) int {
		count := 0
		for _, m := range messages {
			if m.Code == "preferred_cruise_setting_removed" {
				count++
			}
		}
		return count
	}
	setPreferred(t, send, regID, perf("65_performance", "55_economy", "65_performance"))

	data := perfAircraftData()
	delete(*data.CruiseProfiles.Profiles, "55_economy")
	assert.Equal(t, 1, removed(save(1, data)))
	assert.Equal(t, perf("65_performance"), preferred())

	// without the default one nothing stays
	data = perfAircraftData()
	delete(*data.CruiseProfiles.Profiles, "65_performance")
	data.CruiseDefault.Profile = nil
	assert.Equal(t, 1, removed(save(2, data)))
	assert.Nil(t, preferred())
}

func TestRegistrationOfAnotherType_RemovesPreferredSettings(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "moved")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	otherData := perfAircraftData()
	delete(*otherData.CruiseProfiles.Profiles, "55_economy")
	otherID := e.createAircraft(t, "ZZU", "ZZ-TST2", true, true, otherData)
	registration := func(id uuid.UUID) api.RegistrationDetail {
		t.Helper()
		got, err := e.h.GetRegistration(e.ctx, api.GetRegistrationRequestObject{Id: id})
		require.NoError(t, err)
		detail, ok := got.(api.GetRegistration200JSONResponse)
		require.True(t, ok, "unexpected registration response %T", got)
		return api.RegistrationDetail(detail)
	}
	setPreferred(t, send, regID, perf("55_economy"))
	moved := registration(regID)

	resp, err := e.h.UpdateRegistration(e.ctx, api.UpdateRegistrationRequestObject{
		Id: regID,
		Body: &api.RegistrationUpdate{
			BaseRevNo: moved.CurrentRevision.RevNo, Registration: moved.Registration,
			TypeId: registration(otherID).TypeId, Active: true, Data: moved.CurrentRevision.Data,
		},
	})

	require.NoError(t, err)
	saved, ok := resp.(api.UpdateRegistration200JSONResponse)
	require.True(t, ok, "unexpected registration response %T", resp)
	assert.Nil(t, saved.PreferredPerfOptions)
	require.NotEmpty(t, saved.Messages)
	assert.Equal(t, "preferred_cruise_setting_removed", saved.Messages[len(saved.Messages)-1].Code)
}

func TestUpdateFlight_SettlesCruiseSettings(t *testing.T) {
	e := newJobsEnv(t, nil)
	startJobs(t, e.worker)
	send := e.signIn(e.ctx, t, "settle")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	flight := createRoute(t, send, routeRequest(regID, nil))
	e.finishRun(t, flight.Id)
	patch := func(etd string) api.FlightDetail {
		t.Helper()
		return decodeFlight(t, send(http.MethodPatch, flightPath(flight.Id),
			routeBody(t, map[string]any{"etd_utc": etd})))
	}

	// a flight of an earlier version
	e.exec(t, `UPDATE app.flight SET perf_options = NULL WHERE id = $1`, flight.Id)
	old := patch("2026-12-26T11:00:00Z")
	assert.Equal(t, perf("65_performance"), old.Route.PerfOptions)
	assert.InDelta(t, 105, firstSpeed(old), 1e-9)
	assert.NotContains(t, flightWarnings(old), api.RouteWarningCodeCruiseSettingsReplaced)
	e.finishRun(t, flight.Id)
	assert.Empty(t, sentFlight(t, send, flight.Id).ChangedProfiles)

	// a setting which the type does not have
	e.exec(t, `UPDATE app.flight SET perf_options = '{"options": ["45"], "default": "45"}' WHERE id = $1`, flight.Id)
	lost := patch("2026-12-26T12:00:00Z")
	assert.Equal(t, perf("65_performance"), lost.Route.PerfOptions)
	assert.Contains(t, flightWarnings(lost), api.RouteWarningCodeCruiseSettingsReplaced)
	e.finishRun(t, flight.Id)
	assert.Empty(t, sentFlight(t, send, flight.Id).ChangedProfiles)
}

func TestSetRegistrationPerfOptions_WaitsForATypeSave(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "race")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	tx, err := e.pool.Begin(e.ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	// the lock of a type save
	_, err = tx.Exec(e.ctx, `SELECT id FROM app.aircraft_type FOR NO KEY UPDATE`)
	require.NoError(t, err)

	done := make(chan int, 1)
	go func() {
		done <- send(http.MethodPut, "/api/aircraft/registrations/"+regID.String()+"/perf-options",
			`{"perf_options": {"options": ["MCP"], "default": "MCP"}}`).Code
	}()

	select {
	case <-done:
		require.Fail(t, "the preference was saved while the type was being saved")
	case <-time.After(500 * time.Millisecond):
	}
	require.NoError(t, tx.Commit(e.ctx))
	assert.Equal(t, http.StatusOK, <-done)
}

func TestRouteFlights_DefaultProfileWithoutTable(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "no-table")
	data := perfAircraftData()
	data.CruiseDefault.Profile = strPtr("75_performance")
	e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, data)

	preview := previewRoute(t, send, map[string]any{"flightplan_xml": routePlan("")})

	messages := []string{}
	for _, warning := range preview.Warnings {
		messages = append(messages, warning.Message)
	}
	assert.Contains(t, strings.Join(messages, "; "), `the default cruise profile "75_performance"`)
}

func TestMigration0013_PerfOptionsAreObjects(t *testing.T) {
	e := newJobsEnv(t, nil)
	e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())

	_, err := e.pool.Exec(e.ctx, `UPDATE app.registration SET preferred_perf_options = '[]'`)

	require.ErrorContains(t, err, "violates check constraint")
}

func TestPerfOptions_InnerFields(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "inner")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	setPreferred(t, send, regID, perf("MCP"))
	flight := createRoute(t, send, routeRequest(regID, nil))
	before := e.stored(t, flight.Id)

	for body, code := range map[string]string{
		`{"perf_options": {}}`:                                                 "missing_required_field",
		`{"perf_options": {"options": null, "default": ""}}`:                   "missing_required_field",
		`{"perf_options": {"option": ["MCP"], "default_option": "MCP"}}`:       "unknown_field",
		`{"perf_options": {"options": ["MCP"], "default": "MCP", "extra": 1}}`: "unknown_field",
	} {
		for method, path := range map[string]string{
			http.MethodPut:   "/api/aircraft/registrations/" + regID.String() + "/perf-options",
			http.MethodPatch: flightPath(flight.Id),
		} {
			w := send(method, path, body)
			assert.Equal(t, http.StatusUnprocessableEntity, w.Code, "%s %s: %s", method, body, w.Body.String())
			assert.Contains(t, w.Body.String(), code, "%s %s", method, body)
		}
	}
	assert.Equal(t, before, e.stored(t, flight.Id))
	w := send(http.MethodGet, "/api/aircraft/registrations/"+regID.String(), "")
	assert.Contains(t, w.Body.String(), `"preferred_perf_options":{`)
}

func TestUpdateFlight_ResetOfAnEarlierFlightWithoutSettings(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "reset-none")
	data := perfAircraftData()
	data.CruiseDefault.Profile = nil
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, data)
	flight := createRoute(t, send, routeRequest(regID, nil))
	e.exec(t, `UPDATE app.flight SET perf_options = NULL WHERE id = $1`, flight.Id)

	w := send(http.MethodPatch, flightPath(flight.Id), `{"perf_options": null}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var stored string
	require.NoError(t, e.pool.QueryRow(e.ctx,
		`SELECT COALESCE(perf_options::text, 'unsettled') FROM app.flight WHERE id = $1`, flight.Id).Scan(&stored))
	assert.Equal(t, "null", stored)
}

func TestMigration0013_Constraints(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "constraints")
	e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	w := send(http.MethodPost, "/api/flights", routeBody(t, map[string]any{
		"target_aerodrome": "LZZ1", "etd_utc": "2026-12-26T10:00:00Z",
	}))
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())

	for _, query := range []string{
		`UPDATE app.registration SET preferred_perf_options = 'null'`,
		`UPDATE app.registration SET preferred_perf_options = '{}'`,
		`UPDATE app.registration SET preferred_perf_options = '{"options": "MCP", "default": "MCP"}'`,
		`UPDATE app.flight SET perf_options = '{"default": "MCP"}'`,
		`UPDATE app.flight SET perf_options = '{"options": ["MCP"], "default": "MCP"}' WHERE route_id IS NULL`,
	} {
		_, err := e.pool.Exec(e.ctx, query)
		assert.ErrorContains(t, err, "violates check constraint", query)
	}
}

func TestImport_RecordsRemovedPreferredSettings(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "import")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	setPreferred(t, send, regID, perf("55_economy"))
	data := perfAircraftData()
	delete(*data.CruiseProfiles.Profiles, "55_economy")

	var document map[string]any
	raw, err := json.Marshal(data)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &document))
	document["identity"] = map[string]any{"code": "ZZT", "name": "Route trainer"}
	document["format_version"], document["kind"] = 1, "aircraft_type"

	w := send(http.MethodPost, "/api/imports", routeBody(t, map[string]any{
		"kind": "aircraft_type", "document": routeBody(t, document),
	}))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "preferred_cruise_setting_removed")
	var result struct {
		Messages []api.PlausibilityMessage `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	var stored []byte
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT messages FROM app.import`).Scan(&stored))
	var recorded []api.PlausibilityMessage
	require.NoError(t, json.Unmarshal(stored, &recorded))
	assert.Equal(t, result.Messages, recorded)
}

func TestSetRegistrationPerfOptions_RetriesAfterTheRegistrationMoved(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "moved")
	regID := e.createAircraft(t, "ZZT", "ZZ-TST1", true, true, perfAircraftData())
	e.createAircraft(t, "ZZU", "ZZ-TST2", true, true, perfAircraftData())
	tx, err := e.pool.Begin(e.ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	_, err = tx.Exec(e.ctx, `SELECT id FROM app.aircraft_type WHERE code = 'ZZT' FOR NO KEY UPDATE`)
	require.NoError(t, err)

	done := make(chan int, 1)
	go func() {
		done <- send(http.MethodPut, "/api/aircraft/registrations/"+regID.String()+"/perf-options",
			`{"perf_options": {"options": ["MCP"], "default": "MCP"}}`).Code
	}()
	time.Sleep(500 * time.Millisecond)
	_, err = tx.Exec(e.ctx, `UPDATE app.registration
		SET type_id = (SELECT id FROM app.aircraft_type WHERE code = 'ZZU') WHERE id = $1`, regID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(e.ctx))

	assert.Equal(t, http.StatusOK, <-done)
}
