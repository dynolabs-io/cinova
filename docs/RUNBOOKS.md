# Runbooks

> **WHAT**: Operator how-tos — local setup, CI/CD flow, deploy + rollback, ingestion ops, bootstrap.
> **AUTHORITY**: 📐 Canon. Per-incident playbooks live in [`runbooks/`](runbooks/); generic ops live here.
> **POINTER**: Security policies (secrets, identity) live in [SECURITY.md](SECURITY.md). DoD criteria live in [DOD.md](DOD.md).

## Local development

> Source: previously the "Setup" section of `README.md` (merged here on 2026-05-21).

### Backend

**Prerequisites:** Go 1.23+, PostgreSQL 16, and Valkey/Redis.

```bash
cd backend

# Copy and configure environment
cp .env.example .env
# Edit .env with your TMDB_API_KEY, DB URLs, AXON_URL, JWT_SECRET, etc., then load it:
# the programs read the environment, not the file
set -a; . ./.env; set +a

# Run the API server (default :8080)
go run ./cmd/api

# Run a delta ingestion pass (syncs recent TMDB changes)
go run ./cmd/ingestion --mode=delta --country=US

# Run a full bulk ingestion (first-time setup, takes several hours)
go run ./cmd/ingestion --mode=full --country=US
```

All settings are in `backend/.env.example`, the required ones first. Secrets policy is in [SECURITY.md](SECURITY.md).

### Database tests

Tests that need a database or the cache are skipped unless they get one. **Use disposable ones: the tests leave data in them.**

```bash
TEST_DATABASE_URL=postgres://… TEST_REDIS_URL=redis://… go test -race ./...
```

### Traces and metrics on your machine

`LOG_FORMAT=text` makes the log readable for a person. To see traces and metrics, start a collector with Grafana behind it and give its address to the program:

```bash
docker run --rm -p 3000:3000 -p 4317:4317 grafana/otel-lgtm

OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4317 OTEL_TRACES_SAMPLER=always_on OTEL_METRIC_EXPORT_INTERVAL=5000 go run ./cmd/api
```

Open Grafana on `http://localhost:3000`: the traces are in Tempo, the metrics in Prometheus.

### Mobile

**Prerequisites:** Node.js 20+, Expo CLI.

```bash
cd mobile

npm ci

# Start Expo development server
npx expo start

# Run on iOS simulator
npx expo run:ios

# Run on Android emulator
npx expo run:android
```

## CI/CD pipeline

> Source: previously the "CI/CD Pipeline" section of `README.md` (merged here on 2026-05-21); rewired on 2026-05-21 to retire EAS/Expo-Go and adopt the vcard-sibling macOS-native TestFlight pipeline (issue #100).

These workflows live in `.github/workflows/`. GitHub runs them, except the three [checks of a pull request](#checks-of-a-pull-request):

| Workflow | Trigger | What it does |
|---|---|---|
| `backend-ci.yml` | own runner: PR touching `backend/**` or `backend-ci.yml`. GitHub: before each `backend.yml` | `go vet` and `go test -race` with real Postgres and Valkey |
| `backend.yml` | push to `main` under `backend/**` | Runs the tests, builds `api` + `ingestion` images, pushes to GHCR |
| `ci.yml` | own runner: PR touching `mobile/**`, `ci.yml` or `ios.yml` | Runs `tsc --noEmit` + `npm run lint` + the bundle of a release (`expo export`) + the tests of the iOS signing check |
| `key-check.yml` | own runner: each PR | Looks for keys and passwords in the new commits. `bash scripts/key-check.sh` in a full clone reads the whole history of all branches |
| `ios-build.yml` | manual dispatch | Builds the app on an Intel Mac of GitHub, without any secret, to check a branch before its merge, or when ioGrid has no Mac: runs [`ios-build.sh`](#build-the-iphone-app-without-signing) |
| `ios-build-iogrid.yml` | push to `main` touching the packages, the app config, the assets or the iOS scripts, or manual dispatch from `main` | Proves that the app still builds for iPhone. The same script on a Mac of [ioGrid](https://github.com/iogrid/iogrid/blob/main/docs/how-to/submit-ios-build.md), with the archive or the simulator app as the result. No Apple key goes there. One Mac takes one build at a time: a run that ends with 125 after 90 minutes found no free Mac, and the app is not at fault. A new start by hand replaces the same build by hand that still waits or runs, and a merge the one of the merge before it. The simulator app from there needs a Mac with an Apple chip |
| `ios.yml` | manual dispatch. It stops in its first step until the secrets hold a valid certificate | macos-latest: check and import the shared certificate → `npx expo prebuild` → Podfile patch → CocoaPods → fastlane sigh → sim build → Maestro E2E gate → archive (manual signing) → IPA → altool upload to TestFlight → assign to "Founders" beta group |
| `asc-assign-build.yml` | manual dispatch | Re-assigns a specific CFBundleVersion to "Founders" beta group (rescue path when the in-line assignment was skipped) |

Retired workflows (deleted in PR for #100): `mobile.yml` (replaced by `ci.yml`), `eas-build.yml` (EAS no longer in the build path — `ios.yml` builds natively on macOS runners; EAS retained only as a manual local fallback via `eas build` for developer-machine builds). Deleted in #136, last used in May and June 2026: `asc-current.yml` (a list of the builds in TestFlight) and `register-iogrid-bundles.yml` (registered the app IDs of ioGrid once).

### Checks of a pull request

Since 2026-12-25 our own runner plays `backend-ci.yml`, `ci.yml` and `key-check.yml` for a pull request, with [act](https://github.com/nektos/act). At GitHub these three are switched off.

- **Start:** by hand, for the number of a pull request; who runs the platform starts it. A new commit needs a new round.
- **Which branches:** `feat/`, `fix/`, `chore/`, `docs/` and `ci/` of this repository, with `main` as the target and no draft. Never a pull request from a copy: read it and push it as a branch of ours.
- **Result:** the status `own-ci` on the commit, and one `own-ci/<job>` for each job:

  ```bash
  gh api repos/dynolabs-io/cinova/commits/<sha>/status --jq '.statuses[] | [.context, .state] | @tsv'
  ```

- **Log of a red job:** a file from who runs the platform. It is not public: paste nothing of it into a pull request or an issue.
- **After a merge nothing plays `ci.yml` and `key-check.yml` on `main`**, and `backend-ci.yml` only comes with the image build. So merge only a commit that holds the current `main` and has a green round.
- **`backend.yml` still runs at GitHub** and calls `backend-ci.yml`. GitHub should run a called workflow that is switched off; the next image build proves it or not. If it does not: `gh workflow enable backend-ci.yml`.
- **What a workflow has to keep to there**, also `backend.yml`: Ubuntu, `timeout-minutes` in each job (one that calls another workflow cannot have it), a name that no other check has, and for a job that calls a workflow the name of the job there. No `schedule`, no `queue` in `concurrency`, and in a check no secret and no `docker`.
- **Way back:** stop the rounds there, then `gh workflow enable <file>` for the three.

### Backend: from a push to an installation

```
Push to backend/**
  → build-api       (go build + docker build/push to GHCR)
  → build-ingestion (same for ingestion image)
```

Images published: `ghcr.io/dynolabs-io/cinova/api:<sha>` and `ghcr.io/dynolabs-io/cinova/ingestion:<sha>`.

Nothing is installed by itself ([ADR 0005](adr/0005-installed-by-the-platform.md)): the test environment sets `repository`, `tag` and `digest` of both images in its values (`api.image`, `ingestion.image`), and `imagesFrom: ghcr.io`, so that it runs the images of this repository. In a release the platform builds and signs the images itself from a commit of this repository, and a new version comes with a new version of the chart. The log of each build prints the digest (`pushing manifest for …@sha256:…`).

Required repo secrets:

| Secret | Used by | Source |
|---|---|---|
| `GITHUB_TOKEN` | `backend.yml` | Auto-provided |
| `APPLE_TEAM_ID` | `ios.yml` | Dynolabs Apple Developer Team ID (`77GHJHUGD4`) |
| `APP_STORE_CONNECT_ISSUER_ID` | `ios.yml`, `asc-assign-build.yml` | ASC API issuer UUID |
| `APP_STORE_CONNECT_KEY_ID` | `ios.yml`, `asc-assign-build.yml` | ASC API key ID |
| `APP_STORE_CONNECT_PRIVATE_KEY` | `ios.yml`, `asc-assign-build.yml` | base64 of `AuthKey_*.p8` |
| `IOS_DIST_CERT_P12` | `ios.yml` | base64 of the shared Apple Distribution certificate with its private key (`.p12`) |
| `IOS_DIST_P12_PASSWORD` | `ios.yml` | Password for the `.p12` |
| `IOS_DIST_PROVISION` | (reserved — `ios.yml` regenerates via fastlane sigh) | base64 of `Cinova_AppStore.mobileprovision` |
| `IOGRID_API_KEY` | `ios-build-iogrid.yml` | Set by ioGrid: Cinova's own key for builds. `bootstrap-secrets.sh` does not ask for it |

Bootstrap on a fresh clone via `./scripts/bootstrap-secrets.sh` — prompts for each value once and pushes via `gh secret set`. The 6 Apple secrets belong to the single Apple Developer Team, not to one app. For the certificate see the next section. The 7th (`IOS_DIST_PROVISION`) is per-app and must be generated fresh for `io.dynolabs.cinova` in the Apple Developer portal.

### Settings of the backend

All settings are environment variables (`backend/internal/config/config.go`). A missing required one or a file that cannot be read stops the start, with every problem named at once.

| Setting | Meaning |
|---|---|
| `<NAME>_FILE` | For every secret: the file that holds the value of `<NAME>`, for example `JWT_SECRET_FILE`. The file wins over `<NAME>`. An empty file counts as not set |
| `DATABASE_BINDING_DIR` | Instead of `DATABASE_URL`: a folder with the files `host`, `port`, `database`, `username`, `password`, `sslmode` and, if needed, `ca.crt` |
| `REDIS_URL`, `REDIS_PASSWORD_FILE` | Address of the cache, and the file with its password |
| `AXON_CHAT_MODEL`, `AXON_SEARCH_MODEL`, `AXON_ENRICHMENT_MODEL` | Model names, as the gateway in `AXON_URL` knows them. `AXON_MODEL` was never used and is gone |
| `AXON_MAX_CALLS` | How many model calls one process runs at once, 4 by default. The gateway is shared: with more than one API pod the limit counts per pod. The ingestion program always runs one |
| `LOG_LEVEL`, `LOG_FORMAT` | `info` if not set; `text` for lines that a person can read, JSON if not set. A warning or an error with `"canceled":true` came after the person had left. An alarm on errors may leave these lines out only if a second one looks at the share of the class 499 among the requests: when Cinova hangs, people give up, and nearly every error has this mark |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Address of the OpenTelemetry Collector for traces and metrics, `http://<service>:4317`. Only gRPC. Nothing is sent if not set |
| `OTEL_*` | The other [standard variables](https://opentelemetry.io/docs/specs/otel/configuration/sdk-environment-variables/), for example `OTEL_TRACES_SAMPLER` (one trace in four if not set), `OTEL_METRIC_EXPORT_INTERVAL` (a minute) and `OTEL_RESOURCE_ATTRIBUTES=service.version=<version>`, which wins over the version of the build |
| `TEMPORAL_ADDRESS`, `TEMPORAL_NAMESPACE` | The namespace is `default` if not set |

Files are read once, at the start. After a password changes, restart the service. The ingestion worker answers `/healthz` and `/readyz` on `PORT` (8080), like the API.

### Build the iPhone app without signing

`mobile/scripts/ios-build.sh` builds the app from a checkout on any Mac. It needs no secret, no login and no certificate.

```bash
mobile/scripts/ios-build.sh               # build/App.xcarchive and build/App.entitlements, below mobile/
mobile/scripts/ios-build.sh --simulator   # build/App.app, a Release build for the simulator
```

| Variable | Meaning |
|---|---|
| `IOS_BUILD_NUMBER` | The `CFBundleVersion`, 1 if not set. TestFlight takes each number only once |
| `EXPO_PUBLIC_API_URL` | Address of the back-end, without a slash at the end. The default is in `mobile/constants/api.ts`. Everybody can read it in the app, and a public log shows it |
| `INSTALL_WAY` | `own-account` for an app that somebody signs with a free Apple account. Apple gives those no push notifications: `App.entitlements` has no `aps-environment`, and the app neither offers notifications nor shows their settings. Whoever signs it also needs a bundle ID of their own: Apple keeps `io.dynolabs.cinova` for our team |

- Exit code 0 means that the result is there and holds `io.dynolabs.cinova`. Each run builds everything again and replaces `mobile/ios` and `mobile/build`.
- The Mac needs Xcode with the SDK and the platform of iOS 26 or newer, and a checkout path without a space. If Node 22 is missing, the script downloads it for that one build. If CocoaPods is missing, it installs it with Homebrew. It never asks for a password.
- The archive is not signed, so it has no entitlements. Whoever signs it has to add those of `App.entitlements`, or push notifications do not work. With `own-account` that file lists none.
- Expo writes two commands into `mobile/package.json` during the build. Do not commit them.

`ios.yml` makes its project with the same steps, `mobile/scripts/ios-prepare.sh`.

### The signing certificate

The Apple Distribution certificates belong to the whole team, which iogrid, vcard and ping use too. **Never revoke one, and never let a workflow create one.** Revoking one breaks the siblings' releases, and Apple allows only a few.

This way of signing is new (December 2026) and has not produced a release yet.

`ios.yml` checks `IOS_DIST_CERT_P12` and `IOS_DIST_P12_PASSWORD` in its first step (`mobile/scripts/ios_signing.py`). If the certificate is revoked, expired or without its key, the run stops there and names the secret to replace. To replace it, export the live certificate together with its private key from Keychain Access as `.p12`, and set both secrets. `iogrid/iogrid` signs the same way and needs the same two values.

If the step says that Apple wants an agreement accepted, no secret is wrong. The Account Holder has to accept it.

### iOS TestFlight build flow

Single workflow `ios.yml`, started by hand. End-to-end on a `macos-latest` GitHub-hosted runner (~25–45 min wall time):

1. **Prebuild** — `mobile/scripts/ios-prepare.sh` generates the native Xcode project under `mobile/ios/` with `npx expo prebuild`.
2. **CFBundleVersion** — the same script gets `IOS_BUILD_NUMBER=${{ github.run_number }}` so each upload is unique (altool silently dedupes otherwise).
3. **Podfile patch** — it also disables signing for Pod static-lib targets + forces `SKIP_INSTALL=NO` on the app target (Xcode 26 trap: `SKIP_INSTALL=YES` default leaves `Products/Applications/` empty).
4. **Certificate + provisioning profile** — the shared certificate comes from the secrets (see above); `fastlane sigh` regenerates the App Store profile bound to it. ASC API key is used directly; the per-app `IOS_DIST_PROVISION` secret is reserved as a fallback.
5. **Simulator build + Maestro E2E gate** — `xcodebuild` builds for iOS Simulator, app is installed, Maestro flows under `.maestro/` run with crash-log monitoring. If any flow fails, archive + upload are skipped.
6. **Archive** — `xcodebuild archive` with `CODE_SIGN_STYLE=Manual` and the just-fetched profile.
7. **IPA wrap** — `Xcode 26` broke `-exportArchive`; the workflow wraps the archive's `.app` into a `Payload/<App>.app.ipa` ZIP directly.
8. **Upload** — `xcrun altool --upload-app` to App Store Connect.
9. **Beta group assignment** — POST `/v1/betaGroups/{Founders}/relationships/builds` to make the build visible to internal testers (default is `hasAccessToAllBuilds=False`).

### Build the Android app

With Java 17, Node 22 or newer and the Android SDK (platform 36, build tools 35.0.0 and 36.0.0, NDK 27.1.12297006, CMake 3.22.1), from a checkout path without a space, in `mobile/`:

```bash
npm ci
CI=1 npx expo prebuild --platform android --no-install --clean
cd android
EXPO_PUBLIC_API_URL=https://your-server.example EXPO_PUBLIC_PUSH=off ./gradlew assembleRelease -PreactNativeArchitectures=arm64-v8a
```

The result is `mobile/android/app/build/outputs/apk/release/app-release.apk`, for phones with a 64-bit ARM processor.

- **Name your own server**, without a slash at the end. The default address is the old installation, which is switched off. It has to be `https`: Android refuses plain `http` in a release build.
- **For another address or another `EXPO_PUBLIC_PUSH` start again at `expo prebuild`.** Gradle does not see that they changed, and the app would keep the old ones without a word.
- `EXPO_PUBLIC_PUSH=off` hides the notifications. On Android they need a Firebase project, and there is none yet.
- **No address and no folder of the building machine goes out with a release package.** React Native writes its network address into it and the compiler its folders; [`plugins/no-build-machine.js`](../mobile/plugins/no-build-machine.js) takes both out. After an update of React Native look into the finished package again, on the machine that built it, in `mobile/android`: `"$ANDROID_HOME/build-tools/36.0.0/aapt2" dump resources app/build/outputs/apk/release/app-release.apk | grep -A1 react_native_dev_server_ip` has to say `localhost`, and `unzip -p app/build/outputs/apk/release/app-release.apk | grep -acF -e "$HOME" -e "${PWD%/android}"` has to say 0, without an error of `unzip`.
- With a debug build on a phone without a cable, type the address of your machine into the developer menu.
- The app is signed with the public debug key of React Native: good for a trial, not for a store. Google Play wants an app bundle (`./gradlew bundleRelease`) signed with a key of our own (#111). Whether the Expo account holds one from earlier builds has not been looked up.
- Expo writes two commands into `mobile/package.json` during the build. Do not commit them.

`mobile/eas.json` is for Expo's build service. No workflow uses it any more.

## Go back to an older version

Put the tag and the digest of the older images back into the values of the test environment, for both images; in a release, install the earlier version of the chart (its README, in the repository of the platform once the chart is merged there, says how). Look first at what changed in the tables in between (`backend/internal/store`): the older program must work with them. Between #123 and #126 nothing changed. No version before #123 can come back: it needs Neo4j, and its copies of the ratings are dropped (see [below](#from-a-version-with-neo4j)).

## Ingestion operations

| Mode | Command | When |
|---|---|---|
| Delta | `go run ./cmd/ingestion --mode=delta --country=<ISO>` | Daily CronJob — syncs recent TMDB changes, without the texts |
| Full | `go run ./cmd/ingestion --mode=full --country=<ISO>` | First-time setup and weekly; takes hours. Loads the titles, without the texts. A run that was cut off goes on where it stopped if it began less than 6 days ago with the same settings, `--restart` loads everything again (only by hand: a job that repeats itself would start from zero each time). Stops with an error when more than half of 500 titles in a row fail. When Wikidata or Wikipedia does not answer, it goes on, and the titles keep what is stored: the log has one warning for each, and `without_wikidata` in the last line counts those for which critics or awards are missing. Nobody is asked about titles with too few votes. Ends with new statistics for the database, also for `--media-type=movie` alone |
| Open sources | `--mode=open` | A catalogue without a key of TMDB ([ADR 0006](adr/0006-open-sources-without-a-key.md)): the most popular films (`--open-movies`, 6,000) and series (`--open-shows`, 2,000) with what Wikidata, Wikipedia, TVmaze and YouTube tell. It never touches a title that TMDB described. Takes hours, because it asks one question a second and waits when a source is busy. Goes on where it stopped, as a full load does. A title for which one source gave no answer keeps what is stored |
| Enrichment | `--mode=enrich-only` | Nightly CronJob — themes, moods and texts via Axon. The only mode that calls the model: one call at a time, and it waits while somebody uses the chat or the search. A title without a result is tried again after three days, alone. Stops with an error after five failed calls in a row. `--enrich-limit` ends a run after that many films and as many series, the most popular first: use it after a first load, or one night asks the model about the whole catalogue |
| Vertical-trailer fetch | `--mode=vertical-trailers` | Daily, after 08:00 UTC, when YouTube gives a new quota. Reels shows only films with such a trailer. One day is enough for 25 to 100 films, the most popular first |
| Plots | `--mode=plot-recovery` | By hand, for films that were loaded while Wikipedia did not answer. Asks Wikipedia for each film without a plot, the most popular first. A film for which Wikipedia has none gets a mark that nobody sees, and this mode does not ask for it again; a full load asks for every film. A film for which nobody answered is only in the log, and the next run asks for it again. When Wikidata refuses because of too many questions, it waits as long as told, one minute at most. Fails after ten failed searches in a row, or when no film got an answer |
| Notifications | `--mode=notify` | Daily CronJob. Sends real push notifications. Takes 15 minutes longer than the sending itself, to read delivery receipts |

The chart `bp-cinova` holds a CronJob for each mode that runs by itself ([ADR 0005](adr/0005-installed-by-the-platform.md)).

A run that fails ends with exit code 1. With exit code 3 a repeat at once does not help: the model did not answer.

The numbers of a job stop with its end, and a run that cannot start (no database, a missing setting) sends none. So an alarm has to look back. In PromQL, a nightly load that did not succeed for a day and a half, or not at all in the last seven days:

```
time() - max(last_over_time(cinova_job_last_success_timestamp_seconds{mode="delta"}[7d])) > 36 * 3600
  or absent_over_time(cinova_job_last_success_timestamp_seconds{mode="delta"}[7d])
```

`cinova_job_titles_total` begins anew with each run: use `max_over_time`, not `increase`.

### An empty database

The programs create the tables themselves. Run `--mode=full` to load the films, then `--mode=enrich-only` for the texts. What people did can only come from a backup of PostgreSQL.

### After a restore

A dump does not hold the statistics of the database. Renew them before people come back, or Home and a search with several filters can take far too long (measured for the search: more than 20 seconds without, 47 ms with them):

```sql
VACUUM (ANALYZE);
```

### From a version with Neo4j

Nothing is moved: a new version starts with empty catalogue tables and loads the films. Its first start drops the nightly copies of the ratings and watchlists, because deleting an account no longer reaches them. Accounts, sign-ins, conversations and devices stay.

Whoever wants the old ratings and watchlists reads them before the new version starts on this database: the last version with Neo4j (commit `f96f4a2`) writes them to `user_copies` and `user_copy_records` with `--mode=copy-users`. After that start, only the volume of Neo4j still has them.

From that start on, an old version that still runs beside the new one can delete no account: stop it. Delete the Temporal schedule `cinova-users-copy-daily`.

## GitHub labels

Existing label taxonomy:

| Label | Used by |
|---|---|
| `area/backend` | API + ingestion code |
| `area/mobile` | Expo app |
| `area/data` | ingestion / TMDB / Wikidata / YouTube |
| `area/infra` | K8s manifests, registry, secrets |
| `area/ci-cd` | GitHub Actions workflows |
| `enhancement` / `bug` | type |
| `status/in-progress` | active session |
| `status/uat` | code done, walk pending |
| `status/completed` | walk passed, awaiting user verification |
| `status/parked` | blocked or deprioritised |
| `status/blocked-ext` | Waiting on external dep (Apple UI, GitHub admin, etc) |

Per user-global `~/.claude/CLAUDE.md` §6: GitHub does NOT auto-mutex status labels — remove the old one before adding the new one.

## Autonomous walk-evidence capture (iOS)

When user-global `~/.claude/CLAUDE.md` §-3 requires walk-screenshot in an issue and no iPhone is accessible, use the CI iOS Simulator path:

1. `ios.yml` builds `Cinova.app` for iOS Simulator (the same JS+native bytes that ship to TestFlight after re-signing for distribution).
2. Maestro flow `.maestro/02-tab-walk.yaml` walks every tab + chat FAB, screenshots each surface via `takeScreenshot`.
3. Screenshots are copied to `$RUNNER_TEMP/maestro-debug/` and uploaded as workflow artifact `maestro-results`.
4. Pull artifacts locally:
   ```bash
   gh run download <RUN_ID> -R dynolabs-io/cinova --name maestro-results -D /tmp/walk
   ```
5. Commit relevant screenshots to `docs/walks/YYYY-MM-DD-<context>.png`.
6. Embed in GitHub issue with `![alt](https://raw.githubusercontent.com/dynolabs-io/cinova/main/docs/walks/...)`.

This is autonomous walk-evidence for the **iOS-binary layer**. CONTENT-FACING surfaces (Home feed, Reels swipe, Search results, Watchlist render, AI chat) need an app that is built with the address of an installation (`EXPO_PUBLIC_API_URL`) that has films. The test environment has none until it gets a TMDB key.

## TestFlight build distribution checklist

When `ios.yml` succeeds and you want the build assignable to internal testers, these conditions must ALL hold (verified by `asc-assign-build.yml` automatically, manually probable via the ASC API):

1. `build.processingState == VALID` (~15-30 min for first build, instant subsequently)
2. `build.usesNonExemptEncryption != null` (we PATCH it to `false` in `asc-assign-build.yml`)
3. `buildBetaDetail.internalBuildState == IN_BETA_TESTING`
4. Tester is attached via `POST /v1/betaTesters` with relationship to beta group (one-time)
5. Tester is in an internal group OR the build is in an external group that's passed Beta App Review
6. Apple's autoNotify push has been dispatched (toggle `autoNotifyEnabled` false→true to force)

If iPhone TestFlight doesn't show the build despite all 6 conditions, the iPhone is signed in with a different Apple ID than the tester email (Apple ID primary vs alias mismatch). Confirm via TestFlight app → Settings → Apple ID shown.
