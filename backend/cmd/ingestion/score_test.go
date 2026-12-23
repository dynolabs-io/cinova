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
