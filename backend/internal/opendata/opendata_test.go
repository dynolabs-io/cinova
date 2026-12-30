package opendata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

// claims writes the claims of an item: "P57=Q1,Q2 P2047=139*Q7727 P1651=key/P3831:Q622550". A value
// that begins with + is a day.
func claims(short string) map[string]any {
	value := func(text string) map[string]any {
		var v any = text
		switch amount, unit, isAmount := strings.Cut(text, "*"); {
		case isAmount:
			v = map[string]string{"amount": "+" + amount, "unit": "http://www.wikidata.org/entity/" + unit}
		case strings.HasPrefix(text, "+"):
			v = map[string]any{"time": text + "T00:00:00Z", "precision": map[bool]int{true: 9, false: 11}[strings.HasSuffix(text, "-00-00")]}
		case strings.HasPrefix(text, "Q"):
			v = map[string]string{"id": text}
		case strings.HasPrefix(text, "en:"):
			v = map[string]string{"text": text[3:], "language": "en"}
		}
		return map[string]any{"datavalue": map[string]any{"value": v}}
	}
	out := map[string]any{}
	for _, property := range strings.Fields(short) {
		name, values, _ := strings.Cut(property, "=")
		var list []any
		for _, v := range strings.Split(values, ",") {
			v, qualifiers, _ := strings.Cut(v, "/")
			claim := map[string]any{"mainsnak": value(strings.ReplaceAll(v, "_", " ")), "rank": "normal"}
			if of, q, ok := strings.Cut(qualifiers, ":"); ok {
				claim["qualifiers"] = map[string]any{of: []any{value(q)}}
			}
			list = append(list, claim)
		}
		out[name] = list
	}
	return out
}

// world is the open sources with a few items. Everything that is asked is written into asked.
type world struct {
	items  map[string]string // ID: "Name|Article|claims"
	texts  map[string]string // by articles
	videos map[string]string // key: "Title|Author", without the frame if it ends in !
	shows  map[string]string // JSON by numbers
	status map[string]int    // of a host that gives no answers
	asked  []string
}

func (w *world) RoundTrip(r *http.Request) (*http.Response, error) {
	q, answer := r.URL.Query(), any(nil)
	w.asked = append(w.asked, r.URL.Host)
	reply := func(status int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": {"0"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}
	if status := w.status[r.URL.Host]; status != 0 {
		return reply(status, "down")
	}
	switch {
	case r.URL.Host == "www.wikidata.org" && q.Get("list") == "search":
		var hits []any
		for _, number := range strings.Split(strings.TrimPrefix(q.Get("srsearch"), "haswbstatement:"), "|") {
			for id, item := range w.items {
				if strings.Contains(item+" ", number+" ") {
					hits = append(hits, map[string]string{"title": id})
				}
			}
		}
		answer = map[string]any{"query": map[string]any{"search": hits}}
	case r.URL.Host == "www.wikidata.org":
		items := map[string]any{}
		for _, id := range strings.Split(q.Get("ids"), "|") {
			if id == "" {
				return reply(200, `{"error":{"code":"no-such-entity","info":"Could not find an entity with the ID \"\"."}}`)
			}
			item := map[string]any{"id": id, "labels": []any{}, "claims": []any{}}
			if parts := strings.SplitN(w.items[id], "|", 3); len(parts) == 3 {
				item["labels"] = map[string]any{"en": map[string]string{"value": parts[0]}}
				item["sitelinks"] = map[string]any{"enwiki": map[string]string{"title": parts[1]}}
				item["claims"] = claims(parts[2])
			}
			items[id] = item
		}
		answer = map[string]any{"entities": items}
	case r.URL.Host == "en.wikipedia.org":
		pages := map[string]any{}
		for i, title := range strings.Split(q.Get("titles"), "|") {
			pages[fmt.Sprint(i)] = map[string]string{"title": title, "extract": w.texts[title]}
		}
		answer = map[string]any{"query": map[string]any{"pages": pages}}
	case r.URL.Host == "www.youtube.com":
		page, _ := url.Parse(q.Get("url"))
		title, author, ok := strings.Cut(w.videos[page.Query().Get("v")], "|")
		if !ok {
			return reply(401, "Unauthorized")
		}
		answer = map[string]string{"title": title, "author_name": strings.TrimSuffix(author, "!")}
	case r.URL.Host == "i.ytimg.com":
		if strings.HasSuffix(w.videos[strings.Split(r.URL.Path, "/")[2]], "!") {
			return reply(404, "")
		}
		return reply(200, "")
	case r.URL.Host == "api.tvmaze.com":
		show, ok := w.shows[strings.TrimPrefix(r.URL.Path, "/shows/")]
		if !ok {
			return reply(404, "{}")
		}
		return reply(200, show)
	}
	body, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	return reply(200, string(body))
}

// source reads from the world, without waiting.
func (w *world) source(t *testing.T) *Source {
	before := http.DefaultTransport
	http.DefaultTransport = w
	t.Cleanup(func() { http.DefaultTransport = before })
	s := New(wikidata.NewClient())
	s.pause = 0
	for host := range s.limits {
		s.limits[host] = rate.NewLimiter(rate.Inf, 1)
	}
	return s
}

func films() *world {
	return &world{
		items: map[string]string{
			"Q1": "Heat|Heat (1995 film)|P4947=949 P31=Q100 P136=Q101,Q102,Q103 P921=Q104 P57=Q200 P161=Q201/P453:Q105,Q202/P4633:Neil,Q203 P364=Q300" +
				" P1476=en:Heat P577=+1995-12-15,+1996-02-29,+1994-00-00 P2047=170*Q7727 P2130=60000000*Q4917,1*Q5 P2142=67436818*Q4917,187436818*Q4917" +
				" P345=tt0113277 P1657=Q106 P166=Q107/P585:+1996-00-00 P1411=Q108/P1346:Q201 P444=87%/P447:Q105584" +
				" P1651=aaaaaaaaaaa,bbbbbbbbbbb,ccccccccccc/P3831:Q622550,ddddddddddd",
			"Q2":   "Heat, the game||P4947=950 P31=Q109",
			"Q3":   "Nude|| P4947=951 P31=Q100 P136=Q185529",
			"Q4":   "Silent Film||P4947=952 P31=Q100 P3383=The_Poster.jpg P577=+1921-00-00 P57=Q204",
			"Q5":   "Coming||P4947=953 P31=Q100 P577=+2999-00-00 P1651=eeeeeeeeeee",
			"Q6":   "Heat again||P4947=949 P31=Q100",
			"Q100": "film||", "Q101": "crime film||", "Q102": "heist film||", "Q103": "neo-noir film||", "Q104": "organized crime in the city||",
			"Q105": "Vincent Hanna||", "Q106": "R||", "Q107": "Saturn Award||", "Q108": "Award for the best actor||", "Q109": "video game||", "Q185529": "pornographic film||",
			"Q200": "Michael Mann||P4985=638 P106=Q2526255 P737=Q205,Q206", "Q201": "Al Pacino||P4985=1158 P18=Al_Pacino.jpg", "Q202": "Robert De Niro||P4985=380",
			"Q203": "Somebody||", "Q204": "Nobody||", "Q205": "Stanley Kubrick||P106=Q2526255", "Q206": "Edward Hopper||P106=Q7", "Q300": "English||P218=en",
		},
		texts: map[string]string{"Heat (1995 film)": "Heat is a film.\nA thief meets a policeman."},
		videos: map[string]string{
			"aaaaaaaaaaa": "Heat|YouTube Movies", "bbbbbbbbbbb": "Heat, the best scene|A fan", "ccccccccccc": "Heat|A studio", "eeeeeeeeeee": "Coming, official TRAILER|A studio!",
		},
	}
}

func popular(ids ...int) (titles []tmdb.Popular) {
	for i, id := range ids {
		titles = append(titles, tmdb.Popular{ID: id, Popularity: float64(100 - i)})
	}
	return titles
}

func TestMovies(t *testing.T) {
	w := films()
	movies, err := w.source(t).Movies(context.Background(), popular(949, 950, 951, 952, 953, 954))
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 3 {
		t.Fatalf("%d films, want 3: neither the game nor the pornography nor what nobody knows", len(movies))
	}
	rt := &wikidata.MovieEnrichment{WikidataID: "Q1", RTScore: 0.87, MetaScore: -1, IMDbScore: -1, Awards: []models.Award{
		{WikidataID: "Q107", AwardName: "Saturn Award", Year: 1996}, {WikidataID: "Q108", AwardName: "Award for the best actor", RecipientName: "Al Pacino", IsNomination: true}}}
	want := &Movie{Critics: rt, Influences: []wikidata.InfluenceWithLabels{{DirectorName: "Michael Mann", InfluencerName: "Stanley Kubrick"}}, Movie: models.Movie{
		TMDBID: 949, Popularity: 100, Source: "open", WikidataID: "Q1", IMDbID: "tt0113277", Title: "Heat", OriginalTitle: "Heat", OriginalLanguage: "en",
		Overview: "Heat is a film. A thief meets a policeman.", OverviewURL: "https://en.wikipedia.org/wiki/Heat_%281995_film%29",
		ReleaseDate: "1995-12-15", Runtime: 170, Budget: 60000000, Revenue: 187436818, Certification: "R",
		Genres: []models.Genre{{ID: 80, Name: "Crime"}}, Themes: []models.Theme{{Name: "Organized Crime in the City", Score: 0.9}, {Name: "Neo-noir", Score: 0.6}},
		Cast: []models.Person{
			{TMDBID: 1158, WikidataID: "Q201", Name: "Al Pacino", Role: "Vincent Hanna", ProfilePath: "https://commons.wikimedia.org/wiki/Special:FilePath/Al_Pacino.jpg?width=330"},
			{TMDBID: 380, WikidataID: "Q202", Name: "Robert De Niro", Role: "Neil", Order: 1}},
		Directors:         []models.Person{{TMDBID: 638, WikidataID: "Q200", Name: "Michael Mann"}},
		TrailerYouTubeKey: "ccccccccccc", PosterPath: "https://i.ytimg.com/vi/aaaaaaaaaaa/hq720.jpg#poster", BackdropPath: "https://i.ytimg.com/vi/ccccccccccc/hq720.jpg",
	}}
	if got := movies[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v %+v\nwant %+v %+v", got, *got.Critics, want, *want.Critics)
	}
	if m := movies[1]; m.ReleaseDate != "1921" || m.PosterPath != "https://commons.wikimedia.org/wiki/Special:FilePath/The_Poster.jpg?width=500" || m.BackdropPath != "" || m.Overview != "" || m.OverviewURL != "" || len(m.Directors) != 0 {
		t.Errorf("a silent film: %+v", m)
	}
	if m := movies[2]; m.ReleaseDate != "" || m.TrailerYouTubeKey != "eeeeeeeeeee" || m.PosterPath != "" || m.BackdropPath != "" {
		t.Errorf("a film of the future whose trailer has no frame: %+v", m)
	}
}

// Without one of the sources a film would lose what it has.
func TestNoHalfMovies(t *testing.T) {
	for host, status := range map[string]int{"www.wikidata.org": 503, "en.wikipedia.org": 429, "www.youtube.com": 500, "i.ytimg.com": 503} {
		w := films()
		w.status = map[string]int{host: status}
		movies, err := w.source(t).Movies(context.Background(), popular(949))
		if err == nil || !strings.Contains(err.Error(), host) || movies != nil {
			t.Errorf("%s with %d: %d films, %v", host, status, len(movies), err)
		}
		times := 0
		for _, asked := range w.asked {
			if asked == host {
				times++
			}
		}
		if times != tries {
			t.Errorf("%s with %d: asked %d times", host, status, times)
		}
	}

	// YouTube says for each video that it is not for us
	w := films()
	w.videos = nil
	var ids []int
	for id := 1; id <= 5; id++ {
		w.items[fmt.Sprint("Q90", id)] = fmt.Sprintf("Film||P4947=90%d P31=Q100 P1651=aaaaaaaaaaa,bbbbbbbbbbb", id)
		ids = append(ids, 900+id)
	}
	if movies, err := w.source(t).Movies(context.Background(), popular(ids...)); err == nil || movies != nil {
		t.Errorf("YouTube refuses all: %d films, %v", len(movies), err)
	}
	if movies, err := w.source(t).Movies(context.Background(), popular(ids[:4]...)); err != nil || len(movies) != 4 {
		t.Errorf("YouTube refuses a few: %d films, %v", len(movies), err)
	}
}

func TestShows(t *testing.T) {
	w := films()
	w.items["Q10"] = "Breaking Bad||P4983=1396 P8600=169 P170=Q200 P161=Q201/P453:Q105 P136=Q101,Q110 P921=Q104 P364=Q300 P1476=en:Breaking_Bad"
	w.items["Q11"] = "Not at TVmaze||P4983=1397"
	w.items["Q12"] = "Gone at TVmaze||P4983=1398 P8600=170"
	w.items["Q13"] = "For adults||P4983=1399 P8600=171"
	w.items["Q14"] = "Of a service||P4983=1400 P8600=172"
	w.items["Q15"] = "Of a service elsewhere||P4983=1401 P8600=173"
	w.items["Q110"] = "neo-Western television series||"
	w.shows = map[string]string{
		"169": `{"url":"https://www.tvmaze.com/shows/169/breaking-bad","name":"Breaking Bad","type":"Scripted","genres":["Drama","Crime","Thriller"],"status":"Ended",
			"premiered":"2008-01-20","ended":"2013-09-29","rating":{"average":9.2},"network":{"name":"AMC"},"webChannel":null,
			"image":{"medium":"https://static.tvmaze.com/m.jpg","original":"https://static.tvmaze.com/o.jpg"},
			"summary":"<p><b>Breaking Bad</b> follows Walter White.</p><p>He &amp; Jesse cook.</p>",
			"_embedded":{"seasons":[{"premiereDate":"2008-01-20","episodeOrder":7},{"premiereDate":"2009-03-08","episodeOrder":13},{"premiereDate":"2999-01-01","episodeOrder":9},{"premiereDate":null,"episodeOrder":null}],
			"images":[{"type":"poster","resolutions":{"original":{"url":"https://static.tvmaze.com/p.jpg"}}},{"type":"background","resolutions":{"original":{"url":"https://static.tvmaze.com/b.jpg"}}}]}}`,
		"171": `{"name":"For adults","genres":["Adult"]}`,
		"172": `{"name":"Of a service","type":"Reality","genres":[],"rating":{"average":null},"image":null,"summary":null,"webChannel":{"name":"Netflix","country":null}}`,
		"173": `{"name":"Of a service elsewhere","type":"Scripted","genres":["Comedy"],"webChannel":{"name":"Netflix","country":{"code":"DE"}}}`,
	}
	shows, err := w.source(t).Shows(context.Background(), popular(1396, 1397, 1398, 1399, 1400, 1401))
	if err != nil {
		t.Fatal(err)
	}
	if len(shows) != 3 {
		t.Fatalf("%d series, want 3", len(shows))
	}
	want := models.TVShow{TMDBID: 1396, Popularity: 100, Source: "open", WikidataID: "Q10", Name: "Breaking Bad", OriginalName: "Breaking Bad", OriginalLanguage: "en",
		Overview: "Breaking Bad follows Walter White. He & Jesse cook.", OverviewURL: "https://www.tvmaze.com/shows/169/breaking-bad",
		FirstAirDate: "2008-01-20", LastAirDate: "2013-09-29", Status: "Ended", NumberOfSeasons: 2, NumberOfEpisodes: 20, VoteAverage: 9.2,
		PosterPath: "https://static.tvmaze.com/o.jpg", BackdropPath: "https://static.tvmaze.com/b.jpg",
		Genres:   []models.Genre{{ID: 80, Name: "Crime"}, {ID: 18, Name: "Drama"}, {ID: 9648, Name: "Mystery"}},
		Themes:   []models.Theme{{Name: "Organized Crime in the City", Score: 0.9}, {Name: "Neo-Western", Score: 0.6}},
		Cast:     []models.Person{{TMDBID: 1158, WikidataID: "Q201", Name: "Al Pacino", Role: "Vincent Hanna", ProfilePath: "https://commons.wikimedia.org/wiki/Special:FilePath/Al_Pacino.jpg?width=330"}},
		Creators: []models.Person{{TMDBID: 638, WikidataID: "Q200", Name: "Michael Mann"}},
	}
	if got := shows[0].TVShow; !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if s := shows[1]; s.Overview != "" || s.OverviewURL != "" || s.ProvidersCountry != "US" || !reflect.DeepEqual(s.Providers, []models.Provider{{ProviderID: 8, ProviderName: "Netflix", Type: "flatrate", Country: "US"}}) {
		t.Errorf("an original of Netflix: %+v", s)
	}
	if s := shows[2]; s.Providers != nil || s.ProvidersCountry != "" {
		t.Errorf("only on Netflix in Germany: %+v", s)
	}
}

func TestTexts(t *testing.T) {
	long := "The film is long. " + strings.Repeat("It goes on and on. ", 60)
	if got := opening(long); len(got) > longestText || !strings.HasSuffix(got, "on and on.") {
		t.Errorf("%d letters, ends with %q", len(got), got[len(got)-20:])
	}
	if got := opening(strings.Repeat("語", 900)); got != "…" && len([]rune(got)) > longestText+1 {
		t.Errorf("one word of 900 letters gives %d", len([]rune(got)))
	}
	if got := opening("Heat.\n\nA  thief."); got != "Heat. A thief." {
		t.Errorf("a short text: %q", got)
	}
	for names, want := range map[string]string{
		"superhero film":                     "Action",
		"romantic comedy":                    "Comedy, Romance",
		"science fiction action film":        "Action, Science Fiction",
		"film based on a novel":              "",
		"animated film, musical film":        "Animation, Music",
		"spaghetti Western, historical film": "History, Western",
	} {
		var got []string
		for _, g := range genres(strings.Split(names, ", "), filmGenres) {
			got = append(got, g.Name)
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("%s: %v, want %s", names, got, want)
		}
	}
	found := themes([]string{"World War II", "friendship", "world war II"}, []string{"drama film", "fantasy anime and manga", "film based on a novel", "children's film", "coming-of-age film"}, filmGenres)
	if want := []models.Theme{{Name: "World War II", Score: 0.9}, {Name: "Friendship", Score: 0.9}, {Name: "Coming-of-age", Score: 0.6}}; !reflect.DeepEqual(found, want) {
		t.Errorf("themes %v, want %v", found, want)
	}
}

func TestReleased(t *testing.T) {
	day := func(short string) wikidata.Item {
		var item wikidata.Item
		body, _ := json.Marshal(map[string]any{"claims": claims(short)})
		if err := json.Unmarshal(body, &item); err != nil {
			t.Fatal(err)
		}
		return item
	}
	for short, want := range map[string]string{
		"P577=+1995-12-15,+1995-00-00": "1995-12-15", "P577=+1995-00-00": "1995", "P577=+2026-00-00": "", "P577=+2027-00-00": "", "P57=Q1": "",
	} {
		if got := released(day(short), 2026); got != want {
			t.Errorf("%s: %q, want %q", short, got, want)
		}
	}
}

// A load that is told to end does not wait for a busy host.
func TestAskEndsWithTheLoad(t *testing.T) {
	w := films()
	s := w.source(t)
	s.pause = time.Hour
	w.status = map[string]int{"www.wikidata.org": 503}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.Movies(ctx, popular(949)); err != context.DeadlineExceeded {
		t.Error(err)
	}
}
