#!/bin/sh
# Makes the film of one language: ./build.sh, ./build.sh it, STORY=1 ./build.sh
set -eu
cd "$(dirname "$0")"
lang=${1:-en}
strings=strings.$lang.js
value() { sed -n "s/^  $1: \([0-9.]*\),.*/\1/p" "$strings"; }
duration=$(value duration)
poster=$(value poster)
voice=$(sed -n 's/^  narration: "\(.*\)",$/\1/p' "$strings")
if [ "$lang" = en ]; then ext= dash=; else ext=.$lang dash=-$lang; fi
if [ -n "${STORY:-}" ]; then ext=-story$ext dash=$dash-story; fi

FILM_LANG=$lang node render.mjs frames
ffmpeg -v error -y -framerate 30 -i "frames$dash/f%04d.png" -i "$voice" \
  -filter_complex "[1:a]aresample=48000,loudnorm=I=-16:TP=-1.5:LRA=11,aresample=48000,apad=whole_dur=$duration[a]" \
  -map 0:v -map "[a]" -c:v libx264 -preset slow -crf 20 -pix_fmt yuv420p -c:a aac -b:a 160k \
  -t "$duration" -movflags +faststart "../how-it-works$ext.mp4"
if [ -z "${STORY:-}" ]; then
  ffmpeg -v error -y -ss "$poster" -i "../how-it-works$ext.mp4" -frames:v 1 -q:v 3 "../poster$ext.jpg"
fi
rm -r "frames$dash"
