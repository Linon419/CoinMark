package service

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"

	"coinmark/api-go/internal/repo/sqlite"
)

type AlertPrefs struct {
	Enabled              bool    `json:"enabled"`
	ReservesEnabled      bool    `json:"reserves_enabled"`
	CryptoOptionsEnabled bool    `json:"crypto_options_enabled"`
	USOptionsEnabled     bool    `json:"us_options_enabled"`
	PositionsEnabled     bool    `json:"positions_enabled"`
	EtfEnabled           bool    `json:"etf_enabled"`
	USUOAMinPremiumUSD   float64 `json:"us_uoa_min_premium_usd"`
}

func defaultAlertPrefs(tgEnabled bool) AlertPrefs {
	return AlertPrefs{
		Enabled:              tgEnabled,
		ReservesEnabled:      true,
		CryptoOptionsEnabled: true,
		USOptionsEnabled:     true,
		PositionsEnabled:     true,
		EtfEnabled:           true,
		USUOAMinPremiumUSD:   1000000,
	}
}

type AlertLogRow struct {
	ID        int64  `db:"id" json:"id"`
	DedupeKey string `db:"dedupe_key" json:"dedupe_key"`
	Category  string `db:"category" json:"category"`
	Title     string `db:"title" json:"title"`
	Body      string `db:"body" json:"body"`
	SentOK    bool   `db:"sent_ok" json:"sent_ok"`
	ErrorMsg  string `db:"error_msg" json:"error_msg"`
	CreatedMs int64  `db:"created_ms" json:"created_ms"`
}

type AlertService struct {
	store     *sqlite.Store
	client    *http.Client
	botToken  string
	chatID    string
	tgEnabled bool

	emitMu   sync.Mutex
	inFlight map[string]bool

	stateMu    sync.Mutex
	termInvert map[string]bool // last seen IV term inversion per currency
}

func NewAlertService(store *sqlite.Store, tgEnabled bool, botToken, chatID string) *AlertService {
	return &AlertService{
		store:     store,
		client:    newHTTPClient(15 * time.Second),
		botToken:  strings.TrimSpace(botToken),
		chatID:    strings.TrimSpace(chatID),
		tgEnabled: tgEnabled,
		inFlight:  make(map[string]bool),

		termInvert: make(map[string]bool),
	}
}

func (a *AlertService) IsConfigured() bool {
	return a.botToken != "" && a.chatID != ""
}

func (a *AlertService) GetPrefs(ctx context.Context) AlertPrefs {
	prefs, _ := a.loadPrefs(ctx)
	return prefs
}

// loadPrefs returns defaults only when nothing is saved yet. On a read or decode error it still
// returns defaults for display, plus the error, so senders can stay silent instead of treating
// every switch as on.
func (a *AlertService) loadPrefs(ctx context.Context) (AlertPrefs, error) {
	var saved AlertPrefs
	ok, err := GetSettingJSON(ctx, a.store, "alert_prefs", &saved)
	if err != nil {
		return defaultAlertPrefs(a.tgEnabled), err
	}
	if !ok {
		return defaultAlertPrefs(a.tgEnabled), nil
	}
	if saved.USUOAMinPremiumUSD <= 0 {
		saved.USUOAMinPremiumUSD = 1000000
	}
	return saved, nil
}

func (a *AlertService) SetPrefs(ctx context.Context, prefs AlertPrefs) (AlertPrefs, error) {
	if prefs.USUOAMinPremiumUSD <= 0 {
		prefs.USUOAMinPremiumUSD = 1000000
	}
	if err := SetSettingJSON(ctx, a.store, "alert_prefs", prefs); err != nil {
		return prefs, err
	}
	return prefs, nil
}

func (a *AlertService) ListLogs(ctx context.Context, limit int) ([]AlertLogRow, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var rows []AlertLogRow
	err := a.store.SelectContext(ctx, &rows,
		`SELECT id, dedupe_key, category, title, body, sent_ok, error_msg, created_ms
FROM alert_logs ORDER BY created_ms DESC LIMIT ?`, limit)
	if rows == nil {
		rows = []AlertLogRow{}
	}
	return rows, err
}

func (a *AlertService) PruneOldLogs(ctx context.Context, keepDays int) {
	if keepDays < 7 {
		keepDays = 30
	}
	cutoff := time.Now().AddDate(0, 0, -keepDays).UnixMilli()
	_ = a.store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		_, err := tx.Exec(`DELETE FROM alert_logs WHERE created_ms < ?`, cutoff)
		return err
	})
}

func (a *AlertService) recentlySentOK(ctx context.Context, dedupeKey string, cooldown time.Duration) bool {
	cutoff := time.Now().Add(-cooldown).UnixMilli()
	var cnt int
	// Only count successful deliveries so transient network errors do not silence future retries.
	err := a.store.GetContext(ctx, &cnt,
		`SELECT COUNT(1) FROM alert_logs WHERE dedupe_key = ? AND sent_ok = 1 AND created_ms >= ?`,
		dedupeKey, cutoff)
	return err == nil && cnt > 0
}

func (a *AlertService) recordLog(ctx context.Context, dedupeKey, category, title, body string, sentOK bool, errMsg string) {
	okInt := 0
	if sentOK {
		okInt = 1
	}
	_ = a.store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		_, err := tx.Exec(`INSERT INTO alert_logs (dedupe_key, category, title, body, sent_ok, error_msg, created_ms)
VALUES (?, ?, ?, ?, ?, ?, ?)`,
			dedupeKey, category, title, body, okInt, errMsg, time.Now().UnixMilli())
		return err
	})
}

func (a *AlertService) SendRaw(ctx context.Context, text string) error {
	if !a.IsConfigured() {
		return fmt.Errorf("telegram bot token or chat id not configured")
	}
	u := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", a.botToken)
	payload := map[string]any{
		"chat_id":                  a.chatID,
		"text":                     text,
		"disable_web_page_preview": true,
	}
	var resp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := fetchJSON(ctx, a.client, http.MethodPost, u, payload, nil, &resp); err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("telegram api: %s", resp.Description)
	}
	return nil
}

// Emit checks preferences + atomic in-flight & cooldown dedupe, sends via Telegram, and logs to SQLite.
func (a *AlertService) Emit(ctx context.Context, dedupeKey, category, title, body string, cooldown time.Duration) {
	prefs, err := a.loadPrefs(ctx)
	if err != nil {
		log.Printf("alert skipped (%s): cannot read alert prefs: %v", dedupeKey, err)
		return
	}
	if !prefs.Enabled {
		return
	}
	switch category {
	case "reserves":
		if !prefs.ReservesEnabled {
			return
		}
	case "crypto_options":
		if !prefs.CryptoOptionsEnabled {
			return
		}
	case "us_options":
		if !prefs.USOptionsEnabled {
			return
		}
	case "positions":
		if !prefs.PositionsEnabled {
			return
		}
	case "etf":
		if !prefs.EtfEnabled {
			return
		}
	}

	// Atomic per-key in-flight guard against concurrent duplicate emissions
	a.emitMu.Lock()
	if a.inFlight[dedupeKey] {
		a.emitMu.Unlock()
		return
	}
	a.inFlight[dedupeKey] = true
	a.emitMu.Unlock()
	defer func() {
		a.emitMu.Lock()
		delete(a.inFlight, dedupeKey)
		a.emitMu.Unlock()
	}()

	if cooldown > 0 && a.recentlySentOK(ctx, dedupeKey, cooldown) {
		return
	}

	fullMsg := fmt.Sprintf("【CoinMark】%s\n%s", title, body)
	if !a.IsConfigured() {
		// Still prevent log spam if unconfigured by checking any recent log
		if cooldown > 0 {
			cutoff := time.Now().Add(-cooldown).UnixMilli()
			var cnt int
			if err := a.store.GetContext(ctx, &cnt, `SELECT COUNT(1) FROM alert_logs WHERE dedupe_key = ? AND created_ms >= ?`, dedupeKey, cutoff); err == nil && cnt > 0 {
				return
			}
		}
		a.recordLog(ctx, dedupeKey, category, title, body, false, "TG 未配置（仅记录日志）")
		return
	}
	if err := a.SendRaw(ctx, fullMsg); err != nil {
		log.Printf("alert send error (%s): %v", dedupeKey, err)
		a.recordLog(ctx, dedupeKey, category, title, body, false, err.Error())
		return
	}
	a.recordLog(ctx, dedupeKey, category, title, body, true, "")
}

func (a *AlertService) SendTest(ctx context.Context) error {
	title := "测试推送"
	body := fmt.Sprintf("Telegram 通知链路正常 (%s)", time.Now().Format("2006-01-02 15:04:05"))
	err := a.SendRaw(ctx, fmt.Sprintf("【CoinMark】%s\n%s", title, body))
	if err != nil {
		a.recordLog(ctx, "test", "system", title, body, false, err.Error())
		return err
	}
	a.recordLog(ctx, "test", "system", title, body, true, "")
	return nil
}

func fmtWallPrice(v float64) string {
	if v <= 0 {
		return "N/A"
	}
	return fmt.Sprintf("$%.0f", v)
}

func (a *AlertService) NotifyReserveAnomaly(ctx context.Context, card ReserveCard) {
	if !card.IsAnomaly || card.DeltaShort == nil {
		return
	}
	dir := "净流入"
	if *card.DeltaShort < 0 {
		dir = "净流出"
	}
	title := fmt.Sprintf("交易所存量异动 · %s %s", card.ExchangeName, card.Symbol)
	body := fmt.Sprintf("%s %s %.2f %s\n触发原因：%s",
		card.ShortWindowLabel, dir, absFloat(*card.DeltaShort), card.Unit, card.AnomalyReason)
	dedupe := fmt.Sprintf("reserve:%s:%s", card.ID, time.Now().UTC().Format("2006-01-02-15"))
	a.Emit(ctx, dedupe, "reserves", title, body, 4*time.Hour)
}

func (a *AlertService) NotifyCryptoRadar(ctx context.Context, r *CryptoOptionsRadar) {
	if r == nil {
		return
	}
	if r.Squeeze4H.Fire == "up" || r.Squeeze4H.Fire == "down" {
		dir := "向上破轨 🔥"
		if r.Squeeze4H.Fire == "down" {
			dir = "向下破轨 🔥"
		}
		sweet := ""
		if r.SweetSpot {
			sweet = "\n⭐ 满足低 DVOL 买方甜点！"
		}
		title := fmt.Sprintf("%s 4H 挤压%s", r.Currency, dir)
		body := fmt.Sprintf("现价：$%.2f | BBW：%.2f%% | DVOL：%.1f (%.0f%%分位)\nGEX：%s | Put Wall：%s / Call Wall：%s%s",
			r.SpotPrice, r.Squeeze4H.BBWPercent, r.DVOLCurrent, r.DVOLPercentile90,
			r.GEXRegime, fmtWallPrice(r.PutWall), fmtWallPrice(r.CallWall), sweet)
		// Key on the bar that fired: the fire stays visible for 4 bars and must not push on each.
		dedupe := fmt.Sprintf("crypto:fire:%s:%d:%s", r.Currency, r.Squeeze4H.FireCloseTime, r.Squeeze4H.Fire)
		a.Emit(ctx, dedupe, "crypto_options", title, body, 6*time.Hour)
	}
	// Inversion can last for weeks in a sell-off, so only alert when it starts or ends.
	a.stateMu.Lock()
	flipped := termInversionChanged(a.termInvert, r.Currency, r.TermInverted)
	a.stateMu.Unlock()
	if flipped {
		state, title := "off", fmt.Sprintf("%s 期权 IV 期限倒挂解除", r.Currency)
		hint := "近端 IV 回落到远端以下，近期事件溢价消退"
		if r.TermInverted {
			state, title = "on", fmt.Sprintf("%s 期权 IV 期限倒挂", r.Currency)
			hint = "市场定价近期大事件，慎用裸买"
		}
		body := fmt.Sprintf("近端 IV %.1f%% / 远端 IV %.1f%%（%s）\n现价：$%.2f | 25D Skew：%+.1f%%",
			r.FrontIV, r.BackIV, hint, r.SpotPrice, r.Skew25Front)
		// One alert per direction per day, in case it flaps around the threshold.
		dedupe := fmt.Sprintf("crypto:term_inv:%s:%s:%s", r.Currency, state, time.Now().UTC().Format("2006-01-02"))
		a.Emit(ctx, dedupe, "crypto_options", title, body, 12*time.Hour)
	}
}

// termInversionChanged records the latest inversion state and reports whether it flipped.
// The first observation after a restart only sets the baseline.
func termInversionChanged(state map[string]bool, currency string, inverted bool) bool {
	prev, seen := state[currency]
	state[currency] = inverted
	return seen && prev != inverted
}

func (a *AlertService) NotifyUSDetail(ctx context.Context, d *USTickerDetail) {
	if d == nil {
		return
	}
	prefs := a.GetPrefs(ctx)
	// Only push when the top contract is also a big slice of the ticker's whole tape; on SPY/QQQ a
	// $10M+ contract is routine every day.
	if len(d.UOAContracts) > 0 && d.UOAContracts[0].PremiumUSD >= prefs.USUOAMinPremiumUSD &&
		d.UOAContracts[0].PremShare >= usUOAConcMinSharePct {
		top := d.UOAContracts[0]
		title, body := formatUSUOAAlert(d, top)
		// Key on the trading session, not the calendar day: the delayed chain keeps showing Friday's
		// tape all weekend, and the cooldown must outlast that.
		dedupe := fmt.Sprintf("us:uoa:%s:%s:%s", d.Symbol, top.Option, usSessionDate(d.LastTradeTime, time.Now()))
		a.Emit(ctx, dedupe, "us_options", title, body, 7*24*time.Hour)
	}
}

// formatUSUOAAlert lays out a UOA push as short labelled lines. It stays plain text because the
// same title and body are stored in alert_logs and shown in the web drawer.
func formatUSUOAAlert(d *USTickerDetail, top USOptionContract) (title, body string) {
	title = fmt.Sprintf("美股期权大额异动 · %s %s %.0f%s", d.Symbol, top.Expiry, top.Strike, top.Type)

	kind, icon := "Call", "🟢"
	if top.Type == "P" {
		kind, icon = "Put", "🔴"
	}
	side := map[string]string{"buy": "偏主动买", "sell": "偏主动卖", "mid": "中间价成交"}[top.Side]
	if side == "" {
		side = "方向未知"
	}
	// What the inferred side usually means; only for a clear buy or sell.
	meaning := map[string]string{
		"buyC": "买 Call，偏看涨", "sellC": "卖 Call，偏看不涨",
		"buyP": "买 Put，偏看跌/对冲", "sellP": "卖 Put，偏看不跌",
	}[top.Side+top.Type]
	if meaning != "" {
		side += " → " + meaning
	}
	gex := "正 Gamma（波动易被压住）"
	if d.GEXRegime == "negative" {
		gex = "负 Gamma（波动易被放大）"
	}

	lines := []string{
		fmt.Sprintf("%s %s %s · 行权价 $%s · 剩 %.0f 天", icon, d.Symbol, kind, trimFloat(top.Strike), top.DTE),
		"",
		fmt.Sprintf("💰 权利金 ≈ $%.0f万（占全天 %.1f%%）", top.PremiumUSD/1e4, top.PremShare),
		fmt.Sprintf("📊 成交 %s 张 / OI %s → %.1f 倍", commaInt(top.Volume), commaInt(top.OpenInterest), top.VolOIRatio),
		fmt.Sprintf("🧭 %s（推断）", side),
		"",
		fmt.Sprintf("📈 现价 $%.2f（%+.2f%%）", d.SpotPrice, d.ChangePct),
		fmt.Sprintf("🌡 IV30 %.1f%% · %s", d.IV30, gex),
	}
	return title, strings.Join(lines, "\n")
}

func trimFloat(v float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
}

func commaInt(v float64) string {
	s := fmt.Sprintf("%.0f", v)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		s = "-" + s
	}
	return s
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
