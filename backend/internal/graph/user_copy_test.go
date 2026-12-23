package graph

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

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

	before, err := r.UserRecords(ctx)
	must(t, err)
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
		after, err := r.UserRecords(ctx)
		must(t, err)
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
