#!/usr/bin/env bash
# Every GitHub Action is pinned to an exact release tag (`actions/checkout@v7.0.1`):
# not a floating tag (`@v7`), not a branch, not a commit SHA. Renovate bumps them.
#
# Usage: check-action-pins.sh [dir], default .github
set -euo pipefail

root="${1:-.github}"

# Pinned to a commit on purpose: trivy-action's tags were rewritten in a
# supply-chain attack before.
sha_pinned='aquasecurity/trivy-action'

status=0
while IFS= read -r match; do
    ref="$(sed -E "s/^.*uses:[[:space:]]*[\"']?([^\"'[:space:]]+).*$/\1/" <<<"$match")"
    [[ "$ref" == ./* ]] && continue # local action

    if [[ "${ref%@*}" == "$sha_pinned" ]]; then
        [[ "$ref" =~ @[0-9a-f]{40}$ ]] && continue
        want="a commit SHA"
    else
        [[ "$ref" =~ @v?[0-9]+\.[0-9]+\.[0-9]+$ ]] && continue
        want="an exact release tag, like @v1.2.3"
    fi
    echo "${match%%uses:*}$ref must be pinned to $want" >&2
    status=1
done < <(grep -rnE --include='*.yml' --include='*.yaml' '^[[:space:]]*(-[[:space:]]+)?uses:' "$root")

[[ "$status" -eq 0 ]] && echo "action pins check passed"
exit "$status"
