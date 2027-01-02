#!/usr/bin/env bash
# Runs every Go fuzz target for FUZZ_TIME (default 30s), one after the other.
# `go test -fuzz` takes a single target per run, hence the loop.
#   scripts/fuzz.sh                       every target
#   scripts/fuzz.sh ./internal/relay      the targets of one package
# A failing input is written to testdata/fuzz/<target>/ of the package: commit it
# with the fix, `go test` then replays it forever.
set -euo pipefail

cd "$(dirname "$0")/../server"

failed=()
while IFS=: read -r file _ line; do
  target=$(sed -E 's/^func (Fuzz[A-Za-z0-9_]*)\(.*/\1/' <<<"$line")
  package=./$(dirname "${file#./}")
  echo "=== $package $target"
  go test "$package" -run '^$' -fuzz "^${target}\$" -fuzztime "${FUZZ_TIME:-30s}" || failed+=("$package $target")
done < <(grep -rHnE --include='*_test.go' '^func Fuzz[A-Za-z0-9_]*\(f \*testing\.F\)' "${@:-./internal}" | sort)

if ((${#failed[@]})); then
  printf 'FAILED: %s\n' "${failed[@]}"
  exit 1
fi
