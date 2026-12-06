package service

import (
	"math"
	"math/rand"
	"testing"
)

func TestBSPriceAndGreeks(t *testing.T) {
	// Crypto r=0 Put-Call parity: C - P = S - K
	call := BSPrice(52000, 50000, 30.0/365.0, 0.70, true)
	put := BSPrice(52000, 50000, 30.0/365.0, 0.70, false)
	if math.Abs((call.Price-put.Price)-2000) > 1e-6 {
		t.Fatalf("r=0 put-call parity violated: C=%.4f P=%.4f", call.Price, put.Price)
	}

	// US equity r=0.043 Put-Call parity: C - P = S - K*exp(-rT)
	T := 60.0 / 365.0
	r := 0.043
	cUS := BSPriceWithRate(500, 500, T, 0.25, r, true)
	pUS := BSPriceWithRate(500, 500, T, 0.25, r, false)
	expected := 500 - 500*math.Exp(-r*T)
	if math.Abs((cUS.Price-pUS.Price)-expected) > 1e-6 {
		t.Fatalf("r=%.3f put-call parity violated: got %.6f want %.6f", r, cUS.Price-pUS.Price, expected)
	}
}

func TestParseOCCOptionEDTAndEST(t *testing.T) {
	// December (EST = UTC-5) -> 16:00 ET = 21:00 UTC
	expW, strike, isCall, ok := parseOCCOption("SPY261218P00700000", "SPY")
	if !ok || isCall || strike != 700 || expW.Format("2006-01-02 15:04") != "2026-12-18 21:00" {
		t.Fatalf("unexpected winter EST parse: exp=%v strike=%v isCall=%v ok=%v", expW, strike, isCall, ok)
	}

	// July (EDT = UTC-4) -> 16:00 ET = 20:00 UTC
	expS, strikeS, isCallS, okS := parseOCCOption("SPY260717C00750000", "SPY")
	if !okS || !isCallS || strikeS != 750 || expS.Format("2006-01-02 15:04") != "2026-07-17 20:00" {
		t.Fatalf("unexpected summer EDT parse: exp=%v strike=%v isCall=%v ok=%v", expS, strikeS, isCallS, okS)
	}

	// Adjusted mini symbol must be rejected
	if _, _, _, ok := parseOCCOption("B1SPY261204C00695000", "SPY"); ok {
		t.Fatalf("expected adjusted B1SPY option to be rejected")
	}
}

func TestParseDeribitInstrument(t *testing.T) {
	exp, strike, isCall, ok := parseDeribitInstrument("BTC-18DEC26-52000-P")
	if !ok || isCall || strike != 52000 || exp.Format("2006-01-02 15:04") != "2026-12-18 08:00" {
		t.Fatalf("unexpected Deribit parse: exp=%v strike=%v isCall=%v ok=%v", exp, strike, isCall, ok)
	}
}

func TestUnifiedGEXAndGammaFlipConsistency(t *testing.T) {
	contracts := []gexContract{
		{Strike: 450, IsCall: false, OI: 5000, IV: 0.25, TYears: 30.0 / 365.0, Multiplier: 100, RiskFreeRate: usRiskFreeRate, ForwardRatio: 1},
		{Strike: 550, IsCall: true, OI: 5000, IV: 0.25, TYears: 30.0 / 365.0, Multiplier: 100, RiskFreeRate: usRiskFreeRate, ForwardRatio: 1},
	}
	spot := 500.0
	flip := findGammaFlip(contracts, spot)
	if flip == nil {
		t.Fatalf("expected gamma flip to be found")
	}
	// GEX at flip must be ~0, and sign above/below flip must match
	gAbove := computeTotalNetGEXAtSpot(contracts, *flip+5)
	gBelow := computeTotalNetGEXAtSpot(contracts, *flip-5)
	if !(gAbove > 0 && gBelow < 0) {
		t.Fatalf("expected positive GEX above flip and negative below flip: above=%.2f below=%.2f flip=%.2f", gAbove, gBelow, *flip)
	}
}

func TestComputePortfolioPayoffExactButterflyAndSpread(t *testing.T) {
	// 1. Tight Long Call Butterfly: +1 95C @6, -2 100C @3, +1 105C @1 (multiplier=1)
	// Net debit = 6 - 6 + 1 = $1. Exact MaxProfit at K=100 is (5 - 1) = $4; exact MaxLoss = -$1; breakevens = [96, 104].
	bfLegs := []OptionLegEval{
		{OptionLegInput: OptionLegInput{Expiry: "2026-12-18", Strike: 95, Type: "C", Side: "buy", Quantity: 1, EntryPrice: 6}, Multiplier: 1, DTE: 14, IV: 30},
		{OptionLegInput: OptionLegInput{Expiry: "2026-12-18", Strike: 100, Type: "C", Side: "sell", Quantity: 2, EntryPrice: 3}, Multiplier: 1, DTE: 14, IV: 30},
		{OptionLegInput: OptionLegInput{Expiry: "2026-12-18", Strike: 105, Type: "C", Side: "buy", Quantity: 1, EntryPrice: 1}, Multiplier: 1, DTE: 14, IV: 30},
	}
	bf := computePortfolioPayoff(bfLegs, 100, -1.0, 0.5, 0)
	if bf.MaxProfitUSD == nil || math.Abs(*bf.MaxProfitUSD-4.0) > 1e-6 {
		t.Fatalf("butterfly exact MaxProfit expected 4.0, got %v", bf.MaxProfitUSD)
	}
	if bf.MaxLossUSD == nil || math.Abs(*bf.MaxLossUSD-(-1.0)) > 1e-6 {
		t.Fatalf("butterfly exact MaxLoss expected -1.0, got %v", bf.MaxLossUSD)
	}
	if len(bf.Breakevens) != 2 || math.Abs(bf.Breakevens[0]-96) > 1e-4 || math.Abs(bf.Breakevens[1]-104) > 1e-4 {
		t.Fatalf("butterfly exact breakevens expected [96 104], got %v", bf.Breakevens)
	}

	// 2. Uncapped Long Call: +1 100C @5 -> MaxProfit nil, MaxLoss -5, BE [105]
	lcLegs := []OptionLegEval{
		{OptionLegInput: OptionLegInput{Expiry: "2026-12-18", Strike: 100, Type: "C", Side: "buy", Quantity: 1, EntryPrice: 5}, Multiplier: 1, DTE: 14, IV: 30},
	}
	lc := computePortfolioPayoff(lcLegs, 100, -5.0, 0, 0)
	if lc.MaxProfitUSD != nil {
		t.Fatalf("long call MaxProfit should be nil (uncapped), got %v", *lc.MaxProfitUSD)
	}
	if lc.MaxLossUSD == nil || math.Abs(*lc.MaxLossUSD-(-5.0)) > 1e-6 {
		t.Fatalf("long call MaxLoss expected -5, got %v", lc.MaxLossUSD)
	}
	if len(lc.Breakevens) != 1 || math.Abs(lc.Breakevens[0]-105) > 1e-4 {
		t.Fatalf("long call BE expected [105], got %v", lc.Breakevens)
	}
}

func TestComputePortfolioPayoffCrossExpiry(t *testing.T) {
	// Calendar Call Spread: sell near 7D 100C @2, buy far 37D 100C @5 (net debit $3)
	// At S=100 on near expiry (T_min=7D), near leg settles to 0 while far leg still has 30D BS time value > 3!
	calLegs := []OptionLegEval{
		{OptionLegInput: OptionLegInput{Expiry: "2026-12-12", Strike: 100, Type: "C", Side: "sell", Quantity: 1, EntryPrice: 2}, Multiplier: 1, DTE: 7, IV: 50},
		{OptionLegInput: OptionLegInput{Expiry: "2027-01-11", Strike: 100, Type: "C", Side: "buy", Quantity: 1, EntryPrice: 5}, Multiplier: 1, DTE: 37, IV: 50},
	}
	cal := computePortfolioPayoff(calLegs, 100, -3.0, 0, 0)
	if !cal.IsCrossExpiry {
		t.Fatalf("expected IsCrossExpiry=true")
	}
	if cal.MaxProfitUSD == nil || *cal.MaxProfitUSD <= 0 {
		t.Fatalf("expected positive MaxProfit at near expiry due to far leg time value, got %v", cal.MaxProfitUSD)
	}
}

func TestDetectSqueezeFire(t *testing.T) {
	sq := squeezeBar{isSq: true, close: 100, bbTop: 101, bbBot: 99}
	in := squeezeBar{close: 100, bbTop: 102, bbBot: 98} // released, close inside the bands
	up := squeezeBar{close: 103, bbTop: 102, bbBot: 98}
	down := squeezeBar{close: 97, bbTop: 102, bbBot: 98}
	rep := func(b squeezeBar, n int) []squeezeBar {
		out := make([]squeezeBar, n)
		for i := range out {
			out[i] = b
		}
		return out
	}
	seq := func(parts ...[]squeezeBar) []squeezeBar {
		var out []squeezeBar
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	cases := []struct {
		name    string
		bars    []squeezeBar
		fire    string
		fireIdx int
	}{
		{"breakout on release bar", seq(rep(sq, 5), rep(up, 1)), "up", 5},
		{"breakdown on second bar after release", seq(rep(sq, 6), rep(in, 1), rep(down, 1)), "down", 7},
		{"release fizzled, later breakout ignored", seq(rep(sq, 5), rep(in, 2), rep(up, 1)), "none", -1},
		{"squeeze too short to arm", seq(rep(sq, 4), rep(up, 1)), "none", -1},
		{"re-squeeze keeps it armed", seq(rep(sq, 5), rep(in, 1), rep(sq, 1), rep(up, 1)), "up", 7},
	}
	for _, c := range cases {
		fire, idx := detectSqueezeFire(c.bars)
		if fire != c.fire || idx != c.fireIdx {
			t.Errorf("%s: fire=%s idx=%d, want %s %d", c.name, fire, idx, c.fire, c.fireIdx)
		}
	}
}

func TestSqueezeFlagMatchesWidthRatio(t *testing.T) {
	// BB inside KC must mean the same thing as "BB narrower than KC". With different midlines
	// (SMA vs EMA) a trending market breaks that.
	rng := rand.New(rand.NewSource(7))
	var candles []squeezeCandle
	px := 100.0
	for i := 0; i < 400; i++ {
		px *= 1 + 0.004*rng.NormFloat64() + 0.0015 // drift so the midlines would separate
		half := px * (0.002 + 0.006*rng.Float64())
		candles = append(candles, squeezeCandle{closeTime: int64(i), high: px + half, low: px - half, close: px})
	}
	checked := 0
	for k := 60; k <= len(candles); k++ {
		st := evaluate4HSqueeze("TESTUSDT", candles[:k])
		if math.Abs(st.SqueezeRatio-1) < 0.002 {
			continue // too close to call after rounding
		}
		checked++
		if st.IsSqueeze != (st.SqueezeRatio < 1) {
			t.Fatalf("bar %d: is_squeeze=%v but ratio=%.3f", k, st.IsSqueeze, st.SqueezeRatio)
		}
	}
	if checked < 300 {
		t.Fatalf("only %d bars checked", checked)
	}
}

func TestEvaluate4HSqueezeReportsMissingData(t *testing.T) {
	st := evaluate4HSqueeze("TESTUSDT", make([]squeezeCandle, 10))
	if st.Error == "" {
		t.Fatal("short candle history should set an error, not look like a calm market")
	}
}

func TestRealizedVol4H(t *testing.T) {
	// Closes alternate 100 -> 101 -> 100 ...: each 4H log return is +/-ln(1.01).
	var candles []squeezeCandle
	for i := 0; i < 50; i++ {
		c := 100.0
		if i%2 == 1 {
			c = 101
		}
		candles = append(candles, squeezeCandle{close: c})
	}
	got := realizedVol4H(candles, 42)
	// 42 returns of +/-r with mean ~0: sample std = r*sqrt(42/41); annualize by sqrt(6*365).
	r := math.Log(1.01)
	want := r * math.Sqrt(42.0/41.0) * math.Sqrt(6*365) * 100
	if math.Abs(got-want) > 0.05 {
		t.Fatalf("rv %.2f, want %.2f", got, want)
	}
	flat := []squeezeCandle{{close: 100}, {close: 100}, {close: 100}, {close: 100}}
	if v := realizedVol4H(flat, 42); v != 0 {
		t.Fatalf("flat prices rv %.2f, want 0", v)
	}
}

func TestTermInversionChangedOnlyOnFlip(t *testing.T) {
	state := map[string]bool{}
	steps := []struct {
		inverted bool
		want     bool
	}{
		{true, false}, // first observation: baseline only
		{true, false}, // still inverted: no repeat alert
		{false, true}, // recovered
		{false, false},
		{true, true}, // inverted again
	}
	for i, s := range steps {
		if got := termInversionChanged(state, "BTC", s.inverted); got != s.want {
			t.Fatalf("step %d: changed=%v, want %v", i, got, s.want)
		}
	}
	if termInversionChanged(state, "ETH", true) {
		t.Fatal("ETH baseline must not alert")
	}
}
