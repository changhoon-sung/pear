project_tracker: github

# Pear development

Work on local `main`. Keep commits focused, verify changes before committing,
and push only when requested. Preserve the MIT license and upstream credit.
See [README.md](README.md) for setup and [docs/intent](docs/intent) for product goals.

## Code map

- `daemon/Sources/PearDaemon/Engine/RecordingEngine.swift` owns mutable state,
  dependency injection, and status transitions. Its extensions share actor
  isolation. Keep lifecycle checks around suspension points.
- `RecordingEngine+Lifecycle` owns startup and shutdown. `+Sessions` handles
  pause, resume, boundaries, and late finals. `+Configuration` switches live inputs
  and recognizers without ending the session.
- `+Capture` manages pipelines. `+Audio` feeds PCM to recognition, the archive,
  and speaker detection. `+Transcription` persists finals. `TranscriptionTimeline`
  keeps wall time and speaker frame time distinct.
- `+PipelineRecovery` retries individual inputs. `+Recovery` rebuilds a session
  after a gap. `+Devices` handles sleep, wake, and input changes. `+SystemAudio`
  handles display and capture events. `+Diarization` and `+Deduplication`
  update speaker labels and duplicate markers.
- `cmd/pear/internal/app/model.go` routes Bubble Tea messages. Use `connection.go`
  for sockets, `events.go` for daemon events, `recording.go` for command results,
  and `keys.go` for shortcuts. Keep live history in `transcript.go` and rendering
  in the view files. Archive browsing has its own reader.
- The daemon writes SQLite. Go reads it for the TUI and MCP. Keep both sides
  of the newline-delimited JSON protocol and [schema](schema/README.md) in sync.

## Behavior to preserve

- Make user-facing capabilities discoverable in the terminal. Keep shortcuts
  usable in small windows. Only explicit launches or manual resume may end a pause.
- Keep capture local by default. Require explicit consent for Deepgram.
  Never send audio to the cloud as a fallback. Keep transcripts, recordings,
  credentials, private paths, and personal settings out of logs and commits.
- Use SpeechAnalyzer with the daemon's main run loop and main-actor startup.
  Keep `ParsableCommand`, `dispatchMain()`, and the signed daemon build.
- Preview captions are temporary. Only committed finals enter the MCP feed.
  Assign sequence numbers in the insert transaction. MCP stays read-only.
- Preserve existing archives and settings. Keep recording and transcription
  services injectable so tests can use mock sources and temporary databases.

## Verification

- Reproduce bugs with a failing test. For refactors, establish a passing baseline.
  Use Swift Testing in `daemon/Tests/PearDaemonTests` and Go tests beside the code.
- Run `make test` for the local suite. Use `make test-daemon` or `make test-pear`
  for a single component. Run `go vet ./...` from `cmd/pear`.
- `make test-live` stops and restarts real capture and can end a session.
  Keep mutating tests behind `livetest.Require(t)` and run them only on request.
- `make build` builds both binaries. `make sign-daemon` signs the Swift executable.
  `make install` installs the pair locally. Verify with `pear --version` and
  `pear-daemon --version` without starting capture.
