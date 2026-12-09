#!/usr/bin/env bash
# sync.sh — Deploy this repo's OrcaSlicer presets to every OrcaSlicer install.
#
# The repo is the source of truth for the IVI 3D presets under orcaslicer/.
# After changing ANY profile or setting there, run this script. It installs
# the presets locally and on the remote build host, runs each machine's
# install.sh (G-code sync, bundle bump, .opc cache purge), and verifies that
# every installed JSON is byte-for-byte identical to the repo copy.
#
# See .claude/skills/orcaslicer-profile-sync/SKILL.md.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

REMOTE_HOST="${ORCA_REMOTE_HOST:-glenn-OMEN-875}"
REMOTE_REPO="${ORCA_REMOTE_REPO:-src/github.com/gmlewis/ivi-bridge}"

PROFILE_DIRS=(process machine filament)

# Stale GUI-created duplicates that install.sh removes. The preset pickers must
# show exactly one machine preset, two filament presets, and three process
# presets; if any of these come back, the deployment is wrong.
OBSOLETE_PRESETS=(
  "machine/IVI 3D 0.3 nozzle - Copy.json"
  "machine/IVI 3D 0.3 nozzle - Copy.info"
  "filament/IVI3D Generic PLA - Copy.json"
  "filament/IVI3D Generic PLA - Copy.info"
)

fail() { echo "ERROR: $*" >&2; exit 1; }

# ---------------------------------------------------------------- local install
echo "==> Installing presets locally"
"$SCRIPT_DIR/install.sh"

if [[ "$(uname -s)" == "Darwin" ]]; then
  LOCAL_USER="$HOME/Library/Application Support/OrcaSlicer/user/default"
else
  LOCAL_USER="$HOME/.config/OrcaSlicer/user/default"
fi

if pgrep -f "OrcaSlicer.app/Contents/MacOS/OrcaSlicer" >/dev/null 2>&1; then
  echo "WARNING: OrcaSlicer is running locally; restart it to load the updated/removed presets."
fi

# --------------------------------------------------------------- remote install
echo
echo "==> Checking SSH to $REMOTE_HOST"
ssh -o BatchMode=yes -o ConnectTimeout=15 "$REMOTE_HOST" true \
  || fail "cannot SSH to $REMOTE_HOST (Tailscale/keyless SSH unavailable)"

echo "==> Syncing $(basename "$SCRIPT_DIR")/ to $REMOTE_HOST:$REMOTE_REPO/orcaslicer/"
rsync -az --exclude '.DS_Store' \
  "$SCRIPT_DIR/" "$REMOTE_HOST:$REMOTE_REPO/orcaslicer/" \
  || fail "rsync to $REMOTE_HOST failed"

echo "==> Installing presets on $REMOTE_HOST"
ssh -o BatchMode=yes "$REMOTE_HOST" \
  "cd \"\$HOME/$REMOTE_REPO/orcaslicer\" && ./install.sh" \
  || fail "remote install.sh failed on $REMOTE_HOST"

# -------------------------------------------------------------------- verify
echo
echo "==> Verifying local install"
for d in "${PROFILE_DIRS[@]}"; do
  for f in "$SCRIPT_DIR/$d"/*.json; do
    [[ -e "$f" ]] || continue
    b="$(basename "$f")"
    cmp -s "$f" "$LOCAL_USER/$d/$b" || fail "local mismatch: $d/$b"
  done
done
for p in "${OBSOLETE_PRESETS[@]}"; do
  [[ -e "$LOCAL_USER/$p" ]] && fail "obsolete preset still present (local): $p"
done
echo "local install verified (canonical presets only)"

echo "==> Verifying remote install"
ssh -o BatchMode=yes "$REMOTE_HOST" 'bash -s' <<'REMOTE' || fail "remote verification failed"
set -euo pipefail
REPO="$HOME/src/github.com/gmlewis/ivi-bridge"
ORCA="$HOME/.config/OrcaSlicer/user/default"
for d in process machine filament; do
  for f in "$REPO/orcaslicer/$d"/*.json; do
    [[ -e "$f" ]] || continue
    b="$(basename "$f")"
    cmp -s "$f" "$ORCA/$d/$b" || { echo "remote mismatch: $d/$b"; exit 1; }
  done
done
for p in \
  "machine/IVI 3D 0.3 nozzle - Copy.json" \
  "machine/IVI 3D 0.3 nozzle - Copy.info" \
  "filament/IVI3D Generic PLA - Copy.json" \
  "filament/IVI3D Generic PLA - Copy.info"; do
  [[ -e "$ORCA/$p" ]] && { echo "obsolete preset still present (remote): $p"; exit 1; }
done
echo "remote install verified (canonical presets only)"
REMOTE

echo
echo "Done. Restart OrcaSlicer on this machine and on $REMOTE_HOST if either is open."
