package crosswind

import "math"

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func mod360(deg float64) float64 {
	m := math.Mod(deg, fullCircleDeg)
	if m < 0 {
		m += fullCircleDeg
	}
	if math.Abs(m-fullCircleDeg) < trigEpsilon || math.Abs(m) < trigEpsilon {
		return 0
	}
	return m
}

// sinCosDeg computes sin and cos of deg, snapping exact multiples of 30 degrees
// so analytical trig identities like 28*sin(30) == 14.0 do not drift below boundaries.
func sinCosDeg(deg float64) (float64, float64) {
	norm := mod360(deg)
	step := math.Round(norm / specialAngleStep)
	if math.Abs(norm-step*specialAngleStep) < trigEpsilon {
		idx := int(step) % specialCaseMod
		if idx < 0 {
			idx += specialCaseMod
		}
		return specialSinCos(idx)
	}
	rad := norm * degreesToRadians
	return math.Sin(rad), math.Cos(rad)
}

func specialSinCos(idx int) (float64, float64) {
	switch idx {
	case minSpecialCaseZero:
		return 0, 1
	case specialCase30:
		return halfFactor, sqrtThreeOverTwo
	case specialCase60:
		return sqrtThreeOverTwo, halfFactor
	case specialCase90:
		return 1, 0
	case specialCase120:
		return sqrtThreeOverTwo, -halfFactor
	case specialCase150:
		return halfFactor, -sqrtThreeOverTwo
	case specialCase180:
		return 0, -1
	case specialCase210:
		return -halfFactor, -sqrtThreeOverTwo
	case specialCase240:
		return -sqrtThreeOverTwo, -halfFactor
	case specialCase270:
		return -1, 0
	case specialCase300:
		return -sqrtThreeOverTwo, halfFactor
	case specialCase330:
		return -halfFactor, sqrtThreeOverTwo
	default:
		return 0, 1
	}
}

func ceilKt(raw float64) int {
	if raw <= trigEpsilon {
		return 0
	}
	fl := math.Floor(raw)
	if raw-fl <= trigEpsilon {
		return int(fl)
	}
	return int(math.Ceil(raw))
}

func floorKt(raw float64) int {
	if raw <= trigEpsilon {
		return 0
	}
	cl := math.Ceil(raw)
	if cl-raw <= trigEpsilon {
		return int(cl)
	}
	return int(math.Floor(raw))
}

func gteWithEps(val, limit float64) bool {
	return val >= limit-trigEpsilon
}

func gtWithEps(val, limit float64) bool {
	return val > limit+trigEpsilon
}

type sweepExtrema struct {
	maxCrosswind float64
	crosswindDir string
	maxTailwind  float64
	minHeadwind  float64
}

func computeSweepComponents(wind WindInput, runwayHeadingDeg, uncertaintyDeg float64) ComponentValues {
	hasSteadySpeed := wind.SpeedKt != nil
	speed := 0.0
	if hasSteadySpeed {
		speed = *wind.SpeedKt
	}

	surfaceWind := speed
	gustSpread := 0.0
	hasGust := wind.GustKt != nil && *wind.GustKt > trigEpsilon
	if wind.GustKt != nil {
		if !hasSteadySpeed || *wind.GustKt > surfaceWind {
			surfaceWind = *wind.GustKt
		}
		if hasSteadySpeed && *wind.GustKt > speed {
			gustSpread = *wind.GustKt - speed
		}
	}

	if (!hasSteadySpeed || wind.IsCalm || speed <= trigEpsilon) && !hasGust {
		return ComponentValues{
			SteadyUnknown: !hasSteadySpeed,
			SurfaceWindKt: surfaceWind,
			GustSpreadKt:  gustSpread,
		}
	}

	comp := ComponentValues{
		SteadyUnknown: !hasSteadySpeed,
		SurfaceWindKt: surfaceWind,
		GustSpreadKt:  gustSpread,
	}

	if hasSteadySpeed && !wind.IsCalm && speed > trigEpsilon {
		steady := sweepForSpeed(wind, runwayHeadingDeg, uncertaintyDeg, speed)
		comp.SteadyCrosswindKt = steady.maxCrosswind
		comp.CrosswindSide = steady.crosswindDir
		comp.SteadyHeadwindKt = steady.minHeadwind
		comp.SteadyTailwindKt = steady.maxTailwind
		comp.CrosswindDisplayKt = ceilKt(steady.maxCrosswind)
		comp.TailwindDisplayKt = ceilKt(steady.maxTailwind)
		comp.HeadwindDisplayKt = floorKt(steady.minHeadwind)
	}

	if wind.GustKt != nil {
		gust := sweepForSpeed(wind, runwayHeadingDeg, uncertaintyDeg, *wind.GustKt)
		gxw := gust.maxCrosswind
		gtw := gust.maxTailwind
		gxwDisp := ceilKt(gxw)
		gtwDisp := ceilKt(gtw)
		comp.GustCrosswindKt = &gxw
		comp.GustTailwindKt = &gtw
		comp.GustCrosswindDisplayKt = &gxwDisp
		comp.GustTailwindDisplayKt = &gtwDisp
		if comp.CrosswindSide == sideNone {
			comp.CrosswindSide = gust.crosswindDir
		}
	}
	return comp
}

func sweepForSpeed(wind WindInput, runwayHeadingDeg, uncertaintyDeg, speed float64) sweepExtrema {
	if wind.IsVariable || wind.DirTrueDeg == nil {
		return fullCircleSweep(speed)
	}

	dirSpan := twoFactor * uncertaintyDeg
	if dirSpan >= fullCircleDeg-trigEpsilon {
		return fullCircleSweep(speed)
	}
	dirStart := mod360(*wind.DirTrueDeg - runwayHeadingDeg - uncertaintyDeg)
	candidates := candidateAngles(dirStart, dirSpan)

	if wind.VarFromDeg != nil && wind.VarToDeg != nil {
		vSpan := variationSpan(*wind.VarFromDeg, *wind.VarToDeg)
		vTotal := vSpan + twoFactor*uncertaintyDeg
		if vTotal >= fullCircleDeg-trigEpsilon {
			return fullCircleSweep(speed)
		}
		vStart := mod360(*wind.VarFromDeg - runwayHeadingDeg - uncertaintyDeg)
		candidates = append(candidates, candidateAngles(vStart, vTotal)...)
	}

	for _, rng := range wind.ExtraVarRanges {
		rSpan := variationSpan(rng[0], rng[1])
		rTotal := rSpan + twoFactor*uncertaintyDeg
		if rTotal >= fullCircleDeg-trigEpsilon {
			return fullCircleSweep(speed)
		}
		rStart := mod360(rng[0] - runwayHeadingDeg - uncertaintyDeg)
		candidates = append(candidates, candidateAngles(rStart, rTotal)...)
	}

	return evaluateCandidates(candidates, speed)
}

// variationSpan is the arc of a wind variation. One without a span, such as 000V360, can be any direction.
func variationSpan(from, to float64) float64 {
	if span := mod360(to - from); span > 0 {
		return span
	}
	return fullCircleDeg
}

func fullCircleSweep(speed float64) sweepExtrema {
	return sweepExtrema{
		maxCrosswind: speed,
		crosswindDir: sideNone,
		maxTailwind:  speed,
		minHeadwind:  0,
	}
}

func candidateAngles(dStart, totalSpan float64) []float64 {
	const maxCandidates = 5
	out := make([]float64, 0, maxCandidates)
	out = append(out, dStart)
	if totalSpan > trigEpsilon {
		out = append(out, mod360(dStart+totalSpan))
		for _, crit := range [3]float64{rightAngleDeg, straightAngleDeg, threeQuarterDeg} {
			offset := mod360(crit - dStart)
			if offset <= totalSpan+trigEpsilon {
				out = append(out, crit)
			}
		}
	}
	return out
}

func evaluateCandidates(candidates []float64, speed float64) sweepExtrema {
	maxXW := -1.0
	maxTW := 0.0
	minHW := math.Inf(1)
	side := sideNone
	sideMixed := false

	for _, delta := range candidates {
		sinD, cosD := sinCosDeg(delta)
		signedXW := speed * sinD
		absXW := math.Abs(signedXW)
		signedHW := speed * cosD
		hw := math.Max(0, signedHW)
		tw := math.Max(0, -signedHW)

		if absXW > maxXW+trigEpsilon {
			maxXW = absXW
			side = sideFromSigned(signedXW)
			sideMixed = false
		} else if math.Abs(absXW-maxXW) <= trigEpsilon {
			candSide := sideFromSigned(signedXW)
			if candSide != side {
				sideMixed = true
			}
		}
		if tw > maxTW {
			maxTW = tw
		}
		if hw < minHW {
			minHW = hw
		}
	}

	if maxXW < 0 {
		maxXW = 0
	}
	if math.IsInf(minHW, 1) {
		minHW = 0
	}
	if sideMixed {
		side = sideNone
	}
	return sweepExtrema{
		maxCrosswind: maxXW,
		crosswindDir: side,
		maxTailwind:  maxTW,
		minHeadwind:  minHW,
	}
}

func sideFromSigned(signedXW float64) string {
	if signedXW > trigEpsilon {
		return sideRight
	}
	if signedXW < -trigEpsilon {
		return sideLeft
	}
	return sideNone
}
