package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"

	"coinmark/api-go/internal/repo/sqlite"
)

const (
	arbRPC          = "https://arb1.arbitrum.io/rpc"
	arbUSDCContract = "0xaf88d065e77c8cC2239327C5EDb3A432268e5831"
	hlArbBridge     = "0x2Df1c51E09aECF9cacB7bc98cB1742757f163dF7"
	binanceColdBTC  = "34xp4vRoCGJym3xR7yCVPFHoCNxv4Twseo"

	reserveMaxHistoryDays = 95
	reserveMaxChartPoints = 600 // live series log every 3 min; thin them before sending
)

type ReserveAssetDef struct {
	ID                 string  `json:"id"`
	Exchange           string  `json:"exchange"`
	ExchangeName       string  `json:"exchange_name"`
	Symbol             string  `json:"symbol"`
	Title              string  `json:"title"`
	Unit               string  `json:"unit"`
	CountUnit          string  `json:"count_unit"`
	IsStablecoin       bool    `json:"is_stablecoin"`
	DefaultThreshold1H float64 `json:"default_threshold_1h"`
	SourceLabel        string  `json:"source_label"`
}

var ReserveAssets = []ReserveAssetDef{
	{
		ID:                 "binance_btc",
		Exchange:           "binance",
		ExchangeName:       "币安 Binance",
		Symbol:             "BTC",
		Title:              "BTC 交易所存量",
		Unit:               "BTC",
		CountUnit:          "枚",
		IsStablecoin:       false,
		DefaultThreshold1H: 2500.0,
		SourceLabel:        "DeFiLlama PoR",
	},
	{
		ID:                 "binance_btc_cold",
		Exchange:           "binance",
		ExchangeName:       "币安 Binance",
		Symbol:             "BTC",
		Title:              "BTC 主冷钱包（实时）",
		Unit:               "BTC",
		CountUnit:          "枚",
		IsStablecoin:       false,
		DefaultThreshold1H: 3000.0,
		SourceLabel:        "mempool.space 每 3 分钟",
	},
	{
		ID:                 "binance_eth",
		Exchange:           "binance",
		ExchangeName:       "币安 Binance",
		Symbol:             "ETH",
		Title:              "ETH 交易所存量",
		Unit:               "ETH",
		CountUnit:          "枚",
		IsStablecoin:       false,
		DefaultThreshold1H: 25000.0,
		SourceLabel:        "DeFiLlama PoR",
	},
	{
		ID:                 "binance_stables",
		Exchange:           "binance",
		ExchangeName:       "币安 Binance",
		Symbol:             "USD",
		Title:              "稳定币存量（USDT+USDC+FDUSD）",
		Unit:               "USD",
		CountUnit:          "USD",
		IsStablecoin:       true,
		DefaultThreshold1H: 500000000.0,
		SourceLabel:        "DeFiLlama PoR",
	},
	{
		ID:                 "hl_usdc",
		Exchange:           "hyperliquid",
		ExchangeName:       "Hyperliquid",
		Symbol:             "USDC",
		Title:              "USDC 桥存量",
		Unit:               "USDC",
		CountUnit:          "USDC",
		IsStablecoin:       true,
		DefaultThreshold1H: 30000000.0,
		SourceLabel:        "Hyperliquid Bridge (Arb + L1)",
	},
	{
		ID:                 "hl_usdc_arb",
		Exchange:           "hyperliquid",
		ExchangeName:       "Hyperliquid",
		Symbol:             "USDC",
		Title:              "USDC Arb 桥（实时）",
		Unit:               "USDC",
		CountUnit:          "USDC",
		IsStablecoin:       true,
		DefaultThreshold1H: 30000000.0,
		SourceLabel:        "Arbitrum 链上 每 3 分钟",
	},
	{
		ID:                 "hl_ubtc",
		Exchange:           "hyperliquid",
		ExchangeName:       "Hyperliquid",
		Symbol:             "UBTC",
		Title:              "UBTC 现货存量",
		Unit:               "UBTC",
		CountUnit:          "枚",
		IsStablecoin:       false,
		DefaultThreshold1H: 150.0,
		SourceLabel:        "Hyperunit Custody",
	},
	{
		ID:                 "hl_ueth",
		Exchange:           "hyperliquid",
		ExchangeName:       "Hyperliquid",
		Symbol:             "UETH",
		Title:              "UETH 现货存量",
		Unit:               "UETH",
		CountUnit:          "枚",
		IsStablecoin:       false,
		DefaultThreshold1H: 1500.0,
		SourceLabel:        "Hyperunit Custody",
	},
}

var reserveAssetMap = func() map[string]ReserveAssetDef {
	m := make(map[string]ReserveAssetDef, len(ReserveAssets))
	for _, a := range ReserveAssets {
		m[a.ID] = a
	}
	return m
}()

type ReservePoint struct {
	TS      int64   `db:"ts" json:"ts"`
	Balance float64 `db:"balance" json:"balance"`
	Source  string  `db:"source" json:"-"`
}

type ReserveCard struct {
	ReserveAssetDef
	Status           string         `json:"status"`
	CurrentBalance   *float64       `json:"current_balance"`
	LatestTS         *int64         `json:"latest_ts"`
	PriceUSD         *float64       `json:"price_usd"`
	DeltaShort       *float64       `json:"delta_short"`
	ShortWindowLabel string         `json:"short_window_label"`
	ShortWindowSec   int64          `json:"short_window_sec"`
	Delta24H         *float64       `json:"delta_24h"`
	Delta7D          *float64       `json:"delta_7d"`
	IsAnomaly        bool           `json:"is_anomaly"`
	AnomalyReason    string         `json:"anomaly_reason,omitempty"`
	Threshold1H      float64        `json:"threshold_1h"`
	Series           []ReservePoint `json:"series"`
	Extra            map[string]any `json:"extra"`
}

type ReserveSyncStatus struct {
	LastOKTS      *int64  `db:"last_ok_ts" json:"last_ok_ts"`
	LastAttemptTS int64   `db:"last_attempt_ts" json:"last_attempt_ts"`
	LastError     *string `db:"last_error" json:"last_error"`
}

type ReserveDashboardPayload struct {
	ServerTS   int64                        `json:"server_ts"`
	Days       int                          `json:"days"`
	IsSyncing  bool                         `json:"is_syncing"`
	Cards      []ReserveCard                `json:"cards"`
	SyncStatus map[string]ReserveSyncStatus `json:"sync_status"`
}

type ReserveService struct {
	store     *sqlite.Store
	client    *http.Client
	fullInt   time.Duration
	fastInt   time.Duration
	onAnomaly func(ctx context.Context, card ReserveCard)
	mu        sync.Mutex
	isSyncing bool
	lastFull  time.Time
	lastFast  time.Time
}

func NewReserveService(store *sqlite.Store, fullSec, fastSec int) *ReserveService {
	if fullSec < 60 {
		fullSec = 600
	}
	if fastSec < 30 {
		fastSec = 180
	}
	return &ReserveService{
		store:   store,
		client:  newHTTPClient(60 * time.Second),
		fullInt: time.Duration(fullSec) * time.Second,
		fastInt: time.Duration(fastSec) * time.Second,
	}
}

func (s *ReserveService) SetOnAnomaly(fn func(ctx context.Context, card ReserveCard)) {
	s.onAnomaly = fn
}

func (s *ReserveService) IsSyncing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isSyncing
}

func (s *ReserveService) Start(ctx context.Context) {
	go func() {
		s.TriggerFullSync(ctx, true)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := time.Now()
				s.mu.Lock()
				dueFull := now.Sub(s.lastFull) >= s.fullInt
				dueFast := now.Sub(s.lastFast) >= s.fastInt
				s.mu.Unlock()

				if dueFull {
					s.TriggerFullSync(ctx, true)
				} else if dueFast {
					s.syncLivePrices(ctx)
					s.syncOnchainPulse(ctx)
					s.mu.Lock()
					s.lastFast = time.Now()
					s.mu.Unlock()
				}
			}
		}
	}()
}

func (s *ReserveService) TriggerFullSync(ctx context.Context, blocking bool) bool {
	s.mu.Lock()
	if s.isSyncing || (!blocking && time.Since(s.lastFull) < 15*time.Second) {
		s.mu.Unlock()
		return false
	}
	s.isSyncing = true
	s.mu.Unlock()

	run := func() {
		defer func() {
			s.mu.Lock()
			s.isSyncing = false
			s.lastFull = time.Now()
			s.lastFast = s.lastFull
			s.mu.Unlock()
		}()

		log.Println("reserves: starting full sync...")
		var wg sync.WaitGroup
		tasks := []func(context.Context){
			func(c context.Context) { s.syncLivePrices(c) },
			func(c context.Context) { s.syncHyperliquidBridge(c) },
			func(c context.Context) { s.syncHyperliquidUnit(c) },
			func(c context.Context) { s.syncBinanceCEX(c) },
			func(c context.Context) { s.syncOnchainPulse(c) },
		}
		for _, fn := range tasks {
			wg.Add(1)
			go func(f func(context.Context)) {
				defer wg.Done()
				f(ctx)
			}(fn)
		}
		wg.Wait()
		s.pruneOldSnapshots(ctx)
		log.Println("reserves: full sync finished")

		if s.onAnomaly != nil {
			if payload, err := s.GetDashboard(ctx, 7); err == nil {
				for _, card := range payload.Cards {
					if card.IsAnomaly {
						s.onAnomaly(ctx, card)
					}
				}
			}
		}
	}

	if blocking {
		run()
	} else {
		go run()
	}
	return true
}

func (s *ReserveService) pruneOldSnapshots(ctx context.Context) {
	cutoff := time.Now().Unix() - (reserveMaxHistoryDays+7)*86400
	_ = s.store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		_, err := tx.Exec(`DELETE FROM reserve_snapshots WHERE ts < ?`, cutoff)
		return err
	})
}

type reserveSnapRow struct {
	AssetID string
	TS      int64
	Balance float64
	Source  string
}

func (s *ReserveService) upsertSnapshots(ctx context.Context, rows []reserveSnapRow) error {
	if len(rows) == 0 {
		return nil
	}
	return s.store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		stmt, err := tx.Prepare(`INSERT INTO reserve_snapshots (asset_id, ts, balance, source)
VALUES (?, ?, ?, ?)
ON CONFLICT(asset_id, ts) DO UPDATE SET balance = excluded.balance, source = excluded.source`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, r := range rows {
			if _, err := stmt.Exec(r.AssetID, r.TS, r.Balance, r.Source); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *ReserveService) upsertMeta(ctx context.Context, assetID string, priceUSD *float64, extra map[string]any) error {
	now := time.Now().Unix()
	return s.store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		var mergedExtra *string
		if extra != nil {
			// Merge into existing extra_json so pulse updates don't clobber chain_breakdown
			existing := map[string]any{}
			var oldJSON sql.NullString
			_ = tx.Get(&oldJSON, `SELECT extra_json FROM reserve_asset_meta WHERE asset_id = ?`, assetID)
			if oldJSON.Valid && oldJSON.String != "" {
				_ = json.Unmarshal([]byte(oldJSON.String), &existing)
			}
			for k, v := range extra {
				existing[k] = v
			}
			if b, err := json.Marshal(existing); err == nil {
				str := string(b)
				mergedExtra = &str
			}
		}
		_, err := tx.Exec(`INSERT INTO reserve_asset_meta (asset_id, price_usd, updated_at, extra_json)
VALUES (?, ?, ?, ?)
ON CONFLICT(asset_id) DO UPDATE SET
  price_usd = COALESCE(excluded.price_usd, reserve_asset_meta.price_usd),
  updated_at = excluded.updated_at,
  extra_json = COALESCE(excluded.extra_json, reserve_asset_meta.extra_json)`,
			assetID, priceUSD, now, mergedExtra)
		return err
	})
}

func (s *ReserveService) recordSync(ctx context.Context, source string, ok bool, errMsg string) {
	now := time.Now().Unix()
	if len(errMsg) > 300 {
		errMsg = errMsg[:300]
	}
	_ = s.store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		if ok {
			_, err := tx.Exec(`INSERT INTO reserve_sync_status (source, last_ok_ts, last_attempt_ts, last_error)
VALUES (?, ?, ?, NULL)
ON CONFLICT(source) DO UPDATE SET last_ok_ts = excluded.last_ok_ts, last_attempt_ts = excluded.last_attempt_ts, last_error = NULL`,
				source, now, now)
			return err
		}
		_, err := tx.Exec(`INSERT INTO reserve_sync_status (source, last_ok_ts, last_attempt_ts, last_error)
VALUES (?, NULL, ?, ?)
ON CONFLICT(source) DO UPDATE SET last_attempt_ts = excluded.last_attempt_ts, last_error = excluded.last_error`,
			source, now, errMsg)
		return err
	})
}

type llamaProtocolResp struct {
	Tokens []struct {
		Date   int64              `json:"date"`
		Tokens map[string]float64 `json:"tokens"`
	} `json:"tokens"`
	ChainTvls map[string]struct {
		Tokens []struct {
			Date   int64              `json:"date"`
			Tokens map[string]float64 `json:"tokens"`
		} `json:"tokens"`
	} `json:"chainTvls"`
}

func (s *ReserveService) syncHyperliquidBridge(ctx context.Context) {
	const src = "defillama_hl_bridge"
	var resp llamaProtocolResp
	if err := fetchJSON(ctx, s.client, http.MethodGet, "https://api.llama.fi/protocol/hyperliquid-bridge", nil, nil, &resp); err != nil {
		log.Printf("reserves %s failed: %v", src, err)
		s.recordSync(ctx, src, false, err.Error())
		return
	}
	cutoff := time.Now().Unix() - reserveMaxHistoryDays*86400
	rows := make([]reserveSnapRow, 0, len(resp.Tokens))
	for _, p := range resp.Tokens {
		if p.Date < cutoff {
			continue
		}
		if usdc := p.Tokens["USDC"]; usdc > 0 {
			rows = append(rows, reserveSnapRow{AssetID: "hl_usdc", TS: p.Date, Balance: usdc, Source: "defillama"})
		}
	}
	if err := s.upsertSnapshots(ctx, rows); err != nil {
		s.recordSync(ctx, src, false, err.Error())
		return
	}
	chainBreakdown := map[string]float64{}
	for ch, obj := range resp.ChainTvls {
		if n := len(obj.Tokens); n > 0 {
			if u := obj.Tokens[n-1].Tokens["USDC"]; u > 0 {
				chainBreakdown[ch] = math.Round(u*100) / 100
			}
		}
	}
	one := 1.0
	_ = s.upsertMeta(ctx, "hl_usdc", &one, map[string]any{"chain_breakdown": chainBreakdown})
	s.recordSync(ctx, src, true, "")
}

func (s *ReserveService) syncHyperliquidUnit(ctx context.Context) {
	const src = "defillama_unit"
	var resp llamaProtocolResp
	if err := fetchJSON(ctx, s.client, http.MethodGet, "https://api.llama.fi/protocol/unit", nil, nil, &resp); err != nil {
		log.Printf("reserves %s failed: %v", src, err)
		s.recordSync(ctx, src, false, err.Error())
		return
	}
	cutoff := time.Now().Unix() - reserveMaxHistoryDays*86400
	rows := make([]reserveSnapRow, 0, len(resp.Tokens)*2)
	for _, p := range resp.Tokens {
		if p.Date < cutoff {
			continue
		}
		if btc := p.Tokens["BTC"]; btc > 0 {
			rows = append(rows, reserveSnapRow{AssetID: "hl_ubtc", TS: p.Date, Balance: btc, Source: "defillama"})
		}
		if eth := p.Tokens["WETH"] + p.Tokens["ETH"]; eth > 0 {
			rows = append(rows, reserveSnapRow{AssetID: "hl_ueth", TS: p.Date, Balance: eth, Source: "defillama"})
		}
	}
	if err := s.upsertSnapshots(ctx, rows); err != nil {
		s.recordSync(ctx, src, false, err.Error())
		return
	}
	s.recordSync(ctx, src, true, "")
}

func (s *ReserveService) syncBinanceCEX(ctx context.Context) {
	const src = "defillama_binance"
	var resp llamaProtocolResp
	if err := fetchJSON(ctx, s.client, http.MethodGet, "https://api.llama.fi/protocol/binance-cex", nil, nil, &resp); err != nil {
		log.Printf("reserves %s failed: %v", src, err)
		s.recordSync(ctx, src, false, err.Error())
		return
	}
	cutoff := time.Now().Unix() - reserveMaxHistoryDays*86400
	rows := make([]reserveSnapRow, 0, len(resp.Tokens)*2)
	var ethBreakdown, stableBreakdown map[string]float64
	for _, p := range resp.Tokens {
		if p.Date < cutoff {
			continue
		}
		if btc := p.Tokens["BTC"]; btc > 0 {
			rows = append(rows, reserveSnapRow{AssetID: "binance_btc", TS: p.Date, Balance: btc, Source: "defillama"})
		}
		weth := p.Tokens["WETH"]
		ethOther := p.Tokens["ETH"]
		if total := weth + ethOther; total > 0 {
			rows = append(rows, reserveSnapRow{AssetID: "binance_eth", TS: p.Date, Balance: total, Source: "defillama"})
			ethBreakdown = map[string]float64{
				"ethereum_mainnet": math.Round(weth*100) / 100,
				"other_chains":     math.Round(ethOther*100) / 100,
			}
		}
		usdt, usdc, fdusd := p.Tokens["USDT"], p.Tokens["USDC"], p.Tokens["FDUSD"]
		if total := usdt + usdc + fdusd; total > 0 {
			rows = append(rows, reserveSnapRow{AssetID: "binance_stables", TS: p.Date, Balance: total, Source: "defillama"})
			stableBreakdown = map[string]float64{"USDT": math.Round(usdt), "USDC": math.Round(usdc), "FDUSD": math.Round(fdusd)}
		}
	}
	if err := s.upsertSnapshots(ctx, rows); err != nil {
		s.recordSync(ctx, src, false, err.Error())
		return
	}
	if ethBreakdown != nil {
		_ = s.upsertMeta(ctx, "binance_eth", nil, map[string]any{"eth_breakdown": ethBreakdown})
	}
	if stableBreakdown != nil {
		one := 1.0
		_ = s.upsertMeta(ctx, "binance_stables", &one, map[string]any{"stable_breakdown": stableBreakdown})
	}
	s.recordSync(ctx, src, true, "")
}

func (s *ReserveService) syncLivePrices(ctx context.Context) {
	const src = "hyperliquid_prices"
	var mids map[string]string
	if err := fetchJSON(ctx, s.client, http.MethodPost, "https://api.hyperliquid.xyz/info", map[string]string{"type": "allMids"}, nil, &mids); err != nil {
		log.Printf("reserves %s failed: %v", src, err)
		s.recordSync(ctx, src, false, err.Error())
		return
	}
	if v, err := strconv.ParseFloat(mids["BTC"], 64); err == nil && v > 0 {
		_ = s.upsertMeta(ctx, "hl_ubtc", &v, nil)
		_ = s.upsertMeta(ctx, "binance_btc", &v, nil)
		_ = s.upsertMeta(ctx, "binance_btc_cold", &v, nil)
	}
	if v, err := strconv.ParseFloat(mids["ETH"], 64); err == nil && v > 0 {
		_ = s.upsertMeta(ctx, "hl_ueth", &v, nil)
		_ = s.upsertMeta(ctx, "binance_eth", &v, nil)
	}
	one := 1.0
	_ = s.upsertMeta(ctx, "hl_usdc", &one, nil)
	_ = s.upsertMeta(ctx, "hl_usdc_arb", &one, nil)
	_ = s.upsertMeta(ctx, "binance_stables", &one, nil)
	s.recordSync(ctx, src, true, "")
}

func (s *ReserveService) syncOnchainPulse(ctx context.Context) {
	const src = "onchain_pulse"
	okAny := false
	var errs []string
	var rows []reserveSnapRow // live readings kept as series, so 1H changes are real
	nowTS := time.Now().Unix()

	// Arbitrum Bridge2 USDC live balance via eth_call
	addrPadded := strings.Repeat("0", 64-len(hlArbBridge[2:])) + strings.ToLower(hlArbBridge[2:])
	var rpcResp struct {
		Result string `json:"result"`
	}
	err := fetchJSON(ctx, s.client, http.MethodPost, arbRPC, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "eth_call",
		"params": []any{
			map[string]string{"to": arbUSDCContract, "data": "0x70a08231" + addrPadded},
			"latest",
		},
	}, nil, &rpcResp)
	if err == nil && strings.HasPrefix(rpcResp.Result, "0x") && len(rpcResp.Result) > 2 {
		if rawInt, ok := new(big.Int).SetString(rpcResp.Result[2:], 16); ok {
			fVal, _ := new(big.Float).Quo(new(big.Float).SetInt(rawInt), big.NewFloat(1e6)).Float64()
			if fVal > 0 && !math.IsNaN(fVal) && !math.IsInf(fVal, 0) {
				_ = s.upsertMeta(ctx, "hl_usdc", nil, map[string]any{
					"arb_bridge2_usdc": math.Round(fVal*100) / 100,
					"pulse_ts":         nowTS,
				})
				rows = append(rows, reserveSnapRow{AssetID: "hl_usdc_arb", TS: nowTS, Balance: fVal, Source: "onchain"})
				okAny = true
			}
		}
	} else if err != nil {
		errs = append(errs, "arb:"+err.Error())
	}

	// Binance primary cold BTC wallet via mempool.space
	var btcResp struct {
		ChainStats struct {
			Funded int64 `json:"funded_txo_sum"`
			Spent  int64 `json:"spent_txo_sum"`
		} `json:"chain_stats"`
		MempoolStats struct {
			Funded int64 `json:"funded_txo_sum"`
			Spent  int64 `json:"spent_txo_sum"`
		} `json:"mempool_stats"`
	}
	err = fetchJSON(ctx, s.client, http.MethodGet, "https://mempool.space/api/address/"+binanceColdBTC, nil, nil, &btcResp)
	if err == nil {
		sats := (btcResp.ChainStats.Funded - btcResp.ChainStats.Spent) + (btcResp.MempoolStats.Funded - btcResp.MempoolStats.Spent)
		coldBTC := float64(sats) / 1e8
		_ = s.upsertMeta(ctx, "binance_btc", nil, map[string]any{
			"primary_cold_wallet": binanceColdBTC,
			"primary_cold_btc":    math.Round(coldBTC*100) / 100,
			"pulse_ts":            nowTS,
		})
		if coldBTC > 0 {
			rows = append(rows, reserveSnapRow{AssetID: "binance_btc_cold", TS: nowTS, Balance: coldBTC, Source: "onchain"})
		}
		okAny = true
	} else {
		errs = append(errs, "btc:"+err.Error())
	}

	if err := s.upsertSnapshots(ctx, rows); err != nil {
		errs = append(errs, "store:"+err.Error())
	}
	s.recordSync(ctx, src, okAny, strings.Join(errs, "; "))
}

func (s *ReserveService) GetThresholds(ctx context.Context) map[string]float64 {
	out := make(map[string]float64, len(ReserveAssets))
	for _, a := range ReserveAssets {
		out[a.ID] = a.DefaultThreshold1H
	}
	var saved map[string]float64
	if ok, err := GetSettingJSON(ctx, s.store, "reserve_thresholds", &saved); err == nil && ok {
		for k, v := range saved {
			if _, exists := reserveAssetMap[k]; exists && v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
				out[k] = v
			}
		}
	}
	return out
}

func (s *ReserveService) SetThresholds(ctx context.Context, updates map[string]float64) (map[string]float64, error) {
	validUpdates := map[string]float64{}
	for k, v := range updates {
		if _, exists := reserveAssetMap[k]; !exists {
			continue
		}
		if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("invalid threshold for %s: must be positive", k)
		}
		validUpdates[k] = v
	}
	if len(validUpdates) == 0 {
		return nil, fmt.Errorf("no valid asset thresholds provided")
	}

	var result map[string]float64
	err := s.store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		cur := make(map[string]float64, len(ReserveAssets))
		for _, a := range ReserveAssets {
			cur[a.ID] = a.DefaultThreshold1H
		}
		var raw string
		if err := tx.Get(&raw, `SELECT value FROM app_settings WHERE key = ?`, "reserve_thresholds"); err == nil && raw != "" {
			var saved map[string]float64
			if json.Unmarshal([]byte(raw), &saved) == nil {
				for k, v := range saved {
					if _, ok := reserveAssetMap[k]; ok && v > 0 {
						cur[k] = v
					}
				}
			}
		}
		for k, v := range validUpdates {
			cur[k] = v
		}
		b, err := json.Marshal(cur)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO app_settings (key, value, updated_ms)
VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_ms = excluded.updated_ms`,
			"reserve_thresholds", string(b), time.Now().UnixMilli())
		if err != nil {
			return err
		}
		result = cur
		return nil
	})
	return result, err
}

func findReferencePoint(points []ReservePoint, latestTS, targetAgoSec, maxDriftSec int64) *ReservePoint {
	if len(points) < 2 {
		return nil
	}
	targetTS := latestTS - targetAgoSec
	var best *ReservePoint
	bestDist := int64(math.MaxInt64)
	for i := 0; i < len(points)-1; i++ {
		d := points[i].TS - targetTS
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			bestDist = d
			p := points[i]
			best = &p
		}
	}
	if best != nil && bestDist <= maxDriftSec {
		return best
	}
	return nil
}

// downsampleSeries keeps at most max points, evenly spaced, always keeping the last one.
func downsampleSeries(points []ReservePoint, max int) []ReservePoint {
	if len(points) <= max || max < 2 {
		return points
	}
	step := float64(len(points)-1) / float64(max-1)
	out := make([]ReservePoint, 0, max)
	for i := 0; i < max; i++ {
		out = append(out, points[int(math.Round(float64(i)*step))])
	}
	return out
}

func (s *ReserveService) GetDashboard(ctx context.Context, days int) (*ReserveDashboardPayload, error) {
	if days < 1 {
		days = 1
	}
	if days > 90 {
		days = 90
	}
	thresholds := s.GetThresholds(ctx)
	nowTS := time.Now().Unix()

	type syncRow struct {
		Source        string         `db:"source"`
		LastOKTS      sql.NullInt64  `db:"last_ok_ts"`
		LastAttemptTS int64          `db:"last_attempt_ts"`
		LastError     sql.NullString `db:"last_error"`
	}
	var syncRows []syncRow
	_ = s.store.SelectContext(ctx, &syncRows, `SELECT source, last_ok_ts, last_attempt_ts, last_error FROM reserve_sync_status`)
	syncStatus := make(map[string]ReserveSyncStatus, len(syncRows))
	for _, r := range syncRows {
		st := ReserveSyncStatus{LastAttemptTS: r.LastAttemptTS}
		if r.LastOKTS.Valid {
			v := r.LastOKTS.Int64
			st.LastOKTS = &v
		}
		if r.LastError.Valid {
			v := r.LastError.String
			st.LastError = &v
		}
		syncStatus[r.Source] = st
	}

	type metaRow struct {
		AssetID   string          `db:"asset_id"`
		PriceUSD  sql.NullFloat64 `db:"price_usd"`
		ExtraJSON sql.NullString  `db:"extra_json"`
	}
	var metaRows []metaRow
	_ = s.store.SelectContext(ctx, &metaRows, `SELECT asset_id, price_usd, extra_json FROM reserve_asset_meta`)
	metaMap := make(map[string]metaRow, len(metaRows))
	for _, m := range metaRows {
		metaMap[m.AssetID] = m
	}

	lookbackDays := days + 2
	if lookbackDays < 35 {
		lookbackDays = 35
	}
	cutoff := nowTS - int64(lookbackDays)*86400

	cards := make([]ReserveCard, 0, len(ReserveAssets))
	for _, asset := range ReserveAssets {
		var points []ReservePoint
		if err := s.store.SelectContext(ctx, &points,
			`SELECT ts, balance, source FROM reserve_snapshots WHERE asset_id = ? AND ts >= ? ORDER BY ts ASC`,
			asset.ID, cutoff); err != nil {
			return nil, err
		}

		meta := metaMap[asset.ID]
		var priceUSD *float64
		if meta.PriceUSD.Valid {
			v := meta.PriceUSD.Float64
			priceUSD = &v
		}
		extra := map[string]any{}
		if meta.ExtraJSON.Valid && meta.ExtraJSON.String != "" {
			_ = json.Unmarshal([]byte(meta.ExtraJSON.String), &extra)
		}

		if len(points) == 0 {
			cards = append(cards, ReserveCard{
				ReserveAssetDef:  asset,
				Status:           "loading",
				PriceUSD:         priceUSD,
				ShortWindowLabel: "1H",
				ShortWindowSec:   3600,
				Threshold1H:      thresholds[asset.ID],
				Series:           []ReservePoint{},
				Extra:            extra,
			})
			continue
		}

		latest := points[len(points)-1]
		latestTS := latest.TS
		curBal := latest.Balance

		var deltaShort float64
		var shortSec int64 = 3600
		shortLabel := "1H"

		if ref1h := findReferencePoint(points, latestTS, 3600, 2400); ref1h != nil {
			deltaShort = curBal - ref1h.Balance
			shortSec = latestTS - ref1h.TS
			if shortSec < 60 {
				shortSec = 60
			}
			shortLabel = "1H"
		} else if len(points) >= 2 {
			prev := points[len(points)-2]
			deltaShort = curBal - prev.Balance
			shortSec = latestTS - prev.TS
			if shortSec < 60 {
				shortSec = 60
			}
			hrs := float64(shortSec) / 3600.0
			switch {
			case hrs < 0.75:
				// Live series that are under an hour old: show the real span.
				shortLabel = fmt.Sprintf("%d分钟", int(math.Round(hrs*60)))
			case hrs < 1.5:
				shortLabel = "1H"
			case hrs < 20:
				shortLabel = fmt.Sprintf("%dH", int(math.Round(hrs)))
			default:
				shortLabel = "24H"
			}
		}

		var delta24h *float64
		if ref24h := findReferencePoint(points, latestTS, 86400, 18*3600); ref24h != nil {
			d := curBal - ref24h.Balance
			delta24h = &d
		}
		var delta7d *float64
		if ref7d := findReferencePoint(points, latestTS, 7*86400, 36*3600); ref7d != nil {
			d := curBal - ref7d.Balance
			delta7d = &d
		}

		chartCutoff := latestTS - int64(days)*86400
		series := make([]ReservePoint, 0, len(points))
		for _, p := range points {
			if p.TS >= chartCutoff {
				series = append(series, p)
			}
		}
		if len(series) < 2 && len(points) >= 2 {
			start := len(points) - 30
			if start < 0 {
				start = 0
			}
			series = points[start:]
		}
		series = downsampleSeries(series, reserveMaxChartPoints)

		threshold := thresholds[asset.ID]
		scale := float64(shortSec) / 3600.0
		if scale < 1.0 {
			scale = 1.0
		} else if scale > 6.0 {
			scale = 6.0
		}
		effThreshold := threshold * scale

		isAnomaly := false
		anomalyReason := ""
		if math.Abs(deltaShort) >= effThreshold {
			isAnomaly = true
			anomalyReason = fmt.Sprintf("%s 变动超过阈值 (%.0f %s)", shortLabel, threshold, asset.Unit)
		} else if delta24h != nil {
			var dailyDeltas []float64
			for i := 1; i < len(points); i++ {
				dt := points[i].TS - points[i-1].TS
				if dt >= 12*3600 && dt <= 36*3600 {
					dailyDeltas = append(dailyDeltas, math.Abs(points[i].Balance-points[i-1].Balance))
				}
			}
			if len(dailyDeltas) >= 7 {
				var sum float64
				for _, x := range dailyDeltas {
					sum += x
				}
				mean := sum / float64(len(dailyDeltas))
				var varSum float64
				for _, x := range dailyDeltas {
					d := x - mean
					varSum += d * d
				}
				std := math.Sqrt(varSum / float64(len(dailyDeltas)))
				if std > 0 && math.Abs(*delta24h) >= mean+2.2*std && math.Abs(*delta24h) >= threshold {
					isAnomaly = true
					anomalyReason = "24H 净变动显著偏离 30 日均值 (>2.2σ)"
				}
			}
		}

		cards = append(cards, ReserveCard{
			ReserveAssetDef:  asset,
			Status:           "ready",
			CurrentBalance:   &curBal,
			LatestTS:         &latestTS,
			PriceUSD:         priceUSD,
			DeltaShort:       &deltaShort,
			ShortWindowLabel: shortLabel,
			ShortWindowSec:   shortSec,
			Delta24H:         delta24h,
			Delta7D:          delta7d,
			IsAnomaly:        isAnomaly,
			AnomalyReason:    anomalyReason,
			Threshold1H:      threshold,
			Series:           series,
			Extra:            extra,
		})
	}

	return &ReserveDashboardPayload{
		ServerTS:   nowTS,
		Days:       days,
		IsSyncing:  s.IsSyncing(),
		Cards:      cards,
		SyncStatus: syncStatus,
	}, nil
}
