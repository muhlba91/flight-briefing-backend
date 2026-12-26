package briefing_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func response(status int, body io.Reader) roundTripFunc {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(body), Request: r}, nil
	}
}

// fetchedReport is the report of one kind which the weather client makes of an answer.
func fetchedReport(t *testing.T, now time.Time, kind string, transport roundTripFunc) briefing.StationReportInput {
	t.Helper()
	client := weather.NewAWCClient(weather.AWCConfig{
		BaseURL:      "https://awc.example.test",
		HTTPClient:   &http.Client{Transport: transport},
		Now:          func() time.Time { return now },
		RetryBackoff: time.Nanosecond,
	}, nil)
	station := validityStation("LZA1")
	station.Reports = []string{kind}
	reports := briefing.FetchAndParseStationsForTest(
		context.Background(),
		briefing.NewService(nil, loadTestRules(t), client, nil, "test", nil),
		[]weather.SelectedStation{{Station: station, Category: weather.StationCategoryOwn}},
		now,
	)
	require.Len(t, reports, 1)
	reports[0].Selected.Station.Reports = []string{"metar", "taf"}
	return reports[0]
}

func TestEvaluate_InvalidCharactersPreventGreen(t *testing.T) {
	t.Parallel()

	const taf = "TAF LZA1 260500Z 2606/2706 31006KT CAVOK"
	now := utcTime(2026, time.December, 26, 9, 15)
	reference := validityStation("LZB1")
	nearby := makeStationReport(t, reference, weather.StationCategoryReference, 10, 90, 0, now, "",
		"TAF LZB1 260500Z 2606/2706 31006KT CAVOK")

	for name, tc := range map[string]struct {
		kind   string
		status int
		text   string
		lead   time.Duration
		rating string
	}{
		"METAR with a NUL byte":      {"metar", http.StatusOK, "METAR LZA1\x00", 150 * time.Minute, briefing.RatingPurple},
		"METAR with invalid UTF-8":   {"metar", http.StatusOK, "METAR LZA1\xff", 150 * time.Minute, briefing.RatingPurple},
		"METAR which does not count": {"metar", http.StatusOK, "METAR LZA1\x00", 5 * time.Hour, briefing.RatingGreen},
		"no METAR":                   {"metar", http.StatusNoContent, "", 150 * time.Minute, briefing.RatingGreen},
		"TAF with a NUL byte":        {"taf", http.StatusOK, "TAF LZA1\x00", 5 * time.Hour, briefing.RatingPurple},
		"TAF with invalid UTF-8":     {"taf", http.StatusOK, "TAF LZA1\xff", 5 * time.Hour, briefing.RatingPurple},
		"no TAF":                     {"taf", http.StatusNoContent, "", 5 * time.Hour, briefing.RatingGreen},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rep := fetchedReport(t, now, tc.kind, response(tc.status, strings.NewReader(tc.text)))
			if tc.kind == "metar" {
				own := ownReport(t, now, "", taf)
				rep.Taf, rep.TafRaw, rep.TafFetched, rep.TafFetchedAt = own.Taf, own.TafRaw, true, now
			}
			res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(tc.lead), rep, nearby)

			assertWeatherChecks(t, res, tc.rating)
		})
	}
}
