# steno

Speech recognition on your own Mac, for your own apps: live text while you speak, or a whole file.
Russian with English words in it, by GigaAM v4; free, and nothing leaves the Mac.

```sh
tools/giga-setup.sh      # the model, 1.3 GB (needs uv and ffmpeg)
make install && steno install
steno app add my-app     # prints the app's key
```

[How apps talk to it](docs/protocol.md) · [how it recognizes](docs/recognition.md)
