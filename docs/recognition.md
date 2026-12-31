# Recognition

## The model

Sber's GigaAM v4 (`v4_rnnt`, streaming, 640 ms of future context), free, on this Mac's graphics chip, in
a Python process (`giga.py`, run by `giga.go`): ~2 GB, loaded by the first recording, ended after 3
idle hours (`idle_minutes` in `config.json`; new installations have 15). If the process dies or gives no answer for 15 s, a new one hears the whole recording again
and goes on, the shown text staying meanwhile; after a second failure the app gets `engine`. There is
no Whisper here, unlike in Hegemon: it would be another 1 GB and a text that rewrites itself.

Chosen in Hegemon on Dec 22, 2026 (`~/Dev/hegemon/docs/dictation.md` has all of it), on the user's own
recordings. Turned down there:

- OpenAI `gpt-live-transcribe`: ~1.0 s to a word, $0.017 a minute, the voice leaves the Mac.
- ElevenLabs Scribe v3 Live: rewrites all the time, writes every "э-э-э"; `no_verbatim` drops real words.
- Whisper large-v3-turbo: re-reads up to 20 s at every pass, so finished sentences kept changing.
- Voxtral Realtime 4B: takes the start of Russian speech for English or loses it, slower, 4-6 GB.
- Soniox wasn't tried: its least top-up is $10.

## Measured, Dec 23

- Text: all 43 of the user's GigaAM recordings (25 min) come out exactly as Hegemon wrote them.
- Delay, from a word's end to its text, 3 recordings at the pace of speech in 0.15 s pieces, 51 words:
  Hegemon's code 0.54 s on average (median 0.77, 90% within 1.18), steno 0.48 (0.73, 1.06). Few words,
  so call it the same. Shown text rewritten: never, in both. The ends of words are the model's own.
- From Stop to the final text: 0.10-0.12 s.
- With files being read all the while (31 words): 0.56 s against 0.54, and 0.21 s from Stop.
- Streams sent at once: ~70 times faster than speech. Files: ~90 times.

Through the relay (`steno.semenov.ai`, both ends on this Mac, `RealTests.swift`): the same text, each
piece 0.13 s later (0.09-0.19); the final text 0.2-0.4 s from Stop; connecting and a first answer
~0.3 s; a 21 s file in 1.1-1.5 s. From the user's
iPhone 16 Pro Max on Wi-Fi (Murmur, `~/Dev/murmur/NOTES.md`): connecting 0.29-0.52 s, each text 0.09 s
later than on the Mac (90% within 0.15), the final text 0.22 s after the end. Not measured: mobile
internet, a network change in the middle.

## Files are read differently

The same loaded model can see a whole piece at once, not just 0.64 s ahead (`whole` in `giga.py`). Files
go this way, in pieces of 10-20 s cut at the quietest moment (`cutPiece`), one at the model at a time, so
that somebody dictating isn't held back. Against OpenAI's texts of Dec 22, on the 14 recordings with no
TV: 10.8% of words differ, streaming 12.3%. Where they differ it's more often right ("попробую", not
"попробовать"; streaming once wrote "Do I need to" for "у нас сейчас"), though a few words are worse.
It also hears the TV better, and files don't go through the gate: how loud the voice is in a file isn't
known. With the TV's recordings counted in, it looked worse than streaming (30% against 19.5%): the
extra words were the TV's.

## The voice gate (`gate.go`)

As in Hegemon. The user's TV was written down as their words when they stopped to think. Their voice is
at -30...-45 dB, the TV at -57...-68, the line at -50. 0.3 s before a voice and 0.8 s after it go too,
then 1 s of pure silence (the model writes a word ~1 s after it's said, and only while sound comes); the
first 0.2 s doesn't open it (the tap clicks); with no voice at all everything goes at the end. A word
missing? Look at its loudness first. `session.attempt` runs the gate as if more was to come before it
says it's the end: otherwise a recording that's all there already loses the silences and reads
differently (24 of 43 did).

## Raw transcripts (Dec 27)

Streams (live and final), files and saved transcripts use GigaAM's own spelling and punctuation.
Only surrounding whitespace is trimmed. After comparing dictation in Steno Lab we removed both the
built-in substitutions and app-specific spelling and sound matches. They could rewrite ordinary
words and names that GigaAM had transcribed correctly. Legacy hints still pass through protocol
validation. The voice gate is unchanged. Steno Lab keeps its comparison switch, off by default.

## VoiceKey only

On the user's Mac the authenticated app named `voicekey` has a separate profile. Enable
with `tools/voicekey.sh` (creates `voicekey/enabled` under the state directory). Remove
`voicekey/enabled` to disable the whole profile for new sessions.
This setting is independent of legacy `app keep`. Do not enable legacy keep for VoiceKey.
The profile takes priority over it. Other apps still get raw GigaAM transcripts without
any external API calls.

After GigaAM finishes locally, VoiceKey sends only the recognized text (audio stays on this Mac)
to OpenRouter (`https://openrouter.ai/api/v1/chat/completions`, model `deepseek/deepseek-v4.1-flash-1214`,
`reasoning: {"enabled": false}`, `temperature: 0`, `usage: {"include": true}`, up to 3 attempts on 5xx).
Provider routing is hard-pinned to fast, non-retaining FP8 endpoints (`deepinfra/fp8`, `parasail/fp8`,
`doubleword/fp8`, `particle-ai/us`, `morph/fp8` in both `order` and `only`, with `allow_fallbacks: false`,
`quantizations: ["fp8"]`, `data_collection: "deny"`, and `max_price: {"prompt": 0.20, "completion": 0.40}`
USD/1M tokens) so requests never spill into expensive tiers (`/fast`, `/priority`, $1–$3.65/M) or
degraded FP4/unverified providers. DeepSeek V4.1 Flash 1214 was chosen over V4 Flash 0731 (Dec 31, 2026)
because the price delta is negligible (~$0.04–$0.07 vs ~$0.045 per 1,000 dictations) while 4.1 Flash 1214
is significantly newer, faster, and cheaper than the earlier `deepseek/deepseek-v4.1-flash` snapshot.
OpenRouter key lookup order: `STENO_OPENROUTER_TOKEN` env var, then
`~/Library/Application Support/steno/openrouter_token` (or `$STENO_STATE/openrouter_token`),
falling back to `~/.openrouter_token`.

The input is the whole current dictation, up to 12,000 characters, with a 25-second timeout.
Longer inputs, missing keys, timeouts and API errors fall back safely to GigaAM.
The proofreading prompt removes Russian filler words and verbal crutches («как бы», «это самое»,
«ну», «типа», «короче», «вот», «в общем», «э-э», etc.) and lightly smooths spoken phrasing while
preserving meaning, emotional coloring, and profanity uncensored.
Deterministic Go guardrails (`voicekey_check.go`) allow filler removal, light phrasing/connector
smoothing, local word-order cleanup, spelling, punctuation, cross-alphabet tech terms, and
immediate/delayed similar-sounding self-corrections 1–6 sentences back, while guarding against
answers to questions, invented content, dropped thoughts, deleted emphatic repetitions, censored or
deleted profanity, and changed numbers or negations. A final single period is removed even on
fallback (preserving `...`, `…`, `!` and `?`).

Every OpenRouter call logs usage and cost (in USD and cents / fractions of a cent) to
`~/Library/Logs/steno.log` (`voicekey llm: status=... model=... provider=... prompt_tokens=... completion_tokens=... total_tokens=... cost_usd=... cost_cents=... duration_ms=...`).
Under `~/Library/Application Support/steno/voicekey/archive-v1/`, UTC time and session ID
join the 16 kHz mono PCM WAV and JSON (`raw`, `text`, `status`, `duration_ms`, optional `error`,
`request`, `answer`, and `usage` with model, provider, tokens, `cost_usd`, `cost_cents`, `duration_ms`;
never keys or authorization headers). Files use decoded audio. Dropped sessions with audio are
retained too. Before writing each pair, oldest matching pairs are removed until they fit in 2 GiB
of file contents. Earlier recordings are not part of this quota.
