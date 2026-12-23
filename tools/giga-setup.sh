#!/bin/sh
# Installs GigaAM v4 for steno: Python with PyTorch and the model, ~1.3 GB, into gigaam/ in the
# state folder. Needs uv and ffmpeg. Again: a fresh install. The versions are the ones that were
# compared (docs/recognition.md); from Hegemon's tools/giga-setup.sh.
set -e
D="${STENO_STATE:-$HOME/Library/Application Support/steno}/gigaam"
REV=323ca6982c2238f9a7dd728e769dce09e1bcb908
mkdir -p "$D/models"
uv venv --clear -p 3.12 "$D/venv"
uv pip install -p "$D/venv/bin/python" torch==2.16.0 torchaudio==2.11.1 numpy==2.5.5 \
  "gigaam[torch] @ git+https://github.com/salute-developers/GigaAM@$REV"
"$D/venv/bin/python" -I -c 'import gigaam, sys; gigaam.load_model("v4_rnnt", download_root=sys.argv[1], device="cpu")' "$D/models"
echo "installed in $D"
