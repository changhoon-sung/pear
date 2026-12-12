# Independent Steno

Confirmed on 2026-12-12

## Why

Steno should let me follow a conversation on screen while Claude, Codex, or
another agent follows the same conversation through MCP. I want to use it
throughout the day and be able to return to the exact words and audio later.

The live display needs to respond as I speak. An agent needs stable text it can
read once and follow without losing its place. These needs should drive the
product independently of upstream's release schedule and patch compatibility.
The independent project will no longer be managed by Rebasync.

## Who and where

The first version is for my own use with AI agents on macOS, primarily on
Apple Silicon. It captures the microphone and system audio as separate sources.

## What success looks like

- **Live display.** Show provisional text as speech arrives and replace it
  with the finalized transcript.
- **Agent access.** Make finalized text available through MCP within one
  second of the end of an utterance. Each agent can resume from its own
  position, catch up after a pause and follow session changes without gaps
  or rereading previously delivered text. Agents only need finalized text.
- **Personal archive.** Keep both transcripts and source audio indefinitely,
  until I explicitly delete them. Search past transcripts by time, session,
  speaker or input source. Selecting a passage plays the corresponding audio.
  I can transcribe an existing recording again with a different model.

## Constraints

- Local recognition is the default and must work offline. I can explicitly
  select a cloud recognition model when needed. Never send audio to a cloud
  provider automatically, including when local recognition fails.
- Use the uncompressed input for live recognition. Save separate, time-aligned
  AAC tracks for the microphone and system audio. The starting target is
  AAC-LC at 48 kbps mono per source to keep long-term storage practical.
- Leave summarization and analysis to the agents consuming the transcript.

## Out of scope for the first version

- A hosted SaaS product or multi-user service.
- Windows or Linux support.
- A built-in LLM for summarization or analysis.
- Lossless archival audio, automatic deletion by age or storage usage, and
  cloud transmission without explicit selection.

## Starting point

The installed Steno 0.5.2-tui.5 was built from commit `7d180eb` on
`feature/upstream-sync`. That commit is the reference for existing behavior.
The one-second MCP target is a product goal. Measurements on short synthetic
clips alone do not establish that it is met in real conversations.
