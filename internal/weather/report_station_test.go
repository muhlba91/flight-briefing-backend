package weather_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// fetchAnswer fetches the answer of the service as a report of LZA1.
func fetchAnswer(t *testing.T, kind, answer string) (weather.FetchResult, error) {
	t.Helper()
	client := weather.NewAWCClient(weather.AWCConfig{
		BaseURL: "https://awc.example.test",
		HTTPClient: newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(answer))
		}), 5*time.Second),
	}, nil)
	if kind == weather.FetchKindTaf {
		return client.FetchTaf(context.Background(), "LZA1")
	}
	return client.FetchMetar(context.Background(), "LZA1")
}

func TestAWCClient_TafReportsOfAnAnswer(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 9, 15, 0, 0, time.UTC)
	const (
		storm  = "TAF LZA1 260800Z 2609/2712 31006KT 9999 +TSRA BKN030CB"
		broken = "TAF 260800Z 31006KT"
	)
	read := func(t *testing.T, answer string) *weather.Taf {
		t.Helper()
		res, err := fetchAnswer(t, weather.FetchKindTaf, answer)
		require.NoError(t, err)
		taf, err := weather.SelectLatestTaf(res.RawText, now)
		require.NoError(t, err)
		return taf
	}

	t.Run("a report without a readable station stays", func(t *testing.T) {
		t.Parallel()
		for _, answer := range []string{storm + "\n" + broken, broken + "\n" + storm} {
			taf := read(t, answer)
			assert.Contains(t, taf.RawText, "+TSRA")
			assert.Equal(t, []string{broken}, taf.SkippedUnparseableLines)
		}
	})

	t.Run("a report of another station is dropped", func(t *testing.T) {
		t.Parallel()
		const foreign = "TAF LZZ9 260800Z 2609/2712 31006KT CAVOK"
		// only the "=" of the dropped report tells the last line apart from the first one
		const rest = "31006KT CAVOK"
		res, err := fetchAnswer(t, weather.FetchKindTaf, storm+"\n"+foreign+"=\n"+rest)
		require.NoError(t, err)
		assert.NotContains(t, res.RawText, "LZZ9")
		taf, err := weather.SelectLatestTaf(res.RawText, now)
		require.NoError(t, err)
		assert.Equal(t, []string{rest}, taf.SkippedUnparseableLines)
		assert.Empty(t, taf.UnrecognizedTokens)
	})

	t.Run("an unindented continuation line belongs to its report", func(t *testing.T) {
		t.Parallel()
		for _, line := range []string{"TSRA BKN030CB", "SHRA SCT030CB", "BKN030CB"} {
			taf := read(t, "TAF LZA1 260800Z 2609/2712 31006KT CAVOK TEMPO 2613/2616 9999\n"+line+"=")
			assert.Contains(t, taf.RawText, line)
			assert.Empty(t, taf.SkippedUnparseableLines, line)
		}
	})

	t.Run("a mistyped change group is no report of another station", func(t *testing.T) {
		t.Parallel()
		for _, group := range []string{"TEMP", "BECM", "TMPO", "BCMG"} {
			line := group + " 2613/2616 3000 +TSRA BKN020CB"
			taf := read(t, "TAF LZA1 260800Z 2609/2712 31006KT CAVOK\n"+line)
			assert.Contains(t, taf.RawText, line)
			assert.True(t, len(taf.UnrecognizedTokens) > 0 || taf.HasCorruptGroup, group)
		}
	})

	t.Run("an indented report starts its own", func(t *testing.T) {
		t.Parallel()
		const fair = "TAF LZA1 260500Z 2606/2712 31006KT CAVOK"
		const foreign = "TAF LZZ9 260800Z 2609/2712 31006KT CAVOK"
		for name, answer := range map[string]string{
			"uniformly indented":     "  " + fair + "=\r\n  " + storm + "=\r\n",
			"after a terminator":     fair + "=\n  " + storm,
			"without a terminator":   fair + "\n  " + storm,
			"without a report kind":  fair + "\n\t" + strings.TrimPrefix(storm, "TAF "),
			"after a foreign report": foreign + "\n  " + storm,
			"after a foreign one, =": foreign + "=\n  " + storm,
		} {
			taf := read(t, answer)
			assert.Contains(t, taf.RawText, "+TSRA", name)
			assert.NotContains(t, taf.RawText, "CAVOK", name)
			assert.False(t, taf.HasCorruptGroup, name)
			assert.Empty(t, taf.SkippedUnparseableLines, name)
		}
		// the client trims the answer, so only a direct call has the first line indented as well
		taf, err := weather.SelectLatestTaf("  "+fair+"\n  "+storm, now)
		require.NoError(t, err)
		assert.Contains(t, taf.RawText, "+TSRA")
		assert.False(t, taf.HasCorruptGroup)
	})

	t.Run("indented change groups belong to their report", func(t *testing.T) {
		t.Parallel()
		taf := read(t, "TAF LZA1 260800Z 2609/2712 31006KT CAVOK\r\n  BECMG 2610/2612 9999 SCT030\r\n"+
			"    PROB30\r\n      TEMPO 2613/2616 TSRA BKN030CB=")
		assert.Equal(t, "TAF LZA1 260800Z 2609/2712 31006KT CAVOK BECMG 2610/2612 9999 SCT030 "+
			"PROB30 TEMPO 2613/2616 TSRA BKN030CB", taf.RawText)
		assert.Empty(t, taf.SkippedUnparseableLines)
		assert.Empty(t, taf.UnrecognizedTokens)
	})

	t.Run("healthy answers", func(t *testing.T) {
		t.Parallel()
		for _, answer := range []string{
			"TAF LZA1 260800Z 2609/2712 31006KT CAVOK\n  TEMPO 2613/2616 TSRA BKN030CB=",
			"TAF LZA1 260800Z 2609/2712 31006KT CAVOK\nTEMPO 2613/2616 TSRA BKN030CB=",
			"TAF AMD LZA1 260800Z 2609/2712 31006KT CAVOK",
			"TAF COR LZA1 260800Z 2609/2712 31006KT CAVOK=",
			"TAF TAF LZA1 260800Z 2609/2712 31006KT CAVOK",
			"LZA1 260800Z 2609/2712 31006KT CAVOK",
			"TAF LZA1 260800Z NIL=",
			"TAF LZA1 NIL",
		} {
			taf := read(t, answer)
			assert.Equal(t, "LZA1", taf.StationICAO, answer)
			assert.Empty(t, taf.SkippedUnparseableLines, answer)
			assert.Empty(t, taf.UnrecognizedTokens, answer)
		}
	})

	t.Run("without a report of the station", func(t *testing.T) {
		t.Parallel()
		for _, answer := range []string{
			"TAF LZZ9 260800Z 2609/2712 31006KT CAVOK", "TAF LZZ9 NIL", "LZZ9 CNL", broken, "<html>",
		} {
			_, err := fetchAnswer(t, weather.FetchKindTaf, answer)
			require.ErrorIs(t, err, weather.ErrStationMismatch, answer)
		}
	})
}

func TestAWCClient_MetarContinuationLineIsNotDropped(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 9, 15, 0, 0, time.UTC)
	const metar = "METAR LZA1 260850Z 31006KT CAVOK 10/02 Q1013"
	for _, line := range []string{"TSRA BKN003CB", "SHRA"} {
		res, err := fetchAnswer(t, weather.FetchKindMetar, metar+"\n  "+line+"\nLZZ9 260850Z 31006KT CAVOK\n")
		require.NoError(t, err)
		assert.NotContains(t, res.RawText, "LZZ9")
		latest, err := weather.SelectLatestMetar(res.RawText, now)
		require.NoError(t, err)
		assert.Equal(t, []string{line}, latest.SkippedUnparseableLines)
	}
}
