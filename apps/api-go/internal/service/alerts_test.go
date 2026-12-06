package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"coinmark/api-go/internal/migration"
	"coinmark/api-go/internal/repo/sqlite"
)

// newTestAlerts returns an AlertService with no bot token, so Emit only writes alert_logs.
func newTestAlerts(t *testing.T) (*AlertService, *sqlite.Store) {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := migration.Migrate(ctx, store); err != nil {
		t.Fatal(err)
	}
	return NewAlertService(store, true, "", ""), store
}

func countAlertLogs(t *testing.T, store *sqlite.Store) int {
	t.Helper()
	var n int
	if err := store.GetContext(context.Background(), &n, `SELECT COUNT(1) FROM alert_logs`); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEmitRespectsDisabledCategory(t *testing.T) {
	ctx := context.Background()
	a, store := newTestAlerts(t)
	prefs := defaultAlertPrefs(true)
	prefs.USOptionsEnabled = false
	if _, err := a.SetPrefs(ctx, prefs); err != nil {
		t.Fatal(err)
	}
	a.Emit(ctx, "k1", "us_options", "t", "b", time.Hour)
	if n := countAlertLogs(t, store); n != 0 {
		t.Fatalf("美股期权开关已关，不应推送，实际 %d 条", n)
	}
	a.Emit(ctx, "k2", "reserves", "t", "b", time.Hour)
	if n := countAlertLogs(t, store); n != 1 {
		t.Fatalf("其它类别仍应推送，实际 %d 条", n)
	}
}

func TestEmitSkipsWhenPrefsUnreadable(t *testing.T) {
	ctx := context.Background()
	a, store := newTestAlerts(t)
	if err := SetSetting(ctx, store, "alert_prefs", "{not json"); err != nil {
		t.Fatal(err)
	}
	a.Emit(ctx, "k1", "us_options", "t", "b", time.Hour)
	if n := countAlertLogs(t, store); n != 0 {
		t.Fatalf("读不到推送设置时不应按默认全开去推送，实际 %d 条", n)
	}
}

func TestFormatUSUOAAlert(t *testing.T) {
	d := &USTickerDetail{}
	d.Symbol = "COIN"
	d.SpotPrice = 89.11
	d.ChangePct = -6.22
	d.IV30 = 92
	d.GEXRegime = "negative"
	top := USOptionContract{Expiry: "2027-09-17", DTE: 285, Strike: 75, Type: "P",
		Volume: 3718, OpenInterest: 187, VolOIRatio: 19.88, PremiumUSD: 6.08e6, PremShare: 3.6, Side: "sell"}
	title, body := formatUSUOAAlert(d, top)
	if title != "美股期权大额异动 · COIN 2027-09-17 75P" {
		t.Fatalf("标题不对: %q", title)
	}
	for _, want := range []string{"$608万", "3.6%", "3,718", "19.9 倍", "偏主动卖", "卖 Put", "285 天", "$89.11", "-6.22%", "92.0%", "负 Gamma"} {
		if !strings.Contains(body, want) {
			t.Fatalf("正文缺少 %q:\n%s", want, body)
		}
	}
}
