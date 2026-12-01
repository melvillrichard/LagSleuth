# LagSleuth

Portable Windows multi-host ping monitor (Go, standard library only, no CGO).
User guide: `README.txt`.
Renamed from PingWatch in Nov 2026. Keep the compatibility shims in `main.go`: the old
`PINGWATCH_SIMULATE` env var and the old `%LOCALAPPDATA%\PingWatch` data folder are still honoured.

Built to investigate latency spikes that recur at the top of every hour: several
VMs on one virtualisation host stall for 10-30 s at :00, while traffic leaving the
host is unaffected.

Since 1.7 it also replaces PingPlotter as an always-on NOC board (run as a Windows service on a monitoring server):
`/` is the board (one row per target, problems on top), the original dashboard is
`/investigate`. Viewing is anonymous; every change needs the admin sign-in.

## Layout
- `source/main.go` - config, storage, monitors, deviation/event logic, stats, pattern analysis, HTTP API
- `source/ping_windows.go` - native ICMP via iphlpapi `IcmpSendEcho`
- `source/ping_other.go` - Linux/macOS fallback via system `ping` (testing only)
- `source/incidents.go`, `source/eventlog*.go`, `source/metrics.go` - cross-host incidents, event logs, performance counters
- `source/creds.go`, `source/creds_windows.go` - server credentials, memory only: password encrypted with
  CryptProtectMemory, network-only logon token, wevtapi for event logs; one login can be applied to several
  servers or copied from a saved one (`POST /api/credentials` with `hosts` / `from`)
- `source/targets.go` - target list editing: labels / groups / per-target `alert_ms` (`target_meta` in config), order, bulk import
- `source/board.go` - `GET /api/board`: per-target status (down / alert / recovering / ok), window stats and bucketed points
- `source/alert.go` - board status: Down / Alert only after `alert_after_s` (30 s) or flapping (>5 breaches in 10 min); rebuilt from history on start
- `source/normal.go` - learned normal per target (24 h median / p95 -> out-of-normal limit, re-learned every 10 min) and the
  "3 of the last 10 pings" alert rule; the learned limit replaces the rolling 5-minute baseline once there is 30 min of history
- `source/auth.go` - admin sign-in: PBKDF2 hash in config (`-set-admin-password`), in-memory sessions, `adminGate`
  wraps the whole mux so every non-GET needs a session (or loopback while no admin exists) plus `X-LagSleuth: 1`
- `source/brand.go` - optional company logo (`logo.png` / `logo.svg` in the data folder, never committed) and `board_title`
- `source/housekeep.go` - memory cap (`memory_limit_mb`), hourly retention of lists and audit log (`retention_days`, 90), rotating service log
- `source/diag.go` - `GET /api/diag`: memory figures and, per target, live monitor vs history files on disk
- `deploy/Start-WallBoard.ps1` - wall PC launcher: one Edge kiosk window per screen with `?tv=1&page=N` (board.html
  `paginate()` continues the board from screen to screen), watchdog, Startup shortcut. Runs on Windows PowerShell 5.1
- `deploy/Add-IISSite.ps1` - publishes the board through IIS (URL Rewrite + ARR) at its own address; LagSleuth side is
  `proxy_port` (plain HTTP on 127.0.0.1, requests marked `viaProxy` so they never count as local)
- `source/tls.go` - HTTPS, self-signed cert generated into the data folder unless `cert_file` / `key_file`
- `source/service_windows.go` - Windows service via raw advapi32 (`-service`, `-install`, `-uninstall`)
- `source/web/` - `board.html` (canvas graphs, no Chart.js), dashboard `index.html` and report (vanilla JS + bundled
  Chart.js 4.4.4), embedded at build time

## Build and check (run from `source/`, Go 1.22+)
```
gofmt -l .            # must print nothing
go vet .
GOOS=windows go vet .
go test ./...         # incident grouping and pattern tests (synthetic data)
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/LagSleuth-amd64.exe .
```
Also build `386` and `arm64` for releases. Bump `var version` in main.go each release.

## Release assets (GitHub Releases, via `gh release create`)
- `LagSleuth-<version>-windows.zip`: `LagSleuth/LagSleuth.exe` (amd64), `LagSleuth/other-builds/LagSleuth-32bit.exe`
  and `LagSleuth-ARM64.exe`, `LagSleuth/README.txt`, `LagSleuth/Add-IISSite.ps1` and `LagSleuth/Start-WallBoard.ps1` (from `deploy/`), `LagSleuth/source/`. Inside the zip the 64-bit exe stays `LagSleuth.exe`.
- Standalone exes are uploaded as `LagSleuth-64bit.exe`, `LagSleuth-32bit.exe` and `LagSleuth-ARM64.exe`
  (the 64-bit one is always uploaded with the `-64bit` suffix, never as plain `LagSleuth.exe`).

## Test without a network
`LAGSLEUTH_SIMULATE=1 go run . -no-browser -port 5077 -data /tmp/pwtest`
Synthetic history for pattern tests: write `data/<host>/YYYY-MM-DD.bin` files directly (13-byte records: float64 unix time, float32 RTT ms with NaN = timeout, 1-byte deviation flag).

## Rules
- Exes, `data/` and `config.json` are not committed. Publish exes as GitHub Releases.
- Keep it dependency-free and a single portable exe.
- `README.txt` ships with CRLF line endings.
- Credentials are never written anywhere (config, data folder, logs, Credential Manager) and never returned by the
  API; the password stays out of Go strings and is wiped after use. The credential endpoints accept only loopback
  requests at localhost with the `X-LagSleuth: 1` header.
- The admin password is different: only its salted PBKDF2 hash is stored (config.json `admin`). Never log or return it.
- Server metrics / event logs are opt-in per target (`server_metrics`) unless `metrics_auto`: each collector holds an OS
  thread and a remote PDH connection, which is what made big target lists use a lot of memory.
- New state-changing endpoints need nothing extra: `adminGate` covers every non-GET request. Keep reads anonymous.
- A config.json without a `tls` key stays on HTTP (existing installs); new installs default to HTTPS.
