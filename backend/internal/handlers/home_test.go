package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
)

var testNow = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)

// fakeHomeRepo is read-only after setup, except for the counter: the feed calls it from several
// goroutines.
type fakeHomeRepo struct {
	since, until string // expected release window
	seeds        []graph.HomeSeed
	userNames    map[string][]string
	names        map[string][]string
	dismissed    map[int64]bool
	counted      atomic.Int32 // how often the names were counted in the whole catalogue
	awardsErr    error
	personalErr  error // for seeds and dismissals
	err          error // for every row
	empty        bool  // no film is loaded yet
}

func film(id int64, synopsis string) models.Movie {
	return models.Movie{TMDBID: id, Title: "Film", ReleaseDate: "2026-12-12", CinovaSynopsis: synopsis}
}

func (f *fakeHomeRepo) GetNewReleases(_ context.Context, _, since, until string, _ int) ([]models.Movie, error) {
	if f.err != nil {
		return nil, f.err
	}
	if since != f.since || until != f.until {
		return nil, errors.New("wrong release window " + since + " to " + until)
	}
	if f.empty {
		return nil, nil
	}
	return []models.Movie{film(1, ""), film(2, "A heist goes wrong.")}, nil
}

func (f *fakeHomeRepo) GetAwardedMovies(context.Context, string, int) ([]graph.AwardedMovie, error) {
	if f.empty {
		return nil, nil
	}
	return []graph.AwardedMovie{{Movie: film(3, "x"), Awards: []string{"Palme d'Or", "César"}}}, f.awardsErr
}

func (f *fakeHomeRepo) GetHomeSeeds(context.Context, string, int) ([]graph.HomeSeed, error) {
	return f.seeds, f.personalErr
}

func (f *fakeHomeRepo) GetSimilarMovies(context.Context, int64, string, string, int) ([]graph.SimilarMovie, error) {
	return []graph.SimilarMovie{{Movie: film(4, "x"), Shared: []string{"revenge", "family", "power"}}}, nil
}

func (f *fakeHomeRepo) GetTopNames(_ context.Context, dimension, userID, _ string, _ int) ([]string, error) {
	if userID != "" {
		return f.userNames[dimension], nil
	}
	f.counted.Add(1)
	return f.names[dimension], f.err
}

func (f *fakeHomeRepo) GetDiscoverMosaic(_ context.Context, _ string, filter models.DiscoverFilter, _, _ int) ([]models.Movie, error) {
	if filter.IsZero() {
		return nil, errors.New("home rows must be filtered")
	}
	if f.empty {
		return nil, nil
	}
	return []models.Movie{film(5, ""), film(6, "")}, f.err
}

func (f *fakeHomeRepo) GetDismissedIDs(context.Context, string) (map[int64]bool, error) {
	return f.dismissed, f.personalErr
}

func newFakeHomeRepo() *fakeHomeRepo {
	return &fakeHomeRepo{
		since: "2026-09-24", until: "2026-12-23", // 90 days
		names: map[string][]string{"provider": {"Netflix"}, "theme": {"revenge"}, "mood": {"Dark"}},
	}
}

func rowsByType(feed *models.HomeFeed) map[string]models.HomeRow {
	rows := map[string]models.HomeRow{}
	for _, r := range feed.Rows {
		rows[r.Type] = r
	}
	return rows
}

func TestAnonymousHomeFeed(t *testing.T) {
	repo := newFakeHomeRepo()
	repo.seeds = []graph.HomeSeed{{TMDBID: 9, Title: "The Godfather", Rated: true}}
	feed, err := buildHomeFeed(context.Background(), repo, "", "US", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if feed.Personalized || len(feed.Rows) < 4 {
		t.Fatalf("personalized=%v with %d rows", feed.Personalized, len(feed.Rows))
	}
	rows := rowsByType(feed)
	if _, ok := rows["because_you_liked"]; ok {
		t.Fatal("anonymous feed is personalised")
	}
	if f := rows["provider"].Filter; f == nil || f.Provider != "Netflix" {
		t.Fatalf("provider filter = %+v", f)
	}
	for _, row := range feed.Rows {
		for _, item := range row.Items {
			if item.Reason == "" {
				t.Errorf("row %s has a film without a reason", row.ID)
			}
		}
	}
	if got := rows["new_releases"].Items; got[0].Reason != "Released 12 December" || got[1].Reason != "A heist goes wrong." {
		t.Fatalf("reasons: %q, %q", got[0].Reason, got[1].Reason)
	}
	if got := rows["awards"].Items[0].Reason; got != "Won Palme d'Or and 1 more" {
		t.Fatalf("award reason: %q", got)
	}
}

func TestSignedInHomeFeed(t *testing.T) {
	repo := newFakeHomeRepo()
	repo.seeds = []graph.HomeSeed{{TMDBID: 9, Title: "The Godfather", Rated: true}, {TMDBID: 8, Title: "Heat"}}
	repo.userNames = map[string][]string{"theme": {"loyalty"}}
	repo.dismissed = map[int64]bool{1: true, 3: true}
	feed, err := buildHomeFeed(context.Background(), repo, "u1", "US", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if !feed.Personalized {
		t.Fatal("not personalised")
	}
	var titles []string
	for _, r := range feed.Rows {
		titles = append(titles, r.Title)
		for _, item := range r.Items {
			if repo.dismissed[item.TMDBID] {
				t.Errorf("dismissed film %d is in row %s", item.TMDBID, r.ID)
			}
		}
	}
	all := strings.Join(titles, "|")
	want := "New releases|Because you liked The Godfather|Because you saved Heat|Now on Netflix|Films about loyalty|In the mood for something dark"
	if all != want { // the awards row only had a dismissed film, so it is left out
		t.Fatalf("rows:\n%s\nwant:\n%s", all, want)
	}
	if got := feed.Rows[1].Items[0].Reason; got != "Shares revenge and family with The Godfather" {
		t.Fatalf("reason: %q", got)
	}
}

func TestHomeFeedReportsQueryErrors(t *testing.T) {
	repo := newFakeHomeRepo()
	repo.awardsErr = errors.New("query failed")
	feed, err := buildHomeFeed(context.Background(), repo, "", "US", testNow)
	if err == nil {
		t.Fatal("a failed row query was hidden")
	}
	if feed == nil || len(feed.Rows) != 4 {
		t.Fatalf("the other rows must still be there: %+v", feed)
	}

	repo.err = errors.New("database down")
	if feed, err := buildHomeFeed(context.Background(), repo, "", "US", testNow); feed != nil || err == nil {
		t.Fatalf("no row could be built, got %+v, %v", feed, err)
	}
}

func TestSignedInHomeFeedWithoutPersonalData(t *testing.T) {
	repo := newFakeHomeRepo()
	repo.personalErr = errors.New("query failed")
	feed, err := buildHomeFeed(context.Background(), repo, "u1", "US", testNow)
	if err == nil {
		t.Fatal("a failed query was hidden")
	}
	if feed == nil || len(feed.Rows) != 5 {
		t.Fatalf("the other rows must still be there: %+v", feed)
	}
}

type fakeCache struct{ entries sync.Map }

func (c *fakeCache) Get(_ context.Context, key string) (string, error) {
	value, _ := c.entries.Load(key)
	text, _ := value.(string)
	return text, nil
}

func (c *fakeCache) Set(_ context.Context, key, value string, _ time.Duration) error {
	c.entries.Store(key, value)
	return nil
}

func TestHomeHandler(t *testing.T) {
	repo, cache := newFakeHomeRepo(), &fakeCache{}
	now := time.Now().UTC()
	repo.since, repo.until = now.AddDate(0, 0, -newReleaseMaxDays).Format(releaseDateLayout), now.Format(releaseDateLayout)
	feeds := func() (n int) {
		cache.entries.Range(func(key, _ any) bool {
			if !strings.HasPrefix(key.(string), "cinova:home:names:") {
				n++
			}
			return true
		})
		return n
	}
	get := func(country string) int {
		w := httptest.NewRecorder()
		(&HomeHandler{repo: repo, cache: cache}).GetHome(w, httptest.NewRequest(http.MethodGet, "/api/v1/home?country="+country, nil))
		return w.Code
	}

	if got := get("nowhere"); got != http.StatusBadRequest {
		t.Fatalf("invalid country: %d", got)
	}
	repo.awardsErr = errors.New("query failed")
	if got := get("US"); got != http.StatusOK || feeds() != 0 {
		t.Fatalf("one failed row: %d, %d feeds cached", got, feeds())
	}
	repo.err = repo.awardsErr
	if got := get("US"); got != http.StatusInternalServerError || feeds() != 0 {
		t.Fatalf("all rows failed: %d, %d feeds cached", got, feeds())
	}
	repo.err, repo.awardsErr = nil, nil
	repo.empty = true
	if got := get("US"); got != http.StatusOK || feeds() != 0 {
		t.Fatalf("no films yet: %d, %d feeds cached", got, feeds())
	}
	repo.empty = false
	if got := get("US"); got != http.StatusOK || feeds() != 1 {
		t.Fatalf("complete feed: %d, %d feeds cached", got, feeds())
	}
	if _, ok := cache.entries.Load(fmt.Sprintf("cinova:home:names:theme:US:%d", homeNamePool)); !ok {
		t.Error("the names of the rows are not in the cache")
	}
}

func TestNamesForEverybodyAreCountedOnce(t *testing.T) {
	ctx, repo := context.Background(), newFakeHomeRepo()
	names := cachedNames{repo, &fakeCache{}}
	for range 3 { // guests, and people with an account who have done nothing yet
		for _, user := range []string{"", "u1"} {
			feed, err := buildHomeFeed(ctx, names, user, "US", testNow)
			if err != nil {
				t.Fatal(err)
			}
			if title := rowsByType(feed)["theme"].Title; title != "Films about revenge" {
				t.Fatalf("theme row: %q", title)
			}
		}
	}
	if n := repo.counted.Load(); n != 3 { // provider, theme and mood
		t.Errorf("counted %d times, want 3", n)
	}
	repo.names["theme"] = []string{"heist"}
	if got, _ := names.GetTopNames(ctx, "theme", "", "TR", homeNamePool); !slices.Equal(got, []string{"heist"}) {
		t.Errorf("another country: %v", got)
	}
	repo.userNames = map[string][]string{"theme": {"loyalty"}}
	if got, _ := names.GetTopNames(ctx, "theme", "u1", "US", homeNamePool); !slices.Equal(got, []string{"loyalty"}) {
		t.Errorf("names of a person: %v", got)
	}
}

func TestMosaicCacheKey(t *testing.T) {
	if got := mosaicCacheKey("US", 1, 20, models.DiscoverFilter{}); got != "cinova:mosaic:US:1:20" {
		t.Fatalf("unfiltered key changed: %s", got)
	}
	a := mosaicCacheKey("US", 1, 20, models.DiscoverFilter{Genre: "Drama&mood=Dark"})
	b := mosaicCacheKey("US", 1, 20, models.DiscoverFilter{Genre: "Drama", Mood: "Dark"})
	if a == b {
		t.Fatal("different filters share a cache key")
	}
}

func TestDiscoverFilterFromQuery(t *testing.T) {
	q, _ := url.ParseQuery("genre=Science+Fiction&provider=Disney%20Plus&mood=%20")
	want := models.DiscoverFilter{Genre: "Science Fiction", Provider: "Disney Plus"}
	if got := discoverFilterFromQuery(q); got != want {
		t.Fatalf("got %+v", got)
	}
}

func TestConversationID(t *testing.T) {
	long := strings.Repeat("x", maxConvIDLen+1)
	for _, c := range []struct {
		requested, user, session, want string
		ok                             bool
	}{
		{"conv", "u1", "", "conv", true},
		{"", "", "s1", "s1", true},
		{"", "u1", "", "u1", true}, // signed-in users have no session ID
		{long, "u1", "", long, false},
		{"a\x00b", "u1", "", "a\x00b", false},
	} {
		if got, ok := conversationID(c.requested, c.user, c.session); got != c.want || ok != c.ok {
			t.Errorf("conversationID(%q, %q, %q) = %q, %v", c.requested, c.user, c.session, got, ok)
		}
	}
}
