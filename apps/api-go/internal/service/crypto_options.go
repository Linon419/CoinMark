package service

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

type TermStructurePoint struct {
	Expiry string  `json:"expiry"` // YYYY-MM-DD
	DTE    float64 `json:"dte"`
	ATMIV  float64 `json:"atm_iv"` // percentage e.g. 65.4
	Skew25 float64 `json:"skew_25"` // 25D Put IV - 25D Call IV (percentage points)
	MovePct float64 `json:"move_pct"` // 1-sigma expected move to expiry, % of spot (ATM IV * sqrt(DTE/365))
	CallOI float64 `json:"call_oi"`
	PutOI  float64 `json:"put_oi"`
}

type CryptoBlockTrade struct {
	TimestampMs int64   `json:"timestamp_ms"`
	Instrument  string  `json:"instrument"`
	Expiry      string  `json:"expiry"`
	Strike      float64 `json:"strike"`
	Type        string  `json:"type"`      // C | P
	Direction   string  `json:"direction"` // buy | sell
	Amount      float64 `json:"amount"`
	PriceCoin   float64 `json:"price_coin"`
	PremiumUSD  float64 `json:"premium_usd"`
	IV          float64 `json:"iv"`
	IndexPrice  float64 `json:"index_price"`
	IsBlock     bool    `json:"is_block"`
}

type Squeeze4HStatus struct {
	Symbol        string  `json:"symbol"`
	LastCloseTime int64   `json:"last_close_time"`
	ClosePrice    float64 `json:"close_price"`
	BBWPercent    float64 `json:"bbw_percent"`   // (bbTop - bbBot) / bbMid * 100
	SqueezeRatio  float64 `json:"squeeze_ratio"` // BB width / KC width
	IsSqueeze     bool    `json:"is_squeeze"`
	SqueezeBars   int     `json:"squeeze_bars"`
	Level         string  `json:"level"` // normal | L1 | L2
	Fire          string  `json:"fire"`  // none | up | down
	FireAgoBars   int     `json:"fire_ago_bars"`
	BBTop         float64 `json:"bb_top"`
	BBMid         float64 `json:"bb_mid"`
	BBBot         float64 `json:"bb_bot"`
	IsChokeBBW    bool    `json:"is_choke_bbw"`    // BBW% <= 1.8%
	FireCloseTime int64   `json:"fire_close_time"` // close time of the bar that fired, 0 if none
	Error         string  `json:"error,omitempty"` // set when klines could not be loaded
}

type DVOLPoint struct {
	TS    int64   `json:"ts"`
	Value float64 `json:"value"`
}

type CryptoOptionsRadar struct {
	Currency         string               `json:"currency"` // BTC | ETH
	UpdatedTS        int64                `json:"updated_ts"`
	SpotPrice        float64              `json:"spot_price"`
	TotalNetGEX      float64              `json:"total_net_gex"` // USD per 1% spot move
	GEXRegime        string               `json:"gex_regime"`    // positive | negative
	GammaFlip        *float64             `json:"gamma_flip"`
	PutWall          float64              `json:"put_wall"`
	CallWall         float64              `json:"call_wall"`
	MaxPain          float64              `json:"max_pain"`
	MaxPainExpiry    string               `json:"max_pain_expiry"`
	TotalCallOI      float64              `json:"total_call_oi"`
	TotalPutOI       float64              `json:"total_put_oi"`
	PutCallOIRatio   float64              `json:"put_call_oi_ratio"`
	StrikeGEX        []StrikeGEX          `json:"strike_gex"`
	DVOLCurrent      float64              `json:"dvol_current"`
	DVOLPercentile90 float64              `json:"dvol_percentile_90"`
	DVOLMin90        float64              `json:"dvol_min_90"`
	DVOLMax90        float64              `json:"dvol_max_90"`
	DVOLCheap        bool                 `json:"dvol_cheap"`
	DVOLSeries       []DVOLPoint          `json:"dvol_series"`
	Squeeze4H        Squeeze4HStatus      `json:"squeeze_4h"`
	RV7D             float64              `json:"rv_7d"`  // realized vol from 4H closes, annualized %
	RV30D            float64              `json:"rv_30d"` // compare with DVOL (30-day implied vol)
	SweetSpot        bool                 `json:"sweet_spot"`
	TermStructure    []TermStructurePoint `json:"term_structure"`
	FrontIV          float64              `json:"front_iv"`
	BackIV           float64              `json:"back_iv"`
	TermInverted     bool                 `json:"term_inverted"`
	Skew25Front      float64              `json:"skew_25_front"`
	Skew25Back       float64              `json:"skew_25_back"`
	LargeTrades      []CryptoBlockTrade   `json:"large_trades"`
	BlockFlow        *BlockFlowSummary    `json:"block_flow"`
	Signals          []string             `json:"signals"`
}

type CryptoOptionsService struct {
	client  *http.Client
	mu      sync.RWMutex
	cache   map[string]*CryptoOptionsRadar
	sf      singleflight.Group
	onAlert func(ctx context.Context, radar *CryptoOptionsRadar)

	flowMu     sync.Mutex
	flowLegs   map[string]map[string]blockLeg // currency -> trade id -> leg
	flowLastTs map[string]int64
	flowSince  map[string]int64 // where the backfilled data starts, if short of the full window
}

func NewCryptoOptionsService() *CryptoOptionsService {
	return &CryptoOptionsService{
		client: newHTTPClient(25 * time.Second),
		cache:  make(map[string]*CryptoOptionsRadar),

		flowLegs:   make(map[string]map[string]blockLeg),
		flowLastTs: make(map[string]int64),
		flowSince:  make(map[string]int64),
	}
}

func (s *CryptoOptionsService) SetOnAlert(fn func(ctx context.Context, radar *CryptoOptionsRadar)) {
	s.onAlert = fn
}

func (s *CryptoOptionsService) Start(ctx context.Context) {
	go func() {
		s.RefreshAll(ctx)
		ticker := time.NewTicker(3 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.RefreshAll(ctx)
			}
		}
	}()
}

func (s *CryptoOptionsService) RefreshAll(ctx context.Context) {
	for _, cur := range []string{"BTC", "ETH"} {
		radar, err := s.FetchRadar(ctx, cur)
		if err != nil {
			log.Printf("crypto options %s refresh failed: %v", cur, err)
			continue
		}
		s.mu.Lock()
		s.cache[cur] = radar
		s.mu.Unlock()
		if s.onAlert != nil {
			s.onAlert(ctx, radar)
		}
	}
}

func (s *CryptoOptionsService) GetRadar(ctx context.Context, currency string, forceRefresh bool) (*CryptoOptionsRadar, error) {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur != "BTC" && cur != "ETH" {
		cur = "BTC"
	}

	s.mu.RLock()
	cached := s.cache[cur]
	s.mu.RUnlock()

	now := time.Now().Unix()
	if cached != nil {
		// Enforce 15s cooldown even on forceRefresh to protect upstream APIs
		if !forceRefresh && now-cached.UpdatedTS < 240 {
			return cached, nil
		}
		if forceRefresh && now-cached.UpdatedTS < 15 {
			return cached, nil
		}
	}

	v, err, _ := s.sf.Do(cur, func() (any, error) {
		radar, err := s.FetchRadar(ctx, cur)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.cache[cur] = radar
		s.mu.Unlock()
		return radar, nil
	})
	if err != nil {
		if cached != nil {
			return cached, nil
		}
		return nil, err
	}
	return v.(*CryptoOptionsRadar), nil
}

type deribitBookSummary struct {
	InstrumentName  string  `json:"instrument_name"`
	OpenInterest    float64 `json:"open_interest"`
	MarkIV          float64 `json:"mark_iv"`
	MarkPrice       float64 `json:"mark_price"`
	UnderlyingPrice float64 `json:"underlying_price"`
	BidPrice        float64 `json:"bid_price"`
	AskPrice        float64 `json:"ask_price"`
	Volume          float64 `json:"volume"`
}

func parseDeribitInstrument(name string) (expiry time.Time, strike float64, isCall bool, ok bool) {
	parts := strings.Split(name, "-")
	if len(parts) != 4 {
		return time.Time{}, 0, false, false
	}
	t, err := time.Parse("2Jan06", parts[1])
	if err != nil {
		return time.Time{}, 0, false, false
	}
	expiry = time.Date(t.Year(), t.Month(), t.Day(), 8, 0, 0, 0, time.UTC)
	k, err := strconv.ParseFloat(parts[2], 64)
	if err != nil || k <= 0 {
		return time.Time{}, 0, false, false
	}
	if parts[3] == "C" {
		return expiry, k, true, true
	}
	if parts[3] == "P" {
		return expiry, k, false, true
	}
	return time.Time{}, 0, false, false
}

func (s *CryptoOptionsService) FetchRadar(ctx context.Context, currency string) (*CryptoOptionsRadar, error) {
	now := time.Now().UTC()
	var (
		wg          sync.WaitGroup
		bookResp    struct{ Result []deribitBookSummary `json:"result"` }
		bookErr     error
		indexResp   struct {
			Result struct {
				IndexPrice float64 `json:"index_price"`
			} `json:"result"`
		}
		dvolSeries  []DVOLPoint
		dvolCur     float64
		dvolPct     float64
		dvolMin     float64
		dvolMax     float64
		squeeze4H   Squeeze4HStatus
		candles4H   []squeezeCandle
		largeTrades []CryptoBlockTrade
		blockFlow   *BlockFlowSummary
	)

	wg.Add(6)
	go func() {
		defer wg.Done()
		u := fmt.Sprintf("https://www.deribit.com/api/v2/public/get_book_summary_by_currency?currency=%s&kind=option", currency)
		bookErr = fetchJSON(ctx, s.client, http.MethodGet, u, nil, nil, &bookResp)
	}()
	go func() {
		defer wg.Done()
		idxName := strings.ToLower(currency) + "_usd"
		u := fmt.Sprintf("https://www.deribit.com/api/v2/public/get_index_price?index_name=%s", idxName)
		_ = fetchJSON(ctx, s.client, http.MethodGet, u, nil, nil, &indexResp)
	}()
	go func() {
		defer wg.Done()
		dvolSeries, dvolCur, dvolPct, dvolMin, dvolMax = s.fetchDVOL(ctx, currency)
	}()
	go func() {
		defer wg.Done()
		squeeze4H, candles4H = s.fetch4HSqueeze(ctx, currency+"USDT")
	}()
	go func() {
		defer wg.Done()
		largeTrades = s.fetchLargeOptionTrades(ctx, currency)
	}()
	go func() {
		defer wg.Done()
		blockFlow = s.updateBlockFlow(ctx, currency, now)
	}()
	wg.Wait()

	if bookErr != nil {
		return nil, fmt.Errorf("deribit book summary: %w", bookErr)
	}
	if len(bookResp.Result) == 0 {
		return nil, fmt.Errorf("deribit returned empty option chain for %s", currency)
	}

	// Spot reference: prefer Deribit spot index price, fallback to nearest-expiry median or Binance spot
	spot := indexResp.Result.IndexPrice
	if spot <= 0 {
		var nearUnderlyings []float64
		for _, b := range bookResp.Result {
			exp, _, _, ok := parseDeribitInstrument(b.InstrumentName)
			if !ok || b.UnderlyingPrice <= 0 {
				continue
			}
			dte := exp.Sub(now).Hours() / 24.0
			if dte > 0 && dte <= 14 {
				nearUnderlyings = append(nearUnderlyings, b.UnderlyingPrice)
			}
		}
		if len(nearUnderlyings) > 0 {
			sort.Float64s(nearUnderlyings)
			spot = nearUnderlyings[len(nearUnderlyings)/2]
		}
	}
	if spot <= 0 && squeeze4H.ClosePrice > 0 {
		spot = squeeze4H.ClosePrice
	}
	if spot <= 0 {
		return nil, fmt.Errorf("no valid spot price for %s", currency)
	}

	type expBucket struct {
		expiryStr  string
		dte        float64
		contracts  []gexContract
		callOI     float64
		putOI      float64
		atmIV      float64
		atmDist    float64
		put25IV    float64
		put25Dist  float64
		call25IV   float64
		call25Dist float64
	}

	expMap := map[string]*expBucket{}
	strikeMap := map[float64]*StrikeGEX{}
	allContracts := make([]gexContract, 0, len(bookResp.Result))
	var totalNetGEX, totalCallOI, totalPutOI float64

	for _, b := range bookResp.Result {
		exp, strike, isCall, ok := parseDeribitInstrument(b.InstrumentName)
		if !ok || exp.Before(now) {
			continue
		}
		dte := exp.Sub(now).Hours() / 24.0
		tYears := math.Max(dte/365.0, minOptionTYear)
		ivDec := b.MarkIV / 100.0
		if ivDec <= 0.01 {
			continue
		}

		// Use Deribit's own per-expiry forward price (Black-76) for accurate far-month Greeks & ATM/25D selection
		fwd := b.UnderlyingPrice
		if fwd <= 0 {
			fwd = spot
		}
		fwdRatio := fwd / spot
		bs := BSPrice(fwd, strike, tYears, ivDec, isCall)

		c := gexContract{
			Strike:       strike,
			IsCall:       isCall,
			OI:           b.OpenInterest,
			IV:           ivDec,
			TYears:       tYears,
			Multiplier:   1.0,
			RiskFreeRate: 0.0,
			ForwardRatio: fwdRatio,
		}
		allContracts = append(allContracts, c)

		// Compute GEX through the exact unified helper used by findGammaFlip
		gexSigned := contractGEXAtSpot(c, spot)
		st := strikeMap[strike]
		if st == nil {
			st = &StrikeGEX{Strike: strike}
			strikeMap[strike] = st
		}
		if isCall {
			st.CallGEX += gexSigned
			st.NetGEX += gexSigned
			st.CallOI += b.OpenInterest
			totalCallOI += b.OpenInterest
			totalNetGEX += gexSigned
		} else {
			st.PutGEX += gexSigned
			st.NetGEX += gexSigned
			st.PutOI += b.OpenInterest
			totalPutOI += b.OpenInterest
			totalNetGEX += gexSigned
		}

		expKey := exp.Format("2006-01-02")
		eb := expMap[expKey]
		if eb == nil {
			eb = &expBucket{
				expiryStr:  expKey,
				dte:        dte,
				atmDist:    math.MaxFloat64,
				put25Dist:  math.MaxFloat64,
				call25Dist: math.MaxFloat64,
			}
			expMap[expKey] = eb
		}
		eb.contracts = append(eb.contracts, c)
		if isCall {
			eb.callOI += b.OpenInterest
		} else {
			eb.putOI += b.OpenInterest
		}

		// ATM IV closest to this expiry's forward price
		distATM := math.Abs(strike - fwd)
		if distATM < eb.atmDist && b.MarkIV > 0 {
			eb.atmDist = distATM
			eb.atmIV = b.MarkIV
		}
		// 25D Put & Call IV with liquidity check
		hasQuote := b.OpenInterest > 0 || b.BidPrice > 0 || b.AskPrice > 0
		if hasQuote && b.MarkIV > 0 {
			if !isCall {
				d := math.Abs(math.Abs(bs.Delta) - 0.25)
				if d < eb.put25Dist {
					eb.put25Dist = d
					eb.put25IV = b.MarkIV
				}
			} else {
				d := math.Abs(bs.Delta - 0.25)
				if d < eb.call25Dist {
					eb.call25Dist = d
					eb.call25IV = b.MarkIV
				}
			}
		}
	}

	// Put Wall is the biggest put GEX at or below spot (support), Call Wall the biggest call GEX
	// at or above spot (resistance). In-the-money strikes are big only because of old positioning.
	var putWall, callWall, maxPutWallMag, maxCallWallMag float64
	var maxAbsGEX float64
	for _, st := range strikeMap {
		if st.Strike >= spot*0.50 && st.Strike <= spot*1.50 {
			if st.Strike <= spot && math.Abs(st.PutGEX) > maxPutWallMag {
				maxPutWallMag = math.Abs(st.PutGEX)
				putWall = st.Strike
			}
			if st.Strike >= spot && st.CallGEX > maxCallWallMag {
				maxCallWallMag = st.CallGEX
				callWall = st.Strike
			}
			if a := math.Abs(st.NetGEX); a > maxAbsGEX {
				maxAbsGEX = a
			}
		}
	}
	hiBound := math.Max(spot*1.35, callWall*1.02)
	loBound := math.Min(spot*0.65, putWall*0.98)
	minSigGEX := maxAbsGEX * 0.015 // filter tiny $500-step noise strikes so major walls stand out cleanly
	strikeList := make([]StrikeGEX, 0, len(strikeMap))
	for _, st := range strikeMap {
		if st.Strike >= loBound && st.Strike <= hiBound {
			if math.Abs(st.NetGEX) >= minSigGEX || (st.CallOI+st.PutOI) >= 500 || st.Strike == putWall || st.Strike == callWall {
				strikeList = append(strikeList, *st)
			}
		}
	}
	sort.Slice(strikeList, func(i, j int) bool { return strikeList[i].Strike < strikeList[j].Strike })

	termList := make([]TermStructurePoint, 0, len(expMap))
	var maxPainExp *expBucket
	var maxPainExpOI float64
	for _, eb := range expMap {
		if eb.atmIV <= 0 {
			continue
		}
		skew := 0.0
		// Require both legs to be within 0.12 delta of 0.25 to prevent illiquid garbage skew
		if eb.put25Dist <= 0.12 && eb.call25Dist <= 0.12 && eb.put25IV > 0 && eb.call25IV > 0 {
			skew = math.Round((eb.put25IV-eb.call25IV)*100) / 100
		}
		termList = append(termList, TermStructurePoint{
			Expiry: eb.expiryStr,
			DTE:    math.Round(eb.dte*10) / 10,
			ATMIV:  math.Round(eb.atmIV*100) / 100,
			Skew25: skew,
			MovePct: math.Round(eb.atmIV*math.Sqrt(math.Max(eb.dte, 0)/365)*100) / 100,
			CallOI: math.Round(eb.callOI*10) / 10,
			PutOI:  math.Round(eb.putOI*10) / 10,
		})
		if eb.dte >= 1 && eb.dte <= 35 {
			tot := eb.callOI + eb.putOI
			if tot > maxPainExpOI {
				maxPainExpOI = tot
				maxPainExp = eb
			}
		}
	}
	sort.Slice(termList, func(i, j int) bool { return termList[i].DTE < termList[j].DTE })

	var maxPain float64
	var maxPainExpiry string
	if maxPainExp != nil {
		maxPain = computeMaxPain(maxPainExp.contracts)
		maxPainExpiry = maxPainExp.expiryStr
	}

	var frontIV, backIV, skewFront, skewBack float64
	if len(termList) > 0 {
		frontIdx := 0
		for i, tp := range termList {
			if tp.DTE >= 1.5 && tp.DTE <= 10 {
				frontIdx = i
				break
			}
		}
		backIdx := len(termList) - 1
		bestBackDist := math.MaxFloat64
		for i, tp := range termList {
			if tp.DTE >= 18 && tp.DTE <= 70 {
				d := math.Abs(tp.DTE - 30)
				if d < bestBackDist {
					bestBackDist = d
					backIdx = i
				}
			}
		}
		frontIV = termList[frontIdx].ATMIV
		skewFront = termList[frontIdx].Skew25
		backIV = termList[backIdx].ATMIV
		skewBack = termList[backIdx].Skew25
	}
	termInverted := frontIV > 0 && backIV > 0 && frontIV > backIV+1.5

	gammaFlip := findGammaFlip(allContracts, spot)
	gexRegime := "positive"
	if totalNetGEX < 0 {
		gexRegime = "negative"
	}

	pcRatio := 0.0
	if totalCallOI > 0 {
		pcRatio = math.Round((totalPutOI/totalCallOI)*100) / 100
	}

	dvolCheap := dvolCur > 0 && (dvolCur <= 48 || dvolPct <= 30)
	sweetSpot := dvolCheap && (squeeze4H.Level == "L2" || squeeze4H.Fire != "none")

	var signals []string
	if gexRegime == "negative" {
		signals = append(signals, "负 GEX 加速区（做市商助涨杀跌，易出大单边）")
	} else {
		signals = append(signals, "正 GEX 稳盘区（做市商高抛低吸压波动）")
	}
	if termInverted {
		signals = append(signals, fmt.Sprintf("IV 期限倒挂（近端 %.1f%% > 远端 %.1f%%，门票偏贵）", frontIV, backIV))
	}
	if squeeze4H.Fire == "up" {
		signals = append(signals, "4H 挤压实体向上破轨点火")
	} else if squeeze4H.Fire == "down" {
		signals = append(signals, "4H 挤压实体向下破轨点火")
	} else if squeeze4H.Level == "L2" {
		signals = append(signals, fmt.Sprintf("4H L2 极端压缩蓄力（%d根，BBW %.2f%%）", squeeze4H.SqueezeBars, squeeze4H.BBWPercent))
	} else if squeeze4H.Level == "L1" {
		signals = append(signals, fmt.Sprintf("4H L1 波动收口蓄力（%d根）", squeeze4H.SqueezeBars))
	}
	if sweetSpot {
		signals = append(signals, "低 DVOL + 4H 挤压/破轨：买方波动率埋伏甜点")
	}
	if math.Abs(skewFront) >= 8 {
		if skewFront > 0 {
			signals = append(signals, fmt.Sprintf("近端 Put Skew 偏陡 (+%.1f%%，恐慌避险买盘重)", skewFront))
		} else {
			signals = append(signals, fmt.Sprintf("近端 Call Skew 反超 (%.1f%%，追涨抢 Call 情绪重)", skewFront))
		}
	}

	return &CryptoOptionsRadar{
		Currency:         currency,
		UpdatedTS:        now.Unix(),
		SpotPrice:        math.Round(spot*100) / 100,
		TotalNetGEX:      math.Round(totalNetGEX),
		GEXRegime:        gexRegime,
		GammaFlip:        gammaFlip,
		PutWall:          putWall,
		CallWall:         callWall,
		MaxPain:          maxPain,
		MaxPainExpiry:    maxPainExpiry,
		TotalCallOI:      math.Round(totalCallOI*10) / 10,
		TotalPutOI:       math.Round(totalPutOI*10) / 10,
		PutCallOIRatio:   pcRatio,
		StrikeGEX:        strikeList,
		DVOLCurrent:      math.Round(dvolCur*100) / 100,
		DVOLPercentile90: math.Round(dvolPct*10) / 10,
		DVOLMin90:        math.Round(dvolMin*100) / 100,
		DVOLMax90:        math.Round(dvolMax*100) / 100,
		DVOLCheap:        dvolCheap,
		DVOLSeries:       dvolSeries,
		Squeeze4H:        squeeze4H,
		RV7D:             realizedVol4H(candles4H, 7*6),
		RV30D:            realizedVol4H(candles4H, 30*6),
		SweetSpot:        sweetSpot,
		TermStructure:    termList,
		FrontIV:          frontIV,
		BackIV:           backIV,
		TermInverted:     termInverted,
		Skew25Front:      skewFront,
		Skew25Back:       skewBack,
		LargeTrades:      largeTrades,
		BlockFlow:        blockFlow,
		Signals:          signals,
	}, nil
}

func (s *CryptoOptionsService) fetchDVOL(ctx context.Context, currency string) (series []DVOLPoint, cur, pct, minV, maxV float64) {
	endMs := time.Now().UnixMilli()
	startMs := time.Now().AddDate(0, 0, -90).UnixMilli()
	u := fmt.Sprintf("https://www.deribit.com/api/v2/public/get_volatility_index_data?currency=%s&resolution=43200&start_timestamp=%d&end_timestamp=%d",
		currency, startMs, endMs)
	var resp struct {
		Result struct {
			Data [][]float64 `json:"data"`
		} `json:"result"`
	}
	if err := fetchJSON(ctx, s.client, http.MethodGet, u, nil, nil, &resp); err != nil {
		return nil, 0, 0, 0, 0
	}
	data := resp.Result.Data
	if len(data) == 0 {
		return nil, 0, 0, 0, 0
	}
	series = make([]DVOLPoint, 0, len(data))
	minV = math.MaxFloat64
	maxV = -math.MaxFloat64
	for _, row := range data {
		if len(row) < 5 {
			continue
		}
		ts := int64(row[0] / 1000)
		val := row[4]
		series = append(series, DVOLPoint{TS: ts, Value: math.Round(val*100) / 100})
		if val < minV {
			minV = val
		}
		if val > maxV {
			maxV = val
		}
	}
	if len(series) == 0 {
		return nil, 0, 0, 0, 0
	}
	cur = series[len(series)-1].Value
	lessOrEq := 0
	for _, p := range series {
		if p.Value <= cur {
			lessOrEq++
		}
	}
	pct = float64(lessOrEq) / float64(len(series)) * 100.0
	return series, cur, pct, minV, maxV
}

type squeezeCandle struct {
	closeTime int64
	high      float64
	low       float64
	close     float64
}

// evaluate4HSqueeze runs the V79 non-repainting BB/KC squeeze + release-window fire state machine.
func evaluate4HSqueeze(symbol string, candles []squeezeCandle) Squeeze4HStatus {
	out := Squeeze4HStatus{Symbol: symbol, Level: "normal", Fire: "none", FireAgoBars: -1}
	if len(candles) < 25 {
		out.Error = "4H K 线不足，无法计算"
		return out
	}
	liveClose := candles[len(candles)-1].close
	closed := candles[:len(candles)-1]
	n := len(closed)
	const period = 20

	tr := make([]float64, n)
	for i := 0; i < n; i++ {
		hl := closed[i].high - closed[i].low
		if i == 0 {
			tr[i] = hl
		} else {
			hc := math.Abs(closed[i].high - closed[i-1].close)
			lc := math.Abs(closed[i].low - closed[i-1].close)
			tr[i] = math.Max(hl, math.Max(hc, lc))
		}
	}
	atr := make([]float64, n)
	atr[0] = tr[0]
	for i := 1; i < n; i++ {
		if i < period {
			var sum float64
			for j := 0; j <= i; j++ {
				sum += tr[j]
			}
			atr[i] = sum / float64(i+1)
		} else {
			atr[i] = (atr[i-1]*float64(period-1) + tr[i]) / float64(period)
		}
	}

	squeezeBars := 0
	bars := make([]squeezeBar, n)
	var lastBBTop, lastBBMid, lastBBBot, lastBBW, lastRatio float64
	var lastIsSq bool
	lastLevel := "normal"

	for i := period - 1; i < n; i++ {
		var sum float64
		for j := i - period + 1; j <= i; j++ {
			sum += closed[j].close
		}
		mid := sum / float64(period)
		var vsum float64
		for j := i - period + 1; j <= i; j++ {
			d := closed[j].close - mid
			vsum += d * d
		}
		sd := math.Sqrt(vsum / float64(period))
		bbTop := mid + 2.0*sd
		bbBot := mid - 2.0*sd
		// Keltner shares the Bollinger midline (TTM convention), so "BB inside KC" is purely a width test.
		kcTop := mid + 1.5*atr[i]
		kcBot := mid - 1.5*atr[i]

		bbW := bbTop - bbBot
		kcW := kcTop - kcBot
		bbwPct := 0.0
		if mid > 0 {
			bbwPct = bbW / mid * 100.0
		}
		ratio := 1.0
		if kcW > 0 {
			ratio = bbW / kcW
		}
		isSq := bbTop < kcTop && bbBot > kcBot
		bars[i] = squeezeBar{isSq: isSq, close: closed[i].close, bbTop: bbTop, bbBot: bbBot}
		if isSq {
			squeezeBars++
		} else {
			squeezeBars = 0
		}

		lvl := "normal"
		if squeezeBars >= 5 && ratio <= 0.80 {
			lvl = "L2"
		} else if squeezeBars >= 5 {
			lvl = "L1"
		}

		lastBBTop = bbTop
		lastBBMid = mid
		lastBBBot = bbBot
		lastBBW = bbwPct
		lastRatio = ratio
		lastIsSq = isSq
		lastLevel = lvl
	}

	fire := "none"
	fireAgo := -1
	var fireCloseTime int64
	if lastFire, lastFireIdx := detectSqueezeFire(bars[period-1:]); lastFireIdx >= 0 {
		lastFireIdx += period - 1
		if n-1-lastFireIdx <= 3 {
			fire = lastFire
			fireAgo = n - 1 - lastFireIdx
			fireCloseTime = closed[lastFireIdx].closeTime
		}
	}

	return Squeeze4HStatus{
		Symbol:        symbol,
		LastCloseTime: closed[n-1].closeTime,
		ClosePrice:    liveClose,
		BBWPercent:    math.Round(lastBBW*100) / 100,
		SqueezeRatio:  math.Round(lastRatio*1000) / 1000,
		IsSqueeze:     lastIsSq,
		SqueezeBars:   squeezeBars,
		Level:         lastLevel,
		Fire:          fire,
		FireAgoBars:   fireAgo,
		BBTop:         math.Round(lastBBTop*100) / 100,
		BBMid:         math.Round(lastBBMid*100) / 100,
		BBBot:         math.Round(lastBBBot*100) / 100,
		IsChokeBBW:    lastBBW > 0 && lastBBW <= 1.8,
		FireCloseTime: fireCloseTime,
	}
}

type squeezeBar struct {
	isSq                bool
	close, bbTop, bbBot float64
}

// detectSqueezeFire runs the release-window state machine: a squeeze of at least 5 bars arms it, and
// a close outside the Bollinger Bands on the release bar or the bar after fires. If neither breaks out
// the setup is dropped, so an old squeeze cannot fire much later. Returns the last fire and its index.
func detectSqueezeFire(bars []squeezeBar) (string, int) {
	fire, fireIdx := "none", -1
	squeezeBars, sinceRelease := 0, 0
	armed := false
	for i, b := range bars {
		if b.isSq {
			squeezeBars++
			sinceRelease = 0
			if squeezeBars >= 5 {
				armed = true
			}
			continue
		}
		squeezeBars = 0
		if !armed {
			continue
		}
		sinceRelease++
		switch {
		case b.close > b.bbTop:
			fire, fireIdx, armed = "up", i, false
		case b.close < b.bbBot:
			fire, fireIdx, armed = "down", i, false
		case sinceRelease >= 2:
			armed = false
		}
	}
	return fire, fireIdx
}

func (s *CryptoOptionsService) fetch4HSqueeze(ctx context.Context, symbol string) (Squeeze4HStatus, []squeezeCandle) {
	out := Squeeze4HStatus{Symbol: symbol, Level: "normal", Fire: "none", FireAgoBars: -1}
	u := fmt.Sprintf("https://fapi.binance.com/fapi/v1/klines?symbol=%s&interval=4h&limit=200", symbol)
	var raw [][]any
	if err := fetchJSON(ctx, s.client, http.MethodGet, u, nil, nil, &raw); err != nil || len(raw) < 30 {
		log.Printf("crypto options %s: 4h klines unavailable (n=%d): %v", symbol, len(raw), err)
		out.Error = "币安 4H K 线拉取失败"
		return out, nil
	}

	parseF := func(v any) float64 {
		switch x := v.(type) {
		case string:
			f, _ := strconv.ParseFloat(x, 64)
			return f
		case float64:
			return x
		default:
			return 0
		}
	}
	candles := make([]squeezeCandle, 0, len(raw))
	for _, r := range raw {
		if len(r) < 7 {
			continue
		}
		candles = append(candles, squeezeCandle{
			closeTime: int64(parseF(r[6])),
			high:      parseF(r[2]),
			low:       parseF(r[3]),
			close:     parseF(r[4]),
		})
	}
	return evaluate4HSqueeze(symbol, candles), candles
}

// realizedVol4H returns annualized realized volatility (%) over the last `bars` closed 4H
// candles (the last candle is still forming and is skipped). Crypto trades 24/7: 6 bars a day.
func realizedVol4H(candles []squeezeCandle, bars int) float64 {
	if len(candles) < 3 {
		return 0
	}
	closed := candles[:len(candles)-1]
	if len(closed) > bars+1 {
		closed = closed[len(closed)-bars-1:]
	}
	var rets []float64
	for i := 1; i < len(closed); i++ {
		if closed[i-1].close > 0 && closed[i].close > 0 {
			rets = append(rets, math.Log(closed[i].close/closed[i-1].close))
		}
	}
	if len(rets) < 2 {
		return 0
	}
	var mean float64
	for _, r := range rets {
		mean += r
	}
	mean /= float64(len(rets))
	var v float64
	for _, r := range rets {
		v += (r - mean) * (r - mean)
	}
	std := math.Sqrt(v / float64(len(rets)-1))
	return math.Round(std*math.Sqrt(6*365)*100*100) / 100
}

func (s *CryptoOptionsService) fetchLargeOptionTrades(ctx context.Context, currency string) []CryptoBlockTrade {
	u := fmt.Sprintf("https://www.deribit.com/api/v2/public/get_last_trades_by_currency?currency=%s&kind=option&count=250&include_old=true", currency)
	var resp struct {
		Result struct {
			Trades []struct {
				Timestamp      int64   `json:"timestamp"`
				InstrumentName string  `json:"instrument_name"`
				Direction      string  `json:"direction"`
				Amount         float64 `json:"amount"`
				Price          float64 `json:"price"`
				IV             float64 `json:"iv"`
				IndexPrice     float64 `json:"index_price"`
				BlockTradeID   string  `json:"block_trade_id"`
			} `json:"trades"`
		} `json:"result"`
	}
	if err := fetchJSON(ctx, s.client, http.MethodGet, u, nil, nil, &resp); err != nil {
		return nil
	}

	trades := make([]CryptoBlockTrade, 0, 30)
	for _, t := range resp.Result.Trades {
		exp, strike, isCall, ok := parseDeribitInstrument(t.InstrumentName)
		if !ok {
			continue
		}
		premUSD := t.Amount * t.Price * t.IndexPrice
		isBlock := t.BlockTradeID != ""
		minPrem := 20000.0
		if currency == "ETH" {
			minPrem = 10000.0
		}
		if !isBlock && premUSD < minPrem {
			continue
		}
		typ := "P"
		if isCall {
			typ = "C"
		}
		trades = append(trades, CryptoBlockTrade{
			TimestampMs: t.Timestamp,
			Instrument:  t.InstrumentName,
			Expiry:      exp.Format("2006-01-02"),
			Strike:      strike,
			Type:        typ,
			Direction:   t.Direction,
			Amount:      t.Amount,
			PriceCoin:   t.Price,
			PremiumUSD:  math.Round(premUSD),
			IV:          math.Round(t.IV*10) / 10,
			IndexPrice:  math.Round(t.IndexPrice*100) / 100,
			IsBlock:     isBlock,
		})
	}
	sort.Slice(trades, func(i, j int) bool {
		if trades[i].IsBlock != trades[j].IsBlock {
			return trades[i].IsBlock
		}
		return trades[i].PremiumUSD > trades[j].PremiumUSD
	})
	if len(trades) > 25 {
		trades = trades[:25]
	}
	return trades
}
