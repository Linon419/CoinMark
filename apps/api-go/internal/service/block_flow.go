package service

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	blockFlowWindow     = 24 * time.Hour
	blockFlowMinBlocks  = 5   // below this many unhedged blocks the verdict is "insufficient"
	blockFlowBiasRatio  = 0.2 // |net| / gross above this is a directional lean
	blockFlowMaxPages   = 40  // cap for the 24h backfill (BTC needs ~20 pages); beyond it the window is shorter
	blockFlowOverlapMs  = 60_000
	blockFlowTopStructs = 10
)

// blockLeg is one option leg of a Deribit block trade.
type blockLeg struct {
	TradeID    string
	BlockID    string
	LegCount   int // total legs in the block, including futures legs not returned by kind=option
	Ts         int64
	Instrument string
	Direction  string // buy | sell, initiator side
	Amount     float64
	Price      float64 // in coin
	IV         float64 // percentage
	Index      float64
}

// BlockStructure is one block trade, with its option legs combined.
type BlockStructure struct {
	BlockID      string   `json:"block_id"`
	TimestampMs  int64    `json:"timestamp_ms"`
	Label        string   `json:"label"`
	Legs         []string `json:"legs"`
	PremiumUSD   float64  `json:"premium_usd"`
	NetDeltaCoin float64  `json:"net_delta_coin"`
	NetGammaCoin float64  `json:"net_gamma_coin"` // change in net delta (coins) for a 1% move
	NetThetaUSD  float64  `json:"net_theta_usd"`  // per calendar day
	NetVegaUSD   float64  `json:"net_vega_usd"`
	Hedged       bool     `json:"hedged"` // has futures legs we cannot see; excluded from direction
}

// BlockFlowSummary describes which way Deribit block traders leaned over the window.
type BlockFlowSummary struct {
	WindowHours     int              `json:"window_hours"`
	BlockCount      int              `json:"block_count"`  // blocks counted for direction (no futures legs)
	HedgedCount     int              `json:"hedged_count"` // blocks with futures legs; counted for vol only
	NetDeltaCoin    float64          `json:"net_delta_coin"`
	NetDeltaUSD     float64          `json:"net_delta_usd"`
	NetGammaCoin    float64          `json:"net_gamma_coin"` // change in net delta (coins) for a 1% move
	NetThetaUSD     float64          `json:"net_theta_usd"`  // per calendar day
	NetVegaUSD      float64          `json:"net_vega_usd"`
	Bias            string           `json:"bias"`      // bullish | bearish | neutral | insufficient
	VolBias         string           `json:"vol_bias"`  // long_vol | short_vol | neutral | insufficient
	TopShare        float64          `json:"top_share"` // largest block's share of gross |delta|
	BuyCallPremUSD  float64          `json:"buy_call_prem_usd"`
	SellCallPremUSD float64          `json:"sell_call_prem_usd"`
	BuyPutPremUSD   float64          `json:"buy_put_prem_usd"`
	SellPutPremUSD  float64          `json:"sell_put_prem_usd"`
	Structures      []BlockStructure `json:"structures"`
}

type parsedLeg struct {
	blockLeg
	expiry time.Time
	strike float64
	isCall bool
	sign   float64
}

// summarizeBlockFlow aggregates block legs traded within the window ending at now.
// sinceMs is when the fetched data starts (0 if it covers the whole window).
// Legs whose option has already expired are dropped, since they are no longer positions.
func summarizeBlockFlow(legs []blockLeg, now time.Time, sinceMs int64) *BlockFlowSummary {
	cutoff := now.Add(-blockFlowWindow).UnixMilli()
	coverFrom := max(cutoff, sinceMs)
	out := &BlockFlowSummary{WindowHours: int(math.Round(float64(now.UnixMilli()-coverFrom) / 3.6e6))}

	groups := map[string][]parsedLeg{}
	optionLegs := map[string]int{} // option legs per block before dropping expired ones
	for _, l := range legs {
		if l.Ts < cutoff {
			continue
		}
		optionLegs[l.BlockID]++
		exp, strike, isCall, ok := parseDeribitInstrument(l.Instrument)
		if !ok || !exp.After(now) {
			continue
		}
		sign := 1.0
		if l.Direction == "sell" {
			sign = -1.0
		}
		groups[l.BlockID] = append(groups[l.BlockID], parsedLeg{blockLeg: l, expiry: exp, strike: strike, isCall: isCall, sign: sign})
	}

	var grossDelta, grossVega, maxAbsDelta float64
	volCount := 0
	for id, g := range groups {
		sort.Slice(g, func(i, j int) bool { return g[i].Instrument < g[j].Instrument })
		st := BlockStructure{BlockID: id, TimestampMs: g[0].Ts, Hedged: g[0].LegCount > optionLegs[id]}
		for _, l := range g {
			tYears := l.expiry.Sub(time.UnixMilli(l.Ts)).Hours() / 24 / 365
			bs := BSPrice(l.Index, l.strike, tYears, l.IV/100, l.isCall)
			prem := l.Price * l.Amount * l.Index
			st.PremiumUSD += prem
			st.NetDeltaCoin += l.sign * bs.Delta * l.Amount
			st.NetGammaCoin += l.sign * bs.Gamma * l.Index * 0.01 * l.Amount
			st.NetThetaUSD += l.sign * bs.ThetaDay * l.Amount
			st.NetVegaUSD += l.sign * bs.Vega1Pct * l.Amount

			switch {
			case l.isCall && l.sign > 0:
				out.BuyCallPremUSD += prem
			case l.isCall:
				out.SellCallPremUSD += prem
			case l.sign > 0:
				out.BuyPutPremUSD += prem
			default:
				out.SellPutPremUSD += prem
			}
			side := "买"
			if l.sign < 0 {
				side = "卖"
			}
			st.Legs = append(st.Legs, fmt.Sprintf("%s %s ×%g", side, l.Instrument, l.Amount))
		}
		st.Label = labelBlockStructure(g)
		// Futures legs are not visible, so hedged blocks say nothing about direction,
		// but futures carry no gamma, theta or vega, so those still count.
		volCount++
		out.NetGammaCoin += st.NetGammaCoin
		out.NetThetaUSD += st.NetThetaUSD
		out.NetVegaUSD += st.NetVegaUSD
		grossVega += math.Abs(st.NetVegaUSD)
		if st.Hedged {
			st.Label += " + 期货对冲"
			out.HedgedCount++
		} else {
			out.BlockCount++
			out.NetDeltaCoin += st.NetDeltaCoin
			out.NetDeltaUSD += st.NetDeltaCoin * g[0].Index
			absDelta := math.Abs(st.NetDeltaCoin * g[0].Index)
			grossDelta += absDelta
			maxAbsDelta = math.Max(maxAbsDelta, absDelta)
		}
		st.PremiumUSD = math.Round(st.PremiumUSD)
		st.NetDeltaCoin = math.Round(st.NetDeltaCoin*100) / 100
		st.NetGammaCoin = math.Round(st.NetGammaCoin*100) / 100
		st.NetThetaUSD = math.Round(st.NetThetaUSD)
		st.NetVegaUSD = math.Round(st.NetVegaUSD)
		out.Structures = append(out.Structures, st)
	}

	out.Bias = leanLabel(out.NetDeltaUSD, grossDelta, out.BlockCount, "bullish", "bearish")
	out.VolBias = leanLabel(out.NetVegaUSD, grossVega, volCount, "long_vol", "short_vol")
	if grossDelta > 0 {
		out.TopShare = math.Round(maxAbsDelta/grossDelta*100) / 100
	}

	sort.Slice(out.Structures, func(i, j int) bool { return out.Structures[i].PremiumUSD > out.Structures[j].PremiumUSD })
	if len(out.Structures) > blockFlowTopStructs {
		out.Structures = out.Structures[:blockFlowTopStructs]
	}
	out.NetDeltaCoin = math.Round(out.NetDeltaCoin*100) / 100
	out.NetDeltaUSD = math.Round(out.NetDeltaUSD)
	out.NetGammaCoin = math.Round(out.NetGammaCoin*100) / 100
	out.NetThetaUSD = math.Round(out.NetThetaUSD)
	out.NetVegaUSD = math.Round(out.NetVegaUSD)
	out.BuyCallPremUSD = math.Round(out.BuyCallPremUSD)
	out.SellCallPremUSD = math.Round(out.SellCallPremUSD)
	out.BuyPutPremUSD = math.Round(out.BuyPutPremUSD)
	out.SellPutPremUSD = math.Round(out.SellPutPremUSD)
	return out
}

func leanLabel(net, gross float64, n int, pos, neg string) string {
	if n < blockFlowMinBlocks || gross <= 0 {
		return "insufficient"
	}
	r := net / gross
	if r > blockFlowBiasRatio {
		return pos
	}
	if r < -blockFlowBiasRatio {
		return neg
	}
	return "neutral"
}

// labelBlockStructure names common one- and two-leg option structures.
func labelBlockStructure(g []parsedLeg) string {
	if len(g) == 1 {
		l := g[0]
		side := "买"
		if l.sign < 0 {
			side = "卖"
		}
		if l.isCall {
			return side + " Call"
		}
		return side + " Put"
	}
	if len(g) != 2 {
		return fmt.Sprintf("多腿组合（%d 腿）", len(g))
	}
	label := labelTwoLegs(g[0], g[1])
	if g[0].Amount != g[1].Amount {
		label += fmt.Sprintf("（比例 %g:%g）", g[0].Amount, g[1].Amount)
	}
	return label
}

func labelTwoLegs(a, b parsedLeg) string {
	sameExp := a.expiry.Equal(b.expiry)
	switch {
	case a.isCall == b.isCall && a.sign != b.sign && sameExp && a.strike != b.strike:
		long, short := a, b
		if a.sign < 0 {
			long, short = b, a
		}
		if a.isCall {
			if long.strike < short.strike {
				return "牛市 Call 价差"
			}
			return "熊市 Call 价差"
		}
		if long.strike > short.strike {
			return "熊市 Put 价差"
		}
		return "牛市 Put 价差"
	case a.isCall == b.isCall && a.sign != b.sign && !sameExp:
		if a.strike == b.strike {
			return "日历价差"
		}
		return "对角价差"
	case a.isCall != b.isCall && a.sign != b.sign && sameExp:
		call := a
		if !a.isCall {
			call = b
		}
		if call.sign > 0 {
			return "风险逆转（看涨）"
		}
		return "风险逆转（看跌）"
	case a.isCall != b.isCall && a.sign == b.sign && sameExp:
		side := "买"
		if a.sign < 0 {
			side = "卖"
		}
		if a.strike == b.strike {
			return side + "跨式"
		}
		return side + "宽跨式"
	}
	return "多腿组合（2 腿）"
}

// updateBlockFlow keeps a rolling 24h buffer of block legs per currency and returns its summary.
// The first call backfills the whole window; later calls fetch only new trades.
func (s *CryptoOptionsService) updateBlockFlow(ctx context.Context, currency string, now time.Time) *BlockFlowSummary {
	s.flowMu.Lock()
	defer s.flowMu.Unlock()

	buf := s.flowLegs[currency]
	if buf == nil {
		buf = map[string]blockLeg{}
		s.flowLegs[currency] = buf
	}
	endMs := now.UnixMilli()
	startMs := now.Add(-blockFlowWindow).UnixMilli()
	backfill := true
	if last := s.flowLastTs[currency]; last > startMs {
		startMs = last - blockFlowOverlapMs
		backfill = false
	}
	legs, reachedMs, err := s.fetchBlockLegs(ctx, currency, startMs, endMs)
	for _, l := range legs {
		buf[l.TradeID] = l
	}
	if backfill {
		s.flowSince[currency] = reachedMs
	}
	if err == nil {
		s.flowLastTs[currency] = endMs
	}
	cutoff := now.Add(-blockFlowWindow).UnixMilli()
	all := make([]blockLeg, 0, len(buf))
	for id, l := range buf {
		if l.Ts < cutoff {
			delete(buf, id)
			continue
		}
		all = append(all, l)
	}
	return summarizeBlockFlow(all, now, s.flowSince[currency])
}

// fetchBlockLegs pages Deribit option trades in [startMs, endMs] and keeps block trade legs.
// end_timestamp is inclusive, so pages overlap at the boundary and are deduped by trade id.
// Pages run newest first; reachedMs is how far back the data goes. Hitting the page cap is
// not an error: the caller just gets a shorter window.
func (s *CryptoOptionsService) fetchBlockLegs(ctx context.Context, currency string, startMs, endMs int64) (legs []blockLeg, reachedMs int64, err error) {
	seen := map[string]blockLeg{}
	for page := 0; page < blockFlowMaxPages; page++ {
		u := fmt.Sprintf("https://www.deribit.com/api/v2/public/get_last_trades_by_currency_and_time?currency=%s&kind=option&start_timestamp=%d&end_timestamp=%d&count=1000&sorting=desc",
			currency, startMs, endMs)
		var resp struct {
			Result struct {
				HasMore bool `json:"has_more"`
				Trades  []struct {
					TradeID        string  `json:"trade_id"`
					Timestamp      int64   `json:"timestamp"`
					InstrumentName string  `json:"instrument_name"`
					Direction      string  `json:"direction"`
					Amount         float64 `json:"amount"`
					Price          float64 `json:"price"`
					IV             float64 `json:"iv"`
					IndexPrice     float64 `json:"index_price"`
					BlockTradeID   string  `json:"block_trade_id"`
					LegCount       int     `json:"block_trade_leg_count"`
				} `json:"trades"`
			} `json:"result"`
		}
		if err := fetchJSON(ctx, s.client, http.MethodGet, u, nil, nil, &resp); err != nil {
			return mapValues(seen), endMs, err
		}
		trades := resp.Result.Trades
		oldest := endMs
		for _, t := range trades {
			oldest = min(oldest, t.Timestamp)
			if t.BlockTradeID == "" || !strings.HasSuffix(t.InstrumentName, "-C") && !strings.HasSuffix(t.InstrumentName, "-P") {
				continue
			}
			seen[t.TradeID] = blockLeg{
				TradeID: t.TradeID, BlockID: t.BlockTradeID, LegCount: t.LegCount, Ts: t.Timestamp,
				Instrument: t.InstrumentName, Direction: t.Direction, Amount: t.Amount,
				Price: t.Price, IV: t.IV, Index: t.IndexPrice,
			}
		}
		if !resp.Result.HasMore || len(trades) == 0 {
			return mapValues(seen), startMs, nil
		}
		if oldest == endMs {
			// A full page shares one timestamp; step past it to avoid looping forever.
			oldest--
		}
		endMs = oldest
	}
	log.Printf("crypto options %s: block trades hit %d-page cap, window starts %s", currency, blockFlowMaxPages, time.UnixMilli(endMs).UTC().Format(time.RFC3339))
	return mapValues(seen), endMs, nil
}

func mapValues(m map[string]blockLeg) []blockLeg {
	out := make([]blockLeg, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
