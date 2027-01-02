#!/bin/sh
# Makes one film in one language: ./build.sh, ./build.sh it, ./build.sh en pi,
# ./build.sh en alone
# Needs Node 22 or later, Chrome and ffmpeg.
set -eu
cd "$(dirname "$0")"
lang=${1:-en}
if [ "$lang" = en ]; then ext=; else ext=.$lang; fi
case ${2:-} in
  pi|alone) film=$2. name=-$2 frames=frames-$2-$lang ;;
  "") film='' name='' frames=frames-$lang ;;
  *) echo "the films are the one of a server, pi and alone" >&2; exit 2 ;;
esac
voice=voice/narration.$film$lang.mp3

# The narration with a short hold before each step, so the viewer has a
# moment to look before the voice moves on: "holds" in the strings.
filter=$(node -e '
  global.window = {}; require("./strings." + process.argv[1] + ".js");
  let from = 0, f = "", l = "";
  const holds = window.STRINGS.holds;
  holds.forEach(([at, more], i) => { f += `[1:a]atrim=start=${from}:end=${at},asetpts=PTS-STARTPTS,apad=pad_dur=${more}[s${i}];`; l += `[s${i}]`; from = at; });
  console.log(`${f}[1:a]atrim=start=${from},asetpts=PTS-STARTPTS[s${holds.length}];${l}[s${holds.length}]concat=n=${holds.length + 1}:v=0:a=1,aresample=48000,loudnorm=I=-16:TP=-1.5:LRA=11,aresample=48000,apad[a]`);
' "$film$lang")

FILM=${2:-} FILM_LANG=$lang node render.mjs frames
ffmpeg -v error -y -framerate 30 -i "$frames/f%04d.png" -i "$voice" -filter_complex "$filter" \
  -map 0:v -map "[a]" -c:v libx264 -preset slow -crf 25 -tune animation -pix_fmt yuv420p -c:a aac -b:a 160k \
  -shortest -movflags +faststart "../how-to-install$name$ext.mp4"
ffmpeg -v error -y -i "$frames/f0060.png" -q:v 3 "../install$name-poster$ext.jpg"
rm -r "$frames"
