package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"
	"golang.org/x/sync/singleflight"

	"coinmark/api-go/internal/repo/sqlite"
)

type OptionLegInput struct {
	Symbol     string  `json:"symbol,omitempty"`
	Expiry     string  `json:"expiry"` // YYYY-MM-DD
	Strike     float64 `json:"strike"`
	Type       string  `json:"type"` // C | P
	Side       string  `json:"side"` // buy | sell
	Quantity   float64 `json:"quantity"`
	EntryPrice float64 `json:"entry_price"`
}

type OptionPositionInput struct {
	Name            string           `json:"name"`
	Market          string           `json:"market"`     // crypto | us
	Underlying      string           `json:"underlying"` // BTC, ETH, SPY, NVDA...
	Strategy        string           `json:"strategy"`
	Notes           string           `json:"notes"`
	Legs            []OptionLegInput `json:"legs"`
	AlertTakeProfit *float64         `json:"alert_take_profit"` // NetPnLUSD >= target
	AlertStopLoss   *float64         `json:"alert_stop_loss"`   // NetPnLUSD <= target
	AlertEnabled    bool             `json:"alert_enabled"`
}

type OptionLegEval struct {
	OptionLegInput
	ContractSymbol   string  `json:"contract_symbol"`
	Multiplier       float64 `json:"multiplier"`
	DTE              float64 `json:"dte"`
	LiveMark         float64 `json:"live_mark"`
	Bid              float64 `json:"bid"`
	Ask              float64 `json:"ask"`
	IV               float64 `json:"iv"` // percentage
	EntryCashflowUSD float64 `json:"entry_cashflow_usd"`
	CurrentValueUSD  float64 `json:"current_value_usd"`
	UnrealizedPnLUSD float64 `json:"unrealized_pnl_usd"`
	UnrealizedPnLPct float64 `json:"unrealized_pnl_pct"`
	IntrinsicUSD     float64 `json:"intrinsic_usd"`
	TimeValueUSD     float64 `json:"time_value_usd"`
	Delta            float64 `json:"delta"`
	Gamma            float64 `json:"gamma"`
	ThetaDayUSD      float64 `json:"theta_day_usd"`
	Vega1PctUSD      float64 `json:"vega_1pct_usd"`
	PriceSource      string  `json:"price_source"` // binance | cboe | bs_fallback
}

type PayoffPoint struct {
	Spot      float64 `json:"spot"`
	ExpiryPnL float64 `json:"expiry_pnl"`
	NowPnL    float64 `json:"now_pnl"`
}

type OptionPositionEval struct {
	ID                int64           `json:"id"`
	Name              string          `json:"name"`
	Market            string          `json:"market"`
	Underlying        string          `json:"underlying"`
	Strategy          string          `json:"strategy"`
	Notes             string          `json:"notes"`
	AlertTakeProfit   *float64        `json:"alert_take_profit"`
	AlertStopLoss     *float64        `json:"alert_stop_loss"`
	AlertEnabled      bool            `json:"alert_enabled"`
	CreatedMs         int64           `json:"created_ms"`
	UpdatedMs         int64           `json:"updated_ms"`
	SpotPrice         float64         `json:"spot_price"`
	IsCrossExpiry     bool            `json:"is_cross_expiry"`
	NetCostUSD        float64         `json:"net_cost_usd"`      // positive=net debit paid, negative=net credit received
	CurrentValueUSD   float64         `json:"current_value_usd"` // net liquidation mark value
	NetPnLUSD         float64         `json:"net_pnl_usd"`
	ROIPct            float64         `json:"roi_pct"`
	NetIntrinsicUSD   float64         `json:"net_intrinsic_usd"`
	NetTimeValueUSD   float64         `json:"net_time_value_usd"`
	NetDelta          float64         `json:"net_delta"`
	NetGamma          float64         `json:"net_gamma"`
	NetThetaDayUSD    float64         `json:"net_theta_day_usd"`
	NetVega1PctUSD    float64         `json:"net_vega_1pct_usd"`
	EffectiveLeverage float64         `json:"effective_leverage"`
	MaxProfitUSD      *float64        `json:"max_profit_usd"`
	MaxLossUSD        *float64        `json:"max_loss_usd"`
	ProfitProgressPct *float64        `json:"profit_progress_pct"`
	Breakevens        []float64       `json:"breakevens"`
	Legs              []OptionLegEval `json:"legs"`
	PayoffCurve       []PayoffPoint   `json:"payoff_curve"`
}

type LiveContractOption struct {
	Symbol string  `json:"symbol"`
	Expiry string  `json:"expiry"`
	Strike float64 `json:"strike"`
	Type   string  `json:"type"`
	Mark   float64 `json:"mark"`
	Bid    float64 `json:"bid"`
	Ask    float64 `json:"ask"`
	IV     float64 `json:"iv"`
	Delta  float64 `json:"delta"`
}

type binanceMarkItem struct {
	Symbol    string `json:"symbol"`
	MarkPrice string `json:"markPrice"`
	MarkIV    string `json:"markIV"`
	Delta     string `json:"delta"`
	Theta     string `json:"theta"`
	Gamma     string `json:"gamma"`
	Vega      string `json:"vega"`
}

type binanceTickerItem struct {
	Symbol   string `json:"symbol"`
	BidPrice string `json:"bidPrice"`
	AskPrice string `json:"askPrice"`
}

type PortfolioService struct {
	store     *sqlite.Store
	usOptions *USOptionsService
	alerts    *AlertService
	client    *http.Client

	bnMu        sync.RWMutex
	bnMarks     map[string]binanceMarkItem
	bnTickers   map[string]binanceTickerItem
	bnSpots     map[string]float64
	bnUpdatedAt time.Time
	bnSF        singleflight.Group
}

func NewPortfolioService(store *sqlite.Store, usOptions *USOptionsService, alerts *AlertService) *PortfolioService {
	return &PortfolioService{
		store:     store,
		usOptions: usOptions,
		alerts:    alerts,
		client:    newHTTPClient(20 * time.Second),
		bnMarks:   map[string]binanceMarkItem{},
		bnTickers: map[string]binanceTickerItem{},
		bnSpots:   map[string]float64{},
	}
}

func (p *PortfolioService) StartAlertMonitor(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(90 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				p.checkPositionAlerts(ctx)
			}
		}
	}()
}

func (p *PortfolioService) checkPositionAlerts(ctx context.Context) {
	if p.alerts == nil {
		return
	}
	evals, err := p.ListEvaluated(ctx)
	if err != nil {
		return
	}
	for _, pos := range evals {
		if !pos.AlertEnabled || pos.SpotPrice <= 0 {
			continue
		}
		// Alerts are anchored on NetPnLUSD so both debit and credit strategies are intuitive
		if pos.AlertTakeProfit != nil && pos.NetPnLUSD >= *pos.AlertTakeProfit {
			title := fmt.Sprintf("期权组合触达止盈目标 · %s", pos.Name)
			body := fmt.Sprintf("标的：%s 现价 $%.2f\n当前净盈亏：%+.2f USD (%+.1f%%)（止盈线 ≥ %+.2f）\n当前净值：$%.2f | 净Theta：%+.2f/天",
				pos.Underlying, pos.SpotPrice, pos.NetPnLUSD, pos.ROIPct, *pos.AlertTakeProfit, pos.CurrentValueUSD, pos.NetThetaDayUSD)
			dedupe := fmt.Sprintf("pos:tp:%d", pos.ID)
			p.alerts.Emit(ctx, dedupe, "positions", title, body, 2*time.Hour)
		}
		if pos.AlertStopLoss != nil && pos.NetPnLUSD <= *pos.AlertStopLoss {
			title := fmt.Sprintf("期权组合触达止损预警 · %s", pos.Name)
			body := fmt.Sprintf("标的：%s 现价 $%.2f\n当前净盈亏：%+.2f USD (%+.1f%%)（预警线 ≤ %+.2f）\n当前净值：$%.2f",
				pos.Underlying, pos.SpotPrice, pos.NetPnLUSD, pos.ROIPct, *pos.AlertStopLoss, pos.CurrentValueUSD)
			dedupe := fmt.Sprintf("pos:sl:%d", pos.ID)
			p.alerts.Emit(ctx, dedupe, "positions", title, body, 2*time.Hour)
		}
	}
}

func (p *PortfolioService) refreshBinanceCache(ctx context.Context) error {
	p.bnMu.RLock()
	fresh := time.Since(p.bnUpdatedAt) < 25*time.Second && len(p.bnMarks) > 0
	p.bnMu.RUnlock()
	if fresh {
		return nil
	}

	_, err, _ := p.bnSF.Do("binance_options_cache", func() (any, error) {
		var (
			wg      sync.WaitGroup
			marks   []binanceMarkItem
			tickers []binanceTickerItem
			spots   = map[string]float64{}
			mu      sync.Mutex
			markErr error
		)
		wg.Add(3)
		go func() {
			defer wg.Done()
			markErr = fetchJSON(ctx, p.client, http.MethodGet, "https://eapi.binance.com/eapi/v1/mark", nil, nil, &marks)
		}()
		go func() {
			defer wg.Done()
			_ = fetchJSON(ctx, p.client, http.MethodGet, "https://eapi.binance.com/eapi/v1/ticker", nil, nil, &tickers)
		}()
		go func() {
			defer wg.Done()
			for _, cur := range []string{"BTC", "ETH", "SOL", "BNB"} {
				var res struct {
					Price string `json:"price"`
				}
				u := fmt.Sprintf("https://fapi.binance.com/fapi/v1/ticker/price?symbol=%sUSDT", cur)
				if err := fetchJSON(ctx, p.client, http.MethodGet, u, nil, nil, &res); err == nil {
					if v, err := strconv.ParseFloat(res.Price, 64); err == nil && v > 0 {
						mu.Lock()
						spots[cur] = v
						mu.Unlock()
					}
				}
			}
		}()
		wg.Wait()

		if markErr != nil {
			return nil, markErr
		}

		mMap := make(map[string]binanceMarkItem, len(marks))
		for _, m := range marks {
			mMap[m.Symbol] = m
		}
		tMap := make(map[string]binanceTickerItem, len(tickers))
		for _, t := range tickers {
			tMap[t.Symbol] = t
		}

		p.bnMu.Lock()
		p.bnMarks = mMap
		if len(tMap) > 0 {
			p.bnTickers = tMap
		}
		// Merge spots per key so a single-coin timeout never zeroes out cached prices
		for k, v := range spots {
			p.bnSpots[k] = v
		}
		p.bnUpdatedAt = time.Now()
		p.bnMu.Unlock()
		return nil, nil
	})
	return err
}

func (p *PortfolioService) ListLiveContracts(ctx context.Context, market, underlying string) (float64, []LiveContractOption, error) {
	mkt := strings.ToLower(strings.TrimSpace(market))
	und := strings.ToUpper(strings.TrimSpace(underlying))
	if und == "" {
		return 0, nil, fmt.Errorf("underlying is required")
	}

	if mkt == "us" {
		spot, contracts, err := p.usOptions.FetchLiveContracts(ctx, und)
		if err != nil {
			return 0, nil, err
		}
		out := make([]LiveContractOption, 0, 200)
		for _, c := range contracts {
			if c.DTE > 120 {
				continue
			}
			if spot > 0 && (c.Strike < spot*0.7 || c.Strike > spot*1.3) {
				continue
			}
			out = append(out, LiveContractOption{
				Symbol: c.Option,
				Expiry: c.Expiry,
				Strike: c.Strike,
				Type:   c.Type,
				Mark:   c.Mid,
				Bid:    c.Bid,
				Ask:    c.Ask,
				IV:     c.IV,
				Delta:  c.Delta,
			})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Expiry != out[j].Expiry {
				return out[i].Expiry < out[j].Expiry
			}
			if out[i].Strike != out[j].Strike {
				return out[i].Strike < out[j].Strike
			}
			return out[i].Type < out[j].Type
		})
		return spot, out, nil
	}

	if err := p.refreshBinanceCache(ctx); err != nil {
		return 0, nil, err
	}
	p.bnMu.RLock()
	defer p.bnMu.RUnlock()

	spot := p.bnSpots[und]
	prefix := und + "-"
	out := make([]LiveContractOption, 0, 200)
	for sym, m := range p.bnMarks {
		if !strings.HasPrefix(sym, prefix) {
			continue
		}
		parts := strings.Split(sym, "-")
		if len(parts) != 4 {
			continue
		}
		t, err := time.Parse("060102", parts[1])
		if err != nil {
			continue
		}
		strike, _ := strconv.ParseFloat(parts[2], 64)
		mark, _ := strconv.ParseFloat(m.MarkPrice, 64)
		iv, _ := strconv.ParseFloat(m.MarkIV, 64)
		delta, _ := strconv.ParseFloat(m.Delta, 64)
		tk := p.bnTickers[sym]
		bid, _ := strconv.ParseFloat(tk.BidPrice, 64)
		ask, _ := strconv.ParseFloat(tk.AskPrice, 64)

		out = append(out, LiveContractOption{
			Symbol: sym,
			Expiry: t.Format("2006-01-02"),
			Strike: strike,
			Type:   parts[3],
			Mark:   math.Round(mark*100) / 100,
			Bid:    bid,
			Ask:    ask,
			IV:     math.Round(iv*1000) / 10,
			Delta:  math.Round(delta*1000) / 1000,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Expiry != out[j].Expiry {
			return out[i].Expiry < out[j].Expiry
		}
		if out[i].Strike != out[j].Strike {
			return out[i].Strike < out[j].Strike
		}
		return out[i].Type < out[j].Type
	})
	return spot, out, nil
}

type optionPosRow struct {
	ID              int64           `db:"id"`
	Name            string          `db:"name"`
	Market          string          `db:"market"`
	Underlying      string          `db:"underlying"`
	Strategy        string          `db:"strategy"`
	Notes           string          `db:"notes"`
	LegsJSON        string          `db:"legs_json"`
	AlertTakeProfit sql.NullFloat64 `db:"alert_take_profit"`
	AlertStopLoss   sql.NullFloat64 `db:"alert_stop_loss"`
	AlertEnabled    int             `db:"alert_enabled"`
	CreatedMs       int64           `db:"created_ms"`
	UpdatedMs       int64           `db:"updated_ms"`
}

func normalizePositionInput(in *OptionPositionInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Market = strings.ToLower(strings.TrimSpace(in.Market))
	if in.Market != "us" {
		in.Market = "crypto"
	}
	in.Underlying = strings.ToUpper(strings.TrimSpace(in.Underlying))
	if in.Underlying == "" {
		return fmt.Errorf("underlying is required")
	}
	if in.Name == "" {
		in.Name = fmt.Sprintf("%s %s", in.Underlying, in.Strategy)
	}
	if in.Strategy == "" {
		in.Strategy = "custom"
	}
	if len(in.Legs) == 0 {
		return fmt.Errorf("at least one option leg is required")
	}
	if in.AlertEnabled && in.AlertTakeProfit == nil && in.AlertStopLoss == nil {
		return fmt.Errorf("开启提醒时请至少填写止盈或止损盈亏线")
	}
	for i := range in.Legs {
		l := &in.Legs[i]
		l.Type = strings.ToUpper(strings.TrimSpace(l.Type))
		if l.Type != "C" && l.Type != "P" {
			return fmt.Errorf("leg %d: type must be C or P", i+1)
		}
		l.Side = strings.ToLower(strings.TrimSpace(l.Side))
		if l.Side != "buy" && l.Side != "sell" {
			return fmt.Errorf("leg %d: side must be buy or sell", i+1)
		}
		if l.Strike <= 0 || l.Quantity <= 0 {
			return fmt.Errorf("leg %d: strike and quantity must be positive", i+1)
		}
		if in.Market == "us" && math.Abs(l.Quantity-math.Round(l.Quantity)) > 1e-6 {
			return fmt.Errorf("leg %d: 美股期权张数必须为正整数", i+1)
		}
		if l.EntryPrice < 0 || math.IsNaN(l.EntryPrice) || math.IsInf(l.EntryPrice, 0) {
			return fmt.Errorf("leg %d: entry_price must be non-negative", i+1)
		}
		if _, err := time.Parse("2006-01-02", l.Expiry); err != nil {
			return fmt.Errorf("leg %d: expiry must be YYYY-MM-DD", i+1)
		}
	}
	return nil
}

func (p *PortfolioService) Create(ctx context.Context, in OptionPositionInput) (*OptionPositionEval, error) {
	if err := normalizePositionInput(&in); err != nil {
		return nil, err
	}
	legsBytes, err := json.Marshal(in.Legs)
	if err != nil {
		return nil, err
	}
	nowMs := time.Now().UnixMilli()
	alertInt := 0
	if in.AlertEnabled {
		alertInt = 1
	}
	var newID int64
	err = p.store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		res, err := tx.Exec(`INSERT INTO option_positions
(name, market, underlying, strategy, notes, legs_json, alert_take_profit, alert_stop_loss, alert_enabled, created_ms, updated_ms)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			in.Name, in.Market, in.Underlying, in.Strategy, in.Notes, string(legsBytes),
			in.AlertTakeProfit, in.AlertStopLoss, alertInt, nowMs, nowMs)
		if err != nil {
			return err
		}
		newID, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return nil, err
	}
	return p.GetEvaluated(ctx, newID)
}

func (p *PortfolioService) Update(ctx context.Context, id int64, in OptionPositionInput) (*OptionPositionEval, error) {
	if err := normalizePositionInput(&in); err != nil {
		return nil, err
	}
	legsBytes, err := json.Marshal(in.Legs)
	if err != nil {
		return nil, err
	}
	alertInt := 0
	if in.AlertEnabled {
		alertInt = 1
	}
	err = p.store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		_, err := tx.Exec(`UPDATE option_positions
SET name=?, market=?, underlying=?, strategy=?, notes=?, legs_json=?, alert_take_profit=?, alert_stop_loss=?, alert_enabled=?, updated_ms=?
WHERE id=?`,
			in.Name, in.Market, in.Underlying, in.Strategy, in.Notes, string(legsBytes),
			in.AlertTakeProfit, in.AlertStopLoss, alertInt, time.Now().UnixMilli(), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return p.GetEvaluated(ctx, id)
}

func (p *PortfolioService) Delete(ctx context.Context, id int64) error {
	return p.store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		_, err := tx.Exec(`DELETE FROM option_positions WHERE id = ?`, id)
		return err
	})
}

func (p *PortfolioService) GetEvaluated(ctx context.Context, id int64) (*OptionPositionEval, error) {
	var row optionPosRow
	if err := p.store.GetContext(ctx, &row, `SELECT * FROM option_positions WHERE id = ?`, id); err != nil {
		return nil, err
	}
	return p.evalRow(ctx, row)
}

func (p *PortfolioService) ListEvaluated(ctx context.Context) ([]OptionPositionEval, error) {
	var rows []optionPosRow
	if err := p.store.SelectContext(ctx, &rows, `SELECT * FROM option_positions ORDER BY updated_ms DESC`); err != nil {
		return nil, err
	}
	out := make([]OptionPositionEval, 0, len(rows))
	for _, r := range rows {
		ev, err := p.evalRow(ctx, r)
		if err != nil {
			log.Printf("eval position %d failed: %v", r.ID, err)
			continue
		}
		out = append(out, *ev)
	}
	return out, nil
}

func (p *PortfolioService) Simulate(ctx context.Context, in OptionPositionInput) (*OptionPositionEval, error) {
	if err := normalizePositionInput(&in); err != nil {
		return nil, err
	}
	legsBytes, _ := json.Marshal(in.Legs)
	row := optionPosRow{
		Name:       in.Name,
		Market:     in.Market,
		Underlying: in.Underlying,
		Strategy:   in.Strategy,
		Notes:      in.Notes,
		LegsJSON:   string(legsBytes),
	}
	return p.evalRow(ctx, row)
}

func buildBinanceSymbol(underlying, expiry string, strike float64, typ string) string {
	t, err := time.Parse("2006-01-02", expiry)
	if err != nil {
		return ""
	}
	kStr := strconv.FormatFloat(strike, 'f', -1, 64)
	return fmt.Sprintf("%s-%s-%s-%s", underlying, t.Format("060102"), kStr, typ)
}

func buildOCCSymbol(underlying, expiry string, strike float64, typ string) string {
	t, err := time.Parse("2006-01-02", expiry)
	if err != nil {
		return ""
	}
	kInt := int64(math.Round(strike * 1000))
	return fmt.Sprintf("%s%s%s%08d", underlying, t.Format("060102"), typ, kInt)
}

type payoffSummary struct {
	IsCrossExpiry     bool
	Curve             []PayoffPoint
	MaxProfitUSD      *float64
	MaxLossUSD        *float64
	ProfitProgressPct *float64
	Breakevens        []float64
}

// computePortfolioPayoff computes exact piecewise-linear extrema & breakevens for same-expiry portfolios,
// and nearest-expiry BS valuation for cross-expiry (Calendar / Diagonal / Crab) portfolios.
func computePortfolioPayoff(evalLegs []OptionLegEval, spot, netEntryCashflow, netPnL, riskFreeRate float64) payoffSummary {
	var res payoffSummary
	if spot <= 0 || len(evalLegs) == 0 {
		return res
	}

	firstExp := evalLegs[0].Expiry
	minDTE := evalLegs[0].DTE
	sameExpiry := true
	strikeSet := map[float64]struct{}{}
	minK, maxK := spot, spot

	for _, l := range evalLegs {
		if l.Expiry != firstExp {
			sameExpiry = false
		}
		if l.DTE < minDTE {
			minDTE = l.DTE
		}
		strikeSet[l.Strike] = struct{}{}
		if l.Strike < minK {
			minK = l.Strike
		}
		if l.Strike > maxK {
			maxK = l.Strike
		}
	}
	res.IsCrossExpiry = !sameExpiry

	// Value at nearest expiry T_min: expired legs settle to intrinsic, longer-dated legs keep BS time value
	expiryAt := func(s float64) float64 {
		val := netEntryCashflow
		for _, l := range evalLegs {
			sign := 1.0
			if l.Side == "sell" {
				sign = -1.0
			}
			remDTE := l.DTE - minDTE
			var unitVal float64
			if sameExpiry || remDTE <= 0.1 {
				if l.Type == "C" {
					unitVal = math.Max(s-l.Strike, 0)
				} else {
					unitVal = math.Max(l.Strike-s, 0)
				}
			} else {
				ivDec := l.IV / 100.0
				if ivDec <= 0.05 {
					ivDec = 0.60
				}
				unitVal = BSPriceWithRate(s, l.Strike, remDTE/365.0, ivDec, riskFreeRate, l.Type == "C").Price
			}
			val += sign * unitVal * l.Quantity * l.Multiplier
		}
		return val
	}

	nowAt := func(s float64) float64 {
		val := netEntryCashflow
		for _, l := range evalLegs {
			sign := 1.0
			if l.Side == "sell" {
				sign = -1.0
			}
			ivDec := l.IV / 100.0
			if ivDec <= 0.05 {
				ivDec = 0.60
			}
			bs := BSPriceWithRate(s, l.Strike, math.Max(l.DTE/365.0, 0), ivDec, riskFreeRate, l.Type == "C")
			val += sign * bs.Price * l.Quantity * l.Multiplier
		}
		return val
	}

	// Net slope as S -> +infinity (only Call legs survive as S -> +inf)
	var slopeInf float64
	for _, l := range evalLegs {
		if l.Type == "C" {
			sign := 1.0
			if l.Side == "sell" {
				sign = -1.0
			}
			slopeInf += sign * l.Quantity * l.Multiplier
		}
	}

	// Build exact sorted breakpoints {0} ∪ Strikes for exact piecewise-linear extrema
	var exactNodes []float64
	exactNodes = append(exactNodes, 0)
	for k := range strikeSet {
		exactNodes = append(exactNodes, k)
	}
	sort.Float64s(exactNodes)

	// Build chart sample grid combining 60 uniform points with exact strikes so kinks are rendered sharply
	lo := math.Max(0.01, math.Min(spot*0.70, minK*0.80))
	hi := math.Max(spot*1.30, maxK*1.20)
	const steps = 60
	step := (hi - lo) / float64(steps)
	gridSet := map[float64]struct{}{}
	for i := 0; i <= steps; i++ {
		gridSet[math.Round((lo+float64(i)*step)*100)/100] = struct{}{}
	}
	for k := range strikeSet {
		if k >= lo && k <= hi {
			gridSet[k] = struct{}{}
		}
	}
	grid := make([]float64, 0, len(gridSet))
	for s := range gridSet {
		grid = append(grid, s)
	}
	sort.Float64s(grid)

	curve := make([]PayoffPoint, 0, len(grid))
	for _, s := range grid {
		curve = append(curve, PayoffPoint{
			Spot:      s,
			ExpiryPnL: math.Round(expiryAt(s)*100) / 100,
			NowPnL:    math.Round(nowAt(s)*100) / 100,
		})
	}
	res.Curve = curve

	if sameExpiry {
		maxV := -math.MaxFloat64
		minV := math.MaxFloat64
		var prevS, prevP float64
		for i, s := range exactNodes {
			p := expiryAt(s)
			if p > maxV {
				maxV = p
			}
			if p < minV {
				minV = p
			}
			if i > 0 && ((prevP < 0 && p >= 0) || (prevP > 0 && p <= 0)) {
				if math.Abs(p-prevP) > 1e-9 {
					be := prevS + (0-prevP)*(s-prevS)/(p-prevP)
					res.Breakevens = append(res.Breakevens, math.Round(be*100)/100)
				}
			}
			prevS = s
			prevP = p
		}
		// Check ray above highest strike (S > maxStrike)
		lastS := exactNodes[len(exactNodes)-1]
		lastP := expiryAt(lastS)
		if math.Abs(slopeInf) > 1e-9 {
			if (lastP < 0 && slopeInf > 0) || (lastP > 0 && slopeInf < 0) {
				be := lastS - lastP/slopeInf
				if be > lastS {
					res.Breakevens = append(res.Breakevens, math.Round(be*100)/100)
				}
			}
		}
		// Assign capped vs uncapped MaxProfit / MaxLoss
		if slopeInf <= 1e-9 {
			v := math.Round(maxV*100) / 100
			res.MaxProfitUSD = &v
			if v > 0 {
				prog := math.Round((netPnL/v)*1000) / 10
				res.ProfitProgressPct = &prog
			}
		}
		if slopeInf >= -1e-9 {
			v := math.Round(minV*100) / 100
			res.MaxLossUSD = &v
		}
	} else {
		// Cross-expiry: scan curve for breakevens & local extrema at T_min
		maxV := -math.MaxFloat64
		minV := math.MaxFloat64
		for i, pt := range curve {
			if pt.ExpiryPnL > maxV {
				maxV = pt.ExpiryPnL
			}
			if pt.ExpiryPnL < minV {
				minV = pt.ExpiryPnL
			}
			if i > 0 {
				prev := curve[i-1]
				if (prev.ExpiryPnL < 0 && pt.ExpiryPnL >= 0) || (prev.ExpiryPnL > 0 && pt.ExpiryPnL <= 0) {
					if math.Abs(pt.ExpiryPnL-prev.ExpiryPnL) > 1e-9 {
						be := prev.Spot + (0-prev.ExpiryPnL)*(pt.Spot-prev.Spot)/(pt.ExpiryPnL-prev.ExpiryPnL)
						res.Breakevens = append(res.Breakevens, math.Round(be*100)/100)
					}
				}
			}
		}
		if slopeInf <= 1e-9 {
			v := math.Round(maxV*100) / 100
			res.MaxProfitUSD = &v
		}
		if slopeInf >= -1e-9 {
			v := math.Round(minV*100) / 100
			res.MaxLossUSD = &v
		}
	}

	return res
}

func (p *PortfolioService) evalRow(ctx context.Context, row optionPosRow) (*OptionPositionEval, error) {
	var legs []OptionLegInput
	if err := json.Unmarshal([]byte(row.LegsJSON), &legs); err != nil {
		return nil, err
	}

	multiplier := 1.0
	riskFree := 0.0
	var spot float64
	usMap := map[string]USOptionContract{}

	if row.Market == "us" {
		multiplier = 100.0
		riskFree = usRiskFreeRate
		s, contracts, err := p.usOptions.FetchLiveContracts(ctx, row.Underlying)
		if err != nil {
			return nil, fmt.Errorf("fetch US contracts %s: %w", row.Underlying, err)
		}
		spot = s
		for _, c := range contracts {
			usMap[c.Option] = c
		}
	} else {
		_ = p.refreshBinanceCache(ctx)
		p.bnMu.RLock()
		spot = p.bnSpots[row.Underlying]
		p.bnMu.RUnlock()
	}

	if spot <= 0 {
		return nil, fmt.Errorf("live spot price unavailable for %s", row.Underlying)
	}

	now := time.Now().UTC()
	evalLegs := make([]OptionLegEval, 0, len(legs))

	var netEntryCashflow, netCurVal, netIntrinsic, netTimeVal float64
	var netDelta, netGamma, netThetaDay, netVega1Pct float64

	for _, leg := range legs {
		isCall := leg.Type == "C"
		sign := 1.0
		if leg.Side == "sell" {
			sign = -1.0
		}

		expDate, _ := time.Parse("2006-01-02", leg.Expiry)
		var expTime time.Time
		if row.Market == "us" {
			expTime = time.Date(expDate.Year(), expDate.Month(), expDate.Day(), 16, 0, 0, 0, nyLocation).UTC()
		} else {
			expTime = time.Date(expDate.Year(), expDate.Month(), expDate.Day(), 8, 0, 0, 0, time.UTC)
		}
		dte := math.Max(0, expTime.Sub(now).Hours()/24.0)
		tYears := dte / 365.0

		var sym string
		var liveMark, bid, ask, ivPct, delta, gamma, thetaDay, vega1Pct float64
		priceSrc := "bs_fallback"

		if row.Market == "us" {
			sym = leg.Symbol
			if sym == "" {
				sym = buildOCCSymbol(row.Underlying, leg.Expiry, leg.Strike, leg.Type)
			}
			if c, ok := usMap[sym]; ok {
				liveMark = c.Mid
				bid = c.Bid
				ask = c.Ask
				ivPct = c.IV
				delta = c.Delta
				gamma = c.Gamma
				thetaDay = c.Theta
				vega1Pct = c.Vega
				priceSrc = "cboe"
			}
		} else {
			sym = leg.Symbol
			if sym == "" {
				sym = buildBinanceSymbol(row.Underlying, leg.Expiry, leg.Strike, leg.Type)
			}
			p.bnMu.RLock()
			m, ok := p.bnMarks[sym]
			tk := p.bnTickers[sym]
			p.bnMu.RUnlock()
			if ok {
				liveMark, _ = strconv.ParseFloat(m.MarkPrice, 64)
				ivDec, _ := strconv.ParseFloat(m.MarkIV, 64)
				ivPct = ivDec * 100.0
				delta, _ = strconv.ParseFloat(m.Delta, 64)
				gamma, _ = strconv.ParseFloat(m.Gamma, 64)
				thetaDay, _ = strconv.ParseFloat(m.Theta, 64)
				vega1Pct, _ = strconv.ParseFloat(m.Vega, 64)
				bid, _ = strconv.ParseFloat(tk.BidPrice, 64)
				ask, _ = strconv.ParseFloat(tk.AskPrice, 64)
				priceSrc = "binance"
			}
		}

		fallbackIV := 0.65
		if row.Market == "us" {
			fallbackIV = 0.35
		}

		if priceSrc == "bs_fallback" {
			bs := BSPriceWithRate(spot, leg.Strike, tYears, fallbackIV, riskFree, isCall)
			liveMark = bs.Price
			ivPct = fallbackIV * 100.0
			delta = bs.Delta
			gamma = bs.Gamma
			thetaDay = bs.ThetaDay
			vega1Pct = bs.Vega1Pct
		} else if dte > 0 && delta == 0 && gamma == 0 && vega1Pct == 0 {
			// Backfill Greeks when exchange returns zeroed Greeks pre-market or near expiry
			ivUse := ivPct / 100.0
			if ivUse <= 0.01 {
				ivUse = fallbackIV
			}
			bs := BSPriceWithRate(spot, leg.Strike, math.Max(tYears, minOptionTYear), ivUse, riskFree, isCall)
			delta = bs.Delta
			gamma = bs.Gamma
			thetaDay = bs.ThetaDay
			vega1Pct = bs.Vega1Pct
		}

		var intrPerUnit float64
		if isCall {
			intrPerUnit = math.Max(spot-leg.Strike, 0)
		} else {
			intrPerUnit = math.Max(leg.Strike-spot, 0)
		}
		tvPerUnit := liveMark - intrPerUnit

		scale := leg.Quantity * multiplier
		entryCF := -sign * leg.EntryPrice * scale
		curVal := sign * liveMark * scale
		pnl := entryCF + curVal
		entryNotional := leg.EntryPrice * scale
		pnlPct := 0.0
		if entryNotional > 0 {
			pnlPct = pnl / entryNotional * 100.0
		}

		intrUSD := sign * intrPerUnit * scale
		tvUSD := sign * tvPerUnit * scale
		legDelta := sign * delta * scale
		legGamma := sign * gamma * scale
		legTheta := sign * thetaDay * scale
		legVega := sign * vega1Pct * scale

		netEntryCashflow += entryCF
		netCurVal += curVal
		netIntrinsic += intrUSD
		netTimeVal += tvUSD
		netDelta += legDelta
		netGamma += legGamma
		netThetaDay += legTheta
		netVega1Pct += legVega

		evalLegs = append(evalLegs, OptionLegEval{
			OptionLegInput:   leg,
			ContractSymbol:   sym,
			Multiplier:       multiplier,
			DTE:              math.Round(dte*10) / 10,
			LiveMark:         math.Round(liveMark*100) / 100,
			Bid:              bid,
			Ask:              ask,
			IV:               math.Round(ivPct*10) / 10,
			EntryCashflowUSD: math.Round(entryCF*100) / 100,
			CurrentValueUSD:  math.Round(curVal*100) / 100,
			UnrealizedPnLUSD: math.Round(pnl*100) / 100,
			UnrealizedPnLPct: math.Round(pnlPct*10) / 10,
			IntrinsicUSD:     math.Round(intrUSD*100) / 100,
			TimeValueUSD:     math.Round(tvUSD*100) / 100,
			Delta:            math.Round(legDelta*10000) / 10000,
			Gamma:            math.Round(legGamma*1000000) / 1000000,
			ThetaDayUSD:      math.Round(legTheta*100) / 100,
			Vega1PctUSD:      math.Round(legVega*100) / 100,
			PriceSource:      priceSrc,
		})
	}

	netCost := -netEntryCashflow
	netPnL := netEntryCashflow + netCurVal
	pay := computePortfolioPayoff(evalLegs, spot, netEntryCashflow, netPnL, riskFree)

	roiBase := math.Abs(netCost)
	if netCost <= 0 && pay.MaxLossUSD != nil && math.Abs(*pay.MaxLossUSD) > 0 {
		roiBase = math.Abs(*pay.MaxLossUSD)
	}
	roiPct := 0.0
	if roiBase > 0 {
		roiPct = netPnL / roiBase * 100.0
	}

	effLev := 0.0
	levDenom := math.Abs(netCurVal)
	if levDenom < 1e-6 {
		levDenom = roiBase
	}
	if levDenom > 0 {
		effLev = math.Abs(netDelta) * spot / levDenom
	}

	var tp, sl *float64
	if row.AlertTakeProfit.Valid {
		v := row.AlertTakeProfit.Float64
		tp = &v
	}
	if row.AlertStopLoss.Valid {
		v := row.AlertStopLoss.Float64
		sl = &v
	}

	return &OptionPositionEval{
		ID:                row.ID,
		Name:              row.Name,
		Market:            row.Market,
		Underlying:        row.Underlying,
		Strategy:          row.Strategy,
		Notes:             row.Notes,
		AlertTakeProfit:   tp,
		AlertStopLoss:     sl,
		AlertEnabled:      row.AlertEnabled == 1,
		CreatedMs:         row.CreatedMs,
		UpdatedMs:         row.UpdatedMs,
		SpotPrice:         math.Round(spot*100) / 100,
		IsCrossExpiry:     pay.IsCrossExpiry,
		NetCostUSD:        math.Round(netCost*100) / 100,
		CurrentValueUSD:   math.Round(netCurVal*100) / 100,
		NetPnLUSD:         math.Round(netPnL*100) / 100,
		ROIPct:            math.Round(roiPct*10) / 10,
		NetIntrinsicUSD:   math.Round(netIntrinsic*100) / 100,
		NetTimeValueUSD:   math.Round(netTimeVal*100) / 100,
		NetDelta:          math.Round(netDelta*10000) / 10000,
		NetGamma:          math.Round(netGamma*1000000) / 1000000,
		NetThetaDayUSD:    math.Round(netThetaDay*100) / 100,
		NetVega1PctUSD:    math.Round(netVega1Pct*100) / 100,
		EffectiveLeverage: math.Round(effLev*100) / 100,
		MaxProfitUSD:      pay.MaxProfitUSD,
		MaxLossUSD:        pay.MaxLossUSD,
		ProfitProgressPct: pay.ProfitProgressPct,
		Breakevens:        pay.Breakevens,
		Legs:              evalLegs,
		PayoffCurve:       pay.Curve,
	}, nil
}
