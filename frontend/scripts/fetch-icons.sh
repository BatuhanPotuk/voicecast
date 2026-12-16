#!/bin/sh
# Downloads the icons the interface uses from the Iconify API (Phosphor set,
# MIT license) so the app works offline. Add a name below and run the script.
set -eu

ICONS="
microphone-fill
stop-fill
play-fill
pause-fill
skip-back-fill
skip-forward-fill
upload-simple
export
folder-simple
waveform
user-sound
users-three
magic-wand
trash
x
check
caret-left
pencil-simple
git-merge
film-strip
music-notes
headphones
sliders-horizontal
arrow-counter-clockwise
warning-circle
circle-notch
file-audio
file-video
speaker-high
gear-six
plus
arrows-left-right
file-text
caret-down
file-zip
link
magnifying-glass
"

list=$(printf '%s' "$ICONS" | grep . | paste -sd, -)
out="$(dirname "$0")/../src/lib/icons.json"
curl -fsS "https://api.iconify.design/ph.json?icons=$list" -o "$out"
echo "wrote $out"
