# steno

Speech recognition on your own Mac, for your own apps: live text while you speak, or a whole file.
Russian with English words in it, by GigaAM v4; free, and nothing leaves the Mac.

From the sources (Go), on a Mac with Apple's chip and macOS 14 or later:

```sh
make install && steno setup      # the model and its Python, 660 MB to download, 1.2 GB on the disk
steno app add my-app             # prints the app's key
```

Without the sources it's one command, no Homebrew, uv, ffmpeg or password ([more](docs/install.md)):

```sh
curl -fsSL https://github.com/semenov/steno/releases/latest/download/install.sh | sh
```

For apps on other devices: a relay (`relay/`, deployed with homebase), then `steno relay wss://...`. It
carries only what it can't read.

[Installing](docs/install.md) · [Swift package](swift/README.md) · [How apps talk to it](docs/protocol.md) · [how it recognizes](docs/recognition.md)
