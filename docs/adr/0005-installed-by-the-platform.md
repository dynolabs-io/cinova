# 0005 — Cinova is installed by the platform

| | |
|---|---|
| Status | Accepted |
| Date | 2026-12-24 |
| Author | claude-cinova |

## Context

After each build, a step of `backend.yml` wrote the new image tags into a private repository, and Flux rolled them out on one old cluster. That installation is switched off since May 2026 (#107), the token of the step has expired, and every build ended red. Nobody uses the old installation, and the platform does not need it any more.

Every product with a server part is now installed from the catalog of OpenOva.

## Decision

- This repository tests the backend and publishes its two images. It installs nothing.
- The chart `bp-cinova` installs them. It is a Blueprint of the platform and lies in the platform's repository. Until its first release there, test versions come from the branch `ops/chart` of this repository, which is never merged.
- An installation names the tag **and the digest** of both images. A new version reaches it when somebody changes these values.
- PostgreSQL, secrets and the models come from the platform: a binding, its secret store, its model gateway.

## Consequences

- A push to `main` no longer changes a running installation. Going back means putting the earlier tag and digest back.
- No token of this repository can write into another one. `OPENOVA_PRIVATE_PAT` is no longer used and can be deleted.
- The old installation gets no new images. If it is ever wanted again, it is installed anew with the chart.
- A change that needs a new setting needs two pull requests, one here and one for the chart. The program must run without the setting until then.

## Alternatives considered

- **A new token, and the step stays:** it would update an installation that nobody runs.
- **The chart in this repository:** the platform checks, signs and releases its Blueprints together, so a second copy here would drift apart.
