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
- The chart `bp-cinova` installs them. It is a Blueprint of the platform and belongs into the platform's repository. It is handed over and not merged there yet. Until its first release, test versions come from the branch `ops/chart` of this repository, which is never merged.
- In a release the platform builds and signs both images itself from a commit of this repository, and the chart holds their tag **and digest**. A new version of Cinova is a new version of the chart. The test environment sets repository, tag and digest, and `imagesFrom: ghcr.io`, to run the images that this repository publishes.
- PostgreSQL, secrets and the models come from the platform: a binding, its secret store, its model gateway.

## Consequences

- A push to `main` no longer changes a running installation. Going back means putting the earlier images or the earlier chart back.
- No token of this repository can write into another one. `OPENOVA_PRIVATE_PAT` is no longer used and can be deleted.
- The old installation gets no new images. If it is ever wanted again, it is installed anew with the chart. Whether its accounts, ratings and watchlists are still wanted is open (#107); until then what is left of its data stays where it is.
- The app still has the address of the old installation as its default (`mobile/constants/api.ts`). It changes when Cinova has its public address.
- A change that needs a new setting needs two pull requests, one here and one for the chart. The program must run without the setting until then.

## Alternatives considered

- **A new token, and the step stays:** it would update an installation that nobody runs.
- **The chart in this repository:** the platform checks, signs and releases its Blueprints together, so a second copy here would drift apart.
