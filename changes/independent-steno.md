# Independent Steno 0.6.0-independent.1

This branch starts at `7d180eb`. The [intent](../docs/intent/independent-steno.md) sets the product scope. The [README](../README.md) covers installation, cloud consent, retention, playback, re-transcription and MCP usage.

## Compatibility and migration

The original per-session tools remain available. An additive database migration backfills a global commit cursor in historical row order. The daemon stores both audio sources and re-transcriptions under the owning session. Historical text without audio remains readable. Start the new daemon once before connecting new MCP tools. A previous build cannot record archive audio and may still apply its old pruning settings.

## Verification

- Replayed a 4.85-second synthesized English file at capture speed into a mock microphone on Apple Silicon. Two runs passed through Apple speech recognition, SQLite and a separate MCP stdio reader. The slowest estimated response was 949 ms on the first run and 997 ms on the second. Both used the same two utterances. The estimates depend on the recognizer's audio ranges and do not establish the real-conversation target.
- Checked migration from the earlier seven-migration schema, including both existing and new MCP reads. Tested session changes, late arrivals, independent cursors, duplicate filtering, deletion and waiting for new commits.
- Exercised separate source encoders and checked audio decoding, time ranges, playback across blocks and manual session boundaries, local re-transcription, and persistence on stop. Cloud selection and parsing use test doubles and fixtures. No provider received test audio.

## Remaining field checks

Measure natural English and Korean conversations with both microphone and system capture, including overlapping speech and background noise. Compare the recognized boundaries with the recording and account for missing speech. Check long-session storage growth, playback on real devices and cloud behavior with an explicitly chosen test session.
