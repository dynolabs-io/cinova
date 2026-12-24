package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// searchCacheTTL is the duration for which NL search results are cached.
	searchCacheTTL = time.Hour

	// An account or an anonymous session may send rateLimitMax searches in rateLimitWindow.
	rateLimitWindow = time.Minute
	rateLimitMax    = 30

	// And costlyMax messages to the chat in costlyWindow, and as many recordings to write down.
	costlyWindow = 10 * time.Minute
	costlyMax    = 30

	// An account takes signInMax wrong passwords in signInWindow.
	signInWindow = 15 * time.Minute
	signInMax    = 10
)

// RedisStore wraps a Redis/Valkey client and provides caching and rate-limiting.
type RedisStore struct {
	client *redis.Client
}

// RedisClient is an alias for RedisStore for ergonomic use in other packages.
type RedisClient = RedisStore

// NewRedisStore connects to Redis/Valkey using the given URL.
func NewRedisStore(ctx context.Context, redisURL string) (*RedisStore, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, errors.New("the address of the cache is not valid (special characters in the password must be percent-encoded)") // err would quote the password
	}
	opts.PoolSize = 10
	opts.MinIdleConns = 2
	opts.ConnMaxLifetime = 30 * time.Minute
	opts.ContextTimeoutEnabled = true // otherwise brief has no effect on a read

	client := redis.NewClient(opts)
	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("redis ping: %w", err)
	}
	return &RedisStore{client: client}, nil
}

// Close releases the Redis connection pool.
func (r *RedisStore) Close() error {
	return r.client.Close()
}

// Ping checks Redis connectivity.
func (r *RedisStore) Ping(ctx context.Context) error {
	return r.client.Ping(ctx).Err()
}

// ---- Search result cache ----

// CacheSearchResults stores marshalled search results under a key derived from
// the query and country. TTL is searchCacheTTL (1 hour).
func (r *RedisStore) CacheSearchResults(ctx context.Context, query, country string, results interface{}) error {
	key := searchCacheKey(query, country)
	data, err := json.Marshal(results)
	if err != nil {
		return fmt.Errorf("marshal search results: %w", err)
	}
	return r.client.Set(ctx, key, data, searchCacheTTL).Err()
}

// GetCachedSearchResults retrieves previously cached search results. Returns
// (nil, nil) on cache miss.
func (r *RedisStore) GetCachedSearchResults(ctx context.Context, query, country string) ([]byte, error) {
	key := searchCacheKey(query, country)
	data, err := r.client.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get cached search: %w", err)
	}
	return data, nil
}

// InvalidateSearchCache removes all search-related cache entries (e.g. after ingestion).
func (r *RedisStore) InvalidateSearchCache(ctx context.Context) error {
	keys, err := r.client.Keys(ctx, "cinova:search:*").Result()
	if err != nil {
		return fmt.Errorf("scan search cache keys: %w", err)
	}
	if len(keys) == 0 {
		return nil
	}
	return r.client.Del(ctx, keys...).Err()
}

// brief is the time for an operation that a sign-in waits for. It does not end when the caller
// hangs up, or a try to sign in would not be counted.
func brief(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), time.Second)
}

// ---- Recommendation cache ----

// InvalidateRecommendations removes the cached recommendations for a subject.
func (r *RedisStore) InvalidateRecommendations(ctx context.Context, subjectID string) error {
	ctx, cancel := brief(ctx)
	defer cancel()
	keys, err := r.client.Keys(ctx, fmt.Sprintf("cinova:rec:%s:*", subjectID)).Result()
	if err != nil {
		return fmt.Errorf("scan rec cache keys: %w", err)
	}
	if len(keys) == 0 {
		return nil
	}
	return r.client.Del(ctx, keys...).Err()
}

// ---- Rate limiting ----

// count adds one to a counter, which starts again one window after its first count. Only the first
// count sets the end: if each one moved it, somebody who goes on steadily would never get in again.
func (r *RedisStore) count(ctx context.Context, key string, window time.Duration) (int, error) {
	ctx, cancel := brief(ctx)
	defer cancel()
	pipe := r.client.TxPipeline()
	n := pipe.Incr(ctx, key)
	pipe.ExpireNX(ctx, key, window)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, fmt.Errorf("count a request: %w", err)
	}
	return int(n.Val()), nil
}

// CheckRateLimit returns (allowed bool, remaining int, err) for one more search. owner is
// the ID of the account or of the anonymous session.
func (r *RedisStore) CheckRateLimit(ctx context.Context, owner string) (bool, int, error) {
	count, err := r.count(ctx, "cinova:rl:"+owner, rateLimitWindow)
	if err != nil {
		return false, 0, err
	}
	remaining := rateLimitMax - count
	if remaining < 0 {
		remaining = 0
	}
	return count <= rateLimitMax, remaining, nil
}

// CountCostly counts one more request that a provider is paid for, and tells whether the owner may
// still send it. what is the kind of the request: each kind has a count of its own.
func (r *RedisStore) CountCostly(ctx context.Context, what, owner string) (bool, error) {
	count, err := r.count(ctx, "cinova:costly:"+what+":"+owner, costlyWindow)
	return count <= costlyMax, err
}

// CountSignIn counts a try to sign in and tells whether its password may be looked at. It counts
// before the password is known to be wrong, so that many tries at once do not slip through.
// ForgetSignIns takes the count back when the password is right.
func (r *RedisStore) CountSignIn(ctx context.Context, email string) (bool, error) {
	count, err := r.count(ctx, signInKey(email), signInWindow)
	return count <= signInMax, err
}

// ForgetSignIns starts the count of an account again.
func (r *RedisStore) ForgetSignIns(ctx context.Context, email string) error {
	ctx, cancel := brief(ctx)
	defer cancel()
	return r.client.Del(ctx, signInKey(email)).Err()
}

// signInKey hides the email, which can be as long as a person likes.
func signInKey(email string) string {
	sum := sha256.Sum256([]byte(email))
	return "cinova:signin:" + hex.EncodeToString(sum[:])
}

// ---- Generic key-value ----

// Get retrieves a raw string value. Returns ("", nil) on cache miss.
func (r *RedisStore) Get(ctx context.Context, key string) (string, error) {
	val, err := r.client.Get(ctx, key).Result()
	if err == redis.Nil {
		return "", nil
	}
	return val, err
}

// Set stores a raw string value with an optional TTL.
func (r *RedisStore) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	return r.client.Set(ctx, key, value, ttl).Err()
}

// ---- Model in use ----

const (
	modelInUseKey = "cinova:model:in-use"

	// modelInUseTTL covers a long chat answer and the time to read it and ask again.
	modelInUseTTL = 2 * time.Minute
)

// MarkModelInUse tells the batch jobs that somebody is chatting or searching.
func (r *RedisStore) MarkModelInUse(ctx context.Context) error {
	return r.client.Set(ctx, modelInUseKey, "1", modelInUseTTL).Err()
}

// WaitForIdleModel returns once nobody has used the chat or the search for a while.
func (r *RedisStore) WaitForIdleModel(ctx context.Context) error {
	for {
		ttl, err := r.client.PTTL(ctx, modelInUseKey).Result()
		if err != nil || ttl <= 0 {
			return err
		}
		select {
		case <-time.After(ttl):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// ---- Helpers ----

func searchCacheKey(query, country string) string {
	return fmt.Sprintf("cinova:search:%s:%s", country, query)
}
