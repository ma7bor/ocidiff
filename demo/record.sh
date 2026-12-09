#!/usr/bin/env bash
# Records demo/run-demo.sh as an asciinema cast and, with agg, the README GIF.
# Needs asciinema (pipx or uv tool install asciinema) and agg
# (https://github.com/asciinema/agg/releases). Rootless: no sudo.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
export PATH="$HOME/.local/bin:$PATH"
out=${1:-$here/ocidiff-demo}
export DEMO_PAUSE=${DEMO_PAUSE:-2}
asciinema rec --overwrite --cols 140 --rows 40 \
  --title "ocidiff: where runc, crun and youki disagree" \
  -c "clear && bash $here/run-demo.sh && sleep 5" "$out.cast"
python3 "$here/trim-cast.py" "$out.cast"
command -v agg >/dev/null && agg --font-size 14 "$out.cast" "$out.gif" && echo "wrote $out.gif"
