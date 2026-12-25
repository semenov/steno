# Other streaming models

What there was besides GigaAM on Dec 25, 2026. All numbers are published ones: nothing was run for this, and
installing or comparing these models isn't planned for now. Each table and list has its own recordings
and its own way of counting, so don't compare numbers between them. What was tried on real recordings, and why
GigaAM was chosen, is in [recognition.md](recognition.md).

If steno ever needs a second model, for English, the first to try is Nemotron Speech Streaming EN.

## English, open models

Average word errors on the Open ASR Leaderboard, unless said otherwise.

- **Nemotron Speech Streaming EN 0.6B** (NVIDIA, checkpoint of Mar 12, 2026, NVIDIA Open Model License):
  8.43% at 0.08 s of delay, 7.67% at 0.16 s, 7.07% at 0.56 s, 6.93% at 1.12 s. Writes punctuation and
  capitals itself. Officially for Linux and NVIDIA cards; for the Mac there are other people's MLX and Core ML
  versions.
- **Kyutai STT 2.6B en** (CC-BY-4.0): 6.4%, but 2.5 s of delay. There's an MLX version.
- **Voxtral Mini 4B Realtime 2602** (Mistral, Apache 2.0): 7.68% by the model's card, which doesn't say at
  what delay; other sources have 8.44 and 9.01%.
- **Confucius4-R2T2** (NetEase Youdao, Nov 2026, ~2B, English and Chinese): better than Nemotron 3.5 and other
  open streaming models in its authors' tests and in VoxNexus's. No version for the Mac was found; the
  license of the weights wasn't checked.
- **VoxNexus-ASR-v1** (Dec 2026, 24M for English, 28M for Chinese, pieces of 0.96 s): 9.0% in English.
  Commercial use takes a free registration.

## Other languages, open models

FLEURS, errors in %, the language given to the model:

| | Voxtral Realtime, 0.48 s | Nemotron 3.5 ASR Streaming 0.6B, 0.56 s |
|---|---|---|
| English | 4.90 | 7.99 |
| Spanish | 3.31 | 4.26 |
| Italian | 3.27 | 4.41 |
| Portuguese | 5.03 | 5.65 |
| German | 6.19 | 8.42 |
| French | 6.42 | 9.45 |
| Russian | 6.02 | 9.60 |
| Japanese | 9.59 | 11.91 |
| Korean | 15.74 | 7.18 |
| Chinese | 10.45 | 19.51 |

In Japanese, Korean and Chinese Nemotron's are errors in characters; Voxtral's unit isn't given.

- **Voxtral**: 13 languages, ~2.3 GB in 4-bit MLX. Already tried in Hegemon and turned down: it takes the
  start of Russian speech for English or loses it, is slower and takes 4-6 GB.
- **Nemotron 3.5** (June 2026, OpenMDW-1.1): 40 languages, 8 of them weakly. Up to ~1.5 GB of memory on a Mac
  in MLX, by the word of the port's author. By another source, the mlx-community builds always run at
  1.12 s of delay.

## Paid, in the cloud

Not for steno, where recognition is free and on the Mac.

Artificial Analysis, AA-WER Streaming, as of Dec 25, 2026: word errors in the final text, in %. The page
doesn't name the languages.

| | |
|---|---|
| Qwen-Audio-4-ASR-Streaming-Preview | 1.9 |
| Zoom Scribe V2.1 Pro Live | 2.2 |
| MAI-Transcribe-2-Streaming | 2.3 |
| Gemini Transcribe Live 1 | 2.4 |
| Grok Voice Transcribe 2.0 | 2.5 |
| ElevenLabs Scribe v3 Live | 2.7 |
| Meta Muse Voice Transcribe | 2.9 |
| Cartesia Ink-2 | 2.9 |
| AssemblyAI STT-3.7-Realtime-Agent | 3.0 |
| Voxtral Mini Transcribe RT 3 (0.96 s) | 3.1 |
| Deepgram Nova-3 | 4.2 |
| Speechmatics Linden 1 | 4.2 |
| Soniox v6 | 4.3 |
| Nemotron 3 ASR (1.12 s) | 5.2 |
| Gradium | 7.3 |

Pipecat's STT benchmark (Nov 23-26, 2026, 1000 short English phrases, only errors that change the meaning):
Gemini Transcribe Live 1 0.51%; Soniox v6 0.78%, the final text after 0.29 s. Its authors take a difference
under 0.25 points for none.

Prices of streaming, $ an hour:

- By the services' own pages: Soniox stt-rt-v6 0.12; ElevenLabs Scribe v3 Live 0.22; Deepgram Nova-3 0.29
  (one language) or 0.35 (many); AssemblyAI STT-3.7-Realtime 0.30, for agents 0.45; Speechmatics Linden 1
  0.30 (a special offer, usually 0.40); Cartesia Ink-2 0.40 on the Scale plan.
- By Artificial Analysis: Qwen-Audio-4 0.04; Meta Muse 0.18; Grok 0.20; Gemini Transcribe Live 1 0.38.

Qwen-Audio-4-ASR-Streaming-Preview, the first in Artificial Analysis's table, wasn't in the documentation of
Alibaba Cloud Model Studio on Dec 25. What's there is `qwen-audio-3.1-asr-flash-streaming`: Singapore and
Beijing, Russian and English, $0.93 per million input tokens and $0.70 per million output tokens, the first
million free in Singapore (prices from a retelling of the page: check them again). No open weights were found.

## Russian, mostly paid

Errors in words, in %. Each source has its own recordings: compare only within one.

**Live streaming** (open models are in the FLEURS table above). For paid services the only numbers found are
TypeWhisper's (PR #17, Nov 3, 2026; Common Voice, FLEURS, RuLS,
noise; how many of the clips are Russian isn't said): Soniox stt-rt-v6 5.4, v5 6.3. TypeWhisper ships Soniox
plugins itself, so it isn't quite a bystander. ElevenLabs Scribe v3 Live was tried in Hegemon and turned down
([recognition.md](recognition.md)).

**Files, not streaming:**

- TypeWhisper, the same PR: Soniox async v6 4.5, Reson8 Rumble-2-Flash 10.8. The source doesn't say in which
  mode: GPT-4o Transcribe 4.7, Groq whisper-large-v3-turbo 6.7, Parakeet Ultra on a Mac 7.1.
- Egor Sokolov (Oct 2026), dictation about IT in Russian with English words, one author's closed set, the best of
  the settings: OpenAI gpt-transcribe 4.65, gpt-4o-mini-transcribe 5.71, gpt-4o-transcribe 6.29, Google Chirp 3
  7.85, Deepgram Nova-3 10.30, GigaAM v3 E2E CTC 20.49. steno has GigaAM v4 and its own list of terms, which
  isn't in that test.
- vakovalskii (Aug 2026; the author has a gateway of their own with GigaAM):

  | | FLEURS | Audiobooks | Spontaneous speech (20 recordings) |
  |---|---|---|---|
  | GigaAM v3 | 4.50 | 6.57 | 6.95 |
  | Deepgram Nova-3 | 6.55 | 8.88 | 7.12 |

- Smolevich, a small set: ElevenLabs Scribe v3 1.0, Deepgram Nova-3 4.1, AssemblyAI STT-3.7 5.1.
- AssemblyAI's own claim: STT-3.7 4.6, on a set it doesn't name.

**Russian services:**

- Yandex SpeechKit, streaming: 0.1626 ₽ per 15 s with VAT, that is 0.65 ₽ a minute. No reliable numbers on
  accuracy were found.
- SaluteSpeech (Sber): by its page of prices, the API worked until Nov 30, 2026, packages haven't been sold to
  private persons since July 15, and the models are moving to cloud.ru.

## Sources

Nemotron:
- https://huggingface.co/nvidia/nemotron-speech-streaming-en-0.6b
- https://huggingface.co/nvidia/nemotron-3.5-asr-streaming-0.6b
- https://huggingface.co/aufklarer/Nemotron-3.5-ASR-Streaming-0.6B-MLX-bf16
- https://github.com/Neywa-Labs/mlx-audio/pull/1157

Voxtral:
- https://huggingface.co/mistralai/Voxtral-Mini-4B-Realtime-2602
- https://github.com/sacconazzo/audio-live-translation/issues/5
- https://github.com/T0mSIlver/localvoxtral/issues/907

Other open models:
- https://pinggy.io/blog/best_open_source_self_hosted_speech_to_text_models/
- https://arxiv.org/pdf/2609.15759 (Kyutai)
- https://arxiv.org/abs/2611.06043 (Confucius4)
- https://arxiv.org/abs/2612.14803 (VoxNexus)

Comparisons:
- https://artificialanalysis.ai/speech-to-text/streaming
- https://github.com/pipecat-ai/stt-benchmark
- https://github.com/Smolevich/stt-benchmarks
- https://github.com/TypeWhisper/typewhisper-benchmark/pull/17
- https://egorsokolov.ru/ai/asr-leaderboard/
- https://github.com/vakovalskii/stt-ru-benchmark
- https://www.assemblyai.com/blog/assemblyai-stt-3-7-research

Prices and languages:
- https://soniox.com/pricing
- https://docs.soniox.com/stt/concepts/supported-languages
- https://elevenlabs.io/pricing/api
- https://deepgram.com/pricing
- https://www.assemblyai.com/pricing
- https://www.speechmatics.com/pricing
- https://cartesia.ai/pricing
- https://aistudio.yandex.ru/docs/ru/speechkit/pricing.html
- https://developers.sber.ru/docs/ru/salutespeech/tariffs/legal-tariffs
- https://www.alibabacloud.com/help/en/model-studio/qwen-real-time-speech-recognition
- https://www.alibabacloud.com/help/en/model-studio/model-pricing
