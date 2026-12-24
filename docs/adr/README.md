# Architecture Decision Records

> **WHAT**: Append-only log of architectural decisions. One file per decision.
> **AUTHORITY**: 🏛️ HISTORICAL — past decisions are immutable. Superseding a decision means writing a new ADR that references the old one.

## Index

| ADR | Title | Status |
|---|---|---|
| [0001](0001-anonymous-session-follows-device.md) | Anonymous session follows the device | Accepted |
| [0002](0002-graph-moves-to-postgresql.md) | The graph moves to PostgreSQL, after a proof | Done |
| [0003](0003-schedules-without-temporal.md) | Schedules run as CronJobs, Temporal is optional | Accepted |
| [0004](0004-one-score-formula.md) | One formula for the CinovaScore | Accepted |
| [0005](0005-installed-by-the-platform.md) | Cinova is installed by the platform | Accepted |

An ADR on TMDB and Wikidata as canonical sources should be retroactively written before the next data-source change.

## When to write an ADR

Open a new file `NNNN-<slug>.md` (next-free numeric prefix) when:

- A CinovaScore parameter changes (Bayesian prior `m`, corpus mean `C`, blend ratio).
- A new data source is added (today: TMDB, Wikidata, YouTube).
- A new persistence layer is added or an existing one's role changes.
- A mobile architectural change affects multiple routes (state-management, routing-library swap).
- A security model changes (auth flow, secret store, identity provider).
- The way Cinova is installed changes (today: [ADR 0005](0005-installed-by-the-platform.md)).

## ADR template

```markdown
# NNNN — <Title>

| Status | Accepted / Superseded by NNNN |
| Date | YYYY-MM-DD |
| Author | <handle> |

## Context

<What was the situation that prompted this decision?>

## Decision

<What did we decide, in one paragraph?>

## Consequences

<What does this enable? What does it foreclose? What new risks does it create?>

## Alternatives considered

<List the realistic alternatives and why each was rejected.>

## Related

<Links to issues, PRs, prior ADRs.>
```

Once an ADR is merged with `Status: Accepted`, do not edit it. Superseding requires a new ADR that references the old one and the old one's status flips to `Superseded by NNNN`.
