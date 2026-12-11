---
name: verify-output-destinations
description: Exhaustively check which file each fideo encode writes, and how it is put there, over every small directory of awkward file names (shared stems, case variants, out_ look-alikes, the two Unicode forms of one letter, ß and SS), named on the command line in one spelling or several, on the real filesystem. Use before finishing any change to resolveOutputPath, claimOf, getOutputPath, inPlaceDest, tempOutputPath, sameFile, createScratch, lookSource, placeOutput, unchanged, renameNoReplace or finishInPlace (internal/fideo/encode.go), to lookup.dest, lookup.mayBeOne, shape.source or dest.kept (dests.go), to markInPlaceCollisions, fillSlots or clobbersOtherFile (handlers.go), to createModelFromPaths or collectVideosFromArg (app.go) or physicalDir (discover.go), or to how output names are compared (case, Unicode, extensions). Also use for "can two videos be written to one file", "can --format overwrite another video", "is a video named twice encoded twice", "is a file another program writes at an output left alone", or "does this work on a case-insensitive filesystem".
---

# Verify the output destinations

Every encode writes one file: `out_<name>` next to the source, or with `--overwrite` the source itself (or its `--format` twin). Several rules decide which files the batch holds, that name, and whether to ask first: `createModelFromPaths`, `resolveOutputPath`, `inPlaceDest`, `markInPlaceCollisions`, `clobbersOtherFile`, and `lookup.mayBeOne` in `dests.go`, which says whether two destinations may be one file. Which names are one file is the filesystem's to say, and no spelling of a path tells it. When the encode ends, `placeOutput` (or, with `--overwrite`, `finishInPlace`) puts it at that name, replacing only the file the user agreed to. This check runs those rules against the filesystem for every small directory of names chosen to disagree.

## Run it

```bash
scripts/verify-destinations.sh            # the check, about 50s including the compile
scripts/verify-destinations.sh mutants    # shows each property can still fail, about 13 minutes
```

Measured: the check took 48s in `scripts/check-full.sh` and 98s while other checks ran beside it. The mutants took about 13 minutes on a loaded machine.

Both need only Go. Neither runs ffmpeg, and neither changes the working tree. `scripts/check-full.sh` runs the check too.

**The result depends on the filesystem under `$TMPDIR`.** The second line of output says what kind it is, for example "this filesystem treats a and A as one name, and treats the two Unicode forms of é as one name". A pass on Linux says nothing about macOS. To check another kind of filesystem, point `TMPDIR` at one.

The mutant run prints one line per mutant. `caught` is the good result. `SURVIVED` means the check no longer notices that break. `NOT SHOWN` means the property breaks only in batches where the code as it stands already breaks it.

## What it checks

The check (`internal/fideo/destinations_explore_test.go`, build tag `formal`) builds every directory of one to three names from `dsNames`, in both row orders. For each it runs every batch: each selection, with and without `--format mp4`, with and without `--overwrite`, in one spelling and mixed, one at a time and all at once, answering Overwrite to every prompt and, where a prompt came up, again answering Skip. Each batch in one spelling is run once more with another program writing at each destination while its encode runs, answering Overwrite. A plain `--overwrite` is left out of those, as every destination there is its own source.

A batch is:

1. a command line that names the directory's videos, turned into rows by the real `createModelFromPaths`. In one spelling each video is named by its absolute path. Mixed, the videos are named in turn by a relative path, through a symlink to the directory, and after `up/..`, where `up` is a symlink to a directory inside it, and the first video is named again by its absolute path;
2. enter on the picker through the real `model.Update`;
3. an answer to each prompt once it has been up for `promptSettle`;
4. each encode finishing in the order they started.

Every file holds content that says which video it is, so the check reads what a file holds and never trusts its name.

| Property | Promise | If it breaks |
| --- | --- | --- |
| `OneWriterPerFile` | No two encodes of a batch write the same file: not an output, not a scratch file, not an `--overwrite` destination. | One encode's video overwrites another's. With `--overwrite` a source is replaced by a different video. |
| `AskBeforeOverwrite` | A file that was there before the batch, other than an encode's own source, is written over only after the prompt named it and the user chose Overwrite. A file another program writes at a destination while its encode runs is never written over. | A video nobody was asked about is destroyed. |
| `ReportMatchesDisk` | An encode ends in an error only when another program wrote at its destination while it ran. It reports done only when its destination holds its output, or, with `--overwrite` and a note, when its source was kept. | fideo drops the user's Overwrite answer, or refuses a file nobody else touched, and reports a failure. Or it reports done for an output that is not there. |
| `EveryVideoKept` | With `--overwrite`, every selected video is still on disk complete when the batch ends: its original, or its own re-encode. Two sources that share a destination are both refused. | A video is replaced by another video's re-encode and is gone. |
| `RowPerNamedFile` | Each video the command line names is one row, and each row's path is that video, however the command line spells it. | One video is encoded twice, or fideo encodes (with `--overwrite`, replaces) a file the user never named. |

### What is real and what is a stand-in

`createModelFromPaths`, the handlers, `resolveOutputPath`, `inPlaceDest`, `tempOutputPath`, everything in `dests.go`, `createScratch`, `lookSource`, `placeOutput` and `finishInPlace` are called as they are, on real files.

The worker is a stand-in, plugged in through `model.launch`. It follows `processFile` in three steps:

- `dsState.launch` only takes note of the encode. The real worker runs ffprobe first, in a goroutine of its own, so a handler that starts two files never sees the first one's output on disk.
- `dsState.write` runs once the handler that launched the encode has returned. With `--overwrite` it looks the source up (`lookSource`), as `processFile` does before the probe. It makes the scratch file with the real `createScratch` (owner-only with `--overwrite`, `0666` minus the umask otherwise) and writes a marked file there, where ffmpeg would. In a batch with another program, that program then writes at the destination: it creates the file where the name is free and writes over the file there otherwise. It never writes at the encode's own source.
- `dsState.place` runs when the encode ends. It puts the scratch file at the destination with the real `placeOutput`, or with `--overwrite` the real `finishInPlace`, passing the launch's `overwriteAgreed` and the source lookup. When either refuses, it reports the error as `processFile` does.

`dsState.judge` then tests what that did to the destination, and the report against it.

## Does your change touch it?

Sync commit: `f3434a2`, plus the uncommitted fixes for `fideo-8mv`, `fideo-xkx`, `fideo-vr9`, `fideo-3qq`, `fideo-k1f`, `fideo-8q1`, `fideo-2yt`, `fideo-5hu` and `fideo-6mk`. Once those fixes are committed, put their commit here.

```bash
git diff f3434a2 -- internal/fideo/encode.go internal/fideo/dests.go internal/fideo/handlers.go internal/fideo/app.go internal/fideo/discover.go
```

Run the check when that diff touches any of these:

| Code | What depends on it |
| --- | --- |
| `encode.go`: `resolveOutputPath`, `claimOf`, `getOutputPath`, `inPlaceDest`, `tempOutputPath`, `containerOf`, `mayExist`, `sameFile`, `distinctFiles`, `createScratch`, `lookSource`, `sourceLook.still`, `placeOutput`, `unchanged`, `renameNoReplace`, `finishInPlace` | Run as they are. Every property. |
| `dests.go`: `lookup.dest`, `lookup.mayBeOne`, `shape.source`, `dest.kept` | Run as they are, through `model.look` with its zero value, the os package. Every property. |
| `handlers.go`: `startProcessing`, `markInPlaceCollisions`, `fillSlots` (the claim it keeps on `videoFile.claim`), `refuseOutputIsSource`, `clobbersOtherFile`, `startFile`, `handleOverwritePromptKey`, `handleOverwriteConfirm`, `handleOverwriteSkip`, `handleDone` | Run as they are. Every property. |
| `app.go`: `createModelFromPaths`, `collectVideosFromArg`; `discover.go`: `physicalDir` | Run as they are. `RowPerNamedFile`, and the rows every other property starts from. |
| `encode.go`: `processFile`, its order of steps, which function puts the scratch file in place, and the errors it reports | Copied by hand into `dsState.launch`, `write` and `place`. |

The last row is copied by hand. A change there does not fail the check by itself. Read the copy next to the code and bring it in line.

## Read the result

A pass prints the number of batches and directories, how many more batches had another program writing, how many directories the filesystem could not hold, and the kind of filesystem, then `ok`. On macOS today that is 50912 batches over 846 directories and 17898 more with another program writing, with 78 directories left out.

A failure prints one block per broken property. This one is from the mutant "mayBeOne compares destinations as text", on macOS, with the temp directory shortened to `…`:

```
BROKEN EveryVideoKept
  promise: ...
  harm:    ...
  found:   the video in a.MP4 is gone: a.MP4 is the encode of A.mov, and its destination a.MP4 is the encode of A.mov
  batch:   [x] A.mov, [x] a.MP4 | named relative, through a symlink to the directory, after a symlink and .., in turn, and the first again by its absolute path | --overwrite --format mp4 | 1 at a time | the user answers Overwrite to every prompt
  smallest batch that breaks it (7 steps):
     1. the user runs fideo w6/v/A.mov …/w6/link/a.MP4 …/w6/v/A.mov
     2. the user presses enter
     3. the prompt asks about A.mp4 (the original of a.MP4); the user chooses Overwrite
     4. fideo starts A.mov, to replace A.mp4 through the scratch file .A.mov.fideo-tmp.mp4
     5. the encode of A.mov finishes; finishInPlace renames it over A.mp4
     6. fideo starts a.MP4, to replace a.MP4 through the scratch file .a.mp4.fideo-tmp.MP4
     7. the encode of a.MP4 finishes; finishInPlace keeps the file at a.MP4 (kept original: re-encode (15 B) was not smaller than source (15 B))
  left on disk:
      a.MP4: the encode of A.mov
      sub: missing
  batches that break it: 1041
```

Here `A.mov`'s destination `A.mp4` and `a.MP4` are one file on macOS, but the two were named through different directories, so a text compare kept them apart. The first step is the command line the rows were built from. `sub` is the directory the `up` symlink points into, which the listing reports as missing. Names with é show which form they hold: `é[one code point]` and `é[e + accent]` are the two ways Unicode spells é, and they look the same on screen. The block shows the smallest batch. Where the property also breaks without `--overwrite` (or only with it), an `and with --overwrite:` part follows, with its own `found`, `batch` and `left on disk`.

The same mutant also breaks `OneWriterPerFile` and `ReportMatchesDisk`. Without `--overwrite`, `A.mov` and `a.MP4` both get an `out_` name that is one file, `out_A.mp4`. `placeOutput` puts the first encode there and refuses the second with `out_a.mp4 appeared during the encode, and was left alone`, although nothing but fideo wrote there.

Decide which of three things you have:

1. **A real bug.** The names are ones a directory can hold and the steps are ones the app takes. Confirm it in the real app: `tui_e2e_test.go` has the helpers (`startTUI`, `copyClip`), and two clips of different widths show which video ended up in the file. Fix the code, not the property.
2. **A stand-in that is wrong.** The stand-in worker wrote a file earlier or later than `processFile` does, or another program wrote where none can. Compare with `processFile` and correct `dsState`.
3. **An intended change.** The change makes a promise no longer what fideo should do. Say so to the user before you edit the property. Never weaken a property only to get a pass.

### What it has found

The check passes at the sync state on macOS. Its first run found `fideo-6vz`. A review then found `fideo-qf9` and `fideo-tdc`, which the check could not reach while it named every video by one absolute path and built the rows itself. The mixed spelling and the real `createModelFromPaths` were added for them. A change to how names or paths are compared can bring any of the three back.

- **`fideo-6vz`: two Unicode forms of one name.** `resolveOutputPath` and `markInPlaceCollisions` compared `strings.ToLower` of the paths. Two sources such as `é.mkv` and `é.mov`, with the stem in different Unicode forms, map under `--format mp4` to what macOS holds as one `é.mp4`. The text compare left them unequal, and no destination existed yet, so nothing prompted. With `--overwrite --format mp4` both encodes were renamed over one file and both sources removed, so one video was gone while both rows showed done. Without `--overwrite` both encodes wrote one `out_é.mp4`. Both were reproduced in the real app with real ffmpeg. `ß` and `SS` are the same trap, and `dsNames` now holds both.
- **`fideo-qf9`: one video named through two paths.** `createModelFromPaths` dropped duplicates by comparing `filepath.Abs` text, so a video named by its own path and through a symlink to its directory was two rows. Both encodes wrote one `out_` file, which then did not decode. Under `--overwrite` both shared one scratch file, which could leave the only copy unreadable.
- **`fideo-tdc`: `..` after a symlinked directory.** Cleaning `up/../clip.mp4` as text drops `up/..`, while the system goes to the parent of `up`'s target, so fideo could act on another file than the one named.

The fix asks the filesystem in each place: `os.SameFile` for rows, `physicalDir` before a path with `..` is cleaned, and `lookup.mayBeOne` for outputs and `--overwrite` destinations. `mayBeOne` lets `os.SameFile` answer when both names are on disk and were looked up now. Otherwise it takes the name apart the way the other destination was built from its source (`shape.source`) and asks `os.Lstat` whether the name left is that source. `markInPlaceCollisions` puts each destination to `mayBeOne` against all the others, at a few lookups per file rather than one per pair (`fideo-k1f`).

The check later found `fideo-6mk`, a regression, once `fideo-5hu` made its stand-in put each output in place as `processFile` does.

- **`fideo-6mk`: a claim's lookup kept past an agreed overwrite.** `fillSlots` keeps each claim's lookup (`videoFile.claim`), so that naming later files costs no lookup per claim. An agreed overwrite is a rename, so once the encode ends the claimed name holds a new file, which the kept lookup does not describe. `mayBeOne` took the kept lookup's "different file" as an answer. On macOS, `fideo --format mp4 a.MP4 b.mp4 A.mov` with an existing `out_a.mp4` and Overwrite answered gave `A.mov` the name `out_A.mp4`, which is the same file. A second prompt came up for it, and `a.MP4`'s fresh output was replaced by `A.mov`'s. Now a kept lookup (`dest.kept`) never says "different", and `mayBeOne` asks through the source instead. `dests_kept_claim_test.go` pins it, and the mutant "a claim's earlier lookup is taken to describe the file at its name now" shows the check still catches it.

Found on the way and fixed apart from this check: `fideo-09f`, a scan that offered `out_a.mp4` as a source after `A.mov` was encoded into it. `isOwnOutput` now looks the source up through the filesystem. This check names files on the command line and never scans a directory, so it does not cover that fix. `discover_test.go` does.

## When your change is meant to alter the naming

Bring the check in line, in `internal/fideo/destinations_explore_test.go`:

- **A new way names can clash.** Add the names to `dsNames`, with the reason in the comment above it. Each name adds a few hundred directories, so add the fewest that show the clash.
- **A new way to spell a path.** Add it to `dsWork.args`, and to the spelling text in `dsBatch.describe`.
- **A new option that changes the destination.** Add it to `dsBatch` and to `dsBatches`.
- **The worker writes somewhere else, at another time, or reports otherwise.** Change `dsState.launch`, `write` and `place` to match `processFile`.
- **A new promise.** Add it to `dsProperties`, check it in `rows`, `write`, `finish`, `judge` or `check`, and add a mutant that breaks it to `dsMutants` in `destinations_explore_mutants_test.go`.
- **A mutant no longer applies.** The mutant run says the code it changes is found 0 times. Rewrite its `old` and `new` so it breaks the same guard as it is now.

Then run both commands. Move the sync commit forward only after the check describes the code at the new commit, the hand copy matches `processFile`, and every mutant is caught. Today that is 15 of 15.

## Bounds and assumptions

- Directories of one to three videos from the 14 names in `dsNames`. In a directory of three, at least two are selected.
- Formats: none and `mp4`. Slots: one, and one per selected file.
- Two spellings of the command line: each video by its absolute path, or mixed as described in "What it checks".
- One order of events per batch: every prompt is answered the same way, and encodes finish in the order they started. Other orders are `verify-batch-state-machine`'s job.
- Another program writes at most once per encode: at its destination, just after its scratch file is made, and only in batches named in one spelling and answered with Overwrite.
- Every encode succeeds and is smaller than its source.
- The filesystem is the one under `$TMPDIR`. A directory whose names it merges is left out and counted.

It does not cover:

- A break in `processFile`'s own lines. They are copied by hand into `dsState.launch`, `write` and `place`, so a change there shows only once the copy is brought in line.
- An encode that fails, is cancelled, or is killed mid-replace. That is `verify-in-place-replace`.
- A file that another program writes anywhere but at a running encode's destination, or at another moment than just after the scratch file is made. A source that changes during its own `--overwrite` encode is `verify-in-place-replace`'s (`ChangedSourceSurvives`).
- Directory scans and patterns (`findVideos`, `isOwnOutput`, `collectVideosFromPattern`, `physicalPattern`). Every row here is a file named on the command line.
- Videos spread over several directories, and a source that is itself a symlink or a hard link to another named video.
- An `out_` name linked to its own source. That is `verify-batch-state-machine` (`NeverWritesItsSource`).
- Other kinds of name the filesystem may merge: full-width letters, ligatures, trailing dots or spaces on Windows.
