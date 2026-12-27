package weather_test

import "github.com/muhlba91/flight-briefing-backend/internal/weather"

// redWindKt is the safety limit of the surface wind; the hazardous winds of these tests exceed it.
const redWindKt = 25.0

// peakWindKt returns the strongest wind or gust of the readings, or 0.
func peakWindKt(winds ...*weather.Wind) float64 {
	peak := 0.0
	for _, wind := range winds {
		if wind == nil {
			continue
		}
		for _, reading := range wind.AllReadings() {
			for _, speed := range []*float64{reading.SpeedKt, reading.GustKt} {
				if speed != nil {
					peak = max(peak, *speed)
				}
			}
		}
	}
	return peak
}

// peakTafWindKt returns the strongest wind which the wind checks read from a TAF.
func peakTafWindKt(res weather.TafEvalResult) float64 {
	var winds []*weather.Wind
	for _, segment := range res.PrevailingSegments {
		winds = append(winds, segment.Elements.Wind)
		if segment.Before != nil {
			winds = append(winds, segment.Before.Wind)
		}
	}
	for _, group := range res.OverlappingChangeGroups {
		winds = append(winds, group.Elements.Wind)
	}
	return peakWindKt(winds...)
}

// peakMetarWindKt returns the strongest wind which the wind checks read from a METAR and its trends.
func peakMetarWindKt(metar *weather.Metar, res weather.MetarEvalResult) float64 {
	winds := []*weather.Wind{metar.Elements.Wind}
	for i := range res.TrendWinds {
		winds = append(winds, &res.TrendWinds[i].Wind)
	}
	return peakWindKt(winds...)
}
