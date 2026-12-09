---
name: verify-output-destinations
description: Exhaustively check which file each fideo encode writes, over every small directory of awkward file names (shared stems, case variants, out_ look-alikes, the two Unicode forms of one letter), on the real filesystem. Use before finishing any change to resolveOutputPath, getOutputPath, inPlaceDest or tempOutputPath (internal/fideo/encode.go), to markInPlaceCollisions, sameDestination or clobbersOtherFile (handlers.go), or to how output names are compared (case, Unicode, extensions). Also use for "can two videos be written to one file", "can --format overwrite another video", or "does this work on a case-insensitive filesystem".
---

# Verify the output destinations

Every encode writes one file: `out_<name>` next to the source, or with `--overwrite` the source itself (or its `--format` twin). Several rules decide that name and whether to ask first: `resolveOutputPath`, `inPlaceDest`, `markInPlaceCollisions`, `sameDestination`, `clobbersOtherFile`. They compare names as text, while the filesystem decides which names are one file. This check runs them against the filesystem for every small directory of names chosen to disagree.

## Run it

```bash
scripts/verify-destinations.sh            # the check, about 6s including the compile
scripts/verify-destinations.sh mutants    # shows each property can still fail, about 40s
```

Both need only Go. Neither runs ffmpeg, and neither changes the working tree.

`scripts/check-full.sh` does not run it yet: on macOS it fails on the open finding below. Add it there once the finding is fixed.

**The result depends on the filesystem under `$TMPDIR`.** The second line of output says what kind it is, for example "this filesystem treats a and A as one name, and treats the two Unicode forms of é as one name". A pass on Linux says nothing about macOS. To check another kind of filesystem, point `TMPDIR` at one.

The mutant run prints one line per mutant. `caught` is the good result. `SURVIVED` means the check no longer notices that break. `NOT SHOWN` means the property breaks only in batches where the code as it stands already breaks it.

## What it checks

The check (`internal/fideo/destinations_explore_test.go`, build tag `formal`) builds every directory of one to three names from `dsNames`, in both row orders. For each it runs every batch: each selection, with and without `--format mp4`, with and without `--overwrite`, one at a time and all at once, answering Overwrite to every prompt and, where a prompt came up, again answering Skip.

A batch is: enter on the picker through the real `model.Update`, an answer to each prompt once it has been up for `promptSettle`, and each encode finishing in the order they started.

Every file holds content that says which video it is, so the check reads what a file holds and never trusts its name.

| Property | Promise | If it breaks |
| --- | --- | --- |
| `OneWriterPerFile` | No two encodes of a batch write the same file: not an output, not a scratch file, not an `--overwrite` destination. | One encode's video overwrites another's. With `--overwrite` a source is replaced by a different video. |
| `AskBeforeOverwrite` | A file that was there before the batch, other than an encode's own source, is written over only after the prompt named it and the user chose Overwrite. | A video nobody was asked about is destroyed. |
| `EveryVideoKept` | With `--overwrite`, every selected video is still on disk complete when the batch ends: its original, or its own re-encode. Two sources that share a destination are both refused. | A video is replaced by another video's re-encode and is gone. |

### What is real and what is a stand-in

The handlers, `resolveOutputPath`, `inPlaceDest`, `tempOutputPath`, `createScratch` and `finishInPlace` are called as they are, on real files.

The worker is a stand-in, plugged in through `model.launch` (`dsState.launch`, `write`, `finish`). It writes a marked file where ffmpeg would. It writes only after the handler that launched it has returned, as the real worker does: `processFile` runs ffprobe first, in a goroutine of its own, so a handler that starts two files never sees the first one's output on disk.

## Does your change touch it?

Sync commit: `c357152`, plus the uncommitted fix for `fideo-1ke` and `fideo-82x` (`distinctFiles` and `mayExist` in `encode.go`, `clobbersOtherFile` in `handlers.go`). Once that fix is committed, put its commit here.

```bash
git diff c357152 -- internal/fideo/encode.go internal/fideo/handlers.go
```

Run the check when that diff touches any of these:

| Code | What depends on it |
| --- | --- |
| `encode.go`: `resolveOutputPath`, `getOutputPath`, `inPlaceDest`, `tempOutputPath`, `containerOf`, `pathExists`, `mayExist`, `sameFile`, `distinctFiles`, `createScratch`, `finishInPlace` | Run as they are. Every property. |
| `handlers.go`: `startProcessing`, `markInPlaceCollisions`, `sameDestination`, `fillSlots`, `clobbersOtherFile`, `startFile`, `handleOverwritePromptKey`, `handleOverwriteConfirm`, `handleOverwriteSkip`, `handleDone` | Run as they are. Every property. |
| `encode.go`: `processFile`, where it writes and when | Copied by hand into `dsState.launch`, `write` and `finish`. |

The last row is copied by hand. A change there does not fail the check by itself. Read the copy next to the code and bring it in line.

## Read the result

A pass prints the number of batches and directories and the kind of filesystem, then `ok`.

A failure prints one block per broken property:

```
BROKEN EveryVideoKept
  promise: ...
  harm:    ...
  found:   the video in é[e + accent].mkv is gone: ... its destination é[e + accent].mp4 is the encode of é[one code point].mov
  batch:   [x] é[e + accent].mkv, [x] é[one code point].mov | --overwrite --format mp4 | 2 at a time | the user answers Overwrite to every prompt
  smallest batch that breaks it (5 steps):
     1. the user presses enter
     2. fideo starts é[e + accent].mkv, to replace é[e + accent].mp4 through the scratch file ...
     ...
  left on disk:
      é[e + accent].mp4: the encode of é[one code point].mov
  batches that break it: 224
```

`é[one code point]` and `é[e + accent]` are the two ways Unicode spells é. They look the same on screen. The block shows the smallest batch; where the property also breaks without `--overwrite` (or only with it), a second, shorter block follows.

Decide which of three things you have:

1. **A real bug.** The names are ones a directory can hold and the steps are ones the app takes. Confirm it in the real app: `tui_e2e_test.go` has the helpers (`startTUI`, `copyClip`), and two clips of different widths show which video ended up in the file. Fix the code, not the property.
2. **A stand-in that is wrong.** The stand-in worker wrote a file earlier or later than `processFile` does. Compare with `processFile` and correct `dsState`.
3. **An intended change.** The change makes a promise no longer what fideo should do. Say so to the user before you edit the property. Never weaken a property only to get a pass.

### Open finding

On a filesystem that treats the two Unicode forms of a letter as one name (macOS), the check fails at the sync state on `OneWriterPerFile` and `EveryVideoKept` (`fideo-6vz`). On a filesystem that keeps them apart it is expected to pass; that has not been run.

Two sources with the same visible stem in different forms and different extensions, such as `é.mkv` and `é.mov`, map under `--format mp4` to what the filesystem holds as one `é.mp4`. `resolveOutputPath` and `markInPlaceCollisions` compare `strings.ToLower` of the paths, which leaves the two forms unequal, and no destination exists yet, so nothing prompts.

- With `--overwrite --format mp4`: both encodes are renamed over one file and both sources are removed. One video is gone. Both rows show done.
- With `--format mp4`: both encodes write one `out_é.mp4`. The sources are kept.

Both were reproduced in the real app with real ffmpeg.

Until it is fixed, a correct run on macOS is: `OneWriterPerFile` broken in 448 batches and `EveryVideoKept` in 224, every one of them holding both forms of é, and nothing else. A different count, or a smallest batch without both forms, is a new break.

Found on the way and left out of this check, as no video is lost: `fideo-09f`, a scan that offers `out_a.mp4` as a source after `A.mov` was encoded into it.

## When your change is meant to alter the naming

Bring the check in line, in `internal/fideo/destinations_explore_test.go`:

- **A new way names can clash.** Add the names to `dsNames`, with the reason in the comment above it. Each name adds a few hundred directories, so add the fewest that show the clash.
- **A new option that changes the destination.** Add it to `dsBatch` and to `dsBatches`.
- **The worker writes somewhere else, or at another time.** Change `dsState.launch`, `write` and `finish` to match `processFile`.
- **A new promise.** Add it to `dsProperties`, check it in `write`, `finish` or `check`, and add a mutant that breaks it to `dsMutants` in `destinations_explore_mutants_test.go`.
- **A mutant no longer applies.** The mutant run says the code it changes is found 0 times. Rewrite its `old` and `new` so it breaks the same guard as it is now.

Then run both commands. Move the sync commit forward only after the check describes the code at the new commit, the hand copy matches `processFile`, and every mutant is caught.

## Bounds and assumptions

- Directories of one to three videos from the 12 names in `dsNames`. In a directory of three, at least two are selected.
- Formats: none and `mp4`. Slots: one, and one per selected file.
- One order of events per batch: every prompt is answered the same way, and encodes finish in the order they started. Other orders are `verify-batch-state-machine`'s job.
- Every encode succeeds and is smaller than its source.
- The filesystem is the one under `$TMPDIR`. A directory whose names it merges is left out and counted.

It does not cover:

- An encode that fails, is cancelled, or is killed mid-replace. That is `verify-in-place-replace`.
- Files spread over several directories, symlinks, and names given on the command line through two different paths.
- Other kinds of name the filesystem may merge: full-width letters, ligatures, trailing dots or spaces on Windows.
- A file that appears in the directory while the batch runs.
