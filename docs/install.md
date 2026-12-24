# Installing

One command puts everything on a Mac that has neither the sources nor Go, uv, ffmpeg, git or
Homebrew. No password, no questions. Built Dec 24, 2026; **nothing is published yet**, so `<base>` below
is an address the user still has to choose (`releases` in `update.go`, `STENO_BASE` for `tools/release.sh`).

```sh
curl -fsSL <base>/install.sh | sh -s -- --json --app hegemon --key-file ~/.config/hegemon/steno.key
```

The script fetches the program (3.4 MB), checks its SHA-256 and runs `steno setup` with the options given.
Its first word can also be `check`, `status` or `remove`. Afterwards the program is
`~/.local/bin/steno` (not always in the PATH: call it by its full path); if there's no such file,
steno isn't installed.

## For an app that installs it

With `--json` every line of the output is an object; read lines, ignore unknown events and fields.
Bytes everywhere. The exit code is 0 when it worked, 1 when not. `error` is for people, in English;
`code` is for the app's own words.

### `check --json`: will it do, what does it take. Installs nothing. One line

```json
{"ok":true,"problems":[],
 "mac":{"chip":"Apple M3 Max","macos":"27.2.1","memory":38654705664,"disk_free":229239320576},
 "needs":{"macos":"14","download":659564251,"download_all":659564251,"disk":1163475813,"disk_meanwhile":1651214634,
          "memory_idle":20971520,"memory_working":2147483648,"memory_peak":3565158400}}
```

`download` is what's still to come (less after a stopped installation), `disk_meanwhile` what must be free
now, `disk` what stays taken. With `"ok":false` (exit code 1) `problems` has `{"code","error"}`: `intel`,
`macos`, `memory` (under 8 GB), `disk`; the script adds `offline`, `checksum`, and on an Intel Mac or an
old macOS answers by itself, without `mac` and `needs`.

### `setup --json [--app <name> --key-file <file>]`

```json
{"event":"step","step":"check","n":1,"of":5}
{"event":"step","step":"download","n":2,"of":5}
{"event":"progress","step":"download","done":175286690,"total":659564251}
{"event":"step","step":"unpack","n":3,"of":5}
{"event":"progress","step":"unpack","done":400000000,"total":1163475813}
{"event":"step","step":"try","n":4,"of":5}
{"event":"step","step":"service","n":5,"of":5}
{"event":"done","version":"0.1.0","program":"/Users/me/.local/bin/steno","url":"http://127.0.0.1:8190"}
```

or, last: `{"event":"error","code":"offline","error":"Couldn't download torch: ..."}`. Progress comes twice a
second at most; steps with nothing to do are left out. The output ended with neither `done` nor `error`:
it was killed, or `install.sh` itself didn't come (`curl | sh` gives exit code 0 then).

Codes: those of `check`, and `offline` (after 5 tries, ~20 s, or longer when a server is silent), `checksum`,
`busy` (another setup, update or removal is going on), `port` (another program has 8190), `model` (it didn't
start on this Mac), `service` (launchd), `interrupted` (SIGTERM, SIGINT, SIGHUP), `usage`, `failed`.

- **Stopped, killed, offline**: the same command goes on from the same byte. To stop it: SIGTERM. To
  give up on it: `install.sh` with `remove --yes`.
- **Any number of times**: with everything in place it changes nothing and doesn't restart the service. So it's
  also how a second app gets in.
- **The key**: written to the file (mode 0600), never printed. A good key in it stays; otherwise there's a new
  one and the app's old one stops working. Later or alone: `steno app add <name> --key-file <file>`.
- macOS itself shows a notification that a background item was added; it can't be avoided.

### `status --json`. One line

```json
{"installed":true,"running":true,"setting_up":false,"version":"0.1.0","running_version":"0.1.0",
 "runtime":"2026-12-24","runtime_outdated":false,"disk":1174810624,"apps":["hegemon"],
 "program":"/Users/me/.local/bin/steno","url":"http://127.0.0.1:8190","log":"/Users/me/Library/Logs/steno.log"}
```

`setting_up`: a setup is going on, in whatever process. `downloaded` (bytes) is there when one stopped halfway.
`runtime` is the model with its Python; `by hand` is the user's own, which setup never touches. Exit code 0.

### `update --json [--check]`

`--check` only asks: `{"event":"done","version":"0.1.0","latest":"0.2.0","newer":true}`; the same answer
without `--check` when there's nothing newer. Otherwise setup's events follow, from the new program. The
old one works until the last step; its restart cuts a dictation going on. The model is downloaded again only when
the runtime's id changed. A steno built from the sources says code `dev`.

### `remove --yes --json`

`{"event":"done","freed":1186086912}`. The service, the program, the model, the log, **all** apps' keys and kept
recordings. Look at `apps` in the status first: others may use steno. Without `--yes`: code `confirm`. An
app's key file is the app's to delete. Only to put one app out: `steno app revoke <name>`.

## What it takes (measured Dec 24, M3 Max)

- Download 660 MB (the model 486, PyTorch 125, Python 23); the disk 1.2 GB; 1.65 GB free while installing.
  From nothing: about a minute on the user's line.
- Memory at rest 7-20 MB. While recognizing 1.7-2.1 GB, for a second or two of loading up to 3.4 GB. The model
  loads at the first recording (2-4 s, the sound isn't lost; the very first time after installing longer, 8 s for
  a whole file) and goes after 15 minutes without one (`idle_minutes` in `config.json`, written by setup where there
  is no config; the user's own steno has none and keeps it 3 hours). Seen to go, with `idle_minutes` 1.
- Processor: 16-26% of one core while dictating.
- The texts of 40 of the user's recordings are the same, letter for letter, as with the copy set up by hand.

Not tried: a Mac other than this one, 8 GB of memory, macOS 14-26. macOS 14 is what PyTorch's file asks for.

## Why so

- **Not Homebrew.** Many don't have it, and putting it there needs an administrator's password and Apple's
  command line tools. A formula can't bring the model anyway (its build has no network, see Crosstalk's formula:
  the rest comes at the first run), says nothing an app could show, and would be a second way to update. A
  formula with the program alone can be added to `semenov/homebrew-tap` later.
- **Not uv either, though it was used before.** steno downloads what uv would: a standalone Python, 21 wheels and the
  model, each named in `runtime/runtime.json` with its size and SHA-256. So progress is in bytes, a stopped
  file goes on, nothing changes under us, and git (which opens a window on a new Mac) isn't called. gigaam and
  antlr4 have no wheels: ours are inside the program (`runtime/*.whl`, MIT and BSD, installed with their licences).
  onnx and onnxruntime are left out: gigaam imports them only to export models.
- **ffmpeg isn't needed.** Dictation never used it. Files are read by macOS's `afconvert` when there's no
  ffmpeg (`decode.go`): wav, mp3, m4a, flac, ogg, aiff, caf, mp4, mov. Only .webm and .mkv want ffmpeg.
- The new runtime is unpacked beside the old one (`gigaam.new`), loads the model once, then takes its place.

A new version of a package or model: `tools/runtime-lock.py` (change `ID` too), then an installation into a scratch
`STENO_STATE` and `TestReal` against the old copy.

## A release

`tools/release.sh 0.1.0` makes `dist/`: `steno-macos-arm64.zip`, `install.sh`, `latest.json`; and prints the
command that publishes them. To try one without publishing: `STENO_BASE=http://127.0.0.1:8193`, serve `dist/` there,
and run with `STENO_STATE`, `STENO_PORT` and `STENO_RELEASES` set. The repository is private, so its own releases can't be
downloaded by others: it's opened, or the files go to a public one.

**Apple.** For this way neither a certificate nor notarization is needed: macOS checks a program only if it
came through a browser or the like (the quarantine mark), and `curl` and steno leave none. Go's own signature is enough to
run. Still worth having: then Login Items shows the developer's name, and the file works when downloaded by a browser.
It needs, of the user, once: the Apple Developer Program ($99 a year), a "Developer ID Application" certificate (Xcode, Settings, Accounts, Manage Certificates; now there's only
"Apple Development", which isn't for that), and `xcrun notarytool store-credentials steno` with an app-specific password.
`tools/release.sh` then signs and notarizes by itself. That part hasn't been run.
