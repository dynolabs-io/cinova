//go:build proof

package graph

import (
	"cmp"
	"context"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// The data of the proof (ADR 0002). The same size and seed give the same data every time.
//
// It avoids what Neo4j answers in no order or in another way on purpose: scores, popularity,
// titles, names of people and times of actions are all different, a theme has the same score
// everywhere, every creator comes with the picture that the person has elsewhere, and no theme,
// mood or service has a capital İ or a Greek word, of which Java and Go make different small letters.

type proofSize struct {
	films, shows, sameNumber      int // sameNumber: shows that have the number of a film
	people, busy, busyFilms, cast int // busy people are in busyFilms/2 to busyFilms*3/2 films, cast is per title
	themes, moods, keywords       int
	providers, awards, awarded    int // awarded: percent of the films
	influences, reels             int
	accounts, sessions, actions   int // actions: per account and per session
	fans                          int // accounts and sessions with favourite themes
}

var (
	catalogueSize = proofSize{
		films: 24000, shows: 6000, sameNumber: 3000, people: 120000, busy: 200, busyFilms: 100, cast: 11,
		themes: 15000, moods: 400, keywords: 8000, providers: 120, awards: 300, awarded: 8, influences: 3000, reels: 600,
		accounts: 2000, sessions: 1000, actions: 40, fans: 150,
	}
	writingSize = proofSize{
		films: 200, shows: 100, sameNumber: 50, people: 900, busy: 5, busyFilms: 20, cast: 5,
		themes: 150, moods: 30, keywords: 200, providers: 30, awards: 25, awarded: 40, influences: 120, reels: 40,
		accounts: 40, sessions: 40,
	}
	proofCountries = []string{"US", "TR", "DE"}
	smallCountry   = "IS" // few titles are there, so a list can hold all of them
	proofToday     = time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
)

type proofData struct {
	testData
	influences [][2]string // a director and who influenced this director
	profiles   map[string]models.ScoringProfile
}

// proofTitle is what films and shows have in common.
type proofTitle struct {
	mediaType, title, overview, released string
	id                                   int64
	score, rating                        float64
	runtime                              int
	genres                               []models.Genre
	themes                               []models.Theme
	moods                                []models.Mood
	cast, directors                      []models.Person // of a show: its creators
	providers                            []models.Provider
}

func (d *proofData) titles() []proofTitle {
	out := make([]proofTitle, 0, len(d.movies)+len(d.shows))
	for _, m := range d.movies {
		out = append(out, proofTitle{"movie", m.Title, m.Overview, m.ReleaseDate, m.TMDBID, m.CinovaScore, m.VoteAverage, m.Runtime,
			m.Genres, m.Themes, m.Moods, m.Cast, m.Directors, m.Providers})
	}
	for _, s := range d.shows {
		out = append(out, proofTitle{"tv", s.Name, s.Overview, s.FirstAirDate, s.TMDBID, s.CinovaScore, s.VoteAverage, 0,
			s.Genres, s.Themes, s.Moods, s.Cast, s.Creators, s.Providers})
	}
	return out
}

var (
	filmGenres = genreList("28 Action,12 Adventure,16 Animation,35 Comedy,80 Crime,99 Documentary,18 Drama,10751 Family,14 Fantasy," +
		"36 History,27 Horror,10402 Music,9648 Mystery,10749 Romance,878 Science Fiction,10770 TV Movie,53 Thriller,10752 War,37 Western")
	showGenres = genreList("10759 Action & Adventure,16 Animation,35 Comedy,80 Crime,99 Documentary,18 Drama,10751 Family,10762 Kids," +
		"9648 Mystery,10763 News,10764 Reality,10765 Sci-Fi & Fantasy,10766 Soap,10767 Talk,10768 War & Politics,37 Western")
	dramaGenre = models.Genre{ID: 18, Name: "Drama"}

	knownProviders = map[int64]string{8: "Netflix", 337: "Disney Plus", 350: "Apple TV", 2: "Apple TV+", 9: "Amazon Prime Video",
		15: "Hulu", 531: "Paramount Plus", 11: "MUBI", 1: "BluTV", 3: "Paramount+ with Showtime"}
	knownWords = strings.Fields("love war night city robot train rain heist casino job friend ocean ai space family death time house island " +
		"king ghost murder money school doctor winter summer dream road river secret")
	foreignLetters = map[rune][]rune{'a': []rune("áäąâ"), 'c': []rune("çć"), 'e': []rune("éęè"), 'g': []rune("ğ"), 'i': []rune("ıí"),
		'l': []rune("ł"), 'n': []rune("ñń"), 'o': []rune("öøó"), 's': []rune("şśß"), 'u': []rune("üú"), 'z': []rune("żź"), 'd': []rune("đ"), 'I': []rune("İ")}
	foreignWords = strings.Fields("İstanbul Kieślowski Łódź Αθήνα Λάνθιμος Αγγελόπουλος Çelikkol Şirin Fußball Ævar Œuvre Þórr Jeunét Hatırası")
)

func genreList(s string) (out []models.Genre) {
	for _, item := range strings.Split(s, ",") {
		var g models.Genre
		_, g.Name, _ = strings.Cut(item, " ")
		fmt.Sscan(item, &g.ID)
		out = append(out, g)
	}
	return out
}

type generator struct {
	*rand.Rand
	words []string
	used  map[string]bool // texts that must be there once only
}

// once calls next until it gives a text that was not there before.
func (g *generator) once(kind string, next func() string) string {
	for {
		if s := next(); !g.used[kind+s] {
			g.used[kind+s] = true
			return s
		}
	}
}

// skewed gives the first numbers below n more often than the last ones, as with themes,
// words and services: a few are everywhere, most are rare.
func (g *generator) skewed(n int) int {
	u := g.Float64()
	return int(u * u * float64(n))
}

func (g *generator) percent(n int) bool { return g.Intn(100) < n }

func (g *generator) word() string { return g.words[g.skewed(len(g.words))] }

func capital(s string) string {
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// name gives capital words. 15% of them have letters that are not English.
func (g *generator) name(from, to int) string {
	words := make([]string, from+g.Intn(to-from+1))
	for i := range words {
		words[i] = capital(g.words[g.Intn(len(g.words))])
	}
	if g.percent(15) {
		if g.percent(30) {
			words[g.Intn(len(words))] = foreignWords[g.Intn(len(foreignWords))]
		}
		for i := range words {
			words[i] = g.foreign(words[i])
		}
	}
	return strings.Join(words, " ")
}

func (g *generator) foreign(s string) string {
	return strings.Map(func(r rune) rune {
		if other := foreignLetters[r]; len(other) > 0 && g.percent(40) {
			return other[g.Intn(len(other))]
		}
		return r
	}, s)
}

// text gives sentences of about from to to letters.
func (g *generator) text(from, to int) string {
	length := from + g.Intn(to-from)
	var b strings.Builder
	begin := true
	for b.Len() < length {
		w := g.word()
		if begin {
			w = capital(w)
		}
		b.WriteString(w)
		begin = false
		switch g.Intn(40) {
		case 0, 1, 2:
			b.WriteString(". ")
			begin = true
		case 3:
			b.WriteString("-")
		case 4:
			b.WriteString(", ")
		case 5:
			b.WriteString("’s ")
		default:
			b.WriteString(" ")
		}
	}
	return strings.TrimRight(b.String(), " .,-") + "."
}

// date is a day between 1950 and today. 2% of the titles have none, 5% are of the last four
// months and 1% are not out yet.
func (g *generator) date() string {
	day := proofToday
	switch n := g.Intn(100); {
	case n < 2:
		return ""
	case n < 7:
		day = day.AddDate(0, 0, -g.Intn(120))
	case n < 8:
		day = day.AddDate(0, 0, 1+g.Intn(60))
	default:
		day = day.AddDate(0, 0, -g.skewed(76*365))
	}
	return day.Format(time.DateOnly)
}

// some gives the value to so many percent, and nothing to the others.
func some[T any](g *generator, percent int, value T) (none T) {
	if g.percent(percent) {
		return value
	}
	return none
}

func generate(size proofSize, seed int64) *proofData {
	g := &generator{Rand: rand.New(rand.NewSource(seed)), words: slices.Clone(knownWords), used: map[string]bool{}}
	for _, w := range g.words {
		g.used["word"+w] = true
	}
	syllables := strings.Fields("ba be bo bri ca co cu da de do dra el en es fa fi flo ga gre ha he hi in ka kel la le li lo lu ma me mi mo na ne ni no or pa pe po " +
		"ra re ri ro sa se si so sta ta te ti to tra tu un va ve vi vo wa wi ya ze")
	for len(g.words) < 5000 {
		g.words = append(g.words, g.once("word", func() (w string) {
			for range 2 + g.Intn(3) {
				w += syllables[g.Intn(len(syllables))]
			}
			return w
		}))
	}

	people := make([]models.Person, size.people)
	for i := range people {
		people[i] = models.Person{TMDBID: int64(10000 + i*3), Name: g.once("person", func() string { return g.name(2, 2) }),
			ProfilePath: some(g, 85, fmt.Sprintf("/person-%d.jpg", i))}
	}
	themes, moods := make([]models.Theme, size.themes), make([]models.Mood, size.moods)
	for i := range themes {
		themes[i].Score = float64(50+g.Intn(51)) / 100
		themes[i].Name = g.once("theme", func() string {
			if i > 100 && g.percent(1) { // a model writes the same theme in another way
				return strings.ToUpper(themes[g.Intn(100)].Name)
			}
			name := strings.ToLower(g.words[g.Intn(len(g.words))] + " " + g.words[g.Intn(len(g.words))])
			if g.percent(10) {
				name = strings.Replace(name, " ", "-", 1)
			}
			if g.percent(5) {
				name = g.foreign(name)
			}
			if g.percent(50) {
				return name
			}
			return capital(name)
		})
	}
	for i := range moods {
		moods[i] = models.Mood{Name: g.once("mood", func() string { return g.words[g.Intn(1000)] }), Score: float64(50+g.Intn(51)) / 100}
	}
	moods[0].Name = strings.ToLower(themes[0].Name) // the same word as a theme and as a mood
	keywords := make([]models.Keyword, size.keywords)
	for i := range keywords {
		keywords[i] = models.Keyword{ID: int64(i + 1), Name: g.name(1, 3)}
	}
	awards := make([]models.Award, size.awards)
	for i := range awards {
		awards[i] = models.Award{WikidataID: fmt.Sprintf("Q%d", 5000+i), AwardName: "Award for Best " + g.name(1, 2), CeremonyName: some(g, 80, g.name(1, 2))}
		if i%30 == 29 { // two awards with one name
			awards[i].AwardName = awards[i-1].AwardName
		}
	}
	priorities, providers := g.Perm(size.providers), []models.Provider{}
	for id := range int64(1000) {
		if len(providers) < len(knownProviders) && knownProviders[id] != "" {
			providers = append(providers, models.Provider{ProviderID: id, ProviderName: knownProviders[id]})
		}
	}
	for i := len(providers); i < size.providers; i++ {
		providers = append(providers, models.Provider{ProviderID: int64(1000 + i), ProviderName: g.once("provider", func() string {
			name := capital(g.words[g.Intn(len(g.words))])
			if g.percent(50) {
				name += " " + g.foreign(g.words[g.Intn(len(g.words))])
			}
			return name
		})})
	}
	for i := range providers {
		providers[i].LogoPath, providers[i].DisplayPriority = fmt.Sprintf("/logo-%d.jpg", i), priorities[i]
	}

	all := size.films + size.shows
	scores, popularity := g.Perm(all), g.Perm(all)
	score := func(i int) float64 { return 5.0011 + 89.973*float64(scores[i])/float64(all) }
	popular := func(i int) float64 {
		return 0.7 + 500*float64(popularity[i])*float64(popularity[i])/float64(all)/float64(all) + float64(popularity[i])/1000
	}

	casts, directors := g.crew(size, people)
	pickGenres := func(from []models.Genre) []models.Genre {
		out := []models.Genre{}
		if g.percent(40) {
			out = append(out, dramaGenre)
		}
		for want := 2 + g.Intn(2); len(out) < want; {
			if x := from[g.Intn(len(from))]; x != dramaGenre && !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
		return out
	}
	pickThemes := func() []models.Theme { return distinct(g, themes, 4) }
	pickMoods := func() []models.Mood { return distinct(g, moods, 3) }
	pickProviders := func() (out []models.Provider) {
		if g.percent(15) {
			return nil // nowhere
		}
		for _, country := range append(slices.Clone(proofCountries), smallCountry) {
			if g.percent(10) || country == smallCountry && g.percent(96) {
				continue
			}
			for want, seen := 2+g.Intn(7), map[string]bool{}; len(seen) < want; {
				p := providers[g.skewed(len(providers))]
				p.Country, p.Type = country, []string{"flatrate", "flatrate", "rent", "buy"}[g.Intn(4)]
				if key := fmt.Sprint(p.ProviderID, p.Type); !seen[key] {
					seen[key] = true
					out = append(out, p)
				}
			}
		}
		return out
	}

	d := &proofData{profiles: map[string]models.ScoringProfile{}}
	for i := range size.films {
		title := g.once("title", func() string { return g.name(1, 4) })
		m := models.Movie{
			TMDBID: int64(100 + i*7), MediaType: "movie", IMDbID: fmt.Sprintf("tt%07d", i), WikidataID: some(g, 80, fmt.Sprintf("Q%d", 1000000+i)),
			Title: title, OriginalTitle: some(g, 90, title), Tagline: some(g, 60, g.text(20, 80)), Overview: some(g, 98, g.text(150, 500)),
			ReleaseDate: g.date(), Runtime: some(g, 97, 70+g.Intn(110)), VoteAverage: float64(30+g.Intn(60)) / 10, VoteCount: int64(g.skewed(20000)),
			Popularity: popular(i), Budget: some(g, 40, int64(g.Intn(200000000))), Revenue: some(g, 40, int64(g.Intn(900000000))),
			Certification: some(g, 60, "PG-13"), TrailerYouTubeKey: some(g, 70, fmt.Sprintf("trailer%d", i)),
			PosterPath: some(g, 97, fmt.Sprintf("/poster-%d.jpg", i)), BackdropPath: some(g, 90, fmt.Sprintf("/backdrop-%d.jpg", i)),
			OriginalLanguage: []string{"en", "en", "en", "tr", "fr", "de", "ja"}[g.Intn(7)], SpokenLanguages: []string{"English", "Türkçe", "Français"}[:1+g.Intn(3)],
			Adult: g.percent(1), CinovaScore: score(i),
			Genres: pickGenres(filmGenres), Keywords: distinct(g, keywords, 3+g.Intn(8)), Themes: pickThemes(), Moods: pickMoods(),
			Cast: casts[i], Directors: directors[i], Providers: pickProviders(),
			PlotSummary: some(g, 50, g.text(2000, 6000)), CinovaSynopsis: some(g, 70, g.text(250, 500)),
		}
		if m.CinovaSynopsis != "" {
			m.CinovaEditorial = g.text(900, 1700)
		}
		if g.percent(10) {
			m.CollectionID, m.CollectionName = int64(1+g.Intn(2000)), "Collection"
		}
		for _, p := range []**float64{&m.IMDbScore, &m.RTScore, &m.MetacriticScore} {
			if g.percent(60) {
				value := float64(g.Intn(100)) // 0 is a real value
				*p = &value
			}
		}
		if i%(size.films/size.reels) == 0 {
			m.VerticalTrailerYouTubeKey = fmt.Sprintf("vertical%d", i)
		} else if g.percent(10) {
			m.VerticalTrailerYouTubeKey = "NOT_FOUND"
		}
		if g.percent(size.awarded) {
			for n := 1 + g.Intn(10); n > 0; n-- {
				a := awards[g.Intn(len(awards))]
				a.IsNomination, a.Year = g.percent(60), some(g, 95, 1950+g.Intn(77))
				if !a.IsNomination { // Wikidata is not asked for the recipient of a nomination
					a.RecipientName = some(g, 50, people[g.Intn(len(people))].Name)
				}
				if !slices.ContainsFunc(m.Awards, func(b models.Award) bool { return a.WikidataID == b.WikidataID && a.IsNomination == b.IsNomination }) {
					m.Awards = append(m.Awards, a)
				}
			}
		}
		d.movies = append(d.movies, m)
	}
	for j := range size.shows {
		i := size.films + j
		name := g.once("title", func() string { return g.name(1, 4) })
		id := int64(103 + i*7)
		if j < size.sameNumber {
			id = d.movies[j*size.films/size.sameNumber].TMDBID
		}
		s := models.TVShow{
			TMDBID: id, MediaType: "tv", WikidataID: some(g, 80, fmt.Sprintf("Q%d", 3000000+j)), Name: name, OriginalName: some(g, 90, name),
			Tagline: some(g, 40, g.text(20, 80)), Overview: some(g, 98, g.text(150, 500)), FirstAirDate: g.date(), LastAirDate: g.date(),
			NumberOfSeasons: 1 + g.Intn(12), NumberOfEpisodes: 4 + g.Intn(200), VoteAverage: float64(30+g.Intn(60)) / 10, VoteCount: int64(g.skewed(9000)),
			Popularity: popular(i), PosterPath: some(g, 97, fmt.Sprintf("/poster-%d.jpg", i)), BackdropPath: some(g, 90, fmt.Sprintf("/backdrop-%d.jpg", i)),
			OriginalLanguage: "en", Status: "Ended", CinovaScore: score(i), Genres: pickGenres(showGenres), Keywords: distinct(g, keywords, 3+g.Intn(4)),
			Themes: pickThemes(), Moods: pickMoods(), Cast: casts[i], Creators: directors[i], Providers: pickProviders(),
			TrailerYouTubeKey: some(g, 60, fmt.Sprintf("trailer%d", i)), PlotSummary: some(g, 20, g.text(2000, 6000)), CinovaSynopsis: some(g, 60, g.text(250, 500)),
		}
		for k := range s.Creators {
			s.Creators[k].Job = "" // the loader has none for a creator
		}
		if s.CinovaSynopsis != "" {
			s.CinovaEditorial = g.text(900, 1700)
		}
		d.shows = append(d.shows, s)
	}
	d.addSearchTestTitles()

	// Directors influence each other. One in five influencers is in no film, and neither is the one
	// who influenced the most
	pairs, crew := map[[2]string]bool{}, d.titles()
	for len(pairs) < size.influences {
		director, influencer := crew[g.Intn(len(crew))].directors[0].Name, "Nobody "+g.name(1, 1)
		if len(pairs) < size.influences/4 {
			influencer = "Nobody Else"
		} else if g.percent(80) {
			influencer = crew[g.skewed(len(crew))].directors[0].Name
		}
		if pair := [2]string{director, influencer}; director != influencer && !pairs[pair] {
			pairs[pair] = true
			d.influences = append(d.influences, pair)
		}
	}

	id := func() string { return uuid.Must(uuid.NewRandomFromReader(g.Rand)).String() }
	for range size.accounts {
		d.users = append(d.users, id())
	}
	for range size.sessions {
		d.sessions = append(d.sessions, id())
	}
	for i, user := range d.users {
		if i%4 == 0 {
			d.profiles[user] = models.ScoringProfile{Preset: []string{"cinephile", "arthouse", "blockbuster"}[g.Intn(3)],
				Audience: float64(g.Intn(100)) / 100, Critic: 0.25, Award: 0.2, Prestige: 0.1, Commercial: 0.05}
		}
	}
	if size.actions > 0 {
		g.addActions(d, size)
	}
	return d
}

// distinct gives n different entries, the first ones of the list more often.
func distinct[T comparable](g *generator, from []T, n int) (out []T) {
	for len(out) < n {
		if x := from[g.skewed(len(from))]; !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// crew gives every title its cast and one or two directors. Everybody is in at least one title.
func (g *generator) crew(size proofSize, people []models.Person) (casts, directors [][]models.Person) {
	all := size.films + size.shows
	casts, directors = make([][]models.Person, all), make([][]models.Person, all)
	in := func(list []models.Person, p models.Person) bool {
		return slices.ContainsFunc(list, func(o models.Person) bool { return o.TMDBID == p.TMDBID })
	}
	for i := range casts {
		casts[i] = make([]models.Person, 0, size.cast)
	}
	for _, p := range people[:size.busy] {
		for n := size.busyFilms/2 + g.Intn(size.busyFilms+1); n > 0; {
			if i := g.Intn(size.films); !in(casts[i], p) {
				n--
				if len(casts[i]) < size.cast {
					casts[i] = append(casts[i], p)
				}
			}
		}
	}
	next, order := 0, g.Perm(len(people))
	for i := range casts {
		for len(casts[i]) < size.cast {
			p := people[g.Intn(len(people))]
			if next < len(order) {
				p = people[order[next]]
				next++
			}
			if !in(casts[i], p) {
				casts[i] = append(casts[i], p)
			}
		}
		g.Shuffle(size.cast, func(a, b int) { casts[i][a], casts[i][b] = casts[i][b], casts[i][a] })
		for k := range casts[i] {
			casts[i][k].Order, casts[i][k].Role = k, g.name(1, 2)
		}
		for n := 1 + g.Intn(2); len(directors[i]) < n; {
			p := people[g.skewed(len(people)/15)]
			if g.percent(3) {
				p = casts[i][0] // directs and plays
				p.Order, p.Role = 0, ""
			}
			p.Job = "Director"
			if !in(directors[i], p) {
				directors[i] = append(directors[i], p)
			}
		}
	}
	return casts, directors
}

// addSearchTestTitles adds the titles that TestSearchTitles asks for, so that its cases can be
// asked in the large catalogue too.
func (d *proofData) addSearchTestTitles() {
	provider := func(id int64) []models.Provider {
		for _, t := range d.movies {
			for _, p := range t.Providers {
				if p.ProviderID == id {
					p.Type, p.Country = "flatrate", "US"
					return []models.Provider{p}
				}
			}
		}
		return nil
	}
	crime, scifi, both := models.Genre{ID: 80, Name: "Crime"}, models.Genre{ID: 878, Name: "Science Fiction"}, models.Genre{ID: 10765, Name: "Sci-Fi & Fantasy"}
	person := func(id int64, name, job string) models.Person { return models.Person{TMDBID: id, Name: name, Job: job} }
	d.movies = append(d.movies,
		models.Movie{TMDBID: 1000001, Title: "Heat", Overview: "A thief plans a last job.", ReleaseDate: "1995-12-15", Runtime: 170, VoteAverage: 7.9, CinovaScore: 85, Popularity: 0.1,
			Genres: []models.Genre{crime}, Cast: []models.Person{person(1158, "Al Pacino", ""), person(380, "Robert De Niro", "")}, Directors: []models.Person{person(638, "Michael Mann", "Director")},
			Providers: provider(8), Themes: []models.Theme{{Name: "Heist", Score: 1}}},
		models.Movie{TMDBID: 1000002, Title: "Ocean's Eleven", Overview: "Eleven friends rob a casino.", ReleaseDate: "2001-12-07", Runtime: 117, VoteAverage: 7.4, CinovaScore: 80, Popularity: 0.2,
			Genres: []models.Genre{crime}, Directors: []models.Person{person(1884, "Steven Soderbergh", "Director")}, Moods: []models.Mood{{Name: "Playful!", Score: 1}}},
		models.Movie{TMDBID: 1000003, Title: "Alien Resurrection", ReleaseDate: "1997-11-12", Runtime: 109, VoteAverage: 6.1, CinovaScore: 60, Popularity: 0.3,
			Genres: []models.Genre{scifi}, Directors: []models.Person{person(2419, "Jean-Pierre Jeunét", "Director")}, Providers: provider(350), Themes: []models.Theme{{Name: "Rogue AI", Score: 1}}},
		models.Movie{TMDBID: 1000004, Title: "Undated", Popularity: 0.4, Directors: []models.Person{person(2419, "Jean-Pierre Jeunét", "Director")}},
		models.Movie{TMDBID: 1000005, Title: "İstanbul Hatırası", Overview: "He trains again and again, a coming-of-age story.", ReleaseDate: "1980-01-01", CinovaScore: 10, Popularity: 0.5,
			Directors: []models.Person{person(7, "Krzysztof Kieślowski", "Director"), person(8, "İbrahim Çelikkol", "Director")}, Providers: provider(337)},
	)
	d.shows = append(d.shows, models.TVShow{TMDBID: 1000001, Name: "The Expanse", FirstAirDate: "2015-12-14", VoteAverage: 8.1, CinovaScore: 83, Popularity: 0.6,
		Genres: []models.Genre{both}, Creators: []models.Person{person(11, "Mark Fergus", "")}})
}

func (g *generator) action(ownerType, owner string, t proofTitle, kind string) userAction {
	a := userAction{ownerType: ownerType, ownerID: owner, kind: kind, mediaType: t.mediaType, tmdbID: t.id}
	if kind == "RATED" {
		a.score = []float64{1, 1, 1, -1}[g.Intn(4)]
	}
	return a
}

// fans makes what somebody with favourite themes does: rate and save 11, 9, 7, 5 and 3 films of
// five themes, so that their order is clear, and dismiss a dozen of the last one, which must not
// make it the first.
func (g *generator) fans(d *proofData) func(ownerType, owner string) []userAction {
	all, byTheme := d.titles(), map[string][]int{}
	for i, t := range all[:len(d.movies)] {
		for _, x := range t.themes {
			byTheme[x.Name] = append(byTheme[x.Name], i)
		}
	}
	names := []string{}
	for name, films := range byTheme {
		if len(films) >= 15 {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return func(ownerType, owner string) (out []userAction) {
		for !hasClearThemes(all, out) {
			out = nil
			seen := map[int]bool{}
			do := func(list []int, films int, kinds ...string) {
				for _, k := range g.Perm(len(list))[:films] {
					if !seen[list[k]] {
						seen[list[k]] = true
						out = append(out, g.action(ownerType, owner, all[list[k]], kinds[g.Intn(len(kinds))]))
					}
				}
			}
			var last []int
			for _, films := range []int{11, 9, 7, 5, 3} {
				last = byTheme[names[g.Intn(len(names))]]
				do(last, films, "RATED", "SAVED")
			}
			do(last, 15, "DISMISSED")
		}
		return out
	}
}

// addActions lets every account and session rate, save and dismiss titles, each at another
// minute.
func (g *generator) addActions(d *proofData, size proofSize) {
	all, fan := d.titles(), g.fans(d)
	kinds := []string{"RATED", "RATED", "RATED", "RATED", "SAVED", "SAVED", "SAVED", "DISMISSED", "DISMISSED"}
	ordinary := func(ownerType, owner string) (out []userAction) {
		seen := map[userAction]bool{}
		for len(out) < size.actions {
			a := g.action(ownerType, owner, all[g.Intn(len(all))], kinds[g.Intn(len(kinds))])
			key := a
			key.score = 0
			if !seen[key] {
				seen[key] = true
				out = append(out, a)
			}
		}
		return out
	}
	for i, id := range d.users {
		if i < size.fans*2/3 {
			d.actions = append(d.actions, fan("User", id)...)
		} else {
			d.actions = append(d.actions, ordinary("User", id)...)
		}
	}
	for i, id := range d.sessions {
		if i < size.fans/3 {
			d.actions = append(d.actions, fan("Session", id)...)
		} else {
			d.actions = append(d.actions, ordinary("Session", id)...)
		}
	}
	for i, minute := range g.Perm(len(d.actions)) {
		d.actions[i].at = proofToday.AddDate(0, 0, -100).Add(time.Duration(minute) * time.Minute)
	}
}

// hasClearThemes tells whether the five most frequent themes of the films that one owner rated
// or saved have different counts, and the sixth a smaller one. Cypher has no rule for equals.
func hasClearThemes(all []proofTitle, actions []userAction) bool {
	byID := make(map[int64][]models.Theme, len(actions))
	for _, a := range actions {
		if a.mediaType == "movie" {
			byID[a.tmdbID] = nil
		}
	}
	for _, t := range all {
		if _, ok := byID[t.id]; ok && t.mediaType == "movie" {
			byID[t.id] = t.themes
		}
	}
	counts := map[string]int{}
	for _, a := range actions {
		if a.mediaType == "movie" && a.kind != "DISMISSED" {
			for _, x := range byID[a.tmdbID] {
				counts[x.Name]++
			}
		}
	}
	list := []int{0}
	for _, n := range counts {
		list = append(list, n)
	}
	slices.Sort(list)
	slices.Reverse(list)
	for i := 0; i < 5; i++ {
		if i+1 >= len(list) || list[i] == list[i+1] {
			return false
		}
	}
	return true
}

// ---- The questions: every reading method with arguments from the data ----

// One interface per method, so that a repository without one of them can be asked the others.
type (
	asksMovie interface {
		GetMovie(context.Context, int) (*models.Movie, error)
	}
	asksTVShow interface {
		GetTVShow(context.Context, int) (*models.TVShow, error)
	}
	asksProviders interface {
		GetStreamingProviders(ctx context.Context, tmdbID int, mediaType, country string) ([]models.Provider, error)
	}
	asksPerson interface {
		GetPerson(context.Context, int) (*personWithFilmography, error)
	}
	asksWinners interface {
		GetAwardWinners(context.Context, string) (*models.AwardWinners, error)
	}

	asksTrending interface {
		GetTrending(context.Context, string, int) ([]models.Movie, error)
	}
	asksPopular interface {
		GetPopular(context.Context, string, int, int) ([]models.Movie, error)
	}
	asksReels interface {
		GetReels(context.Context, string, int) ([]models.Movie, error)
	}
	asksMosaic interface {
		GetDiscoverMosaic(context.Context, string, models.DiscoverFilter, int, int) ([]models.Movie, error)
	}
	asksRecommendations interface {
		GetRecommendations(context.Context, string, string, string, int) ([]models.Movie, error)
	}
	asksReleases interface {
		GetNewReleases(context.Context, string, string, string, int) ([]models.Movie, error)
	}
	asksAwarded interface {
		GetAwardedMovies(context.Context, string, int) ([]AwardedMovie, error)
	}
	asksSeeds interface {
		GetHomeSeeds(context.Context, string, int) ([]HomeSeed, error)
	}
	asksSimilar interface {
		GetSimilarMovies(context.Context, int64, string, string, int) ([]SimilarMovie, error)
	}
	asksTopNames interface {
		GetTopNames(context.Context, string, string, string, int) ([]string, error)
	}
	asksDismissed interface {
		GetDismissedIDs(context.Context, string) (map[int64]bool, error)
	}

	asksSearch interface {
		SearchTitles(context.Context, SearchFilter, string, int) ([]models.SearchResult, error)
	}
	asksCandidates interface {
		GetChatCandidates(context.Context, ChatFilters, string) ([]models.MovieSummary, error)
	}
	asksChatContext interface {
		GetUserChatContext(context.Context, string, string) (*UserChatContext, error)
	}

	asksWatchlist interface {
		GetWatchlist(context.Context, string, string) ([]models.Movie, error)
	}
	asksSaved interface {
		GetSavedMovies(context.Context, string, []string) (map[string][]models.SavedMovie, error)
	}
	asksProfile interface {
		GetScoringProfile(context.Context, string) (models.ScoringProfile, error)
	}

	// The jobs
	asksFilmsToEnrich interface {
		GetMoviesWithoutSynopsis(context.Context, time.Time, int) ([]models.Movie, error)
	}
	asksShowsToEnrich interface {
		GetTVShowsWithoutSynopsis(context.Context, time.Time, int) ([]models.TVShow, error)
	}
	asksPlots interface {
		GetMoviesWithoutPlot(context.Context, int) ([]models.Movie, error)
	}
	asksTrailers interface {
		GetMoviesWithoutVerticalTrailer(context.Context, int) ([]models.Movie, error)
	}
	asksQuality interface {
		SampleQuality(context.Context, int) (*QualityReport, error)
	}
	asksFilms interface {
		AssessEnrichedMovies(context.Context, int) (*AssessmentReport, error)
	}
	asksShows interface {
		AssessEnrichedTVShows(context.Context, int) (*AssessmentReport, error)
	}
	asksPosition interface {
		LoadPosition(context.Context, string, time.Time) (int, time.Time, error)
	}
)

// hostile texts would change a query if they were part of it. PostgreSQL refuses the last one.
var hostile = []string{`') OR true OR ('`, `x' OR 1=1 //`, `"}) MATCH (x) DETACH DELETE x //`, "`$title`", `\' OR true //`, `%`, `_`, "\x00"}

// searchTestCases are the filters of TestSearchTitles.
var searchTestCases = []SearchFilter{
	{Title: "HEA"}, {Title: "ocean's"}, {Title: "Ocean’s"}, {Title: "\u0301"}, {People: []string{"Al Pacino", "\u0301"}},
	{Providers: []string{"+"}}, {Topics: []string{"-"}}, {Title: "expanse"}, {Topics: []string{"heist", "casino"}}, {Topics: []string{"Playful"}},
	{Genres: [][]string{{"science fiction", "sci-fi"}}}, {Genres: [][]string{{"crime"}, {"sci-fi"}}}, {MediaType: "tv"},
	{People: []string{"Al Pacino", "de niro"}}, {Topics: []string{"ai"}}, {Topics: []string{"rain", "job", "frien"}}, {Topics: []string{"coming of age"}},
	{Topics: []string{".*", "h.ist", "(", "\\E.*"}}, {Title: "İSTANBUL HATI"}, {Title: "istanbul hatirasi"},
	{People: []string{"Krzysztof Kieślowski", "ibrahim celikkol"}}, {Providers: []string{"Apple TV+"}}, {Providers: []string{"Disney+"}},
	{People: []string{"Jéunet"}}, {Providers: []string{"netflix"}}, {MinYear: 1996, MaxYear: 2001}, {MaxYear: 1995}, {MinRating: 7.5}, {MaxRuntime: 110}, {},
}

// sampled gives n different entries of a list, or all of them.
func sampled[T any](rnd *rand.Rand, list []T, n int) []T {
	out := slices.Clone(list)
	rnd.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out[:min(n, len(out))]
}

func mapped[A, B any](list []A, f func(A) B) []B {
	out := []B{}
	for _, a := range list {
		out = append(out, f(a))
	}
	return out
}

func repeated[A any](n int, next func(i int) A) []A {
	out := []A{}
	for i := range n {
		out = append(out, next(i))
	}
	return out
}

// asker makes arguments from the data.
type asker struct {
	*rand.Rand
	d            *proofData
	n            int     // titles, owners, awards and so on; all of them if there are fewer
	best         []int64 // the films with the highest scores
	films, shows []proofTitle
	film         map[int64]*models.Movie
	show         map[int64]*models.TVShow
}

func newAsker(d *proofData, n int) *asker {
	a := &asker{Rand: rand.New(rand.NewSource(3)), d: d, n: n, film: map[int64]*models.Movie{}, show: map[int64]*models.TVShow{}}
	all := d.titles()
	a.films, a.shows = all[:len(d.movies)], all[len(d.movies):]
	for i := range d.movies {
		a.film[d.movies[i].TMDBID] = &d.movies[i]
	}
	for i := range d.shows {
		a.show[d.shows[i].TMDBID] = &d.shows[i]
	}
	best := slices.Clone(a.films)
	slices.SortFunc(best, func(x, y proofTitle) int { return cmp.Compare(y.score, x.score) })
	a.best = mapped(best[:40], func(t proofTitle) int64 { return t.id })
	return a
}

func (a *asker) country() string { return proofCountries[a.Intn(len(proofCountries))] }

// written gives a name as somebody else would write it.
func (a *asker) written(s string) string {
	return []string{s, strings.ToUpper(s), strings.ToLower(s)}[a.Intn(3)]
}

// part gives up to nine letters of a text.
func (a *asker) part(s string) string {
	runes := []rune(s)
	from := a.Intn(len(runes))
	return string(runes[from:min(len(runes), from+3+a.Intn(7))])
}

func inCountry(providers []models.Provider, country string) (out []models.Provider) {
	for _, p := range providers {
		if p.Country == country {
			out = append(out, p)
		}
	}
	return out
}

func one[T any](a *asker, list []T) T { return list[a.Intn(len(list))] }

// search describes a title that exists, with one to three of the things it has.
func (a *asker) search(t proofTitle, country string) (f SearchFilter) {
	for range 1 + a.Intn(3) {
		switch kind := a.Intn(10); {
		case kind == 0:
			f.MediaType = t.mediaType
		case kind == 1:
			f.Title = a.written(a.part(t.title))
		case kind == 2 && len(t.genres) > 0:
			f.Genres = append(f.Genres, []string{one(a, t.genres).Name, "no such genre"})
		case kind == 3 && len(t.themes) > 0:
			f.Topics = []string{a.written(one(a, t.themes).Name)}
		case kind == 4 && len(t.moods) > 0:
			f.Topics = []string{a.written(one(a, t.moods).Name), "no such topic"}
		case kind == 5 && t.overview != "":
			words := strings.Fields(t.overview)
			from := a.Intn(len(words))
			f.Topics = []string{strings.Trim(strings.Join(words[from:min(len(words), from+1+a.Intn(2))], " "), ".,")}
		case kind == 6:
			f.People = append(f.People, a.written(fold(one(a, slices.Concat(t.cast, t.directors)).Name)))
		case kind == 7 && len(inCountry(t.providers, country)) > 0:
			f.Providers = []string{one(a, inCountry(t.providers, country)).ProviderName}
		case kind == 8 && len(t.released) > 4:
			year := 0
			fmt.Sscan(t.released[:4], &year)
			f.MinYear, f.MaxYear = year-a.Intn(5), year+a.Intn(5)
		case kind == 9:
			f.MinRating = t.rating
			if t.runtime > 0 {
				f.MaxRuntime = t.runtime + a.Intn(10)
			}
		}
	}
	return f
}

// chat describes a film that exists, as the model does it.
func (a *asker) chat(t proofTitle, country string) (f ChatFilters) {
	f.MinScore = t.score * a.Float64()
	for range 1 + a.Intn(3) {
		switch kind := a.Intn(10); {
		case kind == 0 && len(t.genres) > 0:
			f.Genres = []string{one(a, t.genres).Name, "Western"}
		case kind == 1 && len(t.themes) > 0:
			f.Themes = []string{a.written(a.part(one(a, t.themes).Name))}
		case kind == 2 && len(t.moods) > 0:
			f.Moods = []string{a.written(one(a, t.moods).Name)}
		case kind == 3 && len(inCountry(t.providers, country)) > 0:
			f.Providers = []string{one(a, inCountry(t.providers, country)).ProviderName}
		case kind == 4 && len(t.directors) > 0:
			f.Directors = []string{a.written(fold(one(a, t.directors).Name))}
		case kind == 5 && len(t.cast) > 0:
			_, surname, _ := strings.Cut(one(a, t.cast).Name, " ")
			f.Actors = []string{surname, "nobody at all"}
		case kind == 6:
			f.Language = strings.ToUpper(a.film[t.id].OriginalLanguage)
		case kind == 7:
			f.MaxYear = 2030
			fmt.Sscan(t.released[:min(4, len(t.released))], &f.MaxYear)
			f.MaxRuntime = t.runtime
		case kind == 8 && len(t.released) > 4:
			fmt.Sscan(t.released[:4], &f.MinYear)
			f.MinYear -= a.Intn(3)
		case kind == 9:
			f.ExcludeIDs = slices.DeleteFunc(sampled(a.Rand, a.best, 20), func(id int64) bool { return id == t.id })
		}
	}
	return f
}

type proofOwner struct{ kind, id string } // kind is "User" or "Session"

// readingMethods asks for n titles, owners, awards and so on, and for some that find nothing.
func readingMethods(d *proofData, n int) []proofMethod {
	a := newAsker(d, n)
	all := slices.Concat(a.films, a.shows)
	number := func(t proofTitle) int { return int(t.id) }

	// Numbers of nothing, and of the other kind of title
	noFilm, noShow := []int{-1, 0, 1, 2, 99999999}, []int{-1, 0, 1, 2, 99999999}
	for i := 0; i < len(a.shows) && len(noFilm) < 10; i++ {
		if id := a.shows[len(a.shows)-1-i].id; a.film[id] == nil {
			noFilm = append(noFilm, int(id))
		}
	}
	for i := 0; i < len(a.films) && len(noShow) < 10; i++ {
		if id := a.films[i].id; a.show[id] == nil {
			noShow = append(noShow, int(id))
		}
	}

	type providersOf struct {
		MediaType string
		ID        int
		Country   string
	}
	streams := mapped(slices.Concat(sampled(a.Rand, a.films, n-n/3), sampled(a.Rand, a.shows, n/3)),
		func(t proofTitle) providersOf { return providersOf{t.mediaType, int(t.id), a.country()} })
	noStreams := slices.Concat(mapped(noFilm, func(id int) providersOf { return providersOf{"movie", id, "US"} }),
		mapped(noShow, func(id int) providersOf { return providersOf{"tv", id, "US"} }),
		[]providersOf{{"movie", int(a.films[0].id), "XX"}, {"movie", int(a.films[0].id), "\x00"}, {"tv", int(a.shows[0].id), "XX"}})

	type page struct {
		Country       string
		Limit, Offset int
	}
	pages := func(count int) []page {
		return repeated(count, func(int) page { return page{Country: a.country(), Limit: 1 + a.Intn(50)} })
	}
	noPages := mapped(append([]string{"XX", "us"}, hostile...), func(s string) page { return page{Country: s, Limit: 20} })
	popular := mapped(pages(n), func(p page) page { p.Offset = a.Intn(len(a.films) / 2); return p })
	noPopular := append(slices.Clone(noPages), page{"US", 20, len(a.films)})
	awarded := pages(min(n, 60))

	type mosaic struct {
		Country string
		models.DiscoverFilter
		Limit, Offset int
	}
	mosaics, noMosaics := []mosaic{}, []mosaic{{"XX", models.DiscoverFilter{Genre: "Drama"}, 20, 0}, {"US", models.DiscoverFilter{Genre: "Dram"}, 20, 0}}
	for len(mosaics) < n {
		t, country := one(a, a.films), a.country()
		providers := inCountry(t.providers, country)
		if t.score <= 50 || len(providers) == 0 || len(t.themes) == 0 || len(t.moods) == 0 || a.film[t.id].PosterPath == "" {
			continue
		}
		m, parts := mosaic{Country: country, Limit: 20}, 1+a.Intn(15)
		if parts&1 != 0 {
			m.Genre = a.written(one(a, t.genres).Name)
		}
		if parts&2 != 0 {
			m.Theme = a.written(one(a, t.themes).Name)
		}
		if parts&4 != 0 {
			m.Mood = a.written(one(a, t.moods).Name)
		}
		if parts&8 != 0 {
			m.Provider = a.written(one(a, providers).ProviderName)
		}
		if parts == 1 {
			m.Offset = 20 * a.Intn(3)
		}
		mosaics = append(mosaics, m)
	}
	for _, s := range hostile {
		noMosaics = append(noMosaics, mosaic{"US", models.DiscoverFilter{Genre: s}, 20, 0}, mosaic{"US", models.DiscoverFilter{Theme: s, Provider: s}, 20, 0})
	}
	const everything = 1000000 // a limit above the number of films, because the order is random
	allReels := mapped(proofCountries, func(country string) page { return page{country, everything, 0} })
	timedPages := func(limit int) []page {
		return repeated(timedCalls, func(int) page { return page{a.country(), limit, 0} })
	}

	// Who did something and who did not
	owners, saved, liked, idle := []proofOwner{}, []proofOwner{}, []proofOwner{}, []proofOwner{{"User", "nobody"}, {"Session", "nobody"}, {"User", ""}}
	for _, id := range d.users {
		owners = append(owners, proofOwner{"User", id})
	}
	for _, id := range d.sessions {
		owners = append(owners, proofOwner{"Session", id})
	}
	actions := map[proofOwner][]userAction{}
	for _, x := range d.actions {
		actions[proofOwner{x.ownerType, x.ownerID}] = append(actions[proofOwner{x.ownerType, x.ownerID}], x)
	}
	for _, o := range owners {
		if slices.ContainsFunc(actions[o], func(x userAction) bool { return x.kind == "SAVED" }) {
			saved = append(saved, o)
		}
		if slices.ContainsFunc(actions[o], func(x userAction) bool { return x.kind == "RATED" && x.score == 1 && x.mediaType == "movie" }) {
			liked = append(liked, o)
		}
		if len(actions[o]) == 0 && len(idle) < 12 {
			idle = append(idle, o)
		}
	}
	accounts := func(list []proofOwner) (out []string) {
		for _, o := range list {
			if o.kind == "User" {
				out = append(out, o.id)
			}
		}
		return out
	}

	type recommendation struct {
		Owner   proofOwner
		Country string
		Limit   int
	}
	recommend := func(o proofOwner) recommendation { return recommendation{o, a.country(), 20} }
	toRecommend := mapped(sampled(a.Rand, liked, n), recommend)
	for _, x := range toRecommend[:len(toRecommend)/5] { // more than the 300 titles have, so that the lowest score shows
		x.Limit = 500
		toRecommend = append(toRecommend, x)
	}
	type releases struct {
		Country, Since, Until string
		Limit                 int
	}
	day := func(daysAgo int) string { return proofToday.AddDate(0, 0, -daysAgo).Format(time.DateOnly) }
	type userLimit struct {
		User  string
		Limit int
	}
	type similar struct {
		Seed          int64
		User, Country string
		Limit         int
	}
	seeds := mapped(sampled(a.Rand, a.films[:len(a.films)-5], n), func(t proofTitle) similar {
		return similar{t.id, []string{"", one(a, d.users)}[a.Intn(2)], a.country(), 20}
	})
	for _, x := range seeds[:len(seeds)/10] { // long lists, so that undated films are among the others
		x.Limit = 500
		seeds = append(seeds, x)
	}
	type topNames struct {
		Dimension, User, Country string
		Limit                    int
	}
	dimensions := []string{"provider", "theme", "mood"}
	names := repeated(n, func(i int) topNames {
		return topNames{dimensions[i%3], []string{"", one(a, accounts(liked))}[a.Intn(2)], a.country(), 1 + a.Intn(10)}
	})
	noNames := mapped(dimensions, func(s string) topNames { return topNames{s, "nobody", "US", 5} })
	noNames = append(noNames, topNames{"provider", "", "XX", 5}, topNames{"theme", "", "XX", 5}, topNames{"mood", "", "\x00", 5})

	type search struct {
		SearchFilter
		Country string
	}
	searches := repeated(n, func(int) search { country := a.country(); return search{a.search(one(a, all), country), country} })
	others := mapped(searchTestCases, func(f SearchFilter) search { return search{f, "US"} })
	others = append(others, search{SearchFilter{MaxYear: 1950}, "US"}, search{SearchFilter{MaxYear: 1950, MediaType: "movie"}, "TR"}) // few titles, so an undated one would be there
	for _, s := range hostile {
		for _, f := range []SearchFilter{{Title: s}, {Topics: []string{s}}, {People: []string{s}}, {Providers: []string{s}}, {Genres: [][]string{{s}}}} {
			others = append(others, search{f, "US"})
		}
	}
	type candidates struct {
		ChatFilters
		Country string
	}
	chats := repeated(n, func(int) candidates {
		country := a.country()
		return candidates{a.chat(one(a, a.films), country), country}
	})
	otherChats := []candidates{{ChatFilters{MinScore: 60}, "US"}, {ChatFilters{Providers: []string{"Disney+"}}, "US"}, {ChatFilters{Providers: []string{"+"}}, "US"},
		{ChatFilters{Genres: []string{"drama"}}, "US"}, {ChatFilters{MaxYear: 1950}, "US"}, {ChatFilters{MinYear: 2015}, "US"},
		{ChatFilters{MinYear: 1990, MaxYear: 1999}, "US"}, {ChatFilters{MinYear: 2000, Genres: []string{"Drama"}}, "US"}, {ChatFilters{ExcludeIDs: a.best}, "US"}}
	for _, s := range hostile {
		otherChats = append(otherChats, candidates{ChatFilters{Genres: []string{s}, Language: s}, "US"}, candidates{ChatFilters{Themes: []string{s}}, "US"},
			candidates{ChatFilters{Moods: []string{s}}, "US"}, candidates{ChatFilters{Directors: []string{s}}, "US"}, candidates{ChatFilters{Actors: []string{s}}, "US"})
	}

	// The favourite themes have an order only when their counts differ
	type chatContext struct {
		Owner  proofOwner
		Themes bool
	}
	ordered, unordered := []chatContext{}, []chatContext{}
	for _, o := range sampled(a.Rand, owners, len(owners)) {
		if len(actions[o]) == 0 {
			continue
		}
		if len(ordered) < n && hasClearThemes(a.films, actions[o]) {
			ordered = append(ordered, chatContext{o, true})
		} else if len(unordered) < n {
			unordered = append(unordered, chatContext{o, false})
		}
	}

	awards, people := map[string]bool{}, map[int]bool{}
	for _, m := range d.movies {
		for _, x := range m.Awards {
			awards[x.WikidataID] = true
		}
	}
	cast, directors, busy := []int{}, []int{}, []int{}
	for _, t := range a.films {
		for _, p := range t.cast {
			if id := int(p.TMDBID); !people[id] {
				people[id] = true
				cast = append(cast, id)
			}
		}
		directors = append(directors, int(t.directors[0].TMDBID))
	}
	for id := 10000; id < 10000+3*200 && people[id]; id += 3 { // the first ones are in many films
		busy = append(busy, id)
	}
	persons := slices.Concat(sampled(a.Rand, busy, n/5), sampled(a.Rand, cast, n/2), sampled(a.Rand, directors, n-n/5-n/2))

	type savedBy struct {
		Kind string
		IDs  []string
	}
	lists := repeated(n, func(i int) savedBy {
		kind := []string{"User", "Session"}[i%2]
		ids := map[string][]string{"User": d.users, "Session": d.sessions}[kind]
		return savedBy{kind, append(sampled(a.Rand, ids, 5+a.Intn(40)), "nobody")}
	})
	withProfile := []string{}
	for _, id := range d.users {
		if d.profiles[id].Preset != "" {
			withProfile = append(withProfile, id)
		}
	}

	show := proofOf("GetTVShow", 100, mapped(sampled(a.Rand, a.shows, n), number), noShow,
		func(ctx context.Context, r asksTVShow, id int) (any, error) { return r.GetTVShow(ctx, id) })
	show.expected = func(answer any) any {
		m := answer.(map[string]any)
		s := a.show[int64(m["tmdb_id"].(float64))]
		return withFields(m, map[string]any{"creators": s.Creators, "keywords": s.Keywords})
	}
	person := proofOf("GetPerson", 100, persons, []int{-1, 0, 1, 2, 3, 99999999},
		func(ctx context.Context, r asksPerson, id int) (any, error) { return r.GetPerson(ctx, id) })
	person.expected = func(answer any) any {
		list := answer.(map[string]any)["filmography"].([]any)
		released := func(entry any) string { return a.film[int64(entry.(map[string]any)["tmdb_id"].(float64))].ReleaseDate }
		for _, x := range list {
			if date := released(x); date != "" {
				x.(map[string]any)["year"] = date[:4]
			}
		}
		slices.SortFunc(list, func(x, y any) int {
			one, other := x.(map[string]any), y.(map[string]any)
			return cmp.Or(cmp.Compare(released(y), released(x)), compareFields(one["tmdb_id"], other["tmdb_id"]), compareFields(one["role"], other["role"]))
		})
		return answer
	}
	reels := proofOf("GetReels", 100, allReels, nil, func(ctx context.Context, r asksReels, p page) (any, error) {
		return r.GetReels(ctx, p.Country, p.Limit)
	}).inOrder()
	reels.timed = proofCalls(timedPages(30), func(ctx context.Context, r asksReels, p page) (any, error) {
		return r.GetReels(ctx, p.Country, p.Limit)
	})
	unfiltered := func(ctx context.Context, r asksMosaic, p page) (any, error) {
		return r.GetDiscoverMosaic(ctx, p.Country, models.DiscoverFilter{}, p.Limit, p.Offset)
	}
	allFilms := proofOf("GetDiscoverMosaic without a filter", 100, []page{{smallCountry, everything, 0}}, []page{{"XX", 20, 0}}, unfiltered).inOrder()
	allFilms.timed = proofCalls(timedPages(20), unfiltered)
	savedMovies := proofOf("GetSavedMovies", 90, lists, []savedBy{{"User", []string{"nobody"}}, {"Session", []string{}}, {"User", nil}},
		func(ctx context.Context, r asksSaved, s savedBy) (any, error) {
			return r.GetSavedMovies(ctx, s.Kind, s.IDs)
		}).inOrder()

	return []proofMethod{
		proofOf("GetMovie", 100, mapped(sampled(a.Rand, a.films, n), number), noFilm,
			func(ctx context.Context, r asksMovie, id int) (any, error) { return r.GetMovie(ctx, id) }),
		show,
		proofOf("GetStreamingProviders", 60, streams, noStreams,
			func(ctx context.Context, r asksProviders, s providersOf) (any, error) {
				return r.GetStreamingProviders(ctx, s.ID, s.MediaType, s.Country)
			}),
		person,
		proofOf("GetAwardWinners", 100, sampled(a.Rand, sortedKeys(awards), n), append([]string{"Q0", "", "award"}, hostile...),
			func(ctx context.Context, r asksWinners, id string) (any, error) { return r.GetAwardWinners(ctx, id) }),
		proofOf("GetTrending", 100, pages(n), noPages, func(ctx context.Context, r asksTrending, p page) (any, error) {
			return r.GetTrending(ctx, p.Country, p.Limit)
		}).
			inOrder("-cinova_score", "-popularity", "tmdb_id"),
		proofOf("GetPopular", 100, popular, noPopular, func(ctx context.Context, r asksPopular, p page) (any, error) {
			return r.GetPopular(ctx, p.Country, p.Limit, p.Offset)
		}).inOrder("-popularity", "-cinova_score", "tmdb_id"),
		reels,
		allFilms,
		proofOf("GetDiscoverMosaic with a filter", 80, mosaics, noMosaics, func(ctx context.Context, r asksMosaic, m mosaic) (any, error) {
			return r.GetDiscoverMosaic(ctx, m.Country, m.DiscoverFilter, m.Limit, m.Offset)
		}),
		proofOf("GetRecommendations", 90, toRecommend, mapped(idle, recommend),
			func(ctx context.Context, r asksRecommendations, x recommendation) (any, error) {
				return r.GetRecommendations(ctx, x.Owner.id, x.Owner.kind, x.Country, x.Limit)
			}).inOrder("-cinova_score", "-popularity", "tmdb_id"),
		proofOf("GetNewReleases", 90, repeated(n, func(int) releases {
			until := a.Intn(100)
			return releases{a.country(), day(until + 90), day(until), 20}
		}), []releases{{"US", day(0), day(90), 20}, {"US", "2050-01-01", "2060-01-01", 20}, {"US", "", "", 20}, {"XX", day(90), day(0), 20}},
			func(ctx context.Context, r asksReleases, x releases) (any, error) {
				return r.GetNewReleases(ctx, x.Country, x.Since, x.Until, x.Limit)
			}),
		proofOf("GetAwardedMovies", 100, awarded, noPages[:3], func(ctx context.Context, r asksAwarded, p page) (any, error) {
			return r.GetAwardedMovies(ctx, p.Country, p.Limit)
		}),
		proofOf("GetHomeSeeds", 100, mapped(sampled(a.Rand, accounts(liked), n), func(id string) userLimit { return userLimit{id, 1 + a.Intn(10)} }),
			mapped(accounts(idle), func(id string) userLimit { return userLimit{id, 2} }),
			func(ctx context.Context, r asksSeeds, x userLimit) (any, error) {
				return r.GetHomeSeeds(ctx, x.User, x.Limit)
			}),
		proofOf("GetSimilarMovies", 100, seeds, mapped(noFilm, func(id int) similar { return similar{int64(id), "", "US", 20} }),
			func(ctx context.Context, r asksSimilar, x similar) (any, error) {
				return r.GetSimilarMovies(ctx, x.Seed, x.User, x.Country, x.Limit)
			}),
		proofOf("GetTopNames", 90, names, noNames, func(ctx context.Context, r asksTopNames, x topNames) (any, error) {
			return r.GetTopNames(ctx, x.Dimension, x.User, x.Country, x.Limit)
		}),
		proofOf("GetDismissedIDs", 80, sampled(a.Rand, accounts(liked), n), accounts(idle),
			func(ctx context.Context, r asksDismissed, id string) (any, error) { return r.GetDismissedIDs(ctx, id) }),
		proofOf("SearchTitles", 95, searches, others, func(ctx context.Context, r asksSearch, x search) (any, error) {
			return r.SearchTitles(ctx, x.SearchFilter, x.Country, 20)
		}),
		proofOf("GetChatCandidates", 95, chats, otherChats, func(ctx context.Context, r asksCandidates, x candidates) (any, error) {
			return r.GetChatCandidates(ctx, x.ChatFilters, x.Country)
		}).inOrder("-cinova_score"),
		proofOf("GetUserChatContext", 90, slices.Concat(ordered, unordered), []chatContext{{idle[0], true}, {idle[1], true}}, func(ctx context.Context, r asksChatContext, x chatContext) (any, error) {
			found, err := r.GetUserChatContext(ctx, x.Owner.id, x.Owner.kind)
			if err == nil && !x.Themes {
				found.TopThemes = nil
			}
			return found, err
		}),
		proofOf("GetWatchlist", 100, sampled(a.Rand, saved, n), idle, func(ctx context.Context, r asksWatchlist, o proofOwner) (any, error) {
			return r.GetWatchlist(ctx, o.id, o.kind)
		}),
		savedMovies,
		proofOf("GetScoringProfile", 100, sampled(a.Rand, withProfile, n), append(sampled(a.Rand, d.users, 20), "nobody"),
			func(ctx context.Context, r asksProfile, id string) (any, error) { return r.GetScoringProfile(ctx, id) }),
	}
}

// jobMethods ask what the jobs ask.
func jobMethods(d *proofData) []proofMethod {
	a := newAsker(d, 0)
	type batch struct {
		TriedBefore time.Time
		Limit       int
	}
	batches := []batch{{time.Time{}, 5}, {time.Time{}, 1000}, {proofToday, 1000}, {proofToday.Add(time.Hour), 1000}, {proofToday.Add(2 * time.Hour), 7}}
	// The prompt gets the keywords now
	withKeywords := func(answer any) any {
		for _, x := range answer.([]any) {
			m := x.(map[string]any)
			id := int64(m["tmdb_id"].(float64))
			if m["media_type"] == "tv" {
				withFields(m, map[string]any{"keywords": a.show[id].Keywords})
			} else {
				withFields(m, map[string]any{"keywords": a.film[id].Keywords})
			}
		}
		return answer
	}
	films := proofOf("GetMoviesWithoutSynopsis", 60, batches, nil, func(ctx context.Context, r asksFilmsToEnrich, b batch) (any, error) {
		return r.GetMoviesWithoutSynopsis(ctx, b.TriedBefore, b.Limit)
	})
	shows := proofOf("GetTVShowsWithoutSynopsis", 60, batches, nil, func(ctx context.Context, r asksShowsToEnrich, b batch) (any, error) {
		return r.GetTVShowsWithoutSynopsis(ctx, b.TriedBefore, b.Limit)
	})
	films.expected, shows.expected = withKeywords, withKeywords
	type position struct {
		Load  string
		Since time.Time
	}
	return []proofMethod{
		films, shows,
		proofOf("GetMoviesWithoutPlot", 100, []int{5, 1000}, nil, func(ctx context.Context, r asksPlots, n int) (any, error) { return r.GetMoviesWithoutPlot(ctx, n) }),
		proofOf("GetMoviesWithoutVerticalTrailer", 100, []int{5, 1000}, nil, func(ctx context.Context, r asksTrailers, n int) (any, error) {
			return r.GetMoviesWithoutVerticalTrailer(ctx, n)
		}),
		proofOf("SampleQuality", 100, []int{10, 1000}, nil, func(ctx context.Context, r asksQuality, n int) (any, error) { return r.SampleQuality(ctx, n) }),
		proofOf("AssessEnrichedMovies", 100, []int{1000}, nil, func(ctx context.Context, r asksFilms, n int) (any, error) { return r.AssessEnrichedMovies(ctx, n) }),
		proofOf("AssessEnrichedTVShows", 100, []int{1000}, nil, func(ctx context.Context, r asksShows, n int) (any, error) { return r.AssessEnrichedTVShows(ctx, n) }),
		proofOf("LoadPosition", 100, []position{{"movie", proofToday}, {"movie", proofToday.Add(time.Hour)}, {"tv", proofToday}, {"other", proofToday}}, nil,
			func(ctx context.Context, r asksPosition, x position) (any, error) {
				id, at, err := r.LoadPosition(ctx, x.Load, x.Since)
				return map[string]any{"id": id, "at": at}, err
			}),
	}
}

// userMethods are what people do. Only their times are taken here; what they do is compared in
// the part "writing".
func userMethods(d *proofData) []proofMethod {
	const calls = 3*timedCalls + 10 // no session can be merged twice: three rounds and the warming
	a := newAsker(d, 0)
	all := slices.Concat(a.films, a.shows)
	type action struct {
		User  string
		Title userAction
	}
	random := func(int) action {
		t := one(a, all)
		return action{one(a, d.users), userAction{mediaType: t.mediaType, tmdbID: t.id}}
	}
	saves := []action{}
	for _, x := range d.actions {
		if x.kind == "SAVED" && x.ownerType == "User" && len(saves) < calls {
			saves = append(saves, action{x.ownerID, x})
		}
	}
	type merge struct {
		User     string
		Sessions []string
	}
	merges := repeated(calls, func(i int) merge { return merge{d.users[500+i], d.sessions[3*i : 3*i+3]} })
	return []proofMethod{
		timedOnly("RateTitle", repeated(calls, random), func(ctx context.Context, r interface {
			RateTitle(context.Context, string, string, int, string, float64) error
		}, x action) error {
			return r.RateTitle(ctx, x.User, "User", int(x.Title.tmdbID), x.Title.mediaType, 1)
		}),
		timedOnly("SaveTitle", repeated(calls, random), func(ctx context.Context, r interface {
			SaveTitle(context.Context, string, string, int, string) error
		}, x action) error {
			return r.SaveTitle(ctx, x.User, "User", int(x.Title.tmdbID), x.Title.mediaType)
		}),
		timedOnly("UnsaveTitle", saves, func(ctx context.Context, r interface {
			UnsaveTitle(context.Context, string, string, int, string) error
		}, x action) error {
			return r.UnsaveTitle(ctx, x.User, "User", int(x.Title.tmdbID), x.Title.mediaType)
		}),
		timedOnly("DismissTitle", repeated(calls, random), func(ctx context.Context, r interface {
			DismissTitle(context.Context, string, string, int, string) error
		}, x action) error {
			return r.DismissTitle(ctx, x.User, "User", int(x.Title.tmdbID), x.Title.mediaType)
		}),
		timedOnly("UpsertScoringProfile", sampled(a.Rand, d.users, calls), func(ctx context.Context, r interface {
			UpsertScoringProfile(context.Context, string, models.ScoringProfile) error
		}, id string) error {
			return r.UpsertScoringProfile(ctx, id, models.ScoringProfile{Preset: "arthouse", Audience: 1})
		}),
		timedOnly("merge three sessions into an account", merges, func(ctx context.Context, r interface {
			MergeSessionsToUser(context.Context, []string, string) error
		}, x merge) error {
			return r.MergeSessionsToUser(ctx, x.Sessions, x.User)
		}),
		timedOnly("delete an account with its sessions", merges, func(ctx context.Context, r interface {
			DeleteOwners(context.Context, []string) error
		}, x merge) error {
			return r.DeleteOwners(ctx, append([]string{x.User}, x.Sessions...))
		}),
	}
}

func timedOnly[R, A any](name string, args []A, do func(ctx context.Context, r R, a A) error) proofMethod {
	m := proofOf(name, 0, args, nil, func(ctx context.Context, r R, a A) (any, error) { return nil, do(ctx, r, a) })
	m.timed, m.calls = m.calls, nil
	return m
}

// withFields sets fields of an answer as a client reads them. Empty ones are left out there.
func withFields(m map[string]any, fields map[string]any) map[string]any {
	for key, value := range fields {
		if v := plain(value); !isEmpty(v) {
			m[key] = v
		}
	}
	return m
}

func sortedKeys(m map[string]bool) []string {
	out := []string{}
	for key := range m {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}
