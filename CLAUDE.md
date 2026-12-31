# steno

Speech recognition of the user's own, on this Mac, for their different apps. Split out of Hegemon
(`~/Dev/hegemon`), where dictation began, on Dec 23, 2026. This file is what every session needs; the
reasons and measurements are in `docs/`, read the topic's file before changing anything in it:

- `docs/recognition.md`: GigaAM, the voice gate, terms, files; what was measured and turned down.
- `docs/protocol.md`: how apps talk to steno, on the Mac and through the relay (`tunnel.go`, `relay/`).
- `docs/install.md`: installing on anybody's Mac with one command, its output for apps, releases.
- `docs/models.md`: other streaming models, open and paid, by published numbers (Dec 25), not our tests.
- `swift/README.md`: the Swift package.

## Decided with the user

- One background service on the Mac holds the model (~2 GB), loaded once for all apps. Apps on the
  Mac, Hegemon included, call it locally, without the relay.
- A small relay of its own, deployed with Homebase (`~/Dev/homebase`; `~/Dev/hegemon/relay/homebase.toml`
  is an example) to the server the user already has. It passes only encrypted audio and text and
  can't read them.
- For apps: streaming with live text, and a whole file. A key for each app, which can be revoked. A
  small Swift package as the client. Return raw GigaAM text by default. Legacy term hints are ignored.
- VoiceKey alone opts into DeepSeek V4.1 Flash 1214 (`deepseek/deepseek-v4.1-flash-1214`)
  proofreading via OpenRouter (reasoning disabled, pinned FP8 providers with `only`,
  `allow_fallbacks: false`, `max_price`, and `data_collection: "deny"`; audio stays on this Mac)
  and a separate rotating archive on this Mac (`docs/recognition.md`). Its app key is managed by the
  VoiceKey project; its OpenRouter key can be set separately in
  `~/Library/Application Support/steno/openrouter_token` or `STENO_OPENROUTER_TOKEN` (falling back
  to `~/.openrouter_token`).
- Recordings are kept only for apps where that's turned on; off by default.
- If the Mac is asleep or offline, apps get a clear error quickly, so they can say so or use
  on-device recognition.
- The microphone, the dictation panel and the typing effect stay in Hegemon.

## Rules

- Recognition is free and on this Mac: no paid speech services, in tests either.
- The user's recordings and anything from their chats never go to an outside service.
- Don't play test audio through the speakers.
- Don't change anything in `~/Dev/hegemon`; its own chat works there. Don't stop or restart the
  running `hegemon serve`, its GigaAM process or its whisper-server (port 8188): the user dictates
  through them every day.
- `~/Library/Application Support/hegemon` is read only: `gigaam` (the model), `models` (Whisper),
  `dictations/<day>/` (the user's recordings with their texts, for tests).
- Ask before anything that costs money or changes DNS, and before the relay's first deploy (say the
  address).

## Steps

1. The local service, tested on the user's recordings. Done Dec 23.
2. The relay and the Swift package. Done Dec 23: `wss://steno.semenov.ai`.
3. The first client: Murmur (`~/Dev/murmur`), done in its own chat on Dec 23; the user
   tried it on their iPhone and is content.
4. Hegemon switches over last: handed to its own chat on Dec 23.

5. One command installs it on another person's Mac (`docs/install.md`): built Dec 24,
   0.1.0 is published in the repo's releases. Hegemon's button for it is made in Hegemon's chat.

steno has its own copy of the model (cloned from Hegemon's on Dec 23; the user agreed).

## Working on it

Go, no framework, one package; Python only for the model (`giga.py`, embedded).

```sh
make test                       # Go, relay and Swift, with a stand-in for the model, half a minute
STENO_WAVS='<folder>/*.wav' STENO_SPEED=0 go test -run TestReal -v    # the real model (real_test.go)
STENO_STATE=<scratch> STENO_PORT=8191 go run . serve                  # a scratch server
tools/release.sh 0.1.0                                                # a release in dist/, publishes nothing
make install && launchctl kickstart -k gui/$(id -u)/ai.semenov.steno  # the real one, 127.0.0.1:8190
```

The relay: `cd relay && homebase deploy` (the user's server; `STENO_MACS` is set there), then
`curl https://steno.semenov.ai/healthz`: `macs` must be 1. A deploy cuts recordings for a second or
two, the Swift client goes on by itself.

`STENO_STATE` moves everything: the state, the program, launchd's label, the plist and the log. Without
it `steno setup`, `install`, `update` and `remove` are about the user's real steno: never try them so.
The user's copy of the model was put in by hand (no `runtime.json` in `gigaam/`): `setup` leaves it alone.

State: `~/Library/Application Support/steno` (`apps.json`, `config.json`,
`identity.json`: a new one makes all apps' links useless; `giga.log`, `recordings/`). Log:
`~/Library/Logs/steno.log`. Commit after each finished change and push
(`origin`, github.com/semenov/steno, **public** since Dec 24: no keys, and nothing the user
said in a recording or a chat, in files or commit messages).
