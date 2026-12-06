package service

import (
	"math"
	"testing"
	"time"
)

func TestPickWallsStaysOnTheRightSideOfSpot(t *testing.T) {
	// Live SPY case: the biggest put exposure sat at 730 while spot was 723.78.
	strikes := map[float64]*StrikeGEX{
		700: {Strike: 700, PutGEX: -2e9, NetGEX: -2e9},
		730: {Strike: 730, PutGEX: -5e9, CallGEX: 1e9, NetGEX: -4e9},
		750: {Strike: 750, CallGEX: 3e9, NetGEX: 3e9},
		720: {Strike: 720, CallGEX: 4e9, NetGEX: 4e9},
	}
	put, call, _ := pickWalls(strikes, 723.78)
	if put != 700 {
		t.Fatalf("put wall %v, want 700 (largest put exposure at or below spot)", put)
	}
	if call != 750 {
		t.Fatalf("call wall %v, want 750 (largest call exposure at or above spot)", call)
	}
}

func TestUSMarketActive(t *testing.T) {
	ny := func(y int, m time.Month, d, h, min int) time.Time {
		return time.Date(y, m, d, h, min, 0, 0, nyLocation)
	}
	cases := []struct {
		at   time.Time
		want bool
	}{
		{ny(2026, 12, 4, 10, 0), true},  // Friday mid-session
		{ny(2026, 12, 4, 16, 10), true}, // just after the close, delayed data still settling
		{ny(2026, 12, 4, 17, 0), false}, // Friday evening
		{ny(2026, 12, 5, 11, 0), false}, // Saturday
		{ny(2026, 12, 6, 11, 0), false}, // Sunday
		{ny(2026, 12, 7, 9, 0), false},  // Monday pre-market
		{ny(2026, 12, 7, 9, 30), true},  // Monday open
	}
	for _, c := range cases {
		if got := usMarketActive(c.at.UTC()); got != c.want {
			t.Errorf("%s: active=%v, want %v", c.at.Format(time.RFC1123), got, c.want)
		}
	}
}

func TestUSSessionDate(t *testing.T) {
	now := time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC)
	if got := usSessionDate("2026-12-04T15:59:59", now); got != "2026-12-04" {
		t.Fatalf("session date %q, want the last trade's date", got)
	}
	if got := usSessionDate("", now); got != "2026-12-05" {
		t.Fatalf("fallback session date %q, want today in New York", got)
	}
}

func TestInferTradeSide(t *testing.T) {
	cases := []struct {
		last, bid, ask float64
		want           string
	}{
		{4.78, 4.69, 4.78, "buy"},
		{4.69, 4.69, 4.78, "sell"},
		{4.73, 4.69, 4.78, "mid"},
		{4.73, 0, 4.78, ""},
		{0, 4.69, 4.78, ""},
	}
	for _, c := range cases {
		if got := inferTradeSide(c.last, c.bid, c.ask); got != c.want {
			t.Errorf("last=%v bid=%v ask=%v: side %q, want %q", c.last, c.bid, c.ask, got, c.want)
		}
	}
}

func TestIsUOACandidate(t *testing.T) {
	cases := []struct {
		name                          string
		dte, vol, volOI, prem, absDel float64
		want                          bool
	}{
		{"directional call", 20, 2000, 3, 500000, 0.4, true},
		{"deep ITM stock replacement", 33, 2171, 2.98, 3e7, 0.98, false},
		{"lottery ticket", 20, 5000, 5, 200000, 0.05, false},
		{"one-day contract", 1.6, 50000, 8, 2.5e7, 0.45, false},
		{"thin premium", 20, 500, 3, 30000, 0.4, false},
	}
	for _, c := range cases {
		if got := isUOACandidate(c.dte, c.vol, c.volOI, c.prem, c.absDel); got != c.want {
			t.Errorf("%s: candidate=%v, want %v", c.name, got, c.want)
		}
	}
}

func TestUOAConcentrated(t *testing.T) {
	// SPY: $25.9M top contract out of $1.79B traded is routine.
	if uoaConcentrated(25.9e6, 1786e6) {
		t.Fatal("SPY top contract flagged, want not concentrated")
	}
	// COIN: $6.1M out of $169M is a real outlier.
	if !uoaConcentrated(6.1e6, 169e6) {
		t.Fatal("COIN top contract not flagged, want concentrated")
	}
	if uoaConcentrated(9e5, 1e7) {
		t.Fatal("sub-$1M contract flagged")
	}
}

func TestDailyRealizedVol(t *testing.T) {
	// Alternating +1% / -1% daily moves: std of log returns ~1%, annualized ~15.9%.
	closes := []float64{100}
	for i := 0; i < 30; i++ {
		if i%2 == 0 {
			closes = append(closes, closes[len(closes)-1]*1.01)
		} else {
			closes = append(closes, closes[len(closes)-1]/1.01)
		}
	}
	got := dailyRealizedVol(closes, 21)
	if math.Abs(got-15.9) > 0.5 {
		t.Fatalf("rv %v, want about 15.9", got)
	}
	if dailyRealizedVol(closes[:3], 21) != 0 {
		t.Fatal("too few closes should give 0")
	}
}

func TestAppendSpotIfHistoryLags(t *testing.T) {
	hist := []dailyClose{{Date: "2026-12-02", Close: 151.72}, {Date: "2026-12-03", Close: 150.57}}
	got := appendSpotIfHistoryLags(hist, "2026-12-04T15:59:59", 134.02)
	if len(got) != 3 || got[2] != 134.02 {
		t.Fatalf("closes %v, want spot appended for the missing session", got)
	}
	got = appendSpotIfHistoryLags(hist, "2026-12-03T15:59:59", 150.57)
	if len(got) != 2 {
		t.Fatalf("closes %v, want no duplicate when history is current", got)
	}
}
