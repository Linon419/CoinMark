package service

import (
	"fmt"
	"testing"
	"time"
)

var flowNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func flowLeg(block string, legCount int, inst, dir string, amount float64) blockLeg {
	return blockLeg{
		TradeID: block + "-" + inst, BlockID: block, LegCount: legCount,
		Ts: flowNow.Add(-time.Hour).UnixMilli(), Instrument: inst, Direction: dir,
		Amount: amount, Price: 0.02, IV: 50, Index: 100000,
	}
}

func findStructure(t *testing.T, s *BlockFlowSummary, id string) BlockStructure {
	t.Helper()
	for _, st := range s.Structures {
		if st.BlockID == id {
			return st
		}
	}
	t.Fatalf("structure %s not found", id)
	return BlockStructure{}
}

func TestLabelBlockStructure(t *testing.T) {
	cases := []struct {
		name string
		legs []blockLeg
		want string
	}{
		{"buy call", []blockLeg{flowLeg("B", 1, "BTC-25DEC26-110000-C", "buy", 10)}, "买 Call"},
		{"sell put", []blockLeg{flowLeg("B", 1, "BTC-25DEC26-90000-P", "sell", 10)}, "卖 Put"},
		{"bull call spread", []blockLeg{
			flowLeg("B", 2, "BTC-25DEC26-100000-C", "buy", 10),
			flowLeg("B", 2, "BTC-25DEC26-120000-C", "sell", 10),
		}, "牛市 Call 价差"},
		{"bear put spread", []blockLeg{
			flowLeg("B", 2, "BTC-25DEC26-100000-P", "buy", 10),
			flowLeg("B", 2, "BTC-25DEC26-80000-P", "sell", 10),
		}, "熊市 Put 价差"},
		{"bullish risk reversal", []blockLeg{
			flowLeg("B", 2, "BTC-25DEC26-120000-C", "buy", 10),
			flowLeg("B", 2, "BTC-25DEC26-80000-P", "sell", 10),
		}, "风险逆转（看涨）"},
		{"long straddle", []blockLeg{
			flowLeg("B", 2, "BTC-25DEC26-100000-C", "buy", 10),
			flowLeg("B", 2, "BTC-25DEC26-100000-P", "buy", 10),
		}, "买跨式"},
		{"calendar", []blockLeg{
			flowLeg("B", 2, "BTC-25DEC26-100000-C", "sell", 10),
			flowLeg("B", 2, "BTC-26MAR27-100000-C", "buy", 10),
		}, "日历价差"},
		{"diagonal", []blockLeg{
			flowLeg("B", 2, "BTC-25DEC26-100000-P", "sell", 10),
			flowLeg("B", 2, "BTC-26MAR27-90000-P", "buy", 10),
		}, "对角价差"},
		{"ratio call spread", []blockLeg{
			flowLeg("B", 2, "BTC-25DEC26-100000-C", "buy", 10),
			flowLeg("B", 2, "BTC-25DEC26-120000-C", "sell", 20),
		}, "牛市 Call 价差（比例 10:20）"},
	}
	for _, c := range cases {
		s := summarizeBlockFlow(c.legs, flowNow, 0)
		if got := findStructure(t, s, "B").Label; got != c.want {
			t.Errorf("%s: label %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSummarizeBlockFlowDirection(t *testing.T) {
	var legs []blockLeg
	// Five unhedged bullish blocks: bought calls and a bull call spread.
	for i := 0; i < 4; i++ {
		legs = append(legs, flowLeg(fmt.Sprintf("C%d", i), 1, "BTC-25DEC26-110000-C", "buy", 10))
	}
	legs = append(legs,
		flowLeg("S", 2, "BTC-25DEC26-100000-C", "buy", 10),
		flowLeg("S", 2, "BTC-25DEC26-120000-C", "sell", 10),
	)
	// A huge sold call with an unseen futures leg must not flip the verdict.
	legs = append(legs, flowLeg("H", 2, "BTC-25DEC26-100000-C", "sell", 5000))

	s := summarizeBlockFlow(legs, flowNow, 0)
	if s.BlockCount != 5 || s.HedgedCount != 1 {
		t.Fatalf("counts: blocks=%d hedged=%d, want 5 and 1", s.BlockCount, s.HedgedCount)
	}
	if s.Bias != "bullish" || s.NetDeltaCoin <= 0 {
		t.Fatalf("bias=%s netDelta=%v, want bullish and positive", s.Bias, s.NetDeltaCoin)
	}
	// The hedged block sold 5000 calls: no direction, but a clear short-vol trade.
	if s.VolBias != "short_vol" {
		t.Fatalf("vol bias=%s, want short_vol (hedged blocks count for vol)", s.VolBias)
	}
	h := findStructure(t, s, "H")
	if !h.Hedged || h.Label != "卖 Call + 期货对冲" {
		t.Fatalf("hedged block: %+v", h)
	}
	if s.SellCallPremUSD <= 0 || s.BuyCallPremUSD <= 0 {
		t.Fatalf("premium split not filled: %+v", s)
	}
}

func TestSummarizeBlockFlowInsufficientAndExpired(t *testing.T) {
	legs := []blockLeg{
		flowLeg("A", 1, "BTC-25DEC26-110000-C", "buy", 10),
		flowLeg("B", 1, "BTC-25DEC26-110000-C", "buy", 10),
	}
	expired := flowLeg("X", 1, "BTC-5DEC26-110000-C", "buy", 10) // expired 5 Dec 08:00 UTC
	old := flowLeg("O", 1, "BTC-25DEC26-110000-C", "buy", 10)
	old.Ts = flowNow.Add(-25 * time.Hour).UnixMilli()
	legs = append(legs, expired, old)

	s := summarizeBlockFlow(legs, flowNow, 0)
	if s.BlockCount != 2 {
		t.Fatalf("block count %d, want 2 (expired and out-of-window legs dropped)", s.BlockCount)
	}
	if s.Bias != "insufficient" || s.VolBias != "insufficient" {
		t.Fatalf("bias=%s vol=%s, want insufficient", s.Bias, s.VolBias)
	}
}

func TestSummarizeBlockFlowPartlyExpiredBlockIsNotHedged(t *testing.T) {
	legs := []blockLeg{
		flowLeg("D", 2, "BTC-5DEC26-90000-P", "sell", 10), // expired
		flowLeg("D", 2, "BTC-26MAR27-90000-P", "buy", 10),
	}
	s := summarizeBlockFlow(legs, flowNow, 0)
	d := findStructure(t, s, "D")
	if d.Hedged || s.HedgedCount != 0 || s.BlockCount != 1 {
		t.Fatalf("partly expired block treated as hedged: %+v, hedged=%d", d, s.HedgedCount)
	}
}

func TestSummarizeBlockFlowShortWindow(t *testing.T) {
	since := flowNow.Add(-6 * time.Hour).UnixMilli()
	if got := summarizeBlockFlow(nil, flowNow, since).WindowHours; got != 6 {
		t.Fatalf("window hours %d, want 6", got)
	}
	if got := summarizeBlockFlow(nil, flowNow, 0).WindowHours; got != 24 {
		t.Fatalf("window hours %d, want 24", got)
	}
}

func TestSummarizeBlockFlowGreeksSigns(t *testing.T) {
	// A bought ATM straddle: about delta-neutral, long gamma and vega, pays theta.
	legs := []blockLeg{
		flowLeg("S", 2, "BTC-25DEC26-100000-C", "buy", 10),
		flowLeg("S", 2, "BTC-25DEC26-100000-P", "buy", 10),
	}
	st := findStructure(t, summarizeBlockFlow(legs, flowNow, 0), "S")
	if st.NetGammaCoin <= 0 || st.NetVegaUSD <= 0 || st.NetThetaUSD >= 0 {
		t.Fatalf("straddle greeks: gamma=%v vega=%v theta=%v", st.NetGammaCoin, st.NetVegaUSD, st.NetThetaUSD)
	}
	if st.NetDeltaCoin > 2 || st.NetDeltaCoin < -2 {
		t.Fatalf("ATM straddle delta %v, want near 0", st.NetDeltaCoin)
	}
}
