#!/bin/bash
# Cuts the iPhone App Preview from a simulator recording of demo mode.
#
#   ./release/appstore/make-preview.sh raw.mov out.mp4
#
# Record with:  xcrun simctl io <udid> recordVideo --codec=h264 raw.mov
# while walking library -> album -> Play -> Now Playing -> favourite ->
# Search "wild" -> Request -> Requests. The segment and caption times
# below fit the take used for 1.0; a new take needs them retimed.
#
# Output matches what App Store Connect takes for 6.9" iPhones: 886x1920,
# H.264 High, 30 fps, with a silent stereo AAC track, 15-30 s long.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
RAW="${1:?raw recording}"
OUT="${2:?output .mp4}"
CAPS="$(mktemp -d)"
trap 'rm -rf "$CAPS"' EXIT

# start|end pieces of the take to keep, in order. Leave out dead time (a
# keyboard left open, a slow load) by splitting where two frames match.
SEGMENTS=(
  "1.0|27.5"
)

# caption | start | end, in the finished video's time.
CAPTIONS=(
  "Your music, your server|0.3|5.2"
  "Every album, up close|5.6|9.1"
  "Made for listening|9.5|13.1"
  "Find it in seconds|14.4|20.1"
  "Ask for an album|20.6|26.3"
)
# Over the status bar: the clock and battery say nothing about the app, and
# everything below it is the app. The status bar itself is painted over in the
# app's background colour (the drawbox above) so the caption stands alone.
CAPTION_Y=-14

inputs=(-i "$RAW")
# The simulator only writes a frame when the screen changes, so make the
# frame rate constant before cutting: trimming a variable-rate stream jumps to
# the next frame that exists, which can be seconds later.
n_seg=${#SEGMENTS[@]}
graph="[0:v]fps=30,split=$n_seg"
for k in $(seq 0 $((n_seg - 1))); do graph+="[r$k]"; done
graph+=";"
joined=""
for k in $(seq 0 $((n_seg - 1))); do
  IFS='|' read -r s_start s_end <<<"${SEGMENTS[$k]}"
  graph+="[r$k]trim=start=$s_start:end=$s_end,setpts=PTS-STARTPTS[s$k];"
  joined+="[s$k]"
done
graph+="${joined}concat=n=$n_seg:v=1:a=0,scale=886:-2:flags=lanczos,crop=886:1920,format=yuv420p,drawbox=x=0:y=0:w=iw:h=104:color=0x0C0B0E:t=fill[v0];"

i=0
for entry in "${CAPTIONS[@]}"; do
  IFS='|' read -r text start end <<<"$entry"
  png="$CAPS/$i.png"
  swift "$HERE/caption-card.swift" "$text" "$png" 886
  dur=$(echo "$end - $start" | bc)
  out_fade=$(echo "$dur - 0.3" | bc)
  inputs+=(-loop 1 -framerate 30 -t "$dur" -i "$png")
  n=$((i + 1))
  graph+="[$n:v]format=rgba,fade=t=in:st=0:d=0.3:alpha=1,fade=t=out:st=$out_fade:d=0.3:alpha=1,setpts=PTS-STARTPTS+$start/TB[c$i];"
  graph+="[v$i][c$i]overlay=x=0:y=$CAPTION_Y:eof_action=pass:format=auto[v$n];"
  i=$n
done
graph="${graph%;}"

ffmpeg -v error -y "${inputs[@]}" \
  -f lavfi -i anullsrc=channel_layout=stereo:sample_rate=48000 \
  -filter_complex "$graph" -map "[v$i]" -map "$((i + 1)):a" \
  -c:v libx264 -profile:v high -level:v 4.0 -pix_fmt yuv420p -r 30 \
  -b:v 10M -maxrate 12M -bufsize 20M -preset slow \
  -c:a aac -b:a 256k -ar 48000 -ac 2 -shortest -movflags +faststart "$OUT"

ffprobe -v error -show_entries format=duration:stream=codec_name,width,height,r_frame_rate,sample_rate,channels -of compact "$OUT"
