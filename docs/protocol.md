# How apps talk to steno

`http://127.0.0.1:8190`, this Mac only. Every request has `Authorization: Bearer <key>`; a key is made
with `steno app add <name>` and shown once. Without a known one: 401. Errors are
`{"error": "for people", "code": "for the app"}`. Nobody listening on the port means steno isn't running.

## GET /v1/status

`{"ok": true, "app": "murmur", "model": "GigaAM-v4-rnnt", "engine": "ready"}`; the engine can also be
`asleep` or `loading` (it loads in 2-4 s by itself; audio sent meanwhile isn't lost).

## GET /v1/stream, a WebSocket

1. The app says what it wants: `{"terms": ["Tailscale", {"write": "Claude", "heard": ["клод"]}]}`. All
   optional, `{}` will do. `"gate": false` turns off the voice gate, `"gate_db": -55` moves its line (-50).
2. steno: `{"session": "...", "have": 0}`.
3. The app sends audio as binary messages: 16 kHz, mono, 16-bit little-endian PCM, 1 MB each at most.
   Pieces of 0.15 s or less, a word waits for its piece.
4. steno, as words come: `{"text": "all of it so far"}`. What was shown is only changed where a term is
   recognized ("клод" + "код" becomes Claude Code).
5. The app: `{"end": true}`; steno: `{"text": "...", "final": true}`, ~0.1 s later. Or `{"drop": true}`,
   when it isn't wanted any more.

A lost connection doesn't end the recording. Within 2 minutes connect again with
`{"session": "<the same>"}`: the answer's `have` is how many bytes came, send the rest from there; the
text so far, or the final one, comes at once. So the app keeps its audio until the final text. Code
`gone`: steno doesn't have this recording any more (it was restarted); send all of it as a new one.

Codes: `bad_request`, `gone`, `taken` (another connection goes on with this session), `busy` (8 at
once for an app), `dropped` (a revoked key, steno stopping), `engine` (recognition failed, twice).
After an hour a stream ends by itself, with its text.

## POST /v1/transcribe

The body is the file, any format ffmpeg reads, video too; up to 4 GB and 4 hours. Terms, if any, are a
JSON list in the `Steno-Terms` header (escape non-ASCII as \uXXXX). The answer:
`{"text": "...", "seconds": 61.2, "model": "..."}`, an hour's recording in under a minute. Codes: `audio`, `engine`,
`bad_request`. An app that hangs up cancels it.

```sh
curl -H "Authorization: Bearer $KEY" --data-binary @talk.m4a http://127.0.0.1:8190/v1/transcribe
```
