# Architecture

> **WHAT**: How Cinova is built — components, surfaces, data flow, computation.
> **AUTHORITY**: 📐 Canon. If something in code contradicts this doc, fix the doc OR fix the code — don't let drift compound.
> **POINTER**: Engineering principles live in [PRINCIPLES.md](PRINCIPLES.md) and `~/.claude/CLAUDE.md` (user-global). DoD lives in [DOD.md](DOD.md).

## What Cinova is

Cinova is a mobile-first AI-powered movie and TV discovery app. The product surfaces:

- **CinovaScore** — audience, critics, awards, director influence and box office in one number, 0–100.
- **Natural-language search** — ask "a slow-burn thriller set in Scandinavia" and get results. Axon (Claude) turns the request into a filter: genres, topics, people, years and so on.
- **Influence Graph** — who influenced which director, sourced from Wikidata, connecting Kubrick to his descendants, Kurosawa to his.
- **AI Enrichment** — themes, moods, and discovery tags extracted by Claude (via Axon) from plot summaries.
- **Streaming Availability** — real-time watch-provider data with deep links to apps and JustWatch fallback.

## Tech stack

| Layer | Technology |
|---|---|
| Backend API | Go 1.23, modular monolith |
| Database | PostgreSQL 16, for the films as for the users ([ADR 0002](adr/0002-graph-moves-to-postgresql.md)) |
| Cache | Valkey (Redis-compatible) |
| AI gateway | Axon, behind the model gateway of the platform. The models are settings (`AXON_*_MODEL`) |
| Data sources | TMDB API v3 + Wikidata SPARQL + YouTube (vertical trailers); without a key of TMDB: Wikidata, Wikipedia, TVmaze, YouTube ([ADR 0006](adr/0006-open-sources-without-a-key.md)) |
| Mobile | React Native 0.81 + Expo SDK 54 (expo-router) |
| Infrastructure | The OpenOva platform: Kubernetes, Flux, PostgreSQL, secrets, model gateway |
| Container registry | GHCR (`ghcr.io/dynolabs-io/cinova`) |
| Deploy target | An Organization on a Sovereign, with the chart `bp-cinova` ([ADR 0005](adr/0005-installed-by-the-platform.md)) |
| iOS distribution | TestFlight via App Store Connect (no Expo Go) — built on GitHub-hosted `macos-latest` runners |
| Mobile bundle ID | `io.dynolabs.cinova` (iOS + Android) |

## Repository layout

```
cinova/
├── backend/                        # Go backend (API server + ingestion pipeline)
│   ├── cmd/
│   │   ├── api/                    # HTTP API server entrypoint
│   │   └── ingestion/              # Data ingestion pipeline entrypoint
│   ├── internal/
│   │   ├── auth/                   # JWT sessions, anonymous + registered users
│   │   ├── chat/                   # AI chat session state + history
│   │   ├── config/                 # Environment-based configuration
│   │   ├── enrichment/             # Axon AI theme/mood extraction
│   │   ├── graph/                  # Films, shows, people, and what users do with them
│   │   ├── handlers/               # HTTP handlers (movie, person, chat, etc.)
│   │   ├── langflow/               # Langflow integration (workflow engine)
│   │   ├── langfuse/               # Langfuse tracing for LLM calls
│   │   ├── models/                 # Shared domain types
│   │   ├── notify/                 # Push notifications (daily run)
│   │   ├── owner/                  # Who acts: an account or an anonymous session
│   │   ├── scoring/                # CinovaScore computation
│   │   ├── search/                 # NL search → checked filter
│   │   ├── store/                  # Schema, accounts, sessions, chats, devices; Valkey
│   │   ├── streaming/              # Watch-provider data + deep links
│   │   ├── telemetry/              # Log lines, traces and metrics
│   │   ├── tmdb/                   # TMDB API client
│   │   ├── wikidata/               # Wikidata SPARQL client
│   │   ├── workflow/               # Workflow orchestration
│   │   └── youtube/                # YouTube vertical-trailer ingestion
│   ├── Dockerfile                  # API server image
│   ├── Dockerfile.ingestion        # Ingestion pipeline image
│   └── go.mod
├── mobile/                         # React Native + Expo mobile app
│   ├── app/                        # Expo Router file-based routes
│   │   ├── (tabs)/                 # Tab navigator routes
│   │   ├── auth/                   # Login + signup
│   │   ├── movie/                  # Movie detail
│   │   ├── person/                 # Person detail
│   │   └── tv/                     # Show detail, uses the movie screen
│   ├── components/                 # Shared UI components (+ `ui/` primitives)
│   ├── services/                   # API + analytics clients
│   ├── store/                      # Client state (auth, watchlist, etc.)
│   ├── constants/                  # Theme + constants
│   ├── types/                      # TypeScript types
│   ├── assets/                     # Fonts, images
│   ├── store-assets/               # App-store metadata (privacy policy, icons)
│   └── package.json
├── catalog/                        # Static catalog assets (vertical-trailers.html)
└── data-samples/                   # Reference JSON samples
```

> This repository tests the backend and builds its two images. The chart that installs them is `bp-cinova`, a Blueprint of the platform ([ADR 0005](adr/0005-installed-by-the-platform.md)).

## Runtime topology

> Source: previously the "Architecture" + "CI/CD Pipeline" sections of `README.md` (merged here on 2026-05-21).

```
┌──────────────────────────────────────────────────────────┐
│                   Mobile App (Expo)                      │
│  Home  │  Discover  │  Search  │  Watchlist  │  Profile  │
└─────────────────────────┬────────────────────────────────┘
                          │ HTTPS / JWT
                          ▼
┌──────────────────────────────────────────────────────────┐
│                        Go API                            │
│                                                          │
│  /auth/*   /trending   /recommend   /search              │
│  /movie/*  /tv/*       /me/*        /person/*            │
│                     │                                    │
│          ┌──────────┴──────────┐                         │
│          ▼                     ▼                         │
│    PostgreSQL                Valkey                      │
│    (films, scores,           (search 1h,                 │
│     ratings, watchlists,      trending 15m,              │
│     accounts, sessions,       home 15m)                  │
│     chats, push)                                         │
└──────────────────────────────────────────────────────────┘
           ▲
           │  Axon (Claude)
           │  request → search filter
           │  Theme/Mood extraction
           ▼
┌──────────────────────────────────────────────────────────┐
│              Go Ingestion (background)                   │
│                                                          │
│  TMDB bulk + delta ► titles, people, providers           │
│  Wikidata SPARQL ──► awards, influences                  │
│  Theme extraction ─► themes, moods, texts (via Axon)     │
│  Vertical trailers ► YouTube portrait keys               │
│  Notifications ────► Expo push service (daily)           │
└──────────────────────────────────────────────────────────┘
```

GitOps:

```
┌──────────────────────────────────────────────────────────┐
│  Our own runner, for each pull request                   │
│  every change → key-check.yml                            │
│  backend/**  → backend-ci.yml: vet + tests               │
│  mobile/**   → ci.yml: tsc + lint + bundle               │
│  GitHub Actions (dynolabs-io/cinova)                     │
│  backend/**  → tests → build → push GHCR                 │
│  native side → ios-build-iogrid.yml: archive, not signed │
│  by hand     → ios.yml: macos-latest                     │
│                  │ prebuild → patch Podfile              │
│                  │ → sim build + Maestro E2E gate        │
│                  │ → archive → IPA → altool TestFlight   │
│                  │ → ASC: assign build to "Founders"     │
│                     ▼                                    │
│  OpenOva: chart bp-cinova with tag + digest of an image  │
│    api, ingestion CronJobs, valkey; PostgreSQL is bound  │
└──────────────────────────────────────────────────────────┘
```

Manual fallback workflow: `asc-assign-build.yml` re-assigns a specific CFBundleVersion to the "Founders" beta group (used when the post-upload assignment in `ios.yml` was skipped because the build hadn't finished ASC processing).

## Where Cinova departs from the platform

The platform's list of supported technologies decides. These are not on it:

| What | Why | Until |
|---|---|---|
| Temporal | Old installation only, switched off | The code for it goes ([ADR 0003](adr/0003-schedules-without-temporal.md)) |
| Own passwords and tokens | Built before the platform's sign-in | Before the first real users: Keycloak |
| React Native with Expo | One code base for iOS and Android. The platform's list covers web consoles, not phone apps | Stays |

## Data

One PostgreSQL database. Each program creates the tables when it starts, and locks none of them when nothing has to change (`internal/store`).

| Tables | What they hold | Who writes them |
|---|---|---|
| `titles`, `title_search`, `genres`, `tags`, `people`, `awards`, `providers`, `influences`, `full_loads`, and the links `title_*` | The catalogue, and how far a full load came. All of it can be loaded again | Ingestion |
| `user_titles`, `scoring_profiles` | Ratings, watchlists, dismissals, scoring profiles | API |
| `users`, `anonymous_sessions`, `refresh_tokens`, `chat_messages`, `push_*`, `streaming_checks` | Accounts, sign-ins, conversations, notifications | API and the notification run |

- A film and a show can have the same TMDB number: `media_type` and `tmdb_id` together name a title.
- `source` is `open` for a title that the open sources described, and empty for one of TMDB. Nobody tells where an open title can be seen: it counts as available in every country, and the app says that it is not known. What TMDB tells replaces it.
- A picture is a path of TMDB or a whole address. One that ends in `#poster` is a video frame with the poster in its middle.
- What Go prepares for the search (lower case, without accents) is stored with the title.
- An action holds the row of the account or session it belongs to. So a merge or a deletion at the same moment neither loses nor leaves anything (`internal/owner`).

## CinovaScore — computation

> Source: previously the "CinovaScore" section of `README.md` (merged here on 2026-05-21). Glossary terms for `Bayesian rating`, `graph prestige`, and the score tiers live in [GLOSSARY.md](GLOSSARY.md).

CinovaScore is a 0–100 quality signal that replaces raw star ratings.

```
bayesian = (v * R + m * C) / (v + m)
score    = (audience * 0.40 + critics * 0.25 + awards * 0.20 + influence * 0.10 + boxOffice * 0.05) * 100
```

The only formula is `backend/internal/scoring` ([ADR 0004](adr/0004-one-score-formula.md)). Each signal is between 0 and 1.

Where:

- `v` = vote count (from TMDB)
- `R` = vote average 0–10 (from TMDB)
- `m` = minimum-votes threshold (1000) — low-vote titles regress toward the mean
- `C` = corpus mean rating (6.5)
- `audience` = `bayesian / 10`
- `critics` = mean of the known scores of Rotten Tomatoes, Metacritic and IMDb; the audience signal when none is known
- `awards` = the best award or nomination (60%) and the number of wins (up to 40%); 0.5 when nothing is known, and for all shows
- `influence` = how many people the most influential director of the title influenced, relative to the most influential director in the catalogue. A step after the full load adds it, because it needs the whole catalogue
- `boxOffice` = revenue against budget; 0.5 when unknown, and for all shows

The Bayesian adjustment prevents a film with 12 votes averaging 10.0 from outranking *The Godfather*. The influence signal rewards the works of directors who influenced many others.

When Wikidata does not answer, nobody knows all critics and awards of a title, and without them it would get another score. So a stored title keeps its score until a load gets an answer, and only a new title gets one from what is known. When Wikidata has too many questions, no worker of the load asks until the time that it names: the titles wait for at most two minutes at once and half of the load in all, or go without. An outage must not make days of a load: when its three workers together lost more than a minute without one answer in between, the titles go without for five minutes, then the load tries again. The same holds for the plots, for which a load never waits (`cmd/ingestion/wiki.go`).

Score tiers and per-user scoring-profile presets (Mainstream / Cinephile / Arthouse / Blockbuster / AwardSeason) are listed in [GLOSSARY.md](GLOSSARY.md).

## API surface

> Source: previously the "API Reference" section of `README.md` (merged here on 2026-05-21). All endpoints require `Authorization: Bearer <jwt>` unless explicitly marked `None`.

### Auth

| Method | Path | Auth | Description |
|---|---|---|---|
| `POST` | `/api/v1/auth/anonymous` | None | Token for the device's anonymous session, created on first use ([ADR 0001](adr/0001-anonymous-session-follows-device.md)) |
| `POST` | `/api/v1/auth/signup` | Anon JWT | Register + migrate anonymous session. 409 if the email has an account, 503 like the sign-in |
| `POST` | `/api/v1/auth/login` | None | Email/password login. 429 after ten wrong passwords for an account, for up to 15 minutes; 503 if too many people sign in at the same moment |
| `POST` | `/api/v1/auth/refresh` | Refresh token | Rotate refresh token |
| `POST` | `/api/v1/auth/logout` | Refresh token | End this sign-in |

### Discovery

| Method | Path | Description |
|---|---|---|
| `GET` | `/api/v1/trending?type=movie\|tv\|all&country=US` | Trending by country |
| `GET` | `/api/v1/recommend?type=movie\|tv\|all&limit=20` | Personalised recommendations |
| `GET` | `/api/v1/search?q=...` | Natural-language AI search. 429 after 30 searches of an account or an anonymous session in a minute |
| `GET` | `/api/v1/movie/{id}?country=US` | Full movie detail + streaming |
| `GET` | `/api/v1/tv/{id}?country=US` | Full TV-show detail + streaming |
| `GET` | `/api/v1/movie/{id}/similar?country=US&limit=20`, `/api/v1/tv/{id}/similar` | Films like a film, shows like a show, without those the caller rated, saved or dismissed |
| `GET` | `/api/v1/person/{id}` | Director/actor detail + filmography |
| `GET` | `/api/v1/discover/mosaic?country=US&page=1&genre=&theme=&mood=&provider=` | Discover grid, filters optional |
| `GET` | `/api/v1/home?country=US` | Home feed: personalised rows when signed in, editorial rows otherwise |
| `GET` | `/api/v1/award/{wikidata_id}/winners` | Films that won, or were nominated for, an award |

### User

| Method | Path | Description |
|---|---|---|
| `GET` | `/api/v1/me/watchlist?type=all&status=saved` | User watchlist |
| `POST` | `/api/v1/me/rate` | Rate content (1–10) |
| `DELETE` | `/api/v1/me` | Delete the account and all its data |
| `POST` | `/api/v1/me/save` | Save to watchlist |
| `POST` | `/api/v1/me/dismiss` | Dismiss from recommendations |
| `POST` | `/api/v1/me/push-token` | Register a device for push notifications, or update its region and settings |
| `DELETE` | `/api/v1/me/push-token` | Remove a device, sent before signing out |
| `POST` | `/api/v1/me/chat/stream`, `/api/v1/me/chat` | One message to the AI, at most 500 characters, answered as a stream or at once. 429 after 30 messages of an account or an anonymous session in ten minutes |
| `POST` | `/api/v1/me/stt` | Writes down a recording. 429 after 30 recordings of an account or an anonymous session in ten minutes, 503 without a provider |
| `GET` | `/api/v1/me/chat/sessions` | The caller's past AI conversations |
| `GET` | `/api/v1/me/chat/sessions/{conv_id}/messages` | Messages of one conversation |

### Infrastructure

| Method | Path | Description |
|---|---|---|
| `GET` | `/healthz` | Liveness probe |
| `GET` | `/readyz` | Readiness (DB + cache check) |

## Push notifications

`ingestion --mode=notify` runs once a day at 17:00 UTC. A CronJob of the chart starts it.

1. For every movie on the watchlist of someone with alerts on, it asks TMDB which services offer it and compares that with the last check (`streaming_checks`). The first check of a movie only records what is there.
2. A new subscription service becomes one alert per device in `push_alerts`. An offer that is free, with ads, for rent or for sale does not. The catalogue is updated first, so the movie page already shows the service. A service that was missing for less than 14 days, or another plan of a known one ("Netflix Standard with Ads"), is not new. If the last check is 14 days old or more, the run only records what is there.
3. Devices that opted in get one recommendation a week.
4. Alerts go out through the Expo push service, at most three per device for streaming, or one summary when there are more. After 15 minutes the run reads the delivery receipts and removes devices that are gone. Alerts that were not sent or not delivered are retried for three days, so an alert can arrive twice in rare cases. Alerts that wait for one person are dropped when someone else signs in on the phone.

Movies only: the run does not check the TV shows on a watchlist. There are no "leaving soon" alerts, because TMDB does not say when a title leaves a service.

The app asks for permission after the first saved movie, never at launch.

## Logs, traces and metrics

`internal/telemetry` does all of it, as a library in the process. The programs write their log to standard output, one JSON object per line, and send traces and metrics over OTLP (gRPC) to the OpenTelemetry Collector of the cluster if `OTEL_EXPORTER_OTLP_ENDPOINT` is set. Nothing scrapes them: there is no `/metrics`.

| What | Where from | Name |
|---|---|---|
| Requests | API, without the probes | Span `GET /api/v1/movie/{id}`; `http.server.request.duration` by route pattern, method, status class, and `cinova.cache` where the answer has `X-Cache`. A request that fails because the person left has the status and the class 499 and is no error. The app gives up after 15 seconds, so many of them mean that Cinova hangs |
| Calls to the model | Chat, search, enrichment | Span `model <kind>`; `cinova.model.call.duration` by kind and outcome (the status, `timeout`, `cancelled`, `unreachable`, or `broken` for a stream that ends in a failure), with waiting and repeating; `cinova.model.slot.wait`, the waiting for `AXON_MAX_CALLS` |
| Services outside | TMDB, Wikidata, YouTube, Expo and others | Span with host and status |
| PostgreSQL | Statements inside a traced request or title | Span `postgresql` with the statement, `$1` where a value goes; `db.client.connection.count` and `.max`, `cinova.db.pool.waits`, which also counts the waiting for a new connection to open |
| Jobs | One title of a load | Span `title` with the TMDB number |
| Jobs | Every run except `worker` | `cinova.job.duration` by mode and outcome, `cinova.job.last_success.timestamp` by mode, `cinova.job.titles` by mode and outcome for full, delta, open, enrich-only and vertical-trailers |

- **Nobody waits for the collector.** Spans go through a queue with a fixed size and are dropped when it is full. If the collector is away, the log says so at most every ten minutes. A program waits up to five seconds at its end to send the rest.
- **One trace in four is kept.** `OTEL_TRACES_SAMPLER` and `OTEL_TRACES_SAMPLER_ARG` change that. Every trace begins in Cinova: what a client sends as a trace is not read, and no service gets ours.
- **Nothing says who somebody is or what they typed.** Spans and metrics have only the attributes that the package names. An address is shown without its path and query, a route by its pattern, and an error without the parts that can quote a value. Tests hold this for the log too.

## Caching strategy

| Surface | TTL | Store |
|---|---|---|
| Search results | 1h | Valkey |
| Trending feed | 15m | Valkey |
| Home, and the names of its editorial rows per country | 15m | Valkey |
| Movie/TV detail | request-scope | none (PostgreSQL queries) |
| Provider data | Replaced for one country when a title is loaded (trending ones daily): an offer that ended goes then, unless TMDB names no offer in any country, which it also does by mistake. The notification run replaces it only for a film with a new subscription service | PostgreSQL |
