#!/usr/bin/env bash
set -euo pipefail

root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." >/dev/null 2>&1 && pwd)"
cd "$root_dir"

identity="${MACOS_SIGN_IDENTITY:?MACOS_SIGN_IDENTITY is required}"
profile="${MACOS_NOTARY_PROFILE:?MACOS_NOTARY_PROFILE is required}"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "error: signed CLI releases must run on macOS" >&2
  exit 1
fi

if [[ -n "$(git status --porcelain)" ]]; then
  echo "error: working tree must be clean before releasing" >&2
  exit 1
fi

tag="$(git describe --tags --exact-match HEAD 2>/dev/null || true)"
if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "error: HEAD must be an exact semantic-version tag (for example v0.5.10)" >&2
  exit 1
fi

if ! grep -Fq "\"$identity\"" < <(security find-identity -v -p codesigning); then
  echo "error: Developer ID identity is unavailable: $identity" >&2
  exit 1
fi

if ! xcrun notarytool history \
  --keychain-profile "$profile" \
  --output-format json >/dev/null; then
  echo "error: the notary profile '$profile' cannot reach Apple's notary service." >&2
  echo "Unlock the login keychain, or store the profile again with" >&2
  echo "  xcrun notarytool store-credentials $profile --team-id <team ID> --apple-id <Apple ID>" >&2
  exit 1
fi

if [[ -z "${GITHUB_TOKEN:-}" ]]; then
  GITHUB_TOKEN="$(gh auth token)"
  export GITHUB_TOKEN
fi

if [[ -z "${HOMEBREW_TAP_TOKEN:-}" ]]; then
  HOMEBREW_TAP_TOKEN="$GITHUB_TOKEN"
  export HOMEBREW_TAP_TOKEN
fi

echo "Publishing signed CLI release $tag..."
goreleaser release --clean
