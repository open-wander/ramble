# Releasing Ramble

This repository releases Ramble: it tags the version, builds and publishes
the container image, scans it, and publishes the CLI. It does not deploy.
The public instance at ramble.openwander.org is deployed by its operators
from their own infrastructure repository, by image digest. This repository
holds no credentials for the cluster.

## Overview

When you trigger a release:

1. The latest tag is bumped (v0.7.8 -> v0.7.9) and the new tag pushed.
2. The image is built for amd64 and arm64 and pushed to
   `ghcr.io/open-wander/ramble:<version>` and `:latest`, with a provenance
   attestation. The run summary shows the image digest.
3. The image is scanned with osv-scanner.
4. The Terraform provider repository is told about the release.
5. A trusted Mac runs GoReleaser locally to sign and notarise the macOS
   binaries, create the GitHub release, and update the Homebrew cask.

The operators then deploy that version, pinned by digest.

## GitHub secrets

The release workflow reads its secrets from the `release` environment
(Settings > Environments > release), not from repository secrets:

| Secret | Description |
|--------|-------------|
| `HOMEBREW_TAP_TOKEN` | Token that can push to the Homebrew tap |
| `RELEASE_APP_PRIVATE_KEY` | Private key (full PEM) of the release GitHub App |

The App's client ID is a repository variable, `RELEASE_APP_CLIENT_ID`
(Settings > Secrets and variables > Actions > Variables). See
`.github/rulesets/README.md` for the environments.

## Triggering a release

Releases run only from `main` and need one approval: when the run starts,
bump-version waits on the `release-approval` environment (Actions > the run >
Review deployments). The build, scan and provider notification then run
without further prompts.

The `scan-image` job scans the pushed image with osv-scanner
(`scripts/scan-image.sh`) and fails the release when any finding has a CVSS
score of 7.0 or more. The image is already in GHCR at that point; fix the
finding (usually a newer base image or Go version) and release again, and do
not deploy the failed version. Run the same scan locally with
`make osv-image SCAN_IMAGE=<image>`.

### GitHub Actions UI

1. Go to Actions > "Release"
2. Click "Run workflow"
3. Select the version bump type:
   - **patch**: 0.3.7 -> 0.3.8 (bug fixes)
   - **minor**: 0.3.7 -> 0.4.0 (new features)
   - **major**: 0.3.7 -> 1.0.0 (breaking changes)
4. Click "Run workflow"

### Command line

```bash
make release         # prompts for the version type
make release-patch   # v0.3.7 -> v0.3.8
make release-minor   # v0.3.7 -> v0.4.0
make release-major   # v0.3.7 -> v1.0.0

gh workflow run release.yml -f bump_type=patch
```

Watch the run with `gh run watch`.

## Publishing the CLI

The workflow intentionally does not publish CLI binaries by default. After
it has created the tag, update the local checkout and publish the signed CLI
release from the Mac that holds the Developer ID identity and notary profile:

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

## Running your own registry

See [SELF-HOSTING.md](../SELF-HOSTING.md).
