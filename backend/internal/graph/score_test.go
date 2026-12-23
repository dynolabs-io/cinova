package graph

import (
	"math"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func TestDirectorInfluence(t *testing.T) {
	r, ctx := testRepo(t)
	person := func(id int64, name string) models.Person { return models.Person{TMDBID: id, Name: name} }
	mann, refn, scott := person(70, "Mann"), person(71, "Refn"), person(72, "Scott")
	drive := models.Movie{TMDBID: 7, Title: "Drive", CinovaScore: 60, Directors: []models.Person{refn}}
	vice := models.TVShow{TMDBID: 7, Name: "Tokyo Vice", CinovaScore: 50, Creators: []models.Person{mann}}
	must(t, r.UpsertMovie(ctx, &drive))
	must(t, r.UpsertMovie(ctx, &models.Movie{TMDBID: 8, Title: "Anthology", CinovaScore: 40, Directors: []models.Person{refn, scott, person(73, "Four"), person(74, "Five")}}))
	must(t, r.UpsertTVShow(ctx, &vice))
	check := func(when string, want map[string]float64) {
		t.Helper()
		records, err := r.driver.RunQuery(ctx, `MATCH (n) WHERE n.tmdb_id IN [7, 8, 949] AND (n:Movie OR n:TVShow)
			RETURN coalesce(n.title, n.name) AS name, n.cinova_score AS score`, nil)
		must(t, err)
		if len(records) != len(want) {
			t.Errorf("%s: %d titles", when, len(records))
		}
		for _, rec := range records {
			name, score := strVal(rec.AsMap()["name"]), float64Val(rec.AsMap()["score"])
			if math.Abs(score-want[name]) > 1e-9 {
				t.Errorf("%s: %s has %v, want %v", when, name, score, want[name])
			}
		}
	}

	must(t, r.AddDirectorInfluence(ctx, 0.10))
	check("nobody influenced anybody", map[string]float64{"Drive": 60, "Anthology": 40, "Tokyo Vice": 50, "Heat": 85})

	for _, pair := range [][2]string{{"Refn", "Mann"}, {"Scott", "Mann"}, {"Safdie", "Refn"}, {"Safdie", "Scott"}} {
		must(t, r.UpsertInfluenceRelationship(ctx, pair[0], pair[1])) // Mann influenced two, Refn and Scott one
	}
	// Loaded by an older version
	must(t, r.driver.RunWriteUnit(ctx, `MATCH (n) WHERE n.tmdb_id IN [7, 949] REMOVE n.base_score, n.prestige_points`, nil))
	must(t, r.AddDirectorInfluence(ctx, 0.10))
	must(t, r.AddDirectorInfluence(ctx, 0.10)) // again: nothing is added twice
	after := map[string]float64{"Drive": 65, "Anthology": 45, "Tokyo Vice": 60, "Heat": 85}
	check("with influence", after)

	drive.CinovaScore, vice.CinovaScore = 62, 51
	must(t, r.UpsertMovie(ctx, &drive))
	must(t, r.UpsertTVShow(ctx, &vice))
	after["Drive"], after["Tokyo Vice"] = 67, 61
	check("loaded again", after)
}
