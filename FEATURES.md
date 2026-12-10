# Fideo features and their tests

The map of what a user touches in fideo, which tests cover it, and what has no
test yet. Every test is Go's `go test`, white-box (`package fideo`), beside the
code in `internal/fideo/`.

## Suites

| Suite | Runner | Command | Needs |
|---|---|---|---|
| gofmt check | `scripts/check-fast.sh` | `test -z "$(gofmt -l .)"` | Go |
| go vet | `scripts/check-fast.sh` | `go vet ./...` | Go |
| build | `scripts/check-fast.sh` | `go build ./cmd/fideo` | Go |
| unit tests | `scripts/check-fast.sh` | `go test ./...` | Go |
| unit + integration tests | `scripts/check-full.sh` | `go test -tags=integration ./...` | ffmpeg and ffprobe on PATH (the integration test skips itself without them) |
| exhaustive batch check | `scripts/check-full.sh` | `scripts/verify-batch.sh` | Go |
| exhaustive `--overwrite` check | `scripts/check-full.sh` | `scripts/verify-inplace.sh` | Go and `/bin/sh` (skipped on Windows) |
| exhaustive output-destination check | `scripts/check-full.sh` | `scripts/verify-destinations.sh` | Go; the result depends on the filesystem under `$TMPDIR` |

CI (`.github/workflows/ci.yml`) runs the formatting, vet, build and
integration-tagged test commands on `ubuntu-latest` and `macos-latest` with
ffmpeg installed. It does not run the exhaustive checks.

Runner times on an Apple Silicon Mac (darwin/arm64, ffmpeg from Homebrew):

- `scripts/check-fast.sh`, measured 2026-10-15, three runs: 1.0s with no test
  cache (`GOFLAGS=-count=1`), 2.3s on a cold build cache, 0.5s when cached.
- `scripts/check-full.sh`, measured 2026-12-10, one run each: 54s with no test
  cache, 26s with the unit and integration results cached. The exhaustive
  checks never cache (`-count=1`): about 1s for the batch, 4s for
  `--overwrite` and 19s for the output destinations. The integration tests
  take about 27s.

The end-to-end tests run under the integration tag: `cli_e2e_test.go` runs the
built `fideo` binary for its help and usage errors, and `tui_e2e_test.go` drives
the TUI in a pseudo-terminal (`github.com/creack/pty`, a test-only dependency).

## Command line: flags, validation and exit codes

- **Reached by**: `fideo [--format mp4|mov|mkv|webm] [--size sm|md|lg] [--hw]
  [--overwrite] [--] [path|pattern ...]`, `fideo --help` / `-h`,
  `fideo --version`.
  Code: `parseArgs`, `flagValue`, `buildConfig`, `applyHW`, `Run` in
  `app.go`; `versionString` in `version.go`; `validFormats`, `validSizes` in
  `config.go`.
- **Tests** (unit): `version_test.go` `TestVersionString` (tagged, pseudo,
  `+dirty`, `(devel)` and missing build info);
  `app_test.go` `TestParseArgs` (flags in any order, inline
  and separate values, `--help`/`-h`, `--version`/`-version`, unknown options rejected, boolean flag
  with a value rejected, `--` passes dashed names, missing and empty values);
  `inplace_test.go` `TestParseArgsOverwrite`; `cli_config_test.go` (what `Run`
  decides after parsing, via `buildConfig` and `applyHW`: `--format`
  lowercased, unsupported format and size errors with their hints, the
  `sm/small/md/medium/lg/large` presets, the `mp4` default and its absence
  under `--overwrite`, `--hw` refused with `--format webm`, `--hw` capping
  concurrency at 2, the software fallback warning, the WebM-source warning
  count under `--hw --overwrite`; and the single-dash aliases `-format`,
  `-size`, `-hw`).
- **Tests** (integration, the built binary): `cli_e2e_test.go`
  `TestCLIEndToEnd` builds `./cmd/fideo` and runs it with stub
  ffmpeg/ffprobe on PATH: `--help`/`-h` print usage and exit 0, `--version`
  prints `fideo <version>` and exits 0 (also with a path), an unknown
  option or a flag missing its value exits 1 with "Run 'fideo --help' for
  usage.", `--format bogus`, `--size bogus` and `--hw --format webm` exit 1
  with their hints, a missing path, a non-video file, an empty directory and
  a pattern with no match exit 1 with their messages; and with no ffmpeg on
  PATH, `--help`, `--version` and an unknown option still work.
  `option_errors_without_ffmpeg_test.go` `TestOptionErrorsWithoutFFmpeg`: with
  no ffmpeg on PATH, `--format foo`, `--size bogus` and `--hw --format webm`
  still exit 1 with their usage errors, not the install dialog.

- **Tickets**: fideo-atq.3 (Run's checks, unit), fideo-atq.4 (the binary),
  fideo-a1u (option errors before the dependency check), fideo-ale (`--version`).

## Finding the videos

- **Reached by**: `fideo` (current directory), `fideo dir/`, `fideo a.mp4
  b.mov`, `fideo '*.mov'`, shell-expanded globs. Code: `findVideos`,
  `isOwnOutput`, `isFileEntry`, `videoExtSpellings`, `safeArgPath`,
  `collectVideosFromPattern`, `physicalDir`, `physicalPattern` in
  `discover.go`; `collectVideosFromArg`, `createModelFromPaths` in `app.go`;
  `newModel`, `initialModel`, `Init` in `model.go`. One file is one row,
  however many paths name it (`os.SameFile`); a directory with a `..` element
  is resolved through the filesystem before it is cleaned (fideo-qf9,
  fideo-tdc). A scan skips an `out_` file when the filesystem
  reaches a source by its stem, in whatever case or Unicode form (fideo-09f).
- **Tests** (unit): `discover_test.go` `TestFindVideosScanRules` (video
  extensions in any case, non-videos and subdirectories ignored, an `out_`
  file skipped beside its source and kept without one),
  `TestFindVideosOutputInAnotherCase` (`out_a.mp4` beside `A.mov`, skipped or
  listed as the host filesystem folds case or not),
  `TestIsOwnOutputFollowsTheFilesystem` (case, ß and SS, the two forms of é,
  each with a stand-in `isEntry` that folds them and one that keeps them
  apart), `TestFindVideosNotADirectory`, `TestFindVideosDashedNames`,
  `TestSafeArgPathLeavesSafePathsAlone`; `path_identity_test.go`
  `TestCreateModelFromPathsOneRowPerFile` (a video named through several
  paths is one row, under the first name given),
  `TestNamedPathIsTheFileTheSystemResolves` (`link/../clip.mp4` is the file
  the system opens, not a bystander of the same name);
  `fixes_test.go` `TestCollectVideosFromArgLiteralMetachar`
  (a file named `clip[1].mp4` is reached literally and pre-selected),
  `TestCollectVideosFromArgGlobStillWorks`; `inplace_test.go`
  `TestFindVideosSkipsScratchTemps`; `discover_skip_test.go`
  `TestFindVideosSkipsHiddenAndOwnOutputs` (dotfiles such as AppleDouble `._`
  sidecars, and `out_` outputs beside their source, including the batch's
  disambiguated `out_<stem>_<srcext>` / `out_<stem>-<n>` names, are skipped),
  `TestCollectVideosFromPatternSkipsDotfiles` (`*` doesn't reach dotfiles,
  `._*` does); `autostart_test.go`
  `TestAutoStartOnlyForNamedFile` (a lone file is pre-selected, and `Init`
  auto-starts it only when it was named, not found by a directory scan or a
  pattern; a file reached by name and through its directory is counted once).
- **Tests** (exhaustive, `formal` tag): `destinations_explore_test.go`
  `TestDestinationsExplore`, property `RowPerNamedFile` (rows built by the real
  `createModelFromPaths` from relative paths, a symlinked directory, `up/..`
  after a symlink, and one video named twice); run with
  `scripts/verify-destinations.sh`.
- **Untested**:
  - `collectVideosFromPattern`: a pattern matching nothing, matching only
    non-videos, matching directories, a file reached twice counted once, a
    malformed pattern, a pattern whose directory has a `..` after a symlink
    (`physicalPattern`).
  - `collectVideosFromArg`: a non-video file refused, a missing path's error, a
    directory argument.
  - `createModelFromPaths`: "no video files found" when the paths hold none.

- **Tickets**: fideo-atq.5 (findVideos), fideo-atq.6 (paths, globs, model),
  fideo-09f (an `out_` file in another case), fideo-qf9 (one row per file),
  fideo-tdc (`..` after a symlink).

## Output naming

- **Reached by**: every encode; `out_<name>.<format>` next to the source, or
  the source itself under `--overwrite`. Code: `getOutputPath`, `inPlaceDest`,
  `tempOutputPath`, `resolveOutputPath`, `sameFile`, `sameEntry`,
  `distinctFiles` in `encode.go`; `sameDestination`, `markInPlaceCollisions`
  in `handlers.go`. Whether two names are one file is asked of the
  filesystem, so case, the two Unicode forms of a letter, ß and SS, and a
  directory reached two ways are handled as the filesystem holds them
  (fideo-6vz).
- **Tests** (unit): `inplace_test.go` `TestInPlaceDest`, `TestTempOutputPath`,
  `TestTempOutputPathUnique`, `TestResolveOutputPathInPlace`;
  `output_naming_test.go` `TestGetOutputPath` (prefix, extension swap, no
  format keeps the extension, directory kept),
  `TestResolveOutputPathDisambiguates` (`a.mp4`, `a.mov`, `a.MOV` ->
  `out_a.mp4`, `out_a_mov.mp4`, `out_a-1.mp4`),
  `TestResolveOutputPathIgnoresOwnClaim`; `path_identity_test.go`
  `TestResolveOutputPathAsksTheFilesystem` (two encodes never share an `out_`
  file however their sources are spelled, and a pair the filesystem keeps
  apart keeps its natural names), `TestMarkInPlaceCollisionsAsksTheFilesystem`
  (under `--overwrite --format mp4` two videos are refused exactly when the
  filesystem makes their destinations one); `lookup_error_darwin_test.go`
  `TestSameDestinationWhenOneCannotBeLookedUp` (macOS: a destination that
  cannot be looked up does not make two spellings of one name two files).
- **Tests** (exhaustive, `formal` tag): `destinations_explore_test.go`
  `TestDestinationsExplore` (properties `OneWriterPerFile`,
  `AskBeforeOverwrite`, `EveryVideoKept`, `RowPerNamedFile` over every
  directory of one to three of 14 awkward names); run with
  `scripts/verify-destinations.sh`.

- **Tickets**: fideo-atq.7, fideo-6vz.

## The ffmpeg command

- **Reached by**: every encode; `--format`, `--size` and `--hw` change it.
  Code: `ffmpegArgs`, `buildFFmpegCommand`, `decodeArgs`, `profileFor`,
  `planStreams`, `textAs`, `matroskaSubtitle`, `dropNote`, `h264Video`,
  `vp9Video`, `hwEncoderArgs` in `encode.go`;
  `concurrentJobs`, `autoThreadsPerJob`, `autoMaxConcurrent` in `config.go`.
- **Tests** (unit): `encode_test.go` `TestFFmpegArgs`, `TestFFmpegArgsGolden`
  (mp4/mov/mkv/webm, VideoToolbox), `TestFFmpegArgsHeavySourceExact`,
  `TestBuildFFmpegCommandString`, `TestFFmpegArgsHardwareDecodePrecedesInput`,
  `TestDecodeArgs`, `TestProfileAllowsHW`, `TestHWEncoderArgs`,
  `TestContainerOf`; `platform_test.go` `TestDecodeArgsPerOS`;
  `fixes_test.go` `TestEvenHeightScaleFilter`; `portrait_scale_test.go`
  `TestScaleFilterCapsShortSide` (sm/md/lg filters); `stream_test.go`
  `TestThreadBudgetScalesWithBatch`, `TestConcurrentJobs`;
  `opus_layout_test.go` `TestOpusAudioRemapsChannelLayout` (webm's aformat);
  `ffmpeg_args_presets_test.go` `TestFFmpegArgsSizePresets` (540/1080/2160
  reach `-vf`), `TestFFmpegArgsGPUEncoders` (full NVENC/QSV/AMF argument
  lists), `TestProfileForUnknownContainer` (avi), `TestAutoThreadsPerJobBelowOneJob`;
  `stream_plan_test.go` `TestSubtitleRules` (which subtitle codec each
  container takes, and as what), `TestFFmpegArgsOneOfEachUnchanged` (one
  video and one audio stream get no `-map`), `TestFFmpegArgsCarryEveryStream`
  (every stream mapped by index, each carried subtitle given its codec),
  `TestDropNote` (fideo-1z2).
  (integration): `integration_test.go` `TestEncodeIntegration` (a real 320x240
  encode to mp4, output probed as 240p H.264);
  `integration_formats_test.go` `TestEncodeFormatsIntegration`,
  `TestEncodeSizesIntegration`, `TestEncodePixelFormatIntegration`;
  `stream_carry_integration_test.go` `TestEveryStreamCarriedIntegration` (two
  video streams, two audio tracks, the second 5.1(side), and a text subtitle
  into mp4, mov, m4v, mkv, webm and avi: every video and audio stream
  everywhere, the subtitle everywhere but avi, the second track still second);
  `portrait_scale_integration_test.go` `TestScaleShortSideIntegration`
  (portrait, landscape, square and odd-sized encodes, output size probed);
  `opus_layout_integration_test.go` `TestWebMSideLayoutIntegration` (a
  5.1(side) AC3 source encoded to webm keeps six Opus channels).
- **Untested**: `autoMaxConcurrent`'s clamp to [2, 4] (it reads
  `runtime.NumCPU()` directly).

- **Tickets**: fideo-atq.8 (arguments, unit), fideo-atq.9 (real encodes),
  fideo-1z2 (every stream).

## Hardware encoder selection

- **Reached by**: `fideo --hw`. Code: `resolveHWEncoder`, `hwResolver`,
  `probeEncode`, `lavfiProbeUsable`, `hwEncoderCandidates`,
  `orderByDevicePresence`, `deviceProbe` in `encode.go`.
- **Tests** (unit): `platform_test.go` `TestHWEncoderCandidatesPerOS`,
  `TestDeviceProbeAvailable` (synthetic `/dev` and `/sys` trees),
  `TestOrderByDevicePresence`; `hw_probe_test.go`
  `TestProbeArgsRequestOutputPixFmt` (the probe asks for the encode's
  `-pix_fmt`); `hw_resolve_test.go` `TestHWResolverChoice` (the encoder
  choice, with a stand-in encoder listing, probe and lavfi check: no
  compiled-in encoder, the listing failing, a probe that succeeds, one that
  fails so the next is tried, one that times out and is used without probing
  further, every probe failing with and without a usable lavfi source),
  `TestHWResolverDarwinNamesVideoToolbox`, `TestHostHWResolverUsesRealProbes`.
  (integration, on the host's own encoder, skipped without one):
  `hw_encode_integration_test.go` `TestHWEncodeIntegration` (8-bit, 4:4:4 and
  10-bit sources come out yuv420p H.264), `TestHWQualityIntegration` (the
  quality knob moves the size and isn't held to a bitrate target).
  `FIDEO_HW_ENCODER=h264_nvenc` (or another) makes them fail, not skip, unless
  that encoder is chosen.
- **Untested**: the integration tests have run only on
  VideoToolbox: NVENC, QSV and AMF need a host with that GPU, which CI lacks
  (ticket fideo-8ip).

- **Tickets**: fideo-atq.10.

## Probing a video

- **Reached by**: every encode, and the `In:` / `Out:` lines under each row.
  Code: `probeMetadata`, `parseProbeOutput`, `withStderr`, `lastLine`,
  `formatVideoInfo`, `getVideoInfo`, `formatFileSize` in `probe.go`. One
  ffprobe call (`-of json`) lists every stream; `videoMetadata.streams` keeps
  the video, audio and subtitle streams, without data tracks, attachments or
  cover art.
- **Tests** (unit): `probe_test.go` `TestParseProbeOutput` (the stream list
  in input order, cover art and data or attachment streams left out, the
  first real video stream displayed, an audio-only source and unreadable
  output refused), `TestWithStderr`, `TestLastLine`. (integration):
  `TestEncodeIntegration` probes a real source and output.
- **Untested**: `formatVideoInfo` (bitrate as Mbps, an `N/A` bitrate, the
  container upper-cased, "unknown size" for a missing file);
  `formatFileSize` (bytes, KB, MB, GB boundaries); `getVideoInfo`'s "unable to
  read video info"; `probeMetadata` on an empty path (a file that isn't a
  video: `TestProcessFileProbeFailureIntegration`).

- **Tickets**: fideo-atq.11 (formatting, unit); probe failures on real
  files are in fideo-atq.13.

## Encoding a file (the worker)

- **Reached by**: starting a batch; each file runs `processFile` in
  `encode.go`, which probes, runs ffmpeg, streams progress and reports done,
  error or cancel; under `--overwrite` it renames a scratch file over the
  source, or keeps the source when the re-encode is no smaller. A `--format`
  conversion nobody agreed to at the prompt lands only on a still-free name,
  and a file that arrived there mid-encode is left alone with the source
  kept (fideo-8lb). A stream the output container cannot hold keeps the
  original under `--overwrite` (`kept original: …`) and is left out of an
  `out_` copy (`left out: …`, fideo-1z2). Code: `processFile`,
  `finishInPlace`, `renameNoReplace`, `dropNote`, `streamProgress`,
  `drainStderr`, `tailWriter`, `errorDetail`, `waitWorkers`. A failed encode
  reports stderr's first error line (the cause) and, when it differs, its
  last one.
- **Tests** (unit): `stream_test.go` `TestStreamProgressCoalescesAndDrains`,
  `TestStreamProgressNoDurationDrains`, `TestDrainStderrKeepsTailPastLongLines`,
  `TestTailWriterRetainsLastBytes`, `TestWaitWorkers`; `errordetail_test.go`
  `TestDrainStderrReportsCause`, `TestDrainStderrOverlongSingleLine`,
  `TestFirstLine`;
  `inplace_keep_test.go` `TestFinishInPlace` (replace, keep a larger or equal
  re-encode, format conversion), `TestFinishInPlaceNoteSizes`,
  `TestFinishInPlaceRenameFailure`, `TestHandleDoneRecordsNote`;
  `inplace_arrival_test.go` `TestFinishInPlaceLeavesAnArrivalAlone` (a
  conversion does not replace a file that arrived at its free destination,
  unless agreed);
  `lookup_error_darwin_test.go` `TestFinishInPlaceKeepsReencodeWhenUnsure`
  (macOS: a failed lookup after the swap must not remove the re-encode,
  fideo-1ke);
  `worker_test.go` `TestProcessFileInvalidIndex`.
  (integration): `worker_integration_test.go`
  `TestProcessFileSuccessIntegration` runs `processFile` on a real clip, with
  `videoService.send` swapped for a collector: the messages of a successful
  encode in order (info, start, progress, output info, done) and the files
  left: the `out_` copy, `--overwrite` replacing the source with no scratch
  file, and `--overwrite --format mp4` turning `clip.mov` into `clip.mp4`.
  `worker_failure_integration_test.go`
  `TestProcessFileProbeFailureIntegration` (a text file named `.mp4` gets a
  lone "failed to probe video" error ending in ffprobe's last stderr line),
  `TestProcessFileFFmpegFailureIntegration` (a preset x264 rejects gets
  "ffmpeg failed: …" with the cause, and the empty output ffmpeg created, the
  `out_` copy or the `--overwrite` scratch file, is removed),
  `TestProcessFileCancelIntegration` (cancelling after the first progress
  report, with the partial output on disk, ends in a cancelMsg and removes it,
  the `out_` copy or the scratch file, leaving the source intact).
  `inplace_arrival_integration_test.go`
  `TestConversionLeavesFileArrivingMidEncode` (under `--overwrite --format
  mp4`, a `clip.mp4` written while `clip.mov` encodes is left alone,
  `clip.mov` is kept, no scratch file is left, and the row says why).
  `stream_carry_integration_test.go` `TestOverwriteKeepsEveryStreamIntegration`
  (the replacement of a Matroska film holds both audio tracks and the
  subtitle), `TestUncarriableStreamIntegration` (a PGS subtitle into mp4: under
  `--overwrite` the original is kept byte for byte and nothing else is
  written; an `out_` copy is made without it; kept in mkv, it is carried).
- **Tests** (exhaustive, `formal` tag): `inplace_explore_test.go`
  `TestInPlaceExplore` runs the real `processFile` killed before, and failing
  at, every file operation (properties `VideoSurvives`,
  `BystandersUntouched`, `NoStrayOutput`, `NotWiderThanSource`,
  `ReportMatchesDisk`, `NewcomerSurvives`); run with `scripts/verify-inplace.sh`.
- **Untested**: a failure while renaming the scratch file over the source in
  a real encode (covered only by the unit `TestFinishInPlaceRenameFailure`).

- **Tickets**: fideo-atq.12 (success and in-place), fideo-atq.13 (failure
  and cancel), fideo-8lb (a file arriving mid-encode), fideo-1z2 (every
  stream).

## The file picker and batch (TUI state)

- **Reached by**: the TUI: arrows/`j`/`k`, PgUp/PgDn, Home/End/`g`/`G`,
  `space` select, `a` select/deselect all, `enter` start, `c`/`ctrl+c` cancel, `q`/`esc` quit;
  messages from the workers. Code: `handlers.go`, `model.go` (`Update`,
  `dispatch`).
- **Tests** (unit): `fixes_test.go` `TestFillSlotsSkipsLaunchedFile`,
  `TestFillSlotsCapacityCountsInFlight`, `TestFillSlotsPromptsOnDistinctInPlaceDest`,
  `TestMarkInPlaceCollisions`, `TestMarkInPlaceCollisionsPlainOverwrite`;
  `inplace_collision_case_test.go` `TestMarkInPlaceCollisionsCaseOnly`,
  `TestSameDestination` (case-only destinations, asserted per the host
  filesystem's case sensitivity); `fixes_test.go`
  `TestStartProcessingResetsBatchState`; `handlers_test.go`
  `TestProcessingStartUnderCancelKeepsSlot`, `TestBatchJobs`,
  `TestNavigationWhileProcessing`; `view_test.go` `TestUpdateTracksScrollOffset`;
  `batch_messages_test.go` (worker messages through `dispatch`, with a fake
  launcher in `model.launch`): `TestDoneStartsNextPendingFile`,
  `TestLastDoneSettlesBatch` (done, or not done when cancelled),
  `TestErrorSettlesBatchAsDone`, `TestErrorStartsNextPendingFile`,
  `TestErrorForLaunchingFileKeepsProcessingCount`, `TestCancelResetsFile`
  (processing and launching files), `TestCancelSettlesOnLastWorker`,
  `TestInfoMessagesSetFields`, `TestSpinnerTick`, `TestAutoStartStartsProcessing`.
  `select_all_test.go` `TestSelectAllKey` (`a` selects or deselects every
  pending file without starting), `TestSelectAllThenEnterStartsBatch`,
  `TestSelectAllIgnoredWhileProcessing`.
  `picker_keys_test.go` `TestSpaceTogglesSelection` (and drops a pending
  file's output claim), `TestSpaceIgnoredWhileProcessing`,
  `TestEnterStartsOnlySelected`, `TestEnterWithNothingSelected`,
  `TestQuitKeys` (`q`/`esc`/`ctrl+c` quit when idle, `q`/`esc` do nothing
  while processing), `TestCIsIgnoredWhenIdle`,
  `TestCancelKeysCancelEveryInFlightEncode` (`c`/`ctrl+c` with several
  workers), `TestKeysOnEmptyList`.
  `output_is_source_test.go` `TestOutputThatIsTheSourceIsRefused` (outside
  `--overwrite`, a file whose `out_` name is linked to it either way is
  refused with no prompt while the rest proceeds; under `--overwrite` it
  starts), `TestLoneRefusedFileEndsTheBatch` (a batch whose only file is
  refused ends as done, with the error on its row, fideo-ado);
  `path_identity_test.go` `TestDuplicateRowNeverStartsTwice` (one video named
  through a symlinked directory starts one encode).
- **Tests** (exhaustive, `formal` tag): `batch_explore_test.go`
  `TestBatchExplore` tries every order of keys and worker messages; run with
  `scripts/verify-batch.sh`.
- **Untested**:
  - Launching work: `startFile` calls `model.launch` (nil means
    `processFile`), so a test that starts a file sets a fake launcher; the
    real launch is covered by the worker integration tests.

- **Tickets**: fideo-atq.14 (worker messages, adds the launch seam),
  fideo-atq.15 (keys), fideo-ado (an `out_` name linked to its source).

## The overwrite prompt

- **Reached by**: starting a batch when an output already exists (an
  `out_` file, or an in-place `--format` conversion onto another file).
  Code: `fillSlots`, `handleOverwritePromptKey`, `handleOverwriteConfirm`,
  `handleOverwriteSkip`, `cancelAll` in `handlers.go`;
  `renderOverwriteDialog` in `view.go`. Enter answers the prompt only once it
  has been up for `promptSettle`, read from `model.clock`, and the answer is
  applied on the key press (fideo-9ry). An Overwrite answer is recorded on the
  launch it starts (`startFile(idx, agreed)` sets `videoFile.overwriteAgreed`),
  and only that launch may replace the file at its destination (fideo-8lb).
  An `out_` name that is the source itself is refused, never prompted
  (fideo-ado).
- **Tests** (unit): `fixes_test.go` `TestFillSlotsPromptsOnDistinctInPlaceDest`
  (the in-place case only); `lookup_error_test.go`
  `TestClobbersOtherFileAsksWhenUnsure` (a destination that is a dangling
  symlink or cannot be looked up is asked about, fideo-82x); `cancel_all_test.go`
  `TestCancelAllWithNothingInFlight`, `TestCancelAllWaitsForLaunchingWorker`
  (Cancel all dropping the queue, settling on `m.cancels` and not reporting
  "All done!"); `overwrite_prompt_test.go` (existing `out_` files in a temp
  dir, a fake launcher in `model.launch`): `TestExistingOutputRaisesPrompt`,
  `TestPromptCursorMovesAndClamps`, `TestOverwriteStartsConfirmedFile`,
  `TestEnterWaitsForPromptToSettle`, `TestSecondEnterDoesNotAnswerNextPrompt`,
  `TestCursorMovesBeforePromptSettles`,
  `TestOverwriteFillsRemainingSlots`, `TestSkipDeselectsAndStartsNext`,
  `TestSkipLastFileSettlesBatch`, `TestSkipWaitsForInFlightSibling`,
  `TestCancelAllDropsQueue`, `TestCtrlCOnPromptCancelsAndQuits`,
  `TestPromptSwallowsOtherKeys`; `view_text_test.go` `TestOverwriteDialogText`
  (`renderOverwriteDialog`); `inplace_arrival_test.go`
  `TestOnlyAnOverwriteAnswerAgreesToReplace` (an encode started by Overwrite
  may replace its destination; one that needed no prompt may not, even after
  an Overwrite in an earlier, cancelled run).
- **Tests** (integration, the built binary in a pty): `tui_e2e_test.go`
  `TestTUIEndToEnd` "a double enter answers only a prompt that was on screen".
- **Tests** (exhaustive, `formal` tag): `batch_explore_test.go`
  `TestBatchExplore`, properties `AskBeforeOverwrite` (also fails when a
  launch is handed agreement without an Overwrite answer) and
  `NeverWritesItsSource`; run with `scripts/verify-batch.sh`.
  `destinations_explore_test.go` `TestDestinationsExplore`, property
  `AskBeforeOverwrite`, on the real filesystem; run with
  `scripts/verify-destinations.sh`.

- **Tickets**: fideo-atq.16, fideo-8lb, fideo-ado.

## Rendering

- **Reached by**: every frame of the TUI. Code: `view.go`.
- **Tests** (unit): `view_test.go` `TestViewport`, `TestViewFitsTerminalHeight`,
  `TestRowLinesMatchesRender`, `TestFitTruncates`, `TestUpdateTracksScrollOffset`;
  `view_text_test.go` (text compared through `ansi.Strip`):
  `TestStatusHeaderOnlyWhileProcessing`, `TestFooterText` (idle help,
  processing, all done, done with errors), `TestViewEmptyList`,
  `TestOverwriteDialogText` (base name, highlighted option), `TestFileGlyph`,
  `TestFileRowShowsSpinnerWhileEncoding`, `TestPercentReadout` (rounding,
  clamping), `TestGetProgressColor` (ends and clamping), `TestPercentLabels`
  (the 101-entry percent tables).

- **Tickets**: fideo-atq.17.

## Missing-ffmpeg help dialog

- **Reached by**: running `fideo` (with a valid command line) on a machine
  without ffmpeg or ffprobe. Code: `checkDependencies` in `app.go`;
  `errorui.go`.
- **Tests** (unit): `errorui_test.go` `TestGetInstallCommand` (darwin,
  windows, an unknown OS, linux with apt, with dnf, with neither; the OS and
  PATH lookup are parameters), `TestErrorModelQuitKeys` (`q`/`esc`/`ctrl+c`),
  `TestErrorModelCopyKeys` (`c`/`enter` start the copy),
  `TestErrorModelOtherKeysIgnored`, `TestErrorModelClipboardResult` (copied, or
  its error), `TestErrorModelView` (its three states).
- **Untested**: `copyToClipboard` (it reads `runtime.GOOS` and `exec.LookPath`
  directly and runs the real clipboard tool).

- **Tickets**: fideo-atq.18.

## The whole app in a terminal

- **Reached by**: running `fideo` in a terminal. Code: `Run` in `app.go`.
- **Tests**: `TestTUIEndToEnd` (`tui_e2e_test.go`, integration tag) builds
  `./cmd/fideo` and runs it in a 40×120 pseudo-terminal on generated clips: a
  lone file auto-starts and reaches "All done!" writing `out_clip.mp4`; in a
  directory of three, space/j/space/enter encodes the two selected and leaves
  the third alone; `q` quits the picker. Each run then quits with `q`, exit 0.
  `TestTUICancel` (`tui_cancel_e2e_test.go`) stops a 60s noise clip once its
  progress shows: `c` drops back to the picker with no `out_` file left, and
  under `--overwrite` with the source unchanged and no `.fideo-tmp` file;
  SIGTERM, SIGINT and SIGHUP exit 0 after showing the cursor and turning off
  bracketed paste, with the ffmpeg child (found by its PID) gone and no
  partial `out_` file (`waitWorkers`).
- **Untested**: `--overwrite` completing a replacement through the TUI.
- **Tickets**: fideo-atq.19 (pty harness, happy paths), fideo-atq.20 (cancel
  and signals).
