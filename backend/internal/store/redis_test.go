package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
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

// A steady caller gets in again when the window has ended. Needs a disposable Valkey in TEST_REDIS_URL.
func TestACountEndsWithItsWindow(t *testing.T) {
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL is not set")
	}
	ctx := context.Background()
	r, err := NewRedisStore(ctx, url)
	must(t, err)
	defer r.Close()

	key := "cinova:test:" + uuid.NewString()
	highest, last := 0, 0
	for range 12 { // three seconds, a window has one: go-redis knows no shorter one
		last, err = r.count(ctx, key, time.Second)
		must(t, err)
		highest = max(highest, last)
		time.Sleep(250 * time.Millisecond)
	}
	if highest < 2 || highest > 6 {
		t.Errorf("counted up to %d and ended with %d, want a new start after each window", highest, last)
	}

	// Who hangs up is counted too
	gone, hangUp := context.WithCancel(ctx)
	hangUp()
	email := uuid.NewString() + "@example.com"
	for i := 1; i <= 11; i++ {
		allowed, err := r.CountSignIn(gone, email)
		must(t, err)
		if allowed != (i <= 10) {
			t.Errorf("try %d to sign in: allowed %v", i, allowed)
		}
	}
	if left := r.client.TTL(ctx, signInKey(email)).Val(); left < 14*time.Minute || left > 15*time.Minute {
		t.Errorf("the count of the tries to sign in ends in %s", left)
	}

	_, err = r.CountCostly(ctx, "chat", email)
	must(t, err)
	if left := r.client.TTL(ctx, "cinova:costly:chat:"+email).Val(); left < 9*time.Minute || left > 10*time.Minute {
		t.Errorf("the count of the messages ends in %s", left)
	}

	session := uuid.NewString()
	for i := 1; i <= rateLimitMax+1; i++ {
		allowed, remaining, err := r.CheckRateLimit(ctx, session)
		must(t, err)
		if allowed != (i <= rateLimitMax) || remaining != max(rateLimitMax-i, 0) {
			t.Errorf("search %d: allowed %v, %d remain", i, allowed, remaining)
		}
	}
	if left := r.client.TTL(ctx, "cinova:rl:"+session).Val(); left <= 0 || left > rateLimitWindow {
		t.Errorf("the count of the searches ends in %s", left)
	}
}
