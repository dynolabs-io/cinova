package main

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type fakePositions struct {
	last  int
	began time.Time
}

func (f *fakePositions) LoadPosition(_ context.Context, _ string, since time.Time) (int, time.Time, error) {
	if f.began.Before(since) {
		return 0, time.Time{}, nil
	}
	return f.last, f.began, nil
}

func (f *fakePositions) SaveLoadPosition(_ context.Context, _ string, startedAt time.Time, lastID int) error {
	f.last, f.began = lastID, startedAt
	return nil
}

func TestFullLoadGoesOn(t *testing.T) {
	ctx, pos := context.Background(), &fakePositions{}
	ids := func() []int { // 1 to 1200, not in order
		out := []int{}
		for i := 1200; i > 0; i-- {
			out = append(out, i)
		}
		return out
	}
	var steps []int
	down := true
	load := func(step []int) int {
		steps = append(steps, step[0], len(step))
		if step[0] == 501 && down {
			return 300
		}
		return 0
	}
	run := func(restart bool) []int {
		steps = nil
		_ = loadAll(ctx, pos, "movie", ids(), restart, load)
		return steps
	}
	if got := run(false); !reflect.DeepEqual(got, []int{1, 500, 501, 500}) || pos.last != 500 {
		t.Errorf("source down: steps %v, position %d", got, pos.last)
	}
	began := pos.began
	down = false
	if got := run(false); !reflect.DeepEqual(got, []int{501, 500, 1001, 200}) || pos.last != 1200 || !pos.began.Equal(began) {
		t.Errorf("second run: steps %v, position %+v", got, pos)
	}
	if got := run(false); got != nil {
		t.Errorf("a complete load ran again: %v", got)
	}
	if got := run(true); len(got) != 6 {
		t.Errorf("--restart: steps %v", got)
	}
	pos.began = time.Now().Add(-7 * 24 * time.Hour)
	if got := run(false); len(got) != 6 {
		t.Errorf("a week later: steps %v", got)
	}
}

func TestEnrichmentTriesEveryTitleOnce(t *testing.T) {
	// Titles 2 and 5 never get a synopsis
	waiting, tried := []int{1, 2, 3, 4, 5, 6, 7}, map[int]int{}
	batch := func(skip int) (int, int, error) {
		rest := waiting[min(skip, len(waiting)):]
		taken := append([]int{}, rest[:min(3, len(rest))]...)
		stored := 0
		for _, id := range taken {
			tried[id]++
			if id == 2 || id == 5 {
				continue
			}
			stored++
			for i, w := range waiting {
				if w == id {
					waiting = append(append([]int{}, waiting[:i]...), waiting[i+1:]...)
					break
				}
			}
		}
		return len(taken), stored, nil
	}
	if err := enrichAll(context.Background(), "movie", batch); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(waiting, []int{2, 5}) || len(tried) != 7 {
		t.Errorf("left %v, tried %v", waiting, tried)
	}
	for id, n := range tried {
		if n != 1 {
			t.Errorf("title %d tried %d times", id, n)
		}
	}

	down, calls := errors.New("down"), 0
	err := enrichAll(context.Background(), "movie", func(int) (int, int, error) { calls++; return 30, 0, down })
	if !errors.Is(err, down) || calls != maxFailedBatches {
		t.Errorf("model down: %v after %d batches", err, calls)
	}
}
