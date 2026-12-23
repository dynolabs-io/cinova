package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func userRecords(t *testing.T, r *MovieRepository, ctx context.Context) []models.UserRecord {
	t.Helper()
	out := []models.UserRecord{}
	for rec, err := range r.UserRecords(ctx) {
		must(t, err)
		out = append(out, rec)
	}
	return out
}

func sorted(records []models.UserRecord) []string {
	out := []string{}
	for _, r := range records {
		b, _ := json.Marshal(r)
		out = append(out, string(b))
	}
	sort.Strings(out)
	return out
}

func TestUserRecordsSurviveALostGraph(t *testing.T) {
	r, ctx := testRepo(t)
	show := models.TVShow{TMDBID: 949, Name: "A show"}
	must(t, r.UpsertTVShow(ctx, &show))
	must(t, r.RateTitle(ctx, "ann", "User", 949, "movie", 1))
	must(t, r.RateTitle(ctx, "ann", "User", 949, "tv", 0.25))
	must(t, r.SaveTitle(ctx, "ann", "User", 1, "movie"))
	must(t, r.DismissTitle(ctx, "phone", "Session", 2, "movie"))
	must(t, r.UpsertScoringProfile(ctx, "ann", models.ScoringProfile{Preset: "custom", Audience: 0.5, Critic: 1}))

	before := userRecords(t, r, ctx)
	if len(before) != 6 {
		t.Fatalf("copied %d records, want 2 profiles and 4 titles: %v", len(before), sorted(before))
	}
	b, err := json.Marshal(before) // as Postgres keeps them
	must(t, err)
	var records []models.UserRecord
	must(t, json.Unmarshal(b, &records))

	must(t, r.driver.RunWriteUnit(ctx, `MATCH (n) DETACH DELETE n`, nil))
	must(t, r.UpsertMovie(ctx, &models.Movie{TMDBID: 949, Title: "Heat"}))
	refs := []models.TitleRef{{MediaType: "movie", TMDBID: 949}, {MediaType: "tv", TMDBID: 949}, {MediaType: "tv", TMDBID: 949}}
	missing, err := r.MissingTitles(ctx, refs)
	must(t, err)
	if !reflect.DeepEqual(missing, refs[1:2]) {
		t.Errorf("missing %v", missing)
	}
	if n, err := r.RestoreUserRecords(ctx, records); err != nil || n != 3 {
		t.Errorf("restored %d without the other titles, %v", n, err)
	}

	must(t, r.UpsertTVShow(ctx, &show))
	must(t, r.UpsertMovie(ctx, &models.Movie{TMDBID: 1, Title: "Ronin"}))
	must(t, r.UpsertMovie(ctx, &models.Movie{TMDBID: 2, Title: "Thief"}))
	for i := 0; i < 2; i++ { // the second time changes nothing
		if n, err := r.RestoreUserRecords(ctx, records); err != nil || n != 6 {
			t.Errorf("restored %d, %v", n, err)
		}
		after := userRecords(t, r, ctx)
		if !reflect.DeepEqual(sorted(after), sorted(before)) {
			t.Errorf("restored\n%v\nwant\n%v", sorted(after), sorted(before))
		}
	}
	if p, err := r.GetScoringProfile(ctx, "ann"); err != nil || p.Preset != "custom" || p.Critic != 1 {
		t.Errorf("profile %+v, %v", p, err)
	}
}

func TestRestoreKeepsWhatIsNewer(t *testing.T) {
	r, ctx := testRepo(t)
	must(t, r.RateTitle(ctx, "ann", "User", 949, "movie", 1))
	must(t, r.UpsertScoringProfile(ctx, "ann", models.ScoringProfile{Preset: "critic"}))
	rated := func(score float64, at string) models.UserRecord {
		return models.UserRecord{OwnerType: "User", OwnerID: "ann", Kind: "RATED", MediaType: "movie", TMDBID: 949,
			Props: map[string]interface{}{"score": score, "updated_at": at}}
	}
	score := func() string {
		rec, err := r.driver.RunQuery(ctx, `MATCH (u:User {id: 'ann'})-[rel:RATED]->(:Movie {tmdb_id: 949}) RETURN rel.score AS s, u.scoring_preset AS p`, nil)
		must(t, err)
		return fmt.Sprint(len(rec), rec[0].AsMap())
	}
	_, err := r.RestoreUserRecords(ctx, []models.UserRecord{
		{OwnerType: "User", OwnerID: "ann", Kind: "PROFILE", Props: map[string]interface{}{"scoring_preset": "old"}},
		rated(0.25, "2020-01-01T00:00:00Z"),
	})
	must(t, err)
	if got := score(); got != "1 map[p:critic s:1]" {
		t.Errorf("an old copy won: %s", got)
	}
	// Two records for one title: a session and the user it was merged into
	_, err = r.RestoreUserRecords(ctx, []models.UserRecord{rated(0.5, "2998-01-01T00:00:00Z"), rated(0.75, "2999-01-01T00:00:00Z")})
	must(t, err)
	if got := score(); got != "1 map[p:critic s:0.75]" {
		t.Errorf("the latest did not win: %s", got)
	}
}

func TestCopyLeavesOutWhatPostgresRefuses(t *testing.T) {
	r, ctx := testRepo(t)
	must(t, r.UpsertScoringProfile(ctx, "ann", models.ScoringProfile{Preset: "a\x00b"}))
	if got := userRecords(t, r, ctx); len(got) != 1 || got[0].Props["scoring_preset"] != "ab" {
		t.Errorf("records %v", got)
	}
}

func TestASessionHasOneNode(t *testing.T) {
	r, ctx := testRepo(t)
	// Two first requests at the same moment
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		for _, first := range []func(string) error{
			func(id string) error { return r.RateTitle(ctx, id, "Session", 949, "movie", 1) },
			func(id string) error { return r.SaveTitle(ctx, id, "Session", 949, "movie") },
		} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := first(fmt.Sprint("phone-", i)); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
	if got := userRecords(t, r, ctx); len(got) != 20*3 {
		t.Errorf("%d records, want a profile, a rating and a save for each of 20 sessions", len(got))
	}

	// What an earlier version left behind
	must(t, r.driver.RunWriteUnit(ctx, `MATCH (n:Session) DETACH DELETE n`, nil))
	must(t, r.driver.RunWriteUnit(ctx, `DROP CONSTRAINT session_owner_id`, nil))
	must(t, r.driver.RunWriteUnit(ctx, `CREATE INDEX session_id FOR (s:Session) ON (s.id)`, nil))
	must(t, r.driver.RunWriteUnit(ctx, `
		MATCH (heat:Movie {tmdb_id: 949}), (ronin:Movie {tmdb_id: 1})
		CREATE (a:Session {id: 'phone'}), (b:Session {id: 'phone'}), (c:Session {id: 'phone'}), (:Session {id: 'other'}),
		       (a)-[:RATED {score: 0.25, updated_at: '2026-01-01T00:00:00Z'}]->(heat),
		       (b)-[:RATED {score: 1.0, updated_at: '2026-01-03T00:00:00Z'}]->(heat),
		       (c)-[:RATED {score: 0.5, updated_at: '2026-01-02T00:00:00Z'}]->(heat),
		       (b)-[:SAVED {saved_at: '2026-01-01T00:00:00Z'}]->(ronin),
		       (c)-[:DISMISSED {dismissed_at: '2026-01-01T00:00:00Z'}]->(ronin)`, nil))
	for i := 0; i < 2; i++ {
		must(t, r.driver.EnsureSchema(ctx))
		got := userRecords(t, r, ctx)
		if len(got) != 5 {
			t.Errorf("%d records, want 2 sessions, a rating, a save and a dismissal: %v", len(got), sorted(got))
		}
		for _, rec := range got {
			if rec.Kind == "RATED" && rec.Props["score"] != 1.0 {
				t.Errorf("the latest rating did not win: %v", rec)
			}
		}
	}
}

// TestStartsTogether starts two processes on an old graph with duplicate sessions, while
// people rate a film.
func TestStartsTogether(t *testing.T) {
	r, ctx := testRepo(t)
	must(t, r.driver.RunWriteUnit(ctx, `DROP CONSTRAINT session_owner_id`, nil))
	must(t, r.driver.RunWriteUnit(ctx, `DROP CONSTRAINT movie_tmdb_id`, nil))
	must(t, r.driver.RunWriteUnit(ctx, `CREATE INDEX session_id FOR (s:Session) ON (s.id)`, nil))
	const phones = 200
	must(t, r.driver.RunWriteUnit(ctx, `UNWIND range(1, $n) AS i UNWIND [1, 2] AS copy CREATE (:Session {id: 'phone-' + i})`,
		map[string]interface{}{"n": phones}))

	var wg sync.WaitGroup
	var mu sync.Mutex
	confirmed := map[string]bool{}
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w + 1; i <= phones; i += 4 {
				id := fmt.Sprint("phone-", i)
				if r.RateTitle(ctx, id, "Session", 949, "movie", 1) == nil {
					mu.Lock()
					confirmed[id] = true
					mu.Unlock()
				}
			}
		}()
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.driver.EnsureSchema(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()

	profiles := 0
	for _, rec := range userRecords(t, r, ctx) {
		if rec.Kind == "PROFILE" {
			profiles++
			if len(rec.Props) != 0 {
				t.Errorf("left on the session: %v", rec.Props)
			}
		} else {
			delete(confirmed, rec.OwnerID)
		}
	}
	if profiles != phones || len(confirmed) != 0 {
		t.Errorf("%d sessions, want %d; ratings lost: %v", profiles, phones, confirmed)
	}
}

func TestDeleteOwners(t *testing.T) {
	r, ctx := testRepo(t)
	must(t, r.RateTitle(ctx, "ann", "User", 949, "movie", 1))
	must(t, r.SaveTitle(ctx, "phone", "Session", 949, "movie"))
	must(t, r.SaveTitle(ctx, "bob", "User", 949, "movie"))
	must(t, r.DeleteOwners(ctx, []string{"ann", "phone", "nobody"}))
	got := userRecords(t, r, ctx)
	if len(got) != 2 || got[0].OwnerID != "bob" || got[1].OwnerID != "bob" {
		t.Errorf("left: %v", got)
	}
}
