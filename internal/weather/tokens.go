package weather

import (
	"math"
	"strconv"
	"strings"
	"time"
)

func isICAO(tok string) bool {
	if len(tok) != icaoLength {
		return false
	}
	if tok[0] < 'A' || tok[0] > 'Z' {
		return false
	}
	for i := 1; i < icaoLength; i++ {
		c := tok[i]
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseTwoDigits(s string) (int, bool) {
	if len(s) != twoDigitsLen || !isAllDigits(s) {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	return v, err == nil
}

// isTimestampZ reports whether a token has the shape of an issue time, ddhhmmZ.
func isTimestampZ(tok string) bool {
	const ddhhmmzLen = 7
	return len(tok) == ddhhmmzLen && tok[ddhhmmzLen-1] == 'Z' && isAllDigits(tok[:ddhhmmzLen-1])
}

func parseTimestampZ(tok string, anchorUTC time.Time) (time.Time, bool) {
	if !isTimestampZ(tok) {
		return time.Time{}, false
	}
	day, okD := parseTwoDigits(tok[0:fmDayStart])
	hour, okH := parseTwoDigits(tok[fmDayStart:fmDayEnd])
	minute, okM := parseTwoDigits(tok[fmDayEnd:fmHourEnd])
	if !okD || !okH || !okM {
		return time.Time{}, false
	}
	ts, err := ResolveDayHour(day, hour, minute, anchorUTC)
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}

func parseValidityToken(tok string) (int, int, int, int, bool) {
	if len(tok) != validityPairLen || tok[validitySlashIdx] != '/' {
		return 0, 0, 0, 0, false
	}
	d1, ok1 := parseTwoDigits(tok[0:fmDayStart])
	h1, ok2 := parseTwoDigits(tok[fmDayStart:validitySlashIdx])
	d2, ok3 := parseTwoDigits(tok[validityToDayStart:validityToDayEnd])
	h2, ok4 := parseTwoDigits(tok[validityToDayEnd:validityToHourEnd])
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return 0, 0, 0, 0, false
	}
	return d1, h1, d2, h2, true
}

func parseWindToken(tok string) (*Wind, bool) {
	if tok == tokFiveSl {
		return &Wind{DirectionUnknown: true, SpeedUnknown: true}, true
	}

	unit, body, ok := splitWindUnit(tok)
	if !ok || len(body) < windDirDigits+windMinSpeedDigits {
		return nil, false
	}

	dirPtr, isVariable, dirUnknown, ok := parseWindDirection(body[:windDirDigits])
	if !ok {
		return nil, false
	}

	speedRaw, gustRaw, speedUnknown, ok := parseWindSpeeds(body[windDirDigits:])
	if !ok {
		return nil, false
	}

	w := &Wind{
		DirectionDeg:     dirPtr,
		IsVariable:       isVariable,
		DirectionUnknown: dirUnknown,
		SpeedUnknown:     speedUnknown,
		RawUnit:          unit,
	}
	if speedRaw != nil {
		speedKt := convertWindToKt(*speedRaw, unit)
		w.SpeedKt = &speedKt
		w.RawSpeed = speedRaw
	}
	if gustRaw != nil {
		gKt := convertWindToKt(*gustRaw, unit)
		w.GustKt = &gKt
		w.RawGust = gustRaw
	}
	if dirPtr != nil && *dirPtr == 0 && speedRaw != nil && *speedRaw == 0 && gustRaw == nil {
		w.IsCalm = true
		w.DirectionDeg = nil
	}
	return w, true
}

func parseWindDirection(dirPart string) (*int, bool, bool, bool) {
	switch {
	case dirPart == "VRB":
		return nil, true, false, true
	case dirPart == tokThreeSl:
		return nil, true, true, true
	case isAllDigits(dirPart):
		d, err := strconv.Atoi(dirPart)
		if err != nil || d > maxWindDirDeg {
			return nil, false, false, false
		}
		return &d, false, false, true
	default:
		return nil, false, false, false
	}
}

func splitWindUnit(tok string) (string, string, bool) {
	for _, unit := range [3]string{WindUnitKT, WindUnitMPS, WindUnitKMH} {
		if strings.HasSuffix(tok, unit) {
			return unit, strings.TrimSuffix(tok, unit), true
		}
	}
	return "", "", false
}

func parseWindSpeeds(rest string) (*float64, *float64, bool, bool) {
	speedStr := rest
	gustStr := ""
	if idx := strings.IndexByte(rest, 'G'); idx >= 0 {
		speedStr = rest[:idx]
		gustStr = rest[idx+1:]
		if gustStr == "" {
			return nil, nil, false, false
		}
	}

	var (
		speedRaw     *float64
		speedUnknown bool
	)
	if speedStr == tokTwoSl {
		speedUnknown = true
	} else {
		speedVal, ok := parseWindNumber(speedStr)
		if !ok {
			return nil, nil, false, false
		}
		speedRaw = &speedVal
	}

	if gustStr == "" {
		return speedRaw, nil, speedUnknown, true
	}
	gustVal, ok := parseWindNumber(gustStr)
	if !ok {
		return nil, nil, false, false
	}
	return speedRaw, &gustVal, speedUnknown, true
}

func parseWindNumber(s string) (float64, bool) {
	trimmed := strings.TrimPrefix(s, "P")
	if len(trimmed) < windMinSpeedDigits || len(trimmed) > windMaxSpeedDigits || !isAllDigits(trimmed) {
		return 0, false
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, false
	}
	return float64(v), true
}

func convertWindToKt(val float64, unit string) float64 {
	switch unit {
	case WindUnitMPS:
		return val * mpsToKnots
	case WindUnitKMH:
		return val * kmhToKnots
	default:
		return val
	}
}

func parseVarWindToken(tok string) (int, int, bool) {
	const varWindLen = 7
	if len(tok) != varWindLen || tok[windDirDigits] != 'V' {
		return 0, 0, false
	}
	if !isAllDigits(tok[:windDirDigits]) || !isAllDigits(tok[windDirDigits+1:]) {
		return 0, 0, false
	}
	from, err1 := strconv.Atoi(tok[:windDirDigits])
	to, err2 := strconv.Atoi(tok[windDirDigits+1:])
	if err1 != nil || err2 != nil || from > maxWindDirDeg || to > maxWindDirDeg {
		return 0, 0, false
	}
	return from, to, true
}

type parsedVisibility struct {
	meters        int
	is10KmPlus    bool
	isUnknown     bool
	isDirectional bool
	consumed      int
}

func parseVisibilityToken(tok, nextTok string) (parsedVisibility, bool) {
	if tok == tokFourSl {
		return parsedVisibility{isUnknown: true, consumed: 1}, true
	}
	if tok == "9999" || tok == "9999NDV" {
		return parsedVisibility{meters: visTenKmMeters, is10KmPlus: true, consumed: 1}, true
	}
	if vis, isDir, ok := parseMetricVisibility(tok); ok {
		return parsedVisibility{meters: vis, isDirectional: isDir, consumed: 1}, true
	}
	if isAllDigits(tok) && len(tok) <= smCompoundMaxDigits &&
		strings.HasSuffix(nextTok, "SM") && strings.Contains(nextTok, "/") {
		whole, err := strconv.Atoi(tok)
		if err == nil {
			frac, ok := parseFractionSM(strings.TrimSuffix(nextTok, "SM"))
			if ok {
				meters := int(math.Round((float64(whole) + frac) * statuteMileToMeters))
				return parsedVisibility{
					meters:     meters,
					is10KmPlus: meters >= visTenKmMeters,
					consumed:   pairPartsCount,
				}, true
			}
		}
	}
	if meters, is10k, ok := parseSingleSMToken(tok); ok {
		return parsedVisibility{meters: meters, is10KmPlus: is10k, consumed: 1}, true
	}
	return parsedVisibility{}, false
}

func parseMetricVisibility(tok string) (int, bool, bool) {
	if len(tok) < visFourDigits || !isAllDigits(tok[:visFourDigits]) {
		return 0, false, false
	}
	suffix := tok[visFourDigits:]
	if suffix != "" && !isVisibilitySuffix(suffix) {
		return 0, false, false
	}
	v, err := strconv.Atoi(tok[:visFourDigits])
	if err != nil {
		return 0, false, false
	}
	isDir := suffix != "" && suffix != "NDV"
	return v, isDir, true
}

func isVisibilitySuffix(s string) bool {
	switch s {
	case "N", "NE", "E", "SE", "S", "SW", "W", "NW", "NDV":
		return true
	default:
		return false
	}
}

func parseSingleSMToken(tok string) (int, bool, bool) {
	if !strings.HasSuffix(tok, "SM") {
		return 0, false, false
	}
	body := strings.TrimSuffix(tok, "SM")
	if body == "" {
		return 0, false, false
	}
	isPlus := strings.HasPrefix(body, "P")
	body = strings.TrimPrefix(body, "P")
	body = strings.TrimPrefix(body, "M")

	var sm float64
	if strings.Contains(body, "/") {
		frac, ok := parseFractionSM(body)
		if !ok {
			return 0, false, false
		}
		sm = frac
	} else {
		if !isAllDigits(body) {
			return 0, false, false
		}
		v, err := strconv.Atoi(body)
		if err != nil {
			return 0, false, false
		}
		sm = float64(v)
	}
	meters := int(math.Round(sm * statuteMileToMeters))
	if isPlus && meters < visTenKmMeters {
		meters = visTenKmMeters
	}
	return meters, isPlus || meters >= visTenKmMeters, true
}

func parseFractionSM(body string) (float64, bool) {
	parts := strings.Split(body, "/")
	if len(parts) != pairPartsCount || !isAllDigits(parts[0]) || !isAllDigits(parts[1]) {
		return 0, false
	}
	num, err1 := strconv.Atoi(parts[0])
	den, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || den <= 0 {
		return 0, false
	}
	return float64(num) / float64(den), true
}

func parseRVRToken(tok string) (RVR, bool) {
	if len(tok) < rvrPrefixMinLen || tok[0] != 'R' {
		return RVR{}, false
	}
	slash := strings.IndexByte(tok, '/')
	if slash < rvrMinSlashIdx || slash >= len(tok)-1 {
		return RVR{}, false
	}
	rwy := tok[1:slash]
	if !isRunwayDesig(rwy) {
		return RVR{}, false
	}
	val := tok[slash+1:]
	if isRVRValue(val) {
		return RVR{Raw: tok, Runway: rwy, Value: val}, true
	}
	return RVR{}, false
}

func isRunwayDesig(s string) bool {
	if len(s) < minRunwayDesigLen || len(s) > maxRunwayDesigLen || !isAllDigits(s[:minRunwayDesigLen]) {
		return false
	}
	if len(s) == maxRunwayDesigLen {
		c := s[minRunwayDesigLen]
		return c == 'L' || c == 'C' || c == 'R'
	}
	return true
}

func isRVRValue(val string) bool {
	if val == tokFourSl || val == "//////" {
		return true
	}
	trimmed := strings.TrimSuffix(val, "U")
	if trimmed == val {
		trimmed = strings.TrimSuffix(val, "D")
	}
	if trimmed == val {
		trimmed = strings.TrimSuffix(val, "N")
	}
	trimmed = strings.TrimSuffix(trimmed, "/")
	trimmed = strings.TrimSuffix(trimmed, "FT")

	parts := strings.Split(trimmed, "V")
	if len(parts) < 1 || len(parts) > pairPartsCount {
		return false
	}
	for _, p := range parts {
		clean := strings.TrimPrefix(strings.TrimPrefix(p, "M"), "P")
		if len(clean) != visFourDigits || !isAllDigits(clean) {
			return false
		}
	}
	return true
}

func isRunwayStateToken(tok string) bool {
	if tok == "SNOCLO" || tok == "R/SNOCLO" {
		return true
	}
	if len(tok) < rvrPrefixMinLen || tok[0] != 'R' {
		return false
	}
	slash := strings.IndexByte(tok, '/')
	if slash < rvrMinSlashIdx || slash >= len(tok)-1 {
		return false
	}
	rwy := tok[1:slash]
	if !isRunwayDesig(rwy) {
		return false
	}
	state := tok[slash+1:]
	if state == "SNOCLO" || strings.HasPrefix(state, "CLRD") {
		return true
	}
	if len(state) == runwayStateDigits {
		for i := range len(state) {
			c := state[i]
			if (c < '0' || c > '9') && c != '/' {
				return false
			}
		}
		return true
	}
	return false
}

func parseWeatherPhenomenon(tok string) (Phenomenon, bool) {
	if tok == tokNsw || tok == tokTwoSl {
		return Phenomenon{Raw: tok}, true
	}
	rest := tok
	intensity := ""
	switch {
	case strings.HasPrefix(rest, "VC"):
		intensity = "VC"
		rest = rest[twoDigitsLen:]
	case strings.HasPrefix(rest, "-"):
		intensity = "-"
		rest = rest[1:]
	case strings.HasPrefix(rest, "+"):
		intensity = "+"
		rest = rest[1:]
	}
	if rest == "" {
		return Phenomenon{}, false
	}

	wp := Phenomenon{Raw: tok, Intensity: intensity}
	for len(rest) >= twoDigitsLen && isWeatherDescriptor(rest[:twoDigitsLen]) {
		wp.Descriptors = append(wp.Descriptors, rest[:twoDigitsLen])
		rest = rest[twoDigitsLen:]
	}
	for len(rest) >= twoDigitsLen {
		code := rest[:twoDigitsLen]
		switch {
		case isWeatherPrecip(code):
			wp.Precipitation = append(wp.Precipitation, code)
		case isWeatherObscuration(code):
			wp.Obscuration = append(wp.Obscuration, code)
		case isWeatherOther(code):
			wp.Other = append(wp.Other, code)
		default:
			return Phenomenon{}, false
		}
		rest = rest[twoDigitsLen:]
	}
	if rest != "" {
		return Phenomenon{}, false
	}
	hasPhenom := len(wp.Precipitation) > 0 || len(wp.Obscuration) > 0 || len(wp.Other) > 0
	if !hasPhenom && !isStandaloneDescriptorAllowed(wp.Descriptors, intensity) {
		return Phenomenon{}, false
	}
	return wp, true
}

func isStandaloneDescriptorAllowed(descs []string, intensity string) bool {
	if len(descs) != 1 {
		return false
	}
	if descs[0] == "TS" {
		return true
	}
	return intensity == "VC" && descs[0] == "SH"
}

func isWeatherDescriptor(code string) bool {
	switch code {
	case "MI", "PR", "BC", "DR", "BL", "SH", "TS", "FZ":
		return true
	default:
		return false
	}
}

func isWeatherPrecip(code string) bool {
	switch code {
	case "DZ", "RA", "SN", "SG", "IC", "PL", "GR", "GS", "UP":
		return true
	default:
		return false
	}
}

func isWeatherObscuration(code string) bool {
	switch code {
	case "BR", "FG", "FU", "VA", "DU", "SA", "HZ", "PY":
		return true
	default:
		return false
	}
}

func isWeatherOther(code string) bool {
	switch code {
	case "PO", "SQ", "FC", "SS", "DS":
		return true
	default:
		return false
	}
}

func parseCloudToken(tok string) (CloudLayer, bool, bool) {
	if layer, ceilUnk, ok := parseSimpleCloudToken(tok); ok {
		return layer, ceilUnk, true
	}
	if strings.HasPrefix(tok, coverVV) && len(tok) == vvPrefixLen+cloudHeightLen {
		return parseVerticalVisToken(tok[vvPrefixLen:])
	}

	if len(tok) < cloudPrefixLen+cloudHeightLen {
		return CloudLayer{}, false, false
	}
	cover := tok[:cloudPrefixLen]
	if !isCloudCoverPrefix(cover) {
		return CloudLayer{}, false, false
	}

	hStr := tok[cloudPrefixLen : cloudPrefixLen+cloudHeightLen]
	suffix := tok[cloudPrefixLen+cloudHeightLen:]
	if suffix != "" && suffix != convCB && suffix != convTCU && suffix != tokThreeSl {
		return CloudLayer{}, false, false
	}

	conv := ""
	if suffix == convCB || suffix == convTCU {
		conv = suffix
	}

	if hStr == tokThreeSl {
		unknownCeil := cover == coverBKN || cover == coverOVC || cover == tokThreeSl
		return CloudLayer{Cover: cover, ConvectiveType: conv}, unknownCeil, true
	}
	if !isAllDigits(hStr) {
		return CloudLayer{}, false, false
	}
	h, err := strconv.Atoi(hStr)
	if err != nil {
		return CloudLayer{}, false, false
	}
	base := h * cloudBaseScaleFt
	return CloudLayer{Cover: cover, BaseFtAGL: &base, ConvectiveType: conv}, cover == tokThreeSl, true
}

func parseSimpleCloudToken(tok string) (CloudLayer, bool, bool) {
	switch tok {
	case "SKC", "CLR", "NSC", "NCD":
		return CloudLayer{Cover: tok}, false, true
	case tokThreeSl, "//////", "/////////":
		return CloudLayer{}, true, true
	case "//////CB", "///CB":
		return CloudLayer{Cover: tokThreeSl, ConvectiveType: convCB}, true, true
	case "//////TCU", "///TCU":
		return CloudLayer{Cover: tokThreeSl, ConvectiveType: convTCU}, true, true
	default:
		return CloudLayer{}, false, false
	}
}

func parseVerticalVisToken(hStr string) (CloudLayer, bool, bool) {
	if hStr == tokThreeSl {
		return CloudLayer{Cover: coverVV}, true, true
	}
	if !isAllDigits(hStr) {
		return CloudLayer{}, false, false
	}
	h, err := strconv.Atoi(hStr)
	if err != nil {
		return CloudLayer{}, false, false
	}
	base := h * cloudBaseScaleFt
	return CloudLayer{Cover: coverVV, BaseFtAGL: &base}, false, true
}

func isCloudCoverPrefix(cover string) bool {
	return cover == "FEW" || cover == "SCT" || cover == coverBKN || cover == coverOVC || cover == tokThreeSl
}

func parseTempDewToken(tok string) (*float64, *float64, bool) {
	if len(tok) < tempTokenMinLen {
		return nil, nil, false
	}
	if tok == tokFiveSl {
		return nil, nil, true
	}
	slash := strings.IndexByte(tok, '/')
	if slash <= 0 || slash >= len(tok)-1 {
		return nil, nil, false
	}
	tVal, tOK := parseSignedTwoDigitTemp(tok[:slash])
	dVal, dOK := parseSignedTwoDigitTemp(tok[slash+1:])
	if !tOK || !dOK {
		return nil, nil, false
	}
	return tVal, dVal, true
}

func parseSignedTwoDigitTemp(s string) (*float64, bool) {
	if s == tokTwoSl {
		return nil, true
	}
	sign := 1.0
	digits := s
	if strings.HasPrefix(digits, "M") {
		sign = -1.0
		digits = digits[1:]
	}
	v, ok := parseTwoDigits(digits)
	if !ok {
		return nil, false
	}
	res := sign * float64(v)
	return &res, true
}

func parseAltimeterToken(tok string) (*float64, string, bool) {
	if len(tok) != altimeterLen {
		return nil, "", false
	}
	prefix := tok[0]
	body := tok[1:]
	if prefix != 'Q' && prefix != 'A' {
		return nil, "", false
	}
	unit := "hPa"
	if prefix == 'A' {
		unit = "inHg"
	}
	if body == tokFourSl {
		return nil, unit, true
	}
	if !isAllDigits(body) {
		return nil, "", false
	}
	v, err := strconv.Atoi(body)
	if err != nil {
		return nil, "", false
	}
	var hpa float64
	if prefix == 'Q' {
		hpa = float64(v)
	} else {
		hpa = (float64(v) / inHgScale) * inHgToHPa
	}
	return &hpa, unit, true
}

func isRecentWeatherToken(tok string) bool {
	if !strings.HasPrefix(tok, "RE") || len(tok) < recentWeatherMinLen {
		return false
	}
	rest := tok[twoDigitsLen:]
	if rest == tokTwoSl {
		return true
	}
	_, ok := parseWeatherPhenomenon(rest)
	return ok
}

func parseTafTemperatureToken(tok string, anchorUTC time.Time) (TemperatureExtreme, bool) {
	if len(tok) < txTnPrefixLen+txTnTimeSuffixLen+twoDigitsLen {
		return TemperatureExtreme{}, false
	}
	kind := tok[:txTnPrefixLen]
	if kind != "TX" && kind != "TN" {
		return TemperatureExtreme{}, false
	}
	slash := strings.IndexByte(tok, '/')
	if slash <= txTnPrefixLen || slash >= len(tok)-txTnTimeSuffixLen {
		return TemperatureExtreme{}, false
	}
	tempPtr, ok := parseSignedTwoDigitTemp(tok[txTnPrefixLen:slash])
	if !ok || tempPtr == nil {
		return TemperatureExtreme{}, false
	}
	timePart := tok[slash+1:]
	if len(timePart) != txTnTimeSuffixLen || timePart[txTnTimeSuffixLen-1] != 'Z' {
		return TemperatureExtreme{}, false
	}
	day, okD := parseTwoDigits(timePart[0:twoDigitsLen])
	hour, okH := parseTwoDigits(timePart[twoDigitsLen:visFourDigits])
	if !okD || !okH {
		return TemperatureExtreme{}, false
	}
	ts, err := ResolveDayHour(day, hour, 0, anchorUTC)
	if err != nil {
		return TemperatureExtreme{}, false
	}
	return TemperatureExtreme{
		Kind:       kind,
		TempC:      int(*tempPtr),
		ValidAtUTC: ts,
		Raw:        tok,
	}, true
}

func isTafWindShearToken(tok string) bool {
	if len(tok) < windShearTafMinLen || !strings.HasPrefix(tok, "WS") {
		return false
	}
	slash := strings.IndexByte(tok, '/')
	if slash != windShearSlashIdx || !isAllDigits(tok[twoDigitsLen:windShearSlashIdx]) {
		return false
	}
	_, ok := parseWindToken(tok[windShearWindStart:])
	return ok
}

func parseMetarWindShear(tokens []string, idx int) (string, int, bool) {
	if tokens[idx] != "WS" {
		return "", 0, false
	}
	if idx+wsTwoTokenLen < len(tokens) && tokens[idx+1] == "ALL" && tokens[idx+wsTwoTokenLen] == "RWY" {
		return "WS ALL RWY", 3, true //nolint:mnd // three-token WS ALL RWY group
	}
	if idx+wsTwoTokenLen < len(tokens) &&
		(tokens[idx+1] == "LDG" || tokens[idx+1] == "TKOF") &&
		isWSRunwayToken(tokens[idx+wsTwoTokenLen]) {
		return tokens[idx] + " " + tokens[idx+1] + " " + tokens[idx+wsTwoTokenLen],
			3, //nolint:mnd // three-token WS LDG/TKOF group
			true
	}
	if idx+1 < len(tokens) && isWSRunwayToken(tokens[idx+1]) {
		return tokens[idx] + " " + tokens[idx+1], wsTwoTokenLen, true
	}
	return "", 0, false
}

func isWSRunwayToken(tok string) bool {
	if strings.HasPrefix(tok, "RWY") {
		return isRunwayDesig(strings.TrimPrefix(tok, "RWY"))
	}
	if strings.HasPrefix(tok, "R") {
		return isRunwayDesig(strings.TrimPrefix(tok, "R"))
	}
	return false
}

func isTrendTimeToken(tok string) bool {
	_, _, _, ok := parseTrendTimeToken(tok)
	return ok
}

func parseTrendTimeToken(tok string) (string, int, int, bool) {
	if len(tok) != trendTimeLen {
		return "", 0, 0, false
	}
	prefix := tok[:twoDigitsLen]
	if prefix != GroupKindFM && prefix != trendPrefixTL && prefix != trendPrefixAT {
		return "", 0, 0, false
	}
	hour, okH := parseTwoDigits(tok[twoDigitsLen:visFourDigits])
	minute, okM := parseTwoDigits(tok[visFourDigits:trendTimeLen])
	if !okH || !okM || hour > maxHour || minute > maxMinute {
		return "", 0, 0, false
	}
	if hour == maxHour && minute != 0 {
		return "", 0, 0, false
	}
	return prefix, hour, minute, true
}
