package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

const (
	editedETD = `{"etd_utc": "2026-12-26T11:00:00Z"}`
	// the stored ETD of TestUpdateFlight_SameValuesKeepTheBriefing with another offset.
	sameETD = "2026-12-26T10:00:00+01:00"
)

type creator func(t *testing.T, e jobsEnv, send sender, regID uuid.UUID) api.FlightDetail

// flightKinds creates a flight of each kind, each with an aircraft.
func flightKinds() map[string]creator {
	return map[string]creator{
		"quick check": func(t *testing.T, _ jobsEnv, send sender, regID uuid.UUID) api.FlightDetail {
			t.Helper()
			w := send(http.MethodPost, "/api/flights", routeBody(t, map[string]any{
				"target_aerodrome": "LZZ1", "etd_utc": "2026-12-26T10:00:00Z", "registration_id": regID,
			}))
			require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
			var accepted api.BriefingRunAccepted
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &accepted))
			return accepted.Flight
		},
		"route": func(t *testing.T, _ jobsEnv, send sender, regID uuid.UUID) api.FlightDetail {
			t.Helper()
			return createRoute(t, send, routeRequest(regID, nil))
		},
	}
}

func flightPath(id uuid.UUID) string { return "/api/flights/" + id.String() }

func body(format string, id uuid.UUID) string { return strings.ReplaceAll(format, "ID", id.String()) }

// stored is all of a flight which an edit can write.
func (e jobsEnv) stored(t *testing.T, id uuid.UUID) string {
	t.Helper()

	var out string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT concat_ws(E'\n',
		(SELECT to_jsonb(f)::text FROM app.flight f WHERE f.id = $1),
		(SELECT jsonb_agg(to_jsonb(j) ORDER BY j.id)::text FROM app.briefing_job j WHERE j.flight_id = $1),
		(SELECT seq::text FROM app.flight_briefing_sequence WHERE flight_id = $1),
		(SELECT r.plan_meta::text FROM app.route r JOIN app.flight f ON f.route_id = r.id WHERE f.id = $1))`,
		id).Scan(&out))
	return out
}

func listed(t *testing.T, send sender, id uuid.UUID) api.FlightSummary {
	t.Helper()

	w := send(http.MethodGet, "/api/flights", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list api.FlightList
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	for _, flight := range list.Items {
		if flight.Id == id {
			return flight
		}
	}
	require.FailNow(t, "the flight is not listed")
	return api.FlightSummary{}
}

// requireNoBriefing requires that detail, list and status show no briefing of the flight.
func requireNoBriefing(t *testing.T, e jobsEnv, send sender, id uuid.UUID, state api.BriefingJobState) {
	t.Helper()

	detail := sentFlight(t, send, id)
	assert.Nil(t, detail.LatestSnapshot)
	assert.Nil(t, detail.BriefedSnapshotId)
	assert.Empty(t, detail.ChangeSinceMark)
	summary := listed(t, send, id)
	assert.Nil(t, summary.LatestSnapshotId)
	assert.Nil(t, summary.LatestSnapshotCreatedAt)
	assert.Nil(t, summary.Overall)
	assert.Nil(t, summary.EarliestGreenStaleAt)
	assert.False(t, summary.HasExceedsRed)
	assert.Empty(t, summary.ChangedProfiles)
	assert.False(t, summary.Refreshing)
	assert.False(t, summary.RefreshFailed)
	status := briefingStatus(e.ctx, t, e.h, id)
	assert.Nil(t, status.LatestSnapshotId)
	assert.False(t, status.Refreshing)
	assert.False(t, status.RefreshFailed)
	require.NotNil(t, status.BriefingJob)
	assert.Equal(t, state, status.BriefingJob.State)
}

// requireFloor requires the same version floor in detail, list, status and run list.
func requireFloor(t *testing.T, e jobsEnv, send sender, id uuid.UUID, floor int) {
	t.Helper()

	assert.Equal(t, floor, sentFlight(t, send, id).VersionFloor)
	assert.Equal(t, floor, listed(t, send, id).VersionFloor)
	assert.Equal(t, floor, briefingStatus(e.ctx, t, e.h, id).VersionFloor)
	w := send(http.MethodGet, "/api/briefing-jobs", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var jobs api.BriefingJobList
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &jobs))
	require.NotEmpty(t, jobs.Items)
	for _, item := range jobs.Items {
		assert.Equal(t, floor, item.Flight.VersionFloor)
	}
}

func (e jobsEnv) finishRun(t *testing.T, id uuid.UUID) {
	t.Helper()

	e.release <- struct{}{}
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, id).State)
}

func TestUpdateFlight_ChangeReplacesTheBriefing(t *testing.T) {
	for kind, create := range flightKinds() {
		t.Run(kind, func(t *testing.T) {
			e := newJobsEnv(t, nil)
			startJobs(t, e.worker)
			send := e.signIn(e.ctx, t, "replace")
			regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
			flight := create(t, e, send, regID)
			path := flightPath(flight.Id)
			e.finishRun(t, flight.Id)
			require.Equal(t, http.StatusOK, send(http.MethodPost, path+"/mark", `{}`).Code)
			before := sentFlight(t, send, flight.Id)
			oldID := before.LatestSnapshot.Id
			requireFloor(t, e, send, flight.Id, 0)

			// the cooldown of a minute runs, as the run just succeeded
			changed := decodeFlight(t, send(http.MethodPatch, path, editedETD))

			assert.Equal(t, "2026-12-26T11:00:00Z", changed.EtdUtc.UTC().Format(time.RFC3339))
			assert.Nil(t, changed.LatestSnapshot)
			assert.Nil(t, changed.BriefedAt)
			assert.Equal(t, 1, changed.VersionFloor)
			require.NotNil(t, changed.BriefingJob)
			assert.Equal(t, api.SnapshotTrigger("edit"), changed.BriefingJob.Trigger)
			assert.Greater(t, changed.BriefingSequence, before.BriefingSequence)
			eventually(t, func(t testingT) bool {
				return briefingStatus(e.ctx, t, e.h, flight.Id).BriefingJob.State == api.BriefingJobStateRunning
			})
			requireNoBriefing(t, e, send, flight.Id, api.BriefingJobStateRunning)
			mark := body(`{"snapshot_id": "ID"}`, oldID)
			requireError(t, send(http.MethodPost, path+"/mark", mark), http.StatusConflict, api.ErrorCodeNoSnapshot)

			e.finishRun(t, flight.Id)
			after := sentFlight(t, send, flight.Id)
			requireFloor(t, e, send, flight.Id, 1)
			require.NotNil(t, after.LatestSnapshot)
			assert.NotEqual(t, oldID, after.LatestSnapshot.Id)
			assert.Equal(t, after.LatestSnapshot.Id, *listed(t, send, flight.Id).LatestSnapshotId)
			assert.Equal(t, after.LatestSnapshot.Id, *briefingStatus(e.ctx, t, e.h, flight.Id).LatestSnapshotId)
			assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM app.briefing_snapshot
				WHERE flight_id = $1 AND version_no = 2 AND supersedes_id IS NULL`, flight.Id))
			assert.Equal(t, 2, e.count(t, `SELECT count(*) FROM app.briefing_snapshot WHERE flight_id = $1`, flight.Id))
			requireError(t, send(http.MethodPost, path+"/mark", mark),
				http.StatusNotFound, api.ErrorCodeSnapshotNotFound)

			// the old values again are a change too, and the old briefing stays hidden
			back := decodeFlight(t, send(http.MethodPatch, path, `{"etd_utc": "2026-12-26T10:00:00Z"}`))
			assert.Nil(t, back.LatestSnapshot)
			requireFloor(t, e, send, flight.Id, 2)
			assert.Nil(t, listed(t, send, flight.Id).LatestSnapshotId)
			e.finishRun(t, flight.Id)
			assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM app.briefing_snapshot
				WHERE flight_id = $1 AND version_no = 3 AND supersedes_id IS NULL`, flight.Id))
		})
	}
}

func TestUpdateFlight_SameValuesKeepTheBriefing(t *testing.T) {
	cases := map[string][]string{
		"quick check": {
			`{"etd_utc": "` + sameETD + `"}`,
			`{"etd_utc": "2026-12-26T09:00:00.0000001Z"}`,
			`{"registration_id": "ID"}`,
			`{"alternate_icao": null}`,
			`{"alternate_icao": ""}`,
			`{"etd_utc": "` + sameETD + `", "registration_id": "ID", "alternate_icao": null}`,
			`{"title": "Named", "description": "note", "registration_id": "ID"}`,
		},
		"route": {
			`{"etd_utc": "` + sameETD + `"}`,
			`{"registration_id": "ID"}`,
			`{"alternate_icao": "LZZ3"}`,
			`{"alternate_icao": " lzz3 "}`,
			`{"etd_utc": "` + sameETD + `", "registration_id": "ID", "alternate_icao": "LZZ3"}`,
			`{"title": "Named", "description": "note", "alternate_icao": "LZZ3"}`,
		},
	}
	for kind, create := range flightKinds() {
		t.Run(kind, func(t *testing.T) {
			e := newJobsEnv(t, nil)
			startJobs(t, e.worker)
			send := e.signIn(e.ctx, t, "same")
			regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
			flight := create(t, e, send, regID)
			path := flightPath(flight.Id)
			e.finishRun(t, flight.Id)
			before := decodeFlight(t, send(http.MethodPost, path+"/mark", `{}`))
			// no reference data and an ended window stop only a change
			asOwner(t, `UPDATE reference.source_manifest SET current_version_id = NULL`)
			e.exec(t, `UPDATE app.flight SET etd_after_min = 0, etd_utc = '2026-12-26T09:00:00Z' WHERE id = $1`,
				flight.Id)
			e.exec(t, `UPDATE app.registration SET active = false WHERE id = $1`, regID)

			for _, sent := range cases[kind] {
				after := decodeFlight(t, send(http.MethodPatch, path, body(sent, regID)))

				require.NotNil(t, after.LatestSnapshot, sent)
				assert.Equal(t, before.LatestSnapshot.Id, after.LatestSnapshot.Id, sent)
				assert.Equal(t, before.BriefedAt, after.BriefedAt, sent)
				assert.Equal(t, before.BriefingJob.Id, after.BriefingJob.Id, sent)
				assert.Equal(t, before.BriefingSequence, after.BriefingSequence, sent)
			}
			assert.Equal(t, "Named", *sentFlight(t, send, flight.Id).Title)
		})
	}
}

func TestUpdateFlight_EveryNameAndValue(t *testing.T) {
	for kind, create := range flightKinds() {
		t.Run(kind, func(t *testing.T) {
			e := newJobsEnv(t, nil)
			send := e.signIn(e.ctx, t, "combinations")
			regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
			otherID := e.routeAircraft(t, "ZZU", "ZZ-TST2", true, true)
			flight := create(t, e, send, regID)
			path := flightPath(flight.Id)

			values := map[string]struct {
				field   string
				changes bool
			}{
				"no value":       {"", false},
				"same ETD":       {`"etd_utc": "2026-12-26T10:00:00Z"`, false},
				"same aircraft":  {`"registration_id": "` + regID.String() + `"`, false},
				"other ETD":      {`"etd_utc": "2026-12-26T11:00:00Z"`, true},
				"other aircraft": {`"registration_id": "` + otherID.String() + `"`, true},
			}
			texts := []string{"", `"title": "A name"`, `"description": "A note"`, `"title": null, "description": null`}
			for name, value := range values {
				for _, text := range texts {
					fields := strings.Trim(value.field+", "+text, ", ")
					if fields == "" {
						continue
					}
					// back to the first values
					e.exec(t, `UPDATE app.flight SET etd_utc = '2026-12-26T10:00:00Z', registration_id = $1,
						title = 'Before', description = 'before' WHERE id = $2`, regID, flight.Id)
					jobs := e.count(t, `SELECT count(*) FROM app.briefing_job`)

					after := decodeFlight(t, send(http.MethodPatch, path, "{"+fields+"}"))

					want := jobs
					if value.changes {
						want++
					}
					assert.Equal(t, want, e.count(t, `SELECT count(*) FROM app.briefing_job`), name+" "+text)
					assertEditedTexts(t, after, text, name)
				}
			}
		})
	}
}

// assertEditedTexts requires the sent texts, and the ones from before for those which were not sent.
func assertEditedTexts(t *testing.T, flight api.FlightDetail, sent, name string) {
	t.Helper()

	switch {
	case strings.Contains(sent, "A name"):
		assert.Equal(t, "A name", *flight.Title, name)
	case strings.Contains(sent, "A note"):
		assert.Equal(t, "A note", *flight.Description, name)
		assert.Equal(t, "Before", *flight.Title, name)
	case sent != "":
		assert.Nil(t, flight.Description, name)
		assert.NotEqual(t, "Before", *flight.Title, name)
	default:
		assert.Equal(t, "Before", *flight.Title, name)
		assert.Equal(t, "before", *flight.Description, name)
	}
}

func TestUpdateFlight_AircraftAndAlternate(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "values")
	regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
	otherID := e.routeAircraft(t, "ZZU", "ZZ-TST2", true, true)

	quick := flightKinds()["quick check"](t, e, send, regID)
	path := flightPath(quick.Id)
	assert.Equal(t, otherID, *decodeFlight(t, send(http.MethodPatch, path, body(`{"registration_id": "ID"}`, otherID))).
		RegistrationId)
	assert.Nil(t, decodeFlight(t, send(http.MethodPatch, path, `{"registration_id": null}`)).RegistrationId)
	assert.Equal(t, regID, *decodeFlight(t, send(http.MethodPatch, path, body(`{"registration_id": "ID"}`, regID))).
		RegistrationId)

	route := flightKinds()["route"](t, e, send, regID)
	path = flightPath(route.Id)
	assert.Equal(t, otherID, *decodeFlight(t, send(http.MethodPatch, path, body(`{"registration_id": "ID"}`, otherID))).
		RegistrationId)
	removed := decodeFlight(t, send(http.MethodPatch, path, `{"alternate_icao": null}`))
	assert.Nil(t, removed.AlternateIcao)
	assert.Nil(t, removed.Route.Alternate)
	unknown := decodeFlight(t, send(http.MethodPatch, path, `{"alternate_icao": " lzy9 "}`))
	assert.Equal(t, "LZY9", *unknown.AlternateIcao)
	assert.Nil(t, unknown.Route.Alternate.Name, "the name of the alternate of the file is not the one of LZY9")
	assert.Nil(t, unknown.Route.Alternate.Lat)
	known := decodeFlight(t, send(http.MethodPatch, path, `{"alternate_icao": "LZZ3"}`))
	assert.Equal(t, "Charlie Grass", *known.Route.Alternate.Name)
	assert.NotNil(t, known.Route.Alternate.Lat)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM app.flight
		WHERE id = $1 AND alternate_icao = 'LZZ3' AND alternate_lat IS NOT NULL`, route.Id))
}

// the alternate of the file is at a point without reference data, which only the files know.
func TestUpdateFlight_AlternateOfTheFile(t *testing.T) {
	plan := strings.NewReplacer("N461200", "N461800").Replace(routePlan(""))
	points := routePoints()
	points[3] = [4]string{"46.3", points[3][1], "Far field", "LZY8"}

	t.Run("its code brings back position and name", func(t *testing.T) {
		e := newJobsEnv(t, nil)
		send := e.signIn(e.ctx, t, "far")
		regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
		flight := createRoute(t, send, routeRequest(regID, map[string]any{
			"flightplan_xml": plan, "gpx_xml": routeGPX("Far tour", points...),
		}))
		require.Equal(t, "Far field", *flight.Route.Alternate.Name)
		path := flightPath(flight.Id)
		// the alternate of the files is stored with the route, so a change does not need them again
		e.exec(t, `UPDATE app.route SET source_file = 'broken', gpx_file = 'broken'`)

		other := decodeFlight(t, send(http.MethodPatch, path, `{"alternate_icao": "LZZ3"}`))
		assert.Equal(t, "Charlie Grass", *other.Route.Alternate.Name)
		back := decodeFlight(t, send(http.MethodPatch, path, `{"alternate_icao": "lzy8"}`))
		assert.Equal(t, "Far field", *back.Route.Alternate.Name)
		assert.InDelta(t, 46.3, *back.Route.Alternate.Lat, 1e-9)
		assert.Equal(t, "Far tour", *decodeFlight(t, send(http.MethodPatch, path, `{"title": null}`)).Title)
	})

	t.Run("a route without a stored alternate leaves the code alone", func(t *testing.T) {
		e := newJobsEnv(t, nil)
		send := e.signIn(e.ctx, t, "earlier")
		flight := createRoute(t, send, routeRequest(e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true), nil))
		e.exec(t, `UPDATE app.route SET plan_meta = plan_meta - 'file_alternate'`)

		changed := decodeFlight(t, send(http.MethodPatch, flightPath(flight.Id), `{"alternate_icao": "LZY9"}`))

		assert.Equal(t, "LZY9", *changed.Route.Alternate.Icao)
		assert.Nil(t, changed.Route.Alternate.Name)
		assert.False(t, changed.Route.Alternate.ReferenceData)
	})

	t.Run("coordinates only can be removed", func(t *testing.T) {
		e := newJobsEnv(t, nil)
		send := e.signIn(e.ctx, t, "coordinates")
		regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
		points[3] = [4]string{"46.3", points[3][1], "Hidden field", ""}
		flight := createRoute(t, send, routeRequest(regID, map[string]any{
			"flightplan_xml": plan, "gpx_xml": routeGPX("Far tour", points...),
		}))
		require.Nil(t, flight.AlternateIcao)
		require.Equal(t, "Hidden field", *flight.Route.Alternate.Name)
		path := flightPath(flight.Id)

		removed := decodeFlight(t, send(http.MethodPatch, path, `{"alternate_icao": null}`))

		assert.Nil(t, removed.Route.Alternate)
		assert.Equal(t, api.SnapshotTrigger("edit"), removed.BriefingJob.Trigger)
		assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM app.flight
			WHERE id = $1 AND alternate_lat IS NULL AND alternate_lon IS NULL`, flight.Id))
		added := decodeFlight(t, send(http.MethodPatch, path, `{"alternate_icao": "LZY9"}`))
		assert.Nil(t, added.Route.Alternate.Name)
	})
}

func TestUpdateFlight_NothingToRemoveKeepsTheBriefing(t *testing.T) {
	kinds := map[string]struct {
		create creator
		setup  string
		sent   string
	}{
		"quick check without aircraft": {
			flightKinds()["quick check"],
			`UPDATE app.flight SET registration_id = NULL WHERE id = $1`,
			`{"registration_id": null}`,
		},
		"route without alternate": {
			flightKinds()["route"],
			`UPDATE app.flight SET alternate_icao = NULL, alternate_lat = NULL, alternate_lon = NULL WHERE id = $1`,
			`{"alternate_icao": null}`,
		},
		"route whose alternate is the destination": {
			flightKinds()["route"],
			`UPDATE app.flight SET alternate_icao = 'LZZ2' WHERE id = $1`,
			`{"alternate_icao": "LZZ2"}`,
		},
	}
	for name, tc := range kinds {
		t.Run(name, func(t *testing.T) {
			e := newJobsEnv(t, nil)
			startJobs(t, e.worker)
			send := e.signIn(e.ctx, t, "nothing")
			flight := tc.create(t, e, send, e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true))
			e.finishRun(t, flight.Id)
			e.exec(t, tc.setup, flight.Id)
			before := e.stored(t, flight.Id)

			require.NotNil(t, decodeFlight(t, send(http.MethodPatch, flightPath(flight.Id), tc.sent)).LatestSnapshot)
			assert.Equal(t, before, e.stored(t, flight.Id))
		})
	}
}

// a departure which is over takes another aircraft or alternate only together with a later time.
func TestUpdateFlight_EndedWindow(t *testing.T) {
	for kind, create := range flightKinds() {
		t.Run(kind, func(t *testing.T) {
			e := newJobsEnv(t, nil)
			send := e.signIn(e.ctx, t, "ended")
			flight := create(t, e, send, e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true))
			path := flightPath(flight.Id)
			e.exec(t, `UPDATE app.flight SET etd_after_min = 0, etd_utc = '2026-12-25T09:00:00Z' WHERE id = $1`,
				flight.Id)
			other := e.routeAircraft(t, "ZZU", "ZZ-TST2", true, true)
			before := e.stored(t, flight.Id)
			values := []string{body(`"registration_id": "ID"`, other)}
			if kind == "route" {
				values = append(values, `"alternate_icao": "LZZ1"`, `"alternate_icao": null`)
			}

			for _, value := range values {
				w := send(http.MethodPatch, path, "{"+value+"}")
				assert.Equal(t, http.StatusUnprocessableEntity, w.Code, value)
				assert.Contains(t, w.Body.String(), "departure_window_ended", value)
			}
			assert.Equal(t, before, e.stored(t, flight.Id))
			changed := decodeFlight(
				t,
				send(http.MethodPatch, path, `{"etd_utc": "2026-12-26T11:00:00Z", `+values[0]+"}"),
			)
			assert.Equal(t, other, *changed.RegistrationId)
		})
	}
}

func TestUpdateFlight_RejectedChangeSavesNothing(t *testing.T) {
	for kind, create := range flightKinds() {
		t.Run(kind, func(t *testing.T) {
			e := newJobsEnv(t, nil)
			send := e.signIn(e.ctx, t, "rejected")
			regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
			inactive := e.routeAircraft(t, "ZZI", "ZZ-OFF", false, true)
			slowData := sampleAircraftTypeData(17)
			slowData.CruiseDefault.TasKt = 5
			slow := e.createAircraft(t, "ZZS", "ZZ-SLOW", true, true, slowData)
			flight := create(t, e, send, regID)
			path := flightPath(flight.Id)
			foreign := e.signIn(e.foreign, t, "stranger")
			stranger := e
			stranger.ctx = e.foreign
			foreignReg := stranger.routeAircraft(t, "ZZF", "ZZ-FOR", true, true)

			type rejection struct {
				sent   string
				status int
				want   string
			}
			cases := []rejection{
				{`{"etd_utc": "2026-12-25T10:00:00Z"}`, 422, "departure_window_ended"},
				{`{"etd_utc": "2101-01-01T00:00:00Z"}`, 422, "etd_out_of_range"},
				{`{"etd_utc": "0001-01-01T00:00:00Z"}`, 422, `"required"`},
				{`{"etd_utc": null}`, 422, `"field":"etd_utc"`},
				{`{"title": "a", "etd_utc": null}`, 422, `"field":"etd_utc"`},
				{`{"title": "a\nb", "etd_utc": "2101-01-01T00:00:00Z"}`, 422, "etd_out_of_range"},
				{body(`{"registration_id": "ID"}`, foreignReg), 404, "registration_not_found"},
				{`{}`, 422, `"required"`},
				{`{"alternate_icao": "LZ"}`, 422, "invalid_aerodrome_icao"},
				{body(`{"registration_id": "ID"}`, inactive), 422, "inactive"},
				{body(`{"registration_id": "ID"}`, uuid.New()), 404, "registration_not_found"},
				{`{"title": "a", "etd_utc": "2026-12-25T10:00:00Z"}`, 422, "departure_window_ended"},
			}
			if kind == "route" {
				cases = append(
					cases,
					rejection{`{"registration_id": null}`, 422, "no_aircraft"},
					rejection{body(`{"registration_id": "ID"}`, slow), 422, "no_cruise_speed"},
					rejection{
						body(`{"registration_id": "ID", "alternate_icao": "LZY9"}`, slow),
						422,
						"no_cruise_speed",
					},
				)
			} else {
				cases = append(cases,
					rejection{`{"alternate_icao": "LZZ3"}`, 422, "alternate_without_route"},
					rejection{`{"alternate_icao": "LZZ3", "title": "a"}`, 422, "alternate_without_route"})
			}
			before := e.stored(t, flight.Id)

			for _, tc := range cases {
				w := send(http.MethodPatch, path, tc.sent)
				assert.Equal(t, tc.status, w.Code, tc.sent)
				assert.Contains(t, w.Body.String(), tc.want, tc.sent)
			}
			assert.Equal(t, http.StatusNotFound, foreign(http.MethodPatch, path, editedETD).Code)
			assert.Equal(t, http.StatusNotFound, foreign(http.MethodPatch, path, `{"title": "a"}`).Code)
			asOwner(t, `UPDATE reference.source_manifest SET current_version_id = NULL`)
			w := send(http.MethodPatch, path, editedETD)
			requireError(t, w, http.StatusServiceUnavailable, api.ErrorCodeReferenceDataMissing)
			assert.Empty(t, w.Header().Get("Retry-After"))
			// what is wrong with the values comes first, as sending them later would not help
			w = send(http.MethodPatch, path, `{"etd_utc": "2026-12-25T10:00:00Z"}`)
			assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
			assert.Contains(t, w.Body.String(), "departure_window_ended")
			assert.Equal(t, before, e.stored(t, flight.Id))
		})
	}
}

// an aircraft which stays is allowed after it was deleted, as for a refresh.
func TestUpdateFlight_KeepsADeletedAircraft(t *testing.T) {
	for kind, create := range flightKinds() {
		t.Run(kind, func(t *testing.T) {
			e := newJobsEnv(t, nil)
			send := e.signIn(e.ctx, t, "deleted")
			regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
			flight := create(t, e, send, regID)
			e.exec(t, `UPDATE app.registration SET deleted_at = now(), active = false WHERE id = $1`, regID)

			changed := decodeFlight(t, send(http.MethodPatch, flightPath(flight.Id), editedETD))

			assert.Equal(t, regID, *changed.RegistrationId)
		})
	}
}

// its run could never succeed, so the briefing which is shown must stay.
func TestUpdateFlight_AerodromeWithoutReferenceData(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "gone")
	flight := flightKinds()["quick check"](t, e, send, e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true))
	e.exec(t, `UPDATE app.flight SET target_aerodrome = 'LZY9' WHERE id = $1`, flight.Id)
	before := e.stored(t, flight.Id)

	w := send(http.MethodPatch, flightPath(flight.Id), editedETD)

	requireError(t, w, http.StatusNotFound, api.ErrorCodeAerodromeNotFound)
	assert.Equal(t, before, e.stored(t, flight.Id))
	assert.Equal(t, http.StatusOK, send(http.MethodPatch, flightPath(flight.Id), `{"title": "a"}`).Code)
}

func TestUpdateFlight_FullQueueChangesNothing(t *testing.T) {
	for kind, create := range flightKinds() {
		t.Run(kind, func(t *testing.T) {
			e := newJobsEnv(t, func(c *briefing.JobConfig) { c.MaxQueuedPerUser, c.MaxQueued = 1, 2 })
			send := e.signIn(e.ctx, t, "full")
			other := e.signIn(e.foreign, t, "other")
			regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
			flight := create(t, e, send, regID)
			path := flightPath(flight.Id)

			// the queued run which the change replaces does not count
			assert.Equal(t, http.StatusOK, send(http.MethodPatch, path, editedETD).Code)

			// without an active job of its own, the queued one of another flight fills the queue of the user
			e.cancelJob(t, flight.Id, sentFlight(t, send, flight.Id).BriefingJob.Id)
			e.exec(t, `UPDATE app.flight SET briefed_at = now(), briefed_snapshot_id = NULL WHERE id = $1`, flight.Id)
			blocker := create(t, e, send, regID)
			before := e.stored(t, flight.Id)
			sent := `{"etd_utc": "2026-12-26T12:00:00Z", "title": "a", "description": "b"}`
			if kind == "route" {
				sent = `{"etd_utc": "2026-12-26T12:00:00Z", "title": "a", "description": "b", "alternate_icao": "LZY9"}`
			}
			requireQueueFull(t, send(http.MethodPatch, path, sent))
			assert.Equal(t, before, e.stored(t, flight.Id))

			// an active job stays when the queue of the service is full
			e.cancelJob(t, blocker.Id, blocker.BriefingJob.Id)
			queued := create(t, e, send, regID)
			e.exec(t, `UPDATE app.briefing_job SET state = 'running', claimed_by = 'other', attempt = 1,
				lease_until = now() + interval '1 hour' WHERE id = $1`, queued.BriefingJob.Id)
			w := other(
				http.MethodPost,
				"/api/flights",
				`{"target_aerodrome": "LZZ1", "etd_utc": "2026-12-26T10:00:00Z"}`,
			)
			require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
			create(t, e, send, regID)
			before = e.stored(t, queued.Id)
			requireQueueFull(t, send(http.MethodPatch, flightPath(queued.Id), editedETD))
			assert.Equal(t, before, e.stored(t, queued.Id))
		})
	}
}

func requireQueueFull(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()

	requireError(t, w, http.StatusServiceUnavailable, api.ErrorCodeBriefingQueueFull)
	assert.NotEmpty(t, w.Header().Get("Retry-After"))
}

func TestUpdateFlight_DuringARun(t *testing.T) {
	for kind, create := range flightKinds() {
		t.Run(kind, func(t *testing.T) {
			e := newJobsEnv(t, func(c *briefing.JobConfig) { c.Workers = 2 })
			startJobs(t, e.worker)
			send := e.signIn(e.ctx, t, "during")
			regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
			flight := create(t, e, send, regID)
			eventually(t, func(t testingT) bool {
				return briefingStatus(e.ctx, t, e.h, flight.Id).BriefingJob.State == api.BriefingJobStateRunning
			})

			changed := decodeFlight(t, send(http.MethodPatch, flightPath(flight.Id), editedETD))

			assert.NotEqual(t, flight.BriefingJob.Id, changed.BriefingJob.Id)
			assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM app.briefing_job
				WHERE id = $1 AND state = 'canceled' AND cancel_reason = 'superseded'`, flight.BriefingJob.Id))
			e.finishRun(t, flight.Id)
			after := sentFlight(t, send, flight.Id)
			assert.Equal(t, "2026-12-26T11:00:00Z", (*after.LatestSnapshot.FlightParams)["etd_utc"])
			assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM app.briefing_snapshot WHERE flight_id = $1`, flight.Id))
		})
	}
}

func TestUpdateFlight_RefreshAfterAnUnfinishedChange(t *testing.T) {
	for kind, create := range flightKinds() {
		t.Run(kind, func(t *testing.T) {
			e := newJobsEnv(t, func(c *briefing.JobConfig) { c.RefreshCooldown = time.Hour })
			startJobs(t, e.worker)
			send := e.signIn(e.ctx, t, "again")
			regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)
			flight := create(t, e, send, regID)
			path := flightPath(flight.Id)
			e.finishRun(t, flight.Id)

			changed := decodeFlight(t, send(http.MethodPatch, path, editedETD))
			e.cancelJob(t, flight.Id, changed.BriefingJob.Id)
			requireNoBriefing(t, e, send, flight.Id, api.BriefingJobStateCanceled)

			w := send(http.MethodPost, path+"/refresh", "")
			require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
			e.exec(t, `UPDATE app.briefing_job SET state = 'failed', error_code = 'internal_error', claimed_by = NULL,
				lease_until = NULL, finished_at = now(), retain_until = now() WHERE flight_id = $1 AND state IN ('queued', 'running')`,
				flight.Id)
			requireNoBriefing(t, e, send, flight.Id, api.BriefingJobStateFailed)
			assert.Equal(t, http.StatusAccepted, send(http.MethodPost, path+"/refresh", "").Code)
		})
	}
}

// each round sends a change and a second request at the same time, while the worker ends runs of the flight.
func TestUpdateFlight_AtTheSameTime(t *testing.T) {
	const rounds = 8
	others := map[string]struct {
		send func(send sender, flight api.FlightDetail, refreshed api.BriefingJob) *httptest.ResponseRecorder
		want []int
	}{
		"refresh": {
			func(send sender, f api.FlightDetail, _ api.BriefingJob) *httptest.ResponseRecorder {
				return send(http.MethodPost, flightPath(f.Id)+"/refresh", "")
			},
			// the cooldown is off, so a refresh gets the run of the change or queues one
			[]int{http.StatusAccepted},
		},
		"cancel": {
			func(send sender, f api.FlightDetail, job api.BriefingJob) *httptest.ResponseRecorder {
				return send(http.MethodPost, flightPath(f.Id)+"/briefing-jobs/"+job.Id.String()+"/cancel", "")
			},
			[]int{http.StatusOK},
		},
		"mark": {
			func(send sender, f api.FlightDetail, _ api.BriefingJob) *httptest.ResponseRecorder {
				return send(http.MethodPost, flightPath(f.Id)+"/mark", `{}`)
			},
			[]int{http.StatusOK, http.StatusConflict},
		},
		"mark of the earlier briefing": {
			func(send sender, f api.FlightDetail, _ api.BriefingJob) *httptest.ResponseRecorder {
				return send(
					http.MethodPost,
					flightPath(f.Id)+"/mark",
					body(`{"snapshot_id": "ID"}`, f.LatestSnapshot.Id),
				)
			},
			[]int{http.StatusOK, http.StatusConflict, http.StatusNotFound},
		},
		"deletion": {
			func(send sender, f api.FlightDetail, _ api.BriefingJob) *httptest.ResponseRecorder {
				return send(http.MethodDelete, flightPath(f.Id), "")
			},
			[]int{http.StatusNoContent},
		},
		"another change": {
			func(send sender, f api.FlightDetail, _ api.BriefingJob) *httptest.ResponseRecorder {
				return send(http.MethodPatch, flightPath(f.Id), `{"etd_utc": "2026-12-26T12:00:00Z"}`)
			},
			[]int{http.StatusOK},
		},
	}
	for kind, create := range flightKinds() {
		for name, other := range others {
			t.Run(kind+" and "+name, func(t *testing.T) {
				logs := &logBuffer{}
				e := newLoggedJobsEnv(t, func(c *briefing.JobConfig) {
					c.Workers, c.RefreshCooldown, c.MaxQueuedPerUser = 4, 0, 1000
					c.MaxQueued = 1000
				}, logging.New(logs))
				e.run(t)
				send := e.signIn(e.ctx, t, "concurrent")
				regID := e.routeAircraft(t, "ZZT", "ZZ-TST1", true, true)

				for range rounds {
					flight := create(t, e, send, regID)
					awaitRun(e.ctx, t, e.h, flight.Id)
					flight = sentFlight(t, send, flight.Id)
					w := send(http.MethodPost, flightPath(flight.Id)+"/refresh", "")
					require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
					var refreshed api.BriefingRunAccepted
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refreshed))

					var edit, second *httptest.ResponseRecorder
					var group sync.WaitGroup
					group.Go(func() { edit = send(http.MethodPatch, flightPath(flight.Id), editedETD) })
					group.Go(func() { second = other.send(send, flight, *refreshed.Flight.BriefingJob) })
					group.Wait()

					assert.Contains(t, other.want, second.Code, second.Body.String())
					if name == "deletion" {
						assert.Contains(t, []int{http.StatusOK, http.StatusNotFound}, edit.Code, edit.Body.String())
						assert.Zero(t, e.count(t, `SELECT count(*) FROM app.briefing_job WHERE flight_id = $1`,
							flight.Id))
						continue
					}
					require.Equal(t, http.StatusOK, edit.Code, edit.Body.String())
					awaitRun(e.ctx, t, e.h, flight.Id)
					assertOneState(t, e, flight.Id)
				}
				assert.NotContains(t, logs.String(), "deadlock")
				assert.NotContains(t, logs.String(), `"level":"ERROR"`)
			})
		}
	}
}

// assertOneState requires that no visible snapshot or mark belongs to other values than those of the flight.
func assertOneState(t *testing.T, e jobsEnv, id uuid.UUID) {
	t.Helper()

	assert.Zero(t, e.count(t, `SELECT count(*) FROM app.briefing_snapshot s JOIN app.flight f ON f.id = s.flight_id
		WHERE f.id = $1 AND s.version_no > COALESCE(f.version_floor, 0)
		AND (s.flight_params->>'etd_utc')::timestamptz <> f.etd_utc`, id), "snapshot of other values")
	assert.Zero(t, e.count(t, `SELECT count(*) FROM app.flight f
		JOIN app.briefing_snapshot s ON s.id = f.briefed_snapshot_id
		WHERE f.id = $1 AND s.version_no <= f.version_floor`, id), "mark on a hidden snapshot")
	assert.Zero(t, e.count(t, `SELECT count(*) FROM app.briefing_job
		WHERE flight_id = $1 AND state IN ('queued', 'running')`, id), "active run")
}
