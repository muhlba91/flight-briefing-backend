// Package sources names the external providers of the data which the app uses.
package sources

const (
	// KindWeather marks METAR and TAF reports.
	KindWeather = "weather"
	// KindAerodromes marks aerodromes, runways and stations.
	KindAerodromes = "aerodromes"

	// NOAAName names the weather source.
	NOAAName = "NOAA Aviation Weather Center"
	// NOAAPage is the official page of the weather source. Its terms are https://www.weather.gov/disclaimer and the
	// API rules on https://aviationweather.gov/data/api/.
	NOAAPage = "https://aviationweather.gov/"

	// OperatorReferenceName names reference data without an attribution. Its page and terms are those of its origin.
	OperatorReferenceName = "Reference data prepared by the operator of this app"
)
