# Tasks

Phase 19 (shared update check) is open. Phases 1-11 complete (prd-security-bugfix; Phase 6 from infra `docs/prod-logging.md`). Phases 12-18: programmatic management (#65), shipped in Ramble v0.6.0 and v0.6.1 with terraform-provider-ramble v0.1.0 and v0.2.0; PRD [done/prd-programmatic-management.md](done/prd-programmatic-management.md). Full history in [TASKS-archive.md](TASKS-archive.md);
verification in [verification.md](verification.md). PRD: [done/prd-security-bugfix.md](done/prd-security-bugfix.md).

## Phase 1: Authorization — 2 tasks completed 2026-05-31 (see [TASKS-archive.md](TASKS-archive.md))
## Phase 2: Fetch Hardening — 2 tasks completed 2026-05-30 (see [TASKS-archive.md](TASKS-archive.md))
## Phase 3: Auth Hardening — 2 tasks completed 2026-05-31 (see [TASKS-archive.md](TASKS-archive.md))
## Phase 4: Cleanup — 1 task completed 2026-05-31 (see [TASKS-archive.md](TASKS-archive.md))
## Phase 5: Review Follow-ups — 5 tasks completed 2026-05-31 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 6: Structured logging — 6 tasks completed 2026-10-11 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 7: Logging standard gaps — 5 tasks completed 2026-10-11 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 8: Logging test hardening — 11 tasks completed 2026-10-11 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 9: Webhook CSRF bug and code debt — 13 tasks completed 2026-10-11 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 10: CI and runtime maintenance — 3 tasks completed 2026-10-14 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 11: zerolog to log/slog — 5 tasks completed 2026-10-14 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 12: API tokens — 3 tasks completed 2026-11-26 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 13: API contract — 3 tasks completed 2026-11-26 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 14: Resource write API — 6 tasks completed 2026-11-26 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 15: Organisation API — 4 tasks completed 2026-11-26 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 16: CLI — 2 tasks completed 2026-11-26 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 17: Terraform provider and release — 6 tasks completed 2026-11-27 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 18: #65 review fixes (v0.6.1) — 10 tasks completed 2026-12-03 (see [TASKS-archive.md](TASKS-archive.md))

## Phase 19: Shared update check and install counting

Move the CLI to the shared update service, add the server check, count installations. Contract: open-wander/updates `docs/product-file.md` and `prds/done/prd-ramble-check.md` section 5. The CLI warns for every severity (decided 2026-12-04).

| # | Task | PRD | Status | Notes |
|---|------|-----|--------|-------|
| 19.1 | Require `github.com/open-wander/updates v0.2.0`; shared Ramble-side package (for example `internal/updatecheck`): check body builder with os/arch mapping and version normalisation, `newInstanceID`, `RAMBLE_NO_USAGE_ID` handling, CLI `instance-id` file in the CLI config directory (reuse `internal/cli/config` path logic), client constructor with injectable base URL and HTTP client (US-001, US-002 CLI part, FR-1 to FR-4, FR-9) | [prd-shared-update-check.md](active/prd-shared-update-check.md) | DONE (2026-12-04) | internal/rambleupdate: BuildCheckBody, ValidVersion, NewInstanceID, ValidInstanceID, UsageIDDisabled, CLIInstanceID (temp file + rename, 0600, returns an ID only once saved), NewClient; config.Dir(); updates v0.2.0 in go.mod |
| 19.2 | CLI switch: POST via `CheckProduct` with role `cli`, cache of product file and UTC day, at most one request per UTC day, update notice and per-run security warning from the cached file, stderr only; remove the GitHub fetch and the version comparison code; delete unused `internal/services/version` (US-003, US-004, US-006, FR-5 to FR-8) | [prd-shared-update-check.md](active/prd-shared-update-check.md) | DONE (2026-12-04) | CLI on POST /v1/ramble/check via CheckProduct; cache {checked UTC date, file}, atomic 0600; Start/Pending: cached report evaluated synchronously, request in background, a clean refresh replaces a cached advisory; security blocks plus one upgrade hint on stderr; `ramble version` no longer checks; internal/services/version deleted. Cache stores the re-marshalled parsed file (the client does not expose raw bytes) |
| 19.3 | Server check: single-row installation table via AutoMigrate with a race-safe insert, goroutine started from `internal/server` through `updatecheck.Run` with role `server`, `update.available` (info) and `update.security` (warn) slog lines, silent on failure, skipped when disabled or a dev build (US-002 server part, US-005, FR-7, FR-8) | [prd-shared-update-check.md](active/prd-shared-update-check.md) | DONE (2026-12-04) | models.Installation (id 1, char(32), no soft delete) in AutoMigrate; ON CONFLICT DO NOTHING then read, silent GORM session; update.available INFO, update.security WARN, one DEBUG update.check_failed; started in server.Run before Listen when enabled and the version is semver |
| 19.4 | Docs: `docs/cli/overview.md`, `SELF-HOSTING.md` (new section and env table), `AGENTS.md` update check section, privacy notice link (US-007) | [prd-shared-update-check.md](active/prd-shared-update-check.md) | DONE (2026-12-04) | docs/cli/overview.md update check rewritten (fields, ID file, notices, three variables); SELF-HOSTING.md Update Check section and env rows; AGENTS.md present tense. Privacy notice link added 2026-12-04: https://openwander.org/privacy |
| 19.5 | OPERATOR: release gate. Wait for the update service v0.2.0 to serve `/v1/ramble/check` (the Wander session reports it) and for the Ramble privacy notice to cover the check; then release Ramble and run `make release-cli` (FR-10) | [prd-shared-update-check.md](active/prd-shared-update-check.md) | TODO | needs: 19.4. Service gate met 2026-12-04 (v0.2.0 serves /v1/ramble/check); privacy notice drafted in open-wander/wander-website feat/privacy-page, must be live before release |
| 19.6 | Audit log retention: daily job in `ramble server` deletes `audit_logs` rows older than 12 months, `audit.purged` INFO with count, `audit.purge_failed` WARN (US-008, FR-11) | [prd-shared-update-check.md](active/prd-shared-update-check.md) | DONE (2026-12-04) | internal/services/privacy PurgeAuditLogs (cutoff now.AddDate(0,-12,0)); internal/server/maintenance.go daily job via updatecheck.Run, not gated by the update check variables; audit.purged INFO, audit.purge_failed WARN |
| 19.7 | Erase personal data on admin user deletion: clear personal fields with a unique non-address email placeholder, hard-delete API tokens, keep the username reserved; the 19.6 daily job erases users deleted earlier (US-009, FR-12) | [prd-shared-update-check.md](active/prd-shared-update-check.md) | DONE (2026-12-04) | EraseUser (Unscoped map Updates, placeholder deleted-<id>-<random> without '@', PasswordChangedAt bump, API tokens hard-deleted) in the DeleteUser transaction; EraseDeletedUsers matches the exact placeholder prefix (emails are not validated, so '@' is not a marker); user.erased / user.erase_failed; review fixed the marker, placeholder collision, go fix and test cleanup; all mutants killed |
| 19.8 | Serve avatars from Ramble: `/avatars/:id` with a DB-stored copy fetched through the SSRF-protected client, refreshed after 7 days, sniffed image types, 1 MiB cap; templates and CSP updated; erasure deletes the copy (US-010, FR-13) | [prd-shared-update-check.md](active/prd-shared-update-check.md) | DONE (2026-12-05) | models.Avatar in AutoMigrate; GET /avatars/:id (handlers/avatars.go) via NewProtectedClient, https only incl. redirects, sniffed png/jpeg/gif/webp, 1 MiB cap, 7-day refresh, stale fallback, 15-minute in-memory retry window after a failure; store guarded by live user and unchanged avatar_url (FOR SHARE) so an erase cannot be undone; templates use /avatars/<id>; CSP img-src 'self' data:; "avatars" reserved; EraseUser deletes the copy; all 19 mutants killed |
