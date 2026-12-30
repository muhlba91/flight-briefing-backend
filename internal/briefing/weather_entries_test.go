package briefing_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func response(status int, body io.Reader) roundTripFunc {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(body), Request: r}, nil
	}
}

func notCheckedOf(res briefing.EvalResult, subject string) []string {
	var listed []string
	for _, item := range res.NotChecked {
		if strings.Contains(item.Item, "LZA1 "+subject) {
			listed = append(listed, item.Item)
		}
	}
	return listed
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
		nil,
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

func TestEvaluate_FetchFailureNamesTheCause(t *testing.T) {
	t.Parallel()

	const (
		serverError = "LZA1 METAR (could not be checked: the weather service had an error, refresh in a minute)"
		unreachable = "LZA1 METAR (could not be checked: the weather service could not be reached, refresh in a minute)"
		timeout     = "LZA1 METAR (could not be checked: no answer in time, refresh in a minute)"
		unusable    = "LZA1 METAR (could not be checked: the weather service gave no usable answer, " +
			"use the official briefing)"
		invalid = "LZA1 METAR (received with invalid characters, use the official briefing)"
		missing = "LZA1 METAR"
	)
	broken := errors.New("connection reset")

	for name, tc := range map[string]struct {
		transport roundTripFunc
		want      string
	}{
		"HTTP 500": {response(http.StatusInternalServerError, strings.NewReader("")), serverError},
		"HTTP 503": {response(http.StatusServiceUnavailable, strings.NewReader("")), serverError},
		"network":  {func(*http.Request) (*http.Response, error) { return nil, broken }, unreachable},
		"timeout": {
			func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded },
			timeout,
		},
		"broken body": {response(http.StatusOK, iotest.ErrReader(broken)), unreachable},
		"HTTP 400":    {response(http.StatusBadRequest, strings.NewReader("")), unusable},
		"HTTP 404":    {response(http.StatusNotFound, strings.NewReader("")), unusable},
		"redirect":    {response(http.StatusFound, strings.NewReader("")), unusable},
		"HTTP 202":    {response(http.StatusAccepted, strings.NewReader("")), unusable},
		"web page":    {response(http.StatusOK, strings.NewReader("<html></html>")), unusable},
		"too large": {
			response(http.StatusOK, strings.NewReader(strings.Repeat("A", weather.MaxAWCResponseBytes+1))),
			unusable,
		},
		"invalid text": {response(http.StatusOK, strings.NewReader("METAR LZA1\x00")), invalid},
		"HTTP 204":     {response(http.StatusNoContent, strings.NewReader("")), missing},
		"empty answer": {response(http.StatusOK, strings.NewReader("\n")), missing},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			now := utcTime(2026, time.December, 26, 9, 15)
			rep := fetchedReport(t, now, "metar", tc.transport)
			taf := ownReport(t, now, "", "TAF LZA1 260500Z 2606/2706 31006KT CAVOK")
			rep.Taf, rep.TafRaw, rep.TafFetched, rep.TafFetchedAt = taf.Taf, taf.TafRaw, true, now
			res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(time.Hour), rep)

			assert.Equal(t, []string{tc.want}, notCheckedOf(res, "METAR"))
		})
	}
}

func TestEvaluate_UnreadableReportsAreListedAsReceived(t *testing.T) {
	t.Parallel()

	const (
		received  = "LZA1 METAR (received, but unreadable)"
		prefix    = "LZA1 METAR unreadable report: "
		line      = "METAR LZA1 2609OOZ 31030G45KT 0500 +TSRA"
		readable  = "METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022"
		fromLater = "METAR LZA1 261100Z 31006KT CAVOK 04/M02 Q1022"
	)
	long := line + strings.Repeat(" BKN003", 30)
	numbered := make([]string, 0, 5)
	listed := make([]string, 0, 5)
	for i := range 5 {
		numbered = append(numbered, line+" "+strconv.Itoa(i))
	}
	for _, l := range numbered[:3] {
		listed = append(listed, prefix+l)
	}

	for name, tc := range map[string]struct {
		lines string
		want  []string
	}{
		"only line":          {line, []string{received, prefix + line}},
		"next to a readable": {readable + "\n" + line, []string{prefix + line}},
		"long line":          {long, []string{received, prefix + long[:200] + "..."}},
		"more than the limit": {
			strings.Join(numbered, "\n"),
			append(append([]string{received}, listed...), "LZA1 METAR: 2 further report lines which cannot be read"),
		},
		"next to a line from the future": {
			fromLater + "\n" + line,
			[]string{
				"LZA1 METAR report line with an issue time in the future: " + fromLater,
				prefix + line,
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			now := utcTime(2026, time.December, 26, 9, 15)
			rep := ownReport(t, now, "", "TAF LZA1 260500Z 2606/2706 31006KT CAVOK")
			rep.MetarFetched, rep.MetarFetchedAt, rep.MetarRaw = true, now, tc.lines
			rep.Metar, rep.MetarParseErr = weather.SelectLatestMetar(tc.lines, now)
			res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(time.Hour), rep)

			assert.Equal(t, tc.want, notCheckedOf(res, "METAR"))
			for _, item := range res.NotChecked {
				if strings.Contains(item.Item, "LZA1 METAR") {
					assert.Equal(t, briefing.ReasonMissing, item.Reason, item.Item)
				}
			}
			assert.Equal(t, []string{briefing.InputStatusFailed}, missingStatus(res, "LZA1", "metar"))
		})
	}
}

func TestEvaluate_UnreadableTafIsListedAsReceived(t *testing.T) {
	t.Parallel()

	const report = "TAF LZA1 260800Z XXXX +TSRA"
	now := utcTime(2026, time.December, 26, 9, 15)
	res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(time.Hour), tafReport(now, report))

	assert.Equal(t, []string{
		"LZA1 TAF (received, but unreadable)",
		"LZA1 TAF unreadable report: " + report,
	}, notCheckedOf(res, "TAF"))
	assert.Equal(t, []string{briefing.InputStatusFailed}, missingStatus(res, "LZA1", "taf"))
}
