# 0004 — One formula for the CinovaScore

| | |
|---|---|
| Status | Accepted |
| Date | 2026-12-24 |
| Author | claude-cinova |

## Context

The code has four formulas for one score:

| Where | Formula | Used |
|---|---|---|
| `scoring.ComputeFullScore`, when a title is loaded | audience 0.40, critics 0.25, awards 0.20, director influence 0.10, box office 0.05 | Every load. The influence is always 0: a later step was to add it |
| That later step, a query in the graph | audience 0.65, awards 0.20 by another rule, influence 0.10, no critics, no box office | Fails on every run since March 2026: it calls a function that Neo4j does not have. The error is only a warning in the log |
| `--mode=score-recompute` | the first one without critics | By hand only |
| `ARCHITECTURE.md` and `scoring.ComputeCinovaScore` | audience 0.8, influence 0.2 | Not any more |

So the influence of directors, one of the ideas behind Cinova, does not count. The failing step also added up the directors of a title, one point each: an anthology by thirty unknown directors would have beaten every film by Hitchcock.

## Decision

- `backend/internal/scoring` is the only place with a formula, and `DefaultWeights` are the only weights of the stored score. They stay as they are.
- A title is stored with its score without influence (`base_score`). After a full load one step adds the influence: the number of people whom the most influential director of the title influenced, relative to the most influential director in the catalogue. That gives up to 10 points, by the weight in `DefaultWeights`. Loading a title again keeps its influence points.
- If that step fails, or Wikidata does not give the influences, the run fails. The CronJob repeats it, without loading the loaded titles again.
- The other three formulas are removed.

## Consequences

- Scores rise by up to 10 points for titles of influential directors. Most titles stay as they are. The order of lists changes a little.
- A title that is new in the nightly load gets its influence points with the next full load.
- In a database from before March 2026 a score can already contain influence. A full load puts it right.
- The influence is relative to the most influential director in the catalogue, so it can move when influences are added.
- Limits such as "score above 60" in recommendations let a few more titles through.

## Alternatives considered

- **Repair the query in the graph.** Every score would have changed once a week to a formula without critics, and back at the next nightly load.
- **Compute everything again after each load.** Also right, but it needs all signals stored a second time. The influence is the only signal that needs the whole catalogue.

## Related

- [ADR 0002](0002-graph-moves-to-postgresql.md): the move takes over this one step
