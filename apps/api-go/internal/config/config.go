package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	TZ string

	// SQLite database path
	DatabaseURL string

	// HTTP server
	Host          string
	Port          int
	APIAdminToken string // optional Bearer token protecting write endpoints (POST/PUT/DELETE)

	// US Spot Crypto ETF Daily Flows (SoSoValue)
	SoSoValueAPIKey   string
	EtfFlowAssets     string
	FlareSolverrURL   string
	EtfFlowPageAssets string

	// Exchange Reserve Monitor sync intervals
	ReserveFullSyncSec int
	ReserveFastSyncSec int

	// Options scanners
	USWatchlistDefault string

	// Telegram notifications (lightweight Bot API, no Redis required)
	TGEnabled        bool
	TGNotifyBotToken string
	TGNotifyChatID   string
}

func Load() (*Config, error) {
	rawDB := envStr("DATABASE_URL", "./data/coinmark.db")
	dbPath := normalizeSQLitePath(rawDB)
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}

	cfg := &Config{
		TZ: envStr("TZ", "Australia/Sydney"),

		DatabaseURL: dbPath,

		Host:          envStr("API_HOST", "0.0.0.0"),
		Port:          envInt("API_PORT", 8000),
		APIAdminToken: strings.TrimSpace(os.Getenv("API_ADMIN_TOKEN")),

		SoSoValueAPIKey:   strings.TrimSpace(os.Getenv("SOSOVALUE_API_KEY")),
		EtfFlowAssets:     envStr("ETF_FLOW_ASSETS", "BTC,ETH,SOL,XRP,LTC,DOGE,LINK,AVAX"),
		FlareSolverrURL:   strings.TrimSpace(os.Getenv("FLARESOLVERR_URL")),
		EtfFlowPageAssets: envStr("ETF_FLOW_PAGE_ASSETS", ""),

		ReserveFullSyncSec: envInt("RESERVE_FULL_SYNC_SEC", 600),
		ReserveFastSyncSec: envInt("RESERVE_FAST_SYNC_SEC", 180),

		USWatchlistDefault: envStr("US_OPTIONS_WATCHLIST", "SPY,QQQ,IBIT,NVDA,TSLA,AAPL,MSFT,META,AMZN,AMD,COIN,MSTR"),

		TGEnabled:        envBool("TG_ENABLED", false),
		TGNotifyBotToken: strings.TrimSpace(os.Getenv("TG_NOTIFY_BOT_TOKEN")),
		TGNotifyChatID:   strings.TrimSpace(os.Getenv("TG_NOTIFY_CHAT_ID")),
	}

	if cfg.Port <= 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("invalid API_PORT: %d", cfg.Port)
	}
	return cfg, nil
}

func normalizeSQLitePath(raw string) string {
	s := strings.TrimSpace(raw)
	for _, prefix := range []string{"sqlite+aiosqlite:///", "sqlite:///"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimPrefix(s, prefix)
			break
		}
	}
	if s == "" {
		return "./data/coinmark.db"
	}
	return s
}

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func envBool(key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if v == "" {
		return def
	}
	return v == "1" || v == "true" || v == "yes" || v == "on"
}
