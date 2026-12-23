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

- `POST /auth/anonymous` returns the device's latest session that belongs to no account. It creates one only when there is none. Requests of one device take turns, because the app sends two at its first start.
- Signup and login first claim every such session of the device for the account, in Postgres. Then they merge them, Neo4j first, then Postgres. A merge that fails is retried at the next login and with every token renewal. The claim is needed for that, because the app forgets its device ID at sign-out. If a title was rated, saved or dismissed more than once, the latest wins.
- The app stores the refresh token of signed-in users and renews with it. It falls back to an anonymous session only when the server rejects that token.
- A refresh token stays valid until its replacement is used for the first time. Then it is revoked, together with any other replacement. The answer to a renewal can get lost on a phone, and revoking at once would sign the user out.
- `POST /auth/logout` ends one sign-in: the given token, the one before it, and everything obtained with either of them.
- Device IDs that are not UUIDs (`unknown`, empty) never resume or merge a session.

## Consequences

- Anonymous watchlists, ratings and chat history survive token renewal and app restarts, and move to the account at signup.
- The device ID now gives access to that device's anonymous session. It is a random UUID kept in SecureStore and sent only to our API. It gives no access to accounts.
- A stolen refresh token can be exchanged until a replacement is used. Whoever uses a replacement first ends the sign-in of the other, so the thief and the owner cannot go on side by side.
- Sessions created before this change stay separate until the user signs in, when they are all merged.

## Alternatives considered

- **Refresh tokens for anonymous users too.** Closer to the signed-in flow, but losing the token would still lose the watchlist, and existing installs hold no such token.
- **Revoke a refresh token as soon as it is used.** Simpler, but every lost answer ends the sign-in.
- **Longer access tokens.** Only hides the problem and weakens revocation.

## Related

Issues #48, #88, #93.
