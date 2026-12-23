# 0003 — Schedules run as CronJobs, Temporal is optional

| | |
|---|---|
| Status | Accepted |
| Date | 2026-12-23 |
| Author | claude-cinova |

## Context

Temporal starts the loading of films, the enrichment, the notifications and the copy of the user data. Each is one activity that runs the ingestion program once, without retries. A run that is cut off starts from the beginning. The API uses Temporal for chat answers if it is configured, and answers directly if not.

Temporal is a service with its own database. For this use it does what a Kubernetes CronJob does.

## Decision

New installations run each schedule as a CronJob that starts `ingestion --mode=<mode>`. `TEMPORAL_ADDRESS` stays empty and there is no ingestion worker.

`--mode=worker` and its schedules stay in the code for the existing installation. They go when that installation goes.

## Consequences

- Two services less to run: Temporal with its database, and the worker.
- A failed run shows as a failed Job.
- An evicted full load starts again from the beginning, as before. Continuing where it stopped is work in the ingestion program, not in the scheduler.
- Chat answers have no automatic retry after a crash of the API.
- Every new schedule must be added in two places until the old installation is gone: `cmd/ingestion/worker.go` and the chart.

## Alternatives considered

- **Install Temporal beside Cinova.** Keeps one way for both installations, but costs a service and a database for five calls a day.
- **A timer inside the API.** No extra objects, but two API instances would both start the job.
