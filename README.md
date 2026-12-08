# ivi-bridge

![ivi-bridge mascot
The Go gopher was designed by Renee French.
The design is licensed under the Creative Commons 4.0 Attribution license.](assets/ivi-bridge-mascot.png)

Zero-dependency Go bridge (Wi-Fi + USB Marlin serial), tuned OrcaSlicer profiles,
native desktop control panel (`gpuix-svelte` + Bun), and native Android app
(Kotlin + Jetpack Compose) for the **IVI Closed-Loop Delta 3D Printer**.

Multiple clients — OrcaSlicer on macOS/Linux, desktop `ivi-control-panel` on
macOS/Linux, and Android phones/tablets over LAN or Tailscale — can all connect
concurrently to a single `ivi-bridge` instance with zero port conflicts.

Note that this project was written by Gemini 4 Neon with my guidance.

## Architecture

```text
  OrcaSlicer (macOS / Linux)  ──┐
  ivi-control-panel (Desktop) ──┼──▶  ivi-bridge (Go, port 5000)  ──┬── Wi-Fi :8080 (G-code upload)
  ivi-control-panel (Android) ──┘                                   └── USB Serial  (live Marlin control)
```

- **Wi-Fi (`:8080`)** handles fast, unauthenticated `.gcode` uploads (with automatic IVI Luban header promotion and duplicate-filename protection).
- **USB Serial (`--serial auto`)** holds a single mutex-protected `115200` baud Marlin connection for live nozzle/bed temperatures, `X/Y/Z` coordinates, homing (`G28`), jogging, heating, filament extrude/retract with custom speed, Z babystepping (`M290`), part fan, motors off (`M84`), emergency stop (`M112`), and a live G-code console — and feeds live temperatures into OrcaSlicer's `/api/printer` endpoint.

## Repository Layout

- **Root (`*.go`)** — Zero-dependency Go HTTP/OctoPrint bridge + pure-Go Linux/macOS USB serial Marlin controller.
- **[`orcaslicer/`](orcaslicer/)** — Tuned OrcaSlicer machine, PLA (`220 °C`), PETG (`240 °C`), and process presets for the IVI `0.3 mm` nozzle.
- **[`ivi-control-panel/`](ivi-control-panel/)** — Cross-platform native desktop app (`gpuix-svelte` + `bun`) with custom delta-printer app icon.
- **[`ivi-control-panel-android/`](ivi-control-panel-android/)** — Native Android app (Kotlin + Jetpack Compose, adaptive phone/tablet Material 3 dark UI).
- **[`systemd/`](systemd/)** — Example `systemd --user` service unit (`--serial auto`, restarts automatically across reboots).
- **[`PROTOCOL.md`](PROTOCOL.md)** — Reverse-engineered IVI Wi-Fi HTTP & USB Marlin serial protocol notes.

## Quick Start: Bridge Server (Go)

```sh
go build -o bin/ivi-bridge .
./bin/ivi-bridge --printer auto --listen 0.0.0.0:5000 --serial auto
```

`--printer auto` (the default) asks the bridge to find the IVI on the local LAN.
You can still pin an address (`--printer 192.168.1.254:8080`); the bridge will
fall back to discovery if that address stops answering. Use `--discover=false`
to turn discovery off entirely.

Or run a one-shot CLI upload (transforms Luban header + uploads over Wi-Fi):

```sh
./bin/ivi-bridge upload --printer auto path/to/part.gcode
```

To run persistently on Linux across reboots, copy [`systemd/ivi-bridge.service.example`](systemd/ivi-bridge.service.example) to `~/.config/systemd/user/ivi-bridge.service` and run `systemctl --user enable --now ivi-bridge.service` (with `loginctl enable-linger $USER`). The example uses `--printer auto`.

## Automatic Printer Rediscovery (DHCP)

The IVI gets its address from DHCP, so a power cycle can bring it back on a
different IP. The bridge therefore treats `--printer` as a starting hint, not a
fixed address:

- A status poll that cannot reach the configured address kicks off a background
  scan of the LAN for the IVI's `:8080` kore server.
- An upload or control command that fails at the transport level scans
  synchronously and retries once at the newly found address.
- A USB serial reconnect (a good sign the IVI just power-cycled) triggers a scan.
- Discovery is completely idle while the printer is off and nothing is talking
  to the bridge; it runs only when a client (an upload, a status poll from
  OrcaSlicer or the control panel) or a USB reconnect actually needs the
  printer.
- The printer is identified by its `/api/v1/status` JSON plus kore response
  headers and its `8C:F7:10` Wi-Fi MAC OUI; a scan never silently retargets to
  an unrelated service on port 8080.

When it moves, the log says so:

```text
[discover] IVI printer moved: http://192.168.1.252:8080 -> http://192.168.1.254:8080
```

Discovery takes a few seconds and only runs when needed. For the fastest and
quietest start, still add a **DHCP reservation** for the IVI on your router (or
set a static lease) so its address rarely changes; discovery then just confirms
it.

**Why not ask over USB?** The USB cable reaches only the Marlin motion-control
MCU (STM32F407VET6), not the Linux touchscreen board that owns the Wi-Fi. On the
shipped Marlin V1.3.0-alpha firmware `M552` and `M554` return a bare `ok` and
there is no networking capability, so the MCU has no way to report the Wi-Fi
board's IP. See [`PROTOCOL.md`](PROTOCOL.md).


## Quick Start: Desktop Control Panel (`gpuix-svelte` + `bun`)

```sh
cd ivi-control-panel
bun install
bun run start        # dev mode with hot reload
bun run build        # standalone macOS .app bundle with custom Dock icon
```

Set your bridge URL in the top bar (saved locally in `~/.config/ivi-control-panel/config.json`, or override via `IVI_BRIDGE_URL`).

## Quick Start: Android App (Kotlin + Jetpack Compose)

```sh
cd ivi-control-panel-android
gradle assembleDebug
adb install -r --user 0 app/build/outputs/apk/debug/app-debug.apk
```

Enter your `ivi-bridge` URL (e.g. `http://<bridge-host>:5000` over LAN or Tailscale) in the top bar and tap **Connect** — it is saved automatically on-device.

## OrcaSlicer Setup

1. Install the presets from [`orcaslicer/`](orcaslicer/README.md).
2. In **Printer Settings → Connection / Physical Printer**:
   - **Host Type:** `OctoPrint`
   - **Hostname / IP:** `<bridge-host>:5000` (or `127.0.0.1:5000` locally)
   - **API Key:** *(leave blank)*
3. Click **Upload** (not *Upload and Print*), then start the job from the IVI touchscreen's **Files** screen.

## Known IVI Firmware Limits

- Wi-Fi HTTP (`kore` on port `8080`) only implements `GET /api/v1/status` (which reports `IDLE` even mid-print) and unauthenticated `POST /api/v1/upload`; remote print-control endpoints return `404` and `/api/v1/connect` returns `412 token err`.
- Full live telemetry and motion/heater/extruder control work over the IVI's **USB serial** port (`--serial auto`); see [`PROTOCOL.md`](PROTOCOL.md) for details.
- The USB port exposes only the Marlin MCU, not the Wi-Fi/touchscreen board. Marlin has no network stack (`M552`/`M554` return bare `ok`), so the printer's IP cannot be queried over USB; the bridge discovers it on the LAN instead.
