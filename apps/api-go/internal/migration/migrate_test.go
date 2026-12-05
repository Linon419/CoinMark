package migration

import (
	"context"
	"path/filepath"
	"testing"

	"coinmark/api-go/internal/repo/sqlite"
)

func TestMigrate(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	if err := Migrate(ctx, store); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	if err := Migrate(ctx, store); err != nil {
		t.Fatalf("second migrate (idempotent): %v", err)
	}

	tables := []string{
		"etf_flows",
		"reserve_snapshots",
		"reserve_asset_meta",
		"reserve_sync_status",
		"app_settings",
		"option_positions",
		"alert_logs",
	}
	for _, tbl := range tables {
		var name string
		err := store.GetContext(ctx, &name, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl)
		if err != nil || name != tbl {
			t.Fatalf("expected table %s to exist, got name=%q err=%v", tbl, name, err)
		}
	}
}
