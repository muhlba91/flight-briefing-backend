package weather

import "time"

func (c *AWCClient) cacheExpiry(res FetchResult, metarInterval time.Duration) time.Time {
	recheck := res.FetchedAt.Add(c.cfg.CacheRecheck)
	due, ok := c.reportExpiry(res, metarInterval)
	if !ok || due.Before(recheck) {
		return recheck
	}
	return due
}

func (c *AWCClient) reportExpiry(res FetchResult, metarInterval time.Duration) (time.Time, bool) {
	// a parser panic inside singleflight would end the process; recovered, the answer is only rechecked soon
	defer func() { _ = recover() }()

	switch {
	case res.Status != FetchStatusOK:
		return time.Time{}, false
	case res.Kind == FetchKindTaf:
		return c.tafExpiry(res)
	default:
		return c.metarExpiry(res, metarInterval)
	}
}

func (c *AWCClient) metarExpiry(res FetchResult, interval time.Duration) (time.Time, bool) {
	metar, err := SelectLatestMetar(res.RawText, res.FetchedAt)
	if err != nil || metar.IsNil || metar.IsCanceled ||
		len(metar.SkippedUnparseableLines) > 0 || len(metar.SkippedFutureLines) > 0 || len(metar.SameTime) > 0 {
		return time.Time{}, false
	}
	// its issue time says nothing about when the next routine report is due
	if metar.ReportKind == ReportKindSpeci {
		return time.Time{}, false
	}
	if interval <= 0 {
		interval = c.cfg.MetarDefaultInterval
	}
	next := metar.IssuedAtUTC.Add(interval).Add(c.cfg.MetarCacheMargin)
	return earlier(next, res.FetchedAt.Add(c.cfg.MetarCacheMax)), true
}

func (c *AWCClient) tafExpiry(res FetchResult) (time.Time, bool) {
	taf, err := SelectLatestTaf(res.RawText, res.FetchedAt)
	if err != nil || taf.IsNil || taf.IsCanceled || taf.DateProblem(res.FetchedAt) != "" ||
		len(taf.SkippedUnparseableLines) > 0 || len(taf.SkippedFutureLines) > 0 || len(taf.SkippedUndatedLines) > 0 ||
		len(taf.SameTime) > 0 ||
		taf.IssuedAtUTC.After(res.FetchedAt.Add(MaxIssueLead)) {
		return time.Time{}, false
	}
	return earlier(taf.ValidToUTC.Add(tafEndMargin), res.FetchedAt.Add(c.cfg.TafTTL)), true
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
