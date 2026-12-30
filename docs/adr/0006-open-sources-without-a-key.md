# 0006 — A catalogue from open sources, without a key

| | |
|---|---|
| Status | Accepted |
| Date | 2026-12-30 |
| Author | claude-cinova |

## Context

Every film came from TMDB, whose interface needs a key. The test environment has none, so it showed 42 titles that were typed in by hand. Search, chat and the lists cannot be judged with 42 titles.

## Decision

`ingestion --mode=open` makes titles from sources that need no key:

| What | From |
|---|---|
| Which titles, their number and popularity | TMDB's public daily list |
| Title, dates, length, genres, people, awards, critics, subjects | Wikidata |
| Description of a film | The introduction of the article in the English Wikipedia |
| Description, poster and seasons of a series | TVmaze |
| Trailer; still picture; poster of a film that YouTube sells | YouTube |
| Photos of people | Wikimedia Commons |

- The numbers of TMDB stay the key of every title and person. What people rate or save stays valid when TMDB describes the title later.
- `titles.source` is `open` for these titles. TMDB always replaces them, they never replace TMDB.
- A title is stored whole or not at all: when one source gives no answer, it keeps what it has.
- Texts of Wikipedia and TVmaze are under CC BY-SA. `titles.overview_url` holds the page, and the app names it beside the text.
- Nothing is invented. Where a film can be seen is not known, so these titles count as available everywhere and the app says that it does not know. The number of votes is 0.
- The formula of the score stays ([ADR 0004](0004-one-score-formula.md)). Films get their score from critics, awards and takings. TVmaze gives a mark for a series without the number of votes: it counts as much as the prior of the formula.

## Consequences

- More than half of the films have no picture. The app shows a card with the title.
- "On Netflix" and the alerts about new offers need TMDB. Only the originals of a few services are known as such.
- The posters in YouTube's shop belong to the studios. Before Cinova has real users, they come from TMDB or go.
- The first load takes hours. It asks slowly, because the sources are free and serve everybody.

## Alternatives considered

- **Wait for the key.** Nothing could be tried until then.
- **The query service of Wikidata.** Made for questions, not for thousands of titles; during an outage it takes one a minute.
- **Pictures of posters in Wikipedia.** They are there under fair use for the article only.
