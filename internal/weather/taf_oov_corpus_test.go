package weather_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

type oovCorpusScenario struct {
	name    string
	anchor  time.Time
	raw     string
	windows []oovCorpusWindow
}

type oovCorpusWindow struct {
	label    string
	start    time.Time
	end      time.Time
	coreS    time.Time
	coreE    time.Time
	wantWind string
	wantCeil string
	wantVis  string
	wantTS   string
	wantFZ   string
}

func assertOovCorpusWindow(t *testing.T, taf *weather.Taf, th weather.TafThresholds, w oovCorpusWindow) {
	t.Helper()
	coreS, coreE := w.coreS, w.coreE
	if coreS.IsZero() {
		coreS, coreE = w.start, w.end
	}
	res, err := weather.EvaluateTafAt(weather.TafEvalInput{
		Taf:            taf,
		TargetTimeUTC:  w.start.Add(15 * time.Minute),
		WindowStartUTC: w.start,
		WindowEndUTC:   w.end,
		CoreStartUTC:   coreS,
		CoreEndUTC:     coreE,
		IsOwnStation:   true,
		Thresholds:     th,
	})
	require.NoError(t, err)
	if res.OutsideValidity {
		assert.NotEqual(t, weather.RatingGreen, res.Ceiling.Rating, "%s ceiling outside validity", w.label)
		assert.NotEqual(t, weather.RatingGreen, res.Visibility.Rating, "%s vis outside validity", w.label)
		assert.NotEqual(t, weather.RatingGreen, res.Thunderstorm.Rating, "%s TS outside validity", w.label)
		assert.NotEqual(t, weather.RatingGreen, res.FreezingPrecip.Rating, "%s FZ outside validity", w.label)
		assert.NotEqual(t, weather.RatingGreen, res.SurfaceWind.Rating, "%s wind outside validity", w.label)
		assert.NotEqual(t, weather.RatingGreen, res.GustSpread.Rating, "%s gust spread outside validity", w.label)
	}
	if w.wantWind != "" {
		assert.Equal(t, w.wantWind, res.SurfaceWind.Rating, "%s wind", w.label)
	}
	if w.wantCeil != "" {
		assert.Equal(t, w.wantCeil, res.Ceiling.Rating, "%s ceiling", w.label)
	}
	if w.wantVis != "" {
		assert.Equal(t, w.wantVis, res.Visibility.Rating, "%s vis", w.label)
	}
	if w.wantTS != "" {
		assert.Equal(t, w.wantTS, res.Thunderstorm.Rating, "%s TS", w.label)
	}
	if w.wantFZ != "" {
		assert.Equal(t, w.wantFZ, res.FreezingPrecip.Rating, "%s FZ", w.label)
	}
}

func TestCorpus_OutOfValidityTafTimelineInvariants(t *testing.T) {
	t.Parallel()

	th := thresholdsFromRules(loadTestRules(t))
	dec26 := func(h, m int) time.Time { return time.Date(2026, time.December, 26, h, m, 0, 0, time.UTC) }
	dec27 := func(h, m int) time.Time { return time.Date(2026, time.December, 27, h, m, 0, 0, time.UTC) }
	dec31 := func(h, m int) time.Time { return time.Date(2026, time.December, 31, h, m, 0, 0, time.UTC) }
	jan01 := func(h, m int) time.Time { return time.Date(2027, time.January, 1, h, m, 0, 0, time.UTC) }
	jan02 := func(h, m int) time.Time { return time.Date(2027, time.January, 2, h, m, 0, 0, time.UTC) }
	feb28 := func(h, m int) time.Time { return time.Date(2026, time.February, 28, h, m, 0, 0, time.UTC) }
	mar01 := func(h, m int) time.Time { return time.Date(2026, time.March, 1, h, m, 0, 0, time.UTC) }

	scenarios := []oovCorpusScenario{
		{
			name:   "FM261800 40kt -> improving BECMG 2619/2621 CAVOK",
			anchor: dec26(11, 15),
			raw:    "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT BECMG 2619/2621 18008KT CAVOK",
			windows: []oovCorpusWindow{
				{
					label: "during FM before BECMG", start: dec26(18, 15), end: dec26(18, 45),
					wantWind: weather.RatingRed, wantCeil: weather.RatingPurple, wantVis: weather.RatingPurple,
				},
				{
					label: "during BECMG transition", start: dec26(19, 30), end: dec26(20, 45),
					wantWind: weather.RatingRed, wantCeil: weather.RatingPurple, wantVis: weather.RatingPurple,
				},
				{
					label: "at exact BECMG end", start: dec26(21, 0), end: dec26(22, 15),
					wantWind: weather.RatingPurple, wantCeil: weather.RatingPurple, wantVis: weather.RatingPurple,
				},
				{
					label: "after BECMG end", start: dec26(21, 30), end: dec26(22, 45),
					wantWind: weather.RatingPurple, wantCeil: weather.RatingPurple, wantVis: weather.RatingPurple,
				},
			},
		},
		{
			name:   "FM261800 40kt -> BECMG 2619/2621 40kt persists after end",
			anchor: dec26(11, 15),
			raw:    "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT BECMG 2619/2621 27040KT",
			windows: []oovCorpusWindow{
				{
					label: "during transition", start: dec26(19, 30), end: dec26(20, 45),
					wantWind: weather.RatingRed, wantCeil: weather.RatingPurple, wantVis: weather.RatingPurple,
				},
				{
					label: "after BECMG end", start: dec26(21, 30), end: dec26(22, 45),
					wantWind: weather.RatingRed, wantCeil: weather.RatingPurple, wantVis: weather.RatingPurple,
				},
				{
					label: "next morning still within 24h settled span", start: dec27(6, 0), end: dec27(7, 0),
					wantWind: weather.RatingRed, wantCeil: weather.RatingPurple, wantVis: weather.RatingPurple,
				},
			},
		},
		{
			name:   "FM261800 multi-hazard -> partial wind-only BECMG 2619/2621 inherits ceil/vis/TS",
			anchor: dec26(11, 15),
			raw:    "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT 0500 +TSRA OVC003CB BECMG 2619/2621 18008KT",
			windows: []oovCorpusWindow{
				{
					label: "during transition", start: dec26(19, 30), end: dec26(20, 45),
					wantWind: weather.RatingRed, wantCeil: weather.RatingRed,
					wantVis: weather.RatingRed, wantTS: weather.RatingRed,
				},
				{
					label: "after BECMG end", start: dec26(21, 30), end: dec26(22, 45),
					wantWind: weather.RatingPurple, wantCeil: weather.RatingRed,
					wantVis: weather.RatingRed, wantTS: weather.RatingRed,
				},
			},
		},
		{
			name:   "chained out-of-validity BECMG 19/21 then BECMG 21/23",
			anchor: dec26(11, 15),
			raw: "TAF LZA1 261115Z 2612/2618 18008KT CAVOK FM261800 27040KT TSRA " +
				"BECMG 2619/2621 27040KT NSW BECMG 2621/2623 18008KT CAVOK",
			windows: []oovCorpusWindow{
				{
					label: "during first BECMG", start: dec26(19, 30), end: dec26(20, 30),
					wantWind: weather.RatingRed, wantTS: weather.RatingRed,
				},
				{
					label: "during second BECMG", start: dec26(21, 30), end: dec26(22, 30),
					wantWind: weather.RatingRed, wantTS: weather.RatingPurple,
				},
				{
					label: "after second BECMG", start: dec26(23, 30), end: dec27(0, 30),
					wantWind: weather.RatingPurple, wantTS: weather.RatingPurple,
					wantCeil: weather.RatingPurple, wantVis: weather.RatingPurple,
				},
			},
		},
		{
			name:   "year rollover Dec 31 -> Jan 01 FM + improving BECMG",
			anchor: dec31(11, 15),
			raw:    "TAF LZA1 311115Z 3112/3118 18008KT CAVOK FM011900 27040KT TSRA BECMG 0121/0123 18008KT CAVOK",
			windows: []oovCorpusWindow{
				{
					label: "during Jan 01 BECMG", start: jan01(21, 30), end: jan01(22, 45),
					wantWind: weather.RatingRed, wantTS: weather.RatingRed,
					wantCeil: weather.RatingPurple, wantVis: weather.RatingPurple,
				},
				{
					label: "after Jan 01 BECMG", start: jan01(23, 30), end: jan02(0, 30),
					wantWind: weather.RatingPurple, wantTS: weather.RatingPurple,
					wantCeil: weather.RatingPurple, wantVis: weather.RatingPurple,
				},
			},
		},
		{
			name:   "short month rollover Feb 28 -> Mar 01 FM + deteriorating BECMG",
			anchor: feb28(11, 15),
			raw:    "TAF LZA1 281115Z 2812/2818 18008KT CAVOK FM010000 18008KT CAVOK BECMG 0102/0104 27040KT +FZRA",
			windows: []oovCorpusWindow{
				{
					label: "during Mar 01 BECMG", start: mar01(2, 30), end: mar01(3, 30),
					wantWind: weather.RatingRed, wantFZ: weather.RatingRed,
				},
				{
					label: "after Mar 01 BECMG", start: mar01(5, 0), end: mar01(6, 0),
					wantWind: weather.RatingRed, wantFZ: weather.RatingRed,
				},
			},
		},
		{
			name:   "out-of-validity TEMPO ending at window start vs overlapping",
			anchor: dec26(11, 15),
			raw:    "TAF LZA1 261115Z 2612/2618 18008KT CAVOK TEMPO 2617/2620 18008KT CAVOK",
			windows: []oovCorpusWindow{
				{
					label: "window starts at TEMPO end 20:00", start: dec26(20, 0), end: dec26(21, 15),
					wantWind: weather.RatingUnknown, wantCeil: weather.RatingUnknown,
					wantVis: weather.RatingUnknown, wantTS: weather.RatingUnknown, wantFZ: weather.RatingUnknown,
				},
				{
					label: "window overlaps clean TEMPO without base", start: dec26(18, 30), end: dec26(19, 30),
					wantWind: weather.RatingUnknown, wantCeil: weather.RatingUnknown,
					wantVis: weather.RatingUnknown, wantTS: weather.RatingUnknown, wantFZ: weather.RatingUnknown,
				},
			},
		},
		{
			name:   "out-of-validity TEMPO starting at window end still triggers RED",
			anchor: dec26(11, 15),
			raw:    "TAF LZA1 261115Z 2612/2618 18008KT CAVOK TEMPO 2619/2622 27040KT TSRA",
			windows: []oovCorpusWindow{
				{
					label: "window 17:45-19:00 touches start 19:00", start: dec26(17, 45), end: dec26(19, 0),
					wantWind: weather.RatingRed, wantTS: weather.RatingRed,
				},
				{
					label: "window 22:00-23:15 starts at end 22:00", start: dec26(22, 0), end: dec26(23, 15),
					wantWind: weather.RatingUnknown, wantTS: weather.RatingUnknown,
				},
			},
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			taf, err := weather.ParseTaf(sc.raw, sc.anchor)
			require.NoError(t, err)
			assert.True(t, taf.HasOutOfValidityGroup)

			for _, w := range sc.windows {
				assertOovCorpusWindow(t, taf, th, w)
			}
		})
	}
}
