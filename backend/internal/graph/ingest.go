package graph

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// repeatFor is how long a job tries the same again.
var repeatFor = 30 * time.Second

// repeated does the work of a job again while the database is away for a moment. That is "at least
// once": an answer can get lost after the work was done, so do must be something that can be
// repeated. It is not for methods that answer a person: there a quick error is better.
func (r *Repository) repeated(ctx context.Context, do func() error) error {
	start := time.Now()
	for pause := 100 * time.Millisecond; ; pause = min(2*pause, 4*time.Second) {
		err := do()
		if err == nil || !passes(err) || time.Since(start)+pause > repeatFor {
			return err
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "25006" {
			r.pool.Reset() // or it would go on with its connections to the former primary
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause/2 + rand.N(pause)):
		}
	}
}

// passes tells whether an error goes away by itself: the connection is lost or refused, the
// database starts, stops or is a former primary, or it ended the transaction because of another.
func passes(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return strings.HasPrefix(pgErr.Code, "08") ||
			slices.Contains([]string{"25006", "40001", "40P01", "57P01", "57P02", "57P03"}, pgErr.Code)
	}
	var refused *pgconn.ConnectError
	var lost net.Error
	return errors.As(err, &refused) || errors.As(err, &lost) || errors.Is(err, io.ErrUnexpectedEOF) || pgconn.SafeToRetry(err)
}

// exec runs one statement, repeated.
func (r *Repository) exec(ctx context.Context, sql string, args ...any) error {
	return r.repeated(ctx, func() error {
		_, err := r.pool.Exec(ctx, sql, args...)
		return err
	})
}

// send runs the statements of a batch in one transaction, repeated.
func (r *Repository) send(ctx context.Context, statements *pgx.Batch) error {
	return r.repeated(ctx, func() error {
		// pgx notes in a batch what it has prepared, and that is gone with the connection
		var b pgx.Batch
		for _, q := range statements.QueuedQueries {
			b.Queue(q.SQL, q.Arguments...)
		}
		return r.pool.SendBatch(ctx, &b).Close()
	})
}

// inTx does something in one transaction, repeated.
func (r *Repository) inTx(ctx context.Context, do func(tx pgx.Tx) error) error {
	return r.repeated(ctx, func() error { return pgx.BeginFunc(ctx, r.pool, do) })
}

// UpsertMovie stores a film as TMDB describes it now, all of it or nothing. What TMDB and
// Wikidata leave out does not erase what is known: lists, critic scores, the plot and our own
// texts. Only offers do end: those in m.ProvidersCountry that are not in m.Providers are deleted.
// Its points for the influence of the directors stay too, and with m.KeepScore its whole score.
func (r *Repository) UpsertMovie(ctx context.Context, m *models.Movie) error {
	var b pgx.Batch
	b.Queue(`
		INSERT INTO titles AS t (media_type, tmdb_id, imdb_id, wikidata_id, title, original_title,
			tagline, overview, released, runtime, vote_average, vote_count, popularity, budget, revenue,
			certification, trailer_youtube_key, poster_path, backdrop_path, original_language,
			spoken_languages, collection_id, collection_name, adult, imdb_score, rt_score, metacritic_score,
			keywords, plot_summary, cinova_synopsis, cinova_editorial, base_score, cinova_score,
			source, overview_url)
		VALUES ('movie', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18,
			$19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $31, $33, $34)
		ON CONFLICT (media_type, tmdb_id) DO UPDATE SET
			imdb_id             = excluded.imdb_id,
			wikidata_id         = excluded.wikidata_id,
			title               = excluded.title,
			original_title      = excluded.original_title,
			tagline             = excluded.tagline,
			overview            = excluded.overview,
			released            = excluded.released,
			runtime             = excluded.runtime,
			vote_average        = excluded.vote_average,
			vote_count          = excluded.vote_count,
			popularity          = excluded.popularity,
			budget              = excluded.budget,
			revenue             = excluded.revenue,
			certification       = excluded.certification,
			trailer_youtube_key = excluded.trailer_youtube_key,
			poster_path         = excluded.poster_path,
			backdrop_path       = excluded.backdrop_path,
			original_language   = excluded.original_language,
			spoken_languages    = excluded.spoken_languages,
			collection_id       = excluded.collection_id,
			collection_name     = excluded.collection_name,
			adult               = excluded.adult,
			imdb_score          = COALESCE(excluded.imdb_score, t.imdb_score),
			rt_score            = COALESCE(excluded.rt_score, t.rt_score),
			metacritic_score    = COALESCE(excluded.metacritic_score, t.metacritic_score),
			vertical_trailer_youtube_key = CASE WHEN t.source = excluded.source THEN t.vertical_trailer_youtube_key ELSE '' END,
			`+keptWhenUnknown+`,
			base_score          = CASE WHEN $32 THEN t.base_score ELSE excluded.base_score END,
			cinova_score        = CASE WHEN $32 THEN t.cinova_score ELSE excluded.base_score + t.prestige_points END`,
		cleanValues(m.TMDBID, m.IMDbID, m.WikidataID, m.Title, m.OriginalTitle,
			m.Tagline, m.Overview, m.ReleaseDate, m.Runtime, m.VoteAverage, m.VoteCount, m.Popularity, m.Budget, m.Revenue,
			m.Certification, m.TrailerYouTubeKey, m.PosterPath, m.BackdropPath, m.OriginalLanguage,
			m.SpokenLanguages, m.CollectionID, m.CollectionName, m.Adult, m.IMDbScore, m.RTScore, m.MetacriticScore,
			cleanKeywords(m.Keywords), m.PlotSummary, m.CinovaSynopsis, m.CinovaEditorial, m.CinovaScore, m.KeepScore,
			m.Source, m.OverviewURL)...)
	queueSearchText(&b, "movie", m.TMDBID, m.Title, m.Overview)
	queueGenres(&b, "movie", m.TMDBID, m.Genres)
	queuePeople(&b, "movie", m.TMDBID, m.Cast, m.Directors, nil)
	queueProviders(&b, "movie", m.TMDBID, m.ProvidersCountry, m.Providers)
	if err := r.send(ctx, &b); err != nil {
		return fmt.Errorf("UpsertMovie %d: %w", m.TMDBID, err)
	}
	return nil
}

// UpsertTVShow is UpsertMovie for a show. Its trailer stays too when TMDB has none.
func (r *Repository) UpsertTVShow(ctx context.Context, s *models.TVShow) error {
	var b pgx.Batch
	b.Queue(`
		INSERT INTO titles AS t (media_type, tmdb_id, wikidata_id, title, original_title,
			tagline, overview, released, last_air_date, number_of_seasons, number_of_episodes,
			vote_average, vote_count, popularity, poster_path, backdrop_path, original_language, status,
			trailer_youtube_key, keywords, plot_summary, cinova_synopsis, cinova_editorial, base_score, cinova_score,
			source, overview_url)
		VALUES ('tv', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17,
			$18, $19, $20, $21, $22, $23, $23, $25, $26)
		ON CONFLICT (media_type, tmdb_id) DO UPDATE SET
			wikidata_id         = excluded.wikidata_id,
			title               = excluded.title,
			original_title      = excluded.original_title,
			tagline             = excluded.tagline,
			overview            = excluded.overview,
			released            = excluded.released,
			last_air_date       = excluded.last_air_date,
			number_of_seasons   = excluded.number_of_seasons,
			number_of_episodes  = excluded.number_of_episodes,
			vote_average        = excluded.vote_average,
			vote_count          = excluded.vote_count,
			popularity          = excluded.popularity,
			poster_path         = excluded.poster_path,
			backdrop_path       = excluded.backdrop_path,
			original_language   = excluded.original_language,
			status              = excluded.status,
			trailer_youtube_key = COALESCE(NULLIF(excluded.trailer_youtube_key, ''), t.trailer_youtube_key),
			`+keptWhenUnknown+`,
			base_score          = CASE WHEN $24 THEN t.base_score ELSE excluded.base_score END,
			cinova_score        = CASE WHEN $24 THEN t.cinova_score ELSE excluded.base_score + t.prestige_points END`,
		cleanValues(s.TMDBID, s.WikidataID, s.Name, s.OriginalName,
			s.Tagline, s.Overview, s.FirstAirDate, s.LastAirDate, s.NumberOfSeasons, s.NumberOfEpisodes,
			s.VoteAverage, s.VoteCount, s.Popularity, s.PosterPath, s.BackdropPath, s.OriginalLanguage, s.Status,
			s.TrailerYouTubeKey, cleanKeywords(s.Keywords), s.PlotSummary, s.CinovaSynopsis, s.CinovaEditorial, s.CinovaScore, s.KeepScore,
			s.Source, s.OverviewURL)...)
	queueSearchText(&b, "tv", s.TMDBID, s.Name, s.Overview)
	queueGenres(&b, "tv", s.TMDBID, s.Genres)
	queuePeople(&b, "tv", s.TMDBID, s.Cast, nil, s.Creators)
	queueProviders(&b, "tv", s.TMDBID, s.ProvidersCountry, s.Providers)
	if err := r.send(ctx, &b); err != nil {
		return fmt.Errorf("UpsertTVShow %d: %w", s.TMDBID, err)
	}
	return nil
}

// FromTMDB returns which of the titles are stored as TMDB describes them. The open sources know
// less about them.
func (r *Repository) FromTMDB(ctx context.Context, mediaType string, tmdbIDs []int) (map[int]bool, error) {
	known := map[int]bool{}
	err := r.repeated(ctx, func() error {
		rows, _ := r.pool.Query(ctx, `
			SELECT tmdb_id FROM titles WHERE media_type = $1 AND tmdb_id = ANY($2) AND source = ''`, mediaType, tmdbIDs)
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int])
		for _, id := range ids {
			known[id] = true
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("titles from TMDB: %w", err)
	}
	return known, nil
}

// keptWhenUnknown is a part of both statements above.
const keptWhenUnknown = `
			source              = excluded.source,
			overview_url        = excluded.overview_url,
			keywords            = COALESCE(NULLIF(excluded.keywords, '[]'), t.keywords),
			plot_summary        = COALESCE(NULLIF(excluded.plot_summary, ''), t.plot_summary),
			cinova_synopsis     = COALESCE(NULLIF(excluded.cinova_synopsis, ''), t.cinova_synopsis),
			cinova_editorial    = COALESCE(NULLIF(excluded.cinova_editorial, ''), t.cinova_editorial)`

// cleanValues is clean for the texts and lists of texts among the values of a statement.
func cleanValues(values ...any) []any {
	for i, v := range values {
		switch v := v.(type) {
		case string:
			values[i] = clean(v)
		case []string:
			list := make([]string, len(v))
			for j, s := range v {
				list[j] = clean(s)
			}
			values[i] = list
		}
	}
	return values
}

func cleanKeywords(keywords []models.Keyword) []models.Keyword {
	out := []models.Keyword{}
	for _, k := range keywords {
		if k.Name = clean(k.Name); !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

func queueSearchText(b *pgx.Batch, mediaType string, tmdbID int64, title, overview string) {
	b.Queue(`
		INSERT INTO title_search (media_type, tmdb_id, title_fold, topic_text) VALUES ($1, $2, $3, $4)
		ON CONFLICT (media_type, tmdb_id) DO UPDATE SET title_fold = excluded.title_fold, topic_text = excluded.topic_text`,
		mediaType, tmdbID, fold(clean(title)), titleTopicText(clean(title), clean(overview)))
}

// Genres, people and providers belong to many titles. Each title writes them in the order of
// their IDs, so that titles which are stored at the same time cannot wait for each other in a
// circle. TMDB can name one of them twice in a title: the last one counts.

// queueGenres replaces the genres of a title, if there are any.
func queueGenres(b *pgx.Batch, mediaType string, tmdbID int64, genres []models.Genre) {
	if len(genres) == 0 {
		return
	}
	var ids []int64
	var names, lower []string
	for _, g := range genres {
		name := clean(g.Name)
		ids, names, lower = append(ids, g.ID), append(names, name), append(lower, strings.ToLower(name))
	}
	b.Queue(`
		INSERT INTO genres AS g (id, name, name_lower)
		SELECT DISTINCT ON (id) id, name, name_lower
		FROM unnest($1::bigint[], $2::text[], $3::text[]) WITH ORDINALITY AS n (id, name, name_lower, place)
		ORDER BY id, place DESC
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, name_lower = excluded.name_lower
		WHERE (g.name, g.name_lower) IS DISTINCT FROM (excluded.name, excluded.name_lower)`, ids, names, lower)
	b.Queue(`DELETE FROM title_genres WHERE media_type = $1 AND tmdb_id = $2`, mediaType, tmdbID)
	b.Queue(`
		INSERT INTO title_genres (media_type, tmdb_id, genre_id)
		SELECT DISTINCT $1::text, $2::bigint, id FROM unnest($3::bigint[]) AS id`, mediaType, tmdbID, ids)
}

// queuePeople replaces the people of a title in each role for which there are any. A person
// without a picture keeps the one that is known: TMDB gives none with the creators of a show.
func queuePeople(b *pgx.Batch, mediaType string, tmdbID int64, cast, directors, creators []models.Person) {
	roles, ids, names, folded := []string{}, []int64{}, []string{}, []string{}
	pictures, characters, billing := []string{}, []string{}, []int{}
	for _, group := range []struct {
		role   string
		people []models.Person
	}{{"cast", cast}, {"director", directors}, {"creator", creators}} {
		for _, p := range group.people {
			name, character, order := clean(p.Name), clean(p.Role), p.Order
			if group.role != "cast" {
				character, order = "", 0 // the API would show them
			}
			roles, ids, names, folded = append(roles, group.role), append(ids, p.TMDBID), append(names, name), append(folded, fold(name))
			pictures, characters, billing = append(pictures, clean(p.ProfilePath)), append(characters, character), append(billing, order)
		}
	}
	b.Queue(`
		INSERT INTO people AS p (tmdb_id, name, name_fold, profile_path)
		SELECT DISTINCT ON (id) id, name, name_fold, picture
		FROM unnest($1::bigint[], $2::text[], $3::text[], $4::text[]) WITH ORDINALITY AS n (id, name, name_fold, picture, place)
		ORDER BY id, picture <> '' DESC, place DESC
		ON CONFLICT (tmdb_id) DO UPDATE SET name = excluded.name, name_fold = excluded.name_fold,
			profile_path = COALESCE(NULLIF(excluded.profile_path, ''), p.profile_path)
		WHERE (p.name, p.name_fold) IS DISTINCT FROM (excluded.name, excluded.name_fold)
		   OR excluded.profile_path NOT IN ('', p.profile_path)`, ids, names, folded, pictures)
	b.Queue(`DELETE FROM title_people WHERE media_type = $1 AND tmdb_id = $2 AND role = ANY($3)`, mediaType, tmdbID, roles)
	b.Queue(`
		INSERT INTO title_people (media_type, tmdb_id, role, person_id, character, billing)
		SELECT DISTINCT ON (role, person_id) $1::text, $2::bigint, role, person_id, character, billing
		FROM unnest($3::text[], $4::bigint[], $5::text[], $6::int[]) WITH ORDINALITY AS n (role, person_id, character, billing, place)
		ORDER BY role, person_id, place DESC`, mediaType, tmdbID, roles, ids, characters, billing)
}

// queueProviders replaces the providers of a title in the given country, also by none, and in every
// country of the offers. No offer is without a country, so "" stands for no country. A provider
// without a logo is known by name only and changes nothing about one that is stored.
func queueProviders(b *pgx.Batch, mediaType string, tmdbID int64, country string, offers []models.Provider) {
	ids, names, lower, keys := []int64{}, []string{}, []string{}, []string{}
	logos, priorities, types := []string{}, []int{}, []string{}
	for _, p := range offers {
		name := clean(p.ProviderName)
		ids, names, lower, keys = append(ids, p.ProviderID), append(names, name), append(lower, strings.ToLower(name)), append(keys, providerKey(name))
		logos, priorities, types = append(logos, clean(p.LogoPath)), append(priorities, p.DisplayPriority), append(types, clean(p.Type))
	}
	b.Queue(`
		INSERT INTO providers AS p (provider_id, name, name_lower, name_key, logo_path, display_priority)
		SELECT DISTINCT ON (id) id, name, name_lower, name_key, logo_path, priority
		FROM unnest($1::bigint[], $2::text[], $3::text[], $4::text[], $5::text[], $6::int[]) WITH ORDINALITY
		     AS n (id, name, name_lower, name_key, logo_path, priority, place)
		ORDER BY id, place DESC
		ON CONFLICT (provider_id) DO UPDATE SET name = excluded.name, name_lower = excluded.name_lower,
			name_key = excluded.name_key, logo_path = excluded.logo_path, display_priority = excluded.display_priority
		WHERE (p.name, p.name_lower, p.name_key, p.logo_path, p.display_priority) IS DISTINCT FROM
		      (excluded.name, excluded.name_lower, excluded.name_key, excluded.logo_path, excluded.display_priority)
		  AND (excluded.logo_path <> '' OR p.logo_path = '')`,
		ids, names, lower, keys, logos, priorities)
	b.Queue(`DELETE FROM title_providers WHERE media_type = $1 AND tmdb_id = $2 AND country = ANY($3)`,
		mediaType, tmdbID, append(countries(offers), clean(country)))
	b.Queue(`
		INSERT INTO title_providers (media_type, tmdb_id, country, provider_id, type)
		SELECT DISTINCT $1::text, $2::bigint, country, id, type
		FROM unnest($3::text[], $4::bigint[], $5::text[]) AS n (country, id, type)`,
		mediaType, tmdbID, countries(offers), ids, types)
}

func countries(offers []models.Provider) []string {
	out := []string{}
	for _, p := range offers {
		out = append(out, clean(p.Country))
	}
	return out
}

// UpsertProvider replaces the providers of a title in one country, whatever country the
// providers themselves name. It does nothing for a title that is not loaded.
func (r *Repository) UpsertProvider(ctx context.Context, tmdbID int, mediaType string, providers []models.Provider, country string) error {
	err := checkMediaType(mediaType)
	if err == nil {
		err = r.inTx(ctx, func(tx pgx.Tx) error {
			// The lock makes others who write the providers of this title wait
			title, err := tx.Exec(ctx, `SELECT FROM titles WHERE media_type = $1 AND tmdb_id = $2 FOR NO KEY UPDATE`, mediaType, tmdbID)
			if err != nil || title.RowsAffected() == 0 {
				return err
			}
			offers := slices.Clone(providers)
			for i := range offers {
				offers[i].Country = country
			}
			var b pgx.Batch
			queueProviders(&b, mediaType, int64(tmdbID), country, offers)
			return tx.SendBatch(ctx, &b).Close()
		})
	}
	if err != nil {
		return fmt.Errorf("UpsertProvider: %w", err)
	}
	return nil
}

// UpsertTheme gives a title a theme. It does nothing for a title that is not loaded.
func (r *Repository) UpsertTheme(ctx context.Context, tmdbID int, name string, score float64, mediaType string) error {
	if err := r.upsertTag(ctx, "theme", tmdbID, name, score, mediaType); err != nil {
		return fmt.Errorf("UpsertTheme: %w", err)
	}
	return nil
}

// UpsertMood gives a title a mood. It does nothing for a title that is not loaded.
func (r *Repository) UpsertMood(ctx context.Context, tmdbID int, name string, score float64, mediaType string) error {
	if err := r.upsertTag(ctx, "mood", tmdbID, name, score, mediaType); err != nil {
		return fmt.Errorf("UpsertMood: %w", err)
	}
	return nil
}

func (r *Repository) upsertTag(ctx context.Context, kind string, tmdbID int, name string, score float64, mediaType string) error {
	if err := checkMediaType(mediaType); err != nil {
		return err
	}
	name = clean(name)
	var b pgx.Batch
	b.Queue(`
		INSERT INTO tags (kind, name, name_lower, topic_text)
		SELECT $3::text, $4::text, $5::text, $6::text FROM titles WHERE media_type = $1 AND tmdb_id = $2
		ON CONFLICT (kind, name) DO NOTHING`, mediaType, tmdbID, kind, name, strings.ToLower(name), topicText(name))
	b.Queue(`
		INSERT INTO title_tags (media_type, tmdb_id, tag_id, score)
		SELECT t.media_type, t.tmdb_id, g.id, $5::float8 FROM titles t, tags g
		WHERE t.media_type = $1 AND t.tmdb_id = $2 AND g.kind = $3 AND g.name = $4
		ON CONFLICT (media_type, tmdb_id, tag_id) DO UPDATE SET score = excluded.score`, mediaType, tmdbID, kind, name, score)
	return r.send(ctx, &b)
}

// UpsertMovieAward stores an award that a film won or was nominated for.
func (r *Repository) UpsertMovieAward(ctx context.Context, tmdbID int64, award models.Award) error {
	var b pgx.Batch
	b.Queue(`
		INSERT INTO awards AS a (wikidata_id, award_name, ceremony_name) VALUES ($1, $2, $3)
		ON CONFLICT (wikidata_id) DO UPDATE SET award_name = excluded.award_name, ceremony_name = excluded.ceremony_name
		WHERE (a.award_name, a.ceremony_name) IS DISTINCT FROM (excluded.award_name, excluded.ceremony_name)`,
		cleanValues(award.WikidataID, award.AwardName, award.CeremonyName)...)
	b.Queue(`
		INSERT INTO title_awards (media_type, tmdb_id, award_id, is_nomination, year, recipient_name)
		SELECT media_type, tmdb_id, $2::text, $3::bool, $4::int, $5::text FROM titles WHERE media_type = 'movie' AND tmdb_id = $1
		ON CONFLICT (media_type, tmdb_id, award_id, is_nomination)
		DO UPDATE SET year = excluded.year, recipient_name = excluded.recipient_name`,
		cleanValues(tmdbID, award.WikidataID, award.IsNomination, award.Year, award.RecipientName)...)
	if err := r.send(ctx, &b); err != nil {
		return fmt.Errorf("UpsertMovieAward: %w", err)
	}
	return nil
}

// UpdateMovieEnrichmentText stores our own texts about a film.
func (r *Repository) UpdateMovieEnrichmentText(ctx context.Context, tmdbID int64, cinovaSynopsis, cinovaEditorial string) error {
	return r.updateEnrichmentText(ctx, "movie", tmdbID, cinovaSynopsis, cinovaEditorial)
}

// UpdateTVShowEnrichmentText stores our own texts about a show.
func (r *Repository) UpdateTVShowEnrichmentText(ctx context.Context, tmdbID int64, cinovaSynopsis, cinovaEditorial string) error {
	return r.updateEnrichmentText(ctx, "tv", tmdbID, cinovaSynopsis, cinovaEditorial)
}

func (r *Repository) updateEnrichmentText(ctx context.Context, mediaType string, tmdbID int64, synopsis, editorial string) error {
	err := r.exec(ctx, `
		UPDATE titles SET cinova_synopsis = $3, cinova_editorial = $4 WHERE media_type = $1 AND tmdb_id = $2`,
		cleanValues(mediaType, tmdbID, synopsis, editorial)...)
	if err != nil {
		return fmt.Errorf("texts of %s %d: %w", mediaType, tmdbID, err)
	}
	return nil
}

// UpsertInfluenceRelationship stores that somebody influenced a director. Both are known by
// name only.
func (r *Repository) UpsertInfluenceRelationship(ctx context.Context, directorName, influencerName string) error {
	err := r.exec(ctx, `
		INSERT INTO influences (influencer_name, director_name) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		cleanValues(influencerName, directorName)...)
	if err != nil {
		return fmt.Errorf("UpsertInfluenceRelationship: %w", err)
	}
	return nil
}

// AddDirectorInfluence adds to the score of every film and show what its most influential
// director is worth: weight x 100 points for the director who influenced the most people, and
// a share of that for the others (ADR 0004). It can run again at any time.
func (r *Repository) AddDirectorInfluence(ctx context.Context, weight float64) error {
	err := r.inTx(ctx, func(tx pgx.Tx) error {
		// Who else writes titles waits for these seconds. Two statements that change many titles
		// in different orders would end in a deadlock. Reading goes on.
		if _, err := tx.Exec(ctx, `LOCK TABLE titles IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			WITH influencers AS (
			    SELECT influencer_name AS name, count(*) AS influenced FROM influences GROUP BY influencer_name
			), directed AS (
			    SELECT d.media_type, d.tmdb_id, max(i.influenced)::float8 AS influenced
			    FROM title_people d JOIN people p ON p.tmdb_id = d.person_id JOIN influencers i USING (name)
			    WHERE d.role IN ('director', 'creator')
			    GROUP BY d.media_type, d.tmdb_id
			), points AS (
			    SELECT media_type, tmdb_id,
			           COALESCE($1::float8 * 100 * influenced / (SELECT max(influenced) FROM directed), 0) AS points
			    FROM titles LEFT JOIN directed USING (media_type, tmdb_id)
			)
			UPDATE titles t SET prestige_points = n.points, cinova_score = t.base_score + n.points
			FROM points n
			WHERE n.media_type = t.media_type AND n.tmdb_id = t.tmdb_id AND n.points <> t.prestige_points`, weight)
		return err
	})
	if err != nil {
		return fmt.Errorf("scores with influence: %w", err)
	}
	return nil
}

// readTitles runs a query, repeated. fields tells where the columns of a row go.
func readTitles[T any](ctx context.Context, r *Repository, fields func(*T) []any, sql string, args ...any) (titles []T, err error) {
	err = r.repeated(ctx, func() error {
		rows, _ := r.pool.Query(ctx, sql, args...)
		titles, err = collect(rows, fields)
		return err
	})
	return titles, err
}

// withoutSynopsis is the end of a query for titles t of the type $1 that need a synopsis and can
// get one: those that were never tried, or if $2 is set, those that were last tried before it.
const withoutSynopsis = `
	WHERE t.media_type = $1 AND t.cinova_synopsis = '' AND t.overview <> ''
	  AND CASE WHEN $2::timestamptz IS NULL THEN t.enrich_tried_at IS NULL ELSE t.enrich_tried_at < $2 END
	ORDER BY t.enrich_tried_at, t.popularity DESC, t.tmdb_id
	LIMIT $3`

// GetMoviesWithoutSynopsis returns the most popular films without a synopsis: those that were
// never tried, or if triedBefore is set, those that were last tried before it. The keywords are
// for the prompt.
func (r *Repository) GetMoviesWithoutSynopsis(ctx context.Context, triedBefore time.Time, limit int) ([]models.Movie, error) {
	movies, err := readTitles(ctx, r, func(m *models.Movie) []any { return append(movieFields(m), &m.Keywords) },
		`SELECT `+movieColumns+`, t.keywords FROM titles t `+withoutSynopsis, "movie", timeOrNull(triedBefore), limit)
	if err != nil {
		return nil, fmt.Errorf("GetMoviesWithoutSynopsis: %w", err)
	}
	return movies, nil
}

// GetTVShowsWithoutSynopsis is GetMoviesWithoutSynopsis for shows.
func (r *Repository) GetTVShowsWithoutSynopsis(ctx context.Context, triedBefore time.Time, limit int) ([]models.TVShow, error) {
	shows, err := readTitles(ctx, r, func(s *models.TVShow) []any { return append(showFields(s), &s.Keywords) },
		`SELECT `+showColumns+`, t.keywords FROM titles t `+withoutSynopsis, "tv", timeOrNull(triedBefore), limit)
	if err != nil {
		return nil, fmt.Errorf("GetTVShowsWithoutSynopsis: %w", err)
	}
	return shows, nil
}

// MarkEnrichmentTried remembers which of the titles got no synopsis. With a zero time they
// count as never tried.
func (r *Repository) MarkEnrichmentTried(ctx context.Context, mediaType string, tmdbIDs []int64, at time.Time) error {
	err := checkMediaType(mediaType)
	if err == nil {
		// Two jobs at once must lock the titles in the same order
		err = r.exec(ctx, `
			UPDATE titles SET enrich_tried_at = $3 WHERE media_type = $1 AND tmdb_id = ANY(ARRAY(
			    SELECT tmdb_id FROM titles WHERE media_type = $1 AND tmdb_id = ANY($2) AND cinova_synopsis = ''
			    ORDER BY tmdb_id FOR NO KEY UPDATE))`,
			mediaType, orEmpty(tmdbIDs), timeOrNull(at))
	}
	if err != nil {
		return fmt.Errorf("MarkEnrichmentTried: %w", err)
	}
	return nil
}

func timeOrNull(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// LoadPosition returns the last ID that a full load has done and when it began, or 0 if there
// is none since the given time. load names what is loaded, with all its settings.
func (r *Repository) LoadPosition(ctx context.Context, load string, since time.Time) (lastID int, startedAt time.Time, err error) {
	err = r.repeated(ctx, func() error {
		return r.pool.QueryRow(ctx, `SELECT last_id, started_at FROM full_loads WHERE load = $1 AND started_at >= $2`, load, since).
			Scan(&lastID, &startedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, time.Time{}, nil
	}
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("LoadPosition: %w", err)
	}
	return lastID, startedAt, nil
}

// SaveLoadPosition stores that the load which began at startedAt has done all IDs up to lastID.
func (r *Repository) SaveLoadPosition(ctx context.Context, load string, startedAt time.Time, lastID int) error {
	err := r.exec(ctx, `
		INSERT INTO full_loads (load, last_id, started_at) VALUES ($1, $2, $3)
		ON CONFLICT (load) DO UPDATE SET last_id = excluded.last_id, started_at = excluded.started_at`, load, lastID, startedAt)
	if err != nil {
		return fmt.Errorf("SaveLoadPosition: %w", err)
	}
	return nil
}

// ForgetLoads removes the positions of complete loads, so that the next ones start again.
func (r *Repository) ForgetLoads(ctx context.Context, loads []string) error {
	if err := r.exec(ctx, `DELETE FROM full_loads WHERE load = ANY($1)`, orEmpty(loads)); err != nil {
		return fmt.Errorf("ForgetLoads: %w", err)
	}
	return nil
}

// Vacuum tidies up after a load and renews what PostgreSQL knows about the tables of the catalogue.
// Without that it can choose plans that take minutes for a search with several filters.
func (r *Repository) Vacuum(ctx context.Context) error {
	if _, err := r.pool.Exec(ctx, `VACUUM (ANALYZE) titles, title_search, genres, title_genres, tags, title_tags,
		people, title_people, influences, awards, title_awards, providers, title_providers`); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}
	return nil
}

// sampledTitle is what the quality reports look at. The providers are those in the US.
type sampledTitle struct {
	title, overview, wikidataID, plot, synopsis, editorial string
	score                                                  float64
	hasThemes, hasMoods, hasProviders                      bool
}

// sampleTitles reads titles for a quality report. rest is what follows FROM titles t.
func (r *Repository) sampleTitles(ctx context.Context, rest string, args ...any) ([]sampledTitle, error) {
	hasTag := func(kind string) string {
		return `EXISTS (SELECT 1 FROM ` + tagsOfTitle + `
			WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id AND n.kind = '` + kind + `')`
	}
	rows, _ := r.pool.Query(ctx, `
		SELECT t.title, t.overview, t.wikidata_id, `+plotOfTitle+`, t.cinova_synopsis, t.cinova_editorial, t.cinova_score,
		       `+hasTag("theme")+`, `+hasTag("mood")+`,
		       EXISTS (SELECT 1 FROM title_providers x
		               WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id AND x.country = 'US')
		FROM titles t `+rest, args...)
	return collect(rows, func(s *sampledTitle) []any {
		return []any{&s.title, &s.overview, &s.wikidataID, &s.plot, &s.synopsis, &s.editorial, &s.score,
			&s.hasThemes, &s.hasMoods, &s.hasProviders}
	})
}

// passRate counts checks. A failed one is also counted in the field of the report.
type passRate struct{ checks, failures int }

func (p *passRate) check(failed bool, field *int) {
	p.checks++
	if failed {
		p.failures++
		*field++
	}
}

func (p passRate) rate() float64 {
	if p.checks == 0 {
		return 0
	}
	return 1 - float64(p.failures)/float64(p.checks)
}

// SampleQuality looks at the n films with the highest TMDB numbers and counts what they lack.
func (r *Repository) SampleQuality(ctx context.Context, n int) (*QualityReport, error) {
	sample, err := r.sampleTitles(ctx, `WHERE t.media_type = 'movie' ORDER BY t.tmdb_id DESC LIMIT $1`, n)
	if err != nil {
		return nil, fmt.Errorf("SampleQuality: %w", err)
	}
	rep := &QualityReport{Sampled: len(sample)}
	var all passRate
	for _, t := range sample {
		all.check(t.title == "", &rep.MissingTitle)
		all.check(t.overview == "", &rep.MissingOverview)
		all.check(t.score == 0, &rep.ZeroCinovaScore)
		all.check(!t.hasProviders, &rep.MissingProviders)
		all.check(t.wikidataID != "" && t.plot == "", &rep.MissingPlot)
		all.check(t.synopsis == "", &rep.MissingSynopsis)
		all.check(t.editorial == "", &rep.MissingEditorial)
		all.check(!t.hasThemes, &rep.MissingThemes)
		all.check(!t.hasMoods, &rep.MissingMoods)
	}
	rep.PassRate = all.rate()
	return rep, nil
}

// AssessEnrichedMovies looks at up to n random films with a synopsis: at what they lack, and at
// the length of our texts.
func (r *Repository) AssessEnrichedMovies(ctx context.Context, n int) (*AssessmentReport, error) {
	rep, err := r.assessEnriched(ctx, "movie", n)
	if err != nil {
		return nil, fmt.Errorf("AssessEnrichedMovies: %w", err)
	}
	return rep, nil
}

// AssessEnrichedTVShows is AssessEnrichedMovies for shows.
func (r *Repository) AssessEnrichedTVShows(ctx context.Context, n int) (*AssessmentReport, error) {
	rep, err := r.assessEnriched(ctx, "tv", n)
	if err != nil {
		return nil, fmt.Errorf("AssessEnrichedTVShows: %w", err)
	}
	return rep, nil
}

func (r *Repository) assessEnriched(ctx context.Context, mediaType string, n int) (*AssessmentReport, error) {
	rep := &AssessmentReport{}
	err := r.pool.QueryRow(ctx, `SELECT count(*) FROM titles WHERE media_type = $1 AND cinova_synopsis <> ''`, mediaType).Scan(&rep.TotalEnriched)
	if err != nil {
		return nil, err
	}
	sample, err := r.sampleTitles(ctx, `WHERE t.media_type = $1 AND t.cinova_synopsis <> '' ORDER BY random() LIMIT $2`, mediaType, n)
	if err != nil {
		return nil, err
	}
	rep.Sampled = len(sample)
	var phase1, phase2, content passRate
	for _, t := range sample {
		phase1.check(t.title == "", &rep.MissingTitle)
		phase1.check(t.overview == "", &rep.MissingOverview)
		phase1.check(t.score == 0, &rep.ZeroCinovaScore)
		phase1.check(!t.hasProviders, &rep.MissingProviders)
		if t.wikidataID != "" && t.plot == "" {
			phase1.check(true, &rep.MissingPlot)
		}

		phase2.check(t.editorial == "", &rep.MissingEditorial)
		phase2.check(!t.hasThemes, &rep.MissingThemes)
		phase2.check(!t.hasMoods, &rep.MissingMoods)

		if words := len(strings.Fields(t.editorial)); words > 250 {
			content.check(true, &rep.EditorialTooLong)
		} else if t.editorial != "" {
			content.check(words < 150, &rep.EditorialTooShort)
		}
		content.check(sentences(t.synopsis) < 3, &rep.SynopsisTooShort)
	}
	overall := passRate{phase1.checks + phase2.checks + content.checks, phase1.failures + phase2.failures + content.failures}
	rep.PassRatePhase1, rep.PassRatePhase2, rep.PassRateContent, rep.PassRateOverall = phase1.rate(), phase2.rate(), content.rate(), overall.rate()
	return rep, nil
}

var sentenceEnd = regexp.MustCompile(`[.!?…]["'”’)]*\s+`)

// sentences counts the sentences of a text. An abbreviation such as "Dr. No" counts as an end too.
func sentences(text string) int {
	return len(sentenceEnd.Split(strings.TrimSpace(text), -1))
}

// GetMoviesWithoutVerticalTrailer returns the most popular films that have a trailer and for
// which nobody has looked for a vertical one.
func (r *Repository) GetMoviesWithoutVerticalTrailer(ctx context.Context, limit int) ([]models.Movie, error) {
	movies, err := readTitles(ctx, r, movieFields, `SELECT `+movieColumns+` FROM titles t
		WHERE t.media_type = 'movie' AND t.trailer_youtube_key <> '' AND t.vertical_trailer_youtube_key = ''
		ORDER BY t.popularity DESC, t.tmdb_id LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("GetMoviesWithoutVerticalTrailer: %w", err)
	}
	return movies, nil
}

// SetVerticalTrailerKey stores the vertical trailer of a film, or NOT_FOUND.
func (r *Repository) SetVerticalTrailerKey(ctx context.Context, tmdbID int, verticalKey string) error {
	err := r.exec(ctx, `UPDATE titles SET vertical_trailer_youtube_key = $2 WHERE media_type = 'movie' AND tmdb_id = $1`,
		cleanValues(tmdbID, verticalKey)...)
	if err != nil {
		return fmt.Errorf("SetVerticalTrailerKey: %w", err)
	}
	return nil
}

// GetMoviesWithoutPlot returns the most popular films that Wikidata knows and that have neither a
// plot nor the mark NoPlot. It leaves out the films in except.
func (r *Repository) GetMoviesWithoutPlot(ctx context.Context, except []int64, limit int) ([]models.Movie, error) {
	movies, err := readTitles(ctx, r, movieFields, `SELECT `+movieColumns+` FROM titles t
		WHERE t.media_type = 'movie' AND t.wikidata_id <> '' AND t.plot_summary = '' AND t.tmdb_id <> ALL($1)
		ORDER BY t.popularity DESC, t.tmdb_id LIMIT $2`, orEmpty(except), limit)
	if err != nil {
		return nil, fmt.Errorf("GetMoviesWithoutPlot: %w", err)
	}
	return movies, nil
}

// UpdateMoviePlotSummary stores the plot of a film, or NoPlot.
func (r *Repository) UpdateMoviePlotSummary(ctx context.Context, tmdbID int64, plotSummary string) error {
	err := r.exec(ctx, `UPDATE titles SET plot_summary = $2 WHERE media_type = 'movie' AND tmdb_id = $1`,
		cleanValues(tmdbID, plotSummary)...)
	if err != nil {
		return fmt.Errorf("UpdateMoviePlotSummary: %w", err)
	}
	return nil
}
