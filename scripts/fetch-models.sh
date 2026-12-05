#!/bin/sh
# Fetches the models into $1 (default ~/.local/share/neoskkd) and checks them.
#   shuntelligence Open v1 (MIT; the clean dictionary: Mozc BSD-3-Clause / IPAdic, MIT)
#   ZENZ=1: sweet-zenz-v1.2-small (CC BY-SA 4.0) for the zenz backend
set -eu
dir=${1:-$HOME/.local/share/neoskkd}
mkdir -p "$dir"
cd "$dir"
get() { # get FILE URL SHA256
	if [ ! -f "$1" ]; then
		curl -fL -o "$1.part" "$2"
		mv "$1.part" "$1"
	fi
	echo "$3  $1" | shasum -a 256 -c -
}
r=https://github.com/shuntilettuce/Japanese-IME-for-HarmonyOS-next/releases/download/shuntelligence-open-v1
get kkc_lex_clean.bin $r/kkc_lex_clean.bin d39c3ac8ed890d4fe81723d318cc26abd204eedd169de7fa11f3af8e7247dfb5
get kkc_variants_clean.tsv $r/kkc_variants_clean.tsv ea3d41dc049f7b84a93e6d2a843db5655bc336650f61ef5f2b33d317f2749fb4
get shuntelligence-open-S9.bin $r/shuntelligence-open-S9.bin 38bb28a57010e73b3f45db02c40fe0527c091139f89f083d01c78f19d5999dca
get LICENSE-shuntelligence.txt $r/LICENSE.txt cf3038aa495ce310cf1023da61b6b50d186efadec54bee765b122bcd60f1b8d1
if [ "${ZENZ:-}" ]; then
	get sweet-zenz-v1.2-small-Q8_0.gguf https://huggingface.co/haruuuuu-1256/sweet-zenz-v1.2-small-gguf/resolve/main/ggml-model-Q8_0.gguf \
		1d2c4ce15ef2d097e7ede009457164d2173b74b4646c5141c1c48e720fe1776f
fi
