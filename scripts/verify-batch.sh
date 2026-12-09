#!/bin/sh
# scripts/verify-batch.sh: the exhaustive check of the batch state machine (internal/fideo/handlers.go).
#   scripts/verify-batch.sh           explore every order of keys and worker messages; fails on a broken property
#   scripts/verify-batch.sh mutants   show that each property can fail, by breaking the code it guards
# See .claude/skills/verify-batch-state-machine/SKILL.md for how to read the result.
set -e
cd "$(dirname "$0")/.."

case "${1:-check}" in
check)
	exec go test -tags=formal -count=1 -v -run '^TestBatchExplore(Fields)?$' ./internal/fideo
	;;
mutants)
	FIDEO_BATCH_MUTANTS=1 exec go test -tags=formal -count=1 -v -run '^TestBatchExploreMutants$' ./internal/fideo
	;;
*)
	echo "usage: $0 [check|mutants]" >&2
	exit 2
	;;
esac
