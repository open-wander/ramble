# Tasks

Phases 1-11 complete (prd-security-bugfix; Phase 6 from infra `docs/prod-logging.md`). Phases 12-17: programmatic management (#65), target Ramble v0.6.0 + terraform-provider-ramble v0.1.0. Full history in [TASKS-archive.md](TASKS-archive.md);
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

## Phase 17: Terraform provider and release

| # | Task | PRD | Status | Notes |
|---|------|-----|--------|-------|
| 17.1 | OPERATOR: create repo `open-wander/terraform-provider-ramble`; give step-by-step instructions when reached | [prd-programmatic-management.md](active/prd-programmatic-management.md) | DONE (2026-11-27) | repo created from the scaffolding template; DCO app; ruleset in .github/rulesets |
| 17.2 | Provider scaffold (plugin-framework), config, `oapi-codegen` client, `ramble_resource` resource + data source, import, acceptance tests vs Ramble container (US-014) | [prd-programmatic-management.md](active/prd-programmatic-management.md) | DONE (2026-11-27) | split: provider#4 skeleton, generated client, acceptance env (Ramble from source + Postgres); provider#5 ramble_resource |
| 17.3 | `ramble_organization`, `ramble_organization_member` resources + data source, import, acc tests, tfplugindocs, examples (US-014) | [prd-programmatic-management.md](active/prd-programmatic-management.md) | DONE (2026-11-27) | provider#6 ramble_organization, ramble_organization_member, data source; examples/complete |
| 17.4 | Automated provider pipeline: repository_dispatch from Ramble release, regenerate + PR, tag on merge, signed GoReleaser publish (US-015) | [prd-programmatic-management.md](active/prd-programmatic-management.md) | DONE (2026-11-27) | ramble#74 notify-provider; provider#7 regenerate.yml, tag-release.yml, release.yml (GPG), failure issues. Regeneration verified by hand for v0.6.0 (no diff); ramble notify-provider failed at v0.6.0 (variable added after the run) and is first proven at the next release |
| 17.5 | Invite the issue author (#65) to the provider repo; collect feedback before tagging v0.1.0 | [prd-programmatic-management.md](active/prd-programmatic-management.md) | DONE (2026-11-27) | issue author invited to the provider repo by the operator; v0.1.0 tagged without waiting for feedback, at the operator's call |
| 17.6 | Release Ramble v0.6.0 and provider v0.1.0; update #65 | [prd-programmatic-management.md](active/prd-programmatic-management.md) | DONE (2026-11-27) | Ramble v0.6.0 released; provider v0.1.0 tagged. norman verify and a trimmed norman secure (#65 PRD) run after the release, at the operator's call |

## Phase 18: #65 review fixes (v0.6.1)

From the norman verify and trimmed norman secure run of 2026-11-27 ([verification.md](verification.md)). Each fix starts with a failing test that reproduces the finding.

| # | Task | PRD | Status | Notes |
|---|------|-----|--------|-------|
| 18.1 | HIGH: CLI pack cache path traversal. A registry-supplied version like `v1.tar.gz#/../../..` escapes the cache dir and extractTarGz overwrites files in the user's home. Validate versions on the server (create/version API and web: a safe charset, no `/`, `..`, `#`, `?`) and in the CLI before any path or URL use; extractTarGz must check against the real cache root | - | DONE (2026-11-27) | names.IsValidVersion `^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$` on create, add version and webhook tags (tags with `/` now rejected, webhook answers 422 and records a failure); CLI validates host/namespace/name/version, writes through os.OpenRoot, extractTarGz rejects absolute and `..` entries and skips links; download URL path-escapes the version. Was: internal/pack/cache.go, internal/services/resource/create.go validateVersion, internal/cli/cmd/pack_run.go. Reproduction: cache.Store with that version resolves to the home dir |
| 18.2 | HIGH: web edit of an org-owned resource moves it to the creator's personal namespace (no `<option selected>` for the current org; empty owner clears OrganizationID). Also: a plain member can move a resource into an org they own. Preserve the current owner when unchanged; moving out of or into an org needs owner rights on the source org | - | DONE (2026-11-28) | UpdateResource owner: "" unchanged, "personal" (the acting user's namespace), "org:<id>" (strict parse). A move out of an org needs the owner role on the source org; a missing org and a non-member org both give ErrUnauthorized (no existence oracle); collision check against the target namespace; audit resource.transfer {from,to}; form marks the current owner selected. /v1 unchanged (PATCH uses PatchResource, namespace immutable). Draft advisory GHSA-pq9v-vf2c-25hw. Was: views/edit_resource.html:99-101, internal/handlers/resource_crud.go:279, internal/services/resource/service.go:183-227 |
| 18.3 | HIGH, OPERATOR + agent: release supply chain. Any Write collaborator can deploy to production, sign a provider release, or read release secrets; fork PRs can target the self-hosted runner. Agent: `environment: release` on secret-using jobs, release only from main, tag-release checks every commit author on the regen PR. Operator: environments with required reviewers, tag rulesets (`v*` creation for admins and the App only) in both repos, fork-PR approval for all outside contributors, runner restricted to release.yml, last-push approval in the provider ruleset | - | IN PROGRESS (agent part done 2026-11-28; operator steps pending) | Ramble: release only from main; `release` environment on bump-version, deploy, release, notify-provider; deploy by image digest; tags.json (v* no delete/update). Provider: `release` env on goreleaser, `automation` env on regenerate and tag-release (now pull_request_target); tag-release requires one commit, App author and committer, only internal/client files; regenerate uses only a ramble tag whose commit is on main, fetched by SHA; rulesets main (1 approval, last push), tags (v* creation admin + App), regen/** (App only). Operator: environments and secrets, App bypass on provider tags and regen rulesets, runner group, fork-PR approval. Draft advisory GHSA-2wcj-fvx5-m238 |
| 18.4 | MEDIUM: API tokens survive a password reset. Revoke all of a user's tokens on password reset or change, and audit it | - | DONE (2026-11-28) | apitoken RevokeAllForUser (one conditional UPDATE); PostResetPassword saves the password and revokes tokens in one transaction, checks the save error (500, auth.reset_save_failed), audits token.revoke_all {count, reason} and says how many were revoked. Other account paths checked: admin delete (Authenticate already rejects deleted users), admin email edit (unverified email already blocks tokens); no in-app password change. Was: internal/services/apitoken, password reset handler |
| 18.5 | MEDIUM: unbounded tag list on POST/PATCH /v1/resources (per-tag queries in one transaction). Cap the count and length, with 422 | - | DONE | internal/services/resource/create.go:86 |
| 18.6 | MEDIUM: an organisation can be created over the namespace of an admin-deleted (soft-deleted) user | - | DONE | internal/services/org/org.go:38, namespace uniqueness across users and orgs |
| 18.7 | LOW batch: revoke without verified email; terminal escapes in CLI list/info/search/run output; RAMBLE_TOKEN tied to one registry; a deleted member breaks org pages and cannot be removed via the API; `Session expired` JSON shape on /v1 (FR-6); verify and fix the soft-delete filter on GET /v1/registries and /v1/registries/search (critic gap, not yet confirmed); web edit name/type validation; edit form Cancel link uses the creator's username for org resources; the owner check in UpdateResource runs without a row lock; marking a password reset link used is SELECT then Save, so two concurrent resets with one link can both pass (make it a conditional UPDATE) | - | DONE (2026-11-28) | Three PRs: CLI (#83: escapes stripped at every print site, RAMBLE_TOKEN for the default registry only); auth/API (#84: revoke without verified email, write limit per user, failed-auth and read limiters, stale session cookie ignored on /v1, reset link marked used by one conditional UPDATE, registries list/search filter deleted rows, confirmed real); orgs/resources (this PR: deleted members render and can be removed, members can leave, membership and UpdateResource checks under row locks, web edit validates name/type on change with a case-insensitive collision check, Cancel link uses the namespace). Follow-ups in 18.10 |
| 18.9 | Check `ramble pack run` against a real GitHub archive: extractTarGz takes the root dir from the first tar entry, which may be `pax_global_header`, so the repo-name prefix may not be stripped (pre-existing, found in the 18.1 review) | - | DONE (2026-12-02) | Confirmed with the ramble v0.6.0 GitHub archive: Go's tar reader returns `pax_global_header` (type g) first, so files landed under `ramble-0.6.0/`. extractTarGz now skips global headers before taking the root dir. Was: internal/pack/cache.go |
| 18.10 | LOW follow-ups from the 18.7 reviews: admin org pages preload members with the default scope (same deleted-user render crash) and admin role change/remove run without the org row lock; GET /v1/orgs/{name}/members hides soft-deleted members, so an API-only owner cannot find their username; when a deleted and a live username differ only by case, the API removes the live one; the /v1 limiters run after the session middleware; the failed-auth limiter sweep is O(n) per failure | - | TODO | internal/handlers/admin.go, internal/handlers/api_org_members.go, internal/server/server.go |
| 18.8 | PRD text: US-009 audit name is `resource.reset_webhook` (FR-8); US-014/US-015 acceptance tests build Ramble from source at the tag; US-015 spec from the tag's raw URL | [prd-programmatic-management.md](active/prd-programmatic-management.md) | DONE (2026-12-02) | US-009 audit name; US-014 acceptance tests against Ramble built from source; US-015 payload (only the version is used), tag-on-main check, spec by commit raw URL, regen PR tested at the tag |
