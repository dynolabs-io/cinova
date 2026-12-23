package main

import (
	"context"
	"fmt"
	"os"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func f(v float64) *float64 { return &v }

func main() {
	ctx := context.Background()
	d, err := graph.NewDriver(os.Getenv("NEO4J_URI"), "neo4j", os.Getenv("NEO4J_PASSWORD"))
	check(err)
	check(d.EnsureSchema(ctx))
	r := graph.NewMovieRepository(d)
	nf := models.Provider{ProviderID: 8, ProviderName: "Netflix", LogoPath: "/pbpMk2JmcoNnQwx5JGpXngfoWtp.jpg", Type: "flatrate", Country: "US"}
	pv := models.Provider{ProviderID: 9, ProviderName: "Amazon Prime Video", LogoPath: "/emthp39XA2YScoYL1p0sdbAH2WA.jpg", Type: "flatrate", Country: "US"}
	hu := models.Provider{ProviderID: 15, ProviderName: "Hulu", LogoPath: "/zxrVdFjIjLqkfnwyghnfywTn3Lh.jpg", Type: "flatrate", Country: "US"}
	sf, cr, dr, ac := models.Genre{ID: 878, Name: "Science Fiction"}, models.Genre{ID: 80, Name: "Crime"}, models.Genre{ID: 18, Name: "Drama"}, models.Genre{ID: 28, Name: "Action"}
	type film struct {
		id                        int64
		title, date, poster, back string
		score                     float64
		genre                     []models.Genre
		prov                      []models.Provider
		themes                    []string
		mood, trailer             string
	}
	films := []film{
		{949, "Heat", "1995-12-15", "/umSVjVdbVwtx5ryCA2QXL44Durm.jpg", "", 85, []models.Genre{cr, ac}, []models.Provider{nf, hu}, []string{"heist", "obsession"}, "tense", "0xbBLJ1WGwQ"},
		{27205, "Inception", "2010-07-15", "/oYuLEt3zVCKq57qu2F8dT7NIa6f.jpg", "/s3TBrRGB1iav7gFOCNx3H31MoES.jpg", 88, []models.Genre{sf, ac}, []models.Provider{nf}, []string{"heist", "dreams"}, "mind-bending", "YoHD9XEInc0"},
		{155, "The Dark Knight", "2008-07-16", "/qJ2tW6WMUDux911r6m7haRef0WH.jpg", "", 90, []models.Genre{cr, ac}, []models.Provider{pv}, []string{"justice", "obsession"}, "dark", "EXeTwQWrcwY"},
		{157336, "Interstellar", "2014-11-05", "/gEU2QniE6E77NI6lCU6MxlNBvIx.jpg", "/xJHokMbljvjADYdit5fK5VQsXEG.jpg", 87, []models.Genre{sf, dr}, []models.Provider{nf, pv}, []string{"family", "survival"}, "epic", "zSWdZVtXT7E"},
		{550, "Fight Club", "1999-10-15", "/pB8BM7pdSp6B6Ih7QZ4DrQ3PmJK.jpg", "", 86, []models.Genre{dr}, []models.Provider{hu}, []string{"identity", "obsession"}, "dark", "qtRKdVHc-cE"},
		{278, "The Shawshank Redemption", "1994-09-23", "/q6y0Go1tsGEsmtFryDOJo3dEmqu.jpg", "", 92, []models.Genre{dr, cr}, []models.Provider{nf}, []string{"hope", "friendship"}, "uplifting", "PLl99DlL6b4"},
		{238, "The Godfather", "1972-03-14", "/3bhkrj58Vtu7enYsRolD1fZdja1.jpg", "", 93, []models.Genre{cr, dr}, []models.Provider{pv}, []string{"family", "power"}, "dark", "UaVTIH8mujA"},
		{693134, "Dune: Part Two", "2026-11-27", "/1pdfLvkbY9ohJlCjQH2CZjjYVvJ.jpg", "/xOMo8BRK7PfcJv9JCnx7s5hj0PX.jpg", 86, []models.Genre{sf, ac}, []models.Provider{hu}, []string{"power", "survival"}, "epic", "Way9Dexny3w"},
		{872585, "Oppenheimer", "2026-12-04", "/8Gxv8gSFCU0XGDykEGv7zR1n2ua.jpg", "/fm6KqXpk3M2HVveHwCrBSSBaO0V.jpg", 88, []models.Genre{dr}, []models.Provider{pv}, []string{"power", "guilt"}, "tense", "uYPbbksJxIg"},
		{496243, "Parasite", "2019-05-30", "/7IiTTgloJzvGI1TAYymCfbfl3vT.jpg", "/TU9NIjwzjoKPwQHoHshkFcQUCG.jpg", 89, []models.Genre{dr, cr}, []models.Provider{hu, nf}, []string{"family", "class"}, "tense", "5xH0HfJHsaY"},
	}
	for i, x := range films {
		m := models.Movie{TMDBID: x.id, Title: x.title, ReleaseDate: x.date, PosterPath: x.poster, BackdropPath: x.back, CinovaScore: x.score,
			Genres: x.genre, Providers: x.prov, TrailerYouTubeKey: x.trailer, Runtime: 140, VoteAverage: 8.4, VoteCount: 20000, Popularity: float64(100 - i),
			Overview:  "Test text for " + x.title + ". It is long enough to fill a few lines on the movie page, the way a real synopsis does.",
			IMDbScore: f(8.3), RTScore: f(88), MetacriticScore: f(76), OriginalLanguage: "en", Certification: "R",
			Cast:      []models.Person{{TMDBID: 1000 + int64(i), Name: "Test Actor", Role: "Lead", Order: 1}, {TMDBID: 500, Name: "Shared Actor", Role: "Friend", Order: 2}},
			Directors: []models.Person{{TMDBID: 600, Name: "Test Director", Job: "Director"}}}
		check(r.UpsertMovie(ctx, &m))
		for _, t := range x.themes {
			check(r.UpsertTheme(ctx, int(x.id), t, 1, "movie"))
		}
		check(r.UpsertMood(ctx, int(x.id), x.mood, 1, "movie"))
		if i%2 == 1 {
			check(r.SetVerticalTrailerKey(ctx, int(x.id), x.trailer))
		}
	}
	for id, nom := range map[int64]bool{496243: false, 872585: false, 27205: true, 278: true} {
		check(r.UpsertMovieAward(ctx, id, models.Award{WikidataID: "Q102427", AwardName: "Academy Award for Best Picture", CeremonyName: "Academy Awards", Year: int(2000 + id%25), IsNomination: nom}))
	}
	fmt.Println("seeded", len(films))
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
