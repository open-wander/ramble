# Norman Config

## Session Limits
max_tasks_per_session: 15
warn_at_tasks: 12

## Project
name: Ramble
repo: /Users/stokvis/dev/open-wander/ramble
created: 2026-05-30

## Commands (from Makefile / project)
build: go build -o bin/ramble ./cmd/ramble
test: go test ./...
security: make govulncheck osv-scan
gosec: gosec ./...
lint: go vet ./... && go vet -tags=security ./... && make staticcheck

## Subagent Defaults
default_subagent: golang-pro

## Model Strategy
advisor_mode: always
default_model: sonnet
quick_model: haiku
progress_compress_after: 10
advisor_model: opus  # any valid model
verify_rigor: single  # single | adversarial - Mode 5 verification depth
security_max_reqs_per_prd: 8  # positive integer - Mode 10 requirements verified per PRD; extras are logged

## Cleanup
sweep_mode: offer  # off | offer | auto - post-phase sweep (Mode 9)
