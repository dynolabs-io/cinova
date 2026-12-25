# Security

> **WHAT**: Threat model, secrets policy, and identity model for Cinova.
> **AUTHORITY**: 📐 Canon. Privacy policy (user-facing, store-required) lives at `mobile/store-assets/privacy-policy.md` and is the source served to Apple/Google reviewers — keep this doc and that document consistent.
> **POINTER**: Going back to an older version is in [RUNBOOKS.md](RUNBOOKS.md), replacing a secret in the README of the chart `bp-cinova` (in the repository of the platform, once the chart is merged there). Engineering rule "secrets are not committable" in [PRINCIPLES.md](PRINCIPLES.md).

## Identity model

Cinova has two identity tiers; both are JWT-backed.

| Tier | Created when | Persistence | What they can do |
|---|---|---|---|
| **Anonymous session** | App first launch (mobile auto-issues `POST /api/v1/auth/anonymous`) | Local device storage; server-side a row in `anonymous_sessions` | Save, rate, dismiss content. Recommendations personalise to their interaction history. |
| **Registered user** | `POST /api/v1/auth/signup` with email + password | A new row in `users`. The sessions of the device are merged into it | Everything above + cross-device sync via login. |

Tokens:

- **Access JWT** — short-lived (15 min), signed with `JWT_SECRET` (HS256).
- **Refresh token** — long-lived (30 days), exchanged for a new one on every `/auth/refresh` call. The old one is revoked when the new one is first used ([ADR 0001](adr/0001-anonymous-session-follows-device.md)). `/auth/logout` revokes both.

At signup and login the server moves the watchlist, ratings and chat history of every open anonymous session of the device to the account ([ADR 0001](adr/0001-anonymous-session-follows-device.md)).

Chat messages are always read with their owner (`user_id`, or the session for anonymous callers). `conv_id` comes from the client and never grants access.

## Data classification

| Data | Sensitivity | Storage | Notes |
|---|---|---|---|
| Email + password hash | High | PostgreSQL `users` table | Passwords stored as bcrypt hash; never logged. |
| Watchlist, ratings, dismissals | Medium | PostgreSQL `user_titles` | Tied to the account, or to the anonymous session. |
| Anonymous session UUID | Low | Device local + PostgreSQL `anonymous_sessions` | Random UUIDv4. |
| Country preference | Low | Device local; PostgreSQL `push_devices` if notifications are on | ISO 3166-1 alpha-2. The app sends it with each request that needs it. |
| Push token | Medium | PostgreSQL `push_devices` | One per device, removed on logout. Sent to the Expo push service with the movie title. |
| Search history | Low | Valkey (1h TTL) + Langfuse traces | Used to improve NL search quality. |
| AI chat history | Medium | PostgreSQL (chat sessions table) + Langfuse traces | Linked to `user_id`. Deleting an account does **not** reach Langfuse, Temporal (its history holds the chat request until its retention ends) or Langflow: leave `LANGFUSE_URL`, `TEMPORAL_ADDRESS` and `LANGFLOW_URL` empty wherever real people use the app. |
| TMDB IDs, movie/TV metadata | Public | PostgreSQL | Sourced from TMDB API; not user data. |

## Secrets policy

**No secret may be committed to this repo.** `key-check.yml` runs [`scripts/key-check.sh`](../scripts/key-check.sh) on [our own runner](RUNBOOKS.md#checks-of-a-pull-request) in the round of a pull request; without a round nothing is read, and no round reads the message of the merge itself. It reads the new files, their names and the messages of the commits with the rules of gitleaks. It is a net against a mistake and stops no merge by itself. Green is no proof: it misses most short passwords, a password in the address of a database, some keys without a known form, and everything in archives and other packed files (zip, PDF, Office); in `go.sum` it finds only keys of a known form. A pull request can change the check. What it finds is at GitHub already: end that key at its provider first, then repair the commit.

| Secret | Where it lives | Rotation |
|---|---|---|
| `TMDB_API_KEY`, `YOUTUBE_API_KEY` | Secret store of the platform, in the part of the Organization that all its applications can read (`tmdb-api-key`, `youtube-api-key`). An administrator puts them there | At the provider, on suspected compromise and every 12 months. Only the ingestion uses them, and reads them at its next run. |
| `JWT_SECRET`, password of Valkey | Made by the installation in the secret store, never seen by a person | On incident, by raising `epoch` in the chart. A new `JWT_SECRET` ends every sign-in, because the refresh tokens are signed with it too: people with an account sign in again, the others get their session back by the ID of their device. |
| Access to PostgreSQL | Given by the platform with the binding of the database | None by itself today. |
| `AXON_API_KEY` | Key of the model gateway for Cinova, in the same part of the secret store. An administrator of the platform issues it | A new key at the gateway; then restart the API. |
| `EXPO_ACCESS_TOKEN` | Optional, not set. Needed by the ingestion image only if "enhanced push security" is switched on in the Expo account | At Expo, on suspected compromise. |
| `EXPO_TOKEN` | GitHub repo secret from the time of Expo's build service. No workflow uses it any more: it can be deleted | None, end it in the Expo account. |
| App Store Connect API key, Apple Distribution certificate | GitHub repo secrets, used by `ios.yml` | The certificate is shared by the whole Apple team: replace it before it expires, never revoke it. |
| `IOGRID_API_KEY` | GitHub repo secret, used by `ios-build-iogrid.yml`: Cinova's own key for builds on ioGrid's Macs. Pull requests from forks cannot read it; whoever may write to the repository can | ioGrid issues a new one, on suspected compromise. |
| Google Play credentials | None in this repository; if there are any, in the Expo account (#111) | Service-account key 12 months. |

Local dev uses `.env` files (gitignored) populated from `.env.example`. Do not commit a populated `.env`.

## Threat model (STRIDE summary)

| Threat | Vector | Mitigation |
|---|---|---|
| **Spoofing** — fake JWT | Forged token without secret | HS256 with rotated `JWT_SECRET`; short access TTL |
| **Spoofing** — guessed password | Many tries at the sign-in | Ten wrong passwords for an account in 15 minutes, then it waits, also with the right one. Counted per account and not per address, which a caller can hide. Who is signed in stays signed in. The API works on two passwords at a time, so that many of them do not hold up the count. Without the cache the tries are not counted |
| **Tampering** — modified watchlist | Direct DB write | DB access only from API pods; pod NetworkPolicy blocks lateral traffic |
| **Repudiation** — "I didn't rate that" | User claims a rating wasn't theirs | All write endpoints are JWT-authenticated; user_id stamped on every interaction row; Langfuse trace per AI call |
| **Information disclosure** — leaked email/watchlist | DB dump / API enumeration | API enforces `user_id == jwt.sub`; no PII in logs |
| **DoS** — flood what costs a model call | Naïve client / abuse | Valkey-backed limits for an account or an anonymous session: 30 searches a minute, 30 messages of at most 500 characters and 30 recordings in ten minutes; a new anonymous session starts a new count. No limit per address: a caller can write the headers that name it. A request has at most 64 KB, a recording 26 MB. `AXON_MAX_CALLS` limits the calls to the model at the same time; Axon side has its own quota |
| **Elevation of privilege** — anonymous → admin | Privilege escalation | No admin role exists in the API; admin actions are out-of-band via cluster kubectl |

## Cryptography

- Passwords: bcrypt, cost factor 10, at least 8 characters and at most 72 bytes.
- JWT: HS256, `JWT_SECRET` from the secret store.
- TLS termination at the cluster ingress (cert-manager + Let's Encrypt) — backend never sees plaintext on the wire from clients.
- Secrets lie in the secret store of the installation and reach the programs as mounted files.

## Reporting a vulnerability

Email `security@cinova.app`. Coordinated disclosure timeline: acknowledgement within 48 hours; patch + public advisory within 90 days for moderate, 30 days for critical.

## Per-user privacy summary (consumer-facing)

The store-facing privacy policy at `mobile/store-assets/privacy-policy.md` is the authoritative consumer-facing version (Apple/Google reviewers read that one). This doc covers the engineering view; that one covers the user-facing commitments. Keep them in sync — when one changes, the other must be checked.
