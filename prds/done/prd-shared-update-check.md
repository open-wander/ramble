# PRD: Shared update check for the Ramble CLI and server

## 1. Introduction

Ramble's CLI checks for new releases by calling the GitHub releases API (`internal/cli/update`). The server has no check, so a self-hosted registry never learns about a new release or a security advisory that affects it.

Open Wander products now share one update service at `https://updates.openwander.org`. For Ramble it answers `POST /v1/ramble/check` with Ramble's product file: the latest release, its release notes URL, and the published security advisories with the versions and components they affect. The file is regenerated every 15 minutes from Ramble's releases and advisories. A check that carries an installation ID is counted; one without is answered and not counted. The owner approved counting Ramble installations on 2026-12-04.

The shared Go client is `github.com/open-wander/updates/updatecheck` (public). The contracts are `docs/product-file.md`, `schema/product-file.schema.json` and section 5 of `prds/done/prd-ramble-check.md` in that repository.

This PRD moves the CLI check to the shared service, adds a periodic check to `ramble server`, adds the installation ID with its opt-out, and removes the GitHub releases calls.

## 2. Goals

- The CLI and the server get update information only from `POST /v1/ramble/check` through `updatecheck.Client.CheckProduct`. No code path calls the GitHub releases API for update information.
- The request body contains only `version`, `os`, `arch`, `role` and, unless turned off, `instance_id`.
- The CLI sends at most one check per user per UTC day and prints a security warning on stderr after every command while the installed version is affected by an advisory for component `cli` or for no component.
- `ramble server` sends one check 0 to 30 seconds after start and then about every 24 hours, and logs `update.available` at info and `update.security` at warn.
- `RAMBLE_NO_UPDATE_CHECK` or `CI` set to a non-empty value stops all requests. `RAMBLE_NO_USAGE_ID` set to a non-empty value leaves `instance_id` out, so the check is answered but not counted, and the notices still work.
- Every failure (network, status, parse, invalid version, ID file or table error) is silent: no output, no log line above debug, no effect on the command or the server.

## 3. User stories

### US-001: Request body

**Description:** As a maintainer, I want one function that builds the check body so that the CLI and the server send exactly the agreed fields.

**Acceptance criteria:**
- [ ] `buildCheckBody(version, goos, goarch, role, id)` with `v0.6.2`, `linux`, `amd64`, `server`, a 32-character lowercase hex ID returns JSON with exactly the keys `version` (`0.6.2`), `os` (`linux`), `arch` (`amd64`), `role` (`server`) and `instance_id`.
- [ ] With an empty ID the `instance_id` key is absent, not empty.
- [ ] `os` maps `linux`, `darwin`, `windows`, `freebsd` to themselves and any other `GOOS` to `other`.
- [ ] `arch` maps `amd64`, `arm64`, `arm` to themselves and any other `GOARCH` to `other`.
- [ ] `role` is only `cli` or `server`; any other value is a programming error that returns an error.
- [ ] The version is passed through `updatecheck.NormaliseVersion`. A build string such as `v0.6.2-3-gabc1234` becomes `0.6.2-3-gabc1234` and is sent; `dev` returns an error and nothing is sent.
- [ ] The encoded body is under 1 KiB.

### US-002: Installation ID and opt-out

**Description:** As a user, I want a random ID that identifies nothing about me, and a way to leave it out.

**Acceptance criteria:**
- [ ] `newInstanceID()` returns 32 lowercase hex characters from `crypto/rand`; two calls differ.
- [ ] CLI: on the first check with no ID file, `instance-id` is created in the CLI configuration directory (`$XDG_CONFIG_HOME/ramble`, else `~/.config/ramble`, the same directory as `config.json`) with mode 0600, containing the ID and a trailing newline. Later checks reuse it.
- [ ] CLI: an ID file whose content is not 32 lowercase hex characters is replaced with a new ID.
- [ ] CLI: deleting the update cache does not change the ID.
- [ ] Server: a single-row table (for example `installation` with `id` primary key and `instance_id`), created by `AutoMigrate`, holds the ID. The first check inserts it; later checks and other replicas on the same database read the same value. Two concurrent first checks end with one row and both use its value.
- [ ] With `RAMBLE_NO_USAGE_ID` set, the body has no `instance_id`, and no ID file is created or row inserted. An existing ID is left as it is.
- [ ] `config.json` is never read or written by the check.

### US-003: CLI check at most once per UTC day

**Description:** As a CLI user, I want at most one request a day and no delay to my commands.

**Acceptance criteria:**
- [ ] After a successful check, `<os.UserCacheDir()>/ramble/update-check.json` holds the UTC date of the check (`YYYY-MM-DD`) and the product file as received, written with mode 0600.
- [ ] A second run on the same UTC date makes no request and evaluates the cached file.
- [ ] The first run on a later UTC date makes one request and replaces the cache.
- [ ] A cache in the old format (`last_check`, `latest_version`, `release_url`) or one that does not parse is treated as missing.
- [ ] A cached product file is parsed with `productfile.ParseLenient("ramble", ...)`, so an invalid advisory is dropped and an invalid file is ignored.
- [ ] A failed request leaves the existing cache in place and does not record the day, so the next run tries again.
- [ ] The CLI makes no request for `ramble server`, `ramble version`, root `help`, a dev build, or when `RAMBLE_NO_UPDATE_CHECK` or `CI` is set. In those cases the cache and ID files are not touched.
- [ ] The check runs in the background as today; a command never waits for it.
- [ ] Tests run against `httptest.NewTLSServer`; the request is a POST to `<base>/v1/ramble/check` with `Content-Type: application/json`, `User-Agent: Ramble/<normalised version>` and the body from US-001 with `role` `cli`.

### US-004: CLI notices

**Description:** As a CLI user, I want the existing update notice and a security warning when my version is affected.

**Acceptance criteria:**
- [ ] With a product file whose `latest` is newer than the running version, the notice still reads `A new version is available: <latest> (current: <running>)`, then `Release notes: <url>`, then the upgrade hint, on stderr.
- [ ] The upgrade hint is unchanged: `brew upgrade ramble` for a resolved path containing `/Caskroom/` or `/Cellar/`, the `curl -L ... | tar xz` lines on darwin and linux, `Download: <url>` on windows. The existing `TestUpgradeHint` cases pass.
- [ ] With a cached file containing advisory `GHSA-xxxx-xxxx-xxxx` (severity `high`, introduced `0.0.0`, fixed `0.6.1`, no components) and the running version `0.6.0`, every command that runs the check prints to stderr a block containing `Security advisory GHSA-xxxx-xxxx-xxxx (high) affects ramble 0.6.0`, `Fixed in: 0.6.1` and the advisory URL, followed by the upgrade hint.
- [ ] The same advisory with `components: ["server"]` produces no CLI warning; with `["cli"]` or `["cli", "server"]` it does.
- [ ] An advisory with no `fixed` prints `No fixed release yet` instead of `Fixed in`.
- [ ] Two affecting advisories print two blocks in file order and the upgrade hint once.
- [ ] Running version `0.6.1` (equal to `fixed`) prints no warning.
- [ ] Nothing is printed to stdout, and the command's exit code does not change.

### US-005: Server periodic check

**Description:** As an operator of a self-hosted registry, I want the server to log available updates and advisories that affect it.

**Acceptance criteria:**
- [ ] `ramble server` starts the check in a goroutine after the logger is initialised and the database is migrated, through `updatecheck.Run`: first check after `updatecheck.FirstDelay` (0 to 30 s), then every `updatecheck.NextInterval` (24 h ± 1 h). Starting it does not delay `app.Listen`, and `server.started` still comes from `logStarted`.
- [ ] Each check POSTs the US-001 body with `role` `server` and the database ID.
- [ ] A product file with a newer `latest` produces one JSON line with `msg` `update.available`, `level` `INFO` and the fields `running`, `latest`, `release_notes_url` from `updatecheck.AvailableMessage`.
- [ ] Two advisories affecting component `server` produce two lines with `msg` `update.security`, `level` `WARN` and the fields `running`, `id`, `severity`, `fixed`, `url` from `updatecheck.SecurityMessage`, in file order.
- [ ] An advisory with `components: ["cli"]` produces no server line.
- [ ] A current version with no affecting advisory logs nothing at info or above.
- [ ] A failed check logs at most one line at debug level.
- [ ] With `RAMBLE_NO_UPDATE_CHECK` or `CI` set, or a version that is not a semantic version, the goroutine is not started and no request is made.
- [ ] Base URL, HTTP client, randomness and timer are injectable so tests use a local TLS server and run without waiting.

### US-006: Remove the old GitHub lookups

**Description:** As a maintainer, I want one source of update information.

**Acceptance criteria:**
- [ ] The GitHub release fetch, `githubRelease`, `compareVersions`, `isNewerVersion` and `parseVersion` are gone from `internal/cli/update`; version comparison comes from `updatecheck.Evaluate`.
- [ ] `internal/services/version` (an unused GitHub latest-release lookup; `GetLatestVersion` has no caller outside its tests) is deleted with its tests.
- [ ] `grep -rn "api.github.com/repos/open-wander/ramble/releases\|/releases/latest\"" --include=*.go .` finds nothing outside the download URL builder.
- [ ] `go build ./...`, `go vet ./...`, `go vet -tags=security ./...`, `go test -tags=security ./...`, `make staticcheck` and `make gosec` pass.

### US-007: Documentation

**Description:** As a user or operator, I want the docs to say what is sent, where, how often, and how to turn it off.

**Acceptance criteria:**
- [ ] `docs/cli/overview.md` "Update Check" states: the POST to `https://updates.openwander.org/v1/ramble/check` at most once per UTC day; the fields `version`, `os`, `arch`, `role` and `instance_id`; that the ID is random and stored in `~/.config/ramble/instance-id`; the cache path; the security warning; and the three variables `RAMBLE_NO_UPDATE_CHECK`, `RAMBLE_NO_USAGE_ID` and `CI`. `RAMBLE_NO_USAGE_ID` is added to its environment variable table.
- [ ] `SELF-HOSTING.md` gains a section on the server check: the same request with `role` `server`, first within 30 s of start then about daily, the ID in the database shared by replicas, the `update.available` and `update.security` log lines with their fields, and both variables. Both are added to its environment variable table.
- [ ] Both documents link to the Ramble privacy notice.
- [ ] `AGENTS.md` "Update check" describes the new behaviour in the present tense.
- [ ] No document contains `open-wander.org`.

### US-008: Audit log retention

**Description:** As the controller, I want audit log rows deleted after 12 months so that the IP addresses and user agents in them are not kept indefinitely, as the privacy notice states.

**Acceptance criteria:**
- [ ] `ramble server` deletes `audit_logs` rows whose `created_at` is more than 12 months old (`now.AddDate(0, -12, 0)`), shortly after start and then about once a day.
- [ ] Rows newer than the cutoff are kept, including one a minute inside it.
- [ ] A run that deletes rows logs one `audit.purged` INFO line with the count; a run that deletes nothing logs nothing; a failure logs one `audit.purge_failed` line at WARN and the server keeps running.
- [ ] The purge runs in development builds and is not controlled by the update check variables.

### US-009: Erase personal data on account deletion

**Description:** As a user, I want my personal data erased when my account is deleted, while my username stays reserved so nobody can register it and pass as me.

**Acceptance criteria:**
- [ ] When an admin deletes a user, the user row is soft-deleted as now and, in the same transaction, these fields are cleared: `Email` (set to a unique placeholder that is not an email address, because the column has a unique index), `Name`, `AvatarURL`, `PasswordHash`, `Provider`, `ProviderID`, `AccessToken`, `ResetToken`, `VerificationToken`. `Username` is kept.
- [ ] The user's API tokens are deleted (hard delete) in the same transaction.
- [ ] The deleted user cannot sign in with the old password, the old GitHub or GitLab identity, or an old API token; signing up again with the same username is still refused.
- [ ] Users soft-deleted before this change are erased the same way by the daily job from US-008, once; an already erased row is left alone.
- [ ] The `admin.delete_user` audit entry is still written, and contains no email address.

### US-010: Serve avatars from Ramble

**Description:** As a visitor, I want profile pictures served by Ramble itself so that my browser never contacts GitHub or GitLab, and the privacy notice can say so.

**Acceptance criteria:**
- [ ] Templates show `/avatars/<user id>` instead of the stored provider URL, for every user with an avatar.
- [ ] `GET /avatars/:id` serves a copy stored in the database. On a miss, or a copy older than 7 days, the server fetches the user's `AvatarURL` through `security.NewProtectedClient` (allowed hosts limited to the GitHub and GitLab avatar hosts), stores it and serves it. If the fetch fails and an older copy exists, the older copy is served.
- [ ] Only PNG, JPEG, GIF and WebP are accepted, checked by sniffing the bytes, at most 1 MiB. Anything else is not stored, and the request gets a 404.
- [ ] Responses carry the sniffed `Content-Type`, `X-Content-Type-Options: nosniff` and a cache lifetime of one day.
- [ ] A user with no `AvatarURL`, a deleted user, or an unknown id gets a 404, and the template's fallback is shown.
- [ ] Erasing a user deletes the cached copy.
- [ ] The CSP `img-src` no longer lists `https://github.com` or `https://avatars.githubusercontent.com`.

## 4. Functional requirements

- FR-1: The CLI and the server must send `updatecheck.Client{UserAgent: "Ramble/<normalised version>"}.CheckProduct(ctx, "ramble", body)`, with the body from FR-2.
- FR-2: The body must contain only `version`, `os`, `arch`, `role` and, unless `RAMBLE_NO_USAGE_ID` is set, `instance_id`. Unknown fields are rejected by the service, so no other field may be added.
- FR-3: Both must call `updatecheck.Disabled("ramble", nil)` and make no request when it returns true. `RAMBLE_NO_USAGE_ID` must be read only to decide whether to include the ID.
- FR-4: The CLI ID must live in `instance-id` in the CLI configuration directory, mode 0600, never in `config.json`. The server ID must live in a single-row database table created by `AutoMigrate`.
- FR-5: The CLI must cache the product file and the UTC date of the last successful check, request at most once per UTC date, and evaluate the cached file after every command that runs the check.
- FR-6: The CLI must use component `cli` and the server component `server` in `updatecheck.Evaluate`.
- FR-7: The CLI must print notices on stderr only. The server must log with `logger.Log`, `msg` set to `updatecheck.EventAvailable` or `updatecheck.EventSecurity`, and the message fields as string attributes in order.
- FR-8: No error from the check may change a command's exit code or stdout, or the server's behaviour.
- FR-9: `go.mod` must require `github.com/open-wander/updates v0.2.0` (the first tag with `CheckProduct`) or later.
- FR-10: The Ramble release that ships this must not be cut before the update service release that serves `/v1/ramble/check` (v0.2.0) is deployed and the Ramble privacy notice covers the check.
- FR-11: Audit log rows must not be kept longer than 12 months.
- FR-12: Deleting a user must erase the personal fields in US-009 and the user's API tokens, keep the username reserved, and apply to users deleted before the change.
- FR-13: Pages must not load images from GitHub or GitLab; avatars are served from Ramble.

## 5. Non-goals

- No admin banner or other UI change on the server.
- No `config.yml` or `config.json` setting; environment variables are the only controls.
- No self-update, download or install of any kind.
- No `cluster_id` or any field beyond FR-2.
- No uncounted GET fallback: `RAMBLE_NO_USAGE_ID` is the uncounted path.
- No change to how advisories or releases are published.

## 6. Technical considerations

- `updatecheck` and `productfile` import only the standard library and the module's own `internal/semver`. The `updates` module's SQLite and JSON Schema requirements belong to its service and must not become build dependencies of Ramble.
- The client accepts only https, uses a 10 s timeout, follows no redirects, reads at most 16 KiB and never echoes the reply in errors. Tests use `httptest.NewTLSServer`, passing its client as `HTTPClient` and its URL as `BaseURL`. No test contacts the live service.
- The live service is v0.1.0 and answers `/v1/ramble/check` with 404 until v0.2.0 is deployed. Ramble can be built and merged before that; the 404 is a silent failure. The release waits (FR-10).
- The CLI configuration directory comes from `internal/cli/config` (`configPath`); the ID code should reuse that logic instead of calling `os.UserConfigDir`, which differs on macOS.
- `server.Run` ends in `app.Listen` with no context or graceful shutdown. The goroutine can run with `context.Background()`.
- The server table needs no index beyond its primary key. Insert with an upsert or `ON CONFLICT DO NOTHING` followed by a read, so concurrent replicas agree on one ID.
- `internal/cli/cmd/root.go` documents that the CLI hook makes no network call for `server`. That stays true; the server's own check is started in `internal/server`.

## 7. Success metrics

- After release, `{container="ramble"} | json | msg=~"update\\."` in Loki shows no `update.security` line on the production server (it runs the latest release), and older instances log `update.available` within about 25 minutes of a new release reaching the update service.
- The update service counts the production server as one installation across redeploys.
- A CLI at `v0.6.0` prints no warning for GHSA-pq9v-vf2c-25hw (component `server` only).
- No request to the GitHub releases API for update information remains in the codebase.

## 8. Open questions

- None. Decided 2026-12-04: the CLI warns for every severity, including `low`.
