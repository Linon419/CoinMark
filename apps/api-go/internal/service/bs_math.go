package service

import "math"

const (
	usRiskFreeRate = 0.043 // ~4.3% US Treasury benchmark for US equity Black-Scholes
	minOptionTYear = 1.0 / (365.0 * 24.0 * 4.0) // 15-minute floor for 0DTE gamma stability
)

func normPDF(x float64) float64 {
	return math.Exp(-0.5*x*x) / math.Sqrt(2*math.Pi)
}

func normCDF(x float64) float64 {
	return 0.5 * (1.0 + math.Erf(x/math.Sqrt2))
}

type BSResult struct {
	Price     float64
	Intrinsic float64
	TimeValue float64
	Delta     float64
	Gamma     float64
	ThetaDay  float64 // per calendar day
	Vega1Pct  float64 // per +1% (0.01) IV move
}

// BSPrice computes Black-76 / Black-Scholes with r=0 (standard for crypto forwards/options).
func BSPrice(spot, strike, tYears, sigma float64, isCall bool) BSResult {
	return BSPriceWithRate(spot, strike, tYears, sigma, 0.0, isCall)
}

// BSPriceWithRate computes European Black-Scholes value and Greeks with risk-free rate r.
func BSPriceWithRate(spot, strike, tYears, sigma, r float64, isCall bool) BSResult {
	var intr float64
	if isCall {
		intr = math.Max(spot-strike, 0)
	} else {
		intr = math.Max(strike-spot, 0)
	}
	if spot <= 0 || strike <= 0 || tYears <= 1e-7 || sigma <= 1e-4 {
		delta := 0.0
		if isCall && spot > strike {
			delta = 1.0
		} else if !isCall && spot < strike {
			delta = -1.0
		}
		return BSResult{Price: intr, Intrinsic: intr, TimeValue: 0, Delta: delta}
	}

	sqrtT := math.Sqrt(tYears)
	volSqrtT := sigma * sqrtT
	d1 := (math.Log(spot/strike) + (r+0.5*sigma*sigma)*tYears) / volSqrtT
	d2 := d1 - volSqrtT

	disc := math.Exp(-r * tYears)
	nd1 := normPDF(d1)

	var price, delta, thetaYear float64
	if isCall {
		price = spot*normCDF(d1) - strike*disc*normCDF(d2)
		delta = normCDF(d1)
		thetaYear = -(spot*nd1*sigma)/(2.0*sqrtT) - r*strike*disc*normCDF(d2)
	} else {
		price = strike*disc*normCDF(-d2) - spot*normCDF(-d1)
		delta = normCDF(d1) - 1.0
		thetaYear = -(spot*nd1*sigma)/(2.0*sqrtT) + r*strike*disc*normCDF(-d2)
	}
	gamma := nd1 / (spot * volSqrtT)
	vega := spot * nd1 * sqrtT * 0.01 // per 1% IV change

	return BSResult{
		Price:     price,
		Intrinsic: intr,
		TimeValue: price - intr,
		Delta:     delta,
		Gamma:     gamma,
		ThetaDay:  thetaYear / 365.0,
		Vega1Pct:  vega,
	}
}

// gexContract represents unified inputs for both current GEX and Gamma Flip grid solving.
type gexContract struct {
	Strike       float64
	IsCall       bool
	OI           float64
	IV           float64 // decimal, e.g. 0.80
	TYears       float64
	Multiplier   float64 // 1 for crypto, 100 for US equities
	RiskFreeRate float64
	ForwardRatio float64 // per-expiry forward/spot ratio (1.0 if spot-priced)
}

type StrikeGEX struct {
	Strike  float64 `json:"strike"`
	CallGEX float64 `json:"call_gex"`
	PutGEX  float64 `json:"put_gex"`
	NetGEX  float64 `json:"net_gex"`
	CallOI  float64 `json:"call_oi"`
	PutOI   float64 `json:"put_oi"`
}

func contractGEXAtSpot(c gexContract, spot float64) float64 {
	if c.OI <= 0 || c.IV <= 0.01 || c.TYears <= 0 || spot <= 0 {
		return 0
	}
	effSpot := spot
	if c.ForwardRatio > 0 {
		effSpot = spot * c.ForwardRatio
	}
	tEff := math.Max(c.TYears, minOptionTYear)
	g := BSPriceWithRate(effSpot, c.Strike, tEff, c.IV, c.RiskFreeRate, c.IsCall).Gamma
	// Dealer GEX ($ per 1% spot move): +Call, -Put
	gex := g * c.OI * c.Multiplier * spot * spot * 0.01
	if !c.IsCall {
		return -gex
	}
	return gex
}

// computeTotalNetGEXAtSpot computes aggregate dealer Net GEX ($ per 1% spot move) at hypothetical spot S.
func computeTotalNetGEXAtSpot(contracts []gexContract, s float64) float64 {
	var total float64
	for _, c := range contracts {
		total += contractGEXAtSpot(c, s)
	}
	return total
}

// findGammaFlip scans a fine spot grid around current spot to find the nearest zero-crossing of Net GEX.
func findGammaFlip(contracts []gexContract, spot float64) *float64 {
	if spot <= 0 || len(contracts) == 0 {
		return nil
	}
	const steps = 72
	lo := spot * 0.72
	hi := spot * 1.28
	step := (hi - lo) / float64(steps)

	prevS := lo
	prevG := computeTotalNetGEXAtSpot(contracts, prevS)
	var bestFlip *float64
	bestDist := math.MaxFloat64

	for i := 1; i <= steps; i++ {
		curS := lo + float64(i)*step
		curG := computeTotalNetGEXAtSpot(contracts, curS)
		if (prevG <= 0 && curG >= 0) || (prevG >= 0 && curG <= 0) {
			var flip float64
			if math.Abs(curG-prevG) < 1e-9 {
				flip = 0.5 * (prevS + curS)
			} else {
				flip = prevS + (0-prevG)*(curS-prevS)/(curG-prevG)
			}
			dist := math.Abs(flip - spot)
			if dist < bestDist {
				bestDist = dist
				v := math.Round(flip*100) / 100
				bestFlip = &v
			}
		}
		prevS = curS
		prevG = curG
	}
	return bestFlip
}

func computeMaxPain(contracts []gexContract) float64 {
	if len(contracts) == 0 {
		return 0
	}
	strikeSet := map[float64]struct{}{}
	for _, c := range contracts {
		if c.OI > 0 {
			strikeSet[c.Strike] = struct{}{}
		}
	}
	bestStrike := 0.0
	bestPain := math.MaxFloat64
	for cand := range strikeSet {
		var pain float64
		for _, c := range contracts {
			if c.OI <= 0 {
				continue
			}
			if c.IsCall && cand > c.Strike {
				pain += (cand - c.Strike) * c.OI * c.Multiplier
			} else if !c.IsCall && cand < c.Strike {
				pain += (c.Strike - cand) * c.OI * c.Multiplier
			}
		}
		if pain < bestPain {
			bestPain = pain
			bestStrike = cand
		}
	}
	return bestStrike
}
