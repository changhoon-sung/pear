# Pear

**Persistent Ear for Agents** gives your AI agent context from the conversations around you. Pear records your microphone and optional system audio on your Mac, shows live captions in the terminal, and shares finalized text through the Model Context Protocol (MCP).

For example, during a design review you can ask your agent to follow the discussion and keep a list of open questions. Later, ask it to find the moment someone proposed a deadline. You can open the same conversation in Pear and listen to the recording.

## Get started

Use an Apple Silicon Mac running macOS 26 or later. Building from source requires Xcode 27 with the macOS 27 SDK and Go 1.24 or newer.

From the project root, run `make install` to install `pear` and `pear-daemon` in `~/.local/bin`.

```sh
~/.local/bin/pear
```

**Opening Pear starts recording**, even if you paused before quitting. If a recording is already running, Pear joins it. Allow microphone access when macOS asks. To capture the other side of a call, press `a` and allow Screen & System Audio Recording.

Pear does not start at login. Press `p` to pause until you press it again or launch a new terminal session with `pear`. Sleep, wake, and reconnecting in the same terminal preserve a pause.

Apple Speech runs on your Mac. The first run may download speech models. Once installed, they work offline.

## Connect an agent

Add Pear to your MCP client's configuration. If the client can't find `pear` on its PATH, use the absolute path to the installed binary.

```json
{
  "mcpServers": {
    "pear": {
      "command": "pear",
      "args": ["--mcp"]
    }
  }
}
```

The MCP server opens the archive read-only. It can read past conversations and follow live speech. It never starts recording or returns audio. A connected agent may send transcript text to its own model provider.

Once connected, try asking your agent to follow a meeting.

> Follow this conversation from now on. Track decisions, who volunteered for each task, and anything we left unresolved. Quote the exact words when a commitment is ambiguous.

### How an agent follows speech

1. Call `follow_transcript` with `{}` to join at the current moment. To read from the beginning, use `{"after_cursor": 0}`.
2. Save the returned `next_cursor` after every response, including empty ones. Pass it back as `after_cursor` on the next call.
3. Read again immediately while `has_more` is true. Once caught up, use `wait_ms` to wait for new speech.

Each agent keeps its own cursor. It works across pauses and session boundaries. Only finalized passages enter the feed, so an agent never has to reconcile changing captions.

Use `list_sessions` to find a conversation, `get_session` to inspect it, and `search_archive` to look up passages by text, time, speaker, or audio source.

## Record a conversation

| Key | Live action |
| --- | --- |
| `a` | Switch between microphone only and microphone plus system audio |
| `c` | Open Config for engine, language, audio input, and minimum recording length |
| `p` | Pause or resume recording |
| `Shift+N` | Start a new session while recording continues |
| `/` | Browse the archive |
| `q` | Quit and keep the session if it has a transcript |
| `d` | Discard the current session and quit after confirmation |
| `?` | Show all shortcuts |

### Config

Press `c` on the live screen. Use Tab or Shift+Tab to move through fields in display order. In the engine grid, ←/→ moves between columns and ↑/↓ moves through the options and adjacent rows. Enter applies the changes and Esc cancels. Changing the engine, language, or input keeps your current session intact. The `a` shortcut still toggles system audio directly.

Press `m` in Config to select **Min length**. Use ←/→ to choose Off, 10s, 30s, or 60s. You can also type a duration in seconds. It appears in numeric order until you close Config. Use `0` to turn it off. Raising the minimum requires confirmation with `y`. You can change the minimum while paused without resuming capture.

**Fast preview** shows early captions while a second Apple Speech recognizer prepares the final text. **Accurate** runs only the full-context recognizer. Both modes save the same kind of finalized result.

**Deepgram Nova-3** is optional. Set `DEEPGRAM_API_KEY` before launching Pear, select Deepgram under `c` → Backend, and confirm the inputs with uppercase `Y`. This streams new audio to Deepgram and may incur charges. Pear never switches to cloud recognition automatically.

## Revisit a session

Press `/` to browse sessions by time, place, and title. Select a session and press Enter to read the full transcript. Press `c` to copy it or `f` to reveal a time-aligned M4A mix in Finder.

In the session list, press `/` to search or Tab to search individual passages. For example, this finds mentions of “budget” in system audio on December 11, using local time.

```text
budget from:2026-12-11 until:2026-12-12 source:sys
```

On a completed session, `r` creates a local re-transcription. Uppercase `C` followed by `SEND` and Enter uploads the entire recording to Deepgram for re-transcription. Both preserve the original. Press `v` to switch versions.

## What stays on your Mac

- **Archive** — `~/Library/Application Support/Pear/pear.sqlite` holds transcripts and separate audio tracks. Two continuous inputs use roughly 43 MB per hour before database overhead.
- **Finder exports** — Pear creates a mix under `~/Library/Caches/Pear/Recordings/` on demand. Copy it elsewhere to keep an independent file.
- **Session details** — Pear requests a location once at session start. Apple Maps may use the network to resolve a place name. Pear saves the name without coordinates and generates a short title locally after the session ends.

**Pear automatically deletes sessions without a transcript, including their audio.** A manual split keeps both recognizers running. Late speech goes to the session in which it was recorded. Pear defers deletion after a split until the capture pipelines finish, for example when you pause or quit.

By default Pear keeps every session with text, regardless of duration. A positive minimum deletes sessions shorter than the chosen length, **including their text and audio**. Changes take effect immediately for the current recording and future sessions. Previously closed and interrupted sessions are unaffected. Pear saves the minimum in `~/Library/Application Support/Pear/settings.json` as `emptySessionMinDurationSeconds`.

In the archive, press `D` and confirm with `y` to delete a session, its transcript versions, audio, and cached mix. External copies and text already shared with agents remain outside Pear's control.

## Development

The [Swift daemon](daemon/Sources/PearDaemon) handles capture, transcription, and [SQLite storage](schema/README.md). The [Go client](cmd/pear) provides the terminal interface and MCP server.

Run `make test` for the local test suite. Run `make test-live` only when it's safe to interrupt a real recording.

## License

[MIT](LICENSE)

## Acknowledgement

Thanks to John Wulff for [Steno](https://github.com/jwulff/steno), the foundation of Pear.
