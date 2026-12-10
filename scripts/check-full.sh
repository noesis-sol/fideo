#!/bin/sh
# scripts/check-full.sh: every check, scripts/check-fast.sh then the slower suites. orchestra runs it once at
# the end of a run.
# orchestra init wrote it; it is the project's to edit. Each suite is one command, run from the
# repository's root, and finds its own test files: a new test in an existing suite needs no edit here.
set -e
cd "$(dirname "$0")/.."

# from the merge check
printf '%s\n' 'SUITE: scripts/check-fast.sh'
scripts/check-fast.sh

# unit + integration tests, from .github/workflows/ci.yml:54
printf '%s\n' 'SUITE: unit + integration tests'
go test -tags=integration ./...

# every order of keys and worker messages through the batch handlers
printf '%s\n' 'SUITE: exhaustive batch check'
scripts/verify-batch.sh

# the real --overwrite worker, killed before and failing at every file operation
printf '%s\n' 'SUITE: exhaustive --overwrite check'
scripts/verify-inplace.sh

# which file every encode writes, over every small directory of awkward names and spellings
printf '%s\n' 'SUITE: exhaustive output-destination check'
scripts/verify-destinations.sh
