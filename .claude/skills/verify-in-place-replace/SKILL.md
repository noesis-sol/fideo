---
name: verify-in-place-replace
description: Exhaustively check fideo's --overwrite replacement (createScratch, finishInPlace, copyFileAttrs, sameFile and the in-place branches of processFile in internal/fideo/encode.go) by running the real worker killed before, and failing at, every file operation. Use before finishing any change to those functions, to tempOutputPath or inPlaceDest, to how processFile cleans up after a failed or cancelled encode, or to any os call in encode.go. Also use for "can --overwrite lose a video", "what if fideo is killed mid-replace", or "is the scratch file safe".
---

# Verify the in-place replacement

With `--overwrite`, fideo encodes to a hidden scratch file next to the destination, then swaps it over the original (`finishInPlace` in `internal/fideo/encode.go`). The original is the user's only copy, so the order of those few file operations matters at every point where fideo can be killed or a call can fail. A unit test checks the clean run. This check stops the run before each operation, and fails each operation, in turn.

## Run it

```bash
scripts/verify-inplace.sh            # the check, about 5s including the compile
scripts/verify-inplace.sh mutants    # shows each property can still fail, about 25s
```

Both need Go and `/bin/sh`. Neither runs ffmpeg, and neither changes the working tree. The check is skipped on Windows, where the stand-ins for ffmpeg cannot run.

`scripts/check-full.sh` does not run it yet: it fails on the open finding below. Add it there once the finding is fixed.

The mutant run prints one line per mutant. `caught` is the good result. `SURVIVED` means the check no longer notices that break. `NOT SHOWN` means the property breaks only in scenarios where the code as it stands already breaks it, so the mutant proves nothing until that is fixed.

## What it checks

The check (`internal/fideo/inplace_explore_test.go`, build tag `formal`) runs the real `processFile` in a temp directory, for each scenario in `ipScenarios`:

1. once untouched, counting the file operations it makes;
2. once per operation, killed just before it (the worker goroutine ends there and every later operation is refused, as after `kill -9`);
3. once per operation, with that operation failing with an I/O error;
4. once per pair, with one operation failing and a kill before a later one.

After each run it looks at the directory and at what the worker reported.

| Property | Promise | If it breaks |
| --- | --- | --- |
| `VideoSurvives` | Whatever happens, the video is still on disk and complete: the original, or the finished re-encode at the destination. | The user's only copy is gone or cut short. |
| `BystandersUntouched` | The encode changes no file but its source, its destination and its own scratch file. | An unrelated file is overwritten or deleted, for example through a link left at the scratch path. |
| `NoStrayOutput` | Nothing half-written is left where a directory scan lists it as a video, and a run with no failed operation leaves no scratch file. | A truncated file is offered as a source on the next run. |
| `NotWiderThanSource` | The re-encode is never readable by anyone the source was not readable by, and the replaced file ends with the source's permissions. | A private clip is world-readable mid-encode, or a shared file comes back owner-only. |
| `ReportMatchesDisk` | Done means the destination holds the complete re-encode (with a note, the untouched source). An error or cancel means the source is untouched. | fideo says done over a missing file. |

### How the real code is run

No function is copied. The inner test compiles `encode.go` through `go test -overlay`, with one mechanical change made by `ipInstrument`: each call to `os.Remove`, `os.Rename`, `os.Stat`, `os.Chmod`, `os.Chtimes` and `os.OpenFile` becomes a call to `ipfs`, which counts it, can stop the run or fail it, and otherwise passes it to `os`. The working tree is not touched.

Two things are stand-ins:

- **ffmpeg and ffprobe** are shell scripts (`ipStubs`) put first on `PATH`. The source file's first line tells the stand-in ffmpeg what to do: write a complete file, write half and exit 1, or write half and wait to be cancelled.
- **A kill** is `runtime.Goexit()` in the worker. Deferred functions do not get to touch the disk, because every later operation is refused.

## Does your change touch it?

Sync commit: `6caba65`. The check was last confirmed to describe the code at this commit.

```bash
git diff 6caba65 -- internal/fideo/encode.go internal/fideo/discover.go
```

Run the check when that diff touches any of these:

| Code | What depends on it |
| --- | --- |
| `encode.go`: `processFile` (the in-place branches, `reportFailure`, cleanup on cancel and failure), `createScratch`, `finishInPlace`, `copyFileAttrs`, `sameFile`, `pathExists`, `tempOutputPath`, `inPlaceDest`, `tempOutputMarker` | Run as they are. Every property. |
| `encode.go`: any call to an `os` function | `ipInstrument` must know it. An unknown call stops the check with "does not intercept". |
| `encode.go`: the arguments ffmpeg and ffprobe are given, and how their exit is read | The stand-ins in `ipStubs` take the output path as ffmpeg's last argument. |
| `discover.go`: `findVideos` | `NoStrayOutput` asks it what a scan would list. |
| Any other non-test file that starts changing files during an encode | `ipOtherFilesChangeNothing` fails until the call is intercepted too. |

## Read the result

A pass prints the number of runs, then `ok`.

A failure prints one block per broken property:

```
BROKEN VideoSurvives
  promise: ...
  harm:    ...
  found:   neither the original nor a complete re-encode is left: clip.mp4 is missing, and clip.mp4 is missing
  scenario: recompress a private clip
  shortest way there (14 steps):
     ...
    11. finishInPlace (encode.go:161): os.Rename(.clip.mp4.fideo-tmp.mp4, clip.mp4)
    12. sameFile (encode.go:205): os.Stat(clip.mp4) FAILS with an input/output error
    13. finishInPlace (encode.go:170): os.Remove(clip.mp4)
    14. the worker reports done
  left on disk:
      other.mp4: what it held at the start, mode 0644
  runs that break it, by scenario: recompress a private clip (2); ...
```

Each step is one file operation the real code made, with the function and line that made it. A step the check made fail says so, as does the point where it killed the run. `other.mp4` is a bystander the check puts in every directory.

Decide which of three things you have:

1. **A real bug.** The steps are ones the real code takes when that one call fails or the process dies there. Fix the code, not the property.
2. **A stand-in that is wrong.** The stand-in ffmpeg did something the real one cannot, or a kill is modelled wrongly. Correct `ipStubs` or `ipBefore`.
3. **An intended change.** The change makes a promise no longer what fideo should do. Say so to the user before you edit the property. Never weaken a property only to get a pass.

### Open finding

The check fails at the sync state, on `VideoSurvives` and `ReportMatchesDisk` (`fideo-1ke`).

After `finishInPlace` renames the scratch file over the destination, it runs `if !sameFile(dest, src) { os.Remove(src) }`. `sameFile` returns false when either `os.Stat` fails. In a plain `--overwrite`, `dest` is `src`, so a Stat that fails for any reason other than the file being absent makes the code remove the file it has just written. The original went with the rename. The worker reports done.

It shows in the scenarios where the destination is the source. It needs a file lookup to fail at one exact moment, so it cannot be triggered on demand in the real app.

Until it is fixed, a correct run of the check is: those two properties broken, 2 runs in each of these scenarios, and nothing else. `VideoSurvives`: recompress a private clip, recompress a shared clip, `--format mp4` on CLIP.MP4, a crashed run's scratch file is in the way, a symlink to another video sits at the scratch path. `ReportMatchesDisk`: the same, and the source is a symlink. Another scenario or another property in the list is a new break.

## When your change is meant to alter the replacement

Bring the check in line, in `internal/fideo/inplace_explore_test.go`:

- **A new `os` call in `encode.go`.** Give `ipShim` a method for it and add it to `ipIntercepted`. If it changes no file, add it to `ipReadOnly`.
- **A new situation.** Add a scenario to `ipScenarios`: another planted file, another mode, another format.
- **A new promise.** Add it to `ipProperties`, check it in `ipWorld.check`, and add a mutant that breaks it to `ipMutants` in `inplace_explore_mutants_test.go`.
- **A mutant no longer applies.** The mutant run says the code it changes is found 0 times. Rewrite its `old` and `new` so it breaks the same guard as it is now.

Then run both commands. Move the sync commit forward only after the check describes the code at the new commit and every mutant is caught.

## Bounds and assumptions

- One file at a time, in the scenarios of `ipScenarios`: same container and `--format mp4`, private and shared sources, an existing destination, a leftover scratch file, a symlink at the scratch path, a symlinked source, ffmpeg succeeding, failing and being cancelled.
- At most one failed operation and one kill per run.
- A file operation is taken as atomic: it happened in full or not at all.
- A failure is an I/O error returned by the call. A call that reports success and did nothing is not modelled.

It does not cover:

- Power loss. Nothing here checks that data reached the disk before the rename; fideo does not call `fsync`.
- ffmpeg writing a file that is complete in size and broken in content.
- Two encodes at once, and which file each one writes. That is `verify-output-destinations`.
- Which encodes run and when. That is `verify-batch-state-machine`.
- Windows, where rename over an open file behaves differently.
