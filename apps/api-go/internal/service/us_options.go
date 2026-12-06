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

	"coinmark/api-go/internal/repo/sqlite"
)

var (
	cboeHeaders = map[string]string{
		"Referer": "https://www.cboe.com/",
		"Origin":  "https://www.cboe.com",
	}
	nyLocation = func() *time.Location {
		loc, err := time.LoadLocation("America/New_York")
		if err != nil {
			return time.FixedZone("EST", -5*3600)
		}
		return loc
	}()
)

type USOptionContract struct {
	Option       string  `json:"option"`
	Expiry       string  `json:"expiry"`
	DTE          float64 `json:"dte"`
	Strike       float64 `json:"strike"`
	Type         string  `json:"type"` // C | P
	Bid          float64 `json:"bid"`
	Ask          float64 `json:"ask"`
	Mid          float64 `json:"mid"`
	Last         float64 `json:"last"`
	Volume       float64 `json:"volume"`
	OpenInterest float64 `json:"open_interest"`
	VolOIRatio   float64 `json:"vol_oi_ratio"`
	PremiumUSD   float64 `json:"premium_usd"`
	IV           float64 `json:"iv"` // percentage e.g. 52.3
	Delta        float64 `json:"delta"`
	Gamma        float64 `json:"gamma"`
	Theta        float64 `json:"theta"`
	Vega         float64 `json:"vega"`
	PremShare    float64 `json:"prem_share"`     // % of the ticker's total traded option premium
	Side         string  `json:"side,omitempty"` // buy | sell | mid, inferred from last vs bid/ask
}

type USTickerSummary struct {
	Symbol        string   `json:"symbol"`
	UpdatedTS     int64    `json:"updated_ts"`
	LastTradeTime string   `json:"last_trade_time"`
	SpotPrice     float64  `json:"spot_price"`
	ChangePct     float64  `json:"change_pct"`
	IV30          float64  `json:"iv30"`
	IV30Change    float64  `json:"iv30_change"`
	RV10D         float64  `json:"rv_10d"`        // realized vol over the last 10 sessions, %
	RV21D         float64  `json:"rv_21d"`        // realized vol over the last 21 sessions, %
	TotalNetGEX   float64  `json:"total_net_gex"` // USD per 1% spot move
	GEXRegime     string   `json:"gex_regime"`    // positive | negative
	GammaFlip     *float64 `json:"gamma_flip"`
	PutWall       float64  `json:"put_wall"`
	CallWall      float64  `json:"call_wall"`
	MaxPain       float64  `json:"max_pain"`
	MaxPainExpiry string   `json:"max_pain_expiry"`
	FrontIV       float64  `json:"front_iv"`
	BackIV        float64  `json:"back_iv"`
	TermInverted  bool     `json:"term_inverted"`
	Skew25        float64  `json:"skew_25"`
	TotalCallVol  float64  `json:"total_call_vol"`
	TotalPutVol   float64  `json:"total_put_vol"`
	PCVolRatio    float64  `json:"pc_vol_ratio"`
	PCOIRatio     float64  `json:"pc_oi_ratio"`
	UOACount      int      `json:"uoa_count"`
	TopUOAPremUSD float64  `json:"top_uoa_prem_usd"`
	Signals       []string `json:"signals"`
	Error         string   `json:"error,omitempty"`
}

type USTickerDetail struct {
	USTickerSummary
	StrikeGEX     []StrikeGEX          `json:"strike_gex"`
	TermStructure []TermStructurePoint `json:"term_structure"`
	UOAContracts  []USOptionContract   `json:"uoa_contracts"`
}

type USVIXSnapshot struct {
	Price     float64 `json:"price"`
	ChangePct float64 `json:"change_pct"`
	UpdatedTS int64   `json:"updated_ts"`
}

type USScanPayload struct {
	UpdatedTS int64             `json:"updated_ts"`
	IsSyncing bool              `json:"is_syncing"`
	VIX       *USVIXSnapshot    `json:"vix,omitempty"`
	Watchlist []string          `json:"watchlist"`
	Items     []USTickerSummary `json:"items"`
}

type USOptionsService struct {
	store       *sqlite.Store
	client      *http.Client
	defaultList []string
	mu          sync.RWMutex
	isSyncing   bool
	details     map[string]*USTickerDetail
	vix         *USVIXSnapshot
	lastScanTS  int64
	sf          singleflight.Group
	onAlert     func(ctx context.Context, detail *USTickerDetail)
	histMu      sync.Mutex
	hist        map[string]usHistCache
}

type dailyClose struct {
	Date  string  `json:"date"`
	Close float64 `json:"close"`
}

type usHistCache struct {
	closes    []dailyClose
	fetchedAt time.Time
}

const (
	usUOAMinDTE          = 3.0  // 1-2 day contracts always show huge Vol/OI because they are new
	usUOAMinAbsDelta     = 0.15 // below this: lottery tickets
	usUOAMaxAbsDelta     = 0.70 // above this: stock replacement, dividend and box trades
	usUOAConcMinPremUSD  = 1e6
	usUOAConcMinSharePct = 2.0 // one contract took at least this share of all premium traded
	usHistTTL            = 6 * time.Hour
)

func NewUSOptionsService(store *sqlite.Store, defaultWatchlistCSV string) *USOptionsService {
	var def []string
	for _, s := range strings.Split(defaultWatchlistCSV, ",") {
		if t := sanitizeUSTicker(s); t != "" {
			def = append(def, t)
		}
	}
	if len(def) == 0 {
		def = []string{"SPY", "QQQ", "IBIT", "NVDA", "TSLA", "AAPL", "MSFT", "META", "AMZN", "AMD", "COIN", "MSTR"}
	}
	return &USOptionsService{
		store:       store,
		client:      newHTTPClient(25 * time.Second),
		defaultList: def,
		details:     make(map[string]*USTickerDetail),
		hist:        make(map[string]usHistCache),
	}
}

func (s *USOptionsService) SetOnAlert(fn func(ctx context.Context, detail *USTickerDetail)) {
	s.onAlert = fn
}

func sanitizeUSTicker(raw string) string {
	t := strings.ToUpper(strings.TrimSpace(raw))
	if t == "" || len(t) > 10 {
		return ""
	}
	for _, ch := range t {
		if !((ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_') {
			return ""
		}
	}
	return t
}

func (s *USOptionsService) GetWatchlist(ctx context.Context) []string {
	var saved []string
	if ok, err := GetSettingJSON(ctx, s.store, "us_options_watchlist", &saved); err == nil && ok && len(saved) > 0 {
		return saved
	}
	out := make([]string, len(s.defaultList))
	copy(out, s.defaultList)
	return out
}

func (s *USOptionsService) SetWatchlist(ctx context.Context, tickers []string) ([]string, error) {
	seen := map[string]bool{}
	clean := make([]string, 0, len(tickers))
	for _, raw := range tickers {
		t := sanitizeUSTicker(raw)
		if t != "" && !seen[t] {
			seen[t] = true
			clean = append(clean, t)
		}
	}
	if len(clean) == 0 {
		return nil, fmt.Errorf("watchlist cannot be empty")
	}
	if len(clean) > 30 {
		clean = clean[:30]
	}
	if err := SetSettingJSON(ctx, s.store, "us_options_watchlist", clean); err != nil {
		return nil, err
	}
	return clean, nil
}

func (s *USOptionsService) Start(ctx context.Context) {
	go func() {
		s.TriggerScan(ctx, true)
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// Outside the session the delayed chain does not change; scan hourly.
				s.mu.RLock()
				last := s.lastScanTS
				s.mu.RUnlock()
				if !usMarketActive(time.Now()) && time.Now().Unix()-last < 3600 {
					continue
				}
				s.TriggerScan(ctx, true)
			}
		}
	}()
}

func (s *USOptionsService) TriggerScan(ctx context.Context, blocking bool) bool {
	s.mu.Lock()
	if s.isSyncing || (!blocking && time.Now().Unix()-s.lastScanTS < 15) {
		s.mu.Unlock()
		return false
	}
	s.isSyncing = true
	s.mu.Unlock()

	run := func() {
		defer func() {
			s.mu.Lock()
			s.isSyncing = false
			s.lastScanTS = time.Now().Unix()
			s.mu.Unlock()
		}()

		watchlist := s.GetWatchlist(ctx)
		log.Printf("us options: scanning %d tickers...", len(watchlist))

		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup

		wg.Add(1)
		go func() {
			defer wg.Done()
			if vix, err := s.fetchVIX(ctx); err == nil {
				s.mu.Lock()
				s.vix = vix
				s.mu.Unlock()
			}
		}()

		for _, sym := range watchlist {
			wg.Add(1)
			sem <- struct{}{}
			go func(ticker string) {
				defer wg.Done()
				defer func() { <-sem }()
				detail, err := s.FetchTicker(ctx, ticker)
				if err != nil {
					log.Printf("us options %s failed: %v", ticker, err)
					return
				}
				s.mu.Lock()
				s.details[ticker] = detail
				s.mu.Unlock()
				if s.onAlert != nil {
					s.onAlert(ctx, detail)
				}
			}(sym)
		}
		wg.Wait()
		log.Printf("us options: scan completed (%d tickers)", len(watchlist))
	}

	if blocking {
		run()
	} else {
		go run()
	}
	return true
}

func (s *USOptionsService) GetScan(ctx context.Context) *USScanPayload {
	watchlist := s.GetWatchlist(ctx)
	s.mu.RLock()
	defer s.mu.RUnlock()

	items := make([]USTickerSummary, 0, len(watchlist))
	for _, sym := range watchlist {
		if d, ok := s.details[sym]; ok && d != nil {
			items = append(items, d.USTickerSummary)
		} else {
			items = append(items, USTickerSummary{Symbol: sym})
		}
	}
	return &USScanPayload{
		UpdatedTS: s.lastScanTS,
		IsSyncing: s.isSyncing,
		VIX:       s.vix,
		Watchlist: watchlist,
		Items:     items,
	}
}

func (s *USOptionsService) GetTickerDetail(ctx context.Context, rawSym string, forceRefresh bool) (*USTickerDetail, error) {
	sym := sanitizeUSTicker(rawSym)
	if sym == "" {
		return nil, fmt.Errorf("invalid ticker symbol")
	}

	s.mu.RLock()
	cached := s.details[sym]
	s.mu.RUnlock()

	now := time.Now().Unix()
	if cached != nil {
		if !forceRefresh && now-cached.UpdatedTS < 300 {
			return cached, nil
		}
		if forceRefresh && now-cached.UpdatedTS < 15 {
			return cached, nil
		}
	}

	v, err, _ := s.sf.Do("detail:"+sym, func() (any, error) {
		detail, err := s.FetchTicker(ctx, sym)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.details[sym] = detail
		s.mu.Unlock()
		return detail, nil
	})
	if err != nil {
		if cached != nil {
			return cached, nil
		}
		return nil, err
	}
	return v.(*USTickerDetail), nil
}

type cboeQuoteResp struct {
	Timestamp string `json:"timestamp"`
	Data      struct {
		Symbol             string  `json:"symbol"`
		CurrentPrice       float64 `json:"current_price"`
		PriceChangePercent float64 `json:"price_change_percent"`
		Close              float64 `json:"close"`
		IV30               float64 `json:"iv30"`
		IV30Change         float64 `json:"iv30_change"`
		LastTradeTime      string  `json:"last_trade_time"`
		Options            []struct {
			Option         string  `json:"option"`
			Bid            float64 `json:"bid"`
			Ask            float64 `json:"ask"`
			LastTradePrice float64 `json:"last_trade_price"`
			IV             float64 `json:"iv"`
			OpenInterest   float64 `json:"open_interest"`
			Volume         float64 `json:"volume"`
			Delta          float64 `json:"delta"`
			Gamma          float64 `json:"gamma"`
			Vega           float64 `json:"vega"`
			Theta          float64 `json:"theta"`
		} `json:"options"`
	} `json:"data"`
}

func (s *USOptionsService) fetchVIX(ctx context.Context) (*USVIXSnapshot, error) {
	var resp cboeQuoteResp
	if err := fetchJSON(ctx, s.client, http.MethodGet, "https://cdn.cboe.com/api/global/delayed_quotes/options/_VIX.json", nil, cboeHeaders, &resp); err != nil {
		return nil, err
	}
	px := resp.Data.CurrentPrice
	if px <= 0 {
		px = resp.Data.Close
	}
	return &USVIXSnapshot{
		Price:     math.Round(px*100) / 100,
		ChangePct: math.Round(resp.Data.PriceChangePercent*100) / 100,
		UpdatedTS: time.Now().Unix(),
	}, nil
}

// parseOCCOption parses standard OCC symbols like SPY261218P00700000 with America/New_York 16:00 ET expiry.
func parseOCCOption(opt, expectedRoot string) (expiry time.Time, strike float64, isCall bool, ok bool) {
	if len(opt) < 16 {
		return time.Time{}, 0, false, false
	}
	suffix := opt[len(opt)-15:]
	root := opt[:len(opt)-15]
	cleanExpected := strings.TrimPrefix(expectedRoot, "_")
	if root != cleanExpected {
		return time.Time{}, 0, false, false
	}
	t, err := time.Parse("060102", suffix[:6])
	if err != nil {
		return time.Time{}, 0, false, false
	}
	// US equity options expire at 16:00 ET (automatically handles EDT vs EST)
	expiry = time.Date(t.Year(), t.Month(), t.Day(), 16, 0, 0, 0, nyLocation).UTC()
	cp := suffix[6]
	if cp != 'C' && cp != 'P' {
		return time.Time{}, 0, false, false
	}
	kInt, err := strconv.ParseInt(suffix[7:], 10, 64)
	if err != nil || kInt <= 0 {
		return time.Time{}, 0, false, false
	}
	return expiry, float64(kInt) / 1000.0, cp == 'C', true
}

func (s *USOptionsService) FetchTicker(ctx context.Context, symbol string) (*USTickerDetail, error) {
	u := fmt.Sprintf("https://cdn.cboe.com/api/global/delayed_quotes/options/%s.json", symbol)
	var resp cboeQuoteResp
	if err := fetchJSON(ctx, s.client, http.MethodGet, u, nil, cboeHeaders, &resp); err != nil {
		return nil, err
	}
	spot := resp.Data.CurrentPrice
	if spot <= 0 {
		spot = resp.Data.Close
	}
	if spot <= 0 {
		return nil, fmt.Errorf("no spot price for %s", symbol)
	}

	now := time.Now().UTC()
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
	allContracts := make([]gexContract, 0, 512)
	uoaList := make([]USOptionContract, 0, 32)

	var totalNetGEX, totalCallOI, totalPutOI, totalCallVol, totalPutVol, totalPremUSD float64

	for _, o := range resp.Data.Options {
		exp, strike, isCall, ok := parseOCCOption(o.Option, symbol)
		if !ok || exp.Before(now) {
			continue
		}
		dte := exp.Sub(now).Hours() / 24.0
		// Preserve 0DTE right up to 16:00 ET with a 15-min floor for BS gamma stability
		tYears := math.Max(dte/365.0, minOptionTYear)
		ivDec := o.IV

		if isCall {
			totalCallOI += o.OpenInterest
			totalCallVol += o.Volume
		} else {
			totalPutOI += o.OpenInterest
			totalPutVol += o.Volume
		}

		// Unified GEX + Gamma Flip contract filter & BS(r=usRiskFreeRate) model so TotalNetGEX & GammaFlip are 100% consistent
		if dte <= 120 && o.OpenInterest > 0 && ivDec > 0.01 && ivDec < 5.0 {
			c := gexContract{
				Strike:       strike,
				IsCall:       isCall,
				OI:           o.OpenInterest,
				IV:           ivDec,
				TYears:       tYears,
				Multiplier:   100.0,
				RiskFreeRate: usRiskFreeRate,
				ForwardRatio: 1.0,
			}
			allContracts = append(allContracts, c)

			gexSigned := contractGEXAtSpot(c, spot)
			st := strikeMap[strike]
			if st == nil {
				st = &StrikeGEX{Strike: strike}
				strikeMap[strike] = st
			}
			if isCall {
				st.CallGEX += gexSigned
				st.NetGEX += gexSigned
				st.CallOI += o.OpenInterest
				totalNetGEX += gexSigned
			} else {
				st.PutGEX += gexSigned
				st.NetGEX += gexSigned
				st.PutOI += o.OpenInterest
				totalNetGEX += gexSigned
			}

			expKey := exp.In(nyLocation).Format("2006-01-02")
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
				eb.callOI += o.OpenInterest
			} else {
				eb.putOI += o.OpenInterest
			}

			ivPct := ivDec * 100.0
			distATM := math.Abs(strike - spot)
			if distATM < eb.atmDist {
				eb.atmDist = distATM
				eb.atmIV = ivPct
			}

			delta := o.Delta
			if delta == 0 {
				delta = BSPriceWithRate(spot, strike, tYears, ivDec, usRiskFreeRate, isCall).Delta
			}
			if o.Bid > 0 || o.OpenInterest > 0 {
				if !isCall && delta < 0 {
					d := math.Abs(math.Abs(delta) - 0.25)
					if d < eb.put25Dist {
						eb.put25Dist = d
						eb.put25IV = ivPct
					}
				} else if isCall && delta > 0 {
					d := math.Abs(delta - 0.25)
					if d < eb.call25Dist {
						eb.call25Dist = d
						eb.call25IV = ivPct
					}
				}
			}
		}

		// UOA Detection (Unusual Options Activity)
		mid := o.LastTradePrice
		if o.Bid > 0 && o.Ask > 0 {
			mid = 0.5 * (o.Bid + o.Ask)
		}
		premUSD := o.Volume * mid * 100.0
		totalPremUSD += premUSD
		if o.Volume >= 200 {
			oiBase := o.OpenInterest
			if oiBase < 1 {
				oiBase = 1
			}
			volOI := o.Volume / oiBase
			delta := o.Delta
			gamma := o.Gamma
			if delta == 0 && ivDec > 0.01 {
				bs := BSPriceWithRate(spot, strike, tYears, ivDec, usRiskFreeRate, isCall)
				delta = bs.Delta
				gamma = bs.Gamma
			}
			if isUOACandidate(dte, o.Volume, volOI, premUSD, math.Abs(delta)) {
				typ := "P"
				if isCall {
					typ = "C"
				}
				uoaList = append(uoaList, USOptionContract{
					Option:       o.Option,
					Expiry:       exp.In(nyLocation).Format("2006-01-02"),
					DTE:          math.Round(dte*10) / 10,
					Strike:       strike,
					Type:         typ,
					Bid:          o.Bid,
					Ask:          o.Ask,
					Mid:          math.Round(mid*100) / 100,
					Last:         o.LastTradePrice,
					Volume:       o.Volume,
					OpenInterest: o.OpenInterest,
					VolOIRatio:   math.Round(volOI*100) / 100,
					PremiumUSD:   math.Round(premUSD),
					IV:           math.Round(ivDec*1000) / 10,
					Delta:        math.Round(delta*1000) / 1000,
					Gamma:        math.Round(gamma*10000) / 10000,
					Theta:        math.Round(o.Theta*1000) / 1000,
					Vega:         math.Round(o.Vega*1000) / 1000,
					Side:         inferTradeSide(o.LastTradePrice, o.Bid, o.Ask),
				})
			}
		}
	}

	sort.Slice(uoaList, func(i, j int) bool { return uoaList[i].PremiumUSD > uoaList[j].PremiumUSD })
	if totalPremUSD > 0 {
		for i := range uoaList {
			uoaList[i].PremShare = math.Round(uoaList[i].PremiumUSD/totalPremUSD*10000) / 100
		}
	}
	topUOAPrem := 0.0
	if len(uoaList) > 0 {
		topUOAPrem = uoaList[0].PremiumUSD
	}
	uoaCount := len(uoaList)
	if len(uoaList) > 25 {
		uoaList = uoaList[:25]
	}

	// Strike GEX around spot (+/- 20%) & Put/Call Walls over [0.6*spot, 1.4*spot]
	putWall, callWall, maxAbsGEX := pickWalls(strikeMap, spot)
	hiUS := math.Max(spot*1.20, callWall*1.02)
	loUS := spot * 0.80
	if putWall > 0 {
		loUS = math.Min(loUS, putWall*0.98)
	}
	minSigUS := maxAbsGEX * 0.02
	strikeList := make([]StrikeGEX, 0, len(strikeMap))
	for _, st := range strikeMap {
		if st.Strike >= loUS && st.Strike <= hiUS {
			if math.Abs(st.NetGEX) >= minSigUS || st.Strike == putWall || st.Strike == callWall {
				strikeList = append(strikeList, *st)
			}
		}
	}
	sort.Slice(strikeList, func(i, j int) bool { return strikeList[i].Strike < strikeList[j].Strike })

	termList := make([]TermStructurePoint, 0, len(expMap))
	var maxPainExp *expBucket
	var maxPainOI float64
	for _, eb := range expMap {
		if eb.atmIV <= 0 {
			continue
		}
		skew := 0.0
		if eb.put25Dist <= 0.12 && eb.call25Dist <= 0.12 && eb.put25IV > 0 && eb.call25IV > 0 {
			skew = math.Round((eb.put25IV-eb.call25IV)*100) / 100
		}
		termList = append(termList, TermStructurePoint{
			Expiry:  eb.expiryStr,
			DTE:     math.Round(eb.dte*10) / 10,
			ATMIV:   math.Round(eb.atmIV*100) / 100,
			Skew25:  skew,
			CallOI:  eb.callOI,
			PutOI:   eb.putOI,
			MovePct: math.Round(eb.atmIV*math.Sqrt(math.Max(eb.dte, 0)/365)*100) / 100,
		})
		if eb.dte >= 1 && eb.dte <= 35 && eb.callOI+eb.putOI > maxPainOI {
			maxPainOI = eb.callOI + eb.putOI
			maxPainExp = eb
		}
	}
	sort.Slice(termList, func(i, j int) bool { return termList[i].DTE < termList[j].DTE })

	var maxPain float64
	var maxPainExpiry string
	if maxPainExp != nil {
		maxPain = computeMaxPain(maxPainExp.contracts)
		maxPainExpiry = maxPainExp.expiryStr
	}

	var frontIV, backIV, skew25, approx30IV float64
	if len(termList) > 0 {
		frontIdx := 0
		for i, tp := range termList {
			if tp.DTE >= 2 && tp.DTE <= 14 {
				frontIdx = i
				break
			}
		}
		backIdx := len(termList) - 1
		bestBackDist := math.MaxFloat64
		best30Dist := math.MaxFloat64
		for i, tp := range termList {
			if d30 := math.Abs(tp.DTE - 30); d30 < best30Dist {
				best30Dist = d30
				approx30IV = tp.ATMIV
			}
			if tp.DTE >= 25 && tp.DTE <= 75 {
				d := math.Abs(tp.DTE - 45)
				if d < bestBackDist {
					bestBackDist = d
					backIdx = i
				}
			}
		}
		frontIV = termList[frontIdx].ATMIV
		backIV = termList[backIdx].ATMIV
		skew25 = termList[frontIdx].Skew25
	}
	termInverted := frontIV > 0 && backIV > 0 && frontIV > backIV+2.0

	// Normalize IV30: handle decimal vs percent and 0 fallback to nearest 30D ATM IV
	iv30 := resp.Data.IV30
	if iv30 > 0 && iv30 < 3.0 && frontIV > 5.0 {
		iv30 *= 100.0
	}
	if iv30 <= 0 && approx30IV > 0 {
		iv30 = approx30IV
	}

	gammaFlip := findGammaFlip(allContracts, spot)
	regime := "positive"
	if totalNetGEX < 0 {
		regime = "negative"
	}

	pcVol := 0.0
	if totalCallVol > 0 {
		pcVol = math.Round((totalPutVol/totalCallVol)*100) / 100
	}
	pcOI := 0.0
	if totalCallOI > 0 {
		pcOI = math.Round((totalPutOI/totalCallOI)*100) / 100
	}

	var signals []string
	if regime == "negative" {
		signals = append(signals, "负GEX")
	}
	if termInverted {
		signals = append(signals, "期限倒挂")
	}
	if uoaConcentrated(topUOAPrem, totalPremUSD) {
		signals = append(signals, "UOA集中")
	}
	if math.Abs(skew25) >= 8 {
		if skew25 > 0 {
			signals = append(signals, "Put偏斜陡")
		} else {
			signals = append(signals, "Call抢筹")
		}
	}

	var rv10, rv21 float64
	if hist := s.dailyHistory(ctx, symbol); len(hist) > 0 {
		closes := appendSpotIfHistoryLags(hist, resp.Data.LastTradeTime, spot)
		rv10 = dailyRealizedVol(closes, 10)
		rv21 = dailyRealizedVol(closes, 21)
	}

	return &USTickerDetail{
		USTickerSummary: USTickerSummary{
			Symbol:        symbol,
			UpdatedTS:     now.Unix(),
			LastTradeTime: resp.Data.LastTradeTime,
			SpotPrice:     math.Round(spot*100) / 100,
			ChangePct:     math.Round(resp.Data.PriceChangePercent*100) / 100,
			IV30:          math.Round(iv30*100) / 100,
			IV30Change:    math.Round(resp.Data.IV30Change*100) / 100,
			RV10D:         rv10,
			RV21D:         rv21,
			TotalNetGEX:   math.Round(totalNetGEX),
			GEXRegime:     regime,
			GammaFlip:     gammaFlip,
			PutWall:       putWall,
			CallWall:      callWall,
			MaxPain:       maxPain,
			MaxPainExpiry: maxPainExpiry,
			FrontIV:       frontIV,
			BackIV:        backIV,
			TermInverted:  termInverted,
			Skew25:        skew25,
			TotalCallVol:  totalCallVol,
			TotalPutVol:   totalPutVol,
			PCVolRatio:    pcVol,
			PCOIRatio:     pcOI,
			UOACount:      uoaCount,
			TopUOAPremUSD: topUOAPrem,
			Signals:       signals,
		},
		StrikeGEX:     strikeList,
		TermStructure: termList,
		UOAContracts:  uoaList,
	}, nil
}

// FetchLiveContracts returns compact option quotes for a US ticker (used by Portfolio Tracker).
func (s *USOptionsService) FetchLiveContracts(ctx context.Context, symbol string) (float64, []USOptionContract, error) {
	sym := sanitizeUSTicker(symbol)
	if sym == "" {
		return 0, nil, fmt.Errorf("invalid ticker")
	}
	u := fmt.Sprintf("https://cdn.cboe.com/api/global/delayed_quotes/options/%s.json", sym)
	var resp cboeQuoteResp
	if err := fetchJSON(ctx, s.client, http.MethodGet, u, nil, cboeHeaders, &resp); err != nil {
		return 0, nil, err
	}
	spot := resp.Data.CurrentPrice
	if spot <= 0 {
		spot = resp.Data.Close
	}
	now := time.Now().UTC()
	out := make([]USOptionContract, 0, len(resp.Data.Options))
	for _, o := range resp.Data.Options {
		exp, strike, isCall, ok := parseOCCOption(o.Option, sym)
		if !ok || exp.Before(now) {
			continue
		}
		dte := exp.Sub(now).Hours() / 24.0
		mid := o.LastTradePrice
		if o.Bid > 0 && o.Ask > 0 {
			mid = 0.5 * (o.Bid + o.Ask)
		}
		typ := "P"
		if isCall {
			typ = "C"
		}
		out = append(out, USOptionContract{
			Option:       o.Option,
			Expiry:       exp.In(nyLocation).Format("2006-01-02"),
			DTE:          math.Round(dte*10) / 10,
			Strike:       strike,
			Type:         typ,
			Bid:          o.Bid,
			Ask:          o.Ask,
			Mid:          math.Round(mid*100) / 100,
			Last:         o.LastTradePrice,
			Volume:       o.Volume,
			OpenInterest: o.OpenInterest,
			IV:           math.Round(o.IV*1000) / 10,
			Delta:        o.Delta,
			Gamma:        o.Gamma,
			Theta:        o.Theta,
			Vega:         o.Vega,
		})
	}
	return spot, out, nil
}

// pickWalls returns the strike with the largest put exposure at or below spot, the strike with the
// largest call exposure at or above spot (both within 0.6x-1.4x spot), and the largest |net GEX| there.
func pickWalls(strikes map[float64]*StrikeGEX, spot float64) (putWall, callWall, maxAbsGEX float64) {
	var maxPutMag, maxCallMag float64
	for _, st := range strikes {
		if st.Strike < spot*0.60 || st.Strike > spot*1.40 {
			continue
		}
		if st.Strike <= spot && math.Abs(st.PutGEX) > maxPutMag {
			maxPutMag = math.Abs(st.PutGEX)
			putWall = st.Strike
		}
		if st.Strike >= spot && st.CallGEX > maxCallMag {
			maxCallMag = st.CallGEX
			callWall = st.Strike
		}
		if a := math.Abs(st.NetGEX); a > maxAbsGEX {
			maxAbsGEX = a
		}
	}
	return putWall, callWall, maxAbsGEX
}

// usMarketActive reports whether the delayed CBOE chain can still change: weekdays 09:25-16:20 New York
// time. Exchange holidays are not modelled; they just get scanned like a normal day.
func usMarketActive(t time.Time) bool {
	ny := t.In(nyLocation)
	if ny.Weekday() == time.Saturday || ny.Weekday() == time.Sunday {
		return false
	}
	mins := ny.Hour()*60 + ny.Minute()
	return mins >= 9*60+25 && mins <= 16*60+20
}

// usSessionDate returns the trading date the chain belongs to, so alerts key on the session rather than
// on the calendar day they happen to be sent.
func usSessionDate(lastTradeTime string, now time.Time) string {
	if len(lastTradeTime) >= 10 {
		if _, err := time.Parse("2006-01-02", lastTradeTime[:10]); err == nil {
			return lastTradeTime[:10]
		}
	}
	return now.In(nyLocation).Format("2006-01-02")
}

// inferTradeSide guesses the aggressor from where the last trade printed inside the closing spread.
// It only sees the final print, so it is a hint, not a tape read.
func inferTradeSide(last, bid, ask float64) string {
	if last <= 0 || bid <= 0 || ask <= bid {
		return ""
	}
	edge := 0.25 * (ask - bid)
	switch {
	case last >= ask-edge:
		return "buy"
	case last <= bid+edge:
		return "sell"
	default:
		return "mid"
	}
}

func isUOACandidate(dte, volume, volOI, premUSD, absDelta float64) bool {
	if dte < usUOAMinDTE || volume < 200 || absDelta < usUOAMinAbsDelta || absDelta > usUOAMaxAbsDelta {
		return false
	}
	return (volOI >= 1.25 && premUSD >= 100000) || (volOI >= 2.0 && premUSD >= 50000)
}

// uoaConcentrated is true when one contract is both large and a big slice of the ticker's whole tape.
func uoaConcentrated(topPremUSD, totalPremUSD float64) bool {
	return totalPremUSD > 0 && topPremUSD >= usUOAConcMinPremUSD && topPremUSD/totalPremUSD*100 >= usUOAConcMinSharePct
}

// dailyRealizedVol annualizes (sqrt 252) the sample std of the last n daily log returns, in percent.
func dailyRealizedVol(closes []float64, n int) float64 {
	if len(closes) < n+1 {
		return 0
	}
	closes = closes[len(closes)-n-1:]
	rets := make([]float64, 0, n)
	for i := 1; i < len(closes); i++ {
		if closes[i-1] > 0 && closes[i] > 0 {
			rets = append(rets, math.Log(closes[i]/closes[i-1]))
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
	return math.Round(math.Sqrt(v/float64(len(rets)-1))*math.Sqrt(252)*100*100) / 100
}

// appendSpotIfHistoryLags returns the closes, adding the chain's spot when CBOE's daily history has not
// caught up with the latest session yet (it usually lags by one day).
func appendSpotIfHistoryLags(hist []dailyClose, lastTradeTime string, spot float64) []float64 {
	closes := make([]float64, 0, len(hist)+1)
	for _, h := range hist {
		closes = append(closes, h.Close)
	}
	if len(hist) > 0 && len(lastTradeTime) >= 10 && lastTradeTime[:10] > hist[len(hist)-1].Date && spot > 0 {
		closes = append(closes, spot)
	}
	return closes
}

// dailyHistory returns the last ~60 daily closes for a ticker, cached for usHistTTL. Errors return the
// stale cache (or nil) so a history outage never breaks the chain scan.
func (s *USOptionsService) dailyHistory(ctx context.Context, symbol string) []dailyClose {
	s.histMu.Lock()
	cached, ok := s.hist[symbol]
	s.histMu.Unlock()
	if ok && time.Since(cached.fetchedAt) < usHistTTL {
		return cached.closes
	}
	var resp struct {
		Data []dailyClose `json:"data"`
	}
	u := fmt.Sprintf("https://cdn-api.cboe.com/api/global/delayed_quotes/charts/historical/%s.json", symbol)
	if err := fetchJSON(ctx, s.client, http.MethodGet, u, nil, cboeHeaders, &resp); err != nil || len(resp.Data) == 0 {
		log.Printf("us options %s: daily history unavailable: %v", symbol, err)
		return cached.closes
	}
	closes := resp.Data
	if len(closes) > 60 {
		closes = closes[len(closes)-60:]
	}
	s.histMu.Lock()
	s.hist[symbol] = usHistCache{closes: closes, fetchedAt: time.Now()}
	s.histMu.Unlock()
	return closes
}
