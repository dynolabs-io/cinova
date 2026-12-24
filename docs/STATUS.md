# Status — what's built vs design

> **WHAT**: Snapshot of what's actually shipped today vs the target shape in [ARCHITECTURE.md](ARCHITECTURE.md). Refreshed on every code-complete PR. Live work + open backlog live in [ledger/TRACKER.md](ledger/TRACKER.md).
> **AUTHORITY**: 📐 PERMANENT-refreshable. Each section dated; when reality drifts from this doc, fix the doc.
> **AS-OF**: 2026-05-23, except the rows marked with a later date

## Pillars at a glance

| Pillar | State | Notes |
|---|---|---|
| Backend API | 🟡 Shipped, on a test environment | 2026-12-24: the current version runs on a test environment, without films (no TMDB key). The old installation is switched off since May 2026 (#107) and gets no new images. |
| iOS pipeline (`ios.yml`) | 🟡 Built, needs a release run | macOS-native build → archive → IPA → altool → TestFlight → assign to Founders, started by hand since 2026-12-24. Bundle ID, push capability and profile are made through the API. The certificate comes from the secrets since December 2026, not proven by a release yet. The last run that succeeded was number 21, on 2026-05-23. The two runs on 2026-06-02 failed. |
| iOS app — CI sim launch + tab bar | 🟢 VERIFIED-PARTIAL | Screenshot at `docs/walks/2026-05-21-cinova-build14-launch.png` proves app launches without native crash + tab bar renders. iPhone-device install confirmation in #106. |
| Android app | 🟡 Builds, never started | 2026-12-24: the first build outside Expo's service, for 64-bit ARM, signed with the public debug key. Not started on a phone or an emulator. Push needs a Firebase project, a store build a signing key and an app bundle (#111). |
| Ingestion (TMDB delta) | 🟡 Shipped as a daily CronJob of the chart. Waits for the TMDB key on the test environment. |
| Ingestion (TMDB bulk) | 🟡 Shipped as a weekly CronJob of the chart; the first load can be started by hand. Waits for the TMDB key. |
| Ingestion (Wikidata influence graph) | 🟢 Shipped — director influences + TV award/critic data. |
| Catalogue in PostgreSQL | 🟡 2026-12-24: the code runs on PostgreSQL and Valkey alone ([ADR 0002](adr/0002-graph-moves-to-postgresql.md)). Not yet loaded with the real catalogue in an installation. |
| Ingestion (Axon enrichment) | 🟢 Shipped — nightly theme/mood extraction via Axon. |
| Ingestion (vertical trailers) | 🟡 Shipped as a daily CronJob of the chart, pulls portrait YouTube keys. Waits for the YouTube key. |
| CinovaScore | 🟢 Shipped — computed when a title is loaded; the influence of directors counts since [ADR 0004](adr/0004-one-score-formula.md) and shows after the next full load. |
| Per-user scoring profile | 🟢 Shipped — Mainstream / Cinephile / Arthouse / Blockbuster / AwardSeason presets. |
| Mobile auth | 🟢 Shipped — anonymous → registered with session migration. |
| Mobile home + discover (reels) | 🟢 Shipped — vertical trailer feed, 21 titles per founder fix-train (commits 5f240fd, 7d865f9, ca307a1, 180f453). |
| Mobile movie/TV detail | 🟡 Shipped with known bugs — see open issues #78, #80, #94. |
| Mobile search (NL) | 🟢 Shipped — Axon turns the request into a filter. |
| Mobile AI chat | 🟡 Shipped with known quality gaps — see #84 (country hardcoded), #82 (voice input pending). |
| Mobile watchlist | 🟢 Shipped — save / rate / dismiss persisted server-side. |
| Push notifications | 🟡 2026-12-23: code written, never delivered to a phone. Needs an APNs key in the Expo account, and for Android a Firebase project (#49). |
| Streaming deep links | 🟡 Shipped with bugs — provider icons + open-in-app regressions (#90, #91, #46). |
| Monetisation (AdMob + RevenueCat) | 🔴 2026-12-23: unused stubs, no SDKs installed (#50, #51, #52). |
| Affiliate deep links | 🔴 2026-12-23: not started (#53). |
| Google Cast / Chromecast | 🔴 Parked — #45. |
| App Store / Play Store submission | 🔴 In progress — #54, #55, #57. The workflow with Expo's build service (#73) is retired. |

## Backend modules — coverage vs design

| Package | Purpose | State |
|---|---|---|
| `internal/auth` | JWT sessions, anon + registered | 🟢 |
| `internal/chat` | AI chat session + history | 🟡 (quality gaps in #84) |
| `internal/config` | Env-based config | 🟢 |
| `internal/enrichment` | Axon theme/mood extraction | 🟢 |
| `internal/graph` | Films, shows, people, and what users do with them | 🟢 |
| `internal/handlers` | HTTP handlers (movie, person, chat, scoring, …) | 🟢 |
| `internal/langflow` | Langflow workflow engine | 🟡 (integration shipped, walk-coverage thin) |
| `internal/langfuse` | LLM call tracing | 🟢 |
| `internal/notify` | Push notifications (daily run, Expo client) | 🟡 (tested, never delivered to a phone) |
| `internal/models` | Shared types | 🟢 |
| `internal/owner` | Who acts: an account or an anonymous session | 🟢 |
| `internal/scoring` | CinovaScore | 🟢 |
| `internal/search` | Request → checked filter → fixed query | 🟢 |
| `internal/store` | PG + Valkey | 🟢 |
| `internal/streaming` | Watch providers + deep links | 🟡 (#46, #90, #91) |
| `internal/telemetry` | JSON log, traces and metrics over OTLP | 🟡 (tested, never sent to the collector of a cluster) |
| `internal/tmdb` | TMDB client | 🟢 |
| `internal/wikidata` | Wikidata SPARQL | 🟢 |
| `internal/workflow` | Workflow orchestration | 🟢 |
| `internal/youtube` | Vertical-trailer fetch | 🟢 |

## Mobile routes — coverage vs design

| Route | State |
|---|---|
| `(tabs)/index` Home | 🟢 |
| `(tabs)/discover` Reels | 🟢 (post fix-train) |
| `(tabs)/search` | 🟢 |
| `(tabs)/watchlist` | 🟢 |
| `(tabs)/profile` | 🟢 |
| `auth/login`, `auth/signup` | 🟡 (back-nav missing #85) |
| `movie/[id]` | 🟡 (#78, #80, #94) |
| `person/[id]` | 🟡 (#78) |
| `tv/[id]` | 🟡 (new, uses the screen of `movie/[id]`, not walked) |

## Open-issue snapshot (as of 2026-05-23)

| Category | Count |
|---|---|
| Total open | ~44 |
| `status/in-progress` | 7 |
| `status/uat` | 19 |
| `status/completed` (awaiting user verification) | 7 |
| `status/blocked-ext` | 1 |
| Untriaged | ~12 |
| `area/mobile` | 34 |
| `area/backend` | 8 |
| `area/data` | 7 |
| `area/infra` | 4 |
| `area/ci-cd` | 3 |

Live, machine-current snapshot lives in [ledger/TRACKER.md](ledger/TRACKER.md).

## Major changes since prior STATUS (2026-05-21 → 2026-05-23)

- **Repo transferred** `foundrylab-app/cinova` → `dynolabs-io/cinova` (#100). `foundrylab-app` org deleted.
- **iOS pipeline retooled** off EAS → vcard-sibling pattern: macOS-native build + archive + altool + Maestro gate (#101 + #102).
- **TestFlight build 14 LIVE** (#105 ASC record created, #106 install walk pending).
- **Bundle ID changed**: `io.openova.cinova` → `io.dynolabs.cinova` (any existing TestFlight installs under the old ID are invalidated).
- **GHCR path migrated**: `ghcr.io/foundrylab-app/cinova/*` → `ghcr.io/dynolabs-io/cinova/*`; `openova-private` Flux manifests cutover in `openova-io/openova-private#163`.

## Known gaps vs target architecture

- **No manifests in this repository.** On purpose: the chart belongs to the platform ([ADR 0005](adr/0005-installed-by-the-platform.md)).
- **No CHANGELOG.** Per user-global §11 rule 8, GitHub commit history + PRs are the changelog.
- **Maestro flows are smoke-only today.** `.maestro/01-launch.yaml` proves the app boots + tab bar renders. Per-pillar flows (Reels / Discover / Search / Watchlist / Profile) are scheduled to land incrementally — each per-pillar PR adds its own Maestro flow and references it from `.maestro/00-all.yaml`.
- **Bundle ID changed 2026-05-21**: `io.openova.cinova` → `io.dynolabs.cinova` (issue #100). Any existing TestFlight installs under the old ID are invalidated; first TestFlight under the new ID is `ios.yml` run #1 after the new ASC record is created.
