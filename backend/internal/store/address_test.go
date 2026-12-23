package store

import (
	"context"
	"strings"
	"testing"
)

func TestErrorsDoNotShowThePassword(t *testing.T) {
	ctx := context.Background()
	for _, password := range []string{"hidden%zz", "hidden/x", "hid den", "hidden#x"} {
		if _, err := NewRedisStore(ctx, "redis://:"+password+"@127.0.0.1:1"); err == nil || strings.Contains(err.Error(), "hid") {
			t.Errorf("cache: %v", err)
		}
		if _, err := NewPostgresStore(ctx, "postgres://app:"+password+"@127.0.0.1:1/db?connect_timeout=1"); err == nil || strings.Contains(err.Error(), "hid") {
			t.Errorf("database: %v", err)
		}
	}
}
