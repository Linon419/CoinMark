package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/jmoiron/sqlx"

	"coinmark/api-go/internal/repo/sqlite"
)

func GetSetting(ctx context.Context, store *sqlite.Store, key string) (string, bool, error) {
	var val string
	err := store.GetContext(ctx, &val, `SELECT value FROM app_settings WHERE key = ?`, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func SetSetting(ctx context.Context, store *sqlite.Store, key, value string) error {
	nowMs := time.Now().UnixMilli()
	return store.Write(ctx, func(_ context.Context, tx *sqlx.Tx) error {
		_, err := tx.Exec(`INSERT INTO app_settings (key, value, updated_ms)
VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_ms = excluded.updated_ms`,
			key, value, nowMs)
		return err
	})
}

func GetSettingJSON(ctx context.Context, store *sqlite.Store, key string, dst any) (bool, error) {
	raw, ok, err := GetSetting(ctx, store, key)
	if err != nil || !ok {
		return ok, err
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return false, err
	}
	return true, nil
}

func SetSettingJSON(ctx context.Context, store *sqlite.Store, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return SetSetting(ctx, store, key, string(b))
}
