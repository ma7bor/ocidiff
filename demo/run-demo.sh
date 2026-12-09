#!/usr/bin/env bash
# The README demo: the same OCI bundles through runc, crun and youki, rootless.
#   OCIDIFF     ocidiff binary (default: ocidiff on PATH)
#   DEMO_PAUSE  seconds between steps (record.sh sets it)
set -euo pipefail
bin=${OCIDIFF:-ocidiff}
pause() { sleep "${DEMO_PAUSE:-0}"; }
say() { printf '\n\033[1;36m# %s\033[0m\n' "$*"; pause; }
show() { printf '\033[1;32m$\033[0m %s\n' "$*"; sleep 0.6; }

say "110 small variations of one OCI config.json"
show "ocidiff -list | head -5"
"$bin" -list | head -5 || true  # head closes the pipe early
pause

say "Run three of them through runc, crun and youki, and compare what each container got"
show "ocidiff -run 'dummy0/100|swap < limit|tmpfs ro,rw'"
"$bin" -run 'dummy0/100|swap < limit|tmpfs ro,rw'
