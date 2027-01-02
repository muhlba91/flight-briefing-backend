package weather

import (
	"slices"
	"time"

	"github.com/rickar/cal/v2"
	"github.com/rickar/cal/v2/at"
	"github.com/rickar/cal/v2/ch"
	"github.com/rickar/cal/v2/cz"
	"github.com/rickar/cal/v2/de"
	"github.com/rickar/cal/v2/hu"
	"github.com/rickar/cal/v2/it"
	"github.com/rickar/cal/v2/si"
	"github.com/rickar/cal/v2/sk"
)

// holidayCalendar returns the national public holidays of a country, nil without a calendar. The library is the source
// of truth: its list counts as given.
func holidayCalendar(country string) []*cal.Holiday {
	switch country {
	case "AT":
		return at.Holidays
	case "CH":
		return ch.Holidays
	case "CZ":
		return cz.Holidays
	case "DE":
		return de.Holidays
	case "HU":
		return hu.Holidays
	case "IT":
		return it.Holidays
	case "SI":
		return si.Holidays
	case "SK":
		return sk.Holidays
	default:
		return nil
	}
}

// HasHolidayCalendar reports whether the public holidays of a country are known.
// country: The ISO 3166-1 alpha-2 code.
func HasHolidayCalendar(country string) bool {
	return holidayCalendar(country) != nil
}

// isPublicHoliday reports whether the UTC date of a time is a public holiday of a country, by the day of the holiday
// itself and not by an observed one.
func isPublicHoliday(country string, when time.Time) bool {
	year, month, dayOfMonth := when.UTC().Date()
	return slices.ContainsFunc(holidayCalendar(country), func(holiday *cal.Holiday) bool {
		// the zero time in a year without the holiday
		actual, _ := holiday.Calc(year)
		y, m, d := actual.Date()
		return y == year && m == month && d == dayOfMonth
	})
}
