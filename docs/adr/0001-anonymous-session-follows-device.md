# 0001 — Anonymous session follows the device

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-23 |
| Author | claude-cinova |

## Context

Access tokens last 15 minutes. When one expired, the app called `POST /auth/anonymous`, and the server created a new session every time. Anonymous users lost their watchlist and ratings with each renewal. The app did the same for signed-in users, because it never stored their refresh token, so they were silently signed out.

Signup and login also lost anonymous data. The app sends its device ID as `session_uuid`, the server looked for one of its own session IDs, and nothing called the Neo4j half of the merge.

## Decision

- `POST /auth/anonymous` returns the device's latest unmerged session. It creates one only when there is none.
- Signup and login merge every unmerged session of the device, Neo4j first, then Postgres. A failed merge is retried at the next login.
- The app stores the refresh token of signed-in users and renews with it. It falls back to an anonymous session only when the server rejects that token.
- Device IDs that are not UUIDs (`unknown`, empty) never resume or merge a session.

## Consequences

- Anonymous watchlists, ratings and chat history survive token renewal and app restarts, and move to the account at signup.
- The device ID now gives access to that device's anonymous session. It is a random UUID kept in SecureStore and sent only to our API. It gives no access to accounts.
- Sessions created before this change stay separate until the user signs in, when they are all merged.

## Alternatives considered

- **Refresh tokens for anonymous users too.** Closer to the signed-in flow, but losing the token would still lose the watchlist, and existing installs hold no such token.
- **Longer access tokens.** Only hides the problem and weakens revocation.

## Related

Issues #48, #88, #93.
