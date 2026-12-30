package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/enrichment"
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

type fakeEnd struct {
	influence, vacuum error
	did               []string
}

func (f *fakeEnd) AddDirectorInfluence(context.Context, float64) error {
	f.did = append(f.did, "influence")
	return f.influence
}

func (f *fakeEnd) ForgetLoads(_ context.Context, loads []string) error {
	f.did = append(f.did, "forget "+strings.Join(loads, ", "))
	return nil
}

func (f *fakeEnd) Vacuum(context.Context) error {
	f.did = append(f.did, "vacuum")
	return f.vacuum
}

func TestTheEndOfAFullLoad(t *testing.T) {
	bad := errors.New("away")
	for name, tc := range map[string]struct {
		load error
		repo fakeEnd
		want []string
		err  error
	}{
		"all is well":          {nil, fakeEnd{}, []string{"influence", "forget movie, tv", "vacuum"}, nil},
		"the load failed":      {bad, fakeEnd{}, []string{"influence", "vacuum"}, nil},
		"the influence failed": {nil, fakeEnd{influence: bad}, []string{"influence", "vacuum"}, bad},
		"no new statistics":    {nil, fakeEnd{vacuum: bad}, []string{"influence", "forget movie, tv", "vacuum"}, nil},
	} {
		err := endLoad(context.Background(), &tc.repo, []string{"movie", "tv"}, tc.load)
		if err != tc.err || !reflect.DeepEqual(tc.repo.did, tc.want) {
			t.Errorf("%s: %v, %q, want %v, %q", name, err, tc.repo.did, tc.err, tc.want)
		}
	}
}

func TestAFewFailuresDoNotStopALoad(t *testing.T) {
	for _, c := range []struct {
		failed, total int
		down          bool
	}{{1, 1, false}, {10, 10, false}, {250, 500, false}, {251, 500, true}, {11, 20, true}} {
		if sourceDown(c.failed, c.total) != c.down {
			t.Errorf("%d of %d: down should be %v", c.failed, c.total, c.down)
		}
	}
}

func TestEnrichmentGoesOnAfterABadTitle(t *testing.T) {
	// Every call with one of the titles 1, 11, 21 and 31 gets an answer that nobody can use
	const titles = 100
	tried, done, calls := map[int]time.Time{}, map[int]bool{}, 0
	now := time.Now()
	batch := func(triedBefore time.Time, size int) (int, int, error) {
		taken, bad := []int{}, false
		for id := 1; id <= titles && len(taken) < size; id++ {
			at, before := tried[id]
			if !done[id] && (triedBefore.IsZero() && !before || !triedBefore.IsZero() && before && at.Before(triedBefore)) {
				taken = append(taken, id)
				bad = bad || id <= 31 && id%10 == 1
			}
		}
		if len(taken) == 0 {
			return 0, 0, nil
		}
		calls++
		if bad {
			for _, id := range taken {
				tried[id] = now
			}
			return len(taken), 0, errors.New("no JSON")
		}
		for _, id := range taken {
			done[id] = true
		}
		return len(taken), len(taken), nil
	}
	run := func() error { calls = 0; return enrichAll(context.Background(), "movie", 0, batch) }
	if err := run(); err != nil || len(done) != 80 || calls != 20 {
		t.Errorf("first night: %d done after %d calls, %v", len(done), calls, err)
	}
	if err := run(); err != nil || calls != 0 {
		t.Errorf("next night: %d calls, %v", calls, err)
	}
	now = now.Add(-enrichRetryAfter - time.Hour)
	for id := range tried {
		tried[id] = now
	}
	now = time.Now()
	if err := run(); err != nil || len(done) != 96 || calls != 20 {
		t.Errorf("days later: %d done after %d calls, %v", len(done), calls, err)
	}
}

func TestEnrichmentStopsWhenTheModelIsDown(t *testing.T) {
	down, calls := errors.New("down"), 0
	err := enrichAll(context.Background(), "movie", 0, func(time.Time, int) (int, int, error) { calls++; return 5, 0, down })
	if !errors.Is(err, down) || !errors.As(err, &finalError{}) || calls != maxFailedCalls {
		t.Errorf("%v after %d calls", err, calls)
	}
	// Titles that never work are no reason to call the run failed
	calls = 0
	err = enrichAll(context.Background(), "movie", 0, func(triedBefore time.Time, _ int) (int, int, error) {
		if triedBefore.IsZero() {
			return 0, 0, nil
		}
		calls++
		return 1, 0, nil
	})
	if err != nil || calls != maxFailedCalls {
		t.Errorf("only old failures: %v after %d calls", err, calls)
	}
	// Fewer new titles than it takes to stop: a model that is down must still show
	fewNew := func(failure error) error {
		left := 2
		return enrichAll(context.Background(), "movie", 0, func(triedBefore time.Time, _ int) (int, int, error) {
			if left == 0 || !triedBefore.IsZero() {
				return 0, 0, nil
			}
			left--
			return 5, 0, failure
		})
	}
	if err := fewNew(fmt.Errorf("%w: status 401", enrichment.ErrNoAnswer)); !errors.As(err, &finalError{}) {
		t.Errorf("few new titles, model down: %v", err)
	}
	if err := fewNew(errors.New("no JSON")); err != nil {
		t.Errorf("few new titles, bad answers: %v", err)
	}
	graphDown := func(time.Time, int) (int, int, error) { return 0, 0, down }
	if err := enrichAll(context.Background(), "movie", 0, graphDown); !errors.Is(err, down) || errors.As(err, &finalError{}) {
		t.Errorf("graph down: %v", err)
	}
}
