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

## English words

GigaAM writes them in Russian letters. `baseTerms` (`terms.go`) is Hegemon's list, for all apps. An app's
own terms are looked for by sound (`sounds.go`): both sides are brought to rough sounds and may differ by
13% of the length, less when an ending was taken off. 73 likely terms tried on all the user's
recordings: "дипсик" DeepSeek, "релей" Relay, "хоум бейс" homebase, "апи" API, no wrong replacement. Real
words that sound like a term would be replaced ("релей", if the app has the term Relay): that's what the
app asked for. What the sound doesn't find, `heard` says outright. The model itself gets no hints.
