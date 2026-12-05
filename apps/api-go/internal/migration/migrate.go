package migration

import (
	"context"
	"log"

	"github.com/jmoiron/sqlx"

	"coinmark/api-go/internal/repo/sqlite"
)

func Migrate(ctx context.Context, store *sqlite.Store) error {
	return store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		for _, ddl := range schemaDDL {
			if _, err := tx.Exec(ddl); err != nil {
				log.Printf("migration exec error: %v, sql: %.120s", err, ddl)
				return err
			}
		}
		return nil
	})
}

var schemaDDL = []string{
	// etf_flows: US spot crypto ETF daily net flows (SoSoValue)
	`CREATE TABLE IF NOT EXISTS etf_flows (
		asset VARCHAR(16) NOT NULL,
		date VARCHAR(10) NOT NULL,
		net_inflow DOUBLE PRECISION NOT NULL DEFAULT 0,
		value_traded DOUBLE PRECISION NOT NULL DEFAULT 0,
		net_assets DOUBLE PRECISION NOT NULL DEFAULT 0,
		cum_net_inflow DOUBLE PRECISION NOT NULL DEFAULT 0,
		updated_ms BIGINT NOT NULL,
		PRIMARY KEY (asset, date)
	)`,
	`CREATE INDEX IF NOT EXISTS ix_etf_flows_date ON etf_flows (date)`,

	// reserve_snapshots: Binance & Hyperliquid exchange reserve balance history
	`CREATE TABLE IF NOT EXISTS reserve_snapshots (
		asset_id TEXT NOT NULL,
		ts INTEGER NOT NULL,
		balance REAL NOT NULL,
		source TEXT NOT NULL DEFAULT 'defillama',
		PRIMARY KEY (asset_id, ts)
	)`,
	`CREATE INDEX IF NOT EXISTS ix_reserve_snapshots_asset_ts ON reserve_snapshots (asset_id, ts DESC)`,

	// reserve_asset_meta: latest USD price and metadata per reserve asset
	`CREATE TABLE IF NOT EXISTS reserve_asset_meta (
		asset_id TEXT PRIMARY KEY,
		price_usd REAL,
		updated_at INTEGER NOT NULL DEFAULT 0,
		extra_json TEXT
	)`,

	// reserve_sync_status: sync health per reserve data source
	`CREATE TABLE IF NOT EXISTS reserve_sync_status (
		source TEXT PRIMARY KEY,
		last_ok_ts INTEGER,
		last_attempt_ts INTEGER NOT NULL DEFAULT 0,
		last_error TEXT
	)`,

	// app_settings: generic key/value store for thresholds, watchlist, alert prefs
	`CREATE TABLE IF NOT EXISTS app_settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		updated_ms BIGINT NOT NULL DEFAULT 0
	)`,

	// option_positions: tracked multi-leg options portfolios (Binance Crypto & US CBOE)
	`CREATE TABLE IF NOT EXISTS option_positions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		market TEXT NOT NULL DEFAULT 'crypto', -- 'crypto' | 'us'
		underlying TEXT NOT NULL,              -- e.g. 'BTC', 'ETH', 'SPY', 'NVDA'
		strategy TEXT NOT NULL DEFAULT 'custom',
		notes TEXT NOT NULL DEFAULT '',
		legs_json TEXT NOT NULL,               -- JSON array of OptionLeg
		alert_take_profit REAL,                -- optional net value >= target
		alert_stop_loss REAL,                  -- optional net value <= target
		alert_enabled INTEGER NOT NULL DEFAULT 0,
		created_ms BIGINT NOT NULL,
		updated_ms BIGINT NOT NULL
	)`,

	// alert_logs: deduplication & recent Telegram alert history
	`CREATE TABLE IF NOT EXISTS alert_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		dedupe_key TEXT NOT NULL,
		category TEXT NOT NULL,
		title TEXT NOT NULL,
		body TEXT NOT NULL,
		sent_ok INTEGER NOT NULL DEFAULT 1,
		error_msg TEXT NOT NULL DEFAULT '',
		created_ms BIGINT NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS ix_alert_logs_dedupe ON alert_logs (dedupe_key, created_ms DESC)`,
	`CREATE INDEX IF NOT EXISTS ix_alert_logs_created ON alert_logs (created_ms DESC)`,
}
