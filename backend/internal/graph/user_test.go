package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/owner"
	"github.com/dynolabs-io/cinova/backend/internal/store"
)

// The film and the show 949, and the film and the show 1
var userTitles = testData{movies: []models.Movie{fullMovie, bareMovie}, shows: []models.TVShow{fullShow, bareShow}}

// storedActions returns a line for each stored action, with its time in seconds at the end.
func storedActions(t *testing.T, r *Repository) []string {
	t.Helper()
	out := lines(t, r, `
		SELECT concat_ws(' ', owner_id, kind, media_type, tmdb_id, score, '@' || extract(epoch FROM acted_at)::bigint) FROM user_titles`)
	slices.Sort(out)
	return out
}

func withoutTimes(actions []string) []string {
	out := []string{}
	for _, a := range actions {
		a, _, _ = strings.Cut(a, " @")
		out = append(out, a)
	}
	return out
}

func TestActions(t *testing.T) {
	d := userTitles
	d.users, d.sessions = []string{"ann"}, []string{"phone"}
	r, ctx := postgresWith(t, d), context.Background()
	expected := []string{}
	for _, o := range []struct{ ownerType, id string }{{"User", "ann"}, {"Session", "phone"}} {
		must(t, r.RateTitle(ctx, o.id, o.ownerType, 949, "movie", 1))
		must(t, r.RateTitle(ctx, o.id, o.ownerType, 949, "movie", -1)) // changed their mind
		must(t, r.RateTitle(ctx, o.id, o.ownerType, 949, "tv", 1))
		for range 2 {
			must(t, r.SaveTitle(ctx, o.id, o.ownerType, 949, "movie"))
			must(t, r.DismissTitle(ctx, o.id, o.ownerType, 949, "movie"))
		}
		must(t, r.SaveTitle(ctx, o.id, o.ownerType, 949, "tv"))
		must(t, r.SaveTitle(ctx, o.id, o.ownerType, 1, "movie"))
		for range 2 {
			must(t, r.UnsaveTitle(ctx, o.id, o.ownerType, 949, "tv")) // the film 949 stays
			must(t, r.UnsaveTitle(ctx, o.id, o.ownerType, 1, "movie"))
		}
		// A title that is not there
		must(t, r.RateTitle(ctx, o.id, o.ownerType, 7, "movie", 1))
		must(t, r.SaveTitle(ctx, o.id, o.ownerType, 7, "movie"))
		must(t, r.DismissTitle(ctx, o.id, o.ownerType, 7, "tv"))
		must(t, r.UnsaveTitle(ctx, o.id, o.ownerType, 7, "movie"))
		expected = append(expected, o.id+" DISMISSED movie 949", o.id+" RATED movie 949 -1", o.id+" RATED tv 949 1", o.id+" SAVED movie 949")
	}
	got := storedActions(t, r)
	want(t, "actions", withoutTimes(got), expected)
	for _, a := range got {
		var at int64
		_, err := fmt.Sscan(a[strings.Index(a, "@")+1:], &at)
		must(t, err)
		if age := time.Since(time.Unix(at, 0)); age < -time.Second || age > time.Minute {
			t.Errorf("%s was %s ago", a, age)
		}
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	out, err := json.Marshal(v)
	must(t, err)
	return string(out)
}

func TestWatchlist(t *testing.T) {
	netflixTR, netflixBuy, netflixAds := inUS, inUS, inUS
	netflixTR.Country, netflixBuy.Type, netflixAds.Type = "TR", "buy", "ads"
	film := fullMovie
	film.Providers = []models.Provider{rentUS, netflixAds, inUS, netflixTR, netflixBuy, inTR}
	saved := func(ownerType, owner, mediaType string, id int64) userAction {
		return userAction{ownerType: ownerType, ownerID: owner, kind: "SAVED", mediaType: mediaType, tmdbID: id}
	}
	d := testData{
		movies: []models.Movie{film, bareMovie, {TMDBID: 2, Title: "Not saved"}}, shows: []models.TVShow{fullShow, bareShow}, users: []string{"idle"},
		actions: []userAction{
			saved("User", "ann", "movie", 1), saved("User", "ann", "tv", 949), saved("User", "ann", "tv", 1), saved("User", "ann", "movie", 949),
			saved("User", "bob", "movie", 2), saved("Session", "phone", "tv", 1),
			{ownerType: "User", ownerID: "ann", kind: "RATED", mediaType: "movie", tmdbID: 2, score: 1},
			{ownerType: "User", ownerID: "ann", kind: "DISMISSED", mediaType: "movie", tmdbID: 2},
		},
	}
	offer := func(p models.Provider, kind string) models.Provider {
		return models.Provider{ProviderID: p.ProviderID, ProviderName: p.ProviderName, LogoPath: p.LogoPath, Type: kind}
	}
	wantFilm := film
	wantFilm.Keywords, wantFilm.Themes, wantFilm.Moods, wantFilm.Cast, wantFilm.Directors, wantFilm.Awards = nil, nil, nil, nil, nil, nil
	wantFilm.Providers = []models.Provider{offer(inTR, "flatrate"), offer(inUS, "flatrate"), offer(inUS, "ads"), offer(inUS, "buy"), offer(rentUS, "rent")} // in all countries, once each
	wantBare := bareMovie
	wantBare.VerticalTrailerYouTubeKey = ""
	wantShow := models.Movie{
		TMDBID: 949, MediaType: "tv", Title: fullShow.Name, OriginalTitle: fullShow.OriginalName, Tagline: fullShow.Tagline, Overview: fullShow.Overview,
		ReleaseDate: fullShow.FirstAirDate, VoteAverage: fullShow.VoteAverage, VoteCount: fullShow.VoteCount, Popularity: fullShow.Popularity,
		PosterPath: fullShow.PosterPath, BackdropPath: fullShow.BackdropPath, CinovaScore: fullShow.CinovaScore, CinovaSynopsis: fullShow.CinovaSynopsis, OverviewURL: fullShow.OverviewURL,
		Genres: fullShow.Genres, Providers: []models.Provider{offer(inUS, "flatrate")},
	}
	expected := []models.Movie{wantFilm, {TMDBID: 1, MediaType: "tv", Title: bareShow.Name}, wantShow, wantBare}

	r, ctx := postgresWith(t, d), context.Background()
	watchlist := func(owner string) []models.Movie {
		t.Helper()
		got, err := r.GetWatchlist(ctx, owner)
		must(t, err)
		return got
	}
	want(t, "watchlist", asJSON(t, watchlist("ann")), asJSON(t, expected))
	want(t, "watchlist of a session", titles(watchlist("phone")), []string{"Undated"})
	want(t, "empty watchlist", watchlist("idle"), []models.Movie{})

	must(t, r.SaveTitle(ctx, "ann", "User", 1, "movie"))
	want(t, "saved again", titles(watchlist("ann")), []string{"Ronin", "Heat", "Undated", "The Expanse"})
}

func TestSavedMovies(t *testing.T) {
	d := userTitles
	d.actions = []userAction{
		{ownerType: "User", ownerID: "ann", kind: "SAVED", mediaType: "movie", tmdbID: 949},
		{ownerType: "User", ownerID: "ann", kind: "SAVED", mediaType: "movie", tmdbID: 1},
		{ownerType: "User", ownerID: "ann", kind: "SAVED", mediaType: "tv", tmdbID: 949},
		{ownerType: "User", ownerID: "bob", kind: "SAVED", mediaType: "movie", tmdbID: 1},
		{ownerType: "User", ownerID: "bob", kind: "RATED", mediaType: "movie", tmdbID: 949, score: 1},
		{ownerType: "User", ownerID: "eve", kind: "SAVED", mediaType: "movie", tmdbID: 949},
		{ownerType: "Session", ownerID: "phone", kind: "SAVED", mediaType: "movie", tmdbID: 949},
	}
	r, ctx := postgresWith(t, d), context.Background()
	saved := func(owners ...string) []string {
		t.Helper()
		byOwner, err := r.GetSavedMovies(ctx, owners)
		must(t, err)
		out := []string{}
		for owner, movies := range byOwner {
			for _, m := range movies {
				out = append(out, fmt.Sprintln(owner, m.TMDBID, m.Title, testsBegan.Sub(m.SavedAt)))
			}
		}
		slices.Sort(out)
		return out
	}
	want(t, "accounts and sessions", saved("ann", "bob", "nobody", "phone", "ann"),
		[]string{"ann 1 Ronin 6s\n", "ann 949 Heat 7s\n", "bob 1 Ronin 4s\n", "phone 949 Heat 1s\n"})
	want(t, "no owners", saved(), []string{})
}

func TestScoringProfile(t *testing.T) {
	r, ctx := postgresWith(t, testData{users: []string{"ann", "bob"}}), context.Background()
	profile := func(user string) models.ScoringProfile {
		t.Helper()
		p, err := r.GetScoringProfile(ctx, user)
		must(t, err)
		return p
	}
	want(t, "default", profile("ann"), models.ScoringProfile{Preset: "mainstream"})
	p := models.ScoringProfile{Preset: "cinephile", Audience: 0.25, Critic: 0.35, Award: 0.2, Prestige: 0.15, Commercial: 0.05}
	must(t, r.UpsertScoringProfile(ctx, "ann", p))
	want(t, "stored", profile("ann"), p)
	must(t, r.UpsertScoringProfile(ctx, "ann", models.ScoringProfile{Critic: 1}))
	want(t, "changed, without a preset", profile("ann"), models.ScoringProfile{Preset: "mainstream", Critic: 1})
	want(t, "of someone else", profile("bob"), models.ScoringProfile{Preset: "mainstream"})
}

// mergeSessions merges sessions into an account as auth does.
func mergeSessions(t *testing.T, ctx context.Context, r *Repository, sessions []string, user string) {
	t.Helper()
	s, err := store.NewPostgresStore(ctx, r.pool.Config().ConnString())
	must(t, err)
	defer s.Close()
	must(t, s.MergeAnonymousSessions(ctx, sessions, user))
}

func TestMergeKeepsTheLatestOfEverything(t *testing.T) {
	d := userTitles
	d.users, d.sessions = []string{"ann"}, []string{"phone", "tablet", "other"}
	random := rand.New(rand.NewSource(1))
	age := random.Perm(48) // no two actions at the same moment
	latest := map[string]userAction{}
	for _, owner := range []string{"ann", "phone", "tablet", "other"} {
		for _, kind := range []string{"RATED", "SAVED", "DISMISSED"} {
			for _, title := range []struct {
				mediaType string
				tmdbID    int64
			}{{"movie", 949}, {"movie", 1}, {"tv", 949}, {"tv", 1}} {
				a := userAction{ownerType: "Session", ownerID: owner, kind: kind, mediaType: title.mediaType, tmdbID: title.tmdbID,
					at: testsBegan.Add(-time.Duration(age[0]) * time.Second)}
				age = age[1:]
				if random.Intn(4) == 0 {
					continue
				}
				if owner == "ann" {
					a.ownerType = "User"
				}
				if kind == "RATED" {
					a.score = float64(1 - 2*random.Intn(2))
				}
				d.actions = append(d.actions, a)
				if owner != "other" {
					a.ownerID = "ann"
				}
				if key := fmt.Sprint(a.ownerID, kind, title); latest[key].at.Before(a.at) {
					latest[key] = a
				}
			}
		}
	}
	expected := []string{}
	for _, a := range latest {
		score := ""
		if a.kind == "RATED" {
			score = fmt.Sprintf(" %v", a.score)
		}
		expected = append(expected, fmt.Sprintf("%s %s %s %d%s @%d", a.ownerID, a.kind, a.mediaType, a.tmdbID, score, a.at.Unix()))
	}
	slices.Sort(expected)
	r, ctx := postgresWith(t, d), context.Background()
	want(t, "actions before the merge", len(storedActions(t, r)), len(d.actions))
	for range 2 { // a repeated merge changes nothing
		mergeSessions(t, ctx, r, []string{"phone", "tablet"}, "ann")
		want(t, "actions", storedActions(t, r), expected)
	}
}

func TestMergeOfTwoActionsAtTheSameMomentKeepsTheOneOfTheAccount(t *testing.T) {
	d := userTitles
	d.actions = []userAction{
		{ownerType: "User", ownerID: "ann", kind: "RATED", mediaType: "movie", tmdbID: 949, score: 1, at: testsBegan},
		{ownerType: "Session", ownerID: "phone", kind: "RATED", mediaType: "movie", tmdbID: 949, score: -1, at: testsBegan},
	}
	r, ctx := postgresWith(t, d), context.Background()
	mergeSessions(t, ctx, r, []string{"phone"}, "ann")
	want(t, "rating", withoutTimes(storedActions(t, r)), []string{"ann RATED movie 949 1"})
}

func TestActionsThatCannotBeStoredFail(t *testing.T) {
	d := userTitles
	d.users, d.sessions = []string{"ann"}, []string{"phone", "merged"}
	d.actions = []userAction{{ownerType: "User", ownerID: "ann", kind: "SAVED", mediaType: "movie", tmdbID: 949}}
	r, ctx := postgresWith(t, d), context.Background()
	_, err := r.pool.Exec(ctx, `UPDATE anonymous_sessions SET merged_at = now(), user_id = 'ann' WHERE uuid = 'merged'`)
	must(t, err)
	for _, tc := range []struct {
		ownerType, id, mediaType string
		nobody                   bool // the handlers must be able to tell this from other errors
	}{
		{"User", "nobody", "movie", true}, {"User", "phone", "movie", true}, {"Session", "nobody", "movie", true}, {"Session", "ann", "movie", true}, {"Session", "merged", "movie", true},
		{"", "ann", "movie", false}, {"User", "ann", "", false}, {"User", "ann", "tvshow", false}, {"Session", "phone", "Movie", false},
	} {
		for action, err := range map[string]error{
			"rate": r.RateTitle(ctx, tc.id, tc.ownerType, 949, tc.mediaType, 1), "save": r.SaveTitle(ctx, tc.id, tc.ownerType, 949, tc.mediaType),
			"dismiss": r.DismissTitle(ctx, tc.id, tc.ownerType, 949, tc.mediaType), "unsave": r.UnsaveTitle(ctx, tc.id, tc.ownerType, 949, tc.mediaType),
		} {
			if err == nil || errors.Is(err, owner.ErrGone) != tc.nobody {
				t.Errorf("%s by %v: %v", action, tc, err)
			}
		}
	}
	for _, id := range []string{"nobody", "phone"} {
		if err := r.UpsertScoringProfile(ctx, id, models.ScoringProfile{}); !errors.Is(err, owner.ErrGone) {
			t.Errorf("a profile without an account: %v", err)
		}
	}
	want(t, "actions", withoutTimes(storedActions(t, r)), []string{"ann SAVED movie 949"})

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.GetScoringProfile(cancelled, "ann"); err == nil {
		t.Error("an error of the database looks like the default profile")
	}
	if err := r.SaveTitle(cancelled, "ann", "User", 1, "movie"); err == nil {
		t.Error("an error of the database looks like a saved film")
	}
}

func TestANewActionCountsAlsoWhenTheStoredTimeIsAhead(t *testing.T) {
	d, ahead := userTitles, testsBegan.Add(time.Hour)
	d.actions = []userAction{{ownerType: "User", ownerID: "ann", kind: "RATED", mediaType: "movie", tmdbID: 949, score: 1, at: ahead}}
	r := postgresWith(t, d)
	must(t, r.RateTitle(context.Background(), "ann", "User", 949, "movie", -1))
	want(t, "rating", storedActions(t, r), []string{fmt.Sprintf("ann RATED movie 949 -1 @%d", ahead.Unix())})
}
