# Pear

**Persistent Ear for Agents** gives your agents context from the conversations around you. Follow live captions in the terminal while Claude, Codex or another MCP client follows finalized speech. Each agent can join a conversation in progress, catch up after a pause and search earlier sessions when it needs more context.

Pear runs on Apple Silicon Macs with macOS 26 or later. The daemon stores finalized text, microphone audio and system audio in a local archive.

This project continues from [Steno](https://github.com/jwulff/steno) at `7d180eb`. Its builds and releases are independent of Rebasync. See the [product intent](docs/intent/independent-steno.md).

## Build and run

Use Xcode 27 with Swift 6.4 and the macOS 27 SDK, plus Go 1.24 or newer. Run these commands from this checkout.

```sh
make test
make build
make install
```

This installs `pear` and `pear-daemon` in `~/.local/bin`. If you have a Steno archive, import it **before the first launch**. Otherwise, run `~/.local/bin/pear` to start.

### Import Steno once

Quit the Steno recorder. From the checkout where you built Pear, run the following command with Python 3 available.

```sh
scripts/migrate-steno
```

The script opens `~/Library/Application Support/Steno/steno.sqlite` read-only and uses SQLite backup to include committed changes in the write-ahead log. It upgrades a private copy using `pear-daemon prepare-db`, checks database integrity and compares every session, segment, topic and summary. Only then does it publish `~/Library/Application Support/Pear/pear.sqlite`. It refuses to overwrite an existing archive or import an active recording.

The original stays in place. Pear reads only its own database. No settings or credentials are imported. Old transcripts are searchable, with audio available only for recordings that actually saved it. Point MCP clients at `pear --mcp` and restart their connections.

### Start recording

Run `~/.local/bin/pear` to start the terminal UI and recording. Allow microphone access and Screen & System Audio Recording for the second input. On first use, Apple speech assets and optional speaker models may require a download. With the speech model installed, local recognition works offline. Quitting the owning terminal stops its daemon. A separately started `pear-daemon run` can record in the background.

## Live controls

Opening `pear` starts recording, including after a previous pause. If the daemon is already recording, the terminal joins the current session. An automatic reconnect in the same terminal respects a pause. Starting `pear --mcp` only opens the read-only transcript service.

The bottom line shows the primary controls. Press `?` for all live shortcuts and `?` or Esc to return.

| Key | Action |
| --- | --- |
| Shift+N | Begin another session while capture continues |
| p | Pause or resume during this run |
| e | Choose the engine, recognition mode, language and audio input |
| a | Toggle microphone only (`Mic`) and microphone plus system audio (`Mic+Sys`) |
| / | Open the archive |
| d | Discard the recording or paused session and quit. Confirm with `y` or cancel with Enter or Esc |
| Shift+D | Toggle display of marked duplicates |
| j / k or arrows | Scroll |
| Shift+E | Open error history |
| h | Run the audible health check |
| q | Quit normally and keep sessions with a transcript |
| ? | Show or hide shortcuts |

Apple Speech always uses its full-context recognizer for final transcripts. In **Fast preview** mode an independent short-context recognizer also receives the same audio for immediate captions. Even when that recognizer considers a phrase final, Pear treats it as temporary. The full-context recognizer decides when to commit a phrase. This can take several seconds, especially after a short utterance. Only committed results go to SQLite, session titles and MCP. The preview cannot be substituted if the full-context recognizer fails.

Fast preview is enabled for new settings. Selecting **Accurate** under `e` → Mode runs just the full-context recognizer to save resources. It can still display provisional results when the recognizer supplies them. Changing modes leaves earlier transcripts untouched.

Discard applies only to the current live or paused session. With no current target, `d` exits without deleting an earlier recording. Pear checks the session ID again, stops capture and deletes that session’s transcript, re-transcriptions, audio and generated Finder mix before exiting. Earlier sessions remain available. If the session changed or deletion failed, Pear stays open. Copies you made outside Pear and text already read by an agent are unaffected.

### Engine selection

During live recording, press `a` to toggle system audio while the microphone keeps recording in the same session. The footer shows the current input after the daemon confirms the change. While paused, press `p` to resume before switching. With Deepgram, review the new inputs and press uppercase `Y` to confirm or Esc to cancel.

Press `e` for a side-by-side view of the current choices. Move between columns with ← and → or Tab. Use ↑ and ↓ to choose an option. Enter applies the changes to the current session. Esc cancels without changing capture. Switching the backend, recognition mode or language keeps earlier audio and text in the same archive entry. Only new audio goes to the selected backend. The session stores the last selected language. Use Shift+N for a separate session.

Both Apple Speech modes run on this Mac. Deepgram Nova-3 streams audio to Deepgram and publishes only provider-confirmed final segments. Its streaming mode is fixed. Language and input are selectable for both engines.

### Explicit cloud selection

Local failures never activate a cloud provider. To enable the optional [Deepgram Nova-3](https://developers.deepgram.com/reference/speech-to-text/listen-streaming) path, supply `DEEPGRAM_API_KEY` in the launch environment. Having a key alone keeps capture local.

Choose Deepgram Nova-3 under Backend, press Enter and review the inputs. Only uppercase `Y` authorizes sending those live inputs to Deepgram. The header shows the cloud model. Session boundaries and recovery keep this selection. Select Apple Speech and press Enter to return to local recognition. Pause, stop, reconfiguration without a model, and a new daemon launch also return to local. Cloud use may incur charges. Playback can be captured again through system audio or the microphone, so pause recording before playing private material.

### Audible health check

Pressing `h` makes macOS speak a short test phrase. Pear checks for the phrase in the transcript from each enabled input. It finishes when all inputs match. Headphones or muted speakers can prevent the microphone from hearing it. Each attempt defaults to 45 seconds. Failure can trigger capture recovery and one daemon restart, so the check can run for several minutes and interrupt recording.

## Session context

When a new session starts, Pear asks macOS Location Services for one location fix. It uses Apple Maps to look up a place name. This lookup may use the network. Pear stores the name or city in `location_name` and never writes coordinates to the archive. Denying location access leaves the field blank. Pear does not assign a location to a past session.

After a session closes, a separate process generates a short title in the main language of the transcript using the Mac’s on-device model. For a long conversation it samples several parts. For very short transcripts or when the model is unavailable, it uses a short excerpt. An existing nonblank title is preserved. Press `g` to refresh the list after a title is ready. MCP clients can read `title` and `location_name` through `get_overview`, `list_sessions` and `get_session`.

**Closed sessions with no transcript are deleted automatically, including their audio.** This includes failed recognition with no saved words. A single nonblank passage, original or re-transcribed, keeps the recording. Active sessions are protected. Manual boundaries allow time for late finals. If the removed session was paused, Pear keeps the pause separately so automatic restarts still honor it. A fresh interactive launch explicitly resumes recording.

For a one-time update of older recordings, run `pear-daemon maintain` to generate missing titles. Add `--prune-empty` to also remove closed sessions with no text and their audio. Make a SQLite backup first if you want to keep those recordings.

## Personal archive

Press `/` to see sessions, newest first. The list shows the start time, duration, audio availability, place and title or opening words. Select a row to see its segment count. Use ↑ and ↓ to select a session and ← and → to change pages. Press Enter to read the complete transcript in chronological order. Consecutive passages from the same speaker and source form paragraphs.

- Use ↑ and ↓ or `j` and `k` to scroll. Use ← and →, Page Up and Page Down, or Space to page through the text. Home and End jump to the first and last page.
- Press `c` to copy the entire displayed transcript version to the macOS clipboard. The plain text includes timestamps, speaker labels and input sources. Paragraphs keep their original flow at any terminal width.
- Press `v` to cycle through the original and any saved re-transcriptions. Press `g` to refresh. Esc returns to the previous list and selection.
- Press `f` in the list or transcript to show the session recording in Finder. Pear mixes the available microphone and system audio into one time-aligned M4A on this Mac. The original tracks remain in SQLite. The first export may take a while. Later requests reuse the file until another block is saved. For an active session this includes only saved blocks. Sessions imported without audio have no file to reveal.
- The generated file lives under `~/Library/Caches/Pear/Recordings/<session ID>/`. Copy it elsewhere to keep it independently. Pear can regenerate the cache and removes its generated recording when you delete the session.

Press `/` in the list to search sessions by date, session ID, title, place, opening words or status. Tab switches to passage search across all sessions. Press Enter on a passage to read the conversation around the match. To find the word “budget” in system audio on a particular day, use the following query in the passage list.

```text
budget from:2026-12-11 until:2026-12-12 source:sys
```

Time bounds include the start and exclude the end. Use local dates, local times such as `2026-12-11T09:30`, or RFC 3339. The filters `session:ID` and `speaker:ID` accept ID prefixes from the selected row. Speaker IDs appear when diarization is available. Use `source:mic` or `source:sys` to select an input.

- On a completed session, `r` transcribes both available tracks locally. Uppercase `C` followed by typing `SEND` and Enter uploads the entire selected session to [Deepgram](https://developers.deepgram.com/reference/speech-to-text/listen-pre-recorded) for one transcription. Both actions preserve the original and add searchable passages outside the live feed. Each block is transcribed separately, so words near a block boundary may lose context.
- Press uppercase `D` in either the list or transcript to delete the selected session, all its passages and its audio. At `[y/N]`, press `y` or `Y` to delete immediately. Enter, `n` or Esc cancels. Active sessions and the current pause marker are protected. SQLite may reuse the freed space without shrinking the file.

The archive lives at `~/Library/Application Support/Pear/pear.sqlite`. Each input goes to live recognition as PCM. A separate encoder stores mono AAC-LC at a target of 48 kbps per input in approximately 15-second M4A blocks. Two continuous inputs use about 43 MB per hour before overhead. Blocks become playable when saved. A normal pause or stop flushes the tail. A crash can lose the open block. Recordings with text are kept until you delete them, regardless of their age or duration. Monitor free space and back up the database using a SQLite-aware tool.

## Follow a conversation over MCP

Register the installed binary with the client. The MCP process opens SQLite read-only and never starts capture.

```json
{"mcpServers":{"pear":{"command":"pear","args":["--mcp"]}}}
```

Call `follow_transcript` with `{}` once to attach at the current position, or with `{"after_cursor":0}` to start from the beginning. Each agent saves its own returned `next_cursor`. Pass it back even when a response was empty. For example, a client caught up at cursor 81 can wait up to ten seconds.

```json
{"after_cursor":81,"limit":100,"wait_ms":10000}
```

```json
{"entries":[{"session_id":"…","text":"Let's start."}],"next_cursor":82,"has_more":false}
```

Drain `has_more` immediately. The cursor follows database commits across sessions and late finalizations. Duplicates already marked at read time are skipped. Later deduplication and speaker changes leave delivered entries alone. Reusing an older cursor intentionally replays history.

Use `search_archive` with optional `query`, `session_id`, `speaker_id`, `source` (`microphone` or `systemAudio`), RFC 3339 `from` and `until`, `limit` and `offset`. A passage ID works with `pear-daemon archive play ID`. The original tools remain available, including `read_transcript` with a per-session sequence. Agents can summarize the text themselves. MCP never returns audio.

## Measuring latency

While recording a representative conversation, run `scripts/measure-feed --seconds 600`. It starts a separate MCP reader and prints per-source counts and latency estimates without printing words. It compares the recognized audio end with the time the MCP response arrives. The estimate includes polling, depends on the recognizer's reported ranges, and omits utterances that produced no result. Check missing speech and true utterance boundaries against audio separately. The one-second target requires real conversation measurements.

For an isolated local smoke test, point `PEAR_REPLAY_AUDIO` at a 16 kHz mono speech file and run `swift test --filter LocalReplayTests` inside `daemon/`. The test uses mock capture and Apple speech recognition. It leaves the running daemon alone.

## Development

The Swift daemon owns capture, recognition, the [SQLite schema](schema/README.md) and archive operations. The Go binary provides the terminal UI and MCP server. The two processes exchange newline-delimited JSON on a Unix socket. `make test` runs daemon, Go and native app tests. After `make build`, run `python3 scripts/test-migrate-steno.py` to test the one-time import on temporary databases. `make test-live` interacts with real capture and can interrupt a session.
