#!/bin/sh
# Rewrites a vhs GIF at 10 frames a second, dropping the frames that repeat
# the one before and the colours a terminal does not use.
set -eu
tmp="$1.tmp.gif"
trap 'rm -f "$tmp"' EXIT
ffmpeg -v error -y -i "$1" -vf "fps=10,mpdecimate=hi=64:lo=32:frac=0.0005,split[a][b];[a]palettegen=max_colors=64:stats_mode=full[p];[b][p]paletteuse=dither=none:diff_mode=rectangle" -fps_mode vfr "$tmp"
mv "$tmp" "$1"
