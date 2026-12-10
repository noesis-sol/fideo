---
name: verify-output-destinations
description: Exhaustively check which file each fideo encode writes, over every small directory of awkward file names (shared stems, case variants, out_ look-alikes, the two Unicode forms of one letter, ß and SS), named on the command line in one spelling or several, on the real filesystem. Use before finishing any change to resolveOutputPath, getOutputPath, inPlaceDest, tempOutputPath, sameFile or sameEntry (internal/fideo/encode.go), to markInPlaceCollisions, sameDestination or clobbersOtherFile (handlers.go), to createModelFromPaths or collectVideosFromArg (app.go) or physicalDir (discover.go), or to how output names are compared (case, Unicode, extensions). Also use for "can two videos be written to one file", "can --format overwrite another video", "is a video named twice encoded twice", or "does this work on a case-insensitive filesystem".
---

# Verify the output destinations

Every encode writes one file: `out_<name>` next to the source, or with `--overwrite` the source itself (or its `--format` twin). Several rules decide which files the batch holds, that name, and whether to ask first: `createModelFromPaths`, `resolveOutputPath`, `inPlaceDest`, `markInPlaceCollisions`, `sameDestination`, `clobbersOtherFile`. Which names are one file is the filesystem's to say, and no spelling of a path tells it. This check runs those rules against the filesystem for every small directory of names chosen to disagree.

## Run it

```bash
scripts/verify-destinations.sh            # the check, about 20s including the compile
scripts/verify-destinations.sh mutants    # shows each property can still fail, about 3 minutes
```

Both need only Go. Neither runs ffmpeg, and neither changes the working tree. `scripts/check-full.sh` runs the check too.

**The result depends on the filesystem under `$TMPDIR`.** The second line of output says what kind it is, for example "this filesystem treats a and A as one name, and treats the two Unicode forms of é as one name". A pass on Linux says nothing about macOS. To check another kind of filesystem, point `TMPDIR` at one.

The mutant run prints one line per mutant. `caught` is the good result. `SURVIVED` means the check no longer notices that break. `NOT SHOWN` means the property breaks only in batches where the code as it stands already breaks it.

## What it checks

The check (`internal/fideo/destinations_explore_test.go`, build tag `formal`) builds every directory of one to three names from `dsNames`, in both row orders. For each it runs every batch: each selection, with and without `--format mp4`, with and without `--overwrite`, in one spelling and mixed, one at a time and all at once, answering Overwrite to every prompt and, where a prompt came up, again answering Skip.

A batch is:

1. a command line that names the directory's videos, turned into rows by the real `createModelFromPaths`. In one spelling each video is named by its absolute path. Mixed, the videos are named in turn by a relative path, through a symlink to the directory, and after `up/..`, where `up` is a symlink to a directory inside it, and the first video is named again by its absolute path;
2. enter on the picker through the real `model.Update`;
3. an answer to each prompt once it has been up for `promptSettle`;
4. each encode finishing in the order they started.

Every file holds content that says which video it is, so the check reads what a file holds and never trusts its name.

| Property | Promise | If it breaks |
| --- | --- | --- |
| `OneWriterPerFile` | No two encodes of a batch write the same file: not an output, not a scratch file, not an `--overwrite` destination. | One encode's video overwrites another's. With `--overwrite` a source is replaced by a different video. |
| `AskBeforeOverwrite` | A file that was there before the batch, other than an encode's own source, is written over only after the prompt named it and the user chose Overwrite. | A video nobody was asked about is destroyed. |
| `EveryVideoKept` | With `--overwrite`, every selected video is still on disk complete when the batch ends: its original, or its own re-encode. Two sources that share a destination are both refused. | A video is replaced by another video's re-encode and is gone. |
| `RowPerNamedFile` | Each video the command line names is one row, and each row's path is that video, however the command line spells it. | One video is encoded twice, or fideo encodes (with `--overwrite`, replaces) a file the user never named. |

### What is real and what is a stand-in

`createModelFromPaths`, the handlers, `resolveOutputPath`, `inPlaceDest`, `tempOutputPath`, `createScratch` and `finishInPlace` are called as they are, on real files.

The worker is a stand-in, plugged in through `model.launch` (`dsState.launch`, `write`, `finish`). It writes a marked file where ffmpeg would. It writes only after the handler that launched it has returned, as the real worker does: `processFile` runs ffprobe first, in a goroutine of its own, so a handler that starts two files never sees the first one's output on disk. It passes `finishInPlace` the launch's `overwriteAgreed`, and when `finishInPlace` refuses, it reports the error as `processFile` does.

## Does your change touch it?

Sync commit: `2c68369`, plus the uncommitted fixes for `fideo-09f`, `fideo-ado`, `fideo-1z2`, `fideo-8lb`, `fideo-6vz`, `fideo-qf9` and `fideo-tdc`. Once those fixes are committed, put their commit here.

```bash
git diff 2c68369 -- internal/fideo/encode.go internal/fideo/handlers.go internal/fideo/app.go internal/fideo/discover.go
```

Run the check when that diff touches any of these:

| Code | What depends on it |
| --- | --- |
| `encode.go`: `resolveOutputPath`, `getOutputPath`, `inPlaceDest`, `tempOutputPath`, `containerOf`, `pathExists`, `mayExist`, `sameFile`, `sameEntry`, `distinctFiles`, `createScratch`, `finishInPlace`, `renameNoReplace` | Run as they are. Every property. |
| `handlers.go`: `startProcessing`, `markInPlaceCollisions`, `sameDestination`, `fillSlots`, `refuseOutputIsSource`, `clobbersOtherFile`, `startFile`, `handleOverwritePromptKey`, `handleOverwriteConfirm`, `handleOverwriteSkip`, `handleDone` | Run as they are. Every property. |
| `app.go`: `createModelFromPaths`, `collectVideosFromArg`; `discover.go`: `physicalDir` | Run as they are. `RowPerNamedFile`, and the rows every other property starts from. |
| `encode.go`: `processFile`, where it writes and when | Copied by hand into `dsState.launch`, `write` and `finish`. |

The last row is copied by hand. A change there does not fail the check by itself. Read the copy next to the code and bring it in line.

## Read the result

A pass prints the number of batches and directories, how many directories the filesystem could not hold, and the kind of filesystem, then `ok`. On macOS today that is 50912 batches over 846 directories, with 78 directories left out.

A failure prints one block per broken property. This one is from the mutant "markInPlaceCollisions compares destinations as text", on macOS, with the temp directory shortened to `…`:

```
BROKEN EveryVideoKept
  promise: ...
  harm:    ...
  found:   the video in a.MP4 is gone: a.MP4 is the encode of A.mov, and its destination a.MP4 is the encode of A.mov
  batch:   [x] A.mov, [x] a.MP4 | named relative, through a symlink to the directory, after a symlink and .., in turn, and the first again by its absolute path | --overwrite --format mp4 | 1 at a time | the user answers Overwrite to every prompt
  smallest batch that breaks it (7 steps):
     1. the user runs fideo w2/v/A.mov …/w2/link/a.MP4 …/w2/v/A.mov
     2. the user presses enter
     3. the prompt asks about A.mp4 (the original of a.MP4); the user chooses Overwrite
     4. fideo starts A.mov, to replace A.mp4 through the scratch file .A.mov.fideo-tmp.mp4
     5. the encode of A.mov finishes; finishInPlace renames it over A.mp4
     6. fideo starts a.MP4, to replace a.MP4 through the scratch file .a.mp4.fideo-tmp.MP4
     7. the encode of a.MP4 finishes; finishInPlace keeps the file at a.MP4 (kept original: re-encode (15 B) was not smaller than source (15 B))
  left on disk:
      a.MP4: the encode of A.mov
      sub: missing
  batches that break it: 1294
```

Here `A.mov`'s destination `A.mp4` and `a.MP4` are one file on macOS, but the two were named through different directories, so a text compare kept them apart. The first step is the command line the rows were built from. `sub` is the directory the `up` symlink points into, which the listing reports as missing. Names with é show which form they hold: `é[one code point]` and `é[e + accent]` are the two ways Unicode spells é, and they look the same on screen. The block shows the smallest batch. Where the property also breaks without `--overwrite` (or only with it), an `and with --overwrite:` part follows, with its own `found`, `batch` and `left on disk`.

Decide which of three things you have:

1. **A real bug.** The names are ones a directory can hold and the steps are ones the app takes. Confirm it in the real app: `tui_e2e_test.go` has the helpers (`startTUI`, `copyClip`), and two clips of different widths show which video ended up in the file. Fix the code, not the property.
2. **A stand-in that is wrong.** The stand-in worker wrote a file earlier or later than `processFile` does. Compare with `processFile` and correct `dsState`.
3. **An intended change.** The change makes a promise no longer what fideo should do. Say so to the user before you edit the property. Never weaken a property only to get a pass.

### What it has found

The check passes at the sync state on macOS. Its first run found `fideo-6vz`. A review then found `fideo-qf9` and `fideo-tdc`, which the check could not reach while it named every video by one absolute path and built the rows itself. The mixed spelling and the real `createModelFromPaths` were added for them. A change to how names or paths are compared can bring any of the three back.

- **`fideo-6vz`: two Unicode forms of one name.** `resolveOutputPath` and `markInPlaceCollisions` compared `strings.ToLower` of the paths. Two sources such as `é.mkv` and `é.mov`, with the stem in different Unicode forms, map under `--format mp4` to what macOS holds as one `é.mp4`. The text compare left them unequal, and no destination existed yet, so nothing prompted. With `--overwrite --format mp4` both encodes were renamed over one file and both sources removed, so one video was gone while both rows showed done. Without `--overwrite` both encodes wrote one `out_é.mp4`. Both were reproduced in the real app with real ffmpeg. `ß` and `SS` are the same trap, and `dsNames` now holds both.
- **`fideo-qf9`: one video named through two paths.** `createModelFromPaths` dropped duplicates by comparing `filepath.Abs` text, so a video named by its own path and through a symlink to its directory was two rows. Both encodes wrote one `out_` file, which then did not decode. Under `--overwrite` both shared one scratch file, which could leave the only copy unreadable.
- **`fideo-tdc`: `..` after a symlinked directory.** Cleaning `up/../clip.mp4` as text drops `up/..`, while the system goes to the parent of `up`'s target, so fideo could act on another file than the one named.

The fix asks the filesystem in each place: `os.SameFile` for rows, `physicalDir` before a path with `..` is cleaned, and `sameDestination` (`os.SameFile` when both names are on disk and can be looked up, otherwise the source looked up under the other spelling through `sameEntry`) for outputs and `--overwrite` destinations. `markInPlaceCollisions` now compares every pair, not only pairs equal in lower case.

Found on the way and fixed apart from this check: `fideo-09f`, a scan that offered `out_a.mp4` as a source after `A.mov` was encoded into it. `isOwnOutput` now looks the source up through the filesystem. This check names files on the command line and never scans a directory, so it does not cover that fix. `discover_test.go` does.

## When your change is meant to alter the naming

Bring the check in line, in `internal/fideo/destinations_explore_test.go`:

- **A new way names can clash.** Add the names to `dsNames`, with the reason in the comment above it. Each name adds a few hundred directories, so add the fewest that show the clash.
- **A new way to spell a path.** Add it to `dsWork.args`, and to the spelling text in `dsBatch.describe`.
- **A new option that changes the destination.** Add it to `dsBatch` and to `dsBatches`.
- **The worker writes somewhere else, or at another time.** Change `dsState.launch`, `write` and `finish` to match `processFile`.
- **A new promise.** Add it to `dsProperties`, check it in `rows`, `write`, `finish` or `check`, and add a mutant that breaks it to `dsMutants` in `destinations_explore_mutants_test.go`.
- **A mutant no longer applies.** The mutant run says the code it changes is found 0 times. Rewrite its `old` and `new` so it breaks the same guard as it is now.

Then run both commands. Move the sync commit forward only after the check describes the code at the new commit, the hand copy matches `processFile`, and every mutant is caught. Today that is 9 of 9.

## Bounds and assumptions

- Directories of one to three videos from the 14 names in `dsNames`. In a directory of three, at least two are selected.
- Formats: none and `mp4`. Slots: one, and one per selected file.
- Two spellings of the command line: each video by its absolute path, or mixed as described in "What it checks".
- One order of events per batch: every prompt is answered the same way, and encodes finish in the order they started. Other orders are `verify-batch-state-machine`'s job.
- Every encode succeeds and is smaller than its source.
- The filesystem is the one under `$TMPDIR`. A directory whose names it merges is left out and counted.

It does not cover:

- An encode that fails, is cancelled, or is killed mid-replace. That is `verify-in-place-replace`.
- Directory scans and patterns (`findVideos`, `isOwnOutput`, `collectVideosFromPattern`, `physicalPattern`). Every row here is a file named on the command line.
- Videos spread over several directories, and a source that is itself a symlink or a hard link to another named video.
- An `out_` name linked to its own source. That is `verify-batch-state-machine` (`NeverWritesItsSource`).
- Other kinds of name the filesystem may merge: full-width letters, ligatures, trailing dots or spaces on Windows.
- A file that appears in the directory while the batch runs. `verify-in-place-replace` covers one such file, at an `--overwrite --format` destination.
