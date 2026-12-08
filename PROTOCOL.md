# IVI Closed-Loop Delta — Wi-Fi HTTP API (Reverse-Engineered)

Reverse-engineered from the IVI 3licer app bundle (a rebranded Snapmaker Luban) and
verified against a live IVI printer.

## Transport

- Host: `http://<printer-ip>:8080`
- Port **8080** is the **only** open TCP port across the entire `1–65535` range (full 65,535-port scan verified; UDP `20054` Snapmaker discovery does not reply).
- Wi-Fi module MAC OUI: `8C:F7:10` (**AMPAK Technology, Inc.**, e.g. AP6212/AP6255 SDIO Wi-Fi+BT module typically paired with an Allwinner/Rockchip embedded Linux touchscreen SBC).
- Embedded server: **`kore (master-af99a4d9)`** (C web framework). `GET /` returns `404`. `POST`-only routes return `405` with body `"no post"` on `GET`.
- No TLS (though responses include `strict-transport-security` and `Access-Control-Allow-Origin: *`). File uploads are **unauthenticated**.
- Responses are JSON, except uploads which return plain text (`"Upload successfully"`).

## Endpoints

Across 700+ probed routes across `/`, `/api`, `/api/v1`, `/api/v2`, `/v1`, `/ivi`, and `/printer`, only **four** routes exist in `kore`:

| Endpoint | Method | Body | Notes |
|---|---|---|---|
| `/api/v1/status` | `GET` | — | Returns `{"status":"IDLE"}` (note: reports `IDLE` even mid-print!) |
| `/api/v1/upload` | `POST` | multipart `file` | **Works unauthenticated** (HTTP 201 `"Upload successfully"`; `GET` returns `405 no post`) |
| `/api/v1/connect` | `POST` | form `token` | Returns `412 token err` on stock firmware without paired app token (`GET` returns `405 no post`) |
| `/api/v1/disconnect` | `GET` | — | Returns `200` with empty body |
| All other routes (`start_print`, `pause_print`, `resume_print`, `stop_print`, `execute_code`, `files`, `delete`, `get_files`, `file_info`, `update`, `firmware`, `logs`, etc.) | `GET`/`POST` | — | Return `404 Not Found` on stock IVI Wi-Fi firmware (not compiled into `kore`) |

## USB Serial Interface (Marlin)

Unlike the Wi-Fi HTTP server, the IVI's **USB port** exposes a full STM32 USB-CDC serial console (`115200` baud) running **Marlin** (`STM32F407VET6`, `AUTOREPORT_TEMP`, `AUTOLEVEL`, `BABYSTEPPING`, `ARCS`, `EMERGENCY_PARSER`).

Over USB serial, standard Marlin G-code works directly:
- Live temperature readouts (`M105` -> `ok T:28.80 /0.00 B:26.85 /0.00 @:0 B@:0`)
- Live position & delta motor counts (`M114` -> `X:0.00 Y:0.00 Z:234.46 E:0.00 Count A:... B:... C:...`)
- Homing (`G28`), relative/absolute X/Y/Z jogging (`G91` / `G1`), nozzle & bed heating (`M104` / `M140`), extruder feed/retract with custom speed (`G1 E... F...`), fan control (`M106` / `M107`), and baby-stepping (`M290`).
- **No SD card on STM32:** `M20` (list SD), `M21` (init SD), and `M27` (SD status) all return bare `ok` — uploaded `.gcode` files live exclusively on the Linux touchscreen board, not on Marlin's MCU.
- **No network information:** This USB port is the Marlin MCU only, not the Linux touchscreen board that owns the Wi-Fi. Firmware is `Marlin V1.3.0-alpha` with no networking capability in `M115`; `M552` and `M554` both return a bare `ok` (no IP, no error). The printer's Wi-Fi address cannot be queried over USB; `ivi-bridge` finds it on the LAN instead.
- **Factory EEPROM highlights (`M503`):**
  - Steps/mm: `M92 X800.00 Y800.00 Z800.00 E1150.00`
  - Max feedrate / accel: `M203 X500 Y500 Z500 E100`, `M201 X3000 Y3000 Z3000 E1000`, `M204 P500 R1000 T500`
  - Delta geometry: `M665 L357.50 R159.93 H229.72 S200.00` (7×7 ABL mesh via `G29 W`)
  - Linear Advance (`M900`, default `K0.00`) and filament runout sensor (`M412 S1`) are both compiled in.

## Upload Wire Format

```sh
curl -X POST "http://<printer-ip>:8080/api/v1/upload" \
     -F "file=@/path/to/part.gcode;filename=part.gcode"
```

Filenames are preserved verbatim (including spaces and parentheses) and appear on the
printer's touchscreen **Files** list.

## Known Firmware Limits

- **No file listing:** No HTTP endpoint enumerates stored files; the printer touchscreen
  is the only place to see stored files.
- **No temperature read-out:** `/api/v1/status` returns only the state string.
- **Status reports `IDLE` mid-print:** Never gate safety-critical actions on `/api/v1/status`
  alone; `ivi-bridge` keeps `--allow-start` **off by default** for this reason.
- **Duplicate filename quirk:** Re-uploading a filename that already exists on the printer
  can silently keep the stale file; `ivi-bridge` enables `--unique-names` by default to
  append `_HHMMSS` automatically.
- **Interior dot quirk (`HTTP 412 "File type error"`):** The IVI's `kore` server checks
  the `.gcode` extension from the **first** `.` in the filename (`strchr` instead of
  `strrchr`), so filenames with extra dots (like `part-tol0.090.gcode`) fail with
  `HTTP 412 "File type error"`. `ivi-bridge` automatically replaces interior dots in
  the filename stem with `_` before uploading.
