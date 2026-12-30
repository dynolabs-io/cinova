package store

import "fmt"

// emptyText makes the empty text the value of a new column where nothing is known.
func emptyText(table, column string) string {
	return fmt.Sprintf(`
        ALTER TABLE %[1]s ALTER %[2]s SET DEFAULT '';
        UPDATE %[1]s SET %[2]s = '';
        ALTER TABLE %[1]s ALTER %[2]s SET NOT NULL;`, table, column)
}

// CatalogSchema is the DDL of the films, the shows and what people did with them. It can run
// again.
//
// Every writing transaction takes the tables in the order in which they stand here.
//
// COLLATE "C" stands where a text is sorted or compared by size: the order is then the same in
// every database, whatever its locale is.
//
// The second direction of a link is a UNIQUE constraint: it needs no newIndex.
var CatalogSchema = `
-- Texts that are not known are '', as TMDB gives them
CREATE TABLE IF NOT EXISTS titles (
    media_type TEXT   NOT NULL CHECK (media_type IN ('movie', 'tv')),
    tmdb_id    BIGINT NOT NULL,
    title      TEXT COLLATE "C" NOT NULL,             -- of a show: its name
    released   TEXT COLLATE "C" NOT NULL DEFAULT '',  -- YYYY-MM-DD or ''; of a show: first air date
    wikidata_id         TEXT NOT NULL DEFAULT '',
    original_title      TEXT NOT NULL DEFAULT '',
    tagline             TEXT NOT NULL DEFAULT '',
    overview            TEXT NOT NULL DEFAULT '',
    poster_path         TEXT NOT NULL DEFAULT '',
    backdrop_path       TEXT NOT NULL DEFAULT '',
    original_language   TEXT NOT NULL DEFAULT '',
    trailer_youtube_key TEXT NOT NULL DEFAULT '',
    vote_average        DOUBLE PRECISION NOT NULL DEFAULT 0,
    vote_count          BIGINT           NOT NULL DEFAULT 0,
    popularity          DOUBLE PRECISION NOT NULL DEFAULT 0,
    keywords            JSONB NOT NULL DEFAULT '[]',  -- [{id, name}], only shown, never searched
    plot_summary        TEXT NOT NULL DEFAULT '',     -- '__no_plot__': a film for which Wikipedia has none
    cinova_synopsis     TEXT NOT NULL DEFAULT '',
    cinova_editorial    TEXT NOT NULL DEFAULT '',
    enrich_tried_at     TIMESTAMPTZ,                  -- NULL: never tried
    base_score          DOUBLE PRECISION NOT NULL DEFAULT 0, -- what Go computes when a title is loaded
    prestige_points     DOUBLE PRECISION NOT NULL DEFAULT 0, -- what the influence of its directors adds
    cinova_score        DOUBLE PRECISION NOT NULL DEFAULT 0, -- always the sum of both
    -- films only
    imdb_id          TEXT    NOT NULL DEFAULT '',
    certification    TEXT    NOT NULL DEFAULT '',
    adult            BOOLEAN NOT NULL DEFAULT false,
    runtime          INTEGER NOT NULL DEFAULT 0,
    budget           BIGINT  NOT NULL DEFAULT 0,
    revenue          BIGINT  NOT NULL DEFAULT 0,
    spoken_languages TEXT[]  NOT NULL DEFAULT '{}',
    collection_id    BIGINT  NOT NULL DEFAULT 0,
    collection_name  TEXT    NOT NULL DEFAULT '',
    imdb_score       DOUBLE PRECISION,                -- NULL: unknown, which differs from 0
    rt_score         DOUBLE PRECISION,
    metacritic_score DOUBLE PRECISION,
    vertical_trailer_youtube_key TEXT NOT NULL DEFAULT '', -- 'NOT_FOUND': searched without success
    -- shows only
    last_air_date      TEXT    NOT NULL DEFAULT '',
    status             TEXT    NOT NULL DEFAULT '',
    number_of_seasons  INTEGER NOT NULL DEFAULT 0,
    number_of_episodes INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (media_type, tmdb_id)
);
` +
	// 'open': told by the sources that need no key (docs/adr/0006), '': by TMDB
	newColumn("titles", "source", emptyText("titles", "source")) +
	// The page from which the overview was taken, '': TMDB
	newColumn("titles", "overview_url", emptyText("titles", "overview_url")) +
	newIndex("titles_by_score", "titles (media_type, cinova_score DESC, popularity DESC, tmdb_id)") +
	newIndex("titles_by_popularity", "titles (media_type, popularity DESC, cinova_score DESC, tmdb_id)") +
	newIndex("titles_by_release", "titles (media_type, released)") + `

-- What Go makes of the texts of a title for search (graph/text.go). It is not in titles, because
-- PostgreSQL moves the long texts of an enriched title out of its row, and a search reads them all.
CREATE TABLE IF NOT EXISTS title_search (
    media_type TEXT   NOT NULL,
    tmdb_id    BIGINT NOT NULL,
    title_fold TEXT   NOT NULL,
    topic_text TEXT   NOT NULL,
    PRIMARY KEY (media_type, tmdb_id),
    FOREIGN KEY (media_type, tmdb_id) REFERENCES titles ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS genres (
    id         BIGINT PRIMARY KEY,
    name       TEXT COLLATE "C" NOT NULL,
    name_lower TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS title_genres (
    media_type TEXT   NOT NULL,
    tmdb_id    BIGINT NOT NULL,
    genre_id   BIGINT NOT NULL REFERENCES genres(id),
    PRIMARY KEY (media_type, tmdb_id, genre_id),
    UNIQUE (genre_id, media_type, tmdb_id),
    FOREIGN KEY (media_type, tmdb_id) REFERENCES titles ON DELETE CASCADE
);

-- Themes and moods
CREATE TABLE IF NOT EXISTS tags (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind       TEXT NOT NULL CHECK (kind IN ('theme', 'mood')),
    name       TEXT COLLATE "C" NOT NULL,
    name_lower TEXT NOT NULL,
    topic_text TEXT NOT NULL,
    UNIQUE (kind, name)
);
CREATE TABLE IF NOT EXISTS title_tags (
    media_type TEXT   NOT NULL,
    tmdb_id    BIGINT NOT NULL,
    tag_id     BIGINT NOT NULL REFERENCES tags(id),
    score      DOUBLE PRECISION NOT NULL,
    PRIMARY KEY (media_type, tmdb_id, tag_id),
    UNIQUE (tag_id, media_type, tmdb_id),
    FOREIGN KEY (media_type, tmdb_id) REFERENCES titles ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS people (
    tmdb_id      BIGINT PRIMARY KEY,
    name         TEXT NOT NULL,
    profile_path TEXT NOT NULL DEFAULT '',
    name_fold    TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS title_people (
    media_type TEXT    NOT NULL,
    tmdb_id    BIGINT  NOT NULL,
    role       TEXT    NOT NULL CHECK (role IN ('cast', 'director', 'creator')),
    person_id  BIGINT  NOT NULL REFERENCES people(tmdb_id),
    character  TEXT    NOT NULL DEFAULT '',
    billing    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (media_type, tmdb_id, role, person_id),
    UNIQUE (person_id, role, media_type, tmdb_id),
    FOREIGN KEY (media_type, tmdb_id) REFERENCES titles ON DELETE CASCADE
);
-- By name: Wikidata does not know the TMDB numbers, and names people who are in no title
CREATE TABLE IF NOT EXISTS influences (
    influencer_name TEXT NOT NULL,
    director_name   TEXT NOT NULL,
    PRIMARY KEY (influencer_name, director_name)
);

CREATE TABLE IF NOT EXISTS awards (
    wikidata_id   TEXT PRIMARY KEY,
    award_name    TEXT COLLATE "C" NOT NULL,
    ceremony_name TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS title_awards (
    media_type     TEXT    NOT NULL,
    tmdb_id        BIGINT  NOT NULL,
    award_id       TEXT    NOT NULL REFERENCES awards(wikidata_id),
    is_nomination  BOOLEAN NOT NULL,
    year           INTEGER NOT NULL DEFAULT 0,
    recipient_name TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (media_type, tmdb_id, award_id, is_nomination),
    UNIQUE (award_id, media_type, tmdb_id, is_nomination),
    FOREIGN KEY (media_type, tmdb_id) REFERENCES titles ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS providers (
    provider_id      BIGINT PRIMARY KEY,
    name             TEXT COLLATE "C" NOT NULL,
    logo_path        TEXT    NOT NULL DEFAULT '',
    display_priority INTEGER NOT NULL DEFAULT 0,
    name_lower       TEXT    NOT NULL,                -- Discover: the whole name
    name_key         TEXT    NOT NULL                 -- search and chat: "Disney+" is "Disney Plus"
);
CREATE TABLE IF NOT EXISTS title_providers (
    media_type  TEXT   NOT NULL,
    tmdb_id     BIGINT NOT NULL,
    country     TEXT   NOT NULL,
    provider_id BIGINT NOT NULL REFERENCES providers(provider_id),
    type        TEXT   NOT NULL,                      -- flatrate (a subscription), free, ads, rent, buy
    PRIMARY KEY (media_type, tmdb_id, country, provider_id, type),
    FOREIGN KEY (media_type, tmdb_id) REFERENCES titles ON DELETE CASCADE
);

-- How far a full load has come. It lies beside the titles: a position that outlives them would
-- make the next load leave out what was lost.
CREATE TABLE IF NOT EXISTS full_loads (
    load       TEXT PRIMARY KEY,
    last_id    BIGINT NOT NULL,
    started_at TIMESTAMPTZ NOT NULL
);

-- What people did. owner_id is users.id or anonymous_sessions.uuid. No foreign key to titles:
-- what people did stays when the titles are loaded anew. An action on a title that is not there
-- is answered with success and not stored.
CREATE TABLE IF NOT EXISTS user_titles (
    owner_id   TEXT   NOT NULL,
    kind       TEXT   NOT NULL CHECK (kind IN ('RATED', 'SAVED', 'DISMISSED')),
    media_type TEXT   NOT NULL CHECK (media_type IN ('movie', 'tv')),
    tmdb_id    BIGINT NOT NULL,
    score      DOUBLE PRECISION CHECK ((kind = 'RATED') = (score IS NOT NULL)), -- 1 like, -1 dislike
    acted_at   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (owner_id, kind, media_type, tmdb_id)
);
CREATE TABLE IF NOT EXISTS scoring_profiles (
    user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    preset     TEXT NOT NULL,
    audience   DOUBLE PRECISION NOT NULL,
    critic     DOUBLE PRECISION NOT NULL,
    award      DOUBLE PRECISION NOT NULL,
    prestige   DOUBLE PRECISION NOT NULL,
    commercial DOUBLE PRECISION NOT NULL
);
`
