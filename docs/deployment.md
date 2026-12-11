# Deployment Guide

This guide covers automated deployment of Ramble to production.

## Overview

Ramble uses GitHub Actions for automated deployment. When you trigger a release:

1. VERSION file is automatically bumped (v0.3.7 -> v0.3.8)
2. A git tag is created and pushed
3. Docker image is built for amd64 and arm64
4. Image is pushed to GitHub Container Registry
5. Server is updated via SSH (docker compose)
6. Health check verifies the deployment
7. A trusted Mac runs GoReleaser locally to sign and notarize the macOS
   binaries, create the GitHub release, and update the Homebrew cask

## Server Structure

Production runs on a single server with:

```
/opt/wander/
  docker-compose.yml    # Full stack config
  .env                  # Environment variables
  website/              # Static website files
  backup/               # Backup service Dockerfile

/mnt/data/
  postgres/             # Database files
  traefik/              # SSL certs, access logs
  backups/              # Daily SQL backups
  goaccess/             # Analytics reports
  geoip/                # GeoIP database
  htpasswd/             # Basic auth credentials
```

## GitHub Secrets Required

The release workflow reads its secrets from the `release` environment
(Settings > Environments > release), not from repository secrets:

| Secret | Description |
|--------|-------------|
| `NOMAD_ADDR` | Address of the production Nomad cluster |
| `NOMAD_TOKEN` | Nomad ACL token allowed to submit the ramble job |
| `NOMAD_DATACENTER` | Nomad datacenter for the job |
| `HOMEBREW_TAP_TOKEN` | Token that can push to the Homebrew tap |
| `RELEASE_APP_PRIVATE_KEY` | Private key (full PEM) of the release GitHub App |

The App's client ID is a repository variable, `RELEASE_APP_CLIENT_ID`
(Settings > Secrets and variables > Actions > Variables). See
`.github/rulesets/README.md` for the environments.

## Triggering a Release

Releases run only from `main` and need one approval: when the run starts,
bump-version waits on the `release-approval` environment (Actions > the run >
Review deployments). The build, deploy and provider notification then run
without further prompts, using the secrets in the `release` environment. See
`.github/rulesets/README.md` for both environments.

Before deploy, the `scan-image` job scans the pushed image with osv-scanner
(`scripts/scan-image.sh`) and stops the release when any finding has a CVSS
score of 7.0 or more. The image is already in GHCR at that point; fix the
finding (usually a newer base image or Go version) and release again. Run the
same scan locally with `make osv-image SCAN_IMAGE=<image>`.

### Option 1: GitHub Actions UI

1. Go to Actions > "Release and Deploy"
2. Click "Run workflow"
3. Select version bump type:
   - **patch**: 0.3.7 -> 0.3.8 (bug fixes)
   - **minor**: 0.3.7 -> 0.4.0 (new features)
   - **major**: 0.3.7 -> 1.0.0 (breaking changes)
4. Choose deployment targets
5. Click "Run workflow"

### Option 2: Command Line

Using Make:

```bash
# Interactive - prompts for version type
make release

# Direct commands
make release-patch   # v0.3.7 -> v0.3.8
make release-minor   # v0.3.7 -> v0.4.0
make release-major   # v0.3.7 -> v1.0.0
```

The GitHub workflow creates the tag and deploys the container, but intentionally
does not publish CLI binaries by default. After the workflow creates the tag,
update the local checkout and publish the signed CLI release from the Mac that
holds the Developer ID identity and notary profile:

```bash
git pull --ff-only
git fetch --tags
make release-cli
```

`make release-cli` requires:

- `Developer ID Application: Lance Norman Haig (VC27MNBWFP)` in the login
  Keychain;
- a `notarytool` profile named `VC27MNBWFP-notary`;
- authenticated `gh` access to both `open-wander/ramble` and
  `open-wander/homebrew-tap`.

Using GitHub CLI:

```bash
gh workflow run release.yml -f bump_type=patch
```

## What Happens During Deployment

1. **Version Bump**: the latest tag is bumped and the new tag pushed
2. **Docker Build**: multi-arch image (amd64 + arm64) on the self-hosted runner
3. **Push to GHCR**: `ghcr.io/open-wander/ramble:<version>` and `:latest`, with provenance attestation
4. **Deploy**: the self-hosted runner runs `deploy/nomad/ramble.nomad.hcl`
   against the Nomad cluster with `-var image=<that tag>`. The job spec in
   git is the deployment; nothing is edited on any server. The platform
   (Traefik, Postgres, backups) is operated outside this repository.
5. **Health Check**: the public URLs are verified
6. **GitHub Release**: Run `make release-cli` locally to sign and notarize the
   macOS binaries, create the release, and update Homebrew

## Monitoring Deployment

Watch the workflow progress:
```bash
gh run watch
```

Check container status on server:
```bash
ssh user@server "cd /opt/wander && docker compose ps"
ssh user@server "docker compose -f /opt/wander/docker-compose.yml logs -f ramble"
```

## Rollback

To rollback to a previous version:

```bash
# SSH to server
ssh user@server

# Change to wander directory
cd /opt/wander

# Update to specific version
sed -i 's|ghcr.io/open-wander/ramble:[0-9.]*|ghcr.io/open-wander/ramble:0.3.6|' docker-compose.yml

# Pull and restart
docker compose pull ramble
docker compose up -d ramble

# Verify
docker compose ps
curl -I https://ramble.openwander.org
```

## Manual Deployment

If you need to deploy without GitHub Actions:

```bash
# Build and push locally
make docker-build
make docker-push

# Or on server, just pull latest
ssh user@server "cd /opt/wander && docker compose pull ramble && docker compose up -d ramble"
```

## Troubleshooting

### Deployment failed

Check that:
- `NOMAD_ADDR` in the `release` environment is the production cluster's full
  URL, including the scheme (an empty value fails with
  `unsupported protocol scheme ""`)
- `NOMAD_TOKEN` is valid and allowed to submit the job
- The self-hosted runner is online and can reach the Nomad API

### Container won't start

Check logs:
```bash
ssh user@server "docker compose -f /opt/wander/docker-compose.yml logs ramble"
```

### Health check fails but container is running

The container may need more time to start. Check if it's healthy:
```bash
ssh user@server "docker inspect ramble --format='{{.State.Health.Status}}'"
```
