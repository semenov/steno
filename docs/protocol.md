# How apps talk to steno

`http://127.0.0.1:8190`, this Mac only. Every request has `Authorization: Bearer <key>`; a key is made
with `steno app add <name>` and shown once. Without a known one: 401. Errors are
`{"error": "for people", "code": "for the app"}`. Nobody listening on the port means steno isn't running.

## GET /v1/status

`{"ok": true, "app": "murmur", "model": "GigaAM-v4-rnnt", "engine": "ready", "version": "0.1.0"}`; the engine can also be
`asleep` or `loading` (it loads in 2-4 s by itself; audio sent meanwhile isn't lost).

`GET /v1/version` needs no key: `{"steno": "0.1.0"}`.

## GET /v1/stream, a WebSocket

1. The app sends `{}` for the defaults. `"gate": false` turns off the voice gate, `"gate_db": -55` moves its line (-50).
2. steno: `{"session": "...", "have": 0}`.
3. The app sends audio as binary messages: 16 kHz, mono, 16-bit little-endian PCM, 1 MB each at most.
   Pieces of 0.15 s or less, a word waits for its piece.
4. steno, as words come: `{"text": "all of it so far"}`. Live and final text preserve GigaAM's spelling.
5. The app: `{"end": true}`; steno: `{"text": "...", "final": true}`, ~0.1 s later. Or `{"drop": true}`,
   when it isn't wanted any more.

A lost connection doesn't end the recording. Within 2 minutes connect again with
`{"session": "<the same>"}`: the answer's `have` is how many bytes came, send the rest from there; the
text so far, or the final one, comes at once. So the app keeps its audio until the final text. Code
`gone`: steno doesn't have this recording any more (it was restarted); send all of it as a new one.

Codes: `bad_request`, `gone`, `taken` (another connection goes on with this session), `busy` (8 at
once for an app), `dropped` (a revoked key, steno stopping), `engine` (recognition failed, twice).
After an hour a stream ends by itself, with its text.

Now and then steno says `{"have": n}`, how much came. An app stays 1 MB ahead of it at most, or its
connection may be cut.

The same connection does two more things, for clients that have only it (through the relay):
`{"status": true}` is answered with `{"engine": "ready"}`; after `{"file": true}` the bytes
of a file go in binary messages, then `{"end": true}`, and the final text comes. A lost connection
ends a file.

## From outside, through the relay

`wss://<relay>/v1/app?id=<mac id>`, a WebSocket with binary messages only. First the handshake
(`tunnel.go` has the keys), then the same conversation as above, encrypted: a byte 0 (text) or 1
(binary) and the message; the first one also has `"key"`. The app needs only its link,
`steno://<relay>/<mac id>/<the Mac's key>#<app's key>`. The relay sees who's connected, when and how
much, not what. Close codes: 4404 the Mac is offline, 4429 too many connections. The relay asks the
Mac for a sign of life every 5 s and whenever an app connects, so a sleeping Mac shows in 3 s.

`swift/` is the client; write another only for another language.

## POST /v1/transcribe

The body is the file, any format ffmpeg reads, video too (without ffmpeg: what macOS reads, so no .webm or .mkv); up to 4 GB and 4 hours. Legacy `Steno-Terms` headers and WebSocket `terms` lists (strings or objects with `write` and optional `heard`) are validated and ignored. The answer:
`{"text": "...", "seconds": 61.2, "model": "..."}`, an hour's recording in under a minute. Codes: `audio`, `engine`,
`bad_request`. An app that hangs up cancels it.

```sh
curl -H "Authorization: Bearer $KEY" --data-binary @talk.m4a http://127.0.0.1:8190/v1/transcribe
```

### VoiceKey profile

With the Mac profile enabled (see recognition.md), use a dedicated key named `voicekey`.
The Swift client and protocol are unchanged. Show raw streaming updates, then replace the
whole preview with the final text (the VoiceKey proofreader can change earlier sentences).
Allow up to 25 seconds extra after recognition. Files get the same final processing.
Keep the full pairing link in Keychain and out of logs and builds. Revoke with
`steno app revoke voicekey`.
