package service

import "testing"

func TestDownsampleSeries(t *testing.T) {
	var pts []ReservePoint
	for i := 0; i < 3000; i++ {
		pts = append(pts, ReservePoint{TS: int64(i * 180), Balance: float64(i)})
	}
	got := downsampleSeries(pts, 600)
	if len(got) != 600 {
		t.Fatalf("len %d, want 600", len(got))
	}
	if got[0].TS != pts[0].TS || got[len(got)-1].TS != pts[len(pts)-1].TS {
		t.Fatalf("first/last not kept: %v .. %v", got[0], got[len(got)-1])
	}
	for i := 1; i < len(got); i++ {
		if got[i].TS <= got[i-1].TS {
			t.Fatalf("not strictly increasing at %d", i)
		}
	}
	if short := downsampleSeries(pts[:10], 600); len(short) != 10 {
		t.Fatalf("short series changed: %d", len(short))
	}
}

func TestFindReferencePointOnLiveSeries(t *testing.T) {
	// Readings every 3 minutes for 3 hours: the 1H reference must sit 60 minutes back.
	var pts []ReservePoint
	for i := 0; i <= 60; i++ {
		pts = append(pts, ReservePoint{TS: int64(i * 180), Balance: float64(i)})
	}
	latest := pts[len(pts)-1].TS
	ref := findReferencePoint(pts, latest, 3600, 2400)
	if ref == nil || latest-ref.TS != 3600 {
		t.Fatalf("1H reference %+v, want exactly 3600s back", ref)
	}
}
