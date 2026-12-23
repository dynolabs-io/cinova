package store

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestWaitForIdleModel needs a disposable Valkey in TEST_REDIS_URL.
func TestWaitForIdleModel(t *testing.T) {
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL is not set")
	}
	ctx := context.Background()
	r, err := NewRedisStore(ctx, url)
	must(t, err)
	defer r.Close()

	must(t, r.client.Del(ctx, modelInUseKey).Err())
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	must(t, r.WaitForIdleModel(short))

	must(t, r.MarkModelInUse(ctx))
	if err := r.WaitForIdleModel(short); err == nil {
		t.Error("did not wait")
	}
	must(t, r.client.PExpire(ctx, modelInUseKey, 200*time.Millisecond).Err())
	start := time.Now()
	must(t, r.WaitForIdleModel(ctx))
	if d := time.Since(start); d < 100*time.Millisecond || d > 2*time.Second {
		t.Errorf("waited %s", d)
	}
}
