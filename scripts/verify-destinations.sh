#!/bin/sh
# scripts/verify-destinations.sh: the exhaustive check of where encodes write (resolveOutputPath, the
# --overwrite destination and collision rules, the overwrite prompt), over every small directory of awkward names.
#   scripts/verify-destinations.sh           run every batch through the real handlers on the real filesystem; fails on a broken property
#   scripts/verify-destinations.sh mutants   show that each property can fail, by breaking the code it guards
# See .claude/skills/verify-output-destinations/SKILL.md for how to read the result.
set -e
cd "$(dirname "$0")/.."

case "${1:-check}" in
check)
	exec go test -tags=formal -count=1 -v -run '^TestDestinationsExplore$' ./internal/fideo
	;;
mutants)
	FIDEO_DEST_MUTANTS=1 exec go test -tags=formal -count=1 -timeout 60m -v -run '^TestDestinationsMutants$' ./internal/fideo
	;;
*)
	echo "usage: $0 [check|mutants]" >&2
	exit 2
	;;
esac
