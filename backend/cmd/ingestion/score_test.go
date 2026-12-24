package main

import "testing"

func TestDisplayScore(t *testing.T) {
	if displayScore(-1, 10, 1) != nil {
		t.Fatal("absent score must be nil")
	}
	for _, c := range []struct {
		score, scale float64
		decimals     int
		want         float64
	}{{0.87, 10, 1, 8.7}, {0.93, 100, 0, 93}, {0, 100, 0, 0}} {
		if got := displayScore(c.score, c.scale, c.decimals); got == nil || *got != c.want {
			t.Errorf("displayScore(%v, %v) = %v, want %v", c.score, c.scale, got, c.want)
		}
	}
}

func TestWhenTheQualitySampleRaisesTheAlarm(t *testing.T) {
	const checks = 9 * qualitySample
	for failures, alarm := range map[float64]bool{24: false, 25: true} {
		if rate := 1 - failures/checks; (rate < qualityMinPass) != alarm {
			t.Errorf("%g of %d checks failed: alarm %t, want %t", failures, checks, !alarm, alarm)
		}
	}
}
