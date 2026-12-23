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

RESULT-OF-THE-PROOF: numbers of the comparison, and the commit that holds its code.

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
