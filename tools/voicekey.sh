#!/bin/sh
# Enable the VoiceKey proofreading profile (DeepSeek V4.1 Flash 1214 via OpenRouter).
# Dedicated OpenRouter key: $STENO_STATE/openrouter_token (or STENO_OPENROUTER_TOKEN),
# falling back to ~/.openrouter_token.
set -eu
umask 077
state="${STENO_STATE:-$HOME/Library/Application Support/steno}"
dir="$state/voicekey"
mkdir -p "$dir"
touch "$dir/enabled"
echo "VoiceKey profile enabled in $dir"
echo "Optional dedicated OpenRouter key: $state/openrouter_token (fallback: ~/.openrouter_token)"
