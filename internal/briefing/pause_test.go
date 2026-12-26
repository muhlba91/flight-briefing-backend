package briefing_test

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// pauseInput is a route whose aerodromes each have their own and a reference station.
func pauseInput(t *testing.T, wind string) briefing.EvalInput {
	t.Helper()
	in := routeInput(t, wind, wind, wind)
	for i, icao := range []string{"LZA1", "LZA2", "LZA3"} {
		in.Aerodromes[i].Stations = append(in.Aerodromes[i].Stations, makeStationReport(t,
			weather.Station{ICAO: icao, ElevationFt: 1000, Reports: []string{"metar", "taf"}},
			weather.StationCategoryReference, 10, 90, 0, routeNow(),
			"METAR "+icao+" 260900Z "+windGreen+" CAVOK 04/M02 Q1022",
			"TAF "+icao+" 260800Z 2609/2618 "+windGreen+" CAVOK"))
	}
	return in
}

// failReports replaces the reports which the bits of mask select, one bit per station and kind, with fetchErr.
func failReports(in briefing.EvalInput, mask int, fetchErr error) briefing.EvalInput {
	bit := 0
	in.Aerodromes = slices.Clone(in.Aerodromes)
	for i := range in.Aerodromes {
		stations := slices.Clone(in.Aerodromes[i].Stations)
		for j := range stations {
			if mask&(1<<bit) != 0 {
				stations[j].Metar, stations[j].MetarRaw, stations[j].MetarFetchErr = nil, "", fetchErr
			}
			bit++
			if mask&(1<<bit) != 0 {
				stations[j].Taf, stations[j].TafRaw, stations[j].TafFetchErr = nil, "", fetchErr
			}
			bit++
		}
		in.Aerodromes[i].Stations = stations
	}
	return in
}

func ratingsOf(res briefing.EvalResult) []string {
	ratings := []string{ratingText(res.Overall)}
	for _, f := range res.Findings {
		rating := ""
		if f.Rating != nil {
			rating = *f.Rating
		}
		ratings = append(ratings, f.Subject+" "+f.Reason+" "+rating)
	}
	return ratings
}

func TestEvaluate_PauseRatesAsAnyMissingReport(t *testing.T) {
	t.Parallel()

	const reports = 12
	paused := fmt.Errorf("%w for metar LZX1", weather.ErrRequestsPaused)
	// no report, each single one, all of one aerodrome, all own, all reference, all
	masks := []int{0, 0x00f, 0x0f0, 0xf00, 0x333, 0xccc, 0xfff}
	for bit := range reports {
		masks = append(masks, 1<<bit)
	}

	for _, wind := range []string{windGreen, windRed} {
		in := pauseInput(t, wind)
		for _, mask := range masks {
			t.Run(fmt.Sprintf("%s %03x", wind, mask), func(t *testing.T) {
				t.Parallel()
				got, err := evaluateChecked(t, failReports(in, mask, paused))
				require.NoError(t, err)
				other, err := evaluateChecked(t, failReports(in, mask, errors.New("status 500")))
				require.NoError(t, err)

				assert.Equal(t, ratingsOf(other), ratingsOf(got))
				assert.Equal(t, other.InputsStatus.MissingInputs, got.InputsStatus.MissingInputs)
			})
		}
	}

	t.Run("each report is listed with the reason and when to refresh", func(t *testing.T) {
		t.Parallel()
		res, err := evaluateChecked(t, failReports(pauseInput(t, windGreen), 0xfff, paused))

		require.NoError(t, err)
		assert.Equal(t, briefing.RatingUnknown, res.Overall.Rating)
		for _, station := range []string{"LZX1", "LZX2", "LZX3", "LZA1", "LZA2", "LZA3"} {
			for _, kind := range []string{"METAR", "TAF"} {
				assert.True(t, hasNotCheckedEntry(res.NotChecked, briefing.ReasonMissing, station+" "+kind+
					" (could not be checked: the weather service asked to wait, refresh in a minute)"), station+kind)
			}
		}
		// a time is only given for a report which is not issued yet
		for _, item := range res.InputsStatus.MissingInputs {
			assert.Nil(t, item.ExpectedAt, item.Subject)
		}
		for _, item := range res.NotChecked {
			assert.Nil(t, item.ResolvesAt, item.Item)
		}
	})
}

func TestJobWorker_PausedWeatherRequests(t *testing.T) {
	env := newJobEnv(t)
	var sent atomic.Int32
	client := weather.NewAWCClient(weather.AWCConfig{
		HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			sent.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Retry-After": []string{"60"}},
				Body:       http.NoBody,
				Request:    req,
			}, nil
		})},
		// the clock stands still, so that a briefing which waits for the end of the pause never finishes
		Now:            env.clock.Now,
		MaxConcurrency: 1,
	}, nil)
	env.service = briefing.NewService(
		env.app, loadTestRules(t), client, nil, "test", nil,
	).WithClock(env.clock.Now)
	worker := env.start(t, idleConfig())
	first := env.flight(t, "LZZ1", nil)
	second := env.flight(t, "LZZ2", nil)

	for _, tc := range []struct {
		flightID uuid.UUID
		station  string
	}{{first, "LZZ1"}, {second, "LZZ2"}} {
		created := env.enqueue(t, worker, tc.flightID)
		env.awaitState(t, created.ID, briefing.JobStateSucceeded)

		snapshot := env.latest(t, tc.flightID)
		assert.Contains(t, notCheckedItems(snapshot), tc.station+
			" METAR (could not be checked: the weather service asked to wait, refresh in a minute)")
		assert.Equal(t, briefing.RatingUnknown, snapshot.AutoDirection.Rating)
	}
	assert.Equal(t, int32(1), sent.Load())
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
