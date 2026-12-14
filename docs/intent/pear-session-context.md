# Pear session locations and titles

Confirmed on 2026-12-12

## Why

I want my agents to understand the context of my conversations. When I or an
agent look through sessions, we should be able to tell where a conversation
took place and what it was about without opening the entire transcript.

## What success looks like

- At the start of each new session, use macOS Location Services once to find
  a human-readable place name. Save only the name. Leave it blank if access
  is denied or the place cannot be determined.
- When a session ends, use its transcript to generate a short, descriptive
  title on the Mac in the primary language of the conversation. Leave the
  title blank when the transcript is empty.
- Apply the same local title generation once to existing sessions with
  transcripts and missing or blank titles. Preserve every existing nonblank
  title. Running the backfill again must leave populated titles unchanged.
- Show the place name and title in the Archive session list and expose both
  through MCP so agents can use them without fetching the transcript.

## Empty sessions

Remove closed sessions with no transcript automatically, including old empty
sessions in a one-time cleanup. Keep every session with actual text, including
a saved re-transcription. Removing an empty session must not resume recording
after a pause. Leave active capture alone.

## Out of scope

- Saving coordinates, tracking movement or collecting location continuously.
- Guessing past locations from the Mac's current position or the transcript.
- Sending transcripts or audio to a cloud provider for title generation.
- Generating full summaries or analysis, or changing original transcripts
  or recordings of sessions with text during the backfill.
