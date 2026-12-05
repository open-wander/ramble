# AGENTS.md

Instructions for coding agents working in this repository. `CLAUDE.md` imports this file.

## What Ramble is

Ramble is a registry for HashiCorp Nomad job files and Nomad Packs. One Go binary, `ramble`, contains both parts:

- `ramble server` runs the registry web application and the `/v1` JSON API. The public instance is https://ramble.openwander.org.
- Every other command is the CLI: searching, rendering and running packs and jobs, managing registries, and publishing.

Stack: Go (module `rmbl`), Fiber v2, GORM on PostgreSQL, server-rendered `html/template` views with htmx, Hyperscript and Tailwind CSS, and Cobra for the CLI.

## Layout

| Path | Contents |
|------|----------|
| `cmd/ramble` | Entry point and end-to-end tests |
| `cmd/openapi-convert` | Converts the generated Swagger 2.0 spec to OpenAPI 3 |
| `cmd/nomad-vars` | Writes Nomad variables from `config.yml` |
| `internal/cli` | CLI commands (`cmd`), configuration, update check, generated API client (`apiclient`) |
| `internal/server` | Server setup, routes and middleware |
| `internal/handlers` | HTTP handlers for the web UI and the `/v1` API |
| `internal/services` | API tokens, email, GitHub, logger, organisations, resources, versions |
| `internal/database` | Connection, `AutoMigrate`, seed data, test helper |
| `internal/models` | GORM models |
| `internal/pack`, `internal/render`, `internal/nomad` | Pack fetching and caching, template rendering, Nomad submission |
| `internal/security` | SSRF-protected HTTP client |
| `views` | HTML templates (`layouts`, `partials`, pages) |
| `public` | Static files; third-party JavaScript and CSS are pinned in `public/assets` |
| `api-docs` | Generated Swagger and OpenAPI specs |
| `deploy/nomad` | Nomad job for the public instance |
| `docs` | User documentation |
| `prds` | Planning documents and task lists |
| `scripts` | Local CLI release and macOS signing |

## Commands

| Task | Command |
|------|---------|
| Set up tools and git hooks | `make bootstrap` |
| Build | `make build` (writes `bin/ramble`) |
| Run the server | `make run`, or `make dev` for hot reload with the Tailwind watcher |
| Build CSS | `make css-build` |
| Test | `go test -tags=security ./...` |
| Vet | `go vet ./...` and `go vet -tags=security ./...` |
| Static analysis | `make staticcheck` |
| Security scan | `make gosec` and `govulncheck ./...` |
| Workflow lint | `make actionlint` |
| Tool pins | `make check-pins` |
| API spec and client | `make openapi apiclient`; `make openapi-check` fails when either is out of date |

The `security` build tag enables the security test suites. A plain `go test ./...` does not compile them; CI runs with the tag. Database and end-to-end tests start PostgreSQL with testcontainers, so Docker must be running. Without Docker the database tests fail; the end-to-end tests skip locally and fail in CI. CI also fails when `go fix -diff` reports changes, with and without the tag.

Local server configuration: `config.example.yml` and `SELF-HOSTING.md`.

## Rules

- Static assets are local files in `public/assets`. Do not add CDN links.
- Outbound HTTP requests to user-supplied URLs go through `security.NewProtectedClient`.
- `ramble server` logs JSON through `log/slog` (`internal/services/logger`). Log messages are dotted event names such as `http.request` or `db.slow_query`, with details in fields.
- Logs contain IP addresses and usernames. Do not copy log output into commits, issues or pull requests beyond the lines needed.
- A change to a `/v1` handler or model needs `make openapi apiclient`, with the regenerated files committed.
- Tool versions in the `Makefile` and the `Dockerfile` must match (`make check-pins`).
- Never commit secrets. `config.yml` is local configuration.

## Commits and pull requests

- Conventional commits: `feat:`, `fix:`, `docs:`, `chore:`, `ci:`, with an optional scope, for example `fix(cli):`.
- Every commit carries a `Signed-off-by` line (`git commit -s`). The DCO check is required.
- `main` accepts pull requests only, squash merge. The `DCO`, `test` and `security-scan` checks are required. See `.github/rulesets`.
- The `commit-msg` hook rejects AI-assistant session links. Co-author lines are allowed.
- No contributor names in code, comments, `prds/` files or commit messages. Refer to roles or issue numbers.
- There is no changelog file. Release notes are the GitHub release.

## Releases

1. `gh workflow run release.yml -f bump_type=patch` (or `minor`, `major`). The workflow needs one approval. It tags the release, builds and pushes `ghcr.io/open-wander/ramble:<version>`, and deploys `deploy/nomad/ramble.nomad.hcl`. Details: `docs/deployment.md`.
2. On the Mac that holds the Developer ID identity, check out the new tag and run `make release-cli`. It runs GoReleaser through `scripts/release-cli-local.sh`: signed and notarised macOS binaries, Linux and Windows archives, and the Homebrew cask `ramble` in `open-wander/homebrew-tap`. Return to `main` afterwards.

## Update check

The CLI and the server check `https://updates.openwander.org/v1/ramble/check` through the shared client package `github.com/open-wander/updates/updatecheck`. Ramble's side is in `internal/rambleupdate` (request body, installation ID), `internal/cli/update` (CLI cache and notices) and `internal/server/update_check.go` (periodic server check).

- The request body has only `version`, `os`, `arch`, `role` (`cli` or `server`) and `instance_id`. The service rejects unknown fields.
- The CLI checks at most once per UTC day, caches the reply in the user cache directory, and prints notices on stderr only. It skips `ramble server`, `ramble version`, root help and development builds.
- The server checks within 30 seconds of start and then about every 24 hours. It logs `update.available` (INFO) and `update.security` (WARN).
- The CLI's installation ID is in `instance-id` in the CLI config directory; the server's is in the `installations` table.
- `RAMBLE_NO_UPDATE_CHECK` or `CI` stops the check; `RAMBLE_NO_USAGE_ID` leaves the ID out.
- Tests use a local TLS test server and never contact the live service.

Security advisories for Ramble carry a line `Components: cli`, `Components: server` or `Components: cli, server`. `Components: none` keeps an advisory out of the update feed.

## Data retention

`internal/server/maintenance.go` runs a daily job: it deletes audit log rows older than 12 months and erases soft-deleted users (`internal/services/privacy`). Admin user deletion erases personal fields in the same transaction and keeps the username reserved. The public notice at https://openwander.org/privacy states these periods; change it when they change.

## Production logs

Every nomad-prod task's stdout and stderr is in Loki on the home Pi cluster (about two weeks), readable from any tailnet device with no credential. Agents with the `prod-logs` skill use it (`loki.sh '<logql>' [since] [limit]`). Raw API and the shared rules: `TydeWhatMay/infra` `platform/alloy/README.md`.

- Selector: `{container="ramble"}` (`deploy/nomad/ramble.nomad.hcl`).
- Format: JSON on stdout since v0.5.17 (2026-10-10 21:00 UTC). Before that it was text: Fiber access lines and GORM SQL traces with ANSI colours. Since v0.5.18 each start logs one `server.started` line (`addr`, `version`). Since v0.5.22 the logger is `log/slog` with the same keys and fields. Stdlib `log` output from dependencies is `msg="stdlib.log"` with the text in `text`.
- Requests are `msg="http.request"` with `request_id`, `method`, `path`, `status`, `duration_ms`, `client_ip`. Database: `db.slow_query` (WARN, over 200 ms) and `db.query_error` (ERROR); fast queries are not logged. Since v0.5.18 SQL, handler and webhook lines carry the request's `request_id`; panics log `http.panic`; audit events are `audit.recorded`.
- `level` is not a label; filter after `| json`. Add `| __error__=""` to any metric query: the pre-v0.5.17 lines do not parse, and Loki fails the whole query on a parse error.

```
{container="ramble"} | json | level=~"ERROR|WARN" | __error__=""
{container="ramble"} | json | msg="http.request" | status >= 500
{container="ramble"} | json | msg=~"db\\.(slow_query|query_error)"
{container="ramble"} |= "<request-id>"
{container="ramble", stream="stderr"}                                          # panics
sum by (msg, level) (count_over_time({container="ramble"} | json | __error__="" [1h]))   # metric (-m)
```

Edge view of the same request (Traefik, JSON): `{job="traefik-access"} |~ "^\\{" | json | RequestHost="ramble.openwander.org"`.

Never use a Nomad token to read logs.
