#!/usr/bin/env bash
# scan-image.sh IMAGE [MIN_SCORE]
# Scans a container image with osv-scanner and fails when any finding has a
# CVSS score of MIN_SCORE (default 7.0, high and critical) or more. Lower and
# unscored findings are listed but do not fail.
set -euo pipefail

image=${1:?usage: scan-image.sh IMAGE [MIN_SCORE]}
min=${2:-7.0}
scanner=${OSV_SCANNER:-osv-scanner}
out=$(mktemp)
trap 'rm -f "$out"' EXIT

# osv-scanner exits 1 when it finds anything; the JSON decides.
"$scanner" scan image --format json "$image" >"$out" 2>/dev/null || true
if ! jq -e '.results' "$out" >/dev/null 2>&1; then
  echo "osv-scanner produced no results for $image" >&2
  exit 2
fi

report=$(jq -r '
  [.results[].packages[]
   | .package as $p
   | .groups[]
   | {name: $p.name, version: $p.version, ecosystem: $p.ecosystem,
      score: (.max_severity // ""), ids: (.ids | join(","))}]
  | unique_by(.name, .ids)
  | sort_by(-((.score | tonumber? ) // 0))
  | .[] | [.score, .ecosystem, .name, .version, .ids] | @tsv' "$out")

echo "$report" | column -t -s $'\t'
failing=$(jq -r --argjson min "$min" '
  [.results[].packages[].groups[] | (.max_severity // "" | tonumber? ) // 0 | select(. >= $min)] | length' "$out")
if [ "$failing" -gt 0 ]; then
  echo "$failing finding(s) with a score of $min or more in $image" >&2
  exit 1
fi
echo "no findings with a score of $min or more in $image"
