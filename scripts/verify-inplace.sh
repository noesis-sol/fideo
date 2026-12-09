#!/bin/sh
# scripts/verify-inplace.sh: the exhaustive check of --overwrite replacement (internal/fideo/encode.go).
#   scripts/verify-inplace.sh           run the real worker killed before, and failing at, every file operation; fails on a broken property
#   scripts/verify-inplace.sh mutants   show that each property can fail, by breaking the code it guards
# See .claude/skills/verify-in-place-replace/SKILL.md for how to read the result.
set -e
cd "$(dirname "$0")/.."

case "${1:-check}" in
check)
	exec go test -tags=formal -count=1 -v -run '^TestInPlaceExplore$' ./internal/fideo
	;;
mutants)
	FIDEO_INPLACE_MUTANTS=1 exec go test -tags=formal -count=1 -v -run '^TestInPlaceMutants$' ./internal/fideo
	;;
*)
	echo "usage: $0 [check|mutants]" >&2
	exit 2
	;;
esac
