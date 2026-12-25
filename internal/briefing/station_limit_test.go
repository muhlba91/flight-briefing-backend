package briefing_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// evaluateOverLimit rates the same aerodrome once per element of overLimit, which holds its stations over the limit.
func evaluateOverLimit(
	t *testing.T,
	report briefing.StationReportInput,
	overLimit ...[]weather.Station,
) briefing.EvalResult {
	t.Helper()

	etd := utcTime(2026, time.December, 26, 10, 0)
	aerodromes := make([]briefing.AerodromeEvalInput, len(overLimit))
	for i, stations := range overLimit {
		aerodromes[i] = briefing.AerodromeEvalInput{
			Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
			TargetTime: etd, WindowStart: etd.Add(-15 * time.Minute), WindowEnd: etd.Add(time.Hour),
			CoreStart: etd.Add(-15 * time.Minute), CoreEnd: etd.Add(time.Hour),
			StationsOverLimit: stations,
			Stations:          []briefing.StationReportInput{report},
		}
	}
	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC: etd.Add(-45 * time.Minute), FlightKind: briefing.FlightKindQuickCheck, ETD: etd,
		ETDBeforeMin: 15, ETDAfterMin: 60, TimeDisplay: "utc",
		Seed: validSeed(), Minima: defaultMinima(), Aircraft: confirmedAircraft(17),
		Aerodromes:   aerodromes,
		StationLimit: 7,
		Rules:        loadTestRules(t),
	})
	require.NoError(t, err)
	return res
}

func TestEvaluate_StationsOverLimit(t *testing.T) {
	t.Parallel()

	const (
		metar = "METAR LZA1 260900Z 31005KT CAVOK 04/M02 Q1022"
		taf   = "TAF LZA1 260800Z 2609/2618 31005KT CAVOK"
	)
	now := utcTime(2026, time.December, 26, 9, 15)
	own := func(metarRaw, tafRaw string, reports ...string) briefing.StationReportInput {
		station := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: reports}
		return makeStationReport(t, station, weather.StationCategoryOwn, 0, 0, 0, now, metarRaw, tafRaw)
	}
	left := []weather.Station{{ICAO: "LZA2", Reports: []string{"metar", "taf"}}}

	t.Run("listed without a change of the rating", func(t *testing.T) {
		t.Parallel()
		report := own(metar, taf, "metar", "taf")

		without := evaluateOverLimit(t, report, nil)
		with := evaluateOverLimit(t, report, left)

		assert.True(t, hasNotCheckedEntry(
			with.NotChecked, briefing.ReasonMissing, "station LZA2 not fetched: a briefing uses at most 7 stations",
		))
		assert.Len(t, with.NotChecked, len(without.NotChecked)+1)
		assert.Equal(t, briefing.RatingGreen, without.AutoDirection.Rating)
		assert.Equal(t, without.AutoDirection, with.AutoDirection)
		assert.Contains(t, without.InputsStatus.Summary, "All active weather inputs current")
		assert.Contains(t, with.InputsStatus.Summary, "LZA2 METAR missing; LZA2 TAF missing")
	})

	t.Run("listed once for aerodromes which share it", func(t *testing.T) {
		t.Parallel()

		res := evaluateOverLimit(t, own(metar, taf, "metar", "taf"), left, left)

		assert.Len(t, res.InputsStatus.MissingInputs, 2)
		assert.Equal(t, 1, strings.Count(res.InputsStatus.Summary, "LZA2 METAR missing"))
	})

	for name, report := range map[string]briefing.StationReportInput{
		"no green without the only TAF":   own(metar, "", "metar"),
		"no green without the only METAR": own("", taf, "taf"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateOverLimit(t, report, left)

			assert.Equal(t, briefing.RatingPurple, res.AutoDirection.Rating)
			require.NotNil(t, res.AutoDirection.SubType)
			assert.Equal(t, briefing.SubTypeIncomplete, *res.AutoDirection.SubType)
		})
	}
}

type stationRecorder struct {
	briefing.WeatherFetcher

	mu    sync.Mutex
	asked []string
}

func (r *stationRecorder) FetchBatch(
	ctx context.Context,
	reqs []weather.FetchRequest,
) ([]weather.FetchResult, []error) {
	r.mu.Lock()
	for _, req := range reqs {
		r.asked = append(r.asked, req.StationICAO)
	}
	r.mu.Unlock()
	return r.WeatherFetcher.FetchBatch(ctx, reqs)
}

func (r *stationRecorder) stations() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Compact(slices.Sorted(slices.Values(r.asked)))
}

func TestJobWorker_StationWithoutAnswerInTime(t *testing.T) {
	env := newJobEnv(t)
	env.fetcher.setHook(func(context.Context) error { return context.DeadlineExceeded })
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)

	created := env.enqueue(t, worker, flightID)
	env.awaitState(t, created.ID, briefing.JobStateSucceeded)

	assert.Contains(t, notCheckedItems(env.latest(t, flightID)),
		"LZZ1 METAR (could not be checked: no answer in time, refresh in a minute)")
}

func TestJobWorker_StationLimit(t *testing.T) {
	env := newJobEnv(t)
	upstream := &stationRecorder{WeatherFetcher: env.fetcher}
	env.service = briefing.NewService(
		env.app, loadTestRules(t), upstream, nil, "test", logging.New(env.logs),
	).WithClock(env.clock.Now).WithMaxStations(1)
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)

	created := env.enqueue(t, worker, flightID)
	job := env.awaitState(t, created.ID, briefing.JobStateSucceeded)

	// the reload before the snapshot comes to the same selection, so the first attempt writes it
	assert.Equal(t, int32(1), job.Attempt)
	assert.Equal(t, []string{"LZZ1"}, upstream.stations())
	progress := env.progress(t, job.ID)
	require.Len(t, progress.Stations, 1)
	assert.Equal(t, "LZZ1", progress.Stations[0].ICAO)
	snapshot := env.latest(t, flightID)
	assert.Contains(t, notCheckedItems(snapshot), "not fetched: a briefing uses at most 1 stations")
}

func TestJobWorker_ChangeOfAStationOverTheLimit(t *testing.T) {
	env := newJobEnv(t)
	env.service = env.service.WithMaxStations(1)
	for _, station := range []string{"LZZ1", "LZZ8"} {
		env.exec(t, `INSERT INTO app.station_pin (id, user_id, aerodrome_icao, station_icao, role)
			VALUES ($1, $2, 'LZZ1', $3, 'reference')`, uuid.Must(uuid.NewV7()), env.userID, station)
	}
	held := env.fetcher.holdFirst()
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)
	created := env.enqueue(t, worker, flightID)
	await(t, held.entered)

	env.exec(t, `DELETE FROM app.station_pin WHERE user_id = $1 AND station_icao = 'LZZ8'`, env.userID)
	close(held.open)

	// the kept station is the same, but the snapshot would list a station which is no longer pinned
	assert.Equal(t, int32(2), env.awaitState(t, created.ID, briefing.JobStateSucceeded).Attempt)
	assert.NotContains(t, notCheckedItems(env.latest(t, flightID)), "LZZ8")
}

func TestJobWorker_StationWithoutRequestTurn(t *testing.T) {
	env := newJobEnv(t)
	client := weather.NewAWCClient(weather.AWCConfig{
		HTTPClient: &http.Client{Transport: upstreamFunc(func(req *http.Request) string {
			return "METAR " + req.URL.Query().Get("ids") + " 260900Z 27006KT 9999 FEW045 04/M02 Q1022"
		})},
		Now:               env.clock.Now,
		RequestsPerMinute: 1,
		RequestBurst:      1,
	}, nil)
	// takes the only token, so that no station of the job gets one before the fetch deadline
	_, errs := client.FetchBatch(context.Background(), []weather.FetchRequest{
		{StationICAO: "LZA1", Kind: weather.FetchKindMetar},
	})
	require.NoError(t, errors.Join(errs...))
	env.service = briefing.NewService(
		env.app, loadTestRules(t), client, nil, "test", logging.New(env.logs),
	).WithClock(env.clock.Now)
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)

	created := env.enqueue(t, worker, flightID)
	job := env.awaitState(t, created.ID, briefing.JobStateSucceeded)

	progress := env.progress(t, job.ID)
	require.NotEmpty(t, progress.Stations)
	for _, station := range progress.Stations {
		assert.Equal(t, briefing.StationStatusFailed, station.Status, station.ICAO)
	}
	snapshot := env.latest(t, flightID)
	assert.Contains(
		t,
		notCheckedItems(snapshot),
		"LZZ1 METAR (could not be checked: too many weather requests right now, refresh in a minute)",
	)
	assert.Equal(t, briefing.RatingUnknown, snapshot.AutoDirection.Rating)
	assert.Contains(t, env.logs.String(), weather.ErrRequestWait.Error())
}
