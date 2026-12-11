---
name: verify-in-place-replace
description: Exhaustively check fideo's --overwrite replacement (lookSource, sourceLook.still, createScratch, finishInPlace, placeOutput, unchanged, renameNoReplace, renameExclusive from the rename_*.go files, copyFileAttrs, sameFile and the in-place branches of processFile in internal/fideo/encode.go) by running the real worker killed before, and failing at, every file operation. Use before finishing any change to those functions, to tempOutputPath or inPlaceDest, to how processFile cleans up after a failed or cancelled encode, or to any os call in encode.go. Also use for "can --overwrite lose a video", "what if fideo is killed mid-replace", "what if a file appears at the destination mid-encode", "what if the source changes mid-encode", or "is the scratch file safe".
---

# Verify the in-place replacement

With `--overwrite`, fideo looks the source up before anything reads it (`lookSource`), encodes to a hidden scratch file next to the destination, then swaps it over the original (`finishInPlace` in `internal/fideo/encode.go`). The source is replaced or removed only while it is still the file the encode read (`sourceLook.still`). A `--format` conversion that nobody agreed to at the prompt is put in place only while its destination is still free (`placeOutput`, `renameNoReplace`). The original is the user's only copy, so the order of those few file operations matters at every point where fideo can be killed or a call can fail. A unit test checks the clean run. This check stops the run before each operation, and fails each operation, in turn.

This check runs `--overwrite` encodes only. An `out_` encode also goes through `createScratch`, `placeOutput` and `renameNoReplace`, and `verify-output-destinations` checks where it lands.

## Run it

```bash
scripts/verify-inplace.sh            # the check, about 10s including the compile
scripts/verify-inplace.sh mutants    # shows each property can still fail, about 2 minutes
```

Measured: the check took 7s in `scripts/check-full.sh` and 43s while other checks ran beside it. The mutants took 110s on a loaded machine.

Both need Go and `/bin/sh`. Neither runs ffmpeg, and neither changes the working tree. The check is skipped on Windows, where the stand-ins for ffmpeg cannot run.

`scripts/check-full.sh` runs the check too.

The mutant run prints one line per mutant. `caught` is the good result. `SURVIVED` means the check no longer notices that break. `NOT SHOWN` means the property breaks only in scenarios where the code as it stands already breaks it, so the mutant proves nothing until that is fixed.

## What it checks

The check (`internal/fideo/inplace_explore_test.go`, build tag `formal`) runs the real `processFile` in a temp directory, for each scenario in `ipScenarios`:

1. once untouched, counting the file operations it makes;
2. once per operation, killed just before it (the worker goroutine ends there and every later operation is refused, as after `kill -9`);
3. once per operation, with that operation failing with an I/O error;
4. once per pair, with one operation failing and a kill before a later one;
5. in a scenario where a file arrives at a free destination, once per operation, with the file created just before it. The exFAT scenario is left out, for the reason under "Bounds and assumptions".

After each run it looks at the directory and at what the worker reported.

| Property | Promise | If it breaks |
| --- | --- | --- |
| `VideoSurvives` | Whatever happens, the video is still on disk and complete: the original, or the finished re-encode at the destination. | The user's only copy is gone or cut short. |
| `BystandersUntouched` | The encode changes no file but its source, its destination and its own scratch file. | An unrelated file is overwritten or deleted, for example through a link left at the scratch path. |
| `NoStrayOutput` | Nothing half-written is left where a directory scan lists it as a video, and a run with no failed operation leaves no scratch file. | A truncated file is offered as a source on the next run. |
| `NotWiderThanSource` | The re-encode is never readable by anyone the source was not readable by, and the replaced file ends with the source's permissions. | A private clip is world-readable mid-encode, or a shared file comes back owner-only. |
| `ReportMatchesDisk` | Done means the destination holds the complete re-encode (with a note, the untouched source). An error or cancel means the source is untouched. | fideo says done over a missing file. |
| `NewcomerSurvives` | A file that another program puts at an `--overwrite --format` destination during the encode, at a free name or in place of the file the user chose Overwrite for, or writes over that file, is still there, unchanged, when the worker ends. An Overwrite answer covers the file the prompt showed, as it was then. | A video the user was never asked about is replaced, and the source is deleted as well. |
| `ChangedSourceSurvives` | A source that another program writes over, or puts a new file in place of, during the encode is left as that program left it. The encode replaces or removes the source only while it is still the file the encode read. | A newer version of the video, saved by a sync client or an editor during the encode, is overwritten with a re-encode of the old one, or deleted. |

### How the real code is run

No function is copied. The inner test compiles `encode.go` through `go test -overlay`, with one mechanical change made by `ipInstrument`. Each call to `os.Remove`, `os.Rename`, `os.Link`, `os.Stat`, `os.Lstat`, `os.Chmod`, `os.Chtimes` and `os.OpenFile` becomes a call to `ipfs`. So does each call to `renameExclusive`, the platform's no-replace rename from the `rename_*.go` files (`ipHelpers`). `ipfs` counts the call, can stop the run or fail it, and otherwise passes it to `os` or to the real `renameExclusive`. The working tree is not touched.

The file is set up as `fillSlots` and `startFile` leave it. `outPath` comes from the real `resolveOutputPath`. In a scenario marked `agreed`, `overwriteAgreed` is the `os.Lstat` of the destination, the entry the prompt showed.

Four things are stand-ins:

- **ffmpeg and ffprobe** are shell scripts (`ipStubs`) put first on `PATH`. The stand-in ffprobe prints JSON for a source with one video stream. The source file's first line tells the stand-in ffmpeg what to do: write a complete file, write half and exit 1, or write half and wait to be cancelled.
- **Another program** changes files while the encode runs. In the scenarios marked `arrives`, it writes at the destination when the worker reports that ffmpeg has started: over the file there, or, marked `swaps`, as a new file renamed over it. The same scenarios are also run with a file created at the free destination just before each file operation in turn (`ipWorld.arriveIfFree`). In the scenarios with `srcChanges`, it writes over the source, or renames a new file over it, when ffmpeg has started. For a symlinked source it changes the file the symlink points to. None of these writes is one of fideo's file operations, so none is counted, killed or failed.
- **A filesystem without hard links.** A scenario with `fs: "fat"` refuses `os.Link`, as FAT does on macOS. One with `fs: "exfat"` refuses `renameExclusive` as well, as exFAT does on macOS.
- **A kill** is `runtime.Goexit()` in the worker. Deferred functions do not get to touch the disk, because every later operation is refused.

## Does your change touch it?

Sync commit: `f3434a2`, plus the uncommitted fixes for `fideo-8mv`, `fideo-xkx`, `fideo-vr9`, `fideo-3qq`, `fideo-k1f`, `fideo-8q1`, `fideo-2yt`, `fideo-5hu` and `fideo-6mk`. Once those fixes are committed, put their commit here.

```bash
git diff f3434a2 -- internal/fideo/encode.go 'internal/fideo/rename_*.go' internal/fideo/discover.go internal/fideo/probe.go
```

Run the check when that diff touches any of these:

| Code | What depends on it |
| --- | --- |
| `encode.go`: `processFile` (the in-place branches, the source lookup before the probe, `reportFailure`, cleanup on cancel and failure, the `overwriteAgreed` it hands `finishInPlace`), `lookSource`, `sourceLook.still`, `createScratch`, `finishInPlace`, `placeOutput`, `unchanged`, `renameNoReplace`, `copyFileAttrs`, `sameFile`, `distinctFiles`, `pathExists`, `mayExist`, `tempOutputPath`, `inPlaceDest`, `tempOutputMarker` | Run as they are. Every property. |
| `rename_darwin.go`, `rename_linux.go`, `rename_windows.go`, `rename_other.go`: `renameExclusive` | Run as it is on the host, except in the exFAT scenario, which refuses it. |
| `encode.go`: any call to an `os` function | `ipInstrument` must know it. An unknown call stops the check with "does not intercept". |
| `encode.go`: the arguments ffmpeg and ffprobe are given, and how their exit is read | The stand-ins in `ipStubs` take the output path as ffmpeg's last argument. |
| `probe.go`: what `parseProbeOutput` reads | The stand-in ffprobe prints the JSON `probeMetadata` asks for (`-of json`). If that output stops parsing, every run ends at the probe, and the check fails with `NOT REACHED`. |
| `discover.go`: `findVideos` | `NoStrayOutput` asks it what a scan would list. |
| Any other non-test file that starts changing files during an encode | `ipOtherFilesChangeNothing` fails until the call is intercepted too. |

## Read the result

A pass prints, for each scenario, the file operations of the untouched run and the number of runs, then the total, then `ok`. At the sync state that is 26 scenarios and 1619 runs. A scenario where ffmpeg finishes makes 9 to 18 file operations, and one where ffmpeg fails or is cancelled makes 5.

The check fails with `NOT REACHED` when the untouched run of a scenario stops before a point the scenario is about (`ipScenario.reaches`): the scratch file and ffmpeg's start, and, when ffmpeg is to finish, `finishInPlace`. Its runs would then test nothing past that point. The message prints the run. A run that stops at the probe makes 3 file operations: the two lookups of the source and the removal of the scratch path. Bring the ffprobe in `ipStubs` in line with `probeMetadata`. If the run stops at ffmpeg, bring the ffmpeg in `ipStubs` in line with `ffmpegArgs`.

A failure prints one block per broken property. This one is from the mutant "finishInPlace reads a failed lookup after the swap as a different file", which brings back `fideo-1ke`:

```
BROKEN VideoSurvives
  promise: ...
  harm:    ...
  found:   neither the original nor a complete re-encode is left: clip.mp4 is missing, and clip.mp4 is missing
  scenario: recompress a private clip
  shortest way there (18 steps):
     ...
    13. lookSource (encode.go:236): os.Lstat(clip.mp4)
    14. lookSource (encode.go:240): os.Stat(clip.mp4)
    15. finishInPlace (encode.go:184): os.Rename(.clip.mp4.fideo-tmp.mp4, clip.mp4)
    16. sameFile (encode.go:324): os.Stat(clip.mp4) FAILS with an input/output error
    17. finishInPlace (encode.go:200): os.Remove(clip.mp4)
    18. the worker reports done
  left on disk:
      other.mp4: what it held at the start, mode 0644
  runs that break it, by scenario: --format mp4 on CLIP.MP4 (2); a crashed run's scratch file is in the way (2); ...
```

Each step is one file operation the real code made, with the function and line that made it. A step the check made fail says so, as does the point where it killed the run. `other.mp4` is a bystander the check puts in every directory.

Decide which of three things you have:

1. **A real bug.** The steps are ones the real code takes when that one call fails or the process dies there. Fix the code, not the property.
2. **A stand-in that is wrong.** The stand-in ffmpeg did something the real one cannot, or a kill is modelled wrongly. Correct `ipStubs` or `ipBefore`.
3. **An intended change.** The change makes a promise no longer what fideo should do. Say so to the user before you edit the property. Never weaken a property only to get a pass.

### What it has found

The check passes at the sync state. Its first run found `fideo-1ke`, and a change to `finishInPlace` can bring it back.

After the rename, `finishInPlace` ran `if !sameFile(dest, src) { os.Remove(src) }`. `sameFile` is false when either `os.Stat` fails, so a failed lookup was read as "a different file". In a plain `--overwrite`, `dest` is `src`, and the code removed the file it had just written. The worker reported done.

It was first seen only with an injected failure. A review then reproduced it in the real app: in a directory whose inherited ACL denies reading the attributes of new files, `fideo --overwrite clip.mp4` lost the video every time (`lookup_error_darwin_test.go` keeps that case).

The fix is `distinctFiles`: the source is removed only when both lookups succeed and say two files. The rule behind it: `sameFile` and `pathExists` answer false for "could not tell", so never negate them. Ask the question whose false is the safe answer (`distinctFiles`, `mayExist`).

A review later found `fideo-8lb`, which the check could not see because nothing but fideo touched the directory. The destination of a `--format` conversion was checked once, when the encode started, and `finishInPlace` renamed over it at the end. A `clip.mp4` that another program put there while `clip.mov` was converting was replaced with no prompt, and `clip.mov` was removed. Now a conversion is renamed over its destination only when that destination is the source or is the file the user chose Overwrite for (`placeOutput`). Otherwise `renameNoReplace` puts it in place only while the name is free, and the row errors with `kept clip.mov: clip.mp4 appeared during the encode, and was left alone`. The `arrives` scenarios and `NewcomerSurvives` were added for it.

`fideo-3qq` narrowed the agreement to the file the prompt showed, as it was then: `placeOutput` replaces the destination only while it is that entry, `unchanged` (same file, size and modification time). The two scenarios where an agreed `clip.mp4` is written over or swapped mid-encode test it. `renameNoReplace` now tries `renameExclusive` when the hard link is refused, and looks before it renames only when that is refused too. The FAT and exFAT scenarios test both steps.

`fideo-2yt`, found while fixing `fideo-3qq`, was out of the check's reach because nothing but fideo touched the source. `finishInPlace` acted on the source by name. A source that a sync client or an editor wrote over or replaced during the encode was overwritten with a re-encode of the old content, or, after a conversion, deleted. Now the worker looks the source up before the probe (`lookSource`: the entry and the file it names), and `finishInPlace` goes on only while `read.still(src)`. Otherwise it removes the scratch file, places nothing, and the row errors with `kept clip.mov: it changed during the encode, and was left alone`. A source that cannot be looked up at the start errors with `failed to look up source: …`. The `srcChanges` scenarios and `ChangedSourceSurvives` were added for it, with three mutants: the check dropped, the source looked up only once ffmpeg has started, and a symlinked source judged by its symlink alone.

## When your change is meant to alter the replacement

Bring the check in line, in `internal/fideo/inplace_explore_test.go`:

- **A new `os` call in `encode.go`.** Give `ipShim` a method for it and add it to `ipIntercepted`. If it changes no file, add it to `ipReadOnly`.
- **A new helper outside `encode.go` that changes files for it.** Give `ipShim` a method for it, add it to `ipHelpers` and `ipHelperCall`, and let `ipOtherFilesChangeNothing` skip its files.
- **A new situation.** Add a scenario to `ipScenarios`: another planted file, another mode, another format, another change by another program.
- **A new promise.** Add it to `ipProperties`, check it in `ipWorld.check`, and add a mutant that breaks it to `ipMutants` in `inplace_explore_mutants_test.go`.
- **A mutant no longer applies.** The mutant run says the code it changes is found 0 times. Rewrite its `old` and `new` so it breaks the same guard as it is now.

Then run both commands. Move the sync commit forward only after the check describes the code at the new commit and every mutant is caught. Today that is 18 of 18.

## Bounds and assumptions

- One file at a time, in the 26 scenarios of `ipScenarios`: the same container, `--format mp4`, and `--format mp4` on `CLIP.MP4`; private and shared sources; an existing destination the user agreed to replace; a file that arrives at a free destination mid-encode, with ffmpeg succeeding and failing; an agreed destination written over or swapped mid-encode; no hard links (FAT), and no hard links nor no-replace rename (exFAT); a source written over or swapped mid-encode, in place, under `--format`, and through a symlink; a leftover scratch file; a symlink at the scratch path; a symlinked source; ffmpeg succeeding, failing and being cancelled.
- Another program writes at most once per run: at the destination or at the source when ffmpeg has started, or at a free destination just before one file operation.
- At most one failed operation and one kill per run.
- A file operation is taken as atomic: it happened in full or not at all.
- A failure is an I/O error returned by the call. A call that reports success and did nothing is not modelled.

It does not cover:

- Power loss. Nothing here checks that data reached the disk before the rename. fideo does not call `fsync`.
- Three short windows that the code leaves open, as no call compares and renames in one step. A file put at an agreed destination between `placeOutput`'s lookup and its rename is replaced. On a filesystem that refuses both hard links and `renameExclusive` (exFAT on macOS), a file that arrives between `renameNoReplace`'s `os.Lstat` and its rename is replaced. A source changed between `read.still` and the rename or removal is still replaced or removed. The runs make another program write in these scenarios only when ffmpeg starts, so they never land in a window.
- A source with a stream the output container cannot hold. The stand-in ffprobe reports one video stream, so the path where `processFile` keeps the original without encoding (`kept original: …`) is not run. That path changes no file.
- ffmpeg writing a file that is complete in size and broken in content.
- Where an `out_` encode lands, two encodes at once, and which file each one writes. That is `verify-output-destinations`.
- Which encodes run and when. That is `verify-batch-state-machine`.
- Windows, where rename over an open file behaves differently.
