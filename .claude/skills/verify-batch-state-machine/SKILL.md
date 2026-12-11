---
name: verify-batch-state-machine
description: Exhaustively check fideo's batch state machine (internal/fideo/handlers.go) against every order of key presses and worker messages. Use before finishing any change to the batch handlers (fillSlots, startFile, batchSettled, the overwrite prompt, cancel, done/error/cancel handling), to the model's fields or message types (model.go), to the messages processFile sends or resolveOutputPath (encode.go), to the destination lookups (dests.go), or to what Run does after the program ends (app.go). Also use for "check the batch for races", "can two encodes hit one file", "can an encode write its own source", or "can the UI get stuck".
---

# Verify the batch state machine

A batch in fideo is run by one event loop (`model.Update`, handlers in `internal/fideo/handlers.go`) and one worker goroutine per file (`processFile` in `internal/fideo/encode.go`). They talk only through messages, and the user types keys at any time. A unit test checks the orders someone thought of. This check tries every order.

## Run it

```bash
scripts/verify-batch.sh            # the check, a few seconds including the compile
scripts/verify-batch.sh mutants    # shows each property can still fail, about 10s
```

Both need only Go. Neither runs ffmpeg, and neither changes the working tree. `scripts/check-full.sh` runs the check too.

The mutant run prints one line per mutant. `caught` is the good result. `SURVIVED` means the check no longer notices that break. `NOT SHOWN` means the code as it stands already breaks that property, so the mutant proves nothing until that is fixed.

## What it checks

The explorer (`internal/fideo/batch_explore_test.go`, build tag `formal`) starts at the picker and applies every possible next event until no new state turns up: each key the batch reacts to, each message a running worker may send next, and `promptSettle` passing while the overwrite prompt is up. Every step but the last is one call to the real `model.Update`. Only the worker is a stand-in, plugged in through `model.launch`.

Each state is checked against these properties (`exProperties` in the test file):

| Property | Promise | If it breaks |
| --- | --- | --- |
| `OneWorkerPerFile` | A file never has two encodes running at once. | Two ffmpeg processes write one output. With `--overwrite` a half-written file can replace the source. |
| `AtMostMaxConcurrent` | No more encodes run at once than `maxConcurrent`. | Jobs thrash the CPU. A hardware encoder runs out of sessions. |
| `SlotsMatchWorkers` | `m.cancels` holds exactly the running encodes, each under the cancel func that stops it. | An encode that `c`, ctrl+c and quitting cannot stop, or a slot that never frees. |
| `AskBeforeOverwrite` | An encode starts over an existing file other than its own source only on an Overwrite answer given after the prompt had shown that file's name for `promptSettle`. It also fails when a launch is handed agreement to replace its destination (`overwriteAgreed`, the `os.FileInfo` the prompt showed, set by `startFile`) without that answer. | A video the user was never asked about is destroyed. |
| `NeverWritesItsSource` | Outside `--overwrite` an encode never starts whose destination is its own source (an `out_` name linked to it). | ffmpeg truncates the file it is reading: the source is destroyed and its row reads done. |
| `DistinctOutputs` | Two running encodes never write the same destination. | One output clobbers the other. With `--overwrite` a source is lost. |
| `IdleMeansNoWorker` | While `m.processing` is false, no encode is running. | `q` quits, or enter starts a second batch, on top of a live encode. |
| `NeverStuck` | The UI is never left processing with nothing running and no prompt. | The app ignores `q`, `c` and ctrl+c. The user has to kill it. |
| `RowsMatchWorkers` | A row is `statusProcessing` only while its encode runs, and `processingCount` is the number of rows marked processing. | The file can never be started again in this session. A wrong count misreports the header and stops the spinner while an encode runs. |
| `DoneMeansDone` | The batch is declared done only when nothing is running and no selected file is unstarted. | "All done!" for files that were never encoded. |
| `DisplayOnly` | What the explorer leaves out changes nothing the batch decides on. | The result would not cover the difference. See "What the explorer leaves out". |

## Does your change touch it?

Sync commit: `f3434a2`, plus the uncommitted fixes for `fideo-8mv`, `fideo-xkx`, `fideo-vr9`, `fideo-3qq`, `fideo-k1f`, `fideo-8q1`, `fideo-2yt`, `fideo-5hu` and `fideo-6mk`. Once those fixes are committed, put their commit here.

```bash
git diff f3434a2 -- internal/fideo/handlers.go internal/fideo/model.go internal/fideo/encode.go internal/fideo/dests.go internal/fideo/app.go internal/fideo/discover.go
```

Run the check when that diff touches any of these:

| Code | What depends on it |
| --- | --- |
| `handlers.go`: `promptSettle`, `startFile`, `fillSlots`, `refuseOutputIsSource`, `clobbersOtherFile`, `tryStartNextFile`, `batchSettled`, `markInPlaceCollisions`, `startProcessing`, `handleOverwriteConfirm`, `handleOverwriteSkip`, `handleProcessingStart`, `handleDone`, `handleError`, `handleCancel`, `handleKeyPress`, `toggleAllPending`, `handleOverwritePromptKey`, `cancelAll` | Run as they are. Every property. |
| `model.go`: `Update`, `dispatch`, `now`, the `model` struct | Run as they are. A new field fails `TestBatchExploreFields` until it is sorted. |
| `discover.go`: the `videoFile` struct, `fileStatus` | The same field check. |
| `encode.go`: `resolveOutputPath`, `claimOf`, `inPlaceDest`, `getOutputPath`, `mayExist`, `sameFile`, `unchanged` | Run as they are. `DistinctOutputs`, `AskBeforeOverwrite`, `NeverWritesItsSource`. |
| `dests.go`: `lookup`, `dest`, `shape.source`, `mayBeOne` | Run as they are, through `model.look` with its zero value, the os package. `DistinctOutputs`. |
| `encode.go`: `processFile`, which messages it sends and when | Copied by hand into `exState.enabled` and `exState.step`. |
| `app.go`: the loop in `Run` that cancels everything in `m.cancels` after the program ends | Copied by hand into `exState.verifySlots`. |

Two rows are copied by hand. A change there does not fail the check by itself. Read the copy next to the code and bring it in line.

## Read the result

A pass prints one line per scenario with its state count and bounds, then `ok`. At the sync state the five scenarios reach 81 to 2244 states each.

A failure prints one block per broken property. This one is from the mutant "fillSlots never prompts":

```
BROKEN AskBeforeOverwrite
  promise: ...
  harm:    ...
  found:   a.mp4 started over the existing out_a.mp4 without an Overwrite answer to a prompt the user had time to read
  shortest way there (2 steps):
      start: idle | [ ] a.mp4 pending, [ ] b.mp4 pending
   1. the user presses a on the picker
      now: idle | [x] a.mp4 pending, [x] b.mp4 pending
   2. the user presses enter on the picker
      now: processing | running: a.mp4 -> out_a.mp4 (starting); b.mp4 -> out_b.mp4 (starting) | [x] a.mp4 pending, [x] b.mp4 pending
```

Each numbered step is one real `Update` call, a key press or a worker's message, or it is `promptSettle` passing. The `now:` line is the model after it. The run of steps is a shortest one, so every step matters.

Decide which of three things you have:

1. **A real bug.** Every step is something a user or the real `processFile` can do. Confirm it by writing the steps as a unit test with `m.dispatch`, in the style of `overwrite_prompt_test.go`. Fix the code, not the property.
2. **A stand-in that is wrong.** A step has the worker send a message the real `processFile` cannot send in that situation. Compare the step with `processFile` and correct `exState.enabled`.
3. **An intended change.** The change makes a promise no longer what fideo should do. Say so to the user before you edit the property. Never weaken a property only to get a pass.

### What it has found

The check passes at the sync state. Its first run found `fideo-9ry`: two quick enters on the overwrite prompt overwrote the next existing file unasked. Two things were wrong, and a change to the prompt can bring either back:

- The prompt answered by a message that arrived later, and stayed open meanwhile. Now `handleOverwritePromptKey` applies the answer on the key press.
- Enter also starts a batch and answers the previous prompt, so a second enter landed on a prompt that had only just been raised. Now enter is ignored until the prompt has been up for `promptSettle`.

The explorer first passed a fix that did only the first of these. It was taking an answer as consent whenever the prompt was up, and the real app still lost the file. `AskBeforeOverwrite` now asks whether the user had time to read the prompt. If you change what counts as consent, try the change in the real app as well (`tui_e2e_test.go` has the double enter).

A review later found `fideo-ado`, which the explorer could not see because no scenario had a link on disk. `clobbersOtherFile` exempts a destination that is the source, which is right for `--overwrite` and wrong for `out_` naming: with `out_clip.mp4` linked to `clip.mp4`, the encode started with no prompt and ffmpeg truncated the file it was reading. Now `fillSlots` refuses that file with an error on its row (`refuseOutputIsSource`), and a batch whose every file is refused ends as done. Scenarios can now hold hard links, and the "out_ name linked to its source" scenario and `NeverWritesItsSource` were added for it.

`fideo-8mv` was a count that went wrong while every row was right. A start that arrives after `c` is dropped, and its worker can still finish cleanly. `handleDone` lowered `processingCount` for that file too, though it was never counted as running, so the count that belonged to another file's running encode went: the header read "Processing 0 of N" and the spinner stopped. `RowsMatchWorkers` compared only rows with workers and did not see it. Now it also holds `processingCount` to the rows marked processing, the stand-in may send a done with no start before it, and `handleDone` lowers the count only for a row marked processing, as `handleError` and `handleCancel` do. The mutant "handleDone lowers the count for a file it never counted" keeps this checked.

## When your change is meant to alter the batch

Bring the explorer in line with the code, in `internal/fideo/batch_explore_test.go`:

- **New field on `model` or `videoFile`.** Sort it in `exModelFields` or `exFileFields`. If a handler decides on it, add it to `fingerprint`. If not, change it in `perturb`.
- **New message from the worker.** If the batch reacts to it, add it to `events`, `enabled` and `step`. If it only updates the screen, send it in `verifyDisplayOnly`.
- **A handler answers by message again.** A handler that returns a command whose message comes back later adds a state the explorer must model: the message in transit. The run stops at `exState.run` until you add it as an event.
- **New key.** Add it to `exKeys`.
- **A new kind of file on disk.** Add a field to `exScenario` and lay it out in `prepare`, as `links` does for hard links.
- **A handler returns a new kind of command.** The run stops with "teach exState.run". Add a case there.
- **New promise.** Add it to `exProperties`, check it in `check` or `launch`, and add a mutant that breaks it to `exMutants` in `batch_explore_mutants_test.go`.
- **A mutant no longer applies.** The mutant run says the code it changes is found 0 times. Rewrite the mutant's `old` and `new` so it breaks the same guard as it is now.

Then run both commands. Move the sync commit in this file forward only after the check describes the code at the new commit: the field check passes, the two hand copies match `processFile` and `Run`, and every mutant is caught. Today that is 15 of 15.

## Bounds and assumptions

The result holds for the scenarios in `exScenarios`, not for every batch:

- The 5 scenarios in `exScenarios`: 2 or 3 rows, 1 or 2 slots, with `out_` naming (with and without `--format`), with an `out_` name that is a hard link to its source (`out_a.mp4` to `a.mp4`), and with `--overwrite --format mp4`.
- Existing output files are fixed for the whole run. An encode that finishes does not add its output to the disk.
- The user is taken to have read a prompt once it has been on screen for `promptSettle`. An enter pressed sooner is taken to be meant for what was on screen before. The explorer keeps this itself, by watching the prompt change (`exState.read`), and does not trust `m.promptRaisedAt`.
- The worker stand-in may send anything `processFile` can: a failure at any point, a clean finish that beats a cancel, a start that is still in transit when `c` is pressed. It also sends one thing `processFile` does not: a done with no start before it, so the batch is checked against a worker that skips its start (`fideo-8mv`). It reports a cancel only once its context is cancelled.
- The prompt's file is looked up when the prompt goes up (`promptedFile`) and again on the Overwrite answer, and the scenario's files do not change in between. So an answer always finds the entry the prompt showed, and the explorer does not reach the branch of `handleOverwriteConfirm` that asks again. `agreement_test.go` covers that branch.

It does not cover:

- ffmpeg and ffprobe.
- What `finishInPlace` does on disk, such as a crash between its rename and its remove. That is `verify-in-place-replace`.
- Which names the filesystem treats as one file. Existing outputs here are a fixed list. That is `verify-output-destinations`.
- A worker that never answers. `NeverStuck` is about states with no worker left, not about slow ones.
- Larger batches. A bug that needs 4 rows or 3 slots is out of reach.
- `autoStartMsg`. It calls `startProcessing`, the same as enter on the picker.
- Whether the prompt is really drawn within `promptSettle`. Bubble Tea redraws about 60 times a second, so 400ms is taken to be enough.
- The view.

## What the explorer leaves out

To keep the run short, states that differ only in display are treated as one. Left out are resize, spinner tick, progress and info messages, the cursor, the header counts, the `done` flag, each row's display text, `overwriteAgreed` and `claim`, and the prompt's fields once it is closed. While the prompt is up, only whether `promptedFile` could be looked up counts, since the scenario's files do not change. `startFile` sets `overwriteAgreed` afresh for every launch, so no later decision reads an old value. `AskBeforeOverwrite` checks it at each launch instead. `claim` saves lookups, and `claimOf` looks a claim up again when it is missing or stale. Since fideo-6mk a kept claim is also read more cautiously than a fresh lookup (`dest.kept`), but the scenario's files do not change, so no decision here differs, and `perturb` shows it.

This is checked, not assumed. Every step is also taken from a twin state with all of those changed (`perturb`), and the left-out messages are sent to every state (`verifyDisplayOnly`). Both must leave the fingerprint the same. If a handler starts deciding on one of them, `DisplayOnly` breaks. Then move that field into `fingerprint`.
