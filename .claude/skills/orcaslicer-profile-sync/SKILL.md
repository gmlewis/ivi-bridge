---
name: orcaslicer-profile-sync
description: Use whenever any OrcaSlicer profile, preset, or setting in this repo is added, edited, or removed (anything under orcaslicer/). Installs the updated presets into the local OrcaSlicer app and copies them over Tailscale to glenn-OMEN-875, then verifies both installs.
---

# OrcaSlicer profile sync

This repository is the source of truth for the IVI 3D OrcaSlicer presets under
`orcaslicer/`. **A profile change is not finished until it is installed on every
OrcaSlicer instance the user slices with.**

## Trigger

Run this after any change to:

- `orcaslicer/process/*.json`
- `orcaslicer/machine/*.json`
- `orcaslicer/filament/*.json`
- `orcaslicer/install.sh` (install logic)

Documentation-only edits to `orcaslicer/README.md` do not need a sync, but
running it is harmless.

## Required action

Run the sync script:

```sh
/Users/glenn/src/github.com/gmlewis/ivi-bridge/orcaslicer/sync.sh
```

or, from the repo root:

```sh
./orcaslicer/sync.sh
```

The script:

1. Runs `orcaslicer/install.sh` for the **local** OrcaSlicer install
   (`~/Library/Application Support/OrcaSlicer` on macOS,
   `~/.config/OrcaSlicer` on Linux). This also syncs the start/end G-code into
   the `IVI 3D 0.3 nozzle - Copy` machine profile, bumps the system bundle
   version when present, and deletes the stale `IVI3D.opc` cache.
2. `rsync`s `orcaslicer/` to
   `glenn-OMEN-875:~/src/github.com/gmlewis/ivi-bridge/orcaslicer/` over
   Tailscale (keyless SSH, no password).
3. Runs the **remote** `install.sh`, which installs into
   `~/.config/OrcaSlicer` on that Linux host.
4. Verifies byte-for-byte that every repo JSON matches the installed JSON
   locally and remotely, and that the stale `- Copy` duplicates are gone. The
   canonical set is three process presets, one machine preset
   (`IVI 3D 0.3 nozzle - Tuned`), and two filament presets.

Then tell the user which presets changed and that they must restart OrcaSlicer
on each machine if it is open.

## Rules

- Do not skip the remote host; both machines are used for slicing.
- Do not hand-copy files with `scp`/`cp` outside this script. `install.sh`
  performs the G-code sync, bundle bump, and `.opc` cache invalidation that a
  plain copy misses.
- Never commit or push. The user runs all state-changing git commands.
- If `ssh glenn-OMEN-875 true` fails, report the connection error instead of
  silently syncing locally only.

## Verification

The script exits non-zero on a missing local OrcaSlicer, failed SSH, rsync
failure, failed remote install, or any file mismatch. Its final lines print
`local install verified` and `remote install verified`.
