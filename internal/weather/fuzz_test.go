package weather_test

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func FuzzParseMetar(f *testing.F) {
	f.Add("METAR LZA1 191300Z 16015G25KT 9999 FEW040 13/08 Q////=", "XYZZY")
	f.Add("SPECI LZA5 161200Z 27010MPS 4000 1800NE R26/1100U FG BKN001 02/02 A3012 NOSIG", "///35G48KT")
	f.Add("METAR LZA4 161520Z NIL", "CAVOK")
	f.Add("METAR LZA9 161520Z 18008KT 9999 XYZZY FEW040 05/01 Q1024 RMK AO2", "240//G48KT")
	f.Add("METAR LZA7 161200Z AUTO ///// //// // BKN/// ///// Q////", "///025CB")

	anchor := time.Date(2026, 12, 19, 13, 15, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, raw, midToken string) {
		assertMetarFuzzInvariants(t, raw, anchor)

		// fuzz inserting arbitrary token into the middle of a valid METAR between wind, vis, clouds, temp, QNH
		baseParts := []string{"METAR", "LZA1", "191300Z", "16015G25KT", "4000", "BR", "BKN012", "13/08", "Q1015"}
		for pos := 3; pos <= len(baseParts); pos++ {
			injected := insertTokenAt(baseParts, pos, midToken)
			midParsed, midErr := weather.ParseMetar(injected, anchor)
			if midErr == nil && midParsed == nil {
				t.Fatalf("nil metar with nil error for mid-injected input %q", injected)
			}
		}
	})
}

func FuzzParseTaf(f *testing.F) {
	f.Add("TAF LZA9 161415Z 1615/1721 13007KT 9999 FEW040\n  PROB30\n  TEMPO 1718/1721 0400 FG VV001", "CAVOK")
	f.Add("TAF LZA9 161115Z 1612/1712 18008KT 9999 FEW040 TEMP0 1614/1616 3000 BR", "FM181500")
	f.Add("TAF LZA9 161115Z 1612/1712 CNL", "27035G48KT")
	f.Add("TAF LZA9 311700Z 3118/0124 18005KT 9999 FEW040 TEMPO 0100/0104 3000 -SN", "///025CB")

	anchor := time.Date(2026, 12, 16, 15, 40, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, raw, midToken string) {
		assertTafFuzzInvariants(t, raw, anchor)

		// fuzz inserting arbitrary token into the middle of valid TAF reports between groups and elements
		baseParts := []string{
			"TAF", "LZA9", "161115Z", "1612/1712",
			"27008KT", "9999", "FEW040",
			"BECMG", "1614/1616", "27012KT", "4000", "BR", "BKN012",
			"TEMPO", "1618/1622", "0400", "FG", "VV001",
			"PROB30", "TEMPO", "1700/1704", "TSRA", "BKN025CB",
		}
		for pos := 4; pos <= len(baseParts); pos++ {
			injected := insertTokenAt(baseParts, pos, midToken)
			midParsed, midErr := weather.ParseTaf(injected, anchor)
			if midErr == nil && midParsed == nil {
				t.Fatalf("nil taf with nil error for mid-injected input %q", injected)
			}
		}
	})
}

func FuzzSelectLatestMetar(f *testing.F) {
	f.Add("METAR LZA1 161450Z 16015KT 9999 FEW040 13/08 Q1015\nMETAR LZA1 161420Z 18008KT CAVOK 12/07 Q1015=")
	f.Add("METAR LZA1 161550Z NIL\r\nSPECI COR LZA1 161520Z 27010MPS 4000 BKN001 02/02 A3012")
	f.Add("GARBAGE\n\nMETAR LZA1 991300Z 16015KT\nMETAR LZA1 171300Z 16015KT 9999\nMETAR LZA1 161350Z 16015KT 9999")

	anchor := time.Date(2026, 12, 16, 15, 40, 0, 0, time.UTC)
	newer := "METAR LZA1 161530Z 18008KT 9999 FEW040 05/01 Q1024"
	f.Fuzz(func(t *testing.T, raw string) {
		latest, err := weather.SelectLatestMetar(raw, anchor)
		if err != nil {
			require.Nil(t, latest)
		} else {
			require.NotNil(t, latest)
			assertEveryMetarLineAccounted(t, raw, anchor, latest)
		}

		// whatever else the answer holds, a newer report in it is never lost
		if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
			return
		}
		issued := time.Date(2026, 12, 16, 15, 30, 0, 0, time.UTC)
		for _, payload := range []string{newer + "\n" + raw, raw + "\n" + newer} {
			got, gotErr := weather.SelectLatestMetar(payload, anchor)
			require.NoError(t, gotErr)
			require.False(t, got.IssuedAtUTC.Before(issued), "an older report won in %q", payload)
		}
	})
}

// assertEveryMetarLineAccounted requires that each line is no newer than the latest report or listed as skipped.
func assertEveryMetarLineAccounted(t *testing.T, raw string, anchor time.Time, latest *weather.Metar) {
	t.Helper()

	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parsed, err := weather.ParseMetar(line, anchor)
		switch {
		case err != nil:
			require.Contains(t, latest.SkippedUnparseableLines, line)
		case parsed.IssuedAtUTC.After(anchor.Add(weather.MaxIssueLead)):
			require.Contains(t, latest.SkippedFutureLines, line)
		default:
			require.False(t, parsed.IssuedAtUTC.After(latest.IssuedAtUTC), "newer line %q lost", line)
		}
	}
}

func FuzzSelectLatestTaf(f *testing.F) {
	f.Add("TAF LZA9 161115Z 1612/1712 18008KT 9999 FEW040\n  TEMPO 1614/1616 3000 BR=")
	f.Add("TAF AMD LZA9 161415Z 1615/1712 13007KT CAVOK\nTAF LZA9 161715Z 1618/1718 NIL")
	f.Add("TAF LZA9 161115Z 1612/1712 CNL=\nGARBAGE=\nTAF LZA9 1612/1712 18008KT")

	anchor := time.Date(2026, 12, 16, 15, 40, 0, 0, time.UTC)
	newer := "TAF LZA9 161500Z 1615/1721 13007KT 9999 FEW040="
	f.Fuzz(func(t *testing.T, raw string) {
		latest, err := weather.SelectLatestTaf(raw, anchor)
		if err != nil {
			require.Nil(t, latest)
		} else {
			require.NotNil(t, latest)
		}

		// whatever else the answer holds, a newer report in it is never lost
		if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
			return
		}
		issued := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
		for _, payload := range []string{newer + "\n" + raw, raw + "\n" + newer} {
			got, gotErr := weather.SelectLatestTaf(payload, anchor)
			require.NoError(t, gotErr)
			require.False(t, got.IssuedAtUTC.Before(issued), "an older report won in %q", payload)
			require.False(
				t,
				got.IssuedAtUTC.After(anchor.Add(weather.MaxIssueLead)),
				"a future report won in %q",
				payload,
			)
		}
	})
}

func assertMetarFuzzInvariants(t *testing.T, raw string, anchor time.Time) {
	t.Helper()

	parsed, err := weather.ParseMetar(raw, anchor)
	if err != nil {
		return
	}
	if parsed == nil {
		t.Fatal("nil metar with nil error")
	}
	if parsed.IsNil || parsed.IsCanceled || strings.Contains(raw, "RMK") || len(strings.Fields(raw)) >= 400 {
		return
	}

	const sentinel = "ZZZUNK99"
	withSentinel := strings.TrimRight(strings.TrimSpace(raw), "=") + " " + sentinel
	parsedWithSentinel, sentinelErr := weather.ParseMetar(withSentinel, anchor)
	if sentinelErr != nil || parsedWithSentinel == nil {
		return
	}
	if !slices.Contains(parsedWithSentinel.UnrecognizedTokens, sentinel) {
		t.Fatalf("sentinel token %q silently dropped for input %q", sentinel, withSentinel)
	}
}

func assertTafFuzzInvariants(t *testing.T, raw string, anchor time.Time) {
	t.Helper()

	parsed, err := weather.ParseTaf(raw, anchor)
	if err != nil {
		return
	}
	if parsed == nil {
		t.Fatal("nil taf with nil error")
	}
	if parsed.IsNil || parsed.IsCanceled || len(strings.Fields(raw)) >= 400 {
		return
	}

	const sentinel = "ZZZUNK99"
	withSentinel := strings.TrimRight(strings.TrimSpace(raw), "=") + " " + sentinel
	parsedWithSentinel, sentinelErr := weather.ParseTaf(withSentinel, anchor)
	if sentinelErr != nil || parsedWithSentinel == nil {
		return
	}
	if !slices.Contains(parsedWithSentinel.UnrecognizedTokens, sentinel) {
		t.Fatalf("sentinel token %q silently dropped for taf %q", sentinel, withSentinel)
	}
}

func insertTokenAt(parts []string, pos int, tok string) string {
	out := make([]string, 0, len(parts)+1)
	out = append(out, parts[:pos]...)
	out = append(out, tok)
	out = append(out, parts[pos:]...)
	return strings.Join(out, " ")
}
