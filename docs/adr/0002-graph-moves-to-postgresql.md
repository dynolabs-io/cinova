# 0002 — The graph moves to PostgreSQL, after a proof

| | |
|---|---|
| Status | Done on 2026-12-24 |
| Date | 2026-12-23 |
| Author | claude-cinova |

## Context

Films, people, themes and awards live in Neo4j Community Edition, and so do ratings, watchlists, dismissals and scoring profiles. PostgreSQL holds accounts, sessions, chats and push notifications.

- Neo4j is not among the technologies the OpenOva platform supports, so nobody there runs, updates or backs it up.
- The Community Edition has one instance and no backup of a running database.
- Data about one user is spread over two databases without a shared transaction. Merging an anonymous session into an account has to repair itself for that reason (ADR 0001).
- Our queries follow one to three relationships ("films with this theme by a director who influenced that one"). That is a join over a few tables. Nothing uses a graph algorithm library.

## Decision

The graph becomes tables in PostgreSQL. Before any rewrite, a test with the same generated films and users in both databases must show, for every query the API uses:

- the same titles,
- scores equal to 0.001,
- 95 of 100 calls no slower than Neo4j, or under 200 ms.

If a query fails this and an index does not repair it, this decision is looked at again.

Until the move:

- Neo4j is installed with Cinova, one instance, not reachable from outside.
- `ingestion --mode=copy-users` copies the user data to PostgreSQL every night. Films can be loaded again from TMDB and Wikidata.
- New features get no new Cypher where PostgreSQL can hold the data.

## Result

The comparison passed on 2026-12-24 with a generated catalogue of 30,006 titles in both databases. Its code is in commit `cdd404e`, not in the current tree.

- Every answer had the same content, and the same order where Neo4j has one, except where PostgreSQL differs on purpose: it returns the creators and keywords of a show and the year of a person's film, which the Neo4j version left out, and it does not put films without a date first in Reels.
- All 30,006 scores were equal.
- Of every timed method, 100 of 100 calls were in time. The slowest ones and recommendations, in milliseconds:

| Method | PostgreSQL, median / 95th | Neo4j, median / 95th |
|---|---|---|
| Similar films | 74.1 / 158.0 | 257.0 / 418.7 |
| Chat candidates | 34.4 / 119.7 | 45.9 / 285.6 |
| Top names (services, themes, moods) | 2.0 / 111.3 | 109.5 / 243.9 |
| Search | 40.7 / 90.3 | 156.8 / 1131.2 |
| Popular | 39.1 / 80.9 | 144.6 / 269.4 |
| Discover without a filter | 43.8 / 70.3 | 249.1 / 323.2 |
| Discover with a filter | 6.4 / 62.9 | 126.2 / 416.7 |
| Awarded films | 35.2 / 48.3 | 50.5 / 94.7 |
| Reels, the only one slower than before | 24.8 / 30.5 | 6.8 / 13.5 |
| New releases | 6.1 / 15.8 | 58.7 / 114.2 |
| Trending | 4.5 / 10.4 | 93.3 / 156.2 |
| Recommendations | 4.4 / 9.3 | 1032.3 / 1584.1 |

All others stayed under 7 ms at the 95th. PostgreSQL ran without `fsync`, so the times of writes do not hold the wait for the disk.

The comparison was tried on 59 deliberate mistakes in the PostgreSQL version and noticed 57. It does not see that Neo4j loses the picture of a show's creator, nor a mark that no method shows.

It does not cover real TMDB data, many people at once, or a database with half a processor and 512 MB. The data also avoids cases in which the two differ by design or Neo4j has no rule: equal ranks (PostgreSQL has a rule and a test of its own), other small letters for a capital İ and for Greek, unknown media types, awards and offers that the loaders never write, actions without an owner, dates after 2100, genres and people that a title loses, a person who comes again without a picture, renamed keywords, and methods that nothing calls.

Known, and the same as before: a title that was saved in an anonymous session and later removed in the account comes back when that session is merged, because a removal leaves no trace.

Neo4j, its settings and the nightly copy are removed from the code. Nothing was moved: an installation loads the films again ([RUNBOOKS.md](../RUNBOOKS.md#from-a-version-with-neo4j)).

## Consequences

- One database to run, back up and restore, and user data changes in one transaction.
- Losing Neo4j before the move costs at most one day of user data, plus the time to load the films again.
- A later wish for real graph algorithms (community detection, long paths) would need another tool.

## Alternatives considered

- **Keep Neo4j.** No work now, but an unsupported database without backup stays in the path of every request.
- **Neo4j Enterprise.** Has backups and a cluster, but its licence does not allow redistribution.
- **A graph extension for PostgreSQL.** Keeps most of the Cypher, but it is one more component that the platform does not offer.

## Related

ADR 0001. [ARCHITECTURE.md](../ARCHITECTURE.md), "Where Cinova departs from the platform".
