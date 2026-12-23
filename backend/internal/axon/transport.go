// Package axon holds what every call to the model gateway has in common. The gateway is
// shared with other products and gives few answers at a time.
package axon

import (
	"context"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	maxRetries = 6
	maxPause   = time.Minute
)

// Transport limits how many calls run at once in this process, and repeats a call after a
// growing, random pause when the gateway is busy (429), and once when the model failed (502).
// It does not repeat a 503: that means nobody has signed in to the model yet, and the caller
// goes on without it. A call counts until the body of its answer is closed. Waiting ends with the context of the request.
type Transport struct {
	slots  chan struct{}
	limit  time.Duration
	before func(context.Context)
	base   http.RoundTripper
	pause  func(attempt int) time.Duration
}

// NewTransport allows maxCalls calls at once. If before is not nil it runs before each call
// and can delay it. limit is how long one call can take, without the waiting.
func NewTransport(maxCalls int, limit time.Duration, before func(context.Context)) *Transport {
	if before == nil {
		before = func(context.Context) {}
	}
	return &Transport{
		slots:  make(chan struct{}, max(maxCalls, 1)),
		limit:  limit,
		before: before,
		base:   http.DefaultTransport,
		pause: func(attempt int) time.Duration {
			limit := min(time.Second<<attempt, maxPause)
			return limit/2 + rand.N(limit/2)
		},
	}
}

func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	failed := false
	for attempt := 0; ; attempt++ {
		t.before(ctx)
		select {
		case t.slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		callCtx, cancel := context.WithTimeout(ctx, t.limit)
		release := sync.OnceFunc(func() { cancel(); <-t.slots })

		call := req.WithContext(callCtx)
		if attempt > 0 && req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				release()
				return nil, err
			}
			call.Body = body
		}
		resp, err := t.base.RoundTrip(call)
		if err != nil {
			release()
			return nil, err
		}
		busy := resp.StatusCode == http.StatusTooManyRequests
		if resp.StatusCode == http.StatusBadGateway && !failed {
			busy, failed = true, true
		}
		canRepeat := req.Body == nil || req.GetBody != nil
		if !busy || !canRepeat || attempt == maxRetries {
			resp.Body = &countedBody{ReadCloser: resp.Body, release: release}
			return resp, nil
		}

		_ = resp.Body.Close()
		release()
		pause := t.pause(attempt)
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
			pause += min(time.Duration(s)*time.Second, maxPause)
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

type countedBody struct {
	io.ReadCloser
	release func()
}

func (b *countedBody) Close() error {
	defer b.release()
	return b.ReadCloser.Close()
}
