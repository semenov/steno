#!/bin/sh
# Install the optional offline editor. No app credentials are needed here.
set -eu
umask 077
dir="${STENO_STATE:-$HOME/Library/Application Support/steno}/voicekey"
mkdir -p "$dir/model"
cd "$dir"
uv venv --allow-existing --python 3.12 env
uv pip install --python env/bin/python mlx-lm==0.32.2 mlx==0.33.0 transformers==5.27.1
repo=https://huggingface.co/mlx-community/DeepSeek-R1-0528-Qwen3-8B-4bit/resolve/b9b5af4fa18feb8cdbccdadf3aad2c83d0abbe51
for f in config.json tokenizer.json tokenizer_config.json special_tokens_map.json chat_template.jinja model.safetensors.index.json model.safetensors; do
    if [ ! -f "model/$f" ]; then
        curl -fL --retry 2 -C - -o "model/$f.part" "$repo/$f"
        mv "model/$f.part" "model/$f"
    fi
done
echo 'd1810144c1beafe5c73ef740a787e26d94efdd846da4a5b60cd9e69a82083474  model/model.safetensors' | shasum -a 256 -c -
echo '93d5fd6d2f8cf1172ac86cf982e2b88fa6732366b44dc1a32349379a54a6a044  model/tokenizer.json' | shasum -a 256 -c -
touch enabled
