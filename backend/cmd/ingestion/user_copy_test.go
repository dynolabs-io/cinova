package main

import (
	"strings"
	"testing"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func TestCheckShrunk(t *testing.T) {
	copies := []models.UserCopy{
		{TakenAt: time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC), Records: 3},
		{TakenAt: time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC), Records: 100},
	}
	if err := checkShrunk(50, copies); err != nil {
		t.Error(err)
	}
	if err := checkShrunk(0, nil); err != nil {
		t.Error(err)
	}
	// Also when a night with the emptied graph has passed already
	if err := checkShrunk(3, copies); err == nil || !strings.HasSuffix(err.Error(), "--mode=restore-users --copy=2026-12-22T01:00:00Z") {
		t.Error(err)
	}
}
