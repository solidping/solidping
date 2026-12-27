#!/usr/bin/env bash
# Self-test for scripts/check-action-pins.sh, using fixture workflows in a temp dir.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

sha=ed142fd0673e97e23eac54620cfb913e5ce36c25

# check <pass|fail> <uses value>
check() {
    printf 'steps:\n  - uses: %s\n  - name: x\n    uses: %s\n' "$2" "$2" > "$tmp/w.yml"
    local got=pass
    "$here/check-action-pins.sh" "$tmp" >/dev/null 2>&1 || got=fail
    [[ "$got" == "$1" ]] || { echo "FAIL: '$2' should $1" >&2; exit 1; }
}

check pass 'actions/checkout@v7.0.1'
check pass '"actions/checkout@v7.0.1"'
check pass 'actions/cache/restore@v6.1.0 # a comment'
check pass './.github/actions/go-cache'
check pass "aquasecurity/trivy-action@$sha # v0.36.0"

check fail 'actions/checkout@v7'
check fail 'actions/checkout@v7.0'
check fail 'actions/checkout@main'
check fail 'actions/checkout'
check fail "actions/checkout@$sha # v7.0.1"
check fail 'aquasecurity/trivy-action@v0.36.0'

echo "check-action-pins self-test passed"
