package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// The actions of package graph, and the merge and the deletion of this package, on the same rows.

// newFilms stores n films and returns the number of the first one.
func newFilms(t *testing.T, s *PostgresStore, ctx context.Context, n int) int {
	t.Helper()
	first := int(time.Now().UnixNano() / 1000)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO titles (media_type, tmdb_id, title)
		SELECT 'movie', id, 'Film' FROM generate_series($1::bigint, $2::bigint) id`, first, first+n-1)
	must(t, err)
	return first
}

// person has an account, a session that is claimed for it and not merged, and a phone with a
// session that nobody claimed.
type person struct {
	account, session, phone string
	film                    int // the first of three
}

func newPerson(t *testing.T, s *PostgresStore, ctx context.Context, film int) person {
	t.Helper()
	p := person{newUser(t, s, ctx), uuid.NewString(), uuid.NewString(), film}
	must(t, s.CreateAnonymousSession(ctx, p.session, ""))
	must(t, s.ClaimSessions(ctx, p.session, p.account))
	must(t, s.CreateAnonymousSession(ctx, p.phone, ""))
	return p
}

// actions returns a line for everything that is stored of a person.
func (p person) actions(t *testing.T, s *PostgresStore, ctx context.Context) []string {
	t.Helper()
	rows, err := s.pool.Query(ctx, `
		SELECT concat_ws(' ', CASE owner_id WHEN $1 THEN 'account' WHEN $2 THEN 'session' ELSE 'phone' END, kind, tmdb_id - $4::bigint, score)
		FROM user_titles WHERE owner_id IN ($1, $2, $3)`, p.account, p.session, p.phone, p.film)
	must(t, err)
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	must(t, err)
	slices.Sort(out)
	return out
}

// hold locks rows in a transaction that stays open until release is called, and returns the
// number of its server process.
func hold(t *testing.T, s *PostgresStore, ctx context.Context, sql string, args ...any) (pid uint32, release func()) {
	t.Helper()
	tx, err := s.pool.Begin(ctx)
	must(t, err)
	release = func() { _ = tx.Rollback(ctx) }
	t.Cleanup(release)
	tag, err := tx.Exec(ctx, sql, args...)
	must(t, err)
	if tag.Select() && tag.RowsAffected() == 0 {
		t.Fatal("there is nothing to hold")
	}
	return tx.Conn().PgConn().PID(), release
}

// start runs f beside the test.
func start(f func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	return done
}

// waitFor returns the server processes that wait for pid, as soon as there are n.
func waitFor(t *testing.T, s *PostgresStore, ctx context.Context, pid uint32, n int) []uint32 {
	t.Helper()
	for began := time.Now(); time.Since(began) < 20*time.Second; time.Sleep(5 * time.Millisecond) {
		rows, err := s.pool.Query(ctx, `SELECT pid::bigint FROM pg_stat_activity WHERE $1::bigint = ANY(pg_blocking_pids(pid)::bigint[])`, int64(pid))
		must(t, err)
		pids, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (pid uint32, err error) {
			var id int64
			err = row.Scan(&id)
			return uint32(id), err
		})
		must(t, err)
		if len(pids) == n {
			return pids
		}
	}
	t.Fatalf("%d others should wait for process %d", n, pid)
	return nil
}

func isDatabaseError(err error, codes ...string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (len(codes) == 0 || slices.Contains(codes, pgErr.Code))
}

// The first of two things is stopped in the middle, by a lock on a row that it needs late. Then
// the others begin, and all of them must wait for it. Only then it goes on.
func TestActionMergeAndDeletionAtTheSameMoment(t *testing.T) {
	s, ctx := testStore(t)
	repo := graph.NewPostgresRepository(s.pool)
	film := newFilms(t, s, ctx, 3)

	type step func(p person) error
	merge := func(p person) error { return s.MergeAnonymousSessions(ctx, []string{p.session}, p.account) }
	remove := func(p person) error { return s.DeleteUser(ctx, p.account, nil) } // nobody told it about the session
	accountRates := func(p person) error { return repo.RateTitle(ctx, p.account, "User", p.film+1, "movie", 1) }
	accountSaves := func(p person) error { return repo.SaveTitle(ctx, p.account, "User", p.film+1, "movie") }
	accountUnsaves := func(p person) error { return repo.UnsaveTitle(ctx, p.account, "User", p.film, "movie") }
	sessionRates := func(p person) error { return repo.RateTitle(ctx, p.session, "Session", p.film+1, "movie", 1) }
	sessionSaves := func(p person) error { return repo.SaveTitle(ctx, p.session, "Session", p.film+1, "movie") }
	sessionDismisses := func(p person) error { return repo.DismissTitle(ctx, p.session, "Session", p.film, "movie") }
	sessionUnsaves := func(p person) error { return repo.UnsaveTitle(ctx, p.session, "Session", p.film, "movie") }
	profile := func(p person) error {
		return repo.UpsertScoringProfile(ctx, p.account, models.ScoringProfile{Preset: "cinephile"})
	}
	claim := func(p person) error { return s.ClaimSessions(ctx, p.phone, p.account) }

	const (
		ratingOf = `SELECT 1 FROM user_titles WHERE owner_id = $1 AND kind = 'RATED' FOR UPDATE`
		saveOf   = `SELECT 1 FROM user_titles WHERE owner_id = $1 AND kind = 'SAVED' FOR UPDATE`
		chatOf   = `SELECT 1 FROM chat_messages WHERE $1 IN (user_id, session_id) FOR UPDATE`
		// Whoever saves the rated film waits to see whether this row stays. It does not
		newSaveOf = `INSERT INTO user_titles (owner_id, kind, media_type, tmdb_id, acted_at)
			SELECT owner_id, 'SAVED', media_type, tmdb_id, now() FROM user_titles WHERE owner_id = $1 AND kind = 'RATED'`
	)
	account, session := func(p person) string { return p.account }, func(p person) string { return p.session }
	merged := []string{"account DISMISSED 2", "account RATED 1 3", "account SAVED 0"}
	ratedAndMerged := []string{"account DISMISSED 2", "account RATED 1 1", "account SAVED 0"}

	for _, tc := range []struct {
		name     string
		hold     string // rows of holdOf that stop the first one
		holdOf   func(p person) string
		first    step
		others   []step
		tooLate  bool // the others must fail, because nobody is there to act
		expected []string
	}{
		{"session rates, then merge", ratingOf, session, sessionRates, []step{merge}, false, ratedAndMerged},
		{"session saves, then merge", newSaveOf, session, sessionSaves, []step{merge}, false, append(slices.Clone(merged), "account SAVED 1")},
		{"merge, then the session acts", chatOf, session, merge, []step{sessionRates, sessionSaves, sessionDismisses, sessionUnsaves}, true, merged},
		{"account rates, then merge", ratingOf, account, accountRates, []step{merge}, false, ratedAndMerged},
		{"merge, then the account acts", saveOf, account, merge, []step{accountRates}, false, ratedAndMerged},
		{"two merges", chatOf, session, merge, []step{merge}, false, merged},
		{"merge, then deletion", chatOf, session, merge, []step{remove}, false, []string{}},
		{"account rates, then deletion", ratingOf, account, accountRates, []step{remove}, false, []string{}},
		{"account saves, then deletion", newSaveOf, account, accountSaves, []step{remove}, false, []string{}},
		{"account unsaves, then deletion", saveOf, account, accountUnsaves, []step{remove}, false, []string{}},
		{"session rates, then deletion", ratingOf, session, sessionRates, []step{remove}, false, []string{}},
		{"session saves, then deletion", newSaveOf, session, sessionSaves, []step{remove}, false, []string{}},
		{"deletion, then everything else", chatOf, account, remove,
			[]step{accountRates, accountSaves, accountUnsaves, sessionRates, sessionSaves, sessionUnsaves, profile, merge, claim}, true, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPerson(t, s, ctx, film)
			_, err := s.pool.Exec(ctx, `
				INSERT INTO user_titles (owner_id, kind, media_type, tmdb_id, score, acted_at) VALUES
				    ($1, 'SAVED',     'movie', $4::bigint, NULL, now() - interval '3 hours'),
				    ($1, 'RATED',     'movie', $4 + 1, 2,    now() - interval '3 hours'),
				    ($2, 'SAVED',     'movie', $4,     NULL, now() - interval '2 hours'),
				    ($2, 'RATED',     'movie', $4 + 1, 3,    now() - interval '2 hours'),
				    ($2, 'DISMISSED', 'movie', $4 + 2, NULL, now() - interval '2 hours'),
				    ($3, 'RATED',     'movie', $4 + 1, 4,    now() - interval '2 hours')`, p.account, p.session, p.phone, int64(film))
			must(t, err)
			for _, owner := range []models.ChatOwner{{UserID: p.account}, {SessionID: p.session}} {
				_, err := s.SaveChatMessage(ctx, owner, uuid.NewString(), "user", "Hello")
				must(t, err)
			}

			holder, release := hold(t, s, ctx, tc.hold, tc.holdOf(p))
			first := start(func() error { return tc.first(p) })
			middle := waitFor(t, s, ctx, holder, 1)[0]
			others := []<-chan error{}
			for _, other := range tc.others {
				others = append(others, start(func() error { return other(p) }))
			}
			waitFor(t, s, ctx, middle, len(others))
			release()

			if err := <-first; err != nil {
				t.Errorf("the first one: %v", err)
			}
			for i, other := range others {
				err := <-other
				if tc.tooLate != (err != nil) || isDatabaseError(err, "40P01") { // deadlock
					t.Errorf("number %d of the others: %v", i, err)
				}
			}
			// Nothing of the phone has changed
			if got, want := p.actions(t, s, ctx), append(slices.Clone(tc.expected), "phone RATED 1 4"); !reflect.DeepEqual(got, want) {
				t.Errorf("stored: %q, want %q", got, want)
			}
		})
	}
}

// Without an order that the test sets: what was confirmed is there after a merge, and everything
// is gone after a deletion.
func TestNothingConfirmedIsLost(t *testing.T) {
	s, ctx := testStore(t)
	repo := graph.NewPostgresRepository(s.pool)
	const films = 12 // for each of the two owners
	film := newFilms(t, s, ctx, 2*films)
	for round := range 60 {
		p, deleted := newPerson(t, s, ctx, film), round%3 == 2
		begin := make(chan struct{}) // the merges, after some actions
		var all sync.WaitGroup
		var confirmed [2][]string
		saveFilms := func(i int, ownerType, owner string) {
			defer all.Done()
			for n := range films {
				if i == 0 && n == round%films {
					close(begin)
				}
				err := repo.SaveTitle(ctx, owner, ownerType, film+i*films+n, "movie")
				if err == nil {
					confirmed[i] = append(confirmed[i], fmt.Sprintf("account SAVED %d", i*films+n))
				} else if isDatabaseError(err) {
					t.Errorf("save: %v", err)
				}
			}
		}
		change := func(f func() error) {
			defer all.Done()
			<-begin
			if err := f(); err != nil && (!deleted || isDatabaseError(err)) {
				t.Errorf("merge or deletion: %v", err)
			}
		}
		all.Add(4)
		go saveFilms(0, "Session", p.session)
		go saveFilms(1, "User", p.account)
		for range 2 {
			go change(func() error { return s.MergeAnonymousSessions(ctx, []string{p.session}, p.account) })
		}
		if deleted {
			all.Add(1)
			go change(func() error { return s.DeleteUser(ctx, p.account, nil) })
		}
		all.Wait()

		want := slices.Concat([]string{}, confirmed[0], confirmed[1])
		if deleted {
			want = []string{}
		}
		slices.Sort(want)
		if got := p.actions(t, s, ctx); !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d: stored %q, confirmed %q", round, got, want)
		}
	}
}

// The job that deletes old copies locks a copy and then its records.
func TestDeletionWhileOldCopiesAreDeleted(t *testing.T) {
	s, ctx := testStore(t)
	user, other := newUser(t, s, ctx), uuid.NewString()
	takenAt := time.Now().UTC().Truncate(time.Second)
	_, err := s.SaveUserCopy(ctx, takenAt, each([]models.UserRecord{
		{OwnerType: "User", OwnerID: other, Kind: "PROFILE", Props: map[string]any{}},
		{OwnerType: "User", OwnerID: user, Kind: "PROFILE", Props: map[string]any{}},
	}, nil))
	must(t, err)
	t.Cleanup(func() { must(t, s.DeleteUserCopies(ctx, takenAt.Add(time.Hour))) })

	holder, release := hold(t, s, ctx, `SELECT 1 FROM user_copy_records WHERE owner_id = $1 FOR UPDATE`, other)
	cleanUp := start(func() error { return s.DeleteUserCopies(ctx, takenAt.Add(time.Second)) })
	middle := waitFor(t, s, ctx, holder, 1)[0]
	remove := start(func() error { return s.DeleteUser(ctx, user, nil) })
	waitFor(t, s, ctx, middle, 1)
	release()
	must(t, <-cleanUp)
	must(t, <-remove)
}

func TestStartDoesNotWaitForAJobThatWritesTitles(t *testing.T) {
	s, ctx := testStore(t)
	var indexes string
	must(t, s.pool.QueryRow(ctx, `
		SELECT string_agg(indexname, ' ' ORDER BY indexname) FROM pg_indexes
		WHERE schemaname = current_schema() AND tablename = 'titles'`).Scan(&indexes))
	if want := "titles_by_popularity titles_by_release titles_by_score titles_pkey"; indexes != want {
		t.Errorf("indexes: %s, want %s", indexes, want)
	}
	hold(t, s, ctx, `LOCK TABLE titles IN SHARE ROW EXCLUSIVE MODE`)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	must(t, s.migrate(ctx))
}

func TestNothingIsMergedIntoAnAccountThatDoesNotExist(t *testing.T) {
	s, ctx := testStore(t)
	p := newPerson(t, s, ctx, newFilms(t, s, ctx, 3))
	must(t, graph.NewPostgresRepository(s.pool).SaveTitle(ctx, p.session, "Session", p.film, "movie"))
	if err := s.MergeAnonymousSessions(ctx, []string{p.session}, uuid.NewString()); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("error: %v", err)
	}
	if got, want := p.actions(t, s, ctx), []string{"session SAVED 0"}; !reflect.DeepEqual(got, want) {
		t.Errorf("stored: %q, want %q", got, want)
	}
}
